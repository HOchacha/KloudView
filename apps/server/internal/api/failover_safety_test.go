package api

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Never two writers, held in all three places it has to be held: when a
// procedure is saved, when a run is asked for, and inside the engine at the
// moment the step that would write comes up.
//
// The three are not the same check. The first two read the procedure, and a
// procedure that passes them both still arrives at the third with a fence that
// proved nothing, which is the case only the third can see.

const stepApprove = `{"name":"Approve this recovery","kind":"approval"}`

// actuatorFixture is the engine fixture on a node whose host has the
// privileged helper, which every one of these actions needs.
func actuatorFixture(t *testing.T) *engineFixture {
	t.Helper()
	return newEngineFixture(t, fullCapabilities()...)
}

// storeProcedure writes a runbook without going through the API, which is how
// a procedure stored before a rule existed, or imported, reaches the engine.
func (f *engineFixture) storeProcedure(steps ...domain.RunbookStep) string {
	f.t.Helper()
	id := fmt.Sprintf("runbook-stored-%d", time.Now().UnixNano())
	stored := f.memory.PutRunbook(domain.Runbook{
		ID: id, Name: "Stored " + id, Risk: "high", Steps: steps,
	})
	return stored.ID
}

// secondNode adds another node with an agent that can do everything this
// fixture's first one can, which is what a group's failover needs: the old
// primary and the standby are two hosts.
func (f *engineFixture) secondNode(nodeID, agentID string) {
	f.t.Helper()
	first, ok := f.memory.Agent("agent-01")
	if !ok {
		f.t.Fatal("no first agent")
	}
	f.memory.UpsertResource(domain.Resource{ID: nodeID, Name: nodeID, Type: domain.ResourceNode, AgentID: agentID})
	f.memory.UpsertAgent(domain.Agent{
		ID: agentID, NodeID: nodeID, Hostname: nodeID, Status: "online",
		Capabilities: first.Capabilities, LastSeenAt: time.Now().UTC(),
	})
}

// withActuator says this fixture's node has the privileged helper.
func (f *engineFixture) withActuator() {
	f.t.Helper()
	agent, ok := f.memory.Agent("agent-01")
	if !ok {
		f.t.Fatal("no agent")
	}
	agent.Capabilities = append(agent.Capabilities, domain.ActuatorCapability)
	f.memory.UpsertAgent(agent)
}

// answerOn reports a result as the agent on one named node, which is what a
// procedure whose steps name their own nodes needs.
func (f *engineFixture) answerOn(nodeID string, run runView, index int, status, result, failure string) {
	f.t.Helper()
	current := f.read(run.ID)
	operation := current.Steps[index].OperationID
	if operation == "" {
		f.t.Fatalf("step %d holds no operation; it is %s", index, current.Steps[index].Status)
	}
	if _, ok := f.memory.ClaimOperation(nodeID); !ok {
		f.t.Fatalf("no operation was there for %s to claim", nodeID)
	}
	if _, ok := f.memory.CompleteOperation(operation, nodeID, status, result, failure); !ok {
		f.t.Fatalf("%s could not report %s", nodeID, operation)
	}
	f.server.advanceRun(f.t.Context(), run.ID)
}

// latestRun is the newest run this server holds.
func (f *engineFixture) latestRun() runView {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs", "alice", "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("listing runs -> %d: %s", code, raw)
	}
	var body struct {
		Items []runView `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		f.t.Fatal(err)
	}
	if len(body.Items) == 0 {
		f.t.Fatal("no runs")
	}
	return body.Items[0]
}

// saveProcedure asks the API to store one and answers with the status and body.
func (f *engineFixture) saveProcedure(risk string, steps ...string) (int, string) {
	f.t.Helper()
	body := fmt.Sprintf(`{"name":"Procedure %d","risk":%q,"steps":[%s]}`,
		time.Now().UnixNano(), risk, strings.Join(steps, ","))
	return send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", body))
}

// startRefusals asks for a run and answers with the refusals it came back with.
func (f *engineFixture) startRefusals(runbookID string, targets ...string) (int, []runRefusal) {
	f.t.Helper()
	if len(targets) == 0 {
		targets = []string{engineNode}
	}
	quoted := make([]string, 0, len(targets))
	for _, target := range targets {
		quoted = append(quoted, fmt.Sprintf("%q", target))
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%s],"reason":"the ledger primary does not answer"}`,
			runbookID, strings.Join(quoted, ","))))
	var body struct {
		Refusals []runRefusal `json:"refusals"`
	}
	_ = json.Unmarshal([]byte(raw), &body)
	if code != http.StatusCreated && len(body.Refusals) == 0 {
		f.t.Logf("starting %s -> %d: %s", runbookID, code, raw)
	}
	return code, body.Refusals
}

