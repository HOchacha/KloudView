package api

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A run the engine handed over, because the agent could not say whether the
// restart took effect. Every test here starts from this, because it is the
// state the whole item is about: the host may carry the change, and only
// somebody who looks can say.
func (f *engineFixture) handedOver(steps ...string) runView {
	f.t.Helper()
	if len(steps) == 0 {
		steps = []string{stepRestart, stepStatus}
	}
	run := f.start(f.procedure("high", steps...), "alice")
	f.report(run.ID, 0, `{"status":"failed","result":"","error":"nobody knows","repeat":true,"outcomeUnknown":true}`)
	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson {
		f.t.Fatalf("the run is %s, want a run waiting for a person", after.Status)
	}
	return after
}

// passDeadline puts a run's clock where it would be if nobody had been at the
// console: started that long ago, and out of time. The run is otherwise
// untouched, so what follows is the engine's own reading of a run past its
// limit.
func (f *engineFixture) passDeadline(runID string, age time.Duration) {
	f.t.Helper()
	current, found, err := f.runs.Run(f.t.Context(), runID)
	if err != nil || !found {
		f.t.Fatalf("reading the run: %v", err)
	}
	started := time.Now().UTC().Add(-age)
	deadline := started.Add(time.Minute)
	current.StartedAt = &started
	current.DeadlineAt = &deadline
	expected := current.UpdatedAt
	current.UpdatedAt = time.Now().UTC()
	if err := f.runs.SaveRun(f.t.Context(), current, expected, nil, nil); err != nil {
		f.t.Fatalf("moving the run's clock: %v", err)
	}
}

// stop ends a run so its node is free for the next one: one node carries out
// one procedure at a time.
func (f *engineFixture) stop(runID string) {
	f.t.Helper()
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+runID+"/stop", "alice", "", `{"reason":"done with it"}`)); code != http.StatusOK {
		f.t.Fatalf("stopping -> %d %s", code, raw)
	}
}

// observe sends one person's reading of the host and what they chose to do.
func (f *engineFixture) observe(runID, subject, body string) (int, string) {
	f.t.Helper()
	return send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+runID+"/observe", subject, "", body))
}

// ---- the three choices ----

// "The step did take effect." The procedure carries on from the next step, and
// the step itself still reads as unknown: a person's word is on the record as
// a person's word, not as something the engine saw.
func TestAPersonWhoFoundTheStepTookEffectLetsTheRunCarryOn(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()

	code, raw := f.observe(run.ID, "bob", `{"observation":"systemctl says it is active on the host","choice":"continue"}`)
	if code != http.StatusOK {
		t.Fatalf("recording what was found -> %d %s", code, raw)
	}

	after := f.read(run.ID)
	if after.Status != domain.RunRunning && after.Status != domain.RunSucceeded {
		t.Fatalf("the run is %s, want it carrying on", after.Status)
	}
	if after.Steps[0].Status != domain.RunStepUnknown {
		t.Errorf("the step reads as %s; a person saying so is not the engine seeing it", after.Steps[0].Status)
	}
	if !strings.Contains(after.Steps[0].Decision, "bob") {
		t.Errorf("the step does not say who let it through: %q", after.Steps[0].Decision)
	}
	// The next step went to the host, which is what carrying on means.
	if after.Steps[1].Status == domain.RunStepPending {
		t.Errorf("the step after it is still pending: %+v", after.Steps[1])
	}
}

// "It did not take effect." The action really does go to the host again, which
// takes a key the agent has not seen: a redelivery of the old key is answered
// from its ledger without anything happening.
func TestAPersonWhoFoundTheStepDidNotTakeEffectSendsItAgainUnderANewKey(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	before := f.read(run.ID).Steps[0].IdempotencyKey
	if before == "" {
		t.Fatal("the step carries no key")
	}

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is still down on the host","choice":"again"}`)
	if code != http.StatusOK {
		t.Fatalf("recording what was found -> %d %s", code, raw)
	}

	after := f.read(run.ID)
	if after.Status != domain.RunRunning {
		t.Fatalf("the run is %s, want it running the step again", after.Status)
	}
	step := after.Steps[0]
	if step.IdempotencyKey == before {
		t.Fatalf("the step went again under the key the agent has already answered: %s", step.IdempotencyKey)
	}
	if len(step.IdempotencyKey) != 32 {
		t.Errorf("the new key is %q", step.IdempotencyKey)
	}
	if step.Status != domain.RunStepDispatched || step.OperationID == "" {
		t.Fatalf("the step is %s with operation %q, want it sent to the host", step.Status, step.OperationID)
	}
	// And the host really is given it: a claim finds an operation carrying the
	// new key, not the old one.
	operation, ok := f.memory.Operation(step.OperationID)
	if !ok {
		t.Fatal("the operation the step names does not exist")
	}
	if operation.IdempotencyKey != step.IdempotencyKey {
		t.Errorf("the operation carries %s and the step %s", operation.IdempotencyKey, step.IdempotencyKey)
	}
	if !strings.Contains(step.Decision, "bob") {
		t.Errorf("the step does not say who sent it again: %q", step.Decision)
	}
}

