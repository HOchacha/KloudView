package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// protectionSchema keeps a node's recovery evidence in two tables, because two
// different questions are asked of it.
//
// protection_reports answers "what does this node hold now": one row per node,
// replaced by every report, read by the console a node at a time or a fleet at
// a time. protection_changes answers "since when": one row per time the
// signature moved, which is the only thing a duration can be read from. A row
// per report would be a sample log, and every node's answer to "how long has
// it been like this" would be "a few seconds".
//
// The report rides as jsonb in both rather than as columns. It is read whole
// or not at all, and its shape is the agent's to grow; a column per finding
// would be a migration per field an agent learns to read.
var protectionSchema = `
CREATE TABLE IF NOT EXISTS protection_reports (
    node_id text PRIMARY KEY,
    agent_id text NOT NULL,
    observed_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    signature text NOT NULL,
    -- The at of this node's newest change row. Carried here so the question an
    -- operator asks first is answered by the same single row as the state
    -- itself, rather than by a join over the history on every read.
    since timestamptz NOT NULL,
    report jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS protection_changes (
    node_id text NOT NULL,
    at timestamptz NOT NULL,
    signature text NOT NULL,
    report jsonb NOT NULL,
    -- One node's changes, newest first, is the only way this is ever read, and
    -- the key answers it without an index of its own.
    PRIMARY KEY (node_id, at)
);
`

// protectionTimeout cuts off any one protection statement, as a log read is cut
// off, so a slow read cannot hold a pool connection the state save needs.
const protectionTimeout = 10 * time.Second

// PostgresProtection reads and writes the protection evidence of a database.
type PostgresProtection struct {
	pool *pgxpool.Pool
}

// Protection is the protection store of this database, and is what a production
// server is wired to: evidence that does not outlive a restart cannot answer
// how long a node has been in the state it is in.
func (p *Postgres) Protection() *PostgresProtection {
	return &PostgresProtection{pool: p.pool}
}

// protectionAdvance decides what one report does to the evidence a node holds:
// whether it is news at all, whether the node's state moved, and what since is
// afterwards. Both stores run on it, so a server answers the same with a
// database and without one.
func protectionAdvance(stored domain.StoredProtectionReport, found bool, incoming domain.StoredProtectionReport) (next domain.StoredProtectionReport, changed, delayed bool) {
	// Agents retry, so a report can arrive after a newer one has landed.
	// Keeping the older of the two would roll the evidence backwards and read
	// as the node having changed twice.
	if found && incoming.ObservedAt.Before(stored.ObservedAt) {
		return stored, false, true
	}
	if found && stored.Signature == incoming.Signature {
		incoming.Since = stored.Since
		return incoming, false, false
	}
	// The first report of a node is a change too: the state it is in began,
	// as far as anyone here knows, when it was first reported.
	incoming.Since = incoming.ReceivedAt
	return incoming, true, false
}

const protectionReportColumns = `node_id, agent_id, observed_at, received_at, signature, since, report`

const protectionUpsert = `
INSERT INTO protection_reports (node_id, agent_id, observed_at, received_at, signature, since, report, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (node_id) DO UPDATE SET
    agent_id = excluded.agent_id, observed_at = excluded.observed_at, received_at = excluded.received_at,
    signature = excluded.signature, since = excluded.since, report = excluded.report, updated_at = now()`

// protectionChangeInsert writes the change the signature moved to. A report
// retried after its commit reply was lost carries the same arrival time and
// writes the same row.
const protectionChangeInsert = `
INSERT INTO protection_changes (node_id, at, signature, report) VALUES ($1, $2, $3, $4)
ON CONFLICT (node_id, at) DO UPDATE SET signature = excluded.signature, report = excluded.report`

// protectionChangePrune drops a node's oldest changes once it holds more than
// the cap. The newest are kept: the oldest change of a node that has flapped a
// hundred times says nothing anybody will ask about, and the newest is what
// since is read from.
const protectionChangePrune = `
DELETE FROM protection_changes WHERE node_id = $1 AND at < (
    SELECT min(at) FROM (
        SELECT at FROM protection_changes WHERE node_id = $1 ORDER BY at DESC LIMIT $2
    ) AS newest
)`

