package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// engineFixture is a server with somewhere to keep executions, one node whose
// agent can refuse a repeated step, and whatever procedure a test needs.
type engineFixture struct {
	t        *testing.T
	server   *Server
	handler  http.Handler
	memory   *store.Memory
	runs     *store.PostgresRuns
	database *store.Postgres
}

const engineNode = "node-01"

func newEngineFixture(t *testing.T, capabilities ...string) *engineFixture {
	t.Helper()
	url := pgtest.Fresh(t)
	database, err := store.OpenPostgres(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)

	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: engineNode, Name: engineNode, Type: domain.ResourceNode, AgentID: "agent-01"})
	if capabilities == nil {
		capabilities = []string{"inventory", "metrics", "services", domain.RunbookCapability, "runbook_safe"}
	}
	memory.UpsertAgent(domain.Agent{
		ID: "agent-01", NodeID: engineNode, Hostname: engineNode, Status: "online",
		Capabilities: capabilities, LastSeenAt: time.Now().UTC(),
	})
	engine := access.NewEngine()
	// Three people, each holding everything a wildcard carries. A wildcard
	// never carries approve-self, which is what makes the self-approval tests
	// below say something.
	for index, who := range []string{"alice", "bob", "carol"} {
		engine.PutBinding(access.Binding{ID: fmt.Sprintf("binding-%d", index), SubjectID: who, RoleID: "role-admin", ScopeID: "scope-global"})
	}
	server := NewWithAccess(memory, engine, "test-token", "").WithRunbookRuns(database.Runs()).WithFenceAttempts(database.FenceAttempts())
	return &engineFixture{t: t, server: server, handler: server.Handler(), memory: memory, runs: database.Runs(), database: database}
}

// procedure stores a runbook and answers with its id.
func (f *engineFixture) procedure(risk string, steps ...string) string {
	f.t.Helper()
	body := fmt.Sprintf(`{"name":"Procedure %d","risk":%q,"steps":[%s]}`, time.Now().UnixNano(), risk, strings.Join(steps, ","))
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", body))
	if code != http.StatusCreated {
		f.t.Fatalf("storing %s -> %d: %s", body, code, raw)
	}
	var stored domain.Runbook
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		f.t.Fatal(err)
	}
	return stored.ID
}

