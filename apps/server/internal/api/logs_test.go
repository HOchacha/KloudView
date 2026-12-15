package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// logHandler enrols a real agent, because the ingest endpoint authenticates
// with an issued credential rather than the enrollment token.
func logHandler(t *testing.T) (http.Handler, string, string, string) {
	t.Helper()
	return logHandlerWith(t, nil)
}

func logHandlerWith(t *testing.T, history LogHistory) (http.Handler, string, string, string) {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	if history != nil {
		server.WithLogHistory(history)
	}
	bindViewer(server)
	handler := server.Handler()
	enrolled := enrolAgent(t, handler)
	memory.UpsertResource(domain.Resource{ID: "node-02", Name: "other", Type: domain.ResourceNode, AgentID: "agent-other"})
	return handler, enrolled.Agent.ID, enrolled.Agent.NodeID, enrolled.Credential
}

func postLogs(t *testing.T, handler http.Handler, agentID, credential, body string) int {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agentID+"/logs", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+credential)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code
}

func TestLogIngestStoresLinesAndCounters(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	now := time.Now().UTC()
	body := `{"nodeId":"` + nodeID + `","from":"` + now.Add(-time.Minute).Format(time.RFC3339) + `","to":"` + now.Format(time.RFC3339) +
		`","counters":{"err":2,"warning":1,"info":900},"dropped":3,"lines":[{"at":"` + now.Format(time.RFC3339) +
		`","priority":3,"unit":"kernel","message":"I/O error on sda","repeat":4}]}`
	if code := postLogs(t, handler, agentID, credential, body); code != http.StatusAccepted {
		t.Fatalf("ingest status %d", code)
	}

	lines := getBody(t, handler, "/api/v1/logs/lines?minutes=60")
	if !strings.Contains(lines, "I/O error on sda") || !strings.Contains(lines, `"repeat":4`) {
		t.Fatalf("lines missing: %s", lines)
	}
	counters := getBody(t, handler, "/api/v1/logs/counters?minutes=60")
	// Every severity is retained, including the ones never shipped as lines.
	if !strings.Contains(counters, `"info":900`) || !strings.Contains(counters, `"dropped":3`) {
		t.Fatalf("counters missing: %s", counters)
	}
}

func TestLogIngestRejectsAnotherAgentsNode(t *testing.T) {
	handler, agentID, _, credential := logHandler(t)
	body := `{"nodeId":"node-02","counters":{"err":1},"lines":[]}`
	if code := postLogs(t, handler, agentID, credential, body); code != http.StatusForbidden {
		t.Fatalf("cross-agent ingest status %d, want 403", code)
	}
	if code := postLogs(t, handler, agentID, credential, `{"nodeId":"node-missing"}`); code != http.StatusNotFound {
		t.Fatalf("unknown node status %d, want 404", code)
	}
}

func TestLogIngestBoundsBatchSize(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	now := time.Now().UTC()
	lines := make([]map[string]any, 0, logBatchMaxLines+10)
	for index := range logBatchMaxLines + 10 {
		lines = append(lines, map[string]any{
			"at": now, "priority": 4, "unit": "sshd",
			"message": "Failed password for user " + strconv.Itoa(index),
		})
	}
	// One over-long line proves the per-message cap independently of the count.
	lines[0]["message"] = strings.Repeat("x", logBatchMaxLength+50)
	payload, err := json.Marshal(map[string]any{"nodeId": nodeID, "to": now, "counters": map[string]int{"warning": 1}, "lines": lines})
	if err != nil {
		t.Fatal(err)
	}
	if code := postLogs(t, handler, agentID, credential, string(payload)); code != http.StatusAccepted {
		t.Fatalf("ingest status %d", code)
	}

	var response struct {
		Items []domain.LogLine `json:"items"`
	}
	if err := json.Unmarshal([]byte(getBody(t, handler, "/api/v1/logs/lines?limit=2000")), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) > logBatchMaxLines {
		t.Fatalf("stored %d lines, want at most %d", len(response.Items), logBatchMaxLines)
	}
	for _, line := range response.Items {
		if len(line.Message) > logBatchMaxLength {
			t.Fatalf("message not truncated: %d bytes", len(line.Message))
		}
	}
}

func TestLogIngestRejectsStaleWindow(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	stale := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	if code := postLogs(t, handler, agentID, credential, `{"nodeId":"`+nodeID+`","to":"`+stale+`"}`); code != http.StatusBadRequest {
		t.Fatalf("stale window status %d, want 400", code)
	}
}