// "Stop." The same ending the stop button gives, recorded as the reading that
// led to it.
func TestAPersonWhoFoundTheHostNeedsSomethingElseStopsTheRun(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()

	code, raw := f.observe(run.ID, "bob", `{"observation":"the disk is full; this needs a person on the console","choice":"stop"}`)
	if code != http.StatusOK {
		t.Fatalf("recording what was found -> %d %s", code, raw)
	}

	after := f.read(run.ID)
	if after.Status != domain.RunStopped {
		t.Fatalf("the run is %s, want stopped", after.Status)
	}
	if after.StoppedBy != "bob" || !strings.Contains(after.StopReason, "disk is full") {
		t.Errorf("the run was stopped by %q for %q", after.StoppedBy, after.StopReason)
	}
	// Nothing more may be recorded about a run that has finished.
	if code, _ := f.observe(run.ID, "bob", `{"observation":"and again","choice":"continue"}`); code != http.StatusConflict {
		t.Errorf("a stopped run took another choice: %d", code)
	}
}

// A choice the product does not have, and a choice with nothing written down,
// are both refused before anything moves. The record of why a half-finished
// recovery was let through is the whole reason a person is asked.
func TestAChoiceWithNothingWrittenDownIsRefused(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	for _, body := range []string{
		`{"observation":"it is up","choice":"carry-on"}`,
		`{"observation":"it is up","choice":""}`,
		`{"observation":"","choice":"continue"}`,
		`{"observation":"   ","choice":"again"}`,
	} {
		if code, raw := f.observe(run.ID, "bob", body); code != http.StatusBadRequest {
			t.Errorf("%s -> %d %s", body, code, raw)
		}
	}
	if after := f.read(run.ID); after.Status != domain.RunNeedsPerson {
		t.Errorf("a refused choice moved the run to %s", after.Status)
	}
}

// ---- who may decide ----

// The approve grant, because it is the same judgement as approving the run:
// whether this fleet may be acted on next. Reading a run is not deciding about
// it, and neither is stopping one.
func TestRecordingWhatWasFoundNeedsTheApproveGrant(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "stopper", Name: "Stopper", Permissions: []access.Permission{
		{Resource: "runbook-runs", Action: "read"}, {Resource: "runbook-runs", Action: "stop"},
	}})
	engine.PutBinding(access.Binding{ID: "b-stopper", SubjectID: "dave", RoleID: role.ID, ScopeID: "scope-global"})

	if code, raw := f.observe(run.ID, "dave", `{"observation":"it is up","choice":"continue"}`); code != http.StatusForbidden {
		t.Fatalf("somebody who may only read and stop recorded a reading: %d %s", code, raw)
	}
	if after := f.read(run.ID); after.Status != domain.RunNeedsPerson {
		t.Errorf("the run moved to %s", after.Status)
	}
}

// The separation rule an approval has, for the same reason: the person whose
// procedure this is should not be the only person who ever looked at the host
// it was carried out on.
func TestThePersonWhoAskedForTheRunCannotRecordWhatWasFound(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()

	code, raw := f.observe(run.ID, "alice", `{"observation":"looks fine to me","choice":"continue"}`)
	if code != http.StatusConflict || !strings.Contains(raw, "self_observation_refused") {
		t.Fatalf("the requester recorded their own reading: %d %s", code, raw)
	}
	if after := f.read(run.ID); after.Status != domain.RunNeedsPerson {
		t.Fatalf("the run moved to %s", after.Status)
	}

	// A role that names approve-self carries it, exactly as it does for an
	// approval. A wildcard does not, which is what the refusal above proves.
	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "alone", Name: "Alone", Permissions: []access.Permission{
		{Resource: "runbooks", Action: "*"},
		{Resource: "runbook-runs", Action: "read"},
		{Resource: "runbook-runs", Action: "create"},
		{Resource: "runbook-runs", Action: "approve"},
		{Resource: "runbook-runs", Action: "approve-self"},
	}})
	engine.PutBinding(access.Binding{ID: "b-alone", SubjectID: "erin", RoleID: role.ID, ScopeID: "scope-global"})
	// The node is let go first: one node carries out one procedure at a time,
	// and a run waiting for a person still holds the node it was carried out on.
	f.stop(run.ID)
	second := f.start(f.procedure("high", stepRestart, stepStatus), "erin")
	f.report(second.ID, 0, `{"status":"failed","result":"","error":"nobody knows","repeat":true,"outcomeUnknown":true}`)
	if code, raw := f.observe(second.ID, "erin", `{"observation":"the unit is up on the host","choice":"continue"}`); code != http.StatusOK {
		t.Fatalf("a role holding approve-self was refused: %d %s", code, raw)
	}
}