// SaveProtectionReport stores one node's report and returns the evidence the
// node holds afterwards. A report older than the stored one is kept out and
// the stored evidence is returned unchanged.
func (p *PostgresProtection) SaveProtectionReport(ctx context.Context, incoming domain.StoredProtectionReport) (domain.StoredProtectionReport, error) {
	ctx, cancel := context.WithTimeout(ctx, protectionTimeout)
	defer cancel()
	var result domain.StoredProtectionReport
	err := p.run(ctx, false, func(tx pgx.Tx) error {
		// The row is locked for the whole decision: two reports of one node
		// landing together would otherwise each read the state before the
		// other and write two change rows for one move.
		stored, found, err := protectionRow(ctx, tx, `SELECT `+protectionReportColumns+` FROM protection_reports WHERE node_id = $1 FOR UPDATE`, incoming.NodeID)
		if err != nil {
			return err
		}
		next, changed, delayed := protectionAdvance(stored, found, incoming)
		result = next
		if delayed {
			return nil
		}
		document, err := json.Marshal(next.Report)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, protectionUpsert, next.NodeID, next.AgentID, next.ObservedAt, next.ReceivedAt, next.Signature, next.Since, document); err != nil {
			return fmt.Errorf("protection report: %w", err)
		}
		if !changed {
			return nil
		}
		if _, err := tx.Exec(ctx, protectionChangeInsert, next.NodeID, next.Since, next.Signature, document); err != nil {
			return fmt.Errorf("protection change: %w", err)
		}
		if _, err := tx.Exec(ctx, protectionChangePrune, next.NodeID, domain.MaxProtectionHistory); err != nil {
			return fmt.Errorf("protection history: %w", err)
		}
		return nil
	})
	return result, err
}

// ProtectionReports is the latest report of each node named. A node that has
// reported nothing is absent rather than empty: the caller knows which nodes it
// asked about, and a zero report would read as a node with nothing to protect.
func (p *PostgresProtection) ProtectionReports(ctx context.Context, nodeIDs []string) ([]domain.StoredProtectionReport, error) {
	reports := []domain.StoredProtectionReport{}
	if len(nodeIDs) == 0 {
		return reports, nil
	}
	ctx, cancel := context.WithTimeout(ctx, protectionTimeout)
	defer cancel()
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+protectionReportColumns+` FROM protection_reports WHERE node_id = ANY($1)`, nodeIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			report, err := scanProtectionRow(rows)
			if err != nil {
				return err
			}
			reports = append(reports, report)
		}
		return rows.Err()
	})
	return reports, err
}

