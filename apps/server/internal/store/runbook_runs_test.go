package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// openRuns gives one test a database of its own and the run store on it. Each
// test writes to the tables the engine's record lives in, and several of them
// lock rows or count whole tables, so they cannot share a database.
func openRuns(t *testing.T) (context.Context, *PostgresRuns, string) {
	t.Helper()
	ctx := context.Background()
	databaseURL := pgtest.Fresh(t)
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return ctx, database.Runs(), databaseURL
}

// aMoment is a time the database keeps to the microsecond, so a value written
// and read back compares equal.
func aMoment(offset time.Duration) time.Time {
	return time.Now().UTC().Truncate(time.Microsecond).Add(offset)
}

// aRun is one execution of a three step procedure against one node, as the
// engine hands it to the store when a person asks for it.
func aRun(id, target, status string, created time.Time) domain.RunbookRun {
	procedure := []domain.RunbookStep{
		{Name: "stop the service", Operation: "service.restart", Parameters: map[string]string{"service": "postgresql"}},
		{Name: "wait for the port", Kind: domain.RunStepWait, Condition: &domain.RunCondition{Fact: domain.FactPortListening, Port: 5432}},
		{Name: "check the service", Kind: domain.RunStepVerify, Condition: &domain.RunCondition{Fact: domain.FactServiceState, Unit: "postgresql", Expect: "active"}},
	}
	steps := make([]domain.RunbookRunStep, 0, len(procedure))
	for index, step := range procedure {
		steps = append(steps, domain.RunbookRunStep{
			Index:          index,
			Name:           step.Name,
			Kind:           domain.RunStepKind(step),
			Operation:      step.Operation,
			Status:         domain.RunStepPending,
			IdempotencyKey: domain.StepIdempotencyKey(id, index, 2, 0),
		})
	}
	return domain.RunbookRun{
		ID: id, RunbookID: "rb-1", RunbookName: "restart postgresql", RunbookVersion: 2,
		StepsFingerprint: domain.StepsFingerprint(procedure), Procedure: procedure,
		TargetIDs: []string{target}, TargetsFingerprint: domain.TargetsFingerprint([]string{target}),
		Status: status, Cursor: 0, Steps: steps,
		RequestedBy: "oncall@kloudview", Reason: "the database is down",
		CreatedAt: created, UpdatedAt: created,
	}
}

// anApproval is the decision the first step waits for.
func anApproval(id string, run domain.RunbookRun) domain.RunbookApproval {
	return domain.RunbookApproval{
		ID: id, RunID: run.ID, StepIndex: 0,
		RunbookVersion: run.RunbookVersion, StepsFingerprint: run.StepsFingerprint,
		TargetsFingerprint: run.TargetsFingerprint, RequestedBy: run.RequestedBy,
		Status: domain.ApprovalPending, CreatedAt: run.CreatedAt,
		ExpiresAt: run.CreatedAt.Add(15 * time.Minute),
	}
}

// anEvent is one line of a run's record.
func anEvent(runID string, sequence int, event string, at time.Time) domain.RunbookTimelineEvent {
	return domain.RunbookTimelineEvent{
		RunID: runID, Sequence: sequence, At: at, Event: event,
		StepIndex: 0, Actor: "oncall@kloudview", Detail: "asked for by the person on duty",
	}
}

// A run is the record of what a procedure did, so it has to come back exactly
// as it went in: the procedure it ran, the state of every step, the approval
// that let it start and every line of its timeline.
func TestARunIsWrittenAndReadBackWhole(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-1", "node-a", domain.RunAwaitingApproval, created)
	deadline := created.Add(time.Hour)
	run.DeadlineAt = &deadline
	approval := anApproval("ap-1", run)
	events := []domain.RunbookTimelineEvent{
		anEvent(run.ID, 1, "run-requested", created),
		anEvent(run.ID, 2, "approval-asked", created.Add(time.Second)),
	}
	if err := runs.CreateRun(ctx, run, &approval, events); err != nil {
		t.Fatal(err)
	}

	stored, ok, err := runs.Run(ctx, run.ID)
	if err != nil || !ok {
		t.Fatalf("reading the run back: ok=%v err=%v", ok, err)
	}
	if stored.RunbookName != run.RunbookName || stored.RunbookVersion != run.RunbookVersion {
		t.Errorf("the run names %q version %d, wrote %q version %d", stored.RunbookName, stored.RunbookVersion, run.RunbookName, run.RunbookVersion)
	}
	if stored.StepsFingerprint != run.StepsFingerprint || stored.TargetsFingerprint != run.TargetsFingerprint {
		t.Errorf("the fingerprints came back as %q/%q", stored.StepsFingerprint, stored.TargetsFingerprint)
	}
	if len(stored.Procedure) != 3 || stored.Procedure[0].Parameters["service"] != "postgresql" {
		t.Errorf("the procedure came back as %+v", stored.Procedure)
	}
	if len(stored.Steps) != 3 || stored.Steps[1].Kind != domain.RunStepWait {
		t.Errorf("the steps came back as %+v", stored.Steps)
	}
	if len(stored.TargetIDs) != 1 || stored.TargetIDs[0] != "node-a" {
		t.Errorf("the targets came back as %v", stored.TargetIDs)
	}
	if !stored.CreatedAt.Equal(created) || stored.DeadlineAt == nil || !stored.DeadlineAt.Equal(deadline) {
		t.Errorf("the times came back as created=%v deadline=%v", stored.CreatedAt, stored.DeadlineAt)
	}
	if stored.RequestedBy != run.RequestedBy || stored.Reason != run.Reason {
		t.Errorf("who asked came back as %q/%q", stored.RequestedBy, stored.Reason)
	}

	read, ok, err := runs.Approval(ctx, approval.ID)
	if err != nil || !ok {
		t.Fatalf("reading the approval: ok=%v err=%v", ok, err)
	}
	if read.StepsFingerprint != approval.StepsFingerprint || !read.ExpiresAt.Equal(approval.ExpiresAt) {
		t.Errorf("the approval came back as %+v", read)
	}
	forStep, ok, err := runs.ApprovalForRun(ctx, run.ID, 0)
	if err != nil || !ok || forStep.ID != approval.ID {
		t.Fatalf("the step's approval came back as %q ok=%v err=%v", forStep.ID, ok, err)
	}

	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline) != 2 || timeline[0].Event != "run-requested" || timeline[1].Sequence != 2 {
		t.Fatalf("the timeline came back as %+v", timeline)
	}
	if timeline[0].Actor != "oncall@kloudview" || timeline[0].Detail == "" || !timeline[0].At.Equal(created) {
		t.Errorf("the first line came back as %+v", timeline[0])
	}
}