// Two people are looking at the same handover, which is the ordinary case: one
// of them is on the host and one is on the console. The second choice to
// arrive lands on the run as the first one left it, or not at all -- it never
// sends the step twice.
func TestTwoPeopleDecidingAtOnceSettleOnOneChoice(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()

	var wait sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]string, 2)
	choices := []string{
		`{"observation":"the unit is up on the host","choice":"continue"}`,
		`{"observation":"the unit is still down","choice":"again"}`,
	}
	for index, body := range choices {
		wait.Add(1)
		go func() {
			defer wait.Done()
			codes[index], bodies[index] = f.observe(run.ID, "bob", body)
		}()
	}
	wait.Wait()

	accepted := 0
	for index, code := range codes {
		switch code {
		case http.StatusOK:
			accepted++
		case http.StatusConflict:
			if !strings.Contains(bodies[index], "run_not_awaiting_person") && !strings.Contains(bodies[index], "run_changed") {
				t.Errorf("the refused choice says %s", bodies[index])
			}
		default:
			t.Errorf("choice %d answered %d %s", index, code, bodies[index])
		}
	}
	if accepted != 1 {
		t.Fatalf("%d of two choices were accepted: %v", accepted, codes)
	}
	// Whichever won, the step went to the host at most once more.
	after := f.read(run.ID)
	if after.Steps[0].Attempts > 2 {
		t.Errorf("the step was sent %d times", after.Steps[0].Attempts)
	}
}

// ---- the limits still apply ----

// Sending a step again is sending an action to a node, and the cap on how many
// times one action reaches one node in an hour is what stands between a
// recovery and a restart loop. A person pressing the button is exactly the
// hand a loop needs, so the cap holds against them too.
func TestSendingAStepAgainStillAnswersToThePerHourCap(t *testing.T) {
	f := newEngineFixture(t)
	f.server.WithRunLimits(domain.RunLimits{
		ActionsPerTargetPerHour: 1, ParallelRuns: 8,
		StepTimeout: 5 * time.Minute, RunTimeout: time.Hour, ApprovalValidity: 15 * time.Minute,
	})
	run := f.handedOver()

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is still down","choice":"again"}`)
	if code != http.StatusConflict {
		t.Fatalf("a step past the hourly cap went again: %d %s", code, raw)
	}
	if !strings.Contains(raw, domain.LimitActionsPerHour) {
		t.Errorf("the refusal does not name the limit: %s", raw)
	}
	if after := f.read(run.ID); after.Status != domain.RunNeedsPerson {
		t.Errorf("the run moved to %s", after.Status)
	}
	// The other two choices are still open: neither sends anything to a host.
	if code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is up after all","choice":"continue"}`); code != http.StatusOK {
		t.Errorf("carrying on was refused by an action limit: %d %s", code, raw)
	}
}

// A run past its total time limit does not quietly carry on because somebody
// pressed a button. More time is asked for explicitly, in seconds, by the
// person recording what they found, and no run goes past the cap however
// often it is asked.
func TestARunPastItsTimeLimitNeedsMoreTimeAskedForExplicitly(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	// The limit passes while the handover sits there, which is exactly how a
	// run reaches this state: nobody was at the console.
	f.passDeadline(run.ID, time.Minute)

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is up on the host","choice":"continue"}`)
	if code != http.StatusConflict || !strings.Contains(raw, "run_past_deadline") {
		t.Fatalf("a run past its limit carried on without being given more time: %d %s", code, raw)
	}
	if !strings.Contains(raw, domain.RunLifetimeCap.String()) {
		t.Errorf("the refusal does not name the cap: %s", raw)
	}
	if after := f.read(run.ID); after.Status != domain.RunNeedsPerson {
		t.Fatalf("the run moved to %s", after.Status)
	}

	// Stopping never needs more time: it only ever moves the fleet towards
	// doing less.
	code, raw = f.observe(run.ID, "bob", `{"observation":"out of time and out of ideas","choice":"stop"}`)
	if code != http.StatusOK {
		t.Fatalf("stopping a run past its limit was refused: %d %s", code, raw)
	}
}

