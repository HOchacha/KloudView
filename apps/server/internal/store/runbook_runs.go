package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The record of what a procedure did lives in tables of its own, not in the
// state document the rest of the store is snapshotted into every five seconds.
// A recovery is carried out one step at a time against real hosts, and a server
// that restarts in the middle has to know exactly which steps went out: a step
// whose dispatch was still sitting in an unsaved snapshot would be sent a
// second time, and a step whose completion was lost would be waited on for
// ever. Every call below is one transaction that has committed before it
// returns, so the record is never behind what the fleet has actually been told.
//
// The run itself is one row plus a document. Columns carry what a list screen
// or an index reads; the document carries what is only ever read whole with the
// run, which is the procedure as it stood and the state of its steps.

// runLiveStatuses is domain.RunLive written as SQL, for the predicate an index
// and a count both need. needs_person is not here: the engine has stopped and a
// person must act, so the run is neither the engine's work nor finished.
// TestTheStoredPredicatesAgreeWithTheDomain walks every status and fails if
// this list and the domain ever disagree.
const runLiveStatuses = `('awaiting_approval', 'running', 'waiting')`

// runTargetHoldIndex is the index that enforces one execution per node. Its
// name is what Postgres reports when a second insert is refused, and what tells
// that refusal apart from any other unique violation.
const runTargetHoldIndex = "runbook_run_targets_one_hold_per_node"

