package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// drillSchema keeps every restore drill a host has reported.
//
// One row per drill, kept rather than replaced. The readiness engine reads the
// newest and the newest that worked, and an operator reading a group's history
// wants to see the one before this one: a table of latest-per-group would
// answer neither. A drill is a rare event -- one per group per month is what
// this product asks for -- so nothing here is pruned.
//
// The record rides as jsonb beside the handful of columns anything filters on.
// What a drill records is the agent's to grow, and a column per check would be
// a migration per question the agent learns to ask.
var drillSchema = `
CREATE TABLE IF NOT EXISTS dr_drills (
    id text PRIMARY KEY,
    group_id text NOT NULL,
    node_id text NOT NULL,
    drill text NOT NULL,
    tool text NOT NULL,
    status text NOT NULL,
    -- Whether this one counts as a drill that worked, decided once on the way
    -- in by the domain rather than re-derived by every reader: the restore
    -- succeeded, every check passed, and what it restored was removed.
    passed boolean NOT NULL,
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    received_at timestamptz NOT NULL,
    record jsonb NOT NULL
);
-- One group's drills, newest first, is how this is read on every readiness
-- evaluation and on every console page that shows a group.
CREATE INDEX IF NOT EXISTS dr_drills_by_group ON dr_drills (group_id, started_at DESC);
`

// drillTimeout cuts off any one drill statement, as the protection reads are
// cut off, so a slow read cannot hold a pool connection the state save needs.
const drillTimeout = 10 * time.Second

// drillsPerGroup bounds what one group's history returns. The readiness engine
// needs the newest and the newest that worked; a console page shows a handful.
// A group that somehow has thousands is not read whole on every evaluation.
const drillsPerGroup = 50

// PostgresDrills reads and writes restore drill records.
type PostgresDrills struct {
	pool *pgxpool.Pool
}

// Drills is the drill store of this database.
func (p *Postgres) Drills() *PostgresDrills { return &PostgresDrills{pool: p.pool} }

const drillColumns = `id, group_id, node_id, drill, tool, status, passed, started_at, finished_at, received_at, record`

