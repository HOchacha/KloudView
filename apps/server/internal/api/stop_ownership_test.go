package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The outage somebody causes by stopping the right server from the wrong
// place. Each test is one door that could hold down or switch off the host a
// protection group is being served from, with nobody having declared anything.

const powerFenceOn = `{"name":"Cut the power of %s","targetId":%q,"kind":"server","operation":"power.fence"}`

func cutOn(node string) string { return fmt.Sprintf(powerFenceOn, node, node) }

const checkOn = `{"name":"Look at %s","targetId":%q,"operation":"service.status","parameters":{"service":"sshd"}}`

// moved is the ledger's primary having gone to the other host: a promote starts
// a new timeline, which is what the two reports then disagree on.
func (f *ownershipFixture) moved(timeline int64) {
	f.t.Helper()
	f.reportCluster(ownershipStandby, "agent-02", "primary")
	reports, err := f.server.protection.ProtectionReports(context.Background(), []string{ownershipStandby})
	if err != nil || len(reports) != 1 {
		f.t.Fatalf("%d reports, %v", len(reports), err)
	}
	reports[0].Report.Databases[0].Cluster.TimelineID = timeline
	reports[0].ObservedAt = time.Now().UTC()
	if _, err := f.server.protection.SaveProtectionReport(context.Background(), reports[0]); err != nil {
		f.t.Fatal(err)
	}
}

func (f *ownershipFixture) post(who, path, body string) (int, string) {
	f.t.Helper()
	return send(f.handler, asSubject(http.MethodPost, path, who, "", body))
}

func mustRefuseStop(t *testing.T, code int, raw string) {
	t.Helper()
	if code != http.StatusConflict {
		t.Fatalf("the host serving the ledger could be stopped -> %d: %s", code, raw)
	}
	for _, want := range []string{"live primary", "Ledger", "failover", "at the rack"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("the refusal does not say %q: %s", want, raw)
		}
	}
}

// ---- the run ----