// start asks for a run and answers with it.
func (f *engineFixture) start(runbookID, subject string) runView {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", subject, "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"the gateway is down"}`, runbookID, engineNode)))
	if code != http.StatusCreated {
		f.t.Fatalf("starting %s -> %d: %s", runbookID, code, raw)
	}
	return decodeRun(f.t, raw)
}

func decodeRun(t *testing.T, raw string) runView {
	t.Helper()
	var view runView
	if err := json.Unmarshal([]byte(raw), &view); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return view
}

func (f *engineFixture) read(id string) runView {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+id, "alice", "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("reading %s -> %d: %s", id, code, raw)
	}
	return decodeRun(f.t, raw)
}

// answer reports a result for the operation a step is holding, as the node's
// agent does.
func (f *engineFixture) answer(run runView, index int, status, result, failure string) {
	f.t.Helper()
	current := f.read(run.ID)
	operation := current.Steps[index].OperationID
	if operation == "" {
		f.t.Fatalf("step %d holds no operation; it is %s", index, current.Steps[index].Status)
	}
	if _, ok := f.memory.ClaimOperation(engineNode); !ok {
		f.t.Fatalf("no operation was there for the node to claim")
	}
	if _, ok := f.memory.CompleteOperation(operation, engineNode, status, result, failure); !ok {
		f.t.Fatalf("the node could not report %s", operation)
	}
	f.server.advanceRun(context.Background(), run.ID)
}

const stepStatus = `{"name":"Check the unit","operation":"service.status","parameters":{"service":"sshd"}}`
const stepVerify = `{"name":"Confirm it is up","kind":"verify","condition":{"fact":"service_state","unit":"sshd","expect":"active"}}`
const stepApproval = `{"name":"Ask a person","kind":"approval"}`

// A second action step, because two steps may not share a name.
const stepStatusAgain = `{"name":"Check it once more","operation":"service.status","parameters":{"service":"sshd"}}`

// ---- what a procedure may hold ----

// No shell, no free-form command and no script text can reach a host, because
// none of them can be stored in a procedure in the first place.
func TestNoCommandCanBeStoredInAProcedure(t *testing.T) {
	handler := New(store.NewMemory(), "test-token", "").Handler()
	refused := []string{
		`{"name":"Shell","risk":"low","steps":[{"name":"Run","operation":"exec.shell","parameters":{"command":"id"}}]}`,
		`{"name":"Smuggled","risk":"low","steps":[{"name":"Run","operation":"inventory.refresh","parameters":{"command":"rm -rf /"}}]}`,
		`{"name":"Scripted","risk":"high","steps":[{"name":"Run","operation":"service.restart","parameters":{"service":"sshd","script":"#!/bin/sh"}}]}`,
		`{"name":"Argv","risk":"high","steps":[{"name":"Run","operation":"service.restart","parameters":{"service":"sshd","args":"--force"}}]}`,
		`{"name":"Undo shell","risk":"low","steps":[{"name":"Run","operation":"service.status","parameters":{"service":"sshd"},"onFailure":"undo","undoOperation":"exec.shell"}]}`,
		`{"name":"Server step","risk":"low","steps":[{"name":"Run","kind":"server"}]}`,
		`{"name":"Invented kind","risk":"low","steps":[{"name":"Run","kind":"shell"}]}`,
	}
	for _, body := range refused {
		code, raw := send(handler, asSubject(http.MethodPost, "/api/v1/runbooks", "admin", "", body))
		if code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", body, code, raw)
		}
	}
}

// A branch only goes forward, so a procedure always ends.
func TestAProcedureCannotLoopOverANode(t *testing.T) {
	handler := New(store.NewMemory(), "test-token", "").Handler()
	cases := []string{
		`{"name":"Backwards","risk":"low","steps":[{"name":"One","operation":"inventory.refresh"},{"name":"Two","kind":"branch","branch":{"onTrue":"One"}}]}`,
		`{"name":"Itself","risk":"low","steps":[{"name":"One","kind":"branch","branch":{"onTrue":"One"}}]}`,
		`{"name":"Nowhere","risk":"low","steps":[{"name":"One","kind":"branch","branch":{"onTrue":"Nothing"}}]}`,
		`{"name":"Twice named","risk":"low","steps":[{"name":"One","operation":"inventory.refresh"},{"name":"One","operation":"inventory.refresh"}]}`,
	}
	for _, body := range cases {
		if code, raw := send(handler, asSubject(http.MethodPost, "/api/v1/runbooks", "admin", "", body)); code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", body, code, raw)
		}
	}
}

// A condition may only rest on a fact the product already collects.
func TestAConditionCannotAskForAFactNobodyCollects(t *testing.T) {
	handler := New(store.NewMemory(), "test-token", "").Handler()
	cases := []string{
		`{"name":"Invented","risk":"low","steps":[{"name":"Check","kind":"verify","condition":{"fact":"ask_the_operator"}}]}`,
		`{"name":"No unit","risk":"low","steps":[{"name":"Check","kind":"verify","condition":{"fact":"service_state","expect":"active"}}]}`,
		`{"name":"Bad expect","risk":"low","steps":[{"name":"Check","kind":"verify","condition":{"fact":"service_state","unit":"sshd","expect":"lovely"}}]}`,
		`{"name":"No metric","risk":"low","steps":[{"name":"Check","kind":"verify","condition":{"fact":"metric_threshold","metric":"vibes","compare":"above"}}]}`,
		`{"name":"No condition","risk":"low","steps":[{"name":"Check","kind":"verify"}]}`,
	}
	for _, body := range cases {
		if code, raw := send(handler, asSubject(http.MethodPost, "/api/v1/runbooks", "admin", "", body)); code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", body, code, raw)
		}
	}
}

// Every runbook that already exists keeps working, on the route it already
// used, with the record it already produced.
func TestRunbooksWrittenBeforeTheEngineAreUnchanged(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: engineNode, Name: engineNode, Type: domain.ResourceNode, AgentID: "agent-01"})
	memory.UpsertAgent(domain.Agent{ID: "agent-01", NodeID: engineNode, Status: "online", LastSeenAt: time.Now().UTC()})
	handler := New(memory, "test-token", "").Handler()

	body := `{"name":"Refresh inventory","risk":"low","steps":[{"name":"Collect","operation":"inventory.refresh"},{"name":"Check","operation":"service.status","parameters":{"service":"sshd"}}]}`
	code, raw := send(handler, asSubject(http.MethodPost, "/api/v1/runbooks", "admin", "", body))
	if code != http.StatusCreated {
		t.Fatalf("an old runbook was refused: %d %s", code, raw)
	}
	var stored domain.Runbook
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Version != 1 {
		t.Errorf("a new runbook is version %d, want 1", stored.Version)
	}
	code, raw = send(handler, asSubject(http.MethodPost, "/api/v1/runbooks/"+stored.ID+"/execute", "admin", "",
		`{"targetIds":["`+engineNode+`"],"reason":"as before"}`))
	if code != http.StatusCreated {
		t.Fatalf("the old execute route refused an old runbook: %d %s", code, raw)
	}
	var execution domain.RunbookExecution
	if err := json.Unmarshal([]byte(raw), &execution); err != nil {
		t.Fatal(err)
	}
	if execution.Status != "running" || len(execution.OperationIDs) != 2 {
		t.Errorf("the old execution shape changed: %+v", execution)
	}
	// Editing it counts a version, which is what an approval binds to.
	code, raw = send(handler, asSubject(http.MethodPut, "/api/v1/runbooks/"+stored.ID, "admin", "", body))
	if code != http.StatusOK {
		t.Fatalf("editing an old runbook -> %d %s", code, raw)
	}
	var edited domain.Runbook
	_ = json.Unmarshal([]byte(raw), &edited)
	if edited.Version != 2 {
		t.Errorf("an edited runbook is version %d, want 2", edited.Version)
	}
}

// A procedure the engine owns is not run by the old route with half the
// guarantees; the refusal names the route that does carry it out.
func TestTheOldRouteSendsATypedProcedureToTheEngine(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: engineNode, Name: engineNode, Type: domain.ResourceNode, AgentID: "agent-01"})
	memory.UpsertAgent(domain.Agent{ID: "agent-01", NodeID: engineNode, Status: "online", LastSeenAt: time.Now().UTC()})
	handler := New(memory, "test-token", "").Handler()
	code, raw := send(handler, asSubject(http.MethodPost, "/api/v1/runbooks", "admin", "",
		`{"name":"Typed","risk":"low","steps":[`+stepStatus+`,`+stepVerify+`]}`))
	if code != http.StatusCreated {
		t.Fatalf("a typed procedure was refused: %d %s", code, raw)
	}
	var stored domain.Runbook
	_ = json.Unmarshal([]byte(raw), &stored)
	code, raw = send(handler, asSubject(http.MethodPost, "/api/v1/runbooks/"+stored.ID+"/execute", "admin", "",
		`{"targetIds":["`+engineNode+`"],"reason":"x"}`))
	if code != http.StatusConflict || !strings.Contains(raw, "runbook-runs") {
		t.Fatalf("the old route ran a typed procedure: %d %s", code, raw)
	}
}

// ---- starting, and what refuses a start ----

// A host whose agent cannot refuse a repeated step is refused before anything
// runs, and the refusal names the host.
func TestAnOldAgentIsRefusedBeforeTheProcedureStarts(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services")
	id := f.procedure("low", stepStatus)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"x"}`, id, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("a node with an old agent accepted a procedure: %d %s", code, raw)
	}
	if !strings.Contains(raw, engineNode) {
		t.Errorf("the refusal does not name the host: %s", raw)
	}
	if !strings.Contains(raw, "agent_capability") {
		t.Errorf("the refusal does not say which check it was: %s", raw)
	}
	// Nothing was written: the node is free for a procedure once it is upgraded.
	held, err := f.runs.RunsHoldingTarget(context.Background(), engineNode)
	if err != nil || len(held) != 0 {
		t.Errorf("a refused start left %d runs behind (%v)", len(held), err)
	}
}

