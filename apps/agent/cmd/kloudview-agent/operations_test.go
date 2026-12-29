package main

import (
	"fmt"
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
