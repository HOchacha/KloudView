package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// beat is one request the receiver took.
type beat struct {
	method, contentType string
	body                []byte
}

// receiver is an httptest server that records each beat and answers with
// status.
func receiver(t *testing.T, status int) (*httptest.Server, <-chan beat) {
	t.Helper()
	beats := make(chan beat, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		beats <- beat{method: r.Method, contentType: r.Header.Get("Content-Type"), body: body}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server, beats
}

func next(t *testing.T, beats <-chan beat) beat {
	t.Helper()
	select {
	case got := <-beats:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat arrived")
		return beat{}
	}
}

// heartbeatServer has two agents, one of them online, and alerts in each
// status, one of them firing.
func heartbeatServer() *Server {
	memory := store.NewMemory()
	now := time.Now().UTC()
	memory.UpsertAgent(domain.Agent{ID: "agent-up", NodeID: "node-up", Hostname: "up", Status: "online", LastSeenAt: now})
	memory.UpsertAgent(domain.Agent{ID: "agent-down", NodeID: "node-down", Hostname: "down", Status: "online", LastSeenAt: now.Add(-time.Hour)})
	memory.PutAlert(domain.Alert{ID: "a1", Name: "disk", Status: "firing", ResourceID: "node-up"})
	memory.PutAlert(domain.Alert{ID: "a2", Name: "cpu", Status: "acknowledged", ResourceID: "node-up"})
	memory.PutAlert(domain.Alert{ID: "a3", Name: "mem", Status: "resolved", ResourceID: "node-up"})
	return New(memory, "test-token", "").WithVersion("1.2.3")
}

// The first beat goes out at start, without waiting an interval, and says
// what an outsider needs to trust the server is working.
func TestAHeartbeatPostsTheServersState(t *testing.T) {
	url, beats := receiver(t, http.StatusOK)
	config, err := ParseHeartbeatConfig(url.URL, "", "", "1h", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go heartbeatServer().SendHeartbeats(ctx, config)

	got := next(t, beats)
	if got.method != http.MethodPost || got.contentType != "application/json" {
		t.Fatalf("beat = %s %s, want a JSON POST", got.method, got.contentType)
	}
	var body map[string]any
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatalf("body %s: %v", got.body, err)
	}
	for key, want := range map[string]any{"version": "1.2.3", "agentsOnline": 1.0, "agentsTotal": 2.0, "alertsFiring": 1.0, "lastSaveOk": nil} {
		if value, present := body[key]; !present || value != want {
			t.Errorf("%s = %v (present %v), want %v", key, value, present, want)
		}
	}
	if stamp, _ := body["time"].(string); stamp == "" {
		t.Errorf("time missing: %s", got.body)
	}
	if text, _ := body["text"].(string); !strings.Contains(text, "1/2 agents online, 1 alerts firing") {
		t.Errorf("text = %q", text)
	}
}

// A dead-man's-switch URL that takes a plain GET gets one, with no body.
func TestAHeartbeatCanPingWithGet(t *testing.T) {
	url, beats := receiver(t, http.StatusOK)
	config, err := ParseHeartbeatConfig(url.URL+"/ping/3f1c", "", "GET", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go heartbeatServer().SendHeartbeats(ctx, config)
	if got := next(t, beats); got.method != http.MethodGet || len(got.body) != 0 {
		t.Fatalf("beat = %s with %d bytes, want a bare GET", got.method, len(got.body))
	}
}

// A receiver that refuses or hangs is logged under one message, without the
// URL, whose path is a check's secret, and the beats carry on.
func TestAFailedHeartbeatIsLoggedAndRetried(t *testing.T) {
	var logged bytes.Buffer
	var mu sync.Mutex
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&logged, &mu}, nil)))
	defer slog.SetDefault(previous)

	refused, beats := receiver(t, http.StatusServiceUnavailable)
	server := heartbeatServer()
	client := &http.Client{Timeout: time.Second}
	config := HeartbeatConfig{URL: refused.URL + "/secret-check-id", Method: http.MethodPost}
	if err := server.sendHeartbeat(context.Background(), client, config); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("a 503 = %v, want it reported", err)
	}
	next(t, beats)

	release := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer hanging.Close()
	defer close(release)
	config = HeartbeatConfig{URL: hanging.URL + "/secret-check-id", Method: http.MethodPost, Interval: 10 * time.Second, Timeout: 100 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { server.SendHeartbeats(ctx, config); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		text := logged.String()
		mu.Unlock()
		if strings.Contains(text, `msg="heartbeat send failed"`) {
			if strings.Contains(text, "secret-check-id") {
				t.Fatalf("the log names the check URL: %s", text)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a hanging receiver was never logged: %q", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the heartbeat did not stop with the server")
	}
}

type lockedWriter struct {
	buffer *bytes.Buffer
	mu     *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buffer.Write(p)
}

func TestHeartbeatSettingsAreCheckedAtStart(t *testing.T) {
	if config, err := ParseHeartbeatConfig("", "", "", "", ""); err != nil || config.URL != "" {
		t.Fatalf("unset = %+v %v, want off", config, err)
	}
	config, err := ParseHeartbeatConfig("https://hc-ping.com/abc", "", "", "", "")
	if err != nil || config.Method != http.MethodPost || config.Interval != time.Minute || config.Timeout != 10*time.Second {
		t.Fatalf("defaults = %+v %v", config, err)
	}
	if config, _ := ParseHeartbeatConfig("https://hc-ping.com/abc", "", "", "15s", "1m"); config.Timeout != 15*time.Second {
		t.Fatalf("a timeout past the interval = %v, want held to it", config.Timeout)
	}
	for _, bad := range [][4]string{
		{"hc-ping.com/abc", "", "", ""},
		{"ftp://example.net/x", "", "", ""},
		{"https://hc-ping.com/abc", "PUT", "", ""},
		{"https://hc-ping.com/abc", "", "1s", ""},
		{"https://hc-ping.com/abc", "", "", "soon"},
	} {
		if _, err := ParseHeartbeatConfig(bad[0], "", bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// lastSaveOk is unknown until a save is recorded, then follows the last one.
func TestAHeartbeatReportsWhetherTheLastSaveWorked(t *testing.T) {
	server := heartbeatServer()
	now := time.Now().UTC()
	read := func() any {
		encoded, err := json.Marshal(server.heartbeatBody(now))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(encoded, &body); err != nil {
			t.Fatal(err)
		}
		return body["lastSaveOk"]
	}
	if got := read(); got != nil {
		t.Fatalf("before any save: lastSaveOk = %v, want null", got)
	}
	server.RecordSave(errors.New("connection refused"), now)
	if got := read(); got != false {
		t.Fatalf("after a failed save: lastSaveOk = %v, want false", got)
	}
	server.RecordSave(nil, now.Add(5*time.Second))
	if got := read(); got != true {
		t.Fatalf("after a good save: lastSaveOk = %v, want true", got)
	}
}

// While saves keep failing the server still runs, but a beat must not read as
// healthy: the text says so, and a fail URL, when set, takes the beat.
func TestABeatWhileSavesFailGoesToTheFailURL(t *testing.T) {
	ok, okBeats := receiver(t, http.StatusOK)
	fail, failBeats := receiver(t, http.StatusOK)
	config, err := ParseHeartbeatConfig(ok.URL, fail.URL+"/fail", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	server := heartbeatServer()
	client := &http.Client{}
	server.RecordSave(errors.New("connection refused"), time.Now())
	if err := server.sendHeartbeat(context.Background(), client, config); err != nil {
		t.Fatal(err)
	}
	got := next(t, failBeats)
	var body map[string]any
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatal(err)
	}
	if text, _ := body["text"].(string); !strings.Contains(text, "NOT SAVING") || body["lastSaveOk"] != false {
		t.Errorf("beat while failing = %s", got.body)
	}
	server.RecordSave(nil, time.Now())
	if err := server.sendHeartbeat(context.Background(), client, config); err != nil {
		t.Fatal(err)
	}
	got = next(t, okBeats)
	if strings.Contains(string(got.body), "NOT SAVING") {
		t.Errorf("beat after recovery = %s", got.body)
	}
}

// A receiver that redirects is not followed, and the beat counts as failed.
func TestAHeartbeatDoesNotFollowRedirects(t *testing.T) {
	target, beats := receiver(t, http.StatusOK)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL+"/elsewhere", http.StatusFound))
	t.Cleanup(redirect.Close)
	config, err := ParseHeartbeatConfig(redirect.URL, "", "", "10s", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go heartbeatServer().SendHeartbeats(ctx, config)
	select {
	case <-beats:
		t.Fatal("the redirect was followed")
	case <-time.After(500 * time.Millisecond):
	}
}

func TestAHeartbeatFailURLMustBeAWebURL(t *testing.T) {
	if _, err := ParseHeartbeatConfig("https://hc-ping.com/abc", "ftp://hc-ping.com/abc/fail", "", "", ""); err == nil {
		t.Fatal("a non-http fail URL was accepted")
	}
}