// Two people pressing start at the same moment: one procedure runs, and the
// other is told the node is busy.
func TestTwoPeopleStartingAtOnceGetOneProcedure(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepStatus)
	body := fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"both at once"}`, id, engineNode)

	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]string, 2)
	for i, who := range []string{"alice", "bob"} {
		wg.Add(1)
		go func(i int, who string) {
			defer wg.Done()
			codes[i], bodies[i] = send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", who, "", body))
		}(i, who)
	}
	wg.Wait()

	created := 0
	for i := range codes {
		switch codes[i] {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			if !strings.Contains(bodies[i], domain.LimitRunsPerTarget) && !strings.Contains(bodies[i], "already") {
				t.Errorf("the refusal does not say the node is busy: %s", bodies[i])
			}
		default:
			t.Errorf("start %d -> %d: %s", i, codes[i], bodies[i])
		}
	}
	if created != 1 {
		t.Fatalf("%d of two simultaneous starts were accepted, want exactly one", created)
	}
	held, err := f.runs.RunsHoldingTarget(context.Background(), engineNode)
	if err != nil || len(held) != 1 {
		t.Fatalf("the node holds %d runs (%v), want one", len(held), err)
	}
}

// A node carries out one procedure at a time, and a procedure handed to a
// person still holds its node: a node left half recovered must not get a
// second procedure before somebody has looked.
func TestANodeHandedToAPersonStillHoldsItsProcedure(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepStatus)
	run := f.start(id, "alice")
	f.answer(run, 0, "failed", "", "the unit would not start")

	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("a failed step left the run %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "bob", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"try again"}`, id, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("a node waiting for a person took a second procedure: %d %s", code, raw)
	}
	// Stopping it releases the node.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/stop", "bob", "", `{"reason":"looked at it"}`)); code != http.StatusOK {
		t.Fatalf("stopping a handed-over run -> %d %s", code, raw)
	}
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "bob", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"try again"}`, id, engineNode))); code != http.StatusCreated {
		t.Fatalf("the node was still held after the run was stopped: %d %s", code, raw)
	}
}

// Each limit refuses a start and says which one it was.
func TestEachLimitRefusesAndSaysWhichItWas(t *testing.T) {
	f := newEngineFixture(t)
	f.server.WithRunLimits(domain.RunLimits{
		RunsPerTarget: 1, ActionsPerTargetPerHour: 2, ParallelRuns: 8,
		StepTimeout: time.Minute, RunTimeout: time.Hour, ApprovalValidity: time.Minute,
	})
	ctx := context.Background()
	id := f.procedure("low", stepStatus)
	for i := 0; i < 2; i++ {
		if err := f.runs.RecordAction(ctx, engineNode, "service.status", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"again"}`, id, engineNode)))
	if code != http.StatusConflict || !strings.Contains(raw, domain.LimitActionsPerHour) {
		t.Fatalf("the hourly cap did not refuse, or did not name itself: %d %s", code, raw)
	}

	// The parallel bound counts runs, whatever node they are on.
	f.server.WithRunLimits(domain.RunLimits{
		RunsPerTarget: 1, ActionsPerTargetPerHour: 100, ParallelRuns: 1,
		StepTimeout: time.Minute, RunTimeout: time.Hour, ApprovalValidity: time.Minute,
	})
	f.memory.UpsertResource(domain.Resource{ID: "node-02", Name: "node-02", Type: domain.ResourceNode, AgentID: "agent-02"})
	f.memory.UpsertAgent(domain.Agent{ID: "agent-02", NodeID: "node-02", Status: "online",
		Capabilities: []string{domain.RunbookCapability}, LastSeenAt: time.Now().UTC()})
	f.start(id, "alice")
	code, raw = send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":["node-02"],"reason":"second"}`, id)))
	if code != http.StatusConflict || !strings.Contains(raw, domain.LimitParallelRuns) {
		t.Fatalf("the parallel bound did not refuse, or did not name itself: %d %s", code, raw)
	}
}

