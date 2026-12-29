package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/agent/internal/client"
	"github.com/kloudview/kloudview/apps/agent/internal/executor"
	"github.com/kloudview/kloudview/apps/agent/internal/ledger"
)

// testKey is an idempotency key in the shape the contract fixes.
func testKey(n int) string { return fmt.Sprintf("%032x", n) }

// recorder stands in for the executor and says what it was asked to run.
type recorder struct {
	ran    []string
	result string
	err    error
}

func (r *recorder) run(operation client.Operation) (string, error) {
	r.ran = append(r.ran, operation.ID)
	return r.result, r.err
}

func newLedger(t *testing.T, dir string) *ledger.Ledger {
	t.Helper()
	book, err := ledger.Open(dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	return book
}

// The engine re-delivers a step whenever it cannot be sure the first delivery
// landed: a server restart, a lost agent, a duplicate. The agent runs it once
// and answers the rest from its ledger, marked as a repeat so the engine knows
// nothing on the host moved this time.
func TestARedeliveredStepIsAnsweredFromTheLedgerAndNotRunAgain(t *testing.T) {
	book := newLedger(t, t.TempDir())
	runner := &recorder{result: "nginx restarted"}
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(1)}

	first := settleOperation(book, runner.run, step)
	if first.repeat || first.status != "succeeded" || first.result != "nginx restarted" || first.failure != "" {
		t.Fatalf("the first delivery answered %+v", first)
	}
	// The engine's second delivery of the same step carries the same key under
	// a new operation id.
	again := settleOperation(book, runner.run, client.Operation{ID: "operation-2", Type: "service.restart", IdempotencyKey: testKey(1)})
	if !again.repeat {
		t.Error("a step the agent had already finished was not reported as a repeat")
	}
	if again.status != "succeeded" || again.result != "nginx restarted" || again.failure != "" {
		t.Errorf("the repeat answered %+v, want the recorded outcome", again)
	}
	if len(runner.ran) != 1 {
		t.Fatalf("the step ran %d times: %v", len(runner.ran), runner.ran)
	}
}

// Everything the server creates outside the engine carries no key, and nothing
// about those operations changes: they run on every delivery, as they always
// have, and leave nothing in the ledger.
func TestAStepWithNoIdempotencyKeyBehavesAsItAlwaysHas(t *testing.T) {
	for _, book := range []*ledger.Ledger{nil, newLedger(t, t.TempDir())} {
		runner := &recorder{result: "collected"}
		for range 3 {
			done := settleOperation(book, runner.run, client.Operation{ID: "operation-1", Type: "inventory.refresh"})
			if done.repeat {
				t.Error("a step with no key was reported as a repeat")
			}
			if done.status != "succeeded" || done.result != "collected" {
				t.Errorf("an unkeyed step answered %+v", done)
			}
		}
		if len(runner.ran) != 3 {
			t.Errorf("an unkeyed step ran %d of 3 deliveries", len(runner.ran))
		}
		if book != nil && book.Len() != 0 {
			t.Errorf("an unkeyed step left %d records in the ledger", book.Len())
		}
	}
}

// The record goes to disk before the completion is reported, so the proof that
// the step ran outlives a crash between acting and reporting. A record written
// after the report would be missing in exactly the window the engine
// re-delivers in.
func TestTheProofThatAStepRanOutlivesACrashBeforeReporting(t *testing.T) {
	dir := t.TempDir()
	runner := &recorder{result: "fsck clean"}
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(7)}

	// The agent acts, and the process dies before the completion lands.
	settleOperation(newLedger(t, dir), runner.run, step)
	// A new process, the same state directory, and the engine re-delivers the
	// step it never heard back about.
	done := settleOperation(newLedger(t, dir), runner.run, step)

	if !done.repeat || done.status != "succeeded" || done.result != "fsck clean" {
		t.Fatalf("after a restart the redelivered step answered %+v", done)
	}
	if len(runner.ran) != 1 {
		t.Fatalf("the step ran %d times across the restart", len(runner.ran))
	}
}