// runbookRunSchema is the execution record: the run, the nodes it holds, the
// keys and operations of its steps, its timeline and the action notes behind the
// per-hour cap.
//
// Why each column is a column rather than a field of the document:
//   - status and created_at are what the live index, the list order and the
//     parallel count read.
//   - updated_at is the version an advance is compared against.
//   - the rest are the run's own scalars: what was asked for, by whom, where it
//     got to, who stopped it and when it runs out of time. As columns they can
//     be read with plain SQL, and the write that advances a run leaves what was
//     asked for alone by not naming it. No query filters on them today; the
//     engine compares the fingerprints and the deadline itself.
//
// procedure and steps stay in the document because they are read whole with
// the run or not at all, exactly as a judgement sheet's rows are.
var runbookRunSchema = `
CREATE TABLE IF NOT EXISTS runbook_runs (
    id text PRIMARY KEY,
    runbook_id text NOT NULL,
    runbook_name text NOT NULL,
    runbook_version integer NOT NULL,
    steps_fingerprint text NOT NULL,
    targets_fingerprint text NOT NULL,
    status text NOT NULL,
    -- Which step the run is on. "cursor" is a keyword in SQL, and the name
    -- says what it points at.
    step_cursor integer NOT NULL DEFAULT 0,
    requested_by text NOT NULL,
    reason text NOT NULL DEFAULT '',
    stopped_by text NOT NULL DEFAULT '',
    stop_reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    -- What an advance is compared against. The engine sets it, and a save that
    -- names a different one is refused rather than applied over the advance it
    -- never saw.
    updated_at timestamptz NOT NULL,
    started_at timestamptz,
    finished_at timestamptz,
    deadline_at timestamptz,
    -- The procedure as it stood and the state of every step.
    payload jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS runbook_runs_created ON runbook_runs (created_at DESC, id DESC);
-- The runs the engine still owns: the sweep and the pickup after a restart
-- read exactly these, oldest first.
CREATE INDEX IF NOT EXISTS runbook_runs_live ON runbook_runs (created_at, id) WHERE status IN ` + runLiveStatuses + `;

-- One row per node a run was asked to recover. holding is false once the run
-- has finished and the node is free again; a run handed over to a person is
-- still holding, because a node left half recovered must not be given a second
-- procedure until somebody has looked at it.
CREATE TABLE IF NOT EXISTS runbook_run_targets (
    run_id text NOT NULL REFERENCES runbook_runs (id),
    target_id text NOT NULL,
    -- The order the nodes were asked for in, so the run reads back as it was
    -- written rather than alphabetically.
    ordinal integer NOT NULL,
    holding boolean NOT NULL,
    PRIMARY KEY (run_id, target_id)
);
-- One execution at a time per node, refused by Postgres. Two people pressing
-- start at the same moment both count the runs in flight before either write
-- lands, so the count cannot be the guard: the second INSERT waits for the
-- first and is then refused outright.
-- It is also the index that finds a node's holder: the only question anything
-- asks of a target is who holds it now.
CREATE UNIQUE INDEX IF NOT EXISTS ` + runTargetHoldIndex + ` ON runbook_run_targets (target_id) WHERE holding;

-- One row per idempotency key a run holds. A row is not proof that a step was
-- sent: every step has its key from the moment the run is created. What says a
-- step went out is its operation_id, written in the same transaction as the
-- step going dispatched, so a server that comes back up knows which operation
-- carried it. A retry has the same key, and so is the same row.
CREATE TABLE IF NOT EXISTS runbook_run_steps (
    idempotency_key text PRIMARY KEY,
    run_id text NOT NULL REFERENCES runbook_runs (id),
    step_index integer NOT NULL,
    phase text NOT NULL DEFAULT 'action',
    operation text NOT NULL DEFAULT '',
    operation_id text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT '',
    started_at timestamptz,
    -- A step has one action and at most one undo.
    UNIQUE (run_id, step_index, phase)
);
-- A completion arriving from an agent names an operation and nothing else.
-- This is what takes it to its step without reading every run.
CREATE UNIQUE INDEX IF NOT EXISTS runbook_run_steps_operation ON runbook_run_steps (operation_id) WHERE operation_id <> '';

-- A run's record, in the order the server wrote it. The sequence is the
-- server's own count, so two lines that share a timestamp are still in the
-- order they happened.
CREATE TABLE IF NOT EXISTS runbook_timeline (
    seq bigserial PRIMARY KEY,
    run_id text NOT NULL REFERENCES runbook_runs (id),
    sequence integer NOT NULL,
    at timestamptz NOT NULL,
    event text NOT NULL,
    step_index integer NOT NULL DEFAULT 0,
    actor text NOT NULL DEFAULT '',
    detail text NOT NULL DEFAULT '',
    evidence text NOT NULL DEFAULT '',
    -- Catches a mistake in the numbering, and nothing else. It is not what
    -- stops a retried write from telling the same thing twice: a retry would
    -- be given fresh numbers. What stops that is the version SaveRun tests
    -- first, whose refusal takes the whole transaction with it.
    UNIQUE (run_id, sequence)
);
-- No statement changes a line of a run's record, takes one out, or empties the
-- table. This is the shape audit_events uses, without its prune: an execution
-- record is what a bank reads afterwards and nothing prunes it.
CREATE OR REPLACE FUNCTION runbook_timeline_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'runbook_timeline is append-only: % refused', TG_OP;
END $$;
DROP TRIGGER IF EXISTS runbook_timeline_no_update ON runbook_timeline;
CREATE TRIGGER runbook_timeline_no_update BEFORE UPDATE ON runbook_timeline
    FOR EACH ROW EXECUTE FUNCTION runbook_timeline_append_only();
DROP TRIGGER IF EXISTS runbook_timeline_no_delete ON runbook_timeline;
CREATE TRIGGER runbook_timeline_no_delete BEFORE DELETE ON runbook_timeline
    FOR EACH ROW EXECUTE FUNCTION runbook_timeline_append_only();
DROP TRIGGER IF EXISTS runbook_timeline_no_truncate ON runbook_timeline;
CREATE TRIGGER runbook_timeline_no_truncate BEFORE TRUNCATE ON runbook_timeline
    FOR EACH STATEMENT EXECUTE FUNCTION runbook_timeline_append_only();

-- One person's decision on one run, bound to the version and the targets that
-- were on the screen. A step may hold more than one: an approval that went
-- stale under a changed procedure is kept and a fresh one is asked for.
CREATE TABLE IF NOT EXISTS runbook_approvals (
    id text PRIMARY KEY,
    run_id text NOT NULL REFERENCES runbook_runs (id),
    step_index integer NOT NULL,
    runbook_version integer NOT NULL,
    steps_fingerprint text NOT NULL,
    targets_fingerprint text NOT NULL,
    requested_by text NOT NULL,
    approved_by text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    status text NOT NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    decided_at timestamptz
);
CREATE INDEX IF NOT EXISTS runbook_approvals_step ON runbook_approvals (run_id, step_index, created_at DESC, id DESC);

-- One note per action sent to a node, which is all the per-hour cap reads.
-- These are the one part of the record that is pruned: the runs and their
-- timelines are the evidence and are kept, while a note older than the window
-- can no longer be counted by anything and is only ever added to.
CREATE TABLE IF NOT EXISTS runbook_actions (
    seq bigserial PRIMARY KEY,
    target_id text NOT NULL,
    action text NOT NULL,
    at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS runbook_actions_window ON runbook_actions (target_id, action, at DESC);
CREATE INDEX IF NOT EXISTS runbook_actions_at ON runbook_actions (at);
`