func refusalNamed(refusals []runRefusal, limit string) (runRefusal, bool) {
	for _, refusal := range refusals {
		if refusal.Limit == limit {
			return refusal, true
		}
	}
	return runRefusal{}, false
}

// ---- 1. when the procedure is saved ----

func TestAProcedureThatPromotesWithNoFenceCannotBeStored(t *testing.T) {
	f := actuatorFixture(t)
	code, raw := f.saveProcedure("high", stepApprove, stepPromote)
	if code != http.StatusBadRequest {
		t.Fatalf("storing a promote with nothing fenced -> %d: %s", code, raw)
	}
	for _, want := range []string{"Promote the standby", "power.fence", "two servers writing"} {
		if !strings.Contains(strings.ToLower(raw), strings.ToLower(want)) {
			t.Fatalf("the refusal does not say %q: %s", want, raw)
		}
	}
}

func TestAProcedureThatFencesFirstIsStored(t *testing.T) {
	f := actuatorFixture(t)
	if code, raw := f.saveProcedure("high", stepApprove, stepPowerFence, stepPromote); code != http.StatusCreated {
		t.Fatalf("a fence before the promote is the whole point -> %d: %s", code, raw)
	}
}

func TestAProcedureThatFencesWithNoApprovalCannotBeStored(t *testing.T) {
	f := actuatorFixture(t)
	code, raw := f.saveProcedure("high", stepPowerFence, stepPromote)
	if code != http.StatusBadRequest {
		t.Fatalf("storing a fence nobody approves -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "approval") {
		t.Fatalf("the refusal does not name the missing approval: %s", raw)
	}
}

func TestABranchThatSkipsTheFenceCannotBeStored(t *testing.T) {
	f := actuatorFixture(t)
	branch := `{"name":"Can we reach it","kind":"branch","condition":{"fact":"agent_online"},` +
		`"branch":{"onTrue":"Cut the power","onFalse":"Promote the standby","onUnknown":"Promote the standby"}}`
	code, raw := f.saveProcedure("high", stepApprove, branch, stepPowerFence, stepPromote)
	if code != http.StatusBadRequest {
		t.Fatalf("one arm reaches the promote unfenced -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "Promote the standby") {
		t.Fatalf("the refusal does not name the step: %s", raw)
	}
}

// ---- 2. when the run is asked for ----

func TestAStoredProcedureThatPromotesUnfencedIsRefusedAtTheDoor(t *testing.T) {
	// The procedure never went through the save check: it was written by an
	// older build, or imported. The run is refused before anything happens,
	// which is the only place left to catch it before a host is touched.
	f := actuatorFixture(t)
	id := f.storeProcedure(
		domain.RunbookStep{Name: "Approve", Kind: domain.RunStepApproval},
		domain.RunbookStep{Name: "Promote", Operation: "postgres.promote",
			Parameters: map[string]string{"cluster": "ledger", "systemIdentifier": "7312345678901234567"}},
	)
	code, refusals := f.startRefusals(id)
	if code != http.StatusConflict {
		t.Fatalf("starting it -> %d", code)
	}
	refusal, ok := refusalNamed(refusals, domain.LimitUnfencedWrite)
	if !ok {
		t.Fatalf("no refusal names the unfenced write: %+v", refusals)
	}
	if !strings.Contains(refusal.Reason, "Promote") {
		t.Fatalf("the refusal does not name the step: %s", refusal.Reason)
	}
}

func TestAStoredProcedureThatFencesUnapprovedIsRefusedAtTheDoor(t *testing.T) {
	f := actuatorFixture(t)
	id := f.storeProcedure(domain.RunbookStep{Name: "Hold it down", Operation: "service.fence",
		Parameters: map[string]string{"service": "ledger-db.service"}})
	code, refusals := f.startRefusals(id)
	if code != http.StatusConflict {
		t.Fatalf("starting it -> %d", code)
	}
	if _, ok := refusalNamed(refusals, domain.LimitUnapprovedChange); !ok {
		t.Fatalf("no refusal names the missing approval: %+v", refusals)
	}
}

func TestAStepNamingANodeTheRunDoesNotCarryIsRefused(t *testing.T) {
	f := actuatorFixture(t)
	id := f.storeProcedure(
		domain.RunbookStep{Name: "Approve", Kind: domain.RunStepApproval},
		domain.RunbookStep{Name: "Hold it down", TargetID: "node-not-here", Operation: "service.fence",
			Parameters: map[string]string{"service": "ledger-db.service"}},
	)
	code, refusals := f.startRefusals(id)
	if code != http.StatusConflict {
		t.Fatalf("starting it -> %d", code)
	}
	refusal, ok := refusalNamed(refusals, domain.LimitStepTarget)
	if !ok {
		t.Fatalf("no refusal names the step's node: %+v", refusals)
	}
	if !strings.Contains(refusal.Reason, "node-not-here") {
		t.Fatalf("the refusal does not name the node: %s", refusal.Reason)
	}
}

func TestAGroupStepWithNoGroupIsRefused(t *testing.T) {
	f := actuatorFixture(t)
	id := f.storeProcedure(
		domain.RunbookStep{Name: "Approve", Kind: domain.RunStepApproval},
		domain.RunbookStep{Name: "Cut the power", Kind: domain.RunStepServer, Operation: domain.ServerStepPowerFence},
		domain.RunbookStep{Name: "Move the traffic", Kind: domain.RunStepServer, Operation: domain.ServerStepTrafficSwitch},
	)
	code, refusals := f.startRefusals(id)
	if code != http.StatusConflict {
		t.Fatalf("starting it -> %d", code)
	}
	refusal, ok := refusalNamed(refusals, domain.LimitGroupStep)
	if !ok {
		t.Fatalf("no refusal names the missing group: %+v", refusals)
	}
	if !strings.Contains(refusal.Reason, domain.ServerStepTrafficSwitch) {
		t.Fatalf("the refusal does not name the step: %s", refusal.Reason)
	}
}

// ---- 3. inside the engine ----

func TestAPromoteBehindAnUnprovenFenceRestsUnknownAndIsNeverSent(t *testing.T) {
	// The case the other two checks cannot see. The procedure is exactly right:
	// approved, two people's word asked for, then the promote. Nobody said
	// anything, the step ran out of time and came back unknown, and a second
	// person read what was found and chose to carry on.
	//
	// That is somebody taking responsibility, and it is not a fence. The
	// promote rests unknown, nothing is sent to the host, and the run says in
	// words what would settle it.
	f := actuatorFixture(t)
	run := f.start(f.procedure("high", stepApprove, stepAttested, stepPromote), "alice")
	f.approve(run.ID)
	f.expireStep(run.ID, 1)
	if got := f.read(run.ID); got.Status != domain.RunNeedsPerson {
		t.Fatalf("a word nobody gave has to hand over: %s", got.Status)
	}
	if code, raw := f.observe(run.ID, "bob", `{"observation":"the rack is on another floor and nobody can get there",`+
		`"choice":"continue"}`); code != http.StatusOK {
		t.Fatalf("recording what was found -> %d: %s", code, raw)
	}
	got := f.read(run.ID)
	promote := got.Steps[2]
	if promote.Status != domain.RunStepUnknown {
		t.Fatalf("the promote is %s, and nothing fenced the old primary: %+v", promote.Status, promote)
	}
	if promote.OperationID != "" {
		t.Fatalf("the promote was sent to the host: %s", promote.OperationID)
	}
	for _, want := range []string{"two people", "responsibility"} {
		if !strings.Contains(promote.Error, want) {
			t.Fatalf("the step does not say %q: %s", want, promote.Error)
		}
	}
	if got.Status != domain.RunNeedsPerson {
		t.Fatalf("the run is %s and should be waiting for a person", got.Status)
	}
}

func TestAPromoteBehindAProvenFenceIsSent(t *testing.T) {
	f := newServerStepFixture(t)
	f.withActuator()
	f.silent(2 * time.Minute)
	run := f.start(f.procedure("high", stepApprove, stepPowerFence, stepPromote), "alice")
	f.approve(run.ID)
	got := f.read(run.ID)
	if got.Steps[1].Status != domain.RunStepSucceeded {
		t.Fatalf("the fence is %s: %s", got.Steps[1].Status, got.Steps[1].Evidence)
	}
	if got.Steps[2].OperationID == "" {
		t.Fatalf("a proven fence is what the promote waits for, and it was not sent: %+v", got.Steps[2])
	}
}

func TestAnAddressMoveIsHeldToTheSameRule(t *testing.T) {
	f := actuatorFixture(t)
	run := f.start(f.procedure("high", stepApprove, stepAttested, stepVIPAdd), "alice")
	f.approve(run.ID)
	f.expireStep(run.ID, 1)
	if code, raw := f.observe(run.ID, "bob", `{"observation":"nobody could reach the rack","choice":"continue"}`); code != http.StatusOK {
		t.Fatalf("recording what was found -> %d: %s", code, raw)
	}
	if step := f.read(run.ID).Steps[2]; step.Status != domain.RunStepUnknown || step.OperationID != "" {
		t.Fatalf("the address move is %s and was sent as %q", step.Status, step.OperationID)
	}
}

// ---- a step that names its node ----

func TestAStepActsOnTheNodeItNames(t *testing.T) {
	f := actuatorFixture(t)
	f.secondNode("node-02", "agent-02")
	id := f.storeProcedure(
		domain.RunbookStep{Name: "Approve", Kind: domain.RunStepApproval},
		domain.RunbookStep{Name: "Hold the old primary down", TargetID: engineNode, Operation: "service.fence",
			Parameters: map[string]string{"service": "ledger-db.service"}},
		domain.RunbookStep{Name: "Promote", TargetID: "node-02", Operation: "postgres.promote",
			Parameters: map[string]string{"cluster": "ledger", "systemIdentifier": "7312345678901234567"}},
	)
	code, refusals := f.startRefusals(id, engineNode, "node-02")
	if code != http.StatusCreated {
		t.Fatalf("starting it -> %d: %+v", code, refusals)
	}
	run := f.latestRun()
	f.approve(run.ID)
	f.answerOn(engineNode, run, 1, "succeeded", "the service is held down and proven", "")
	got := f.read(run.ID)
	operation, ok := f.memory.Operation(got.Steps[2].OperationID)
	if !ok {
		t.Fatalf("the promote was not sent: %+v", got.Steps[2])
	}
	if len(operation.TargetIDs) != 1 || operation.TargetIDs[0] != "node-02" {
		t.Fatalf("the promote went to %v, and only the standby should have had it", operation.TargetIDs)
	}
	fence, ok := f.memory.Operation(got.Steps[1].OperationID)
	if !ok || len(fence.TargetIDs) != 1 || fence.TargetIDs[0] != engineNode {
		t.Fatalf("the fence went to %v, and only the old primary should have had it", fence.TargetIDs)
	}
}

// Moving a group's traffic is the group's own grant, and a procedure is not a
// way round it. Held at the door, so somebody refused at the traffic switch
// finds out before the fence and before the promote rather than half way
// through a failover.
func TestAProcedureIsNotAWayRoundTheTrafficGrant(t *testing.T) {
	grant, ok := serverStepGrants[domain.ServerStepTrafficSwitch]
	if !ok {
		t.Fatal("a traffic switch in a procedure needs no grant, so a procedure is a way round one")
	}
	if grant.Resource != protectionGroupResource || grant.Action != trafficSwitchAction {
		t.Fatalf("the step is held to %s:%s, and the route is held to %s:%s",
			grant.Resource, grant.Action, protectionGroupResource, trafficSwitchAction)
	}
	if !grant.OfTheGroup {
		t.Fatal("traffic belongs to the group, so the grant is checked against the group and not against a node")
	}
}

// Every grant a server step is held to at the door is a grant the step itself
// re-checks when it runs, and the other way round. A step held at only one of
// the two is a step somebody reaches by another road.
func TestEveryServerStepGrantNamesARealResourceAndAction(t *testing.T) {
	for operation, grant := range serverStepGrants {
		if grant.Resource == "" || grant.Action == "" {
			t.Errorf("%s is held to %q:%q, which authorises nothing", operation, grant.Resource, grant.Action)
		}
		if domain.GroupServerStep(operation) && !grant.OfTheGroup {
			t.Errorf("%s is a group's step and is held against a node's scope", operation)
		}
	}
}

// Every way a procedure is stored goes through validateRunbook, which is what
// calls validateRunbookSafety.
//
// This is the first of the three places never two writers is held, and it is
// the one a future change breaks silently: a new route, an import, a seeder or
// a migration that called PutRunbook directly would store a procedure that
// promotes without a fence, and nothing would say so until the night somebody
// ran it. The engine would still refuse the write -- that is why there are
// three places -- but the operator would have been told their procedure was
// saved and fine.
func TestEveryWayAProcedureIsStoredIsValidatedFirst(t *testing.T) {
	set := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	stores := map[string][]string{}
	validators := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			function, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			ast.Inspect(function.Body, func(inner ast.Node) bool {
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.SelectorExpr:
					if fun.Sel.Name == "PutRunbook" {
						stores[function.Name.Name] = append(stores[function.Name.Name],
							fmt.Sprintf("%s in %s", function.Name.Name, name))
					}
				case *ast.Ident:
					if fun.Name == "validateRunbook" {
						validators[function.Name.Name] = true
					}
				}
				return true
			})
			return true
		})
	}
	if len(stores) == 0 {
		t.Fatal("no caller of PutRunbook was found at all; this test is reading the wrong thing")
	}
	for caller, places := range stores {
		if !validators[caller] {
			t.Errorf("%s stores a procedure without calling validateRunbook: %v. A procedure that promotes "+
				"without a fence must not be storable, whatever road it arrives by", caller, places)
		}
	}
}