// The same run, given the time it asked for, carries on -- and the record says
// who gave it.
func TestARunGivenMoreTimeByAPersonCarriesOn(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	f.passDeadline(run.ID, time.Minute)

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is up on the host","choice":"continue","extendSeconds":600}`)
	if code != http.StatusOK {
		t.Fatalf("recording what was found with more time -> %d %s", code, raw)
	}
	after := f.read(run.ID)
	if after.Status == domain.RunNeedsPerson {
		t.Fatalf("the run is still waiting for a person")
	}
	if after.DeadlineAt == nil || !after.DeadlineAt.After(time.Now().UTC()) {
		t.Fatalf("the run's limit is %v", after.DeadlineAt)
	}
	if !containsEvent(f, run.ID, "run-extended") {
		t.Error("the record does not say the run was given more time")
	}
}

// Past the cap there is no more time to give, whoever asks and however they
// phrase it. What is left of the recovery is a new procedure, which is a fresh
// decision rather than the fourth hour of an old one.
func TestNoRunMayBeGivenTimePastTheLifetimeCap(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	// Started five hours ago: past the four-hour cap whatever its own limit
	// was set to.
	f.passDeadline(run.ID, 5*time.Hour)

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit is up on the host","choice":"continue","extendSeconds":600}`)
	if code != http.StatusConflict || !strings.Contains(raw, "run_past_lifetime_cap") {
		t.Fatalf("a run five hours old was given more time: %d %s", code, raw)
	}
	if !strings.Contains(raw, domain.RunLifetimeCap.String()) {
		t.Errorf("the refusal does not name the cap: %s", raw)
	}
	// And an extension inside the cap is cut to it rather than quietly
	// granted in full.
	f.stop(run.ID)
	second := f.handedOver()
	f.passDeadline(second.ID, 3*time.Hour+59*time.Minute)
	if code, raw := f.observe(second.ID, "bob", `{"observation":"the unit is up","choice":"continue","extendSeconds":36000}`); code != http.StatusOK {
		t.Fatalf("an extension inside the cap was refused: %d %s", code, raw)
	}
	after := f.read(second.ID)
	if after.DeadlineAt == nil {
		t.Fatal("the run has no limit at all")
	}
	if limit := after.DeadlineAt.Sub(*after.StartedAt); limit > domain.RunLifetimeCap {
		t.Errorf("the run was given %s from its start, past the %s cap", limit, domain.RunLifetimeCap)
	}
}

// ---- the record ----

// Every one of the three choices is on the run's own record, with who made it
// and what they saw, and in the audit log beside every other reach for the
// fleet. A recovery that was finished by hand has to read as one afterwards.
func TestWhatAPersonFoundIsOnTheRecord(t *testing.T) {
	for _, choice := range []string{observeContinue, observeAgain, observeStop} {
		t.Run(choice, func(t *testing.T) {
			f := newEngineFixture(t)
			log := &recordingAudit{}
			f.server.WithAuditLog(log)
			run := f.handedOver()

			found := "the unit on the host reads " + choice
			if code, raw := f.observe(run.ID, "bob",
				fmt.Sprintf(`{"observation":%q,"choice":%q}`, found, choice)); code != http.StatusOK {
				t.Fatalf("recording what was found -> %d %s", code, raw)
			}

			_, record := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/timeline", "alice", "", ""))
			for _, want := range []string{`"observed"`, found, "bob"} {
				if !strings.Contains(record, want) {
					t.Errorf("the record does not carry %q: %s", want, record)
				}
			}
			audited := false
			for _, event := range log.events() {
				if event.Metadata["decision"] == "observed-"+choice && event.Actor == "bob" &&
					strings.Contains(event.Metadata["reason"], choice) {
					audited = true
				}
			}
			if !audited {
				t.Errorf("the audit log does not say bob decided %q: %+v", choice, log.events())
			}
		})
	}
}

