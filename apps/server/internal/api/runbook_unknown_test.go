package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// stepRestart is the action every recovery turns on, and the one whose outcome
// has to be known before anything reads as recovered.
const stepRestart = `{"name":"Restart it","operation":"service.restart","parameters":{"service":"sshd"}}`

// What an agent reports when its ledger holds a start for the step and no
// finish: the host may carry the change, and it may not, and this agent cannot
// tell. The server's half of that contract is the whole of this file.
//
// The completion goes through the real agent route rather than the store,
// because the body is the contract and readJSON refuses a field the server
// does not know.
func (f *engineFixture) report(runID string, index int, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	current := f.read(runID)
	operation := current.Steps[index].OperationID
	if operation == "" {
		f.t.Fatalf("step %d holds no operation; it is %s", index, current.Steps[index].Status)
	}
	if _, ok := f.memory.ClaimOperation(engineNode); !ok {
		f.t.Fatalf("no operation was there for the node to claim")
	}
	answer := f.agentCall(http.MethodPut, "/api/v1/agents/agent-01/operations/"+operation, body, "")
	f.server.advanceRun(f.t.Context(), runID)
	return answer
}

// A step the agent cannot account for is not a step that failed and not a step
// that did not run. The engine records it as unknown, hands the run to a
// person, and sends nothing else to the host.
func TestAStepTheAgentCannotAccountForLeavesTheRunToAPerson(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.procedure("high", stepRestart, stepStatus), "alice")
	if answer := f.report(run.ID, 0, `{"status":"failed","result":"","error":"`+
		`this agent recorded that it started this step and never recorded how it ended","repeat":true,"outcomeUnknown":true}`); answer.Code != http.StatusOK {
		t.Fatalf("the completion was refused: %d %s", answer.Code, answer.Body.String())
	}

	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepUnknown {
		t.Fatalf("the step is %s, want unknown: %q", after.Steps[0].Status, after.Steps[0].Error)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("the run is %s, want needs_person", after.Status)
	}
	// Nothing goes to the host after it: not the step again, not the step
	// after it.
	if after.Steps[1].Status == domain.RunStepDispatched || after.Steps[1].OperationID != "" {
		t.Errorf("the procedure carried on past a step nobody can account for: %+v", after.Steps[1])
	}
	if !containsEvent(f, run.ID, "step-unknown") {
		t.Error("the record does not say the step's outcome is unknown")
	}
}

// A declared undo does not run on an outcome nobody knows. An undo is an
// action, and running one against a host that may never have been touched is
// the same wager as running the step again -- it is what a person is asked
// about.
func TestAnUnknownOutcomeDoesNotRunTheStepsUndo(t *testing.T) {
	f := newEngineFixture(t)
	step := `{"name":"Restart it","operation":"service.restart","parameters":{"service":"sshd"},` +
		`"onFailure":"undo","undoOperation":"service.status","undoParameters":{"service":"sshd"}}`
	run := f.start(f.procedure("high", step), "alice")
	f.report(run.ID, 0, `{"status":"failed","result":"","error":"nobody knows","repeat":true,"outcomeUnknown":true}`)

	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson || after.Steps[0].Status != domain.RunStepUnknown {
		t.Fatalf("run %s, step %s: an unknown outcome went down the failure policy", after.Status, after.Steps[0].Status)
	}
	if _, ok := f.memory.ClaimOperation(engineNode); ok {
		t.Error("the undo was sent to the host for a step that may never have run")
	}
}

// The same report with a status of succeeded is refused. "It worked, and
// nobody knows whether it worked" is not a sentence the engine has a reading
// for, and accepting it would record a recovery on the strength of it.
func TestAnOutcomeNobodyKnowsCannotBeReportedAsSuccess(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.procedure("high", stepRestart), "alice")
	answer := f.report(run.ID, 0, `{"status":"succeeded","result":"nginx restarted","error":"","repeat":true,"outcomeUnknown":true}`)
	// Refused for what it says, not for a field the server does not know: a
	// server that refuses the whole body because "outcomeUnknown" is new to it
	// refuses every completion a current agent sends.
	if answer.Code != http.StatusBadRequest || !strings.Contains(answer.Body.String(), "invalid_status") {
		t.Fatalf("the completion answered %d %s", answer.Code, answer.Body.String())
	}
	if after := f.read(run.ID); after.Steps[0].Status == domain.RunStepSucceeded {
		t.Errorf("the step was recorded as done: %+v", after.Steps[0])
	}
}

// containsEvent says whether the run's record holds an event by name.
func containsEvent(f *engineFixture, runID, name string) bool {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+runID+"/timeline", "alice", "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("reading the record -> %d %s", code, raw)
	}
	return strings.Contains(raw, `"`+name+`"`)
}