// ErrRunInFlight is a run refused because the node already has one. A run the
// engine still owns holds its node, and so does one handed over to a person:
// a node left half recovered gets no second procedure until somebody has
// looked at it.
var ErrRunInFlight = errors.New("the node already has an execution that has not finished")

// ErrRunChanged is an advance refused because the run moved since it was read.
// An agent's completion and the sweep can reach one run at the same moment,
// and a step recorded as finished and then written back as pending is a step
// the engine would send twice.
var ErrRunChanged = errors.New("the run was advanced after it was read")

// ErrRunMissing is a run that was never created.
var ErrRunMissing = errors.New("no run with that id")

// PostgresRuns reads and writes the record of what a procedure did.
type PostgresRuns struct{ pool *pgxpool.Pool }

// Runs is the execution record store of this database.
func (p *Postgres) Runs() *PostgresRuns {
	return &PostgresRuns{pool: p.pool}
}

// runDocument is what is read whole with a run or not at all.
type runDocument struct {
	Procedure []domain.RunbookStep    `json:"procedure"`
	Steps     []domain.RunbookRunStep `json:"steps"`
	// FactsAfter is the instant an action last finished on each node. It is
	// here rather than in a column because the engine is the only reader and
	// it reads it with the run. A restart that lost it would read a node's
	// reading from before the action as an account of what the action did.
	FactsAfter map[string]time.Time `json:"factsAfter,omitempty"`
	// Subject is what a recovery run is about and what was wrong when it was
	// asked for. It rides on the payload rather than in columns because
	// nothing queries it: it is read whole with the run and shown whole on the
	// record, and a run written before recoveries existed simply has none.
	Subject *domain.RunSubject `json:"subject,omitempty"`
	// CustomerDataBasis is what the person who asked for a drill recorded about
	// why a copy of real customer data may be restored. Here rather than in a
	// column for the same reason as Subject: nothing queries it, it is read
	// whole with the run and shown whole on the record, and a run asked for
	// where no such question arises simply has none.
	CustomerDataBasis string `json:"customerDataBasis,omitempty"`
	// GroupID, FenceRequired, DeclarationID and Drill are what make a run a
	// group's failover rather than one procedure on one host. They are here for
	// the same reason as the rest: nothing queries them, and they are read
	// whole with the run.
	//
	// FenceRequired is the one that matters most, and losing it was a real
	// fault. The engine refuses a write until every server named in it has
	// settled; a run that came back from here without it would be held to the
	// procedure's own fence steps alone, which is a second rule and not this
	// one. Both are now checked, so a loss here is no longer a way through --
	// but the list is still what the group said, and nothing else knows it.
	//
	// Drill is here so a drill cannot come back from a restart as a real
	// failover, which would put the wrong word on every screen and on the
	// record for ever.
	//
	// Kind is which of the three a group's run was. It used to be read back
	// off the procedure's name, which a person types and a copy keeps, so a
	// failback whose title did not begin with the word came back as a
	// failover.
	GroupID       string   `json:"groupId,omitempty"`
	FenceRequired []string `json:"fenceRequired,omitempty"`
	DeclarationID string   `json:"declarationId,omitempty"`
	Drill         bool     `json:"drill,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	// Target is what the group had signed up to when the run was created.
	Target *domain.RecoveryTarget `json:"target,omitempty"`
}

const runInsertSQL = `
INSERT INTO runbook_runs (id, runbook_id, runbook_name, runbook_version, steps_fingerprint, targets_fingerprint,
    status, step_cursor, requested_by, reason, stopped_by, stop_reason,
    created_at, updated_at, started_at, finished_at, deadline_at, payload)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`

// runUpdateSQL writes a run's new state against the version the caller read.
// The runbook, the fingerprints, who asked and when are not in it: they are
// what the run was asked for, an approval binds to them, and nothing after the
// first write may change them.
const runUpdateSQL = `
UPDATE runbook_runs SET status = $2, step_cursor = $3, stopped_by = $4, stop_reason = $5,
    updated_at = $6, started_at = $7, finished_at = $8, deadline_at = $9, payload = $10
WHERE id = $1 AND updated_at = $11`

// CreateRun writes a run, its step rows and its first timeline events in one
// transaction. ErrRunInFlight if the target already has a run the engine or a
// person still owns.
func (r *PostgresRuns) CreateRun(ctx context.Context, run domain.RunbookRun, approval *domain.RunbookApproval, events []domain.RunbookTimelineEvent) error {
	payload, err := json.Marshal(runDocument{Procedure: run.Procedure, Steps: run.Steps, FactsAfter: run.FactsAfter,
		Subject: run.Subject, CustomerDataBasis: run.CustomerDataBasis, GroupID: run.GroupID,
		FenceRequired: run.FenceRequired, DeclarationID: run.DeclarationID, Drill: run.Drill,
		Kind: run.Kind, Target: run.Target})
	if err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, runInsertSQL,
		run.ID, run.RunbookID, run.RunbookName, run.RunbookVersion, run.StepsFingerprint, run.TargetsFingerprint,
		run.Status, run.Cursor, run.RequestedBy, run.Reason, run.StoppedBy, run.StopReason,
		run.CreatedAt, run.UpdatedAt, run.StartedAt, run.FinishedAt, run.DeadlineAt, payload); err != nil {
		return err
	}
	if err := claimTargets(ctx, tx, run); err != nil {
		return err
	}
	if err := writeStepRows(ctx, tx, run); err != nil {
		return err
	}
	if approval != nil {
		if err := writeApproval(ctx, tx, *approval); err != nil {
			return err
		}
	}
	if err := appendTimeline(ctx, tx, run.ID, events); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveRun writes a run's new state, its step rows, any decision the move made
// and the new timeline events in one transaction. ErrRunChanged if updatedAt
// no longer matches the stored row, so a concurrent advance is refused rather
// than overwritten. The run's own UpdatedAt becomes the version the next
// advance has to name, so each advance must carry a later one.
//
// A nil approval means the move decided none. A non-nil one lands only if the
// move does: a stored decision that says granted beside a run nobody approved
// would be a record of something that did not happen.
func (r *PostgresRuns) SaveRun(ctx context.Context, run domain.RunbookRun, expected time.Time, events []domain.RunbookTimelineEvent, approval *domain.RunbookApproval) error {
	payload, err := json.Marshal(runDocument{Procedure: run.Procedure, Steps: run.Steps, FactsAfter: run.FactsAfter,
		Subject: run.Subject, CustomerDataBasis: run.CustomerDataBasis, GroupID: run.GroupID,
		FenceRequired: run.FenceRequired, DeclarationID: run.DeclarationID, Drill: run.Drill,
		Kind: run.Kind, Target: run.Target})
	if err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, runUpdateSQL,
		run.ID, run.Status, run.Cursor, run.StoppedBy, run.StopReason,
		run.UpdatedAt, run.StartedAt, run.FinishedAt, run.DeadlineAt, payload, expected)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// The write met a row it did not expect, or no row at all. Which it was
		// is read inside the same transaction, after the UPDATE has waited for
		// the row and tested the version it found.
		var present bool
		switch err := tx.QueryRow(ctx, `SELECT true FROM runbook_runs WHERE id = $1`, run.ID).Scan(&present); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrRunMissing
		case err != nil:
			return err
		default:
			return ErrRunChanged
		}
	}
	// A finished run lets its node go. A run handed over to a person keeps it.
	// The set of targets never changes after the run was asked for, so only
	// the hold is written here.
	if _, err := tx.Exec(ctx, `UPDATE runbook_run_targets SET holding = $2 WHERE run_id = $1 AND holding <> $2`,
		run.ID, !domain.RunFinished(run.Status)); err != nil {
		return err
	}
	if err := writeStepRows(ctx, tx, run); err != nil {
		return err
	}
	if approval != nil {
		if err := writeApproval(ctx, tx, *approval); err != nil {
			return err
		}
	}
	if err := appendTimeline(ctx, tx, run.ID, events); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const runTargetsSQL = `
INSERT INTO runbook_run_targets (run_id, target_id, ordinal, holding)
SELECT $1, t.target_id, t.ordinal, $4 FROM unnest($2::text[], $3::integer[]) AS t(target_id, ordinal)`

// claimTargets takes the run's nodes, and reports ErrRunInFlight when one of
// them is already held. The refusal is the unique index's, so it holds however
// two creates interleave.
func claimTargets(ctx context.Context, tx pgx.Tx, run domain.RunbookRun) error {
	targets, ordinals := make([]string, 0, len(run.TargetIDs)), make([]int32, 0, len(run.TargetIDs))
	seen := map[string]bool{}
	for _, target := range run.TargetIDs {
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		targets = append(targets, target)
		ordinals = append(ordinals, int32(len(ordinals)))
	}
	if len(targets) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, runTargetsSQL, run.ID, targets, ordinals, !domain.RunFinished(run.Status))
	var failure *pgconn.PgError
	if errors.As(err, &failure) && failure.Code == "23505" && failure.ConstraintName == runTargetHoldIndex {
		return ErrRunInFlight
	}
	return err
}

// A step sent again by a person carries a new key, and the table holds one row
// per step and phase. The superseded row goes in the same transaction as the
// new one: it is an index from a key to a step, not the record, and the record
// of every attempt is in the timeline, which nothing may rewrite.
const supersededStepSQL = `
DELETE FROM runbook_run_steps
WHERE run_id = $1 AND step_index = $2 AND phase = $3 AND idempotency_key <> $4`

const stepRowSQL = `
INSERT INTO runbook_run_steps (idempotency_key, run_id, step_index, phase, operation, operation_id, status, started_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (idempotency_key) DO UPDATE SET
    operation = excluded.operation, operation_id = excluded.operation_id,
    status = excluded.status, started_at = excluded.started_at`

// writeStepRows keeps the step index level with the run: a row for each step's
// action, and a second for its undo once the step's policy ran one. A step
// without a key has nothing to look up and gets no row. An undo carries no
// start time of its own, so its row has none.
func writeStepRows(ctx context.Context, tx pgx.Tx, run domain.RunbookRun) error {
	batch := &pgx.Batch{}
	for _, step := range run.Steps {
		if step.IdempotencyKey != "" {
			batch.Queue(supersededStepSQL, run.ID, step.Index, domain.RunPhaseAction, step.IdempotencyKey)
			batch.Queue(stepRowSQL, step.IdempotencyKey, run.ID, step.Index, domain.RunPhaseAction,
				step.Operation, step.OperationID, step.Status, step.StartedAt)
		}
		if step.Undo != nil && step.Undo.IdempotencyKey != "" {
			batch.Queue(supersededStepSQL, run.ID, step.Index, domain.RunPhaseUndo, step.Undo.IdempotencyKey)
			batch.Queue(stepRowSQL, step.Undo.IdempotencyKey, run.ID, step.Index, domain.RunPhaseUndo,
				step.Undo.Operation, step.Undo.OperationID, step.Undo.Status, nil)
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, batch).Close()
}

const timelineInsertSQL = `
INSERT INTO runbook_timeline (run_id, sequence, at, event, step_index, actor, detail, evidence)
SELECT $1, coalesce(max(sequence), 0) + 1, $2, $3, $4, $5, $6, $7
FROM runbook_timeline WHERE run_id = $1`

// appendTimeline adds lines to the end of one run's record and numbers them,
// ignoring any sequence or run id the events carry. The caller must have
// inserted or updated the run's row in this transaction: that row's lock is
// what keeps two writers from reading the same last number.
func appendTimeline(ctx context.Context, tx pgx.Tx, runID string, events []domain.RunbookTimelineEvent) error {
	if len(events) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, event := range events {
		batch.Queue(timelineInsertSQL, runID, event.At, event.Event,
			event.StepIndex, event.Actor, event.Detail, event.Evidence)
	}
	return tx.SendBatch(ctx, batch).Close()
}

// runSelect reads a run whole. The nodes come from their own table rather than
// from a column beside it, so the list a run reads back with and the holds the
// database enforces can never disagree.
const runSelect = `
SELECT r.id, r.runbook_id, r.runbook_name, r.runbook_version, r.steps_fingerprint, r.targets_fingerprint,
       r.status, r.step_cursor, r.requested_by, r.reason, r.stopped_by, r.stop_reason,
       r.created_at, r.updated_at, r.started_at, r.finished_at, r.deadline_at, r.payload,
       coalesce(t.target_ids, '{}'::text[])
FROM runbook_runs r
LEFT JOIN LATERAL (
    SELECT array_agg(held.target_id ORDER BY held.ordinal) AS target_ids
    FROM runbook_run_targets held WHERE held.run_id = r.id
) t ON true`

// Run reads one execution whole, procedure, steps and all.
func (r *PostgresRuns) Run(ctx context.Context, id string) (domain.RunbookRun, bool, error) {
	if id == "" {
		return domain.RunbookRun{}, false, nil
	}
	run, err := scanRun(r.pool.QueryRow(ctx, runSelect+` WHERE r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RunbookRun{}, false, nil
	}
	return run, err == nil, err
}