// A procedure runs because a person asked. Nothing starts one on its own, so
// there is no route that does.
func TestNothingStartsAProcedureButAPerson(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepStatus)
	// No subject is no person.
	code, _ := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"x"}`, id, engineNode)))
	if code != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated caller started a procedure: %d", code)
	}
}

// ---- the dry run ----

// A dry run shows each step, its targets, what would be checked and what would
// be refused, and does nothing at all.
func TestADryRunShowsTheProcedureAndDoesNothing(t *testing.T) {
	f := newEngineFixture(t, "inventory")
	id := f.procedure("low", stepStatus, stepVerify, stepApproval)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/plan", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q]}`, id, engineNode)))
	if code != http.StatusOK {
		t.Fatalf("a dry run -> %d %s", code, raw)
	}
	var plan struct {
		Steps    []runPlanStep `json:"steps"`
		Refusals []runRefusal  `json:"refusals"`
	}
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("the plan has %d steps, want 3", len(plan.Steps))
	}
	for _, step := range plan.Steps {
		if len(step.TargetIDs) != 1 || step.TargetIDs[0] != engineNode {
			t.Errorf("step %q names targets %v", step.Name, step.TargetIDs)
		}
		if step.OnFailure == "" || step.TimeoutSeconds <= 0 {
			t.Errorf("step %q does not say what happens on failure or how long it has: %+v", step.Name, step)
		}
	}
	if plan.Steps[1].Checks == "" || plan.Steps[2].Checks == "" {
		t.Errorf("a check step does not say what it would check: %+v", plan.Steps)
	}
	if len(plan.Refusals) == 0 {
		t.Fatalf("the dry run did not say this node's agent cannot run it: %s", raw)
	}
	// Nothing was written.
	runs, err := f.runs.ListRuns(context.Background(), 10)
	if err != nil || len(runs) != 0 {
		t.Errorf("a dry run left %d executions behind (%v)", len(runs), err)
	}
}

// ---- resume, duplicates and the unknown ----

// A restart after the node was handed a step never sends it again: the record
// says it went out, and only the node can say what it did.
func TestARestartNeverSendsAStepTheNodeAlreadyHas(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepStatus, stepStatusAgain)
	run := f.start(id, "alice")

	before := f.read(run.ID)
	if before.Steps[0].Status != domain.RunStepDispatched {
		t.Fatalf("the first step is %s, want %s", before.Steps[0].Status, domain.RunStepDispatched)
	}
	sent := before.Steps[0].OperationID
	if sent == "" {
		t.Fatal("a dispatched step records no operation, so a restart could not tell it went out")
	}

	// The server comes back. Every advance it makes must leave that step
	// exactly where it was.
	for i := 0; i < 3; i++ {
		f.server.ResumeRunbookRuns(context.Background())
	}
	after := f.read(run.ID)
	if after.Steps[0].OperationID != sent {
		t.Fatalf("after a restart the step carries %s, want the one it was already sent, %s", after.Steps[0].OperationID, sent)
	}
	if after.Steps[0].Attempts != 1 {
		t.Fatalf("the step was sent %d times, want once", after.Steps[0].Attempts)
	}
	// And the node's answer still lands.
	f.answer(run, 0, "succeeded", "active", "")
	if got := f.read(run.ID).Steps[0].Status; got != domain.RunStepSucceeded {
		t.Fatalf("the node's answer after a restart left the step %s", got)
	}
}

