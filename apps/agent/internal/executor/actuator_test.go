package executor

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/agent/internal/actuator"
	"github.com/kloudview/kloudview/apps/agent/internal/client"
)

// serveFakeActuator answers one request per connection with whatever answer the
// test gave it, and records what it was asked.
func serveFakeActuator(t *testing.T, answer actuator.Response) (*actuator.Client, *[]actuator.Request) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	asked := &[]actuator.Request{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var request actuator.Request
			if err := json.NewDecoder(conn).Decode(&request); err == nil {
				*asked = append(*asked, request)
			}
			answer.Protocol = actuator.Protocol
			raw, _ := json.Marshal(answer)
			_, _ = conn.Write(append(raw, '\n'))
			_ = conn.Close()
		}
	}()
	return actuator.NewClient(path), asked
}

const stepKey = "0123456789abcdef0123456789abcdef"

// A restart goes through the helper where there is one. The agent account
// cannot restart anything itself.
func TestRestartGoesThroughTheActuator(t *testing.T) {
	helper, asked := serveFakeActuator(t, actuator.Response{
		Status: actuator.StatusSucceeded, Outcome: "restarted",
		Facts: map[string]string{"outcome": "restarted", "activeState": "active"},
	})
	runner := New([]string{"kv-dract-target.service"}).WithActuator(helper)
	result, err := runner.Run(client.Operation{
		ID: "op-1", RunID: "run-1", Type: "service.restart", IdempotencyKey: stepKey,
		Parameters: map[string]string{"service": "kv-dract-target.service"},
	})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if !strings.Contains(result, "outcome=restarted") || !strings.Contains(result, "activeState=active") {
		t.Fatalf("result = %q", result)
	}
	if len(*asked) != 1 {
		t.Fatalf("the helper was asked %d times", len(*asked))
	}
	request := (*asked)[0]
	if request.Action != actuator.ActionServiceRestart || request.Key != stepKey || request.RunID != "run-1" || request.StepID != "op-1" {
		t.Fatalf("request = %+v", request)
	}
	// The server says "service" and the helper says "unit".
	var parameters map[string]string
	if err := json.Unmarshal(request.Parameters, &parameters); err != nil {
		t.Fatalf("parameters: %v", err)
	}
	if parameters["unit"] != "kv-dract-target.service" {
		t.Fatalf("parameters = %v", parameters)
	}
}

// Every other action needs the helper, and a host without one is told what to
// install rather than given an error about a socket.
func TestActionsThatNeedTheActuatorSayWhatToInstall(t *testing.T) {
	runner := New([]string{"kv-dract-target.service"})
	for _, operation := range []client.Operation{
		{Type: "service.start", Parameters: map[string]string{"service": "kv-dract-target.service"}},
		{Type: "service.fence", Parameters: map[string]string{"service": "kv-dract-target.service"}},
		{Type: "service.unfence", Parameters: map[string]string{"service": "kv-dract-target.service"}},
		{Type: "postgres.promote", Parameters: map[string]string{"cluster": "pg-main", "systemIdentifier": "7312345678901234567"}},
		{Type: "vip.add", Parameters: map[string]string{"vip": "pg-vip"}},
		{Type: "vip.remove", Parameters: map[string]string{"vip": "pg-vip"}},
	} {
		_, err := runner.Run(operation)
		if err == nil {
			t.Errorf("%s was carried out with no actuator", operation.Type)
			continue
		}
		if !strings.Contains(err.Error(), "--actuator") {
			t.Errorf("%s: the refusal does not say what to install: %v", operation.Type, err)
		}
	}
}

// A host that gave the agent root goes on restarting services without the
// helper, so an install from before the actuator existed keeps working.
func TestRestartWithoutAnActuatorStillUsesSystemctl(t *testing.T) {
	runner := New([]string{"kv-dract-nothing.service"})
	// The unit does not exist, so systemctl fails -- which is the point: the
	// call was made rather than refused for want of a helper.
	_, err := runner.Run(client.Operation{Type: "service.restart", Parameters: map[string]string{"service": "kv-dract-nothing.service"}})
	if err != nil && strings.Contains(err.Error(), "--actuator") {
		t.Fatalf("the fall-back path was not taken: %v", err)
	}
}