// ListRuns is newest first.
func (r *PostgresRuns) ListRuns(ctx context.Context, limit int) ([]domain.RunbookRun, error) {
	if limit <= 0 {
		return []domain.RunbookRun{}, nil
	}
	return r.queryRuns(ctx, runSelect+` ORDER BY r.created_at DESC, r.id DESC LIMIT $1`, limit)
}

// GroupRuns is every finished run of each named protection group, newest
// first, capped per group.
//
// It reads the group out of the run's own document rather than from a column,
// because that is where every other field of a group's run lives and adding a
// column would mean a migration for a query that runs once an hour. The cap is
// what keeps it affordable: readiness reads the newest switch and the newest
// one that stood as a proof, and a group that has been switched over fifty
// times does not make either of those older.
func (r *PostgresRuns) GroupRuns(ctx context.Context, groupIDs []string, perGroup int) (map[string][]domain.RunbookRun, error) {
	byGroup := map[string][]domain.RunbookRun{}
	if len(groupIDs) == 0 || perGroup <= 0 {
		return byGroup, nil
	}
	// payload is the column the run's document lives in. This read named a
	// column that does not exist, which no test caught because the memory
	// store answers the same question in Go: every real server answered
	// "42703: column r.document does not exist", readiness reported every
	// group's switchover records unreadable, and the one thing that would
	// have shown it is a store test against PostgreSQL.
	runs, err := r.queryRuns(ctx, runSelect+`
WHERE r.payload->>'groupId' = ANY($1)
ORDER BY r.created_at DESC, r.id DESC`, groupIDs)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if run.GroupID == "" || len(byGroup[run.GroupID]) >= perGroup {
			continue
		}
		byGroup[run.GroupID] = append(byGroup[run.GroupID], run)
	}
	return byGroup, nil
}

