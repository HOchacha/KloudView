package client

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
	"github.com/kloudview/kloudview/apps/agent/internal/metrics"
	"github.com/kloudview/kloudview/apps/agent/internal/probe"
)

func TestEnrollmentIncludesProtocolVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["protocolVersion"] != protocolVersion {
			t.Fatalf("protocolVersion = %v", payload["protocolVersion"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"agent":{"id":"agent-node-01","nodeId":"node-node-01"},"credential":"credential"}`))
	}))
	defer server.Close()

	client := New(server.URL, "test-token", "0.1.0", false, false, Trust{})
	agentID, nodeID, err := client.Enroll(inventory.Host{Hostname: "node-01"})
	if err != nil {
		t.Fatal(err)
	}
	if agentID != "agent-node-01" || nodeID != "node-node-01" {
		t.Fatalf("agent = %s, node = %s", agentID, nodeID)
	}
}

// The fleet view reports these as what the node is collecting, so every
// enabled collection has to appear.
func TestCapabilitiesNameEveryRunningCollection(t *testing.T) {
	for _, want := range []struct {
		terminal, logs bool
		capabilities   []string
	}{
		{false, false, []string{"inventory", "metrics", "services", "protection"}},
		{true, false, []string{"inventory", "metrics", "services", "protection", "terminal"}},
		{false, true, []string{"inventory", "metrics", "services", "protection", "logs"}},
		{true, true, []string{"inventory", "metrics", "services", "protection", "terminal", "logs"}},
	} {
		got := New("http://localhost", "token", "0.1.0", want.terminal, want.logs, Trust{}).capabilities()
		if len(got) != len(want.capabilities) {
			t.Fatalf("terminal=%v logs=%v: capabilities = %v, want %v", want.terminal, want.logs, got, want.capabilities)
		}
		for i, name := range want.capabilities {
			if got[i] != name {
				t.Fatalf("terminal=%v logs=%v: capabilities = %v, want %v", want.terminal, want.logs, got, want.capabilities)
			}
		}
	}
}

func TestRequiresEnrollment(t *testing.T) {
	if !RequiresEnrollment(&HTTPError{StatusCode: http.StatusUnauthorized}) {
		t.Fatal("unauthorized response must require enrollment")
	}
	if RequiresEnrollment(&HTTPError{StatusCode: http.StatusInternalServerError}) {
		t.Fatal("server failure must preserve the current identity")
	}
	if RequiresEnrollment(errors.New("network unavailable")) {
		t.Fatal("network failure must preserve the current identity")
	}
}

// paddedBody is a JSON object of exactly size bytes: fields, then padding in
// a field the agent does not read.
func paddedBody(fields string, size int) string {
	prefix := `{` + fields + `,"padding":"`
	return prefix + strings.Repeat("x", size-len(prefix)-2) + `"}`
}

func serve(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// Production talks plain http, so whoever answers picks the body. A
// heartbeat response past the limit fails the heartbeat, and the agent
// keeps the collection config it had: nothing of the response is applied.
func TestHeartbeatPastTheLimitKeepsThePreviousConfig(t *testing.T) {
	config := func(version, key string) string {
		return `"config":{"schema":1,"version":"` + version + `","sysctl":{"keys":["` + key + `"]}}`
	}
	applied := &probe.Applied{}
	applied.Apply([]byte(`{"schema":1,"version":"aaaaaaaaaaaaaaaa","sysctl":{"keys":["vm.swappiness"]}}`))

	// The agent's loop applies a config only from a heartbeat that succeeded.
	beat := func(body string) error {
		response, err := New(serve(t, body).URL, "", "0.1.0", false, false, Trust{}).Heartbeat("agent-1", "node-1", inventory.Host{Hostname: "node-1"})
		if err != nil {
			if len(response.Config) > 0 {
				t.Fatal("a failed heartbeat returned a config")
			}
			return err
		}
		applied.Apply(response.Config)
		return nil
	}

	if err := beat(paddedBody(config("bbbbbbbbbbbbbbbb", "net.core.somaxconn"), agentResponseLimit+1)); err == nil {
		t.Fatal("a heartbeat response one byte past the limit was accepted")
	} else if RequiresEnrollment(err) {
		t.Fatal("an oversized response must not make the agent enroll again")
	}
	if got := applied.Config; got.Version != "aaaaaaaaaaaaaaaa" || len(got.Sysctl.Keys) != 1 || got.Sysctl.Keys[0] != "vm.swappiness" {
		t.Fatalf("config after an oversized heartbeat = %+v, want the previous one", got)
	}

	if err := beat(paddedBody(config("cccccccccccccccc", "net.core.somaxconn"), agentResponseLimit)); err != nil {
		t.Fatalf("a heartbeat response at the limit: %v", err)
	}
	if got := applied.Config; got.Version != "cccccccccccccccc" || got.Sysctl.Keys[0] != "net.core.somaxconn" {
		t.Fatalf("config after a heartbeat at the limit = %+v, want the new one", got)
	}
}

// The agent claims it can run a recovery procedure only while its ledger of
// finished steps is open. The server reads the capability as "this host will
// not run a step twice", which an agent with nowhere to record what it ran
// cannot promise.
func TestRunbookIsAdvertisedOnlyWhileTheLedgerIsOpen(t *testing.T) {
	for _, flags := range everyConfiguration() {
		got := flags.client().capabilities()
		if slices.Contains(got, "runbook") != flags.runbook {
			t.Errorf("%+v advertises %v", flags, got)
		}
	}
}

// A claimed step carries the key that makes it answerable twice, and the
// completion says whether this answer came from the ledger instead of from the
// host.
func TestAClaimCarriesItsKeyAndACompletionSaysIfItIsARepeat(t *testing.T) {
	wanted := strings.Repeat("ab", 16)
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"operation-1","type":"service.restart","idempotencyKey":"` + wanted + `","parameters":{"service":"nginx"}}`))
			return
		}
		body = nil
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	c := New(server.URL, "token", "0.1.0", false, false, Trust{})
	operation, err := c.ClaimOperation("agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if operation.IdempotencyKey != wanted {
		t.Fatalf("the claimed step carried key %q, want %q", operation.IdempotencyKey, wanted)
	}
	for _, repeat := range []bool{true, false} {
		if err := c.CompleteOperation("agent-1", operation.ID, "succeeded", "nginx restarted", "", repeat, false); err != nil {
			t.Fatal(err)
		}
		if body["repeat"] != repeat {
			t.Errorf("completion body = %v, want repeat %v", body, repeat)
		}
		if body["status"] != "succeeded" || body["result"] != "nginx restarted" || body["error"] != "" {
			t.Errorf("completion body = %v", body)
		}
	}
}

// An operation created outside the engine carries no key at all, and the agent
// has to read that as "no key", not as a key it could record under.
func TestAClaimWithNoKeyDecodesAsNoKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"operation-1","type":"inventory.refresh"}`))
	}))
	defer server.Close()
	operation, err := New(server.URL, "token", "0.1.0", false, false, Trust{}).ClaimOperation("agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if operation.IdempotencyKey != "" {
		t.Fatalf("an operation with no key decoded as %q", operation.IdempotencyKey)
	}
}

