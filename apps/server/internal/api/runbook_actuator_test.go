package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The actions a recovery needs and the host cannot do by itself. The agent
// runs as an unprivileged account with NoNewPrivileges=true, so the whole of
// this group goes through the privileged helper on the host, and a node
// without one is refused before the run rather than part way through it.

const (
	stepFence = `{"name":"Hold it down","operation":"service.fence","parameters":{"service":"sshd"},` +
		`"onFailure":"undo","undoOperation":"service.unfence","undoParameters":{"service":"sshd"}}`
	stepPromote = `{"name":"Promote the standby","operation":"postgres.promote",` +
		`"parameters":{"cluster":"core-banking","systemIdentifier":"7312345678901234567"}}`
	stepVIPAdd = `{"name":"Move the address","operation":"vip.add","parameters":{"vip":"core-banking"},` +
		`"onFailure":"undo","undoOperation":"vip.remove","undoParameters":{"vip":"core-banking"}}`
	stepStart = `{"name":"Start it","operation":"service.start","parameters":{"service":"sshd"}}`
)

func fullCapabilities() []string {
	return []string{"inventory", "metrics", "services", domain.RunbookCapability, domain.RunbookSafeCapability, domain.ActuatorCapability}
}

// ---- what a procedure may hold ----

// Every action that changes something is high risk. Risk is what the console
// shows an approver above the steps, so a procedure that holds a bank's
// database down must not be storable as a low-risk one.
func TestEveryActionThatChangesSomethingIsHighRisk(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	for _, step := range []string{stepFence, stepPromote, stepVIPAdd, stepStart} {
		body := fmt.Sprintf(`{"name":"Procedure %d","risk":"low","steps":[%s]}`, len(step), step)
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", body))
		if code != http.StatusBadRequest {
			t.Errorf("a low-risk procedure holding %s was stored: %d %s", step, code, raw)
			continue
		}
		if !strings.Contains(raw, "high risk") {
			t.Errorf("the refusal does not say what is wrong: %s", raw)
		}
	}
}

// A promote cannot be an undo. A cluster that has accepted writes cannot be
// put back, so offering one as an undo would be offering something this
// product cannot do.
func TestAPromoteCannotBeAnUndo(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	step := `{"name":"Hold it down","operation":"service.fence","parameters":{"service":"sshd"},` +
		`"onFailure":"undo","undoOperation":"postgres.promote","undoParameters":{"cluster":"core-banking","systemIdentifier":"7312345678901234567"}}`
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "",
		fmt.Sprintf(`{"name":"Promote as an undo","risk":"high","steps":[%s]}`, step)))
	if code != http.StatusBadRequest {
		t.Fatalf("a promote was stored as an undo: %d %s", code, raw)
	}
	if !strings.Contains(raw, "accepted writes") {
		t.Errorf("the refusal does not say why: %s", raw)
	}
}

// A fence undone by an unfence, and an address undone by removing it, are the
// two pairs the engine has. Both store.
func TestTheUndoPairsStore(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	// A fence and an address move each need an approval before them, and the
	// address move needs a fence as well.
	for _, steps := range [][]string{{stepApprove, stepFence}, {stepApprove, stepFence, stepVIPAdd}} {
		id := f.procedure("high", steps...)
		if id == "" {
			t.Fatalf("%v did not store", steps)
		}
	}
}

// A promote has to name the system identifier it expects. The host reads the
// cluster's own and refuses a mismatch, which is what keeps a promote off a
// database that is not the one the procedure was written for; a procedure
// that names none could never be checked.
func TestAPromoteWithoutASystemIdentifierIsRefused(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	// Approved and fenced, so the parameters are all there is to refuse.
	for _, parameters := range []string{
		`{"cluster":"core-banking"}`,
		`{"cluster":"core-banking","systemIdentifier":""}`,
		`{"cluster":"core-banking","systemIdentifier":"not-a-number"}`,
	} {
		step := fmt.Sprintf(`{"name":"Promote","operation":"postgres.promote","parameters":%s}`, parameters)
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "",
			fmt.Sprintf(`{"name":"Promote %d","risk":"high","steps":[%s,%s,%s]}`, len(parameters), stepApprove, stepPowerFence, step)))
		if code != http.StatusBadRequest {
			t.Errorf("%s was stored: %d %s", parameters, code, raw)
		}
	}
}

