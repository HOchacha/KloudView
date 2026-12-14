package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// KloudView's alerts stop when KloudView does, so nothing inside it can report
// that it stopped. The heartbeat is the signal someone outside watches for: a
// dead-man's-switch check (healthchecks.io and the like) or a messenger webhook
// that pages when the beats stop arriving.

// HeartbeatConfig is where and how often the server says it is alive. A zero
// URL turns the heartbeat off.
type HeartbeatConfig struct {
	URL string
	// FailURL, when set, takes the beats sent while saves are failing, so a
	// check that has a fail endpoint (healthchecks.io's /fail) pages on it
	// instead of reading the beat as healthy.
	FailURL string
	// Method is POST, which sends the body below and suits both a webhook
	// and a check URL, or GET, for a check URL that takes no body.
	Method   string
	Interval time.Duration
	Timeout  time.Duration
}

// ParseHeartbeatConfig checks the operator's settings once, at startup, so a
// typo stops the server instead of leaving the heartbeat silently off: a
// heartbeat that never starts looks exactly like a server that died.
func ParseHeartbeatConfig(rawURL, failURL, method, interval, timeout string) (HeartbeatConfig, error) {
	if rawURL == "" {
		return HeartbeatConfig{}, nil
	}
	config := HeartbeatConfig{URL: rawURL, FailURL: failURL, Method: http.MethodPost, Interval: time.Minute, Timeout: 10 * time.Second}
	if !webURL(rawURL) {
		return HeartbeatConfig{}, errors.New("heartbeat URL must be an http or https URL")
	}
	if failURL != "" && !webURL(failURL) {
		return HeartbeatConfig{}, errors.New("heartbeat fail URL must be an http or https URL")
	}
	var err error
	switch method {
	case "", http.MethodPost:
	case http.MethodGet:
		config.Method = http.MethodGet
	default:
		return HeartbeatConfig{}, errors.New("heartbeat method must be POST or GET")
	}
	if interval != "" {
		if config.Interval, err = time.ParseDuration(interval); err != nil || config.Interval < 10*time.Second {
			return HeartbeatConfig{}, errors.New("heartbeat interval must be a duration of at least 10s")
		}
	}
	if timeout != "" {
		if config.Timeout, err = time.ParseDuration(timeout); err != nil || config.Timeout <= 0 {
			return HeartbeatConfig{}, errors.New("heartbeat timeout must be a positive duration")
		}
	}
	// A send still waiting when the next is due would queue beats behind it.
	config.Timeout = min(config.Timeout, config.Interval)
	return config, nil
}

func webURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

// heartbeatBody is what each beat says about the server. LastSaveOK is null
// when the server does not know.
type heartbeatBody struct {
	Text         string    `json:"text"`
	Version      string    `json:"version"`
	Time         time.Time `json:"time"`
	AgentsOnline int       `json:"agentsOnline"`
	AgentsTotal  int       `json:"agentsTotal"`
	AlertsFiring int       `json:"alertsFiring"`
	LastSaveOK   *bool     `json:"lastSaveOk"`
}

// lastSaveSucceeded reads RecordSave's record: whether the last periodic save
// succeeded, and whether any save has been recorded yet. Before the first one,
// and on a server with no persistence loop, it is unknown.
func (s *Server) lastSaveSucceeded() (ok, known bool) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.saveHealth.failures == 0, s.saveHealth.reconciled || s.saveHealth.failures > 0
}

func (s *Server) heartbeatBody(now time.Time) heartbeatBody {
	body := heartbeatBody{Version: s.version, Time: now, AgentsTotal: len(s.store.ListAgents()), AgentsOnline: len(s.onlineAgentIDs(now))}
	for _, alert := range s.store.ListAlerts() {
		if alert.Status == "firing" {
			body.AlertsFiring++
		}
	}
	if ok, known := s.lastSaveSucceeded(); known {
		body.LastSaveOK = &ok
	}
	// text is the field a Slack-style incoming webhook posts; a check URL
	// ignores it. A server that runs but cannot save loses every change when
	// it stops, so the beat must not read as healthy.
	state := "is running"
	if body.saveFailing() {
		state = "is running but NOT SAVING"
	}
	body.Text = fmt.Sprintf("KloudView %s %s: %d/%d agents online, %d alerts firing", body.Version, state, body.AgentsOnline, body.AgentsTotal, body.AlertsFiring)
	return body
}

func (body heartbeatBody) saveFailing() bool {
	return body.LastSaveOK != nil && !*body.LastSaveOK
}

// SendHeartbeats beats now and then every interval until ctx ends. It runs on
// its own goroutine and each send is bounded by the timeout, so a receiver
// that hangs costs beats, never the server.
func (s *Server) SendHeartbeats(ctx context.Context, config HeartbeatConfig) {
	if config.URL == "" {
		return
	}
	// A redirect is not followed: the receiver was named by the operator, and
	// a followed one would put the new URL into the error the log keeps.
	client := &http.Client{Timeout: config.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(config.Interval)
	defer ticker.Stop()
	for {
		if err := s.sendHeartbeat(ctx, client, config); err != nil && ctx.Err() == nil {
			// The URL stays out of the log: a check URL's path is its secret.
			slog.Warn("heartbeat send failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) sendHeartbeat(ctx context.Context, client *http.Client, config HeartbeatConfig) error {
	body := s.heartbeatBody(time.Now().UTC())
	target := config.URL
	if config.FailURL != "" && body.saveFailing() {
		target = config.FailURL
	}
	var payload io.Reader
	if config.Method == http.MethodPost {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, config.Method, target, payload)
	if err != nil {
		return errors.New("heartbeat request could not be built")
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("User-Agent", "KloudView/"+s.version)
	response, err := client.Do(request)
	if err != nil {
		// url.Error repeats the URL; keep only what went wrong.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return urlErr.Err
		}
		return err
	}
	defer response.Body.Close()
	io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("receiver answered %s", response.Status)
	}
	return nil
}
