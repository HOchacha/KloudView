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
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// actuatorDeclarationSchema keeps what each host's privileged helper says its
// declaration allows: one row per node, replaced by every report.
//
// One table and no change history, which is where this differs from protection.
// Nothing asks how long a host has allowed what it allows -- the question an
// operator asks is "will the promote I am about to plan be refused there" --
// and the declaration carries the file's digest, so a reader can already see
// that a host's declaration was edited since they last looked. A history here
// would be rows nothing could ever ask for.
//
// The declaration rides as jsonb rather than as columns for the reason the
// protection report does: it is read whole or not at all, and a column per
// declared entry would be a migration per thing a host learns to declare.
//
// A node that has never reported has no row. That is the whole of how "nobody
// has said what this host allows" is kept apart from "this host allows
// nothing": the second is a row whose state is not read, and the first is the
// absence of a row. A zero value here would collapse the two.
var actuatorDeclarationSchema = `
CREATE TABLE IF NOT EXISTS actuator_declarations (
    node_id text PRIMARY KEY,
    observed_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    declaration jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
`

// actuatorDeclarationTimeout cuts off any one statement here, as a protection
// statement is cut off, so a slow read cannot hold a pool connection the state
// save needs.
const actuatorDeclarationTimeout = 10 * time.Second

// PostgresActuatorDeclarations reads and writes the declarations of a database.
type PostgresActuatorDeclarations struct {
	pool *pgxpool.Pool
}

// ActuatorDeclarations is the declaration store of this database, and is what a
// production server is wired to.
func (p *Postgres) ActuatorDeclarations() *PostgresActuatorDeclarations {
	return &PostgresActuatorDeclarations{pool: p.pool}
}

// actuatorDeclarationAdvance decides what one report does to what a node holds.
// Both stores run on it, so a server answers the same with a database and
// without one.
//
// Agents retry, so a report can arrive after a newer one has landed. Keeping
// the older of the two would roll the answer backwards: an operator who has
// just fixed a declaration would watch the console go back to saying it is
// broken.
func actuatorDeclarationAdvance(stored domain.ActuatorDeclaration, found bool, incoming domain.ActuatorDeclaration) (next domain.ActuatorDeclaration, delayed bool) {
	if found && incoming.ObservedAt.Before(stored.ObservedAt) {
		return stored, true
	}
	return incoming, false
}

const actuatorDeclarationColumns = `node_id, observed_at, received_at, declaration`

const actuatorDeclarationUpsert = `
INSERT INTO actuator_declarations (node_id, observed_at, received_at, declaration, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (node_id) DO UPDATE SET
    observed_at = excluded.observed_at, received_at = excluded.received_at,
    declaration = excluded.declaration, updated_at = now()`

// SaveActuatorDeclaration stores one node's declaration and returns what the
// node holds afterwards. A report older than the stored one is kept out and the
// stored one is returned unchanged.
func (p *PostgresActuatorDeclarations) SaveActuatorDeclaration(ctx context.Context, incoming domain.ActuatorDeclaration) (domain.ActuatorDeclaration, error) {
	ctx, cancel := context.WithTimeout(ctx, actuatorDeclarationTimeout)
	defer cancel()
	var result domain.ActuatorDeclaration
	err := p.run(ctx, false, func(tx pgx.Tx) error {
		// The row is locked for the whole decision: two reports of one node
		// landing together would otherwise each read the state before the other
		// and the older could win.
		stored, found, err := actuatorDeclarationRow(ctx, tx,
			`SELECT `+actuatorDeclarationColumns+` FROM actuator_declarations WHERE node_id = $1 FOR UPDATE`, incoming.NodeID)
		if err != nil {
			return err
		}
		next, delayed := actuatorDeclarationAdvance(stored, found, incoming)
		result = next
		if delayed {
			return nil
		}
		document, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, actuatorDeclarationUpsert, next.NodeID, next.ObservedAt, next.ReceivedAt, document); err != nil {
			return fmt.Errorf("actuator declaration: %w", err)
		}
		return nil
	})
	return result, err
}

// ActuatorDeclarations is the latest declaration of each node named. A node
// that has reported nothing is absent rather than empty: the caller knows which
// nodes it asked about, and a zero declaration would read as a host that allows
// nothing.
func (p *PostgresActuatorDeclarations) ActuatorDeclarations(ctx context.Context, nodeIDs []string) ([]domain.ActuatorDeclaration, error) {
	declarations := []domain.ActuatorDeclaration{}
	if len(nodeIDs) == 0 {
		return declarations, nil
	}
	ctx, cancel := context.WithTimeout(ctx, actuatorDeclarationTimeout)
	defer cancel()
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+actuatorDeclarationColumns+` FROM actuator_declarations WHERE node_id = ANY($1)`, nodeIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			declaration, err := scanActuatorDeclarationRow(rows)
			if err != nil {
				return err
			}
			declarations = append(declarations, declaration)
		}
		return rows.Err()
	})
	return declarations, err
}