// LiveRuns is every run the engine still owns, oldest first, for the sweep and
// for picking up after a restart.
func (r *PostgresRuns) LiveRuns(ctx context.Context) ([]domain.RunbookRun, error) {
	return r.queryRuns(ctx, runSelect+` WHERE r.status IN `+runLiveStatuses+` ORDER BY r.created_at, r.id`)
}

// RunsHoldingTarget is every run, live or handed over, that still holds a node.
func (r *PostgresRuns) RunsHoldingTarget(ctx context.Context, targetID string) ([]domain.RunbookRun, error) {
	if targetID == "" {
		return []domain.RunbookRun{}, nil
	}
	return r.queryRuns(ctx, runSelect+`
WHERE EXISTS (SELECT 1 FROM runbook_run_targets hold
              WHERE hold.run_id = r.id AND hold.target_id = $1 AND hold.holding)
ORDER BY r.created_at, r.id`, targetID)
}

// CountUnfinishedRuns counts every run the engine still owns, for the parallel
// bound.
func (r *PostgresRuns) CountUnfinishedRuns(ctx context.Context) (int, error) {
	var count int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM runbook_runs WHERE status IN `+runLiveStatuses).Scan(&count)
	return count, err
}

func (r *PostgresRuns) queryRuns(ctx context.Context, sql string, args ...any) ([]domain.RunbookRun, error) {
	rows, err := r.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []domain.RunbookRun{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func scanRun(row scanner) (domain.RunbookRun, error) {
	var run domain.RunbookRun
	var payload []byte
	if err := row.Scan(&run.ID, &run.RunbookID, &run.RunbookName, &run.RunbookVersion,
		&run.StepsFingerprint, &run.TargetsFingerprint, &run.Status, &run.Cursor,
		&run.RequestedBy, &run.Reason, &run.StoppedBy, &run.StopReason,
		&run.CreatedAt, &run.UpdatedAt, &run.StartedAt, &run.FinishedAt, &run.DeadlineAt,
		&payload, &run.TargetIDs); err != nil {
		return run, err
	}
	run.Procedure, run.Steps = []domain.RunbookStep{}, []domain.RunbookRunStep{}
	if len(payload) > 0 {
		var document runDocument
		if err := json.Unmarshal(payload, &document); err != nil {
			return run, err
		}
		if document.Procedure != nil {
			run.Procedure = document.Procedure
		}
		if document.Steps != nil {
			run.Steps = document.Steps
		}
		run.FactsAfter = document.FactsAfter
		run.Subject = document.Subject
		run.CustomerDataBasis = document.CustomerDataBasis
		run.GroupID, run.FenceRequired = document.GroupID, document.FenceRequired
		run.DeclarationID, run.Drill = document.DeclarationID, document.Drill
		run.Kind, run.Target = document.Kind, document.Target
	}
	if run.TargetIDs == nil {
		run.TargetIDs = []string{}
	}
	return run, nil
}

// StepByOperation finds the run, step index and phase an operation belongs to,
// so a completion arriving from an agent reaches the right step without the
// engine searching every run.
func (r *PostgresRuns) StepByOperation(ctx context.Context, operationID string) (runID string, stepIndex int, phase string, ok bool, err error) {
	return r.step(ctx, `SELECT run_id, step_index, phase FROM runbook_run_steps WHERE operation_id = $1`, operationID)
}

// StepByKey does the same for an idempotency key.
func (r *PostgresRuns) StepByKey(ctx context.Context, key string) (runID string, stepIndex int, phase string, ok bool, err error) {
	return r.step(ctx, `SELECT run_id, step_index, phase FROM runbook_run_steps WHERE idempotency_key = $1`, key)
}

// step answers one exact lookup. An empty identifier names nothing: rows carry
// an empty operation id until they are dispatched, and matching on it would
// hand the caller whichever of them came first.
func (r *PostgresRuns) step(ctx context.Context, sql, value string) (string, int, string, bool, error) {
	if value == "" {
		return "", 0, "", false, nil
	}
	var runID, phase string
	var stepIndex int
	switch err := r.pool.QueryRow(ctx, sql, value).Scan(&runID, &stepIndex, &phase); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", 0, "", false, nil
	case err != nil:
		return "", 0, "", false, err
	}
	return runID, stepIndex, phase, true, nil
}

const approvalSelect = `
SELECT id, run_id, step_index, runbook_version, steps_fingerprint, targets_fingerprint,
       requested_by, approved_by, reason, status, created_at, expires_at, decided_at
FROM runbook_approvals`

// Approval reads one decision.
func (r *PostgresRuns) Approval(ctx context.Context, id string) (domain.RunbookApproval, bool, error) {
	if id == "" {
		return domain.RunbookApproval{}, false, nil
	}
	return readApproval(r.pool.QueryRow(ctx, approvalSelect+` WHERE id = $1`, id))
}

// ApprovalForRun is the approval a step is waiting on: the newest, because an
// approval that went stale under a changed procedure is kept on the record and
// a fresh one is asked for.
func (r *PostgresRuns) ApprovalForRun(ctx context.Context, runID string, stepIndex int) (domain.RunbookApproval, bool, error) {
	if runID == "" {
		return domain.RunbookApproval{}, false, nil
	}
	return readApproval(r.pool.QueryRow(ctx, approvalSelect+`
WHERE run_id = $1 AND step_index = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, runID, stepIndex))
}