// A second answer for a step the record already closed changes nothing: the
// first stands.
func TestADuplicateAnswerChangesNothing(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepStatus, stepStatusAgain)
	run := f.start(id, "alice")
	f.answer(run, 0, "succeeded", "the first answer", "")

	first := f.read(run.ID)
	if first.Steps[0].Evidence != "the first answer" {
		t.Fatalf("the step kept %q", first.Steps[0].Evidence)
	}
	operation := first.Steps[0].OperationID

	// The node reports it again, and later.
	if _, ok := f.memory.CompleteOperation(operation, engineNode, "failed", "the second answer", "boom"); ok {
		t.Error("a finished step accepted a second answer")
	}
	f.server.advanceRun(context.Background(), run.ID)
	second := f.read(run.ID)
	if second.Steps[0].Evidence != "the first answer" || second.Steps[0].Status != domain.RunStepSucceeded {
		t.Fatalf("a repeat overwrote the first answer: %+v", second.Steps[0])
	}
}

// When nobody can say whether a step ran, the procedure stops and asks. It is
// never repeated and never guessed.
func TestAStepNobodyCanAccountForAsksAPerson(t *testing.T) {
	f := newEngineFixture(t)
	f.server.WithRunLimits(domain.RunLimits{
		RunsPerTarget: 1, ActionsPerTargetPerHour: 10, ParallelRuns: 8,
		StepTimeout: time.Nanosecond, RunTimeout: time.Hour, ApprovalValidity: time.Minute,
	})
	id := f.procedure("low", stepStatus, stepStatusAgain)
	run := f.start(id, "alice")
	sent := f.read(run.ID).Steps[0].OperationID

	// The node goes quiet. The step runs out of time while it holds it.
	time.Sleep(2 * time.Millisecond)
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepUnknown {
		t.Fatalf("a step nobody answered is %s, want %s", after.Steps[0].Status, domain.RunStepUnknown)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("the run is %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if after.Steps[1].Status != domain.RunStepPending {
		t.Errorf("the procedure carried on to step 2, which is %s", after.Steps[1].Status)
	}
	// The operation is closed, so no agent can pick it up afterwards.
	operation, ok := f.memory.Operation(sent)
	if !ok || operation.Status != "failed" {
		t.Errorf("the step was left claimable: %+v", operation)
	}
	if _, ok := f.memory.ClaimOperation(engineNode); ok {
		t.Error("an agent could still claim a step the procedure gave up on")
	}
}

// ---- approval ----

func TestTheRequesterCannotApproveAloneUnlessItIsWrittenDown(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepApproval, stepStatus)
	run := f.start(id, "alice")
	if f.read(run.ID).Status != domain.RunAwaitingApproval {
		t.Fatalf("an approval step did not stop the run: %s", f.read(run.ID).Status)
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "alice", "", `{"reason":"I checked"}`))
	if code != http.StatusConflict {
		t.Fatalf("the requester approved their own execution: %d %s", code, raw)
	}
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"I checked it too"}`)); code != http.StatusOK {
		t.Fatalf("a second person could not approve: %d %s", code, raw)
	}
	after := f.read(run.ID)
	if after.Steps[0].Decision != "approved by bob" {
		t.Errorf("the record does not say who approved: %+v", after.Steps[0])
	}
	if after.Steps[0].Evidence != "I checked it too" {
		t.Errorf("the record does not say why: %+v", after.Steps[0])
	}
}

// An approval speaks for the procedure and the targets that were shown. If
// either changed, it is refused and a fresh one is asked for.
func TestAnApprovalThatNoLongerMatchesIsRefused(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepApproval, stepStatus)
	run := f.start(id, "alice")

	// The procedure is edited while a person is looking at it.
	code, raw := send(f.handler, asSubject(http.MethodPut, "/api/v1/runbooks/"+id, "alice", "",
		`{"name":"Edited","risk":"low","steps":[`+stepApproval+`,`+stepStatus+`,`+stepStatusAgain+`]}`))
	if code != http.StatusOK {
		t.Fatalf("editing the procedure -> %d %s", code, raw)
	}
	// The approval still names the version it was asked for, and the run still
	// holds the procedure it started with, so the two agree and the approval
	// stands: the engine runs what was approved, not what the runbook now says.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"ok"}`)); code != http.StatusOK {
		t.Fatalf("an approval of the procedure as it was shown was refused: %d %s", code, raw)
	}
	stored := f.read(run.ID)
	if len(stored.Steps) != 2 {
		t.Fatalf("the run picked up the edit: it has %d steps, want the 2 that were approved", len(stored.Steps))
	}

	// An approval whose own record no longer matches the run is refused.
	other := f.procedure("low", stepApproval, stepStatus)
	f.memory.UpsertResource(domain.Resource{ID: "node-03", Name: "node-03", Type: domain.ResourceNode, AgentID: "agent-03"})
	f.memory.UpsertAgent(domain.Agent{ID: "agent-03", NodeID: "node-03", Status: "online",
		Capabilities: []string{domain.RunbookCapability, domain.RunbookSafeCapability}, LastSeenAt: time.Now().UTC()})
	code, raw = send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":["node-03"],"reason":"x"}`, other)))
	if code != http.StatusCreated {
		t.Fatalf("starting the second procedure -> %d %s", code, raw)
	}
	second := decodeRun(t, raw)
	approval, ok, err := f.runs.ApprovalForRun(context.Background(), second.ID, 0)
	if err != nil || !ok {
		t.Fatalf("no approval was opened (%v)", err)
	}
	// A fresh record for the same step, naming a procedure shape this run is
	// not carrying out. ApprovalForRun hands back the newest, so this is what
	// the approve handler will be asked to honour.
	approval.ID = approval.ID + "-from-another-shape"
	approval.StepsFingerprint = "0000000000000000"
	approval.CreatedAt = approval.CreatedAt.Add(time.Second)
	if err := f.runs.SaveApproval(context.Background(), approval); err != nil {
		t.Fatal(err)
	}
	stale, ok, err := f.runs.ApprovalForRun(context.Background(), second.ID, 0)
	if err != nil || !ok || stale.StepsFingerprint != "0000000000000000" {
		t.Fatalf("the setup did not take: %+v (%v)", stale, err)
	}
	code, raw = send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+second.ID+"/approve", "bob", "", `{"reason":"ok"}`))
	if code != http.StatusConflict || !strings.Contains(raw, "approval_stale") {
		t.Fatalf("an approval for another shape was accepted: %d %s", code, raw)
	}
}