// Lines are stored as the node produced them; only role-admin reads them that
// way. Everyone else gets the secret masked, and nobody loses attribution.
func TestRawLogLinesAreAdminOnly(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	now := time.Now().UTC()
	body := `{"nodeId":"` + nodeID + `","to":"` + now.Format(time.RFC3339) +
		`","counters":{"warning":1},"lines":[{"at":"` + now.Format(time.RFC3339) +
		`","priority":4,"unit":"sshd","message":"Failed password for admin from 203.0.113.9 db_password=hunter2"}]}`
	if code := postLogs(t, handler, agentID, credential, body); code != http.StatusAccepted {
		t.Fatalf("ingest status %d", code)
	}

	// test-viewer holds a global scope, so what differs here is the role, not
	// which nodes each identity can see.
	for _, test := range []struct {
		subject string
		wantRaw bool
	}{{"admin", true}, {"test-viewer", false}} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/logs/lines?minutes=60", nil)
		request.Header.Set("X-KloudView-Subject", test.subject)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d", test.subject, recorder.Code)
		}
		got := recorder.Body.String()
		if strings.Contains(got, "hunter2") != test.wantRaw {
			t.Fatalf("%s: raw secret visible = %v, want %v", test.subject, !test.wantRaw, test.wantRaw)
		}
		// Attribution survives for every role, or the log is useless.
		if !strings.Contains(got, "admin") || !strings.Contains(got, "203.0.113.9") {
			t.Fatalf("%s: attribution lost: %s", test.subject, got)
		}
	}
}

// fakeLogHistory records what the endpoints asked of it.
type fakeLogHistory struct {
	from, to time.Time
	allowed  map[string]bool
	fail     bool
}

func (f *fakeLogHistory) LogLines(_ context.Context, allowed map[string]bool, from, to time.Time, _ int) ([]domain.LogLine, error) {
	f.allowed, f.from, f.to = allowed, from, to
	if f.fail {
		return nil, errors.New("database is down")
	}
	return []domain.LogLine{{ID: "kept", NodeID: "node-01", At: from.Add(time.Minute), Priority: 3, Unit: "kernel", Message: "from the database"}}, nil
}

func (f *fakeLogHistory) LogCounters(_ context.Context, allowed map[string]bool, from, to time.Time) ([]domain.LogCounters, error) {
	f.allowed, f.from, f.to = allowed, from, to
	if f.fail {
		return nil, errors.New("database is down")
	}
	return []domain.LogCounters{{NodeID: "node-01", From: from, To: to, Counts: map[string]int{"err": 9}}}, nil
}

func (f *fakeLogHistory) LogRetention() time.Duration { return 14 * 24 * time.Hour }

type logAnswer struct {
	Items              []json.RawMessage `json:"items"`
	Source             string            `json:"source"`
	HistoryDays        int               `json:"historyDays"`
	HistoryUnavailable bool              `json:"historyUnavailable"`
}