// run holds one protection statement set to a transaction whose statements are
// cut off after protectionTimeout, as a log read is.
func (p *PostgresProtection) run(ctx context.Context, readOnly bool, work func(pgx.Tx) error) error {
	options := pgx.TxOptions{}
	if readOnly {
		options.AccessMode = pgx.ReadOnly
	}
	tx, err := p.pool.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", protectionTimeout.Milliseconds())); err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func protectionRow(ctx context.Context, tx pgx.Tx, statement, nodeID string) (domain.StoredProtectionReport, bool, error) {
	report, err := scanProtectionRow(tx.QueryRow(ctx, statement, nodeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoredProtectionReport{}, false, nil
	}
	return report, err == nil, err
}

func scanProtectionRow(row scanner) (domain.StoredProtectionReport, error) {
	var stored domain.StoredProtectionReport
	var document []byte
	if err := row.Scan(&stored.NodeID, &stored.AgentID, &stored.ObservedAt, &stored.ReceivedAt, &stored.Signature, &stored.Since, &document); err != nil {
		return stored, err
	}
	return stored, json.Unmarshal(document, &stored.Report)
}

// MemoryProtection keeps each node's latest report in memory, so a server with
// no database answers the protection routes rather than 503ing: a report is
// telemetry an agent sends every cycle, not a record someone signs.
//
// It keeps no change history. Nothing reads the history through this interface
// -- "since when" is answered by the since of the latest report, and the rows
// themselves are read from the database by whatever turns this evidence into a
// verdict -- so a history here would be a list nothing could ever ask for.
type MemoryProtection struct {
	mu     sync.Mutex
	latest map[string]domain.StoredProtectionReport
}

func NewMemoryProtection() *MemoryProtection {
	return &MemoryProtection{latest: map[string]domain.StoredProtectionReport{}}
}

func (m *MemoryProtection) SaveProtectionReport(_ context.Context, incoming domain.StoredProtectionReport) (domain.StoredProtectionReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, found := m.latest[incoming.NodeID]
	next, _, delayed := protectionAdvance(stored, found, incoming)
	if !delayed {
		m.latest[incoming.NodeID] = next
	}
	return next, nil
}

func (m *MemoryProtection) ProtectionReports(_ context.Context, nodeIDs []string) ([]domain.StoredProtectionReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	reports := []domain.StoredProtectionReport{}
	for _, nodeID := range nodeIDs {
		if stored, ok := m.latest[nodeID]; ok {
			reports = append(reports, stored)
		}
	}
	return reports, nil
}

// ClusterPrimaries is every node whose newest report says it holds a primary of
// one of these database clusters, named by the cluster's own identity or by its
// name where no identity is carried.
//
// It is its own question and not a read of every report, because it is asked at
// the one moment a step is about to let a side write and the answer decides
// whether it may. A server with forty-three agents would otherwise read
// forty-three whole reports to find out whether any of them says "primary",
// every time a failover reaches its promote. The fleet is asked here in one
// statement that returns one row per primary, and nothing else.
func (p *PostgresProtection) ClusterPrimaries(ctx context.Context, identities, names []string) ([]domain.ClusterPrimary, error) {
	primaries := []domain.ClusterPrimary{}
	if len(identities) == 0 && len(names) == 0 {
		return primaries, nil
	}
	ctx, cancel := context.WithTimeout(ctx, protectionTimeout)
	defer cancel()
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, clusterPrimariesSQL, identities, names)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var found domain.ClusterPrimary
			if err := rows.Scan(&found.NodeID, &found.Identity, &found.Name); err != nil {
				return err
			}
			primaries = append(primaries, found)
		}
		return rows.Err()
	})
	return primaries, err
}

// clusterPrimariesSQL walks each report's database readings and keeps the ones
// that say primary. The reports ride as jsonb, so databases may be absent
// entirely on a report from an agent that read none, which is what the coalesce
// is for: expanding a missing array is an error and not an empty answer.
const clusterPrimariesSQL = `
SELECT r.node_id,
       coalesce(d->'cluster'->>'systemIdentifier', ''),
       coalesce(d->>'name', '')
  FROM protection_reports r,
       jsonb_array_elements(coalesce(r.report->'databases', '[]'::jsonb)) AS d
 WHERE d->'cluster'->>'role' = 'primary'
   AND (d->'cluster'->>'systemIdentifier' = ANY($1) OR d->>'name' = ANY($2))`

// ClusterPrimaries over the reports this server holds in memory.
func (m *MemoryProtection) ClusterPrimaries(_ context.Context, identities, names []string) ([]domain.ClusterPrimary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	primaries := []domain.ClusterPrimary{}
	for node, stored := range m.latest {
		for _, database := range stored.Report.Databases {
			cluster := database.Cluster
			if cluster == nil || cluster.Role != domain.ProtectionRolePrimary {
				continue
			}
			if !slices.Contains(identities, cluster.SystemIdentifier) && !slices.Contains(names, database.Name) {
				continue
			}
			primaries = append(primaries, domain.ClusterPrimary{
				NodeID: node, Identity: cluster.SystemIdentifier, Name: database.Name,
			})
		}
	}
	sort.Slice(primaries, func(i, j int) bool { return primaries[i].NodeID < primaries[j].NodeID })
	return primaries, nil
}