// A declared entry's name is matched against the host's own file, so a value
// that could never be an entry there is refused when the procedure is written.
func TestANameThatCouldNeverBeADeclaredEntryIsRefused(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	// Approved and fenced, so the parameters are all there is to refuse.
	for _, step := range []string{
		`{"name":"Move it","operation":"vip.add","parameters":{"vip":"Core Banking"}}`,
		`{"name":"Move it","operation":"vip.add","parameters":{"vip":""}}`,
		`{"name":"Move it","operation":"vip.add","parameters":{"vip":"../../etc/passwd"}}`,
		`{"name":"Promote","operation":"postgres.promote","parameters":{"cluster":"Core Banking","systemIdentifier":"7312345678901234567"}}`,
	} {
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "",
			fmt.Sprintf(`{"name":"Procedure %d","risk":"high","steps":[%s,%s,%s]}`, len(step), stepApprove, stepPowerFence, step)))
		if code != http.StatusBadRequest {
			t.Errorf("%s was stored: %d %s", step, code, raw)
		}
	}
}

// No action carries free text. A parameter key the action does not take is
// refused when the procedure is stored, so a command cannot travel to a host
// inside a procedure that otherwise reads as ordinary.
func TestNoNewActionCarriesAKeyItDoesNotTake(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	// Approved and fenced, so the parameters are all there is to refuse.
	for _, step := range []string{
		`{"name":"Hold it","operation":"service.fence","parameters":{"service":"sshd","command":"rm -rf /"}}`,
		`{"name":"Move it","operation":"vip.add","parameters":{"vip":"core-banking","address":"192.0.2.1/24"}}`,
		`{"name":"Move it","operation":"vip.add","parameters":{"vip":"core-banking","interface":"eth0"}}`,
		`{"name":"Promote","operation":"postgres.promote","parameters":{"cluster":"core-banking","systemIdentifier":"7312345678901234567","dataDirectory":"/var/lib/pgsql"}}`,
	} {
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "",
			fmt.Sprintf(`{"name":"Procedure %d","risk":"high","steps":[%s,%s,%s]}`, len(step), stepApprove, stepPowerFence, step)))
		if code != http.StatusBadRequest {
			t.Errorf("%s was stored: %d %s", step, code, raw)
		}
	}
}

// ---- what refuses a start ----

// A host with no privileged helper is refused before anything runs, and the
// refusal names the host, the actions it cannot carry out, and what to
// install.
func TestAHostWithoutTheActuatorIsRefusedBeforeTheRunStarts(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services", domain.RunbookCapability, domain.RunbookSafeCapability)
	id := f.procedure("high", stepApprove, stepFence)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"the standby has to take over"}`, id, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("a node with no actuator accepted the procedure: %d %s", code, raw)
	}
	for _, want := range []string{engineNode, "actuator_missing", "service.fence", "--actuator", "docs/actuator.md"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the refusal does not say %q: %s", want, raw)
		}
	}
	// Nothing was written: the node is free for a procedure once the helper
	// is installed.
	held, err := f.runs.RunsHoldingTarget(context.Background(), engineNode)
	if err != nil || len(held) != 0 {
		t.Errorf("a refused start left %d runs behind (%v)", len(held), err)
	}
}

// Every action that needs the helper is named, so an operator fixes the host
// once rather than being told about one action at a time.
func TestTheRefusalNamesEveryActionThatNeedsTheHelper(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services", domain.RunbookCapability, domain.RunbookSafeCapability)
	id := f.procedure("high", stepApprove, stepFence, stepPromote, stepVIPAdd)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"the standby has to take over"}`, id, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("a node with no actuator accepted the procedure: %d %s", code, raw)
	}
	for _, want := range []string{"actuator_missing", "service.fence", "service.unfence", "postgres.promote", "vip.add", "vip.remove"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the refusal does not name %s: %s", want, raw)
		}
	}
}