// And validateRunbook really does hold the safety rule, rather than the rule
// living somewhere only the failover route reaches.
func TestValidatingAProcedureHoldsTheFenceRule(t *testing.T) {
	fenced := domain.Runbook{
		Name: "Fence and then promote", Risk: "high",
		Steps: []domain.RunbookStep{
			{Name: "Approve this", Kind: domain.RunStepApproval},
			{Name: "Hold it down", Operation: "service.fence", Parameters: map[string]string{"service": "postgresql"}},
			{Name: "Promote", Operation: "postgres.promote",
				Parameters: map[string]string{"cluster": "main", "systemIdentifier": "7724791250820840301"}},
		},
	}
	if err := validateRunbook(fenced); err != nil {
		t.Fatalf("a procedure that fences before it promotes was refused, so this test proves nothing: %v", err)
	}
	// The same procedure with the fence taken out, and nothing else changed.
	unfenced := fenced
	unfenced.Name = "Promote without fencing anything"
	unfenced.Steps = []domain.RunbookStep{fenced.Steps[0], fenced.Steps[2]}
	err := validateRunbook(unfenced)
	if err == nil {
		t.Fatal("a hand-written procedure that promotes with no fence was accepted")
	}
	if !strings.Contains(err.Error(), "fence") {
		t.Fatalf("the refusal does not say what is missing: %v", err)
	}
}