// The other way a run reaches a person: a step that passed its own time limit
// with no answer at all, which the engine has always recorded as unknown. The
// same three choices apply, because the question is the same -- somebody has
// to look at the host and say what is there.
func TestAStepThatRanOutOfTimeIsDecidedTheSameWay(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.procedure("high", stepRestart, stepStatus), "alice")
	// The node holds the step and says nothing. Past the step's limit the
	// engine closes the operation and asks a person.
	f.expireStep(run.ID, 0)
	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson || after.Steps[0].Status != domain.RunStepUnknown {
		t.Fatalf("run %s, step %s: a step that ran out of time did not reach a person", after.Status, after.Steps[0].Status)
	}

	code, raw := f.observe(run.ID, "bob", `{"observation":"the unit never came back up on the host","choice":"again"}`)
	if code != http.StatusOK {
		t.Fatalf("recording what was found -> %d %s", code, raw)
	}
	again := f.read(run.ID)
	if again.Status != domain.RunRunning || again.Steps[0].IdempotencyKey == after.Steps[0].IdempotencyKey {
		t.Fatalf("the run is %s and the step's key is %s", again.Status, again.Steps[0].IdempotencyKey)
	}
}

// expireStep puts a step's own time limit in the past and lets the engine read
// it, which is what a node that goes quiet looks like from here.
func (f *engineFixture) expireStep(runID string, index int) {
	f.t.Helper()
	current, found, err := f.runs.Run(f.t.Context(), runID)
	if err != nil || !found {
		f.t.Fatalf("reading the run: %v", err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	current.Steps[index].DeadlineAt = &past
	expected := current.UpdatedAt
	current.UpdatedAt = time.Now().UTC()
	if err := f.runs.SaveRun(f.t.Context(), current, expected, nil, nil); err != nil {
		f.t.Fatalf("moving the step's clock: %v", err)
	}
	f.server.advanceRun(f.t.Context(), runID)
}

// A check that failed is a step a person may ask for again once they have put
// the host right by hand. Nothing is sent to a host for it, so no action limit
// applies -- but it does not answer from the reading it already failed on:
// whatever the person did happened after that reading was taken.
func TestACheckSentAgainWaitsForAReadingTakenAfterThePersonLooked(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.procedure("high", stepRestart, checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")
	// A reading taken after the restart, which says the unit is down.
	f.reportServices(f.beat().FactsToken, "sshd.service", "failed")
	f.server.advanceRun(t.Context(), run.ID)
	after := f.read(run.ID)
	if after.Status != domain.RunNeedsPerson || after.Steps[1].Status != domain.RunStepFailed {
		t.Fatalf("run %s, step %s: the check did not fail on a fresh reading", after.Status, after.Steps[1].Status)
	}

	code, raw := f.observe(run.ID, "bob", `{"observation":"I started the unit by hand; check it again","choice":"again"}`)
	if code != http.StatusOK {
		t.Fatalf("asking for the check again -> %d %s", code, raw)
	}
	again := f.read(run.ID)
	if again.Status != domain.RunWaiting && again.Status != domain.RunRunning {
		t.Fatalf("the run is %s", again.Status)
	}
	// The reading it already failed on is behind the line now: the check rests
	// until the node reports again rather than failing a second time on it.
	if again.Steps[1].Status == domain.RunStepFailed {
		t.Fatalf("the check answered from the reading it had already failed on: %q", again.Steps[1].Evidence)
	}
	if !f.waitingForReading(run.ID, 1) {
		t.Errorf("the check is not waiting for a new reading: %+v", again.Steps[1])
	}
	// And it settles on the first reading taken after the person looked.
	f.reportServices(f.beat().FactsToken, "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)
	if settled := f.read(run.ID); settled.Status != domain.RunSucceeded {
		t.Fatalf("the run is %s: %q", settled.Status, settled.Steps[1].Evidence)
	}
}

// The record must not assert a finding the person did not make.
//
// Measured in the field: an operator answered `continue` and wrote that side
// A's agent was gone, so nothing on that host could hold its unit down and the
// step could never settle, and they were letting the procedure carry on to the
// power fence. The record said "a person found that this step took effect" --
// while the engine's very next line branched on the step being unknown. One run
// asserting both, and the operator's own reasoning kept only on the timeline.
func TestCarryingOnPastAStepIsNotRecordedAsFindingItWorked(t *testing.T) {
	f := newEngineFixture(t)
	run := f.handedOver()
	wrote := "this host's agent is gone, so nothing on it can hold the unit down and this step can never settle. " +
		"I am letting the procedure carry on to the power fence"
	if code, raw := f.observe(run.ID, "bob",
		fmt.Sprintf(`{"observation":%q,"choice":%q}`, wrote, observeContinue)); code != http.StatusOK {
		t.Fatalf("recording what was found -> %d %s", code, raw)
	}

	after := f.read(run.ID)
	step := after.Steps[0]
	if strings.Contains(step.Decision, "took effect") {
		t.Errorf("the record says the step took effect on a person's say-so: %q", step.Decision)
	}
	if !strings.Contains(step.Decision, "carry on past this step") || !strings.Contains(step.Decision, "bob") {
		t.Errorf("the decision does not say what bob actually did: %q", step.Decision)
	}
	if step.Status != domain.RunStepUnknown {
		t.Errorf("the step itself reads %s: a person's word must not change what the engine saw", step.Status)
	}
	// And their own words are on the step, not only on the timeline.
	if step.Observation != wrote || step.ObservedBy != "bob" {
		t.Errorf("the step does not carry what bob wrote: %q by %q", step.Observation, step.ObservedBy)
	}

}

// A person's own words go on the step whichever of the three they chose, so a
// rerun and a stop are as answerable as an override.
func TestEveryChoiceKeepsThePersonsOwnWordsOnTheStep(t *testing.T) {
	for _, choice := range []string{observeContinue, observeAgain, observeStop} {
		t.Run(choice, func(t *testing.T) {
			f := newEngineFixture(t)
			run := f.handedOver()
			wrote := "what I did about it, answering " + choice
			if code, raw := f.observe(run.ID, "bob",
				fmt.Sprintf(`{"observation":%q,"choice":%q}`, wrote, choice)); code != http.StatusOK {
				t.Fatalf("recording what was found -> %d %s", code, raw)
			}
			step := f.read(run.ID).Steps[0]
			if step.Observation != wrote || step.ObservedBy != "bob" {
				t.Fatalf("the step does not carry what bob wrote: %q by %q", step.Observation, step.ObservedBy)
			}
			// And no choice records a finding on bob's behalf. Answering says
			// what bob asked for; what bob established is in bob's own words,
			// and this product cannot tell the two apart for him.
			if strings.Contains(step.Decision, "found that") {
				t.Errorf("answering %q records a finding bob did not make: %q", choice, step.Decision)
			}
		})
	}
}

// A step's own duration must not absorb however long somebody took to answer
// it. Measured on a real run: a fence step that gave up after 123.97 seconds
// read 124.96 once the answer landed, and the only way to get the step's own
// figure was to read the run before anybody answered -- in the one account
// whose purpose is to say where the recovery time went.
func TestAnsweringAStepDoesNotStretchHowLongTheStepTook(t *testing.T) {
	for _, choice := range []string{observeContinue, observeAgain, observeStop} {
		t.Run(choice, func(t *testing.T) {
			f := newEngineFixture(t)
			run := f.handedOver()
			before := f.read(run.ID).Steps[0]
			if before.FinishedAt == nil {
				t.Fatal("a step that handed over carries no finish to protect")
			}
			finished := *before.FinishedAt
			if before.AnsweredAt != nil {
				t.Fatal("a step nobody has answered carries a time somebody answered it")
			}

			if code, raw := f.observe(run.ID, "bob",
				fmt.Sprintf(`{"observation":"what I found","choice":%q}`, choice)); code != http.StatusOK {
				t.Fatalf("recording what was found -> %d %s", code, raw)
			}

			after := f.read(run.ID).Steps[0]
			if after.AnsweredAt == nil {
				t.Fatal("the step does not say when it was answered")
			}
			if after.AnsweredAt.Before(finished) {
				t.Errorf("the step was answered at %s, before it finished at %s", after.AnsweredAt, finished)
			}
			if choice == observeAgain {
				// A step going again has not finished: its finish is cleared
				// and set afresh when the second attempt settles. The answer
				// stands as the moment the handover was answered, and the
				// record reports no wait against a finish that came later.
				if after.FinishedAt != nil {
					t.Errorf("a step being sent again still carries a finish: %v", after.FinishedAt)
				}
				return
			}
			if after.FinishedAt == nil || !after.FinishedAt.Equal(finished) {
				t.Errorf("the step's finish moved from %s to %v when it was answered", finished, after.FinishedAt)
			}
		})
	}
}
