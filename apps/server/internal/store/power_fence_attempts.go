package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What was asked of a node's power, and what came of it.
//
// It is a table and not part of the state document because it is written before
// the request it describes goes out. The document is a snapshot taken every few
// seconds, so a server that died just after a cut would come back with no sign
// that one was ever sent.

// fenceAttemptStepIndex holds one procedure step to one attempt. Its name is
// what tells that refusal apart from any other unique violation.
const fenceAttemptStepIndex = "power_fence_attempts_one_per_step"

// powerFenceAttemptSchema keeps the fields a statement filters on as columns.
// The payload is the attempt as the API answers it. It names no credential and
// no address: neither is part of an attempt.
const powerFenceAttemptSchema = `
CREATE TABLE IF NOT EXISTS power_fence_attempts (
    id text PRIMARY KEY,
    node_id text NOT NULL,
    run_id text NOT NULL DEFAULT '',
    step_key text NOT NULL DEFAULT '',
    action text NOT NULL,
    started_at timestamptz NOT NULL,
    payload jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS power_fence_attempts_by_node
    ON power_fence_attempts (node_id, started_at DESC, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS ` + fenceAttemptStepIndex + `
    ON power_fence_attempts (step_key) WHERE step_key <> '';
`

// fenceAttemptTimeout bounds one statement, so a database that hangs cannot
// hold a recovery open.
const fenceAttemptTimeout = 5 * time.Second

// fenceAttemptsKept is how many attempts that changed something, or were
// refused, one node keeps beyond those a run refers to.
const fenceAttemptsKept = 20

// ErrFenceAttemptExists is a second attempt for a procedure step that already
// made one.
var ErrFenceAttemptExists = errors.New("this step has already made its attempt on this server's power")

// PostgresFenceAttempts is the attempts record in the database.
type PostgresFenceAttempts struct{ pool *pgxpool.Pool }

// FenceAttempts is the attempts record of this database.
func (p *Postgres) FenceAttempts() *PostgresFenceAttempts {
	return &PostgresFenceAttempts{pool: p.pool}
}

// SaveFenceAttempt commits one attempt as it stands now: first as going out,
// then under the same id with its outcome.
func (f *PostgresFenceAttempts) SaveFenceAttempt(ctx context.Context, attempt domain.FenceAttempt) error {
	payload, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fenceAttemptTimeout)
	defer cancel()
	_, err = f.pool.Exec(ctx, `
        INSERT INTO power_fence_attempts (id, node_id, run_id, step_key, action, started_at, payload)
        VALUES ($1, $2, $3, $4, $5, $6, $7)
        ON CONFLICT (id) DO UPDATE SET payload = excluded.payload`,
		attempt.ID, attempt.NodeID, attempt.RunID, attempt.StepKey, attempt.Action, attempt.StartedAt, payload)
	var violation *pgconn.PgError
	if errors.As(err, &violation) && violation.ConstraintName == fenceAttemptStepIndex {
		return ErrFenceAttemptExists
	}
	return err
}

// PruneFenceAttempts drops the attempts on one node nobody needs any longer.
//
// Three things are never dropped: an attempt a stored run refers to, the newest
// attempt of each action, and the newest fenceAttemptsKept that were not
// readings. The newest reading is what says whether the controller is proven,
// which is why newest is counted for each action and not over all of them.
func (f *PostgresFenceAttempts) PruneFenceAttempts(ctx context.Context, nodeID string) error {
	ctx, cancel := context.WithTimeout(ctx, fenceAttemptTimeout)
	defer cancel()
	_, err := f.pool.Exec(ctx, `
        DELETE FROM power_fence_attempts a
         WHERE a.node_id = $1
           AND NOT EXISTS (SELECT 1 FROM runbook_runs r WHERE r.id = a.run_id)
           AND a.id NOT IN (
               SELECT DISTINCT ON (action) id FROM power_fence_attempts
                WHERE node_id = $1 ORDER BY action, started_at DESC, id DESC)
           AND a.id NOT IN (
               SELECT id FROM power_fence_attempts
                WHERE node_id = $1 AND action <> $2 ORDER BY started_at DESC, id DESC LIMIT $3)`,
		nodeID, domain.PowerActionRead, fenceAttemptsKept)
	return err
}

