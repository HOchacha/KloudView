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
	// Method is POST, which sends the body below and suits both a webhook
	// and a check URL, or GET, for a check URL that takes no body.
	Method   string
	Interval time.Duration
	Timeout  time.Duration
}

// ParseHeartbeatConfig checks the operator's settings once, at startup, so a
// typo stops the server instead of leaving the heartbeat silently off: a
// heartbeat that never starts looks exactly like a server that died.
func ParseHeartbeatConfig(rawURL, method, interval, timeout string) (HeartbeatConfig, error) {
	if rawURL == "" {
		return HeartbeatConfig{}, nil
	}
	config := HeartbeatConfig{URL: rawURL, Method: http.MethodPost, Interval: time.Minute, Timeout: 10 * time.Second}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return HeartbeatConfig{}, errors.New("heartbeat URL must be an http or https URL")
	}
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
	// ignores it.
	body.Text = fmt.Sprintf("KloudView %s is running: %d/%d agents online, %d alerts firing", body.Version, body.AgentsOnline, body.AgentsTotal, body.AlertsFiring)
	return body
}

// SendHeartbeats beats now and then every interval until ctx ends. It runs on
// its own goroutine and each send is bounded by the timeout, so a receiver
// that hangs costs beats, never the server.
func (s *Server) SendHeartbeats(ctx context.Context, config HeartbeatConfig) {
	if config.URL == "" {
		return
	}
	client := &http.Client{Timeout: config.Timeout}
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
	var payload io.Reader
	if config.Method == http.MethodPost {
		encoded, err := json.Marshal(s.heartbeatBody(time.Now().UTC()))
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, config.Method, config.URL, payload)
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