func readLogAnswer(t *testing.T, handler http.Handler, target string) logAnswer {
	t.Helper()
	var answer logAnswer
	if err := json.Unmarshal([]byte(getBody(t, handler, target)), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// With a database, a date range is read from it, as far back as it keeps.
func TestLogRangeReadsTheHistory(t *testing.T) {
	history := &fakeLogHistory{}
	handler, _, nodeID, _ := logHandlerWith(t, history)
	from, to := "2026-12-01T00:00:00Z", "2026-12-03T00:00:00Z"
	for _, path := range []string{"/api/v1/logs/lines", "/api/v1/logs/counters"} {
		answer := readLogAnswer(t, handler, path+"?nodeId="+nodeID+"&from="+from+"&to="+to)
		if answer.Source != "history" || answer.HistoryDays != 14 || len(answer.Items) != 1 {
			t.Fatalf("%s: %+v, want one item from a 14-day history", path, answer)
		}
		if history.from.Format(time.RFC3339) != from || history.to.Format(time.RFC3339) != to || !history.allowed[nodeID] || len(history.allowed) != 1 {
			t.Fatalf("%s asked the history for %v..%v on %v", path, history.from, history.to, history.allowed)
		}
	}
	// Minutes reach past the day memory holds.
	readLogAnswer(t, handler, "/api/v1/logs/lines?minutes=10080")
	if got := history.to.Sub(history.from) - domain.ClockSkewTolerance; got != 7*24*time.Hour {
		t.Fatalf("a week asked for %v", got)
	}
	getStatus := func(target string) int {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	if code := getStatus("/api/v1/logs/lines?from=" + to + "&to=" + from); code != http.StatusBadRequest {
		t.Fatalf("a reversed range answered %d, want 400", code)
	}
}

// A database that cannot answer leaves what memory holds, and says so.
func TestLogRangeFallsBackToMemoryWhenTheHistoryFails(t *testing.T) {
	handler, agentID, nodeID, credential := logHandlerWith(t, &fakeLogHistory{fail: true})
	now := time.Now().UTC()
	body := `{"nodeId":"` + nodeID + `","to":"` + now.Format(time.RFC3339) + `","counters":{"err":1},"lines":[{"at":"` + now.Format(time.RFC3339) + `","priority":3,"unit":"kernel","message":"held in memory"}]}`
	if code := postLogs(t, handler, agentID, credential, body); code != http.StatusAccepted {
		t.Fatalf("ingest status %d", code)
	}
	answer := readLogAnswer(t, handler, "/api/v1/logs/lines?minutes=60")
	if answer.Source != "memory" || !answer.HistoryUnavailable || len(answer.Items) != 1 || !strings.Contains(string(answer.Items[0]), "held in memory") {
		t.Fatalf("fallback = %+v", answer)
	}
}

// Without a database a range is cut from memory, and nothing claims a history.
func TestLogRangeWithoutHistoryReadsMemory(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	now := time.Now().UTC()
	for _, at := range []time.Time{now.Add(-3 * time.Hour), now.Add(-30 * time.Minute)} {
		body := `{"nodeId":"` + nodeID + `","to":"` + at.Format(time.RFC3339) + `","counters":{"err":1},"lines":[{"at":"` + at.Format(time.RFC3339) + `","priority":3,"unit":"kernel","message":"at ` + at.Format(time.RFC3339) + `"}]}`
		if code := postLogs(t, handler, agentID, credential, body); code != http.StatusAccepted {
			t.Fatalf("ingest status %d", code)
		}
	}
	window := "from=" + now.Add(-4*time.Hour).Format(time.RFC3339) + "&to=" + now.Add(-2*time.Hour).Format(time.RFC3339)
	for _, path := range []string{"/api/v1/logs/lines", "/api/v1/logs/counters"} {
		answer := readLogAnswer(t, handler, path+"?"+window)
		if answer.Source != "memory" || answer.HistoryDays != 0 || len(answer.Items) != 1 {
			t.Fatalf("%s: %+v, want the one item inside the range from memory", path, answer)
		}
	}
}

// A node's clock cannot keep a line past the retention: a line's time is held
// between a day before its window and the server's clock. Its unit, repeat
// and the window's counts are held to what the history stores.
func TestLogIngestHoldsLinesToBelievableValues(t *testing.T) {
	handler, agentID, nodeID, credential := logHandler(t)
	now := time.Now().UTC()
	body := `{"nodeId":"` + nodeID + `","to":"` + now.Format(time.RFC3339) + `","counters":{"err":1099511627776},"dropped":-5,"lines":[` +
		`{"at":"2099-01-01T00:00:00Z","priority":3,"unit":"` + strings.Repeat("u", 5000) + `","message":"from the future","repeat":1099511627776}]}`
	if code := postLogs(t, handler, agentID, credential, body); code != http.StatusAccepted {
		t.Fatalf("ingest status %d", code)
	}
	var lines []domain.LogLine
	for _, raw := range readLogAnswer(t, handler, "/api/v1/logs/lines?minutes=1440").Items {
		var line domain.LogLine
		if err := json.Unmarshal(raw, &line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if len(lines) != 1 || lines[0].Message != "from the future" {
		t.Fatalf("lines = %+v, want the future line held to now", lines)
	}
	if line := lines[0]; line.At.After(now.Add(domain.ClockSkewTolerance+time.Second)) || len(line.Unit) != logUnitMaxLength || line.Repeat != math.MaxInt32 {
		t.Fatalf("line at %v, unit of %d bytes, repeat %d", line.At, len(line.Unit), line.Repeat)
	}
	counters := getBody(t, handler, "/api/v1/logs/counters?minutes=60")
	if !strings.Contains(counters, `"err":2147483647`) || strings.Contains(counters, `"dropped"`) {
		t.Fatalf("counters = %s, want err held at the ceiling and no negative drops", counters)
	}
}