func TestAProcedureThatWouldStopALivePrimaryDoesNotStart(t *testing.T) {
	for what, step := range map[string]string{
		"holding its unit down":       fenceOn(engineNode),
		"holding another unit down":   strings.ReplaceAll(fenceOn(engineNode), "ledger-db.service", "postgresql.service"),
		"cutting its power":           cutOn(engineNode),
		"an undo that holds it down":  fmt.Sprintf(`{"name":"Lift","targetId":%q,"operation":"service.unfence","parameters":{"service":"ledger-db.service"},"onFailure":"undo","undoOperation":"service.fence","undoParameters":{"service":"ledger-db.service"}}`, engineNode),
		"a step that names no server": stepPowerFence,
	} {
		t.Run(what, func(t *testing.T) {
			f := newOwnershipFixture(t)
			id := f.procedure("high", stepApprove, step)
			code, refusals := f.startRefusals(id, engineNode)
			if code != http.StatusConflict {
				t.Fatalf("it started -> %d", code)
			}
			refusal, ok := refusalNamed(refusals, domain.LimitLivePrimaryStop)
			if !ok {
				t.Fatalf("refused for something else: %+v", refusals)
			}
			mustRefuseStop(t, code, refusal.Reason)
			_, plan := f.post("alice", "/api/v1/runbook-runs/plan", fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q]}`, id, engineNode))
			if !strings.Contains(plan, domain.LimitLivePrimaryStop) {
				t.Fatalf("the dry run does not say so: %s", plan)
			}
		})
	}
}

// The primary was on the other host when the run was asked for. By the time
// somebody approves it, it is on this one.
func TestAnApprovalReadsWhoseLivePrimaryWouldStopAgain(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, fenceOn(ownershipStandby)}, ownershipStandby)
	f.moved(2)
	code, raw := f.post("bob", "/api/v1/runbook-runs/"+run.ID+"/approve", `{"reason":"go"}`)
	mustRefuseStop(t, code, raw)
	if !strings.Contains(raw, "stop_refused") {
		t.Fatalf("the refusal has another code: %s", raw)
	}
}

// And by the time the step begins.
func TestAStepReadsWhoseLivePrimaryWouldStopAgain(t *testing.T) {
	for what, step := range map[string]string{"held down": fenceOn(ownershipStandby), "switched off": cutOn(ownershipStandby)} {
		t.Run(what, func(t *testing.T) {
			f := newOwnershipFixture(t)
			run := f.runSteps(t, []string{stepApprove, fmt.Sprintf(checkOn, ownershipStandby, ownershipStandby), step}, ownershipStandby)
			f.approve(run.ID)
			f.moved(2)
			f.answerOn(ownershipStandby, run, 1, "succeeded", "active", "")
			stop := f.read(run.ID).Steps[2]
			if stop.OperationID != "" || stop.Status != domain.RunStepUnknown {
				t.Fatalf("the step went ahead: %+v", stop)
			}
			mustRefuseStop(t, http.StatusConflict, stop.Error)
		})
	}
}

// An undo is sent after the step was let through, and to the step's own host.
func TestAnUndoIsReadAgainAndGoesOnlyToItsOwnStepsHost(t *testing.T) {
	lift := fmt.Sprintf(`{"name":"Lift the hold","targetId":%q,"operation":"service.unfence","parameters":{"service":"ledger-db.service"},`+
		`"onFailure":"undo","undoOperation":"service.fence","undoParameters":{"service":"ledger-db.service"}}`, ownershipStandby)
	t.Run("only its own host", func(t *testing.T) {
		f := newOwnershipFixture(t)
		run := f.runSteps(t, []string{stepApprove, lift}, engineNode, ownershipStandby)
		f.approve(run.ID)
		f.answerOn(ownershipStandby, run, 1, "failed", "", "the mask would not come off")
		undo := f.read(run.ID).Steps[1].Undo
		if undo == nil || undo.OperationID == "" {
			t.Fatalf("the undo was not sent: %+v", undo)
		}
		operation, _ := f.memory.Operation(undo.OperationID)
		if len(operation.TargetIDs) != 1 || operation.TargetIDs[0] != ownershipStandby {
			t.Fatalf("the undo of a step on %s was sent to %v", ownershipStandby, operation.TargetIDs)
		}
	})
	t.Run("the primary moved there since", func(t *testing.T) {
		f := newOwnershipFixture(t)
		run := f.runSteps(t, []string{stepApprove, lift}, ownershipStandby)
		f.approve(run.ID)
		f.moved(2)
		f.answerOn(ownershipStandby, run, 1, "failed", "", "the mask would not come off")
		after := f.read(run.ID)
		if after.Steps[1].Undo != nil || after.Status != domain.RunNeedsPerson {
			t.Fatalf("the undo held the live primary down: run %s, %+v", after.Status, after.Steps[1])
		}
	})
}

// Lifting a hold that did not take is how a service comes back, so it goes out
// even where the step it undoes would now be refused.
func TestLiftingAHoldThatDidNotTakeIsNotAStop(t *testing.T) {
	f := newOwnershipFixture(t)
	hold := fmt.Sprintf(`{"name":"Hold","targetId":%q,"operation":"service.fence","parameters":{"service":"ledger-db.service"},`+
		`"onFailure":"undo","undoOperation":"service.unfence","undoParameters":{"service":"ledger-db.service"}}`, ownershipStandby)
	run := f.runSteps(t, []string{stepApprove, hold}, ownershipStandby)
	f.approve(run.ID)
	f.moved(2)
	f.answerOn(ownershipStandby, run, 1, "failed", "", "something is still listening on 5432")
	if undo := f.read(run.ID).Steps[1].Undo; undo == nil || undo.OperationID == "" {
		t.Fatalf("a primary was left held down: %+v", undo)
	}
}

// ---- the one-off operation, the batch and the old runbook route ----

func fenceBody(node string) string {
	return fmt.Sprintf(`{"type":"service.fence","targetIds":[%q],"reason":"stop it","batchSize":1,"maxFailures":0,`+
		`"parameters":{"service":"ledger-db.service"}}`, node)
}

func TestAOneOffOrABatchThatWouldStopALivePrimaryIsRefused(t *testing.T) {
	for _, path := range []string{"/api/v1/operations", "/api/v1/operation-batches"} {
		t.Run(path, func(t *testing.T) {
			f := newOwnershipFixture(t)
			body := func(node string) string {
				if strings.HasSuffix(path, "operations") {
					return strings.Replace(fenceBody(node), `"batchSize":1,"maxFailures":0,`, "", 1)
				}
				return fenceBody(node)
			}
			code, raw := f.post("alice", path, body(engineNode))
			mustRefuseStop(t, code, raw)

			code, raw = f.post("alice", path, body(ownershipStandby))
			if code != http.StatusCreated {
				t.Fatalf("a standby whose primary is up elsewhere -> %d: %s", code, raw)
			}
			f.moved(2)
			code, raw = f.post("bob", path+"/"+idOf(t, raw)+"/approve", `{}`)
			mustRefuseStop(t, code, raw)
		})
	}
}

// An approved stop can wait hours for a host that was away. What decides is
// where the primary is when the host comes for it.
func TestAStopWaitingForItsHostIsReadAgainAsTheHostTakesIt(t *testing.T) {
	f := newOwnershipFixture(t)
	code, raw := f.oneOff("service.fence", map[string]string{"service": "ledger-db.service"}, ownershipStandby)
	if code != http.StatusCreated {
		t.Fatalf("asking -> %d: %s", code, raw)
	}
	id := idOf(t, raw)
	if code, raw := f.post("bob", "/api/v1/operations/"+id+"/approve", `{}`); code != http.StatusOK {
		t.Fatalf("approving -> %d: %s", code, raw)
	}
	f.moved(2)
	request := httptest.NewRequest(http.MethodPost, "/", nil)
	request.SetPathValue("id", "agent-02")
	got := httptest.NewRecorder()
	f.server.claimOperation(got, request)
	if got.Code != http.StatusNoContent {
		t.Fatalf("the host was given the stop: %d %s", got.Code, got.Body.String())
	}
	operation, _ := f.memory.Operation(id)
	if operation.Status != "failed" || !strings.Contains(operation.Error, "live primary") {
		t.Fatalf("the operation does not say why: %+v", operation)
	}
}

// A procedure an older build stored with no approval step still runs on the old
// route, which has no engine to refuse it.
func TestTheOldRunbookRouteCannotStopALivePrimary(t *testing.T) {
	f := newOwnershipFixture(t)
	runbook := f.memory.PutRunbook(domain.Runbook{ID: "rb-old", Name: "Old", Risk: "high", Steps: []domain.RunbookStep{
		{Name: "Hold", Operation: "service.fence", Parameters: map[string]string{"service": "ledger-db.service"}}}})
	path := "/api/v1/runbooks/" + runbook.ID + "/execute"
	code, raw := f.post("alice", path, fmt.Sprintf(`{"targetIds":[%q],"reason":"stop it"}`, engineNode))
	mustRefuseStop(t, code, raw)
	code, raw = f.post("alice", path, fmt.Sprintf(`{"targetIds":[%q],"reason":"stop it"}`, ownershipStandby))
	if code != http.StatusCreated {
		t.Fatalf("a standby -> %d: %s", code, raw)
	}
	f.moved(2)
	code, raw = f.post("bob", "/api/v1/runbook-executions/"+idOf(t, raw)+"/approve", `{}`)
	mustRefuseStop(t, code, raw)
}

// ---- the power itself ----

func TestCuttingThePowerOfALivePrimaryDirectlyIsRefusedAndRecorded(t *testing.T) {
	f := newOwnershipFixture(t)
	fake := f.attachController(t)
	code, raw := f.post("alice", "/api/v1/power-controllers/"+engineNode+"/fence", `{"reason":"it is slow","runId":"run-of-the-ledger"}`)
	mustRefuseStop(t, code, raw)
	if resets := fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
	held, err := f.server.fenceAttempts.FenceAttempts(context.Background(), engineNode)
	if err != nil || len(held) != 1 || held[0].Outcome != domain.FenceRefused || !held[0].SentAt.IsZero() {
		t.Fatalf("the refusal is not on record as one: %+v %v", held, err)
	}
	// Reading the power stops nothing.
	if code, raw := f.post("alice", "/api/v1/power-controllers/"+engineNode+"/check", ""); code != http.StatusOK {
		t.Fatalf("reading its power -> %d: %s", code, raw)
	}
}

// ---- what is left alone ----

func TestStopsThatAreNobodysLivePrimaryAreLeftAlone(t *testing.T) {
	t.Run("a host in no group, even while the records cannot be read", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.server.protection = reportsUnreadable{f.server.protection}
		if code, raw := f.oneOff("service.fence", map[string]string{"service": "nginx.service"}, ownershipBystander); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
	t.Run("a restart where the primary is", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if code, raw := f.oneOff("service.restart", map[string]string{"service": "ledger-db.service"}, engineNode); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
	t.Run("the old primary once another host is on a later timeline", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.moved(2)
		if code, raw := f.oneOff("service.fence", map[string]string{"service": "ledger-db.service"}, engineNode); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
	t.Run("a group that declares no database", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.memory.PutProtectionGroup(domain.ProtectionGroup{ID: "group-web", Name: "Web",
			Sources: []domain.ProtectionSource{{ID: "s", Kind: domain.SourceResultFile, NodeID: ownershipBystander, Name: "site"}}})
		if code, raw := f.oneOff("service.fence", map[string]string{"service": "nginx.service"}, ownershipBystander); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
}

// ---- records that cannot say ----

type reportsUnreadable struct{ protectionStore }

func (reportsUnreadable) ProtectionReports(context.Context, []string) ([]domain.StoredProtectionReport, error) {
	return nil, errors.New("the connection was closed")
}

func TestRecordsThatCannotPlaceThePrimaryRefuseTheStop(t *testing.T) {
	stop := func(f *ownershipFixture, node string) (int, string) {
		return f.oneOff("service.fence", map[string]string{"service": "ledger-db.service"}, node)
	}
	t.Run("they cannot be read", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.server.protection = reportsUnreadable{f.server.protection}
		code, raw := stop(f, ownershipStandby)
		mustRefuseStop(t, code, raw)
	})
	t.Run("two hosts both say primary on one timeline", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.moved(1)
		for _, node := range []string{engineNode, ownershipStandby} {
			code, raw := stop(f, node)
			mustRefuseStop(t, code, raw)
		}
	})
	t.Run("a member that has reported nothing, and nobody reports the primary", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.reportCluster(engineNode, "agent-01", "standby")
		if _, ok := f.memory.AssignProtectionMembers(f.groupID, []domain.ProtectionMember{
			{NodeID: engineNode, Service: "ledger-db.service"}, {NodeID: ownershipStandby, Service: "ledger-db.service"},
			{NodeID: ownershipBystander, Service: "ledger-db.service"}}); !ok {
			t.Fatal("the group would not take its members")
		}
		code, raw := stop(f, ownershipBystander)
		if code != http.StatusConflict || !strings.Contains(raw, "no host of that group has reported") {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
}

// ---- the group's own run ----

// A failover of this group stops this group's host, and nothing else may touch
// the group's hosts while it runs or until they have reported since.
func TestOnlyTheGroupsOwnDeclaredRunStopsItsHosts(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())
	got := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if got.Code != http.StatusCreated {
		t.Fatalf("starting the failover = %d %s", got.Code, got.Body.String())
	}
	run := f.liveRun(decodeRunView(t, got.Body.Bytes()).ID)
	for index, step := range run.Procedure {
		if len(domain.StepStopClaims(step, run.TargetIDs)) == 0 {
			continue
		}
		if refusal := f.server.stepStopRefused(context.Background(), run, index); refusal != "" {
			t.Fatalf("the group's own failover may not carry out %q: %s", step.Name, refusal)
		}
		undeclared := run
		undeclared.DeclarationID = ""
		if refusal := f.server.stepStopRefused(context.Background(), undeclared, index); refusal == "" {
			t.Fatalf("a run nobody declared may carry out %q", step.Name)
		}
	}
	standby := []domain.StopClaim{{NodeID: drRecoveryNode}}
	if refusal := f.server.stopRefused(context.Background(), standby, ""); !strings.Contains(refusal, run.ID) {
		t.Fatalf("the host being promoted may be switched off while the failover runs: %q", refusal)
	}
	// Finished, and the promoted host still has its last word as a standby.
	f.finishRun(run.ID, domain.RunSucceeded)
	f.server.spendFinishedDeclarations(context.Background())
	if refusal := f.server.stopRefused(context.Background(), standby, ""); refusal == "" {
		t.Fatal("a reading from before the failover said the promoted host is only a standby")
	}
}

// Two groups on one host. Each group's own run may hold its own services down;
// switching the host off would take the other group with it.
func TestAGroupsOwnRunDoesNotSwitchOffAnotherGroupsPrimary(t *testing.T) {
	f := newOwnershipFixture(t)
	f.memory.PutProtectionGroup(domain.ProtectionGroup{ID: "group-cards", Name: "Cards", Sources: []domain.ProtectionSource{
		{ID: "cards", Kind: domain.SourcePostgreSQLReplication, NodeID: engineNode, Name: "cards"}}})
	if _, ok := f.memory.AssignProtectionMembers("group-cards", []domain.ProtectionMember{{NodeID: engineNode, Service: "cards-db.service"}}); !ok {
		t.Fatal("the group would not take its member")
	}
	refused := func(unit string) string {
		return f.server.stopRefused(context.Background(), []domain.StopClaim{{NodeID: engineNode, Unit: unit}}, "group-cards")
	}
	if refusal := refused("cards-db.service"); refusal != "" {
		t.Fatalf("a group's own run may not hold its own unit down: %s", refusal)
	}
	if refusal := refused("ledger-db.service"); refusal == "" {
		t.Fatal("one group's run held another group's primary down")
	}
	if refusal := refused(""); !strings.Contains(refusal, "Ledger") || !strings.Contains(refusal, "switch Ledger over first") {
		t.Fatalf("switching the shared host off: %q", refusal)
	}
}

// ---- the service address ----

// Taking the address off the live primary cuts every client off it, so it is
// held to what holding the database down is, at each door that could do it.
func TestTheAddressOfALivePrimaryIsNotTakenAway(t *testing.T) {
	off := func(node string) string {
		return fmt.Sprintf(`{"name":"Take the address off","targetId":%q,"operation":"vip.remove","parameters":{"vip":"ledger-vip"}}`, node)
	}
	refused := func(t *testing.T, code int, raw string) {
		t.Helper()
		if code != http.StatusConflict {
			t.Fatalf("the ledger's address could be taken off the host serving it -> %d: %s", code, raw)
		}
		saysAll(t, "the refusal", raw, "live primary", "ledger-vip", "Ledger", "on the host itself")
	}
	param := map[string]string{"vip": "ledger-vip"}
	t.Run("asking for a run", func(t *testing.T) {
		f := newOwnershipFixture(t)
		code, refusals := f.startRefusals(f.procedure("high", stepApprove, off(engineNode)), engineNode)
		refusal, _ := refusalNamed(refusals, domain.LimitLivePrimaryStop)
		refused(t, code, refusal.Reason)
	})
	t.Run("approving a run, and a step that begins", func(t *testing.T) {
		f := newOwnershipFixture(t)
		check := fmt.Sprintf(checkOn, ownershipStandby, ownershipStandby)
		waiting := f.runSteps(t, []string{stepApprove, off(ownershipStandby)}, ownershipStandby)
		f.moved(2)
		code, raw := f.post("bob", "/api/v1/runbook-runs/"+waiting.ID+"/approve", `{"reason":"go"}`)
		refused(t, code, raw)

		f = newOwnershipFixture(t)
		run := f.runSteps(t, []string{stepApprove, check, off(ownershipStandby)}, ownershipStandby)
		f.approve(run.ID)
		f.moved(2)
		f.answerOn(ownershipStandby, run, 1, "succeeded", "active", "")
		step := f.read(run.ID).Steps[2]
		if step.OperationID != "" {
			t.Fatalf("the step went ahead: %+v", step)
		}
		refused(t, http.StatusConflict, step.Error)
	})
	t.Run("a one-off, asked for and approved", func(t *testing.T) {
		f := newOwnershipFixture(t)
		code, raw := f.oneOff("vip.remove", param, engineNode)
		refused(t, code, raw)
		code, raw = f.oneOff("vip.remove", param, ownershipStandby)
		if code != http.StatusCreated {
			t.Fatalf("taking it off a standby -> %d: %s", code, raw)
		}
		f.moved(2)
		code, raw = f.post("bob", "/api/v1/operations/"+idOf(t, raw)+"/approve", `{}`)
		refused(t, code, raw)
	})
	t.Run("a batch", func(t *testing.T) {
		f := newOwnershipFixture(t)
		code, raw := f.post("alice", "/api/v1/operation-batches", fmt.Sprintf(`{"type":"vip.remove","targetIds":[%q],`+
			`"reason":"move it","batchSize":1,"maxFailures":0,"parameters":{"vip":"ledger-vip"}}`, engineNode))
		refused(t, code, raw)
	})
	t.Run("the old primary, once another host is on a later timeline", func(t *testing.T) {
		f := newOwnershipFixture(t)
		f.moved(2)
		if code, raw := f.oneOff("vip.remove", param, engineNode); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
	t.Run("a host in no group", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if code, raw := f.oneOff("vip.remove", param, ownershipBystander); code != http.StatusCreated {
			t.Fatalf("-> %d: %s", code, raw)
		}
	})
}