// Two people pressing start at the same moment must not both get a run on one
// node. The refusal is the database's, so it holds however the two writes
// interleave.
func TestTwoCreatesForOneNodeLeaveExactlyOneRun(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	first := aRun("run-first", "node-a", domain.RunAwaitingApproval, created)
	second := aRun("run-second", "node-a", domain.RunAwaitingApproval, created)

	both := make([]error, 2)
	start := make(chan struct{})
	var waiting, done sync.WaitGroup
	waiting.Add(2)
	done.Add(2)
	for index, run := range []domain.RunbookRun{first, second} {
		go func() {
			defer done.Done()
			waiting.Done()
			<-start
			both[index] = runs.CreateRun(ctx, run, nil, []domain.RunbookTimelineEvent{anEvent(run.ID, 1, "run-requested", created)})
		}()
	}
	waiting.Wait()
	close(start)
	done.Wait()

	winners, refused := 0, 0
	for _, err := range both {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrRunInFlight):
			refused++
		default:
			t.Fatalf("a create failed for another reason: %v", err)
		}
	}
	if winners != 1 || refused != 1 {
		t.Fatalf("%d creates won and %d were refused; exactly one of each is the point", winners, refused)
	}
	holding, err := runs.RunsHoldingTarget(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(holding) != 1 {
		t.Fatalf("%d runs hold node-a: %+v", len(holding), holding)
	}
	// The loser left nothing behind: its row, its steps and its timeline all
	// went with the transaction that was refused.
	if _, ok, err := runs.Run(ctx, holding[0].ID); err != nil || !ok {
		t.Fatalf("the winner is not readable: ok=%v err=%v", ok, err)
	}
	loser := "run-first"
	if holding[0].ID == loser {
		loser = "run-second"
	}
	if _, ok, err := runs.Run(ctx, loser); err != nil || ok {
		t.Fatalf("the refused run is still on record: ok=%v err=%v", ok, err)
	}
	timeline, err := runs.Timeline(ctx, loser)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline) != 0 {
		t.Fatalf("the refused run wrote %d timeline lines", len(timeline))
	}
}

// A node left half recovered still belongs to the run that stopped on it. The
// engine has handed over, but until a person has looked, a second procedure
// would work on a node whose state nobody has established.
func TestANodeHeldByAHandedOverRunRefusesANewRun(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	handedOver := aRun("run-handover", "node-a", domain.RunNeedsPerson, created)
	if err := runs.CreateRun(ctx, handedOver, nil, nil); err != nil {
		t.Fatal(err)
	}
	if domain.RunLive(handedOver.Status) || domain.RunFinished(handedOver.Status) {
		t.Fatalf("needs_person is neither live nor finished; the test rests on that")
	}

	next := aRun("run-next", "node-a", domain.RunAwaitingApproval, created.Add(time.Minute))
	if err := runs.CreateRun(ctx, next, nil, nil); !errors.Is(err, ErrRunInFlight) {
		t.Fatalf("a second run on a handed-over node was answered with %v", err)
	}
	holding, err := runs.RunsHoldingTarget(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(holding) != 1 || holding[0].ID != handedOver.ID {
		t.Fatalf("node-a is held by %+v", holding)
	}
	// Handed over is not the engine's any more, so it is not in the engine's
	// own counts.
	live, err := runs.LiveRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("a handed-over run is still live: %+v", live)
	}
	unfinished, err := runs.CountUnfinishedRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if unfinished != 0 {
		t.Fatalf("a handed-over run counts %d against the parallel bound", unfinished)
	}
}

// A run that reached an end releases its node, so the next recovery can start.
func TestAFinishedRunReleasesItsNode(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-done", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	finished := run
	finished.Status = domain.RunSucceeded
	end := created.Add(time.Minute)
	finished.FinishedAt, finished.UpdatedAt = &end, end
	if err := runs.SaveRun(ctx, finished, run.UpdatedAt, []domain.RunbookTimelineEvent{anEvent(run.ID, 1, "finished", end)}, nil); err != nil {
		t.Fatal(err)
	}

	holding, err := runs.RunsHoldingTarget(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(holding) != 0 {
		t.Fatalf("a finished run still holds node-a: %+v", holding)
	}
	again := aRun("run-again", "node-a", domain.RunAwaitingApproval, end)
	if err := runs.CreateRun(ctx, again, nil, nil); err != nil {
		t.Fatalf("the node was not released: %v", err)
	}
}

// An agent's completion and the sweep can advance one run at the same moment.
// The second write has to be refused, not applied over the first: a step
// recorded as finished and then overwritten as pending is a step the engine
// would run twice.
func TestASaveAgainstAStaleVersionChangesNothing(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-race", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}

	completion := run
	completion.Cursor = 1
	completion.Steps[0].Status = domain.RunStepSucceeded
	completion.Steps[0].Evidence = "postgresql is active"
	completion.UpdatedAt = created.Add(time.Second)
	if err := runs.SaveRun(ctx, completion, run.UpdatedAt, []domain.RunbookTimelineEvent{anEvent(run.ID, 1, "step-succeeded", completion.UpdatedAt)}, nil); err != nil {
		t.Fatal(err)
	}

	// The sweep still holds the run as it was before the completion landed.
	sweep := aRun("run-race", "node-a", domain.RunNeedsPerson, created)
	sweep.UpdatedAt = created.Add(2 * time.Second)
	stale := []domain.RunbookTimelineEvent{anEvent(run.ID, 2, "run-timeout", sweep.UpdatedAt)}
	if err := runs.SaveRun(ctx, sweep, run.UpdatedAt, stale, nil); !errors.Is(err, ErrRunChanged) {
		t.Fatalf("a stale advance was answered with %v", err)
	}

	stored, ok, err := runs.Run(ctx, run.ID)
	if err != nil || !ok {
		t.Fatalf("reading the run back: ok=%v err=%v", ok, err)
	}
	if stored.Status != domain.RunRunning || stored.Cursor != 1 {
		t.Errorf("the refused write landed anyway: status %q cursor %d", stored.Status, stored.Cursor)
	}
	if stored.Steps[0].Status != domain.RunStepSucceeded || stored.Steps[0].Evidence == "" {
		t.Errorf("the completion was overwritten: %+v", stored.Steps[0])
	}
	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline) != 1 || timeline[0].Event != "step-succeeded" {
		t.Fatalf("the refused write left %d lines on the record: %+v", len(timeline), timeline)
	}
}