// A procedure that only restarts is not refused for want of the helper. A
// host installed before it existed, where the agent was given root, still
// restarts services, and refusing those hosts would break what works today.
func TestARestartOnlyProcedureIsNotRefusedForWantOfTheHelper(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services", domain.RunbookCapability, domain.RunbookSafeCapability)
	id := f.procedure("high", `{"name":"Restart it","operation":"service.restart","parameters":{"service":"sshd"}}`)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"the gateway is down"}`, id, engineNode)))
	if code != http.StatusCreated {
		t.Fatalf("a restart was refused on a host with no actuator: %d %s", code, raw)
	}
}

// With the helper, the procedure starts.
func TestWithTheActuatorTheProcedureStarts(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	run := f.start(f.procedure("high", stepApprove, stepFence), "alice")
	if run.ID == "" {
		t.Fatal("the run was not created")
	}
}

// The dry run says the same thing as the start, so an operator finds out
// before they ask rather than after.
func TestTheDryRunSaysTheHostHasNoActuator(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services", domain.RunbookCapability, domain.RunbookSafeCapability)
	// The fence is the server's own, so the promote is the only step here that
	// needs the helper.
	id := f.procedure("high", stepApprove, stepPowerFence, stepPromote)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/plan", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q]}`, id, engineNode)))
	if code != http.StatusOK {
		t.Fatalf("dry run -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "actuator_missing") || !strings.Contains(raw, "--actuator") {
		t.Errorf("the dry run does not say the host has no actuator: %s", raw)
	}
}

// Every verb is held to the node's allow list, not only the restart. A node
// whose list does not name a unit will not let the agent fence or start it
// either, and the refusal says the setting and the line to change.
func TestEveryVerbIsHeldToTheNodesAllowList(t *testing.T) {
	for _, step := range []string{stepFence, stepStart} {
		f := newEngineFixture(t, fullCapabilities()...)
		f.reportNode([]string{"nginx.service"}, nil)
		id := f.procedure("high", stepApprove, step)
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
			fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"x"}`, id, engineNode)))
		if code != http.StatusConflict {
			t.Errorf("%s was accepted on a node whose list does not name the unit: %d %s", step, code, raw)
			continue
		}
		if !strings.Contains(raw, "service_not_allowed") || !strings.Contains(raw, domain.AllowedServicesSetting) {
			t.Errorf("the refusal does not say what to change: %s", raw)
		}
	}
}

// ---- the action, end to end through the engine ----

// A fence that the host reports as held moves the run on, and what the host
// said about it is kept where a person can read it.
func TestAFencedServiceMovesTheRunOn(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	run := f.start(f.procedure("high", stepApprove, stepFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)
	facts := "outcome=fenced proofHeld=true proofInactive=true proofNoProcesses=true proofPortsClosed=true"
	f.answer(f.read(run.ID), 1, "succeeded", facts, "")
	current := f.read(run.ID)
	if current.Steps[1].Status != "succeeded" {
		t.Fatalf("step = %+v", current.Steps[1])
	}
	if !strings.Contains(current.Steps[1].Evidence, "outcome=fenced") {
		t.Errorf("what the host said was not kept: %q", current.Steps[1].Evidence)
	}
}

// A fence the host could not prove fails the step, and its undo is the
// unfence the procedure declared.
func TestAFenceThatDidNotHoldRunsItsUndo(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	run := f.start(f.procedure("high", stepApprove, stepFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)
	f.answer(f.read(run.ID), 1, "failed",
		"outcome=not-fenced portsOpen=5432 proofPortsClosed=false",
		"sshd.service is not fenced: something is still listening on 5432")
	current := f.read(run.ID)
	if current.Steps[1].Status != "failed" {
		t.Fatalf("step = %+v", current.Steps[1])
	}
	// The undo is dispatched as its own operation, which is what an operator
	// sees in the timeline, and it is the unfence the procedure declared.
	if current.Steps[1].Undo == nil || current.Steps[1].Undo.OperationID == "" {
		t.Fatalf("the declared unfence did not run: %+v", current.Steps[1])
	}
	if current.Steps[1].Undo.Operation != "service.unfence" {
		t.Errorf("the undo is %q, not the unfence the procedure declared", current.Steps[1].Undo.Operation)
	}
	// What the host said about the fence it could not prove is kept, because
	// that sentence is the whole of what an operator has to go on.
	if !strings.Contains(current.Steps[1].Error, "still listening on 5432") {
		t.Errorf("what was still alive was not kept: %q", current.Steps[1].Error)
	}
}
