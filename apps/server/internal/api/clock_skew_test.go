package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type clockAgent struct {
	ClockOffsetSeconds *float64 `json:"clockOffsetSeconds"`
	ClockSkewed        bool     `json:"clockSkewed"`
}

func clockTestServer(t *testing.T) (post func(path, body string) int, agent func() clockAgent) {
	t.Helper()
	handler := New(store.NewMemory(), "test-token", "").Handler()
	call := func(method, path, body string, auth func(*http.Request)) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		auth(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	if got := call(http.MethodPost, "/api/v1/agents/enroll", `{"token":"test-token","hostname":"node-01"}`, func(*http.Request) {}); got.Code != http.StatusCreated && got.Code != http.StatusOK {
		t.Fatalf("enroll = %d %s", got.Code, got.Body.String())
	}
	post = func(path, body string) int {
		return call(http.MethodPost, "/api/v1/agents/agent-node-01/"+path, body, agentAuthorize).Code
	}
	agent = func() clockAgent {
		t.Helper()
		var body struct{ Items []clockAgent }
		if err := json.Unmarshal(call(http.MethodGet, "/api/v1/agents", "", authorize).Body.Bytes(), &body); err != nil || len(body.Items) != 1 {
			t.Fatalf("agents = %v %+v", err, body)
		}
		return body.Items[0]
	}
	return post, agent
}

func stamp(offset time.Duration) string {
	return time.Now().UTC().Add(offset).Format(time.RFC3339Nano)
}

func wantOffset(t *testing.T, got clockAgent, seconds float64, skewed bool) {
	t.Helper()
	if got.ClockOffsetSeconds == nil || math.Abs(*got.ClockOffsetSeconds-seconds) > 2 || got.ClockSkewed != skewed {
		offset := "absent"
		if got.ClockOffsetSeconds != nil {
			offset = time.Duration(*got.ClockOffsetSeconds * float64(time.Second)).String()
		}
		t.Fatalf("agent clock offset %s, skewed %v; want about %vs, skewed %v", offset, got.ClockSkewed, seconds, skewed)
	}
}

// A node whose clock runs ahead has every stream's samples refused or skipped.
// The operator sees why on the agent instead of a chart that stops.
func TestAClockAheadOfTheServerShowsOnTheAgent(t *testing.T) {
	ahead := stamp(10 * time.Minute)
	for _, stream := range []struct{ path, body string }{
		{"metrics", `{"resourceId":"node-node-01","timestamp":"` + ahead + `","cpu":1}`},
		{"vm-metrics", `{"nodeId":"node-node-01","timestamp":"` + ahead + `","items":[]}`},
		{"container-metrics", `{"nodeId":"node-node-01","timestamp":"` + ahead + `","items":[]}`},
		{"process-metrics", `{"nodeId":"node-node-01","timestamp":"` + ahead + `","items":[]}`},
	} {
		t.Run(stream.path, func(t *testing.T) {
			post, agent := clockTestServer(t)
			post(stream.path, stream.body)
			wantOffset(t, agent(), 600, true)
		})
	}
}

func TestAClockBehindTheServerShowsOnTheAgent(t *testing.T) {
	post, agent := clockTestServer(t)
	if code := post("metrics", `{"resourceId":"node-node-01","timestamp":"`+stamp(-10*time.Minute)+`","cpu":1}`); code != http.StatusAccepted {
		t.Fatalf("a sample ten minutes old = %d, want it still taken", code)
	}
	wantOffset(t, agent(), -600, true)
}

// After an outage the agent sends the tick's live sample, then the ones it
// kept. Those are hours old by design, not a clock behind.
func TestASampleResentAfterAnOutageIsNotClockSkew(t *testing.T) {
	post, agent := clockTestServer(t)
	post("metrics", `{"resourceId":"node-node-01","timestamp":"`+stamp(0)+`","cpu":1}`)
	for _, age := range []time.Duration{3 * time.Hour, 2 * time.Hour, time.Hour} {
		if code := post("metrics", `{"resourceId":"node-node-01","timestamp":"`+stamp(-age)+`","cpu":1}`); code != http.StatusAccepted {
			t.Fatalf("a kept sample %s old = %d", age, code)
		}
	}
	wantOffset(t, agent(), 0, false)
}

// The log says when a node's clock goes wrong and when it is put right, once
// each, not once per sample.
func TestAClockCrossingTheToleranceIsLoggedOnceEachWay(t *testing.T) {
	var logged bytes.Buffer
	var mu sync.Mutex
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&logged, &mu}, nil)))
	defer slog.SetDefault(previous)

	var clocks agentClocks
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	tick := func(n int) time.Time { return start.Add(time.Duration(n) * 10 * time.Second) }
	for n := range 6 {
		clocks.observe("agent-a", tick(n).Add(10*time.Minute), tick(n))
	}
	// NTP steps the clock back. Within the minute the ahead reading still
	// stands; once it has aged out, the true one replaces it.
	for n := 6; n < 20; n++ {
		clocks.observe("agent-a", tick(n), tick(n))
	}
	reading, _ := clocks.reading("agent-a")
	if reading.skewed() || reading.offset != 0 {
		t.Fatalf("after the clock was put right the reading is %+v, want no offset", reading)
	}
	mu.Lock()
	defer mu.Unlock()
	text := logged.String()
	if strings.Count(text, "node clock is off") != 1 || strings.Count(text, "back within tolerance") != 1 {
		t.Fatalf("log = %q, want one line going out of tolerance and one coming back", text)
	}
}