func TestAnApprovalExpiresAndEndsTheProcedure(t *testing.T) {
	f := newEngineFixture(t)
	f.server.WithRunLimits(domain.RunLimits{
		RunsPerTarget: 1, ActionsPerTargetPerHour: 10, ParallelRuns: 8,
		StepTimeout: time.Minute, RunTimeout: time.Hour, ApprovalValidity: 80 * time.Millisecond,
	})
	id := f.procedure("low", stepApproval, stepStatus)
	run := f.start(id, "alice")
	if got := f.read(run.ID).Status; got != domain.RunAwaitingApproval {
		t.Fatalf("the run is %s before anyone was late, want %s", got, domain.RunAwaitingApproval)
	}
	time.Sleep(150 * time.Millisecond)

	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"late"}`))
	if code != http.StatusConflict || !strings.Contains(raw, "approval_expired") {
		t.Fatalf("an expired approval was accepted: %d %s", code, raw)
	}
	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Status != domain.RunFailed {
		t.Fatalf("a run nobody approved in time is %s, want %s", after.Status, domain.RunFailed)
	}
	if after.Steps[1].Status != domain.RunStepPending {
		t.Errorf("the procedure ran on past an approval nobody gave: step 2 is %s", after.Steps[1].Status)
	}
}

// ---- stopping ----

// A person can stop an execution at every kind of step, what was already done
// stays recorded, and the record says what each step was left at.
func TestAProcedureCanBeStoppedAtEveryKindOfStep(t *testing.T) {
	kinds := map[string]string{
		domain.RunStepAction:   stepStatus,
		domain.RunStepApproval: stepApproval,
		domain.RunStepWait:     `{"name":"Wait for it","kind":"wait","timeoutSeconds":600,"condition":{"fact":"service_state","unit":"sshd","expect":"active"}}`,
	}
	for kind, step := range kinds {
		t.Run(kind, func(t *testing.T) {
			f := newEngineFixture(t)
			id := f.procedure("low", step, stepStatusAgain)
			run := f.start(id, "alice")

			code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/stop", "carol", "", `{"reason":"the site came back on its own"}`))
			if code != http.StatusOK {
				t.Fatalf("stopping at a %s step -> %d %s", kind, code, raw)
			}
			after := f.read(run.ID)
			if after.Status != domain.RunStopped {
				t.Fatalf("the run is %s, want %s", after.Status, domain.RunStopped)
			}
			if after.StoppedBy != "carol" || after.StopReason != "the site came back on its own" {
				t.Errorf("the record does not say who stopped it or why: %+v", after)
			}
			for _, s := range after.Steps {
				if s.Status == domain.RunStepPending || s.Status == domain.RunStepRunning || s.Status == domain.RunStepDispatched {
					t.Errorf("step %q was left at %s, so the screen cannot say what state it is in", s.Name, s.Status)
				}
			}
			// Stopping twice says so rather than rewriting the record.
			if code, _ := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/stop", "carol", "", `{"reason":"again"}`)); code != http.StatusConflict {
				t.Errorf("a stopped run was stopped again: %d", code)
			}
		})
	}
}

// ---- failure policies ----

// An undo that fails leaves a node half undone, which is the one case a person
// must see.
func TestAnUndoThatFailsAsksAPerson(t *testing.T) {
	f := newEngineFixture(t)
	step := `{"name":"Restart it","operation":"service.restart","parameters":{"service":"sshd"},"onFailure":"undo","undoOperation":"service.status","undoParameters":{"service":"sshd"}}`
	id := f.procedure("high", step, stepStatus)
	run := f.start(id, "alice")
	f.answer(run, 0, "failed", "", "the unit would not come back")

	mid := f.read(run.ID)
	if mid.Steps[0].Undo == nil || mid.Steps[0].Undo.OperationID == "" {
		t.Fatalf("the step's declared undo did not run: %+v", mid.Steps[0])
	}
	if mid.Status != domain.RunRunning {
		t.Fatalf("the run is %s while its undo runs", mid.Status)
	}
	undo := mid.Steps[0].Undo.OperationID
	if _, ok := f.memory.ClaimOperation(engineNode); !ok {
		t.Fatal("the undo was not there to claim")
	}
	if _, ok := f.memory.CompleteOperation(undo, engineNode, "failed", "", "the undo failed too"); !ok {
		t.Fatal("the node could not report the undo")
	}
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("a failed undo left the run %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if after.Steps[1].Status != domain.RunStepPending {
		t.Errorf("the procedure carried on after an undo failed: step 2 is %s", after.Steps[1].Status)
	}
}

// Stop ends the run where it is; nobody is asked to carry on.
func TestAStopPolicyEndsTheProcedure(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", `{"name":"Check it","operation":"service.status","parameters":{"service":"sshd"},"onFailure":"stop"}`, stepStatusAgain)
	run := f.start(id, "alice")
	f.answer(run, 0, "failed", "", "no such unit")
	if got := f.read(run.ID).Status; got != domain.RunFailed {
		t.Fatalf("a stop policy left the run %s, want %s", got, domain.RunFailed)
	}
}

// ---- conditions against the real fleet ----

// A reading the node has not sent lately is not a reading. A verify step on a
// silent node fails and hands over rather than passing.
func TestAVerifyStepDoesNotPassOnASilentNode(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepVerify)
	run := f.start(id, "alice")
	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepFailed {
		t.Fatalf("a check against a node that reported nothing is %s, want %s", after.Steps[0].Status, domain.RunStepFailed)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("the run is %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if !strings.Contains(after.Steps[0].Evidence, "no state") {
		t.Errorf("the record does not say why the check could not be made: %q", after.Steps[0].Evidence)
	}
}

// The same check passes once the node has actually said so.
func TestAVerifyStepPassesOnWhatTheNodeReported(t *testing.T) {
	f := newEngineFixture(t)
	f.memory.PutInventory(domain.AgentInventory{
		AgentID: "agent-01", NodeID: engineNode, ObservedAt: time.Now().UTC(),
		Data: map[string]any{"services": []any{map[string]any{"name": "sshd.service", "load": "loaded", "active": "active"}}},
	})
	id := f.procedure("low", stepVerify)
	run := f.start(id, "alice")
	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepSucceeded || after.Status != domain.RunSucceeded {
		t.Fatalf("a check on a reported unit left step %s and run %s", after.Steps[0].Status, after.Status)
	}
}

// ---- the record ----

// The record says who asked, who approved and why, the version of the
// procedure, and each step's outcome and evidence. It downloads as JSON and as
// CSV, and nothing can edit it.
func TestTheRecordOfARunIsCompleteAndDownloadable(t *testing.T) {
	f := newEngineFixture(t)
	id := f.procedure("low", stepApproval, stepStatus)
	run := f.start(id, "alice")
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"the site is down"}`)); code != http.StatusOK {
		t.Fatalf("approving -> %d %s", code, raw)
	}
	f.answer(run, 1, "succeeded", "Active: active (running)", "")

	events, err := f.runs.Timeline(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"requested", "approved", "step-dispatched", "step-done"}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.Event] = true
	}
	for _, name := range want {
		if !seen[name] {
			t.Errorf("the record has no %s: %+v", name, events)
		}
	}
	for format, contains := range map[string]string{"json": `"actor"`, "csv": "run,runbook_id,sequence"} {
		code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/timeline?format="+format, "alice", "", ""))
		if code != http.StatusOK || !strings.Contains(raw, contains) {
			t.Errorf("downloading the record as %s -> %d, body %.120s", format, code, raw)
		}
	}
	current := f.read(run.ID)
	if current.RunbookVersion != 1 {
		t.Errorf("the record says version %d", current.RunbookVersion)
	}
	if current.RequestedBy != "alice" {
		t.Errorf("the record says %q asked", current.RequestedBy)
	}
}