// SaveDrill stores one drill. A drill is reported once when it starts and
// again when it ends, under the same id, so this replaces rather than appends:
// two rows for one drill would read as two drills, and a group that ran one
// would look like a group that ran two.
func (d *PostgresDrills) SaveDrill(ctx context.Context, record domain.DrillRecord) (domain.DrillRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, drillTimeout)
	defer cancel()
	body, err := json.Marshal(record)
	if err != nil {
		return domain.DrillRecord{}, fmt.Errorf("writing the drill record: %w", err)
	}
	_, err = d.pool.Exec(ctx, `
INSERT INTO dr_drills (`+drillColumns+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (id) DO UPDATE SET
    status = EXCLUDED.status, passed = EXCLUDED.passed,
    finished_at = EXCLUDED.finished_at, received_at = EXCLUDED.received_at,
    record = EXCLUDED.record`,
		record.ID, record.GroupID, record.NodeID, record.Drill, record.Tool,
		record.Status, record.Passed(), record.StartedAt, record.FinishedAt,
		record.ReceivedAt, body)
	if err != nil {
		return domain.DrillRecord{}, fmt.Errorf("saving the drill record: %w", err)
	}
	return record, nil
}

// GroupDrills is every group's drills in one read, newest first. The readiness
// job judges every group on a tick, and a read per group would be a read per
// group.
func (d *PostgresDrills) GroupDrills(ctx context.Context, groupIDs []string) (map[string][]domain.DrillRecord, error) {
	if len(groupIDs) == 0 {
		return map[string][]domain.DrillRecord{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, drillTimeout)
	defer cancel()
	rows, err := d.pool.Query(ctx, `
SELECT group_id, record FROM (
    SELECT group_id, record,
           row_number() OVER (PARTITION BY group_id ORDER BY started_at DESC) AS rank
    FROM dr_drills WHERE group_id = ANY($1)
) ranked WHERE rank <= $2
ORDER BY group_id, rank`, groupIDs, drillsPerGroup)
	if err != nil {
		return nil, fmt.Errorf("reading the drill records: %w", err)
	}
	defer rows.Close()
	byGroup := map[string][]domain.DrillRecord{}
	for rows.Next() {
		var groupID string
		var body []byte
		if err := rows.Scan(&groupID, &body); err != nil {
			return nil, fmt.Errorf("reading a drill record: %w", err)
		}
		var record domain.DrillRecord
		if err := json.Unmarshal(body, &record); err != nil {
			return nil, fmt.Errorf("reading the drill record of %s: %w", groupID, err)
		}
		byGroup[groupID] = append(byGroup[groupID], record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the drill records: %w", err)
	}
	return byGroup, nil
}

// Drills is one group's drills, newest first.
func (d *PostgresDrills) Drills(ctx context.Context, groupID string) ([]domain.DrillRecord, error) {
	byGroup, err := d.GroupDrills(ctx, []string{groupID})
	if err != nil {
		return nil, err
	}
	return byGroup[groupID], nil
}

// DrillsUpTo is every drill of one group that had started by a moment, newest
// first. It is not capped: a report of a period that left out the older drills
// would read as a period with fewer drills in it.
func (d *PostgresDrills) DrillsUpTo(ctx context.Context, groupID string, before time.Time) ([]domain.DrillRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, drillTimeout)
	defer cancel()
	rows, err := d.pool.Query(ctx, `
SELECT record FROM dr_drills WHERE group_id = $1 AND started_at < $2
ORDER BY started_at DESC, id`, groupID, before)
	if err != nil {
		return nil, fmt.Errorf("reading the drill records: %w", err)
	}
	defer rows.Close()
	records := []domain.DrillRecord{}
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("reading a drill record: %w", err)
		}
		var record domain.DrillRecord
		if err := json.Unmarshal(body, &record); err != nil {
			return nil, fmt.Errorf("reading a drill record of %s: %w", groupID, err)
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// Drill is one drill by id, for the route that reads one back.
func (d *PostgresDrills) Drill(ctx context.Context, id string) (domain.DrillRecord, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, drillTimeout)
	defer cancel()
	var body []byte
	err := d.pool.QueryRow(ctx, `SELECT record FROM dr_drills WHERE id = $1`, id).Scan(&body)
	if err == pgx.ErrNoRows {
		return domain.DrillRecord{}, false, nil
	}
	if err != nil {
		return domain.DrillRecord{}, false, fmt.Errorf("reading the drill record: %w", err)
	}
	var record domain.DrillRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return domain.DrillRecord{}, false, fmt.Errorf("reading the drill record: %w", err)
	}
	return record, true, nil
}

// MemoryDrills is the drill store of a server with no database. It answers the
// same questions, so the console and the tests behave the same either way; a
// server restarted loses its drill history, which is why a production server
// runs on a database.
type MemoryDrills struct {
	mu      sync.RWMutex
	records map[string]domain.DrillRecord
}

// NewMemoryDrills is an empty drill store.
func NewMemoryDrills() *MemoryDrills {
	return &MemoryDrills{records: map[string]domain.DrillRecord{}}
}

func (m *MemoryDrills) SaveDrill(_ context.Context, record domain.DrillRecord) (domain.DrillRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[record.ID] = record
	return record, nil
}

func (m *MemoryDrills) GroupDrills(_ context.Context, groupIDs []string) (map[string][]domain.DrillRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted := map[string]bool{}
	for _, id := range groupIDs {
		wanted[id] = true
	}
	byGroup := map[string][]domain.DrillRecord{}
	for _, record := range m.records {
		if wanted[record.GroupID] {
			byGroup[record.GroupID] = append(byGroup[record.GroupID], record)
		}
	}
	for id := range byGroup {
		records := byGroup[id]
		sort.Slice(records, func(a, b int) bool {
			return records[a].StartedAt.After(records[b].StartedAt)
		})
		if len(records) > drillsPerGroup {
			records = records[:drillsPerGroup]
		}
		byGroup[id] = records
	}
	return byGroup, nil
}

func (m *MemoryDrills) Drills(ctx context.Context, groupID string) ([]domain.DrillRecord, error) {
	byGroup, err := m.GroupDrills(ctx, []string{groupID})
	if err != nil {
		return nil, err
	}
	return byGroup[groupID], nil
}

func (m *MemoryDrills) DrillsUpTo(_ context.Context, groupID string, before time.Time) ([]domain.DrillRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	records := []domain.DrillRecord{}
	for _, record := range m.records {
		if record.GroupID == groupID && record.StartedAt.Before(before) {
			records = append(records, record)
		}
	}
	sort.Slice(records, func(a, b int) bool { return records[a].StartedAt.After(records[b].StartedAt) })
	return records, nil
}

func (m *MemoryDrills) Drill(_ context.Context, id string) (domain.DrillRecord, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	record, found := m.records[id]
	return record, found, nil
}