func TestEveryResponseIsReadUpToItsLimit(t *testing.T) {
	for _, endpoint := range []struct {
		name   string
		fields string
		limit  int
		call   func(*Client) error
	}{
		{"enrollment", `"agent":{"id":"agent-1","nodeId":"node-1"},"credential":"c"`, agentResponseLimit, func(c *Client) error {
			_, _, err := c.Enroll(inventory.Host{Hostname: "node-1"})
			return err
		}},
		{"operation claim", `"id":"operation-1","type":"service.status"`, operationResponseLimit, func(c *Client) error {
			operation, err := c.ClaimOperation("agent-1")
			if err == nil && operation.ID != "operation-1" {
				t.Fatalf("operation = %+v", operation)
			}
			return err
		}},
		{"terminal command claim", `"id":"command-1","command":"uptime"`, terminalCommandResponseLimit, func(c *Client) error {
			command, err := c.ClaimTerminalCommand("agent-1")
			if err == nil && command.Command != "uptime" {
				t.Fatalf("command = %+v", command)
			}
			return err
		}},
	} {
		if err := endpoint.call(New(serve(t, paddedBody(endpoint.fields, endpoint.limit)).URL, "token", "0.1.0", false, false, Trust{})); err != nil {
			t.Fatalf("%s at the limit: %v", endpoint.name, err)
		}
		if err := endpoint.call(New(serve(t, paddedBody(endpoint.fields, endpoint.limit+1)).URL, "token", "0.1.0", false, false, Trust{})); err == nil {
			t.Fatalf("%s one byte past the limit was accepted", endpoint.name)
		}
	}
}

// A metrics request carries the instant its readings were taken, so one sent
// late, after an outage, lands where it belongs in the charts. It goes to the
// agent the sender is now, since re-enrolling can change the agent's ID.
func TestAKeptMetricRequestCarriesItsReadingTime(t *testing.T) {
	taken := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	var path string
	var payload struct {
		ResourceID string    `json:"resourceId"`
		Timestamp  time.Time `json:"timestamp"`
		CPU        float64   `json:"cpu"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	request := MetricRequest("node-node-01", taken, metrics.Sample{CPU: 42}, "")
	if err := New(server.URL, "", "0.1.0", false, false, Trust{}).Send("agent-new", request); err != nil {
		t.Fatal(err)
	}
	if path != "/api/v1/agents/agent-new/metrics" || payload.ResourceID != "node-node-01" || !payload.Timestamp.Equal(taken) || payload.CPU != 42 {
		t.Fatalf("server got %s %+v, want the reading from %v for agent-new", path, payload, taken)
	}
}

// A failure worth keeping a request for is one where the server never judged
// it; a refusal of the request itself is final.
func TestRetryableSeparatesAnAbsentServerFromARefusal(t *testing.T) {
	for _, c := range []struct {
		status int
		want   bool
	}{
		{http.StatusBadGateway, true}, {http.StatusServiceUnavailable, true}, {http.StatusInternalServerError, true},
		{http.StatusUnauthorized, true}, {http.StatusTooManyRequests, true},
		{http.StatusBadRequest, false}, {http.StatusForbidden, false}, {http.StatusNotFound, false}, {http.StatusRequestEntityTooLarge, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(c.status) }))
		err := New(server.URL, "", "0.1.0", false, false, Trust{}).Send("agent", MetricRequest("node", time.Now(), metrics.Sample{}, ""))
		server.Close()
		if got := Retryable(err); got != c.want {
			t.Errorf("status %d: retryable = %v, want %v", c.status, got, c.want)
		}
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if err := New(server.URL, "", "0.1.0", false, false, Trust{}).Send("agent", MetricRequest("node", time.Now(), metrics.Sample{}, "")); !Retryable(err) {
		t.Errorf("an unreachable server is not retryable: %v", err)
	}
}