func readApproval(row scanner) (domain.RunbookApproval, bool, error) {
	var approval domain.RunbookApproval
	switch err := row.Scan(&approval.ID, &approval.RunID, &approval.StepIndex, &approval.RunbookVersion,
		&approval.StepsFingerprint, &approval.TargetsFingerprint, &approval.RequestedBy, &approval.ApprovedBy,
		&approval.Reason, &approval.Status, &approval.CreatedAt, &approval.ExpiresAt, &approval.DecidedAt); {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.RunbookApproval{}, false, nil
	case err != nil:
		return domain.RunbookApproval{}, false, err
	}
	return approval, true, nil
}

const approvalWriteSQL = `
INSERT INTO runbook_approvals (id, run_id, step_index, runbook_version, steps_fingerprint, targets_fingerprint,
    requested_by, approved_by, reason, status, created_at, expires_at, decided_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET
    approved_by = excluded.approved_by, reason = excluded.reason,
    status = excluded.status, decided_at = excluded.decided_at`

// SaveApproval writes an approval on its own, outside any move of a run. The
// engine records a decision through SaveRun, so the decision and the move it
// belongs to stand or fall together; this is for putting one on the record
// when there is no move to carry it.
//
// What was on the screen when the approval was asked for -- the version, the
// fingerprints and who asked -- is written once and never rewritten: an
// approval that no longer matches the run is answered with a fresh one, not an
// edited one.
func (r *PostgresRuns) SaveApproval(ctx context.Context, approval domain.RunbookApproval) error {
	return writeApproval(ctx, r.pool, approval)
}