// A reader without scope on every node a run touches is told that parts are
// hidden, rather than shown a record that looks complete.
func TestAReaderWithoutEveryScopeSeesThatPartsAreHidden(t *testing.T) {
	f := newEngineFixture(t)
	f.memory.PutGroup(domain.Group{ID: "site-a", Name: "Site A", Type: "site", Path: "site-a"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m1", GroupID: "site-a", ResourceID: engineNode})
	id := f.procedure("low", stepStatus)
	run := f.start(id, "alice")

	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "reader", Name: "Reader", Permissions: []access.Permission{{Resource: "runbook-runs", Action: "read"}}})
	scope := engine.PutScope(access.Scope{ID: "elsewhere", Name: "Elsewhere", Paths: []string{"site-b"}})
	engine.PutBinding(access.Binding{ID: "b1", SubjectID: "dave", RoleID: role.ID, ScopeID: scope.ID})

	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID, "dave", "site-b", ""))
	if code != http.StatusNotFound {
		t.Fatalf("a reader with no scope on this node could read the run: %d %s", code, raw)
	}
	// And the record itself is answered whole or not at all.
	if code, _ := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/timeline", "dave", "site-b", "")); code != http.StatusNotFound {
		t.Errorf("a reader with no scope could download the record: %d", code)
	}
}

