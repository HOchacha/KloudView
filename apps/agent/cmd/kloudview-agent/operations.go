package main

import (
	"log/slog"

	"github.com/kloudview/kloudview/apps/agent/internal/client"
	"github.com/kloudview/kloudview/apps/agent/internal/ledger"
)

// outcome is what the agent reports for one claimed operation. repeat says it
// came from the ledger, so nothing on the host moved this time.
type outcome struct {
	status  string
	result  string
	failure string
	repeat  bool
}

// settleOperation answers one claimed operation, running it at most once in
// the life of its idempotency key. An operation with no key is every operation
// created outside the recovery engine, and nothing about those changes: they
// run on arrival, as they always have.
func settleOperation(book *ledger.Ledger, run func(client.Operation) (string, error), operation client.Operation) outcome {
	keyed := book != nil && operation.IdempotencyKey != ""
	if keyed {
		if done, found := book.Lookup(operation.IdempotencyKey); found {
			slog.Info("procedure step already finished; not running it again",
				"operation", operation.ID, "type", operation.Type, "status", done.Status, "finishedAt", done.FinishedAt)
			return outcome{status: done.Status, result: done.Result, failure: done.Error, repeat: true}
		}
	}
	result, runErr := run(operation)
	status, failure := "succeeded", ""
	if runErr != nil {
		status, failure = "failed", runErr.Error()
	}
	// The record goes to disk here, before the completion is reported, and
	// that order is the only safe one. By this line the step has already
	// touched the host, and the server is free to deliver it again the moment
	// it stops hearing from this agent -- a failed report, a killed process, a
	// lost power rail. Only a record that is already on disk turns that second
	// delivery into an answer instead of a second run. A record written after
	// the report would be missing in exactly the window that needs it: acted,
	// unreported, and about to be redelivered.
	if keyed {
		if _, err := book.Put(operation.IdempotencyKey, operation.ID, status, result, failure); err != nil {
			// The step still gets reported: the server learning the outcome
			// late is better than not at all. What is lost is the proof, so
			// say so loudly -- this is the one case where a redelivery runs
			// the step twice.
			slog.Warn("procedure step not recorded; a redelivery would run it again",
				"operation", operation.ID, "type", operation.Type, "error", err)
		}
	}
	// The report carries the whole result, not the ledger's copy of it, which
	// the ledger may have cut. The first report is the one chance to tell the
	// server everything the step printed; a redelivery is answered from the
	// record, which says that it was cut.
	return outcome{status: status, result: result, failure: failure}
}