// A refused advance must leave the approval exactly as it was. The decision
// and the move it belongs to are one fact, and an approval that says granted
// beside a run that nobody approved is a record of something that did not
// happen.
func TestARefusedSaveLeavesTheApprovalUnchanged(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-refused", "node-a", domain.RunAwaitingApproval, created)
	pending := anApproval("ap-pending", run)
	if err := runs.CreateRun(ctx, run, &pending, nil); err != nil {
		t.Fatal(err)
	}
	// Somebody else moved the run first.
	ahead := run
	ahead.UpdatedAt = created.Add(time.Second)
	if err := runs.SaveRun(ctx, ahead, run.UpdatedAt, nil, nil); err != nil {
		t.Fatal(err)
	}

	granted := pending
	granted.Status = domain.ApprovalGranted
	granted.ApprovedBy = "duty.manager@kloudview"
	granted.Reason = "the outage is confirmed"
	decided := created.Add(2 * time.Second)
	granted.DecidedAt = &decided
	approved := run
	approved.Status = domain.RunRunning
	approved.UpdatedAt = decided
	stale := []domain.RunbookTimelineEvent{anEvent(run.ID, 0, "approved", decided)}
	if err := runs.SaveRun(ctx, approved, run.UpdatedAt, stale, &granted); !errors.Is(err, ErrRunChanged) {
		t.Fatalf("an advance against a stale version was answered with %v", err)
	}

	stored, ok, err := runs.Approval(ctx, pending.ID)
	if err != nil || !ok {
		t.Fatalf("reading the approval back: ok=%v err=%v", ok, err)
	}
	if stored.Status != domain.ApprovalPending || stored.ApprovedBy != "" || stored.Reason != "" || stored.DecidedAt != nil {
		t.Errorf("the refused decision landed on the approval anyway: %+v", stored)
	}
	current, _, err := runs.Run(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != domain.RunAwaitingApproval {
		t.Errorf("the run came back as %q, expected it to be waiting still", current.Status)
	}
	if timeline, err := runs.Timeline(ctx, run.ID); err != nil || len(timeline) != 0 {
		t.Errorf("the refused advance left %d lines on the record: %v", len(timeline), err)
	}
}

// A gate that was opened, decided, opened again at a later step and then left
// to expire keeps every decision. At no point may the run's status disagree
// with the newest decision on it.
func TestAGateOpenedAndThenExpiredKeepsBothDecisions(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-gates", "node-a", domain.RunAwaitingApproval, created)
	first := anApproval("ap-step-0", run)
	if err := runs.CreateRun(ctx, run, &first, nil); err != nil {
		t.Fatal(err)
	}
	second := anApproval("ap-step-2", run)
	second.StepIndex, second.CreatedAt = 2, created.Add(2*time.Minute)
	second.ExpiresAt = second.CreatedAt.Add(15 * time.Minute)

	granted, expired := first, second
	granted.Status, granted.ApprovedBy = domain.ApprovalGranted, "duty.manager@kloudview"
	grantedAt := created.Add(time.Minute)
	granted.DecidedAt = &grantedAt
	expired.Status = domain.ApprovalExpired
	expiredAt := second.ExpiresAt.Add(time.Second)
	expired.DecidedAt = &expiredAt

	for _, move := range []struct {
		what     string
		status   string
		cursor   int
		approval domain.RunbookApproval
		event    string
		at       time.Time
	}{
		{"the first gate is approved", domain.RunRunning, 1, granted, "approved", grantedAt},
		{"a second gate opens at step 2", domain.RunAwaitingApproval, 2, second, "approval-gate", second.CreatedAt},
		{"nobody decided it", domain.RunFailed, 2, expired, "approval-expired", expiredAt},
	} {
		expected := run.UpdatedAt
		run.Status, run.Cursor, run.UpdatedAt = move.status, move.cursor, move.at
		approval := move.approval
		if err := runs.SaveRun(ctx, run, expected, []domain.RunbookTimelineEvent{anEvent(run.ID, 0, move.event, move.at)}, &approval); err != nil {
			t.Fatalf("%s: %v", move.what, err)
		}
		stored, ok, err := runs.Approval(ctx, approval.ID)
		if err != nil || !ok {
			t.Fatalf("%s: reading the decision back: ok=%v err=%v", move.what, ok, err)
		}
		if stored.Status != approval.Status {
			t.Errorf("%s: the decision reads %q, expected %q", move.what, stored.Status, approval.Status)
		}
		current, _, err := runs.Run(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		// The run and the decision it was written with are one fact.
		waiting := current.Status == domain.RunAwaitingApproval
		if waiting != (stored.Status == domain.ApprovalPending) {
			t.Errorf("%s: the run is %q beside a %q decision", move.what, current.Status, stored.Status)
		}
	}

	for _, want := range []struct{ id, status string }{
		{first.ID, domain.ApprovalGranted},
		{second.ID, domain.ApprovalExpired},
	} {
		stored, ok, err := runs.Approval(ctx, want.id)
		if err != nil || !ok {
			t.Fatalf("%s is not on the record: ok=%v err=%v", want.id, ok, err)
		}
		if stored.Status != want.status || stored.DecidedAt == nil {
			t.Errorf("%s came back as %+v", want.id, stored)
		}
	}
	for step, want := range map[int]string{0: first.ID, 2: second.ID} {
		forStep, ok, err := runs.ApprovalForRun(ctx, run.ID, step)
		if err != nil || !ok || forStep.ID != want {
			t.Errorf("step %d is answered with %q ok=%v err=%v, expected %q", step, forStep.ID, ok, err, want)
		}
	}
	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectUnbroken(t, timeline, []string{"approved", "approval-gate", "approval-expired"})
}

// Saving a run nobody created is a refusal of its own: the caller is told the
// run is gone rather than that something changed under it.
func TestSavingARunThatIsNotThereIsRefused(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-ghost", "node-a", domain.RunRunning, created)
	if err := runs.SaveRun(ctx, run, created, nil, nil); !errors.Is(err, ErrRunMissing) {
		t.Fatalf("saving a run that is not there was answered with %v", err)
	}
}

// The record of a recovery is what the bank reads afterwards. No statement
// rewrites a line of it, empties it, or takes a line out.
func TestTheTimelineRefusesUpdateDeleteAndTruncate(t *testing.T) {
	ctx, runs, databaseURL := openRuns(t)
	created := aMoment(0)
	run := aRun("run-record", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, []domain.RunbookTimelineEvent{anEvent(run.ID, 1, "run-requested", created)}); err != nil {
		t.Fatal(err)
	}

	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, attempt := range []struct{ name, sql string }{
		{"update", `UPDATE runbook_timeline SET detail = 'it never happened'`},
		{"delete", `DELETE FROM runbook_timeline`},
		{"truncate", `TRUNCATE runbook_timeline`},
	} {
		if _, err := conn.Exec(ctx, attempt.sql); err == nil {
			t.Errorf("%s on the timeline was allowed", attempt.name)
		}
	}
	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline) != 1 || timeline[0].Detail != "asked for by the person on duty" {
		t.Fatalf("the record changed: %+v", timeline)
	}
}

// The timeline is read in the order the server wrote it, and keeps the
// sequence it was written with, so two lines that share a timestamp are still
// in the order they happened.
func TestTheTimelineKeepsItsOrderAndItsSequence(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-order", "node-a", domain.RunRunning, created)
	// Every line shares one timestamp, so only the sequence can order them.
	first := []domain.RunbookTimelineEvent{
		anEvent(run.ID, 1, "run-requested", created),
		anEvent(run.ID, 2, "approved", created),
		anEvent(run.ID, 3, "step-dispatched", created),
	}
	if err := runs.CreateRun(ctx, run, nil, first); err != nil {
		t.Fatal(err)
	}
	advanced := run
	advanced.UpdatedAt = created.Add(time.Second)
	later := []domain.RunbookTimelineEvent{
		anEvent(run.ID, 4, "step-succeeded", created),
		anEvent(run.ID, 5, "finished", created),
	}
	if err := runs.SaveRun(ctx, advanced, run.UpdatedAt, later, nil); err != nil {
		t.Fatal(err)
	}

	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"run-requested", "approved", "step-dispatched", "step-succeeded", "finished"}
	if len(timeline) != len(want) {
		t.Fatalf("the record holds %d lines, wrote %d", len(timeline), len(want))
	}
	for index, event := range want {
		if timeline[index].Event != event || timeline[index].Sequence != index+1 {
			t.Errorf("line %d is %q at sequence %d, expected %q at %d", index, timeline[index].Event, timeline[index].Sequence, event, index+1)
		}
	}
	// The same advance sent again is refused by its version, so its lines are
	// not told twice.
	if err := runs.SaveRun(ctx, advanced, run.UpdatedAt, later, nil); !errors.Is(err, ErrRunChanged) {
		t.Errorf("a repeated advance was answered with %v", err)
	}
	if again, err := runs.Timeline(ctx, run.ID); err != nil || len(again) != len(want) {
		t.Errorf("a repeated advance left %d lines, expected %d: %v", len(again), len(want), err)
	}
}

