package main

import (
	"log/slog"

	"github.com/kloudview/kloudview/apps/agent/internal/client"
	"github.com/kloudview/kloudview/apps/agent/internal/ledger"
)

// outcome is what the agent reports for one claimed operation. repeat says it
// came from the ledger, so nothing on the host moved this time. unknown says
// the agent cannot tell whether the host was touched, which the server turns
// into a step a person has to look at.
type outcome struct {
	status  string
	result  string
	failure string
	repeat  bool
	unknown bool
}

// What the agent says about a step it started and never finished, and about
// one it could not record. Both are read by a person, so both say what is
// known, what is not, and what the agent did about it.
const (
	unknownOutcome = "this agent recorded that it started this step and never recorded how it ended, " +
		"so the host may or may not have been changed by it; it has not been run again"
	unrecordedStep = "this agent could not record the step before carrying it out, so it did not carry it out: "
)

// settleOperation answers one claimed operation, running it at most once in
// the life of its idempotency key. An operation with no key is every operation
// created outside the recovery engine, and nothing about those changes: they
// run on arrival, as they always have.
//
// A keyed step is recorded as started before it runs. Everything that follows
// rests on that order, so there is no path from here to the host that skips
// it: a start that cannot be written refuses the step instead.
//
// One rule covers every operation the engine sends, including the two that
// only read (service.status, inventory.refresh). A rule that let reads repeat
// would be a second rule to keep right, held against a list of operations that
// grows, and the saving is an occasional handover on a step that read
// something. A recovery product is better off asking.
func settleOperation(book *ledger.Ledger, run func(client.Operation) (string, error), operation client.Operation) outcome {
	keyed := book != nil && operation.IdempotencyKey != ""
	if keyed {
		switch done, phase := book.Lookup(operation.IdempotencyKey); phase {
		case ledger.StepFinished:
			slog.Info("procedure step already finished; not running it again",
				"operation", operation.ID, "type", operation.Type, "status", done.Status, "finishedAt", done.FinishedAt)
			return outcome{status: done.Status, result: done.Result, failure: done.Error, repeat: true}
		case ledger.StepStarted:
			// Started and never finished: a kill, a power cut, or a record
			// that no longer reads back. The host may already carry the
			// change, so the step is not run and the server is told that
			// nobody knows, which is the one answer that is true.
			slog.Warn("procedure step was started and never finished; not running it again",
				"operation", operation.ID, "type", operation.Type, "startedAt", done.StartedAt)
			return outcome{status: "failed", failure: unknownOutcome, repeat: true, unknown: true}
		}
		// The start goes to disk before anything touches the host. A ledger
		// that cannot take it refuses the step: an action nobody recorded is
		// an action the next delivery carries out all over again.
		if err := book.Begin(operation.IdempotencyKey, operation.ID); err != nil {
			slog.Error("procedure step not recorded; refusing it rather than running it unrecorded",
				"operation", operation.ID, "type", operation.Type, "error", err)
			return outcome{status: "failed", failure: unrecordedStep + err.Error()}
		}
	}
	result, runErr := run(operation)
	status, failure := "succeeded", ""
	if runErr != nil {
		status, failure = "failed", runErr.Error()
	}
	// The finish replaces the start before the completion is reported, and
	// that order is the only safe one. By this line the step has already
	// touched the host, and the server is free to deliver it again the moment
	// it stops hearing from this agent -- a failed report, a killed process, a
	// lost power rail. Only a record that is already on disk turns that second
	// delivery into an answer instead of a second run.
	if keyed {
		if _, err := book.Put(operation.IdempotencyKey, operation.ID, status, result, failure); err != nil {
			// The start is still on disk, so a redelivery answers "nobody
			// knows" rather than running the step again. What is lost is the
			// outcome this agent does know, which is why the report below
			// carries it and why this is loud.
			slog.Warn("procedure step outcome not recorded; a redelivery will answer that it is unknown",
				"operation", operation.ID, "type", operation.Type, "error", err)
		}
	}
	// The report carries the whole result, not the ledger's copy of it, which
	// the ledger may have cut. The first report is the one chance to tell the
	// server everything the step printed; a redelivery is answered from the
	// record, which says that it was cut.
	return outcome{status: status, result: result, failure: failure}
}