// The agent checks every action against its own allow list. The server's word
// that a step belongs to a procedure is not permission to run it.
func TestTheAgentRefusesAnActionOutsideItsAllowListEvenFromTheServer(t *testing.T) {
	book := newLedger(t, t.TempDir())
	runner := executor.New([]string{"nginx"})
	for _, step := range []client.Operation{
		{ID: "operation-1", Type: "service.restart", Parameters: map[string]string{"service": "redis"}, IdempotencyKey: testKey(1)},
		{ID: "operation-2", Type: "disk.wipe", IdempotencyKey: testKey(2)},
	} {
		done := settleOperation(book, runner.Run, step)
		if done.status != "failed" || done.failure == "" {
			t.Fatalf("%s was not refused: %+v", step.Type, done)
		}
		// The refusal is itself a finished outcome, so a redelivery is
		// answered rather than attempted again.
		redelivered := settleOperation(book, runner.Run, step)
		if !redelivered.repeat || redelivered.status != "failed" || redelivered.failure != done.failure {
			t.Errorf("the refusal of %s was not answered from the ledger: %+v", step.Type, redelivered)
		}
	}
}

// ---- a step with a start and no finish ----

// The state a killed agent leaves: the ledger says the step was begun and
// never says how it ended. Both ways of getting there read the same, and that
// is the point -- the agent cannot tell which happened, so it says so.
//
//   - killed after the action and before the finish was recorded: the host
//     carries the change and nothing recorded the outcome.
//   - killed after the start was recorded and before the action: the host
//     carries nothing.
//
// The answer to a redelivery is "nobody knows" either way. It is never "not
// done", which would have the engine run a restart that may already have
// happened, and never "done", which would have it report a recovery that may
// not have.
func TestAStepBegunAndNeverFinishedIsAnsweredUnknownAndNotRunAgain(t *testing.T) {
	dir := t.TempDir()
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(3)}
	// What the killed process left behind, written by the same call the agent
	// makes before it touches the host.
	if err := newLedger(t, dir).Begin(step.IdempotencyKey, step.ID); err != nil {
		t.Fatal(err)
	}

	runner := &recorder{result: "nginx restarted"}
	done := settleOperation(newLedger(t, dir), runner.run, client.Operation{
		ID: "operation-2", Type: "service.restart", IdempotencyKey: step.IdempotencyKey,
	})

	if len(runner.ran) != 0 {
		t.Fatalf("a step that may already have run was run again: %v", runner.ran)
	}
	if !done.unknown || done.status != "failed" || !done.repeat {
		t.Fatalf("the redelivered step answered %+v, want an unknown outcome reported as failed", done)
	}
	if done.failure != unknownOutcome {
		t.Errorf("the answer does not say what is unknown: %q", done.failure)
	}
	// And it stays unknown however many times it is delivered: answering it
	// does not record an outcome the agent does not have.
	for range 3 {
		if again := settleOperation(newLedger(t, dir), runner.run, step); !again.unknown {
			t.Fatalf("a later delivery answered %+v", again)
		}
	}
	if len(runner.ran) != 0 {
		t.Fatalf("the step ran on a later delivery: %v", runner.ran)
	}
}

// A record that does not read back is a record that was written: Begin wrote
// it before anything touched the host. It counts as a step whose outcome
// nobody knows, never as a step nobody has run.
func TestACorruptRecordIsAnUnknownOutcomeAndNotAFreshStep(t *testing.T) {
	dir := t.TempDir()
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(4)}
	if err := os.WriteFile(filepath.Join(dir, step.IdempotencyKey+".rec"), []byte(`{"key":"`), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &recorder{result: "nginx restarted"}
	done := settleOperation(newLedger(t, dir), runner.run, step)

	if len(runner.ran) != 0 {
		t.Fatalf("a step with an unreadable record was run: %v", runner.ran)
	}
	if done.status != "failed" || done.failure == "" {
		t.Fatalf("a step with an unreadable record answered %+v", done)
	}
	// The file stays where it is. Removing it would make the step read as
	// fresh on the very next delivery, which is the failure this guards.
	if _, err := os.Stat(filepath.Join(dir, step.IdempotencyKey+".rec")); err != nil {
		t.Errorf("the unreadable record was removed: %v", err)
	}
}