// FenceAttempts is what has been tried on one node, newest first.
func (f *PostgresFenceAttempts) FenceAttempts(ctx context.Context, nodeID string) ([]domain.FenceAttempt, error) {
	ctx, cancel := context.WithTimeout(ctx, fenceAttemptTimeout)
	defer cancel()
	rows, err := f.pool.Query(ctx, `
        SELECT payload FROM power_fence_attempts WHERE node_id = $1 ORDER BY started_at DESC, id DESC`, nodeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanFenceAttempt)
}

// FenceAttemptForStep is the attempt one procedure step has already made.
func (f *PostgresFenceAttempts) FenceAttemptForStep(ctx context.Context, stepKey string) (domain.FenceAttempt, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, fenceAttemptTimeout)
	defer cancel()
	rows, err := f.pool.Query(ctx, `
        SELECT payload FROM power_fence_attempts WHERE step_key = $1 AND step_key <> ''`, stepKey)
	if err != nil {
		return domain.FenceAttempt{}, false, err
	}
	attempt, err := pgx.CollectOneRow(rows, scanFenceAttempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.FenceAttempt{}, false, nil
	}
	return attempt, err == nil, err
}

func scanFenceAttempt(row pgx.CollectableRow) (domain.FenceAttempt, error) {
	var payload []byte
	var attempt domain.FenceAttempt
	if err := row.Scan(&payload); err != nil {
		return attempt, err
	}
	if err := json.Unmarshal(payload, &attempt); err != nil {
		return attempt, fmt.Errorf("a stored power attempt could not be read: %w", err)
	}
	return attempt, nil
}

// MemoryFenceAttempts keeps the record for a server with no database. Such a
// server carries out no procedures, so no attempt here belongs to a run.
type MemoryFenceAttempts struct {
	mu sync.Mutex
	// byNode is newest first.
	byNode map[string][]domain.FenceAttempt
}

func NewMemoryFenceAttempts() *MemoryFenceAttempts {
	return &MemoryFenceAttempts{byNode: map[string][]domain.FenceAttempt{}}
}

func (m *MemoryFenceAttempts) SaveFenceAttempt(_ context.Context, attempt domain.FenceAttempt) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.byNode[attempt.NodeID]
	for index, other := range held {
		if other.ID == attempt.ID {
			held[index] = attempt
			return nil
		}
		if attempt.StepKey != "" && other.StepKey == attempt.StepKey {
			return ErrFenceAttemptExists
		}
	}
	m.byNode[attempt.NodeID] = append([]domain.FenceAttempt{attempt}, held...)
	return nil
}

func (m *MemoryFenceAttempts) PruneFenceAttempts(_ context.Context, nodeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]int{}
	changes := 0
	m.byNode[nodeID] = slices.DeleteFunc(m.byNode[nodeID], func(attempt domain.FenceAttempt) bool {
		seen[attempt.Action]++
		if attempt.Action != domain.PowerActionRead {
			changes++
			return changes > fenceAttemptsKept && seen[attempt.Action] > 1
		}
		return seen[attempt.Action] > 1
	})
	return nil
}

func (m *MemoryFenceAttempts) FenceAttempts(_ context.Context, nodeID string) ([]domain.FenceAttempt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.byNode[nodeID]), nil
}

func (m *MemoryFenceAttempts) FenceAttemptForStep(_ context.Context, stepKey string) (domain.FenceAttempt, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, attempts := range m.byNode {
		for _, attempt := range attempts {
			if stepKey != "" && attempt.StepKey == stepKey {
				return attempt, true, nil
			}
		}
	}
	return domain.FenceAttempt{}, false, nil
}
