package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// drillRunbook is a procedure that restores a declared copy, with the steps
// given.
func drillRunbook(steps ...domain.RunbookStep) domain.Runbook {
	return domain.Runbook{Name: "restore drill", Risk: "high", Steps: steps}
}

func drillActionStep() domain.RunbookStep {
	return domain.RunbookStep{Name: "restore the copy", Operation: "drill.start",
		Parameters: map[string]string{"drill": "ledger-restore", "systemIdentifier": "7312345678901234567",
			"group": "group-core-banking"}}
}

// A procedure that starts a restore drill cannot be stored unless a person has
// to approve it first. High risk is not enough: the engine never reads risk,
// so a high-risk procedure whose only step is a drill would run with no
// approval at all.
func TestARunbookThatStartsADrillIsStoredOnlyWithAnApproval(t *testing.T) {
	err := validateRunbook(drillRunbook(drillActionStep()))
	if err == nil {
		t.Fatal("a procedure that restores customer data was stored with nothing for a person to approve")
	}
	for _, want := range []string{"restore the copy", "approval step", "customer data"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	withApproval := drillRunbook(
		domain.RunbookStep{Name: "let a person decide", Kind: domain.RunStepApproval},
		drillActionStep(),
	)
	if err := validateRunbook(withApproval); err != nil {
		t.Fatalf("a procedure with an approval before its drill was refused: %v", err)
	}
}

// Risk is what an approver reads above the steps, so a drill is high risk as
// every other action that changes something is.
func TestADrillRunbookIsHighRisk(t *testing.T) {
	low := drillRunbook(
		domain.RunbookStep{Name: "let a person decide", Kind: domain.RunStepApproval},
		drillActionStep(),
	)
	low.Risk = "low"
	err := validateRunbook(low)
	if err == nil || !strings.Contains(err.Error(), "high risk") {
		t.Fatalf("a low-risk procedure restored customer data: %v", err)
	}
}

// Every parameter a drill action takes is declared, so a procedure cannot
// carry a path, a command or a repository to a host under a name nobody
// reads.
func TestADrillStepTakesOnlyItsDeclaredParameters(t *testing.T) {
	for _, parameters := range []map[string]string{
		{"drill": "ledger-restore", "group": "g1", "directory": "/var/lib/postgresql/17/main"},
		{"drill": "ledger-restore", "group": "g1", "command": "/bin/sh"},
		{"drill": "../../etc/kloudview/actions.json", "group": "g1"},
		{"drill": "", "group": "g1"},
		// A drill nobody can file is a restore of real customer data that
		// proves nothing.
		{"drill": "ledger-restore"},
		{"drill": "ledger-restore", "group": "../other"},
	} {
		step := domain.RunbookStep{Name: "restore the copy", Operation: "drill.start", Parameters: parameters}
		runbook := drillRunbook(domain.RunbookStep{Name: "let a person decide", Kind: domain.RunStepApproval}, step)
		if err := validateRunbook(runbook); err == nil {
			t.Errorf("a drill step took %v", parameters)
		}
	}
	// A status and a release name a drill and nothing else.
	for _, operation := range []string{"drill.status", "drill.release"} {
		good := drillRunbook(domain.RunbookStep{Name: "read it", Operation: operation,
			Parameters: map[string]string{"drill": "ledger-restore", "group": "group-core-banking"}})
		if err := validateRunbook(good); err != nil {
			t.Errorf("%s was refused with the one parameter it takes: %v", operation, err)
		}
		bad := drillRunbook(domain.RunbookStep{Name: "read it", Operation: operation,
			Parameters: map[string]string{"drill": "ledger-restore", "repository": "/srv/backups"}})
		if err := validateRunbook(bad); err == nil {
			t.Errorf("%s took a parameter it does not use", operation)
		}
	}
}

// The route that runs a procedure without a dry run, a timeline or a way to
// stop a step does not run a restore drill.
func TestTheDirectExecuteRouteRefusesADrill(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertAgent(domain.Agent{ID: "agent-1", Hostname: "node-1", NodeID: "node-1"})
	memory.UpsertResource(domain.Resource{ID: "node-1", Name: "node-1", Type: domain.ResourceNode, AgentID: "agent-1"})
	// Put straight into the store, past validation: this is the procedure a
	// server that did not ask for an approval step could have stored, and the
	// route has to refuse it whatever is in the store.
	memory.PutRunbook(domain.Runbook{ID: "drill", Name: "restore drill", Risk: "high",
		Steps: []domain.RunbookStep{drillActionStep()}})
	engine := access.NewEngine()
	engine.PutScope(access.Scope{ID: "everything", Paths: []string{"*"}})
	engine.PutRole(access.Role{ID: "boss", Permissions: []access.Permission{{Resource: "*", Action: "*"}}})
	engine.PutBinding(access.Binding{ID: "b", SubjectID: "operator", RoleID: "boss", ScopeID: "everything"})
	handler := NewWithAccess(memory, engine, "test-token", "").Handler()

	request := httptest.NewRequest(http.MethodPost, "/api/v1/runbooks/drill/execute",
		strings.NewReader(`{"targetIds":["node-1"],"reason":"a reason"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-KloudView-Subject", "operator")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusConflict {
		t.Fatalf("the direct route answered %d, expected 409: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "customer data") {
		t.Errorf("the refusal does not say what a drill writes: %s", recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "runbook-runs") {
		t.Errorf("the refusal does not name the route that does have a dry run: %s", recorder.Body.String())
	}
}