// A ledger that cannot take the start refuses the step. A full disk, a state
// directory that went away with its mount, a read-only filesystem: whatever
// the cause, an action nobody recorded is an action the next delivery carries
// out all over again, so it does not happen at all.
func TestAStepThatCannotBeRecordedIsRefusedWithoutRunning(t *testing.T) {
	dir := t.TempDir()
	book := newLedger(t, dir)
	// The state directory goes away under the open ledger, which is what a
	// lost mount looks like and what a full one amounts to: no record can be
	// written.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	runner := &recorder{result: "nginx restarted"}
	done := settleOperation(book, runner.run, client.Operation{
		ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(5),
	})

	if len(runner.ran) != 0 {
		t.Fatalf("a step the agent could not record was run anyway: %v", runner.ran)
	}
	if done.status != "failed" || done.unknown || done.repeat {
		t.Fatalf("an unrecordable step answered %+v, want a plain refusal", done)
	}
	if !strings.HasPrefix(done.failure, unrecordedStep) {
		t.Errorf("the refusal does not say the step did not run: %q", done.failure)
	}
}

// A server restored from this morning's snapshot has runs in it that have
// already been carried out, and it delivers their steps again. The agent's
// ledger is what stops the fleet replaying the morning, so a record stays
// readable for as long as any server could still be holding the run that
// names it.
func TestAStepDeliveredAgainByARestoredServerIsAnsweredFromTheLedger(t *testing.T) {
	dir := t.TempDir()
	runner := &recorder{result: "nginx restarted"}
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(6)}
	if done := settleOperation(newLedger(t, dir), runner.run, step); done.status != "succeeded" {
		t.Fatalf("the first delivery answered %+v", done)
	}
	// The agent carries on working for hours: other steps, other runs.
	book := newLedger(t, dir)
	for i := range 20 {
		other := fmt.Sprintf("%032x", 100+i)
		if err := book.Begin(other, "operation-x"); err != nil {
			t.Fatal(err)
		}
		if _, err := book.Put(other, "operation-x", "succeeded", "done", ""); err != nil {
			t.Fatal(err)
		}
	}

	// The restored server hands out the old run's step under a new operation.
	done := settleOperation(newLedger(t, dir), runner.run, client.Operation{
		ID: "operation-99", Type: "service.restart", IdempotencyKey: step.IdempotencyKey,
	})
	if !done.repeat || done.status != "succeeded" || done.result != "nginx restarted" {
		t.Fatalf("a step from a restored server answered %+v", done)
	}
	if len(runner.ran) != 1 {
		t.Fatalf("the step ran %d times: %v", len(runner.ran), runner.ran)
	}
	if done.unknown {
		t.Error("a step the agent has a finished record for was reported as unknown")
	}
}

// The order the whole item rests on: the start is on disk before anything
// touches the host. Read from inside the action itself, which is the only
// place the question can be asked -- a test that looks afterwards cannot tell
// a record written before from one written after.
func TestTheStartIsOnDiskBeforeTheActionTouchesTheHost(t *testing.T) {
	dir := t.TempDir()
	step := client.Operation{ID: "operation-1", Type: "service.restart", IdempotencyKey: testKey(8)}
	var recordedDuringTheAction bool
	run := func(operation client.Operation) (string, error) {
		// What another process -- the one that starts after this one is killed
		// -- would find on disk at this instant. Read as a file rather than
		// through the ledger, because a file is all the killed process leaves.
		_, err := os.Stat(filepath.Join(dir, step.IdempotencyKey+".rec"))
		recordedDuringTheAction = err == nil
		return "nginx restarted", nil
	}

	if done := settleOperation(newLedger(t, dir), run, step); done.status != "succeeded" {
		t.Fatalf("the step answered %+v", done)
	}
	if !recordedDuringTheAction {
		t.Fatal("the host was touched before anything on disk said this step had started")
	}
	if _, phase := newLedger(t, dir).Lookup(step.IdempotencyKey); phase != ledger.StepFinished {
		t.Errorf("after the action the ledger reads %q", phase)
	}
}
