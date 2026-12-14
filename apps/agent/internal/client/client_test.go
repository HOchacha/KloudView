package client

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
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

	client := New(server.URL, "test-token", "0.1.0", false, false)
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
		{false, false, []string{"inventory", "metrics"}},
		{true, false, []string{"inventory", "metrics", "terminal"}},
		{false, true, []string{"inventory", "metrics", "logs"}},
		{true, true, []string{"inventory", "metrics", "terminal", "logs"}},
	} {
		got := New("http://localhost", "token", "0.1.0", want.terminal, want.logs).capabilities()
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
		response, err := New(serve(t, body).URL, "", "0.1.0", false, false).Heartbeat("agent-1", "node-1", inventory.Host{Hostname: "node-1"})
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
		if err := endpoint.call(New(serve(t, paddedBody(endpoint.fields, endpoint.limit)).URL, "token", "0.1.0", false, false)); err != nil {
			t.Fatalf("%s at the limit: %v", endpoint.name, err)
		}
		if err := endpoint.call(New(serve(t, paddedBody(endpoint.fields, endpoint.limit+1)).URL, "token", "0.1.0", false, false)); err == nil {
			t.Fatalf("%s one byte past the limit was accepted", endpoint.name)
		}
	}
}