// The agent's own allow list still applies to the actions that name a unit. A
// host whose list was narrowed has said something.
func TestTheAgentAllowListStillApplies(t *testing.T) {
	helper, asked := serveFakeActuator(t, actuator.Response{Status: actuator.StatusSucceeded})
	runner := New([]string{"kv-dract-target.service"}).WithActuator(helper)
	for _, operationType := range []string{"service.restart", "service.start", "service.fence", "service.unfence"} {
		_, err := runner.Run(client.Operation{
			Type: operationType, IdempotencyKey: stepKey,
			Parameters: map[string]string{"service": "sshd.service"},
		})
		if err == nil || err.Error() != "service not allowed" {
			t.Errorf("%s on an unlisted unit: %v", operationType, err)
		}
	}
	if len(*asked) != 0 {
		t.Fatalf("the helper was asked about an unlisted unit: %v", *asked)
	}
}

// A refusal from the helper is an error the engine can read, and it says the
// refusal came from the host rather than from the agent.
func TestARefusalFromTheActuatorNamesItself(t *testing.T) {
	helper, _ := serveFakeActuator(t, actuator.Response{
		Status: actuator.StatusRefused,
		Reason: "/etc/kloudview/actions.json does not declare \"fence\" on kv-dract-target.service",
	})
	runner := New([]string{"kv-dract-target.service"}).WithActuator(helper)
	_, err := runner.Run(client.Operation{
		Type: "service.fence", IdempotencyKey: stepKey,
		Parameters: map[string]string{"service": "kv-dract-target.service"},
	})
	if err == nil || !strings.Contains(err.Error(), "actions.json") {
		t.Fatalf("err = %v", err)
	}
}

// An outcome nobody knows travels as one, so the engine hands it to a person
// instead of anything retrying it.
func TestAnUnknownOutcomeTravelsAsUnknown(t *testing.T) {
	helper, _ := serveFakeActuator(t, actuator.Response{
		Status: actuator.StatusUnknown, Repeat: true,
		Reason: "this actuator recorded that it started service.fence and never recorded how it ended",
	})
	runner := New([]string{"kv-dract-target.service"}).WithActuator(helper)
	_, err := runner.Run(client.Operation{
		Type: "service.fence", IdempotencyKey: stepKey,
		Parameters: map[string]string{"service": "kv-dract-target.service"},
	})
	var unknown actuator.Unknown
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %#v", err)
	}
}

// A helper that is not there is not an unknown outcome: nothing was sent.
func TestAnAbsentSocketIsNotAnUnknownOutcome(t *testing.T) {
	helper := actuator.NewClient(filepath.Join(t.TempDir(), "missing.sock"))
	runner := New([]string{"kv-dract-target.service"}).WithActuator(helper)
	_, err := runner.Run(client.Operation{
		Type: "service.fence", IdempotencyKey: stepKey,
		Parameters: map[string]string{"service": "kv-dract-target.service"},
	})
	var unknown actuator.Unknown
	if err == nil || errors.As(err, &unknown) {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(err.Error(), "nothing was done") {
		t.Fatalf("err = %v", err)
	}
}

// Installed is what decides the capability, and so what decides whether the
// server sends this node a procedure that needs the helper.
func TestInstalledIsASocketAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	if actuator.NewClient(filepath.Join(dir, "missing.sock")).Installed() {
		t.Error("a path with nothing on it read as installed")
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if actuator.NewClient(plain).Installed() {
		t.Error("a plain file read as installed")
	}
	socket := filepath.Join(dir, "a.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	if !actuator.NewClient(socket).Installed() {
		t.Error("a socket did not read as installed")
	}
}