// runWriter is whatever the write is running on: the pool for a write of its
// own, or the transaction a run is being created in.
type runWriter interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func writeApproval(ctx context.Context, on runWriter, approval domain.RunbookApproval) error {
	_, err := on.Exec(ctx, approvalWriteSQL, approval.ID, approval.RunID, approval.StepIndex,
		approval.RunbookVersion, approval.StepsFingerprint, approval.TargetsFingerprint,
		approval.RequestedBy, approval.ApprovedBy, approval.Reason, approval.Status,
		approval.CreatedAt, approval.ExpiresAt, approval.DecidedAt)
	return err
}

// Timeline is a run's record in the order it was written.
func (r *PostgresRuns) Timeline(ctx context.Context, runID string) ([]domain.RunbookTimelineEvent, error) {
	if runID == "" {
		return []domain.RunbookTimelineEvent{}, nil
	}
	rows, err := r.pool.Query(ctx, `
SELECT run_id, sequence, at, event, step_index, actor, detail, evidence
FROM runbook_timeline WHERE run_id = $1 ORDER BY sequence, seq`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []domain.RunbookTimelineEvent{}
	for rows.Next() {
		var event domain.RunbookTimelineEvent
		if err := rows.Scan(&event.RunID, &event.Sequence, &event.At, &event.Event,
			&event.StepIndex, &event.Actor, &event.Detail, &event.Evidence); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// RecordAction notes that an action was sent to a node, for the per-hour cap.
func (r *PostgresRuns) RecordAction(ctx context.Context, targetID, action string, at time.Time) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO runbook_actions (target_id, action, at) VALUES ($1, $2, $3)`,
		targetID, action, at)
	return err
}

// CountActionsSince counts repeats of one action on one node in a window.
func (r *PostgresRuns) CountActionsSince(ctx context.Context, targetID, action string, since time.Time) (int, error) {
	var count int
	err := r.pool.QueryRow(ctx, `
SELECT count(*) FROM runbook_actions WHERE target_id = $1 AND action = $2 AND at >= $3`,
		targetID, action, since).Scan(&count)
	return count, err
}

// PruneActions drops action notes older than the window needs. The cap reads
// one hour of them, so older ones only take up room. The caller chooses how
// far past that hour to keep.
func (r *PostgresRuns) PruneActions(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `DELETE FROM runbook_actions WHERE at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