// expectUnbroken fails unless a record is numbered 1..n and tells exactly
// these events in this order.
func expectUnbroken(t *testing.T, timeline []domain.RunbookTimelineEvent, want []string) {
	t.Helper()
	got := []string{}
	for index, event := range timeline {
		got = append(got, event.Event)
		if event.Sequence != index+1 {
			t.Errorf("line %d (%s) has sequence %d, expected %d", index, event.Event, event.Sequence, index+1)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the record tells %v, expected %v", got, want)
	}
}

// The store numbers the lines. The engine sends none, and whatever number an
// event does arrive with is not the one it is recorded under.
func TestTheStoreNumbersTheTimelineWithoutAGap(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-numbered", "node-a", domain.RunRunning, created)
	other := aRun("run-beside", "node-b", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, []domain.RunbookTimelineEvent{
		anEvent(run.ID, 0, "a", created), anEvent(run.ID, 0, "b", created),
	}); err != nil {
		t.Fatal(err)
	}
	if err := runs.CreateRun(ctx, other, nil, []domain.RunbookTimelineEvent{anEvent(other.ID, 0, "beside", created)}); err != nil {
		t.Fatal(err)
	}
	for index, batch := range [][]domain.RunbookTimelineEvent{
		{anEvent(run.ID, 0, "c", created)},
		{},
		{anEvent(run.ID, 9, "d", created), anEvent(run.ID, 3, "e", created), anEvent(run.ID, 3, "f", created)},
		// A clock that went back does not reorder the record.
		{anEvent(run.ID, 1, "g", created.Add(-time.Hour))},
	} {
		expected := run.UpdatedAt
		run.UpdatedAt = expected.Add(time.Second)
		if err := runs.SaveRun(ctx, run, expected, batch, nil); err != nil {
			t.Fatalf("advance %d: %v", index, err)
		}
	}
	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectUnbroken(t, timeline, []string{"a", "b", "c", "d", "e", "f", "g"})
	beside, err := runs.Timeline(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectUnbroken(t, beside, []string{"beside"})
}

// Two advances of one run racing leave one advance's lines on the record. The
// loser's lines go with its transaction and leave no hole in the numbering.
func TestRacingAdvancesLeaveOneUnbrokenRecord(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-raced", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, []domain.RunbookTimelineEvent{anEvent(run.ID, 0, "run-requested", created)}); err != nil {
		t.Fatal(err)
	}
	want := []string{"run-requested"}
	for round := range 20 {
		expected := run.UpdatedAt
		next := run
		next.UpdatedAt = expected.Add(time.Second)
		results := make([]error, 2)
		start := make(chan struct{})
		var done sync.WaitGroup
		done.Add(2)
		for racer := range 2 {
			go func() {
				defer done.Done()
				name := fmt.Sprintf("round-%d-racer-%d", round, racer)
				<-start
				results[racer] = runs.SaveRun(ctx, next, expected, []domain.RunbookTimelineEvent{
					anEvent(run.ID, 0, name+"-first", created), anEvent(run.ID, 0, name+"-second", created),
				}, nil)
			}()
		}
		close(start)
		done.Wait()
		winner := 0
		if results[0] != nil {
			winner = 1
		}
		if results[winner] != nil || !errors.Is(results[1-winner], ErrRunChanged) {
			t.Fatalf("round %d ended with %v and %v, expected one win and one ErrRunChanged", round, results[0], results[1])
		}
		name := fmt.Sprintf("round-%d-racer-%d", round, winner)
		want = append(want, name+"-first", name+"-second")
		run = next
	}
	timeline, err := runs.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectUnbroken(t, timeline, want)
}

// A completion arriving from an agent names an operation, and a retry names an
// idempotency key. Each has to reach the one step it belongs to without the
// engine searching every run.
func TestAStepIsFoundByItsOperationAndByItsKey(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	other := aRun("run-other", "node-b", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, other, nil, nil); err != nil {
		t.Fatal(err)
	}
	run := aRun("run-dispatch", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	dispatched := run
	dispatched.Steps[0].Status = domain.RunStepDispatched
	dispatched.Steps[0].OperationID = "op-7"
	dispatched.UpdatedAt = created.Add(time.Second)
	if err := runs.SaveRun(ctx, dispatched, run.UpdatedAt, nil, nil); err != nil {
		t.Fatal(err)
	}

	runID, stepIndex, phase, ok, err := runs.StepByOperation(ctx, "op-7")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || runID != run.ID || stepIndex != 0 || phase != domain.RunPhaseAction {
		t.Errorf("op-7 found run %q step %d phase %q ok=%v", runID, stepIndex, phase, ok)
	}
	key := domain.StepIdempotencyKey(run.ID, 2, 2, 0)
	runID, stepIndex, phase, ok, err = runs.StepByKey(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || runID != run.ID || stepIndex != 2 || phase != domain.RunPhaseAction {
		t.Errorf("the third step's key found run %q step %d phase %q ok=%v", runID, stepIndex, phase, ok)
	}
	for _, unknown := range []string{"op-never-sent", ""} {
		if _, _, _, ok, err := runs.StepByOperation(ctx, unknown); ok || err != nil {
			t.Errorf("operation %q answered ok=%v err=%v", unknown, ok, err)
		}
		if _, _, _, ok, err := runs.StepByKey(ctx, unknown); ok || err != nil {
			t.Errorf("key %q answered ok=%v err=%v", unknown, ok, err)
		}
	}
}

// A step whose policy is undo dispatches a second action to roll itself back.
// It carries its own key and its own operation on the same step, and the
// record has to tell the two apart: a completion for the undo is not the
// step's own result.
func TestAStepsUndoIsASecondDispatchOnTheSameStep(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-undo", "node-a", domain.RunRunning, created)
	run.Procedure[0].OnFailure = domain.OnFailureUndo
	run.Procedure[0].UndoOperation = "service.restart"
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	action := domain.StepIdempotencyKey(run.ID, 0, 2, 0)
	dispatched := run
	dispatched.Steps[0].Status = domain.RunStepDispatched
	dispatched.Steps[0].OperationID = "op-action"
	dispatched.UpdatedAt = created.Add(time.Second)
	if err := runs.SaveRun(ctx, dispatched, run.UpdatedAt, nil, nil); err != nil {
		t.Fatal(err)
	}

	// The action failed and the step's undo goes out under its own key.
	undo := domain.UndoIdempotencyKey(run.ID, 0, 2)
	undoing := dispatched
	undoing.Steps[0].Status = domain.RunStepFailed
	undoing.Steps[0].Undo = &domain.RunbookStepUndo{
		Operation: "service.restart", IdempotencyKey: undo,
		OperationID: "op-undo", Status: domain.RunStepDispatched,
	}
	undoing.UpdatedAt = created.Add(2 * time.Second)
	if err := runs.SaveRun(ctx, undoing, dispatched.UpdatedAt, nil, nil); err != nil {
		t.Fatalf("a step's undo was refused: %v", err)
	}

	for _, found := range []struct {
		what      string
		operation string
		key       string
		phase     string
	}{
		{"the action", "op-action", action, domain.RunPhaseAction},
		{"its undo", "op-undo", undo, domain.RunPhaseUndo},
	} {
		runID, stepIndex, phase, ok, err := runs.StepByOperation(ctx, found.operation)
		if err != nil {
			t.Fatal(err)
		}
		if !ok || runID != run.ID || stepIndex != 0 || phase != found.phase {
			t.Errorf("%s found run %q step %d phase %q ok=%v, expected step 0 phase %q", found.what, runID, stepIndex, phase, ok, found.phase)
		}
		runID, stepIndex, phase, ok, err = runs.StepByKey(ctx, found.key)
		if err != nil {
			t.Fatal(err)
		}
		if !ok || runID != run.ID || stepIndex != 0 || phase != found.phase {
			t.Errorf("%s's key found run %q step %d phase %q ok=%v, expected step 0 phase %q", found.what, runID, stepIndex, phase, ok, found.phase)
		}
	}
}

// A restart must not run a step twice or skip one. The step the agent still
// holds is recorded as dispatched, with the operation it carried, in the same
// transaction as the dispatch, so a server that comes back up knows what is
// already out there.
func TestARunReloadedAfterARestartKnowsWhatWasDispatched(t *testing.T) {
	ctx, runs, databaseURL := openRuns(t)
	created := aMoment(0)
	run := aRun("run-restart", "node-a", domain.RunRunning, created)
	if err := runs.CreateRun(ctx, run, nil, []domain.RunbookTimelineEvent{anEvent(run.ID, 1, "run-requested", created)}); err != nil {
		t.Fatal(err)
	}
	advanced := run
	advanced.Cursor = 1
	advanced.Steps[0].Status = domain.RunStepSucceeded
	advanced.Steps[1].Status = domain.RunStepDispatched
	advanced.Steps[1].OperationID = "op-inflight"
	started := created.Add(time.Second)
	advanced.Steps[1].StartedAt, advanced.StartedAt = &started, &started
	advanced.UpdatedAt = started
	if err := runs.SaveRun(ctx, advanced, run.UpdatedAt, []domain.RunbookTimelineEvent{anEvent(run.ID, 2, "step-dispatched", started)}, nil); err != nil {
		t.Fatal(err)
	}

	// The server stops and comes back up against the same database.
	restarted, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	after := restarted.Runs()

	live, err := after.LiveRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0].ID != run.ID {
		t.Fatalf("picking the run back up found %+v", live)
	}
	picked := live[0]
	if picked.Cursor != 1 || picked.Steps[0].Status != domain.RunStepSucceeded {
		t.Errorf("the finished step came back as cursor %d step %+v", picked.Cursor, picked.Steps[0])
	}
	if picked.Steps[1].Status != domain.RunStepDispatched || picked.Steps[1].OperationID != "op-inflight" {
		t.Errorf("the step the agent holds came back as %+v", picked.Steps[1])
	}
	if picked.Steps[1].StartedAt == nil || !picked.Steps[1].StartedAt.Equal(started) {
		t.Errorf("the dispatched step lost when it started: %+v", picked.Steps[1])
	}
	runID, stepIndex, _, ok, err := after.StepByOperation(ctx, "op-inflight")
	if err != nil || !ok || runID != run.ID || stepIndex != 1 {
		t.Errorf("a completion arriving after the restart found run %q step %d ok=%v err=%v", runID, stepIndex, ok, err)
	}
	timeline, err := after.Timeline(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline) != 2 {
		t.Errorf("the record came back with %d lines", len(timeline))
	}
}

// What the engine still owns, what still holds a node, and what is on the list
// are three different questions, and the database has to answer each the way
// the domain does. The predicates are written into indexes and into SQL, so
// this walks every status a run may hold rather than trusting the two to stay
// in step.
func TestTheStoredPredicatesAgreeWithTheDomain(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	ordered := domain.RunStatuses()
	for index, status := range ordered {
		run := aRun("run-"+status, "node-"+status, status, created.Add(time.Duration(index)*time.Second))
		if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
			t.Fatalf("a run in %s was refused: %v", status, err)
		}
	}

	live, err := runs.LiveRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for index := 1; index < len(live); index++ {
		if live[index].CreatedAt.Before(live[index-1].CreatedAt) {
			t.Errorf("the live runs are not oldest first: %v before %v", live[index-1].CreatedAt, live[index].CreatedAt)
		}
	}
	isLive := map[string]bool{}
	for _, run := range live {
		isLive[run.Status] = true
	}
	expectedLive := 0
	for _, status := range ordered {
		if domain.RunLive(status) {
			expectedLive++
			if !isLive[status] {
				t.Errorf("a run in %s is live to the domain and not to the database", status)
			}
		} else if isLive[status] {
			t.Errorf("a run in %s is live to the database and not to the domain", status)
		}
	}
	unfinished, err := runs.CountUnfinishedRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if unfinished != expectedLive {
		t.Errorf("the parallel bound counts %d runs, the domain calls %d of them the engine's", unfinished, expectedLive)
	}

	for _, status := range ordered {
		holding, err := runs.RunsHoldingTarget(ctx, "node-"+status)
		if err != nil {
			t.Fatal(err)
		}
		held := len(holding) == 1
		if held == domain.RunFinished(status) {
			t.Errorf("a run in %s holds its node: %v, which disagrees with the domain", status, held)
		}
	}

	listed, err := runs.ListRuns(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != len(ordered) {
		t.Fatalf("the list holds %d runs, wrote %d", len(listed), len(ordered))
	}
	for index := 1; index < len(listed); index++ {
		if listed[index].CreatedAt.After(listed[index-1].CreatedAt) {
			t.Errorf("the list is not newest first: %v after %v", listed[index-1].CreatedAt, listed[index].CreatedAt)
		}
	}
	capped, err := runs.ListRuns(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped) != 2 {
		t.Errorf("a limit of 2 returned %d runs", len(capped))
	}
}

// An approval that went stale under a changed procedure is never granted; a
// fresh one is asked for. The step then has two approvals on record, and the
// engine has to be handed the one it is waiting on.
func TestAFreshApprovalSupersedesAStaleOneForTheSameStep(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-approve", "node-a", domain.RunAwaitingApproval, created)
	stale := anApproval("ap-stale", run)
	if err := runs.CreateRun(ctx, run, &stale, nil); err != nil {
		t.Fatal(err)
	}
	stale.Status = domain.ApprovalStale
	if err := runs.SaveApproval(ctx, stale); err != nil {
		t.Fatal(err)
	}
	fresh := anApproval("ap-fresh", run)
	fresh.CreatedAt = created.Add(time.Minute)
	fresh.ExpiresAt = fresh.CreatedAt.Add(15 * time.Minute)
	if err := runs.SaveApproval(ctx, fresh); err != nil {
		t.Fatal(err)
	}

	waiting, ok, err := runs.ApprovalForRun(ctx, run.ID, 0)
	if err != nil || !ok {
		t.Fatalf("the step's approval: ok=%v err=%v", ok, err)
	}
	if waiting.ID != fresh.ID {
		t.Errorf("the step is waiting on %q, expected the fresh approval %q", waiting.ID, fresh.ID)
	}
	granted := fresh
	granted.Status = domain.ApprovalGranted
	granted.ApprovedBy = "duty.manager@kloudview"
	granted.Reason = "the outage is confirmed"
	decided := fresh.CreatedAt.Add(time.Minute)
	granted.DecidedAt = &decided
	if err := runs.SaveApproval(ctx, granted); err != nil {
		t.Fatal(err)
	}
	read, ok, err := runs.Approval(ctx, fresh.ID)
	if err != nil || !ok {
		t.Fatalf("reading the granted approval: ok=%v err=%v", ok, err)
	}
	if read.Status != domain.ApprovalGranted || read.ApprovedBy != granted.ApprovedBy || read.Reason != granted.Reason {
		t.Errorf("the decision came back as %+v", read)
	}
	if read.DecidedAt == nil || !read.DecidedAt.Equal(decided) {
		t.Errorf("the decision lost when it was made: %+v", read.DecidedAt)
	}
	if _, ok, err := runs.Approval(ctx, "ap-never-asked"); ok || err != nil {
		t.Errorf("an approval nobody asked for answered ok=%v err=%v", ok, err)
	}
	if _, ok, err := runs.ApprovalForRun(ctx, run.ID, 2); ok || err != nil {
		t.Errorf("a step with no approval answered ok=%v err=%v", ok, err)
	}
}

// The per-hour cap counts repeats of one action on one node. A note from
// before the window, from another node, or of another action is not a repeat
// of this one.
func TestActionsAreCountedByWindowNodeAndAction(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	now := aMoment(0)
	window := now.Add(-time.Hour)
	notes := []struct {
		target, action string
		at             time.Time
	}{
		{"node-a", "service.restart", now.Add(-10 * time.Minute)},
		{"node-a", "service.restart", now.Add(-50 * time.Minute)},
		{"node-a", "service.restart", now.Add(-90 * time.Minute)},
		{"node-a", "logs.capture", now.Add(-5 * time.Minute)},
		{"node-b", "service.restart", now.Add(-5 * time.Minute)},
	}
	for _, note := range notes {
		if err := runs.RecordAction(ctx, note.target, note.action, note.at); err != nil {
			t.Fatal(err)
		}
	}

	for _, want := range []struct {
		target, action string
		count          int
	}{
		{"node-a", "service.restart", 2},
		{"node-a", "logs.capture", 1},
		{"node-b", "service.restart", 1},
		{"node-c", "service.restart", 0},
		{"node-a", "inventory.refresh", 0},
	} {
		count, err := runs.CountActionsSince(ctx, want.target, want.action, window)
		if err != nil {
			t.Fatal(err)
		}
		if count != want.count {
			t.Errorf("%s on %s in the last hour counts %d, expected %d", want.action, want.target, count, want.count)
		}
	}
}

// Action notes exist only for the window the cap reads, so they are pruned by
// age. The notes inside the window stay.
func TestPruningActionsDropsOnlyWhatIsOld(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	now := aMoment(0)
	for _, age := range []time.Duration{10 * time.Minute, 2 * time.Hour, 30 * time.Hour} {
		if err := runs.RecordAction(ctx, "node-a", "service.restart", now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	dropped, err := runs.PruneActions(ctx, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 2 {
		t.Errorf("pruning dropped %d notes, expected the 2 from before the window", dropped)
	}
	kept, err := runs.CountActionsSince(ctx, "node-a", "service.restart", now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Errorf("%d notes are left, expected the 1 inside the window", kept)
	}
	if again, err := runs.PruneActions(ctx, now.Add(-time.Hour)); err != nil || again != 0 {
		t.Errorf("pruning again dropped %d notes: %v", again, err)
	}
}

// A run against several nodes holds every one of them, in the order it was
// asked for.
func TestARunHoldsEveryNodeItNames(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(0)
	run := aRun("run-many", "node-a", domain.RunRunning, created)
	run.TargetIDs = []string{"node-c", "node-a", "node-b"}
	run.TargetsFingerprint = domain.TargetsFingerprint(run.TargetIDs)
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	stored, ok, err := runs.Run(ctx, run.ID)
	if err != nil || !ok {
		t.Fatalf("reading the run back: ok=%v err=%v", ok, err)
	}
	if fmt.Sprint(stored.TargetIDs) != fmt.Sprint(run.TargetIDs) {
		t.Errorf("the targets came back as %v, asked for %v", stored.TargetIDs, run.TargetIDs)
	}
	for _, target := range run.TargetIDs {
		holding, err := runs.RunsHoldingTarget(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		if len(holding) != 1 || holding[0].ID != run.ID {
			t.Errorf("%s is held by %+v", target, holding)
		}
		second := aRun("run-"+target, target, domain.RunAwaitingApproval, created.Add(time.Minute))
		if err := runs.CreateRun(ctx, second, nil, nil); !errors.Is(err, ErrRunInFlight) {
			t.Errorf("a second run on %s was answered with %v", target, err)
		}
	}
}

// A failover run must come back from the database as a failover.
//
// It did not, and the loss was not cosmetic: the engine refuses a write until
// every server in FenceRequired has settled, and a run that came back without
// that list was held to a weaker rule. On a group whose primary side is two
// hosts, that was two writers.
func TestAFailoverRunKeepsItsGroupItsFenceItsDeclarationAndItsDrillWord(t *testing.T) {
	ctx, store, _ := openRuns(t)
	run := aRun("run-failover", "node-r1n10", domain.RunAwaitingApproval, aMoment(0))
	run.GroupID = "group-ledger"
	run.FenceRequired = []string{"node-r1n10", "node-r1n11"}
	run.DeclarationID = "decl-1700000000"
	run.Drill = true
	if err := store.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	read, found, err := store.Run(ctx, run.ID)
	if err != nil || !found {
		t.Fatalf("Run = %v %v", found, err)
	}
	if read.GroupID != run.GroupID {
		t.Errorf("groupId = %q, want %q: the group server steps have nothing to read", read.GroupID, run.GroupID)
	}
	if !slices.Equal(read.FenceRequired, run.FenceRequired) {
		t.Errorf("fenceRequired = %v, want %v: this is the list that stops a second writer",
			read.FenceRequired, run.FenceRequired)
	}
	if read.DeclarationID != run.DeclarationID {
		t.Errorf("declarationId = %q, want %q: nothing can trace this run to what authorised it",
			read.DeclarationID, run.DeclarationID)
	}
	if !read.Drill {
		t.Error("a drill came back as a real failover, which puts the wrong word on the record for ever")
	}
	// And it survives an advance, which writes the payload again.
	read.Status = domain.RunRunning
	if err := store.SaveRun(ctx, read, read.UpdatedAt, nil, nil); err != nil {
		t.Fatal(err)
	}
	after, _, err := store.Run(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(after.FenceRequired, run.FenceRequired) || after.GroupID != run.GroupID ||
		after.DeclarationID != run.DeclarationID || !after.Drill {
		t.Fatalf("an advance dropped them: %+v", after)
	}
}

// A run that is not a failover carries none of it, rather than carrying empty
// strings that read as answers.
func TestAnOrdinaryRunCarriesNoGroupAndNoFence(t *testing.T) {
	ctx, store, _ := openRuns(t)
	run := aRun("run-ordinary", "node-r1n10", domain.RunAwaitingApproval, aMoment(0))
	if err := store.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	read, _, err := store.Run(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read.GroupID != "" || len(read.FenceRequired) != 0 || read.DeclarationID != "" || read.Drill {
		t.Fatalf("an ordinary run came back claiming to be a failover: %+v", read)
	}
}

// Readiness reads each group's recorded switches through this. The query named
// a column that does not exist, and every real server answered 42703 while the
// memory store, which answers the same question in Go, passed every test: the
// readiness page reported every group's switchover records unreadable. Found
// by running a real server, and this is the test that was missing.
func TestEachGroupsRunsAreReadBackNewestFirstAndCapped(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	created := aMoment(-time.Hour)
	want := map[string][]string{}
	for index, group := range []string{"group-ledger", "group-cards"} {
		for i := range 3 {
			run := aRun(fmt.Sprintf("run-%s-%d", group, i), fmt.Sprintf("node-%d-%d", index, i),
				domain.RunSucceeded, created.Add(time.Duration(i)*time.Minute))
			run.GroupID = group
			run.Kind = domain.PlanFailover
			run.DeclarationID = "declaration-" + group
			if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
				t.Fatalf("%s: %v", run.ID, err)
			}
			// Newest first, so the last written is the first expected.
			want[group] = append([]string{run.ID}, want[group]...)
		}
	}
	// A run of no group at all, which must not arrive under either.
	loose := aRun("run-loose", "node-loose", domain.RunSucceeded, created)
	if err := runs.CreateRun(ctx, loose, nil, nil); err != nil {
		t.Fatal(err)
	}

	got, err := runs.GroupRuns(ctx, []string{"group-ledger", "group-cards"}, 8)
	if err != nil {
		t.Fatalf("reading each group's runs: %v", err)
	}
	for group, ids := range want {
		read := []string{}
		for _, run := range got[group] {
			read = append(read, run.ID)
			if run.GroupID != group {
				t.Errorf("%s arrived under %s", run.ID, group)
			}
			if run.Kind != domain.PlanFailover {
				t.Errorf("%s read back as kind %q", run.ID, run.Kind)
			}
		}
		if !slices.Equal(read, ids) {
			t.Errorf("%s read %v, want %v", group, read, ids)
		}
	}
	if _, ok := got[""]; ok {
		t.Error("a run belonging to no group was read back under one")
	}

	// And the cap is per group, keeping the newest.
	capped, err := runs.GroupRuns(ctx, []string{"group-ledger"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped["group-ledger"]) != 2 {
		t.Fatalf("a cap of 2 read %d runs", len(capped["group-ledger"]))
	}
	if capped["group-ledger"][0].ID != want["group-ledger"][0] {
		t.Errorf("the cap kept %s, and the newest is %s", capped["group-ledger"][0].ID, want["group-ledger"][0])
	}
}