// AddressDeclarations is every host in the fleet whose declaration was read and
// names one of these addresses. It is asked of the fleet and not of a list of
// hosts: the host already answering for an address may be in no group at all.
func (p *PostgresActuatorDeclarations) AddressDeclarations(ctx context.Context, names []string) ([]domain.ActuatorDeclaration, error) {
	ctx, cancel := context.WithTimeout(ctx, actuatorDeclarationTimeout)
	defer cancel()
	declarations := []domain.ActuatorDeclaration{}
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+actuatorDeclarationColumns+` FROM actuator_declarations
             WHERE declaration->>'state' = $1 AND declaration->'addresses' ?| $2`, domain.ActuatorDeclarationRead, names)
		if err != nil {
			return err
		}
		declarations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ActuatorDeclaration, error) {
			return scanActuatorDeclarationRow(row)
		})
		return err
	})
	return declarations, err
}

// run holds one statement set to a transaction whose statements are cut off
// after actuatorDeclarationTimeout, as a protection statement is.
func (p *PostgresActuatorDeclarations) run(ctx context.Context, readOnly bool, work func(pgx.Tx) error) error {
	options := pgx.TxOptions{}
	if readOnly {
		options.AccessMode = pgx.ReadOnly
	}
	tx, err := p.pool.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", actuatorDeclarationTimeout.Milliseconds())); err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func actuatorDeclarationRow(ctx context.Context, tx pgx.Tx, statement, nodeID string) (domain.ActuatorDeclaration, bool, error) {
	declaration, err := scanActuatorDeclarationRow(tx.QueryRow(ctx, statement, nodeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ActuatorDeclaration{}, false, nil
	}
	return declaration, err == nil, err
}

// scanActuatorDeclarationRow reads the document and then puts the row's own
// columns back over it, so the times a reader gets are the ones the database
// rounded and stored rather than the ones the document happened to carry.
func scanActuatorDeclarationRow(row scanner) (domain.ActuatorDeclaration, error) {
	var stored domain.ActuatorDeclaration
	var nodeID string
	var observedAt, receivedAt time.Time
	var document []byte
	if err := row.Scan(&nodeID, &observedAt, &receivedAt, &document); err != nil {
		return stored, err
	}
	if err := json.Unmarshal(document, &stored); err != nil {
		return stored, err
	}
	stored.NodeID, stored.ObservedAt, stored.ReceivedAt = nodeID, observedAt, receivedAt
	return stored, nil
}

// MemoryActuatorDeclarations keeps each node's latest declaration in memory, so
// a server with no database answers these routes rather than 503ing: a
// declaration is something an agent reports on a cycle, not a record anybody
// signs. A server that has just restarted holds none, and every node then
// correctly reads as one nobody has heard from yet.
type MemoryActuatorDeclarations struct {
	mu     sync.Mutex
	latest map[string]domain.ActuatorDeclaration
}

func NewMemoryActuatorDeclarations() *MemoryActuatorDeclarations {
	return &MemoryActuatorDeclarations{latest: map[string]domain.ActuatorDeclaration{}}
}

func (m *MemoryActuatorDeclarations) SaveActuatorDeclaration(_ context.Context, incoming domain.ActuatorDeclaration) (domain.ActuatorDeclaration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, found := m.latest[incoming.NodeID]
	next, delayed := actuatorDeclarationAdvance(stored, found, incoming)
	if !delayed {
		m.latest[incoming.NodeID] = next
	}
	return next, nil
}

func (m *MemoryActuatorDeclarations) ActuatorDeclarations(_ context.Context, nodeIDs []string) ([]domain.ActuatorDeclaration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	declarations := []domain.ActuatorDeclaration{}
	for _, nodeID := range nodeIDs {
		if stored, ok := m.latest[nodeID]; ok {
			declarations = append(declarations, stored)
		}
	}
	return declarations, nil
}

// AddressDeclarations over the declarations this server holds in memory.
func (m *MemoryActuatorDeclarations) AddressDeclarations(_ context.Context, names []string) ([]domain.ActuatorDeclaration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	declarations := []domain.ActuatorDeclaration{}
	for _, stored := range m.latest {
		if stored.State == domain.ActuatorDeclarationRead &&
			slices.ContainsFunc(stored.Addresses, func(address string) bool { return slices.Contains(names, address) }) {
			declarations = append(declarations, stored)
		}
	}
	return declarations, nil
}