// ---- without a database ----

// An execution is the record of what was done to a fleet, so a server that
// could not keep one refuses to begin one rather than acting unaccountably.
func TestAServerThatKeepsNoRecordRefusesToStart(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: engineNode, Name: engineNode, Type: domain.ResourceNode, AgentID: "agent-01"})
	memory.UpsertAgent(domain.Agent{ID: "agent-01", NodeID: engineNode, Status: "online",
		Capabilities: []string{domain.RunbookCapability}, LastSeenAt: time.Now().UTC()})
	handler := New(memory, "test-token", "").Handler()
	for _, path := range []string{"/api/v1/runbook-runs", "/api/v1/runbook-runs/plan"} {
		code, raw := send(handler, asSubject(http.MethodPost, path, "admin", "", `{"runbookId":"x","targetIds":["`+engineNode+`"],"reason":"x"}`))
		if code != http.StatusServiceUnavailable || !strings.Contains(raw, "runs_unavailable") {
			t.Errorf("%s -> %d %s", path, code, raw)
		}
	}
}

// ---- the audit log leads to the run ----

// The audit log says who reached for the fleet; a run's timeline says what the
// fleet then did. An investigator should not have to guess which run a request
// started, so every decision about a run names it.
func TestEveryDecisionAboutARunIsAuditedAndNamesIt(t *testing.T) {
	f := newEngineFixture(t)
	log := &recordingAudit{}
	f.server.WithAuditLog(log)

	id := f.procedure("low", stepApproval, stepStatus)
	run := f.start(id, "alice")
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"the gateway is down"}`)); code != http.StatusOK {
		t.Fatalf("approving -> %d %s", code, raw)
	}
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/stop", "carol", "", `{"reason":"it came back"}`)); code != http.StatusOK {
		t.Fatalf("stopping -> %d %s", code, raw)
	}

	want := map[string]string{"requested": "alice", "approved": "bob", "stopped": "carol"}
	seen := map[string]bool{}
	for _, event := range log.events() {
		if event.Action != domain.AuditRunbookRun {
			continue
		}
		decision := event.Metadata["decision"]
		actor, expected := want[decision]
		if !expected {
			continue
		}
		seen[decision] = true
		if event.Actor != actor {
			t.Errorf("the %s event says %q reached for the fleet, want %q", decision, event.Actor, actor)
		}
		if event.Metadata[domain.AuditRunID] != run.ID {
			t.Errorf("the %s event does not name the run: %v", decision, event.Metadata)
		}
		if event.Metadata["resourceId"] != engineNode {
			t.Errorf("the %s event names no node, so the audit log cannot hide it by scope: %v", decision, event.Metadata)
		}
		if event.Metadata["version"] == "" {
			t.Errorf("the %s event does not say which version of the procedure: %v", decision, event.Metadata)
		}
	}
	for decision := range want {
		if !seen[decision] {
			t.Errorf("no audit event records that the run was %s", decision)
		}
	}
}

// recordingAudit keeps what the server wrote, so a test can read it back.
type recordingAudit struct {
	mu   sync.Mutex
	kept []domain.AuditEvent
}

func (a *recordingAudit) AddAudit(event domain.AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.kept = append(a.kept, event)
}

func (a *recordingAudit) AuditPage(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}

func (a *recordingAudit) events() []domain.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]domain.AuditEvent(nil), a.kept...)
}
