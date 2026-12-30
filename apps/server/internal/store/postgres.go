package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/textclean"
)

const migrationTable = `
CREATE TABLE IF NOT EXISTS kloudview_schema_migrations (
    version integer PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);`

// postgresEnsure runs on every start, outside the version ledger. A migration
// is identified by its position in the list, so a database that recorded a
// version under one ordering skips whatever that number means under the next,
// and a column it never received is never added. Statements here are
// idempotent and cheap, and they repair exactly that drift.
const postgresEnsure = `
ALTER TABLE metric_samples ADD COLUMN IF NOT EXISTS values jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE metric_rollup ADD COLUMN IF NOT EXISTS values_max jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE metric_samples ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
ALTER TABLE metric_rollup ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
`

var postgresMigrations = []string{`
CREATE TABLE IF NOT EXISTS kloudview_documents (
    kind text PRIMARY KEY,
    payload jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS metric_samples (
    resource_id text NOT NULL,
    sampled_at timestamptz NOT NULL,
    cpu double precision NOT NULL,
    memory double precision NOT NULL,
    disk double precision NOT NULL,
    network_rx numeric(20,0) NOT NULL,
    network_tx numeric(20,0) NOT NULL,
    -- Every reading that is not one of the five above. A host has as many
    -- filesystems as it has, so there is no column count that would cover
    -- them; a document keeps the schema from growing a column per signal.
    values jsonb NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (resource_id, sampled_at)
);
CREATE INDEX IF NOT EXISTS metric_samples_sampled_at_brin ON metric_samples USING brin (sampled_at);
`, `
CREATE TABLE IF NOT EXISTS metric_rollup (
    resource_id text NOT NULL,
    bucket_start timestamptz NOT NULL,
    bucket_seconds integer NOT NULL,
    cpu double precision NOT NULL,
    memory double precision NOT NULL,
    disk double precision NOT NULL,
    cpu_max double precision NOT NULL,
    memory_max double precision NOT NULL,
    disk_max double precision NOT NULL,
    network_rx numeric(20,0) NOT NULL,
    network_tx numeric(20,0) NOT NULL,
    -- The peak each named reading reached in the bucket. A rollup exists to
    -- answer "how bad did it get", and an average of an OOM count answers
    -- nothing.
    values_max jsonb NOT NULL DEFAULT '{}'::jsonb,
    samples integer NOT NULL,
    PRIMARY KEY (resource_id, bucket_seconds, bucket_start)
);
CREATE INDEX IF NOT EXISTS metric_rollup_bucket_brin ON metric_rollup USING brin (bucket_start);
`, `
CREATE TABLE IF NOT EXISTS resources (
    id text PRIMARY KEY,
    payload jsonb NOT NULL,
    terminated_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS resources_terminated_at ON resources (terminated_at);
`, `
-- Inventories hold each agent's whole host report, which grows with the number
-- of processes a node runs; the state document is rewritten on every save.
CREATE TABLE IF NOT EXISTS agent_inventories (
    agent_id text PRIMARY KEY,
    payload jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
`, `
ALTER TABLE metric_samples ADD COLUMN IF NOT EXISTS values jsonb NOT NULL DEFAULT '{}'::jsonb;
`, `
ALTER TABLE metric_rollup ADD COLUMN IF NOT EXISTS values_max jsonb NOT NULL DEFAULT '{}'::jsonb;
`, `
-- The resource kind a row was written for, so its retention follows the kind
-- after the resource itself is gone. '' on rows written before kinds were
-- recorded; those take the kind from the resource while it still exists.
ALTER TABLE metric_samples ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
ALTER TABLE metric_rollup ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
`, `
-- The audit log. Rows are only ever inserted; the server deletes them only
-- when they pass the retention window, or for machine rows, the machine cap.
CREATE TABLE IF NOT EXISTS audit_events (
    seq bigserial PRIMARY KEY,
    id text NOT NULL,
    at timestamptz NOT NULL,
    actor text NOT NULL,
    -- An agent or an unauthenticated caller rather than a person.
    machine boolean NOT NULL,
    action text NOT NULL,
    target text NOT NULL,
    result text NOT NULL,
    source_ip text NOT NULL,
    -- From metadata, which also keeps them: what a reader is authorized by.
    resource_id text NOT NULL,
    scope text NOT NULL,
    metadata jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_events_at ON audit_events (at DESC, seq DESC);
CREATE INDEX IF NOT EXISTS audit_events_people_at ON audit_events (at DESC, seq DESC) WHERE NOT machine;
CREATE INDEX IF NOT EXISTS audit_events_actor_at ON audit_events (actor, at DESC, seq DESC);
CREATE INDEX IF NOT EXISTS audit_events_action_at ON audit_events (lower(action), at DESC, seq DESC);
CREATE INDEX IF NOT EXISTS audit_events_machine_seq ON audit_events (seq) WHERE machine;
`, `
-- No statement changes an audit row or empties the table. A delete passes only
-- in a transaction that set kloudview.audit_prune, which the server's two
-- prunes do. Anyone connected as the server's role can set it too.
CREATE OR REPLACE FUNCTION audit_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND current_setting('kloudview.audit_prune', true) = 'on' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'audit_events is append-only: % refused', TG_OP;
END $$;
DROP TRIGGER IF EXISTS audit_events_no_update ON audit_events;
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION audit_events_append_only();
DROP TRIGGER IF EXISTS audit_events_prune_only ON audit_events;
CREATE TRIGGER audit_events_prune_only BEFORE DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION audit_events_append_only();
DROP TRIGGER IF EXISTS audit_events_no_truncate ON audit_events;
CREATE TRIGGER audit_events_no_truncate BEFORE TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION audit_events_append_only();
`, `
-- Reads an audit event's time from a state document, or NULL when it is
-- missing or not a time. A bad value must not fail the move, and with it the
-- server's start.
CREATE OR REPLACE FUNCTION kloudview_audit_time(value text) RETURNS timestamptz
LANGUAGE plpgsql STABLE AS $$
BEGIN
    RETURN value::timestamptz;
EXCEPTION WHEN others THEN
    RETURN NULL;
END $$;
`, `
-- A person's event by an anonymous caller is a refused sign-in that named an
-- account (domain.AuditEvent.RefusedSignIn), capped apart like machine rows.
CREATE INDEX IF NOT EXISTS audit_events_refused_seq ON audit_events (seq) WHERE NOT machine AND actor = 'anonymous';
`}

// auditFromStateDocument moves the audit events a state document still carries
// into the audit table and takes them out of the document, in one transaction,
// so a second run finds nothing to move. An event whose time is missing or
// unreadable is kept, stamped with the time of the move and marked
// timestampInvalid in its metadata: dropping it loses evidence, and the epoch
// would put it straight under the retention sweep. It runs on every start rather than
// once, because an older server started against the same database writes
// audit back into the document.
const auditFromStateDocument = `
WITH moved AS (
    INSERT INTO audit_events (id, at, actor, machine, action, target, result, source_ip, resource_id, scope, metadata)
    SELECT coalesce(e->>'id', ''), coalesce(kloudview_audit_time(e->>'timestamp'), now()), coalesce(e->>'actor', ''),
           -- Not domain.AuditEvent.ByPerson: a refused sign-in that named an
           -- account is a person's attempt and stays with people's events.
           coalesce(e->>'actor', '') = 'agent'
             OR (coalesce(e->>'actor', '') = 'anonymous' AND coalesce(e#>>'{metadata,attemptedUser}', '') = ''),
           coalesce(e->>'action', ''), coalesce(e->>'target', ''), coalesce(e->>'result', ''),
           coalesce(e->>'sourceIp', ''), coalesce(e#>>'{metadata,resourceId}', ''), coalesce(e#>>'{metadata,scope}', ''),
           CASE WHEN jsonb_typeof(e->'metadata') = 'object' THEN e->'metadata' ELSE '{}'::jsonb END
             || CASE WHEN kloudview_audit_time(e->>'timestamp') IS NULL
                     THEN jsonb_build_object('timestampInvalid', coalesce(e->>'timestamp', '(missing)'))
                     ELSE '{}'::jsonb END
    FROM kloudview_documents d, jsonb_array_elements(d.payload->'audit') WITH ORDINALITY AS a(e, n)
    WHERE d.kind = 'state' AND jsonb_typeof(d.payload->'audit') = 'array'
    ORDER BY 2, n
)
UPDATE kloudview_documents SET payload = payload - 'audit' WHERE kind = 'state' AND payload ? 'audit'`

type Postgres struct {
	pool *pgxpool.Pool
	// Retention per resource kind. Raw samples answer "what happened in the
	// last few days" and rollups answer "what has this looked like for
	// months".
	retention     RetentionPolicy
	rollupSeconds int
	// How far each kind's raw samples and rollups have been pruned, so the
	// next pass starts there. Only the maintenance loop touches it.
	prunedTo map[string]time.Time
	// Digests of the documents as last committed. The state document is
	// rewritten whole or not at all, and at a fleet's size that is megabytes of
	// write-ahead log every few seconds for a document that usually did not
	// change.
	stateDigest  [32]byte
	accessDigest [32]byte
	// logRetention is how long streamed log lines and their counts are kept.
	logRetention time.Duration
	// logReads holds a slot for each log read in progress.
	logReads chan struct{}
}

// rollupSweepChunk is how much of the raw window one sweep statement
// summarises. The sweep runs beside the saves, not inside one; a save that
// touches the same buckets waits only for the chunk holding them.
const rollupSweepChunk = 6 * time.Hour

// bucketStart floors an instant to the start of the rollup bucket holding it,
// counting from the epoch so it matches date_bin's origin.
func bucketStart(at time.Time, seconds int) time.Time {
	if seconds <= 0 {
		return at
	}
	step := int64(seconds)
	return time.Unix((at.Unix()/step)*step, 0).UTC()
}

// WithRetention sets the default raw and rollup windows in days and the
// rollup bucket size in seconds.
func (p *Postgres) WithRetention(rawDays, rollupDays, bucketSeconds int) *Postgres {
	if rawDays > 0 {
		p.retention.Default.RawDays = rawDays
	}
	if rollupDays > 0 {
		p.retention.Default.RollupDays = rollupDays
	}
	if bucketSeconds > 0 {
		p.rollupSeconds = bucketSeconds
	}
	return p
}

// WithKindRetention gives kinds their own retention; the rest keep the
// default.
func (p *Postgres) WithKindRetention(byKind map[string]MetricRetention) *Postgres {
	p.retention.ByKind = byKind
	return p
}

// MetricRange returns samples for one resource between from and to, reading raw
// samples when the window is inside the raw retention of the resource's kind
// and rollups otherwise. A kind that is never rolled up always reads raw.
func (p *Postgres) MetricRange(ctx context.Context, resourceID string, from, to time.Time) ([]domain.MetricSample, error) {
	var kind string
	if err := p.pool.QueryRow(ctx, `SELECT coalesce(
    nullif((SELECT kind FROM metric_samples WHERE resource_id = $1 ORDER BY sampled_at DESC LIMIT 1), ''),
    (SELECT payload->>'type' FROM resources WHERE id = $1), '')`, resourceID).Scan(&kind); err != nil {
		return nil, err
	}
	retention := p.retention.For(kind)
	rawStart := time.Now().UTC().AddDate(0, 0, -retention.RawDays)
	query := `SELECT sampled_at, cpu, memory, disk, network_rx, network_tx, values FROM metric_samples
              WHERE resource_id = $1 AND sampled_at BETWEEN $2 AND $3 ORDER BY sampled_at`
	if from.Before(rawStart) && retention.RollupDays > 0 {
		query = `SELECT bucket_start, cpu_max, memory_max, disk_max, network_rx, network_tx, values_max FROM metric_rollup
                 WHERE resource_id = $1 AND bucket_start BETWEEN $2 AND $3 ORDER BY bucket_start`
	}
	rows, err := p.pool.Query(ctx, query, resourceID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.MetricSample{}
	for rows.Next() {
		sample := domain.MetricSample{ResourceID: resourceID}
		if err := rows.Scan(&sample.Timestamp, &sample.CPU, &sample.Memory, &sample.Disk, &sample.NetworkRx, &sample.NetworkTx, &sample.Values); err != nil {
			return nil, err
		}
		if len(sample.Values) == 0 {
			sample.Values = nil
		}
		items = append(items, sample)
	}
	return items, rows.Err()
}

func OpenPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	config.MaxConns = 10
	config.MinConns = 1
	config.MaxConnLifetime = time.Hour
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if err := migratePostgres(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	// Retention defaults: raw covers incident investigation at
	// full fidelity, rollups carry the year at a minute with peaks preserved.
	return &Postgres{pool: pool, retention: RetentionPolicy{Default: MetricRetention{RawDays: 30, RollupDays: 400}}, rollupSeconds: 60, prunedTo: map[string]time.Time{}, logRetention: DefaultLogRetentionDays * 24 * time.Hour, logReads: make(chan struct{}, logReadSlots)}, nil
}

func migratePostgres(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1263292749)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, migrationTable); err != nil {
		return err
	}
	var current int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) FROM kloudview_schema_migrations`).Scan(&current); err != nil {
		return err
	}
	for index, migration := range postgresMigrations {
		version := index + 1
		if version <= current {
			continue
		}
		if _, err := tx.Exec(ctx, migration); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO kloudview_schema_migrations (version) VALUES ($1)`, version); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, postgresEnsure); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, auditFromStateDocument); err != nil {
		return fmt.Errorf("moving audit events out of the state document: %w", err)
	}
	// New tables are created here rather than numbered: branches developed
	// side by side each append a migration, and two that take the same number
	// would leave one of them never applied.
	if _, err := tx.Exec(ctx, logHistorySchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, judgementSheetSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, protectionSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, readinessSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, drSheetSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, runbookRunSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, drillSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, disasterDeclarationSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, actuatorDeclarationSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, powerFenceAttemptSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) Close() {
	p.pool.Close()
}

func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// loadResources reads the resource table. A document written before resources
// moved out still carries them, so those are kept and written to the table on
// the next save rather than lost.
func (p *Postgres) loadResources(ctx context.Context, memory *Memory) error {
	rows, err := p.pool.Query(ctx, `SELECT payload FROM resources`)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []domain.Resource{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return err
		}
		var resource domain.Resource
		if err := json.Unmarshal(payload, &resource); err != nil {
			return err
		}
		items = append(items, resource)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(items) == 0 && len(memory.ListResources()) > 0 {
		// Resources carried inline in the state document rather than the table.
		// Marked for writing, or the first save drops what the table has not
		// seen.
		memory.markAllResourcesDirty()
		return nil
	}
	memory.ReplaceResources(items)
	return nil
}

// loadInventories reads the agent reports, carrying across any the state
// document still holds inline.
func (p *Postgres) loadInventories(ctx context.Context, memory *Memory) error {
	rows, err := p.pool.Query(ctx, `SELECT payload FROM agent_inventories`)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []domain.AgentInventory{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return err
		}
		var inventory domain.AgentInventory
		if err := json.Unmarshal(payload, &inventory); err != nil {
			return err
		}
		items = append(items, inventory)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(items) == 0 && len(memory.Inventories()) > 0 {
		memory.markAllInventoriesDirty()
		return nil
	}
	memory.ReplaceInventories(items)
	return nil
}

// loadStep logs how long one step of Load took, so a slow start can be traced
// to the step that grew: production went from 18s to 28s with nothing saying
// where.
func loadStep(step string, started time.Time, attrs ...any) {
	slog.Info("startup load step", append([]any{"step", step, "duration", time.Since(started).Round(time.Millisecond)}, attrs...)...)
}

func (p *Postgres) Load(ctx context.Context) (*Memory, []byte, error) {
	started := time.Now()
	var stateData []byte
	err := p.pool.QueryRow(ctx, `SELECT payload FROM kloudview_documents WHERE kind = 'state'`).Scan(&stateData)
	if errors.Is(err, pgx.ErrNoRows) {
		return NewMemory(), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	loadStep("state document read", started, "bytes", len(stateData))
	started = time.Now()
	memory, err := RestoreState(stateData)
	if err != nil {
		return nil, nil, err
	}
	loadStep("state document decoded", started)
	started = time.Now()
	if err := p.loadResources(ctx, memory); err != nil {
		return nil, nil, err
	}
	loadStep("resources", started)
	started = time.Now()
	if err := p.loadInventories(ctx, memory); err != nil {
		return nil, nil, err
	}
	loadStep("inventories", started)
	started = time.Now()
	// Each resource's newest sample before serving: a VM's network counter
	// and every rate and "increased" rule build on the previous sample, and
	// without it a counter would start again from 0. The rest of the day is
	// read by LoadRecentMetrics once the server is serving.
	latest, err := p.latestMetrics(ctx, memory.resourceIDs())
	if err != nil {
		return nil, nil, err
	}
	loadStep("latest metrics", started, "resources", len(latest))
	memory.mu.Lock()
	memory.metrics = latest
	memory.recentMetricsLoading = true
	memory.mu.Unlock()
	var accessData []byte
	err = p.pool.QueryRow(ctx, `SELECT payload FROM kloudview_documents WHERE kind = 'access'`).Scan(&accessData)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, err
	}
	return memory, accessData, nil
}

// LoadRecentMetrics reads the last day of samples back into a store Load
// returned, merging them under the samples that arrived since. It is the slow
// part of a restart, two scans of the raw table, so it runs while the server
// serves. It returns how many resources it read samples for.
func (p *Postgres) LoadRecentMetrics(ctx context.Context, memory *Memory) (int, error) {
	if !memory.RecentMetricsLoading() {
		return 0, nil
	}
	loaded, err := p.recentMetrics(ctx, memory.resourceIDs())
	if err != nil {
		return 0, err
	}
	memory.mergeRecentMetrics(loaded)
	return len(loaded), nil
}

// RecentMetrics is one resource's last day as LoadRecentMetrics reads it,
// for answering from the database while that load runs.
func (p *Postgres) RecentMetrics(ctx context.Context, resourceID string) ([]domain.MetricSample, error) {
	loaded, err := p.recentMetrics(ctx, []string{resourceID})
	return loaded[resourceID], err
}

// latestMetrics is each resource's newest sample of the last day.
func (p *Postgres) latestMetrics(ctx context.Context, ids []string) (map[string][]domain.MetricSample, error) {
	return p.queryMetrics(ctx, `
SELECT s.resource_id, s.sampled_at, s.cpu, s.memory, s.disk, s.network_rx, s.network_tx, s.values
FROM unnest($1::text[]) AS r(id)
CROSS JOIN LATERAL (
    SELECT * FROM metric_samples
    WHERE resource_id = r.id AND sampled_at >= now() - interval '24 hours'
    ORDER BY sampled_at DESC
    LIMIT 1
) s`, ids)
}

// recentMetrics is the last day of the resources' samples: the last hour
// raw and the 23 before it in 5-minute buckets.
func (p *Postgres) recentMetrics(ctx context.Context, ids []string) (map[string][]domain.MetricSample, error) {
	return p.queryMetrics(ctx, `
WITH binned AS (
    SELECT resource_id,
           date_bin(interval '5 minutes', sampled_at, timestamptz '1970-01-01') AS sampled_at,
           avg(cpu) AS cpu, avg(memory) AS memory, avg(disk) AS disk,
           max(network_rx) AS network_rx, max(network_tx) AS network_tx
    FROM metric_samples
    WHERE sampled_at >= now() - interval '24 hours'
      AND resource_id = ANY($1)
      AND sampled_at < now() - interval '1 hour'
    GROUP BY resource_id, 2
), binned_peaks AS (
    -- The peak each named reading reached in the bucket, the same summary the
    -- rollup keeps: an average of an OOM count answers nothing.
    SELECT resource_id, sampled_at, jsonb_object_agg(key, peak) AS values
    FROM (
        SELECT s.resource_id,
               date_bin(interval '5 minutes', s.sampled_at, timestamptz '1970-01-01') AS sampled_at,
               e.key AS key,
               max((e.value)::numeric) AS peak
        FROM metric_samples s, LATERAL jsonb_each(s.values) AS e
        WHERE s.sampled_at >= now() - interval '24 hours'
          AND s.resource_id = ANY($1)
          AND s.sampled_at < now() - interval '1 hour'
        GROUP BY 1, 2, 3
    ) per_key
    GROUP BY resource_id, sampled_at
), retained AS (
    SELECT resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values
    FROM metric_samples
    WHERE sampled_at >= now() - interval '1 hour'
      AND resource_id = ANY($1)
    UNION ALL
    SELECT b.resource_id, b.sampled_at, b.cpu, b.memory, b.disk, b.network_rx, b.network_tx,
           coalesce(p.values, '{}'::jsonb)
    FROM binned b
    LEFT JOIN binned_peaks p ON p.resource_id = b.resource_id AND p.sampled_at = b.sampled_at
)
SELECT resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values
FROM retained
ORDER BY resource_id, sampled_at`, ids)
}

func (p *Postgres) queryMetrics(ctx context.Context, query string, ids []string) (map[string][]domain.MetricSample, error) {
	rows, err := p.pool.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	metrics := map[string][]domain.MetricSample{}
	for rows.Next() {
		var sample domain.MetricSample
		if err := rows.Scan(&sample.ResourceID, &sample.Timestamp, &sample.CPU, &sample.Memory, &sample.Disk, &sample.NetworkRx, &sample.NetworkTx, &sample.Values); err != nil {
			return nil, err
		}
		if len(sample.Values) == 0 {
			sample.Values = nil
		}
		metrics[sample.ResourceID] = append(metrics[sample.ResourceID], sample)
	}
	return metrics, rows.Err()
}

func (p *Postgres) Save(ctx context.Context, memory *Memory, accessData []byte) error {
	stateData, err := memory.MarshalStateWithout(false, false, false)
	if err != nil {
		return err
	}
	batch := memory.pendingMetricBatch()
	metrics := batch.samples
	kinds := memory.resourceKinds(metrics)
	changedResources, removedResources := memory.PendingResourceChanges()
	changedInventories := memory.PendingInventories()
	stateDigest := sha256.Sum256(stateData)
	accessDigest := sha256.Sum256(accessData)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if stateDigest != p.stateDigest {
		if _, err := tx.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload, updated_at) VALUES ('state', $1, now()) ON CONFLICT (kind) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`, stateData); err != nil {
			return err
		}
	}
	if len(accessData) > 0 && accessDigest != p.accessDigest {
		if _, err := tx.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload, updated_at) VALUES ('access', $1, now()) ON CONFLICT (kind) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`, accessData); err != nil {
			return err
		}
	}
	// Resources are written by what changed, not by rewriting the whole set:
	// a fleet reporting every process makes that difference the whole cost.
	for _, resource := range changedResources {
		payload, err := json.Marshal(resource)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO resources (id, payload, terminated_at, updated_at) VALUES ($1, $2, $3, now()) ON CONFLICT (id) DO UPDATE SET payload = excluded.payload, terminated_at = excluded.terminated_at, updated_at = excluded.updated_at`,
			textclean.Text(resource.ID), textclean.JSON(payload), resource.TerminatedAt); err != nil {
			return err
		}
	}
	if len(removedResources) > 0 {
		removed := make([]string, len(removedResources))
		for i, id := range removedResources {
			removed[i] = textclean.Text(id)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM resources WHERE id = ANY($1)`, removed); err != nil {
			return err
		}
	}
	for _, inventory := range changedInventories {
		payload, err := json.Marshal(inventory)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agent_inventories (agent_id, payload, observed_at, updated_at) VALUES ($1, $2, $3, now()) ON CONFLICT (agent_id) DO UPDATE SET payload = excluded.payload, observed_at = excluded.observed_at, updated_at = excluded.updated_at`,
			textclean.Text(inventory.AgentID), textclean.JSON(payload), inventory.ObservedAt); err != nil {
			return err
		}
	}
	if len(metrics) > 0 {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE metric_samples_stage (LIKE metric_samples INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
			return err
		}
		values := make([][]any, 0, len(metrics))
		for _, sample := range latestPerKey(metrics) {
			named := sample.Values
			if named == nil {
				named = map[string]float64{}
			}
			values = append(values, []any{textclean.Text(sample.ResourceID), sample.Timestamp, sample.CPU, sample.Memory, sample.Disk, sample.NetworkRx, sample.NetworkTx, named, textclean.Text(kinds[sample.ResourceID])})
		}
		columns := []string{"resource_id", "sampled_at", "cpu", "memory", "disk", "network_rx", "network_tx", "values", "kind"}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"metric_samples_stage"}, columns, pgx.CopyFromRows(values)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO metric_samples SELECT * FROM metric_samples_stage ON CONFLICT (resource_id, sampled_at) DO UPDATE SET cpu = excluded.cpu, memory = excluded.memory, disk = excluded.disk, network_rx = excluded.network_rx, network_tx = excluded.network_tx, values = excluded.values, kind = excluded.kind`); err != nil {
			return err
		}
	}
	// Summarise the buckets the new samples landed in.
	// Rollups are what makes a year of history affordable: a five-minute bucket
	// is roughly a fortieth of the rows it replaces. Only those buckets: every
	// sample older than them was summarised on the save that carried it, and
	// re-reading the whole retained window costs the same whether one sample
	// arrived or a million. Repairing the rest is SweepRollups' job.
	if len(metrics) > 0 {
		rollupFrom := metrics[0].Timestamp
		for _, sample := range metrics[1:] {
			if sample.Timestamp.Before(rollupFrom) {
				rollupFrom = sample.Timestamp
			}
		}
		// Down to the start of the bucket that holds it. date_bin counts from
		// the epoch, so the bound has to land on the same boundaries: an
		// instant part-way into a bucket selects part of it, and the upsert
		// would replace a complete row with an average and a peak taken from
		// the remainder.
		rollupFrom = bucketStart(rollupFrom, p.rollupSeconds)
		if _, err := tx.Exec(ctx, customPlan); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, rollupSQL, p.rollupSeconds, p.retention.unrolled(), rollupFrom, rollupOpenEnd); err != nil {
			return err
		}
	}
	// Retention is not applied here: deleting a day's worth of a busy kind
	// would hold the save as long as the sweep once did. PruneMetrics does it
	// beside the saves.
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	p.stateDigest, p.accessDigest = stateDigest, accessDigest
	memory.acknowledgeMetricBatch(batch)
	memory.acknowledgeResourceChanges(changedResources, removedResources)
	memory.acknowledgeInventories(changedInventories)
	return nil
}

// customPlan makes the rest of a transaction plan each statement for its own
// arguments. pgx prepares a statement once per connection, and after five
// runs postgres may keep one generic plan for it, made without the time range.
// The sweep runs the rollup over wide ranges on a connection a save later
// uses; their costs make the generic plan look cheap, and the save then walks
// the whole primary key for its last few minutes until the connection closes.
const customPlan = `SET LOCAL plan_cache_mode = force_custom_plan`

// rangedExec runs one time-ranged maintenance statement, planned for its range.
func (p *Postgres) rangedExec(ctx context.Context, statement string, args ...any) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, customPlan); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, statement, args...)
		return err
	})
}

// rollupOpenEnd is the upper bound of a rollup that runs to whatever has
// arrived, a sample stamped slightly ahead by its host's clock included.
var rollupOpenEnd = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// sampleKind is a raw sample's kind: the one it was written with, or for a
// row written before kinds were recorded, its resource's while that exists.
// Once the resource is gone, an ID the server derived from an inventory or a
// metrics report still names the kind it was made for ("process-<node>-<pid>"
// and so on); nodes and hypervisors share one prefix and take the default.
const sampleKind = `coalesce(nullif(s.kind, ''), (SELECT r.payload->>'type' FROM resources r WHERE r.id = s.resource_id),
  CASE WHEN starts_with(s.resource_id, 'process-') THEN 'process'
       WHEN starts_with(s.resource_id, 'vm-') THEN 'vm'
       WHEN starts_with(s.resource_id, 'container-') THEN 'container' END, '')`

// rollupSQL summarises raw samples from $3 up to $4 into buckets of $1
// seconds, leaving out the kinds in $2, which are never rolled up. Both
// bounds are bucket boundaries. Each rollup row records its kind.
//
// The samples are read once: each bucket keeps its samples' value documents
// and takes the peak of every named reading from them, so a key present in
// only some samples still keeps its highest value. A bucket whose summary
// has not changed is left as it is; rewriting it anyway made the daily sweep
// write every rollup in the raw window, unchanged or not.
var rollupSQL = `
WITH kept AS (
  SELECT * FROM (
    SELECT s.resource_id, s.sampled_at, s.cpu, s.memory, s.disk, s.network_rx, s.network_tx, s.values,
           ` + sampleKind + ` AS kind
    FROM metric_samples s
    WHERE s.sampled_at >= $3 AND s.sampled_at < $4
  ) src
  WHERE NOT (kind = ANY($2::text[]))
), buckets AS (
  SELECT resource_id,
         date_bin(make_interval(secs => $1), sampled_at, timestamptz '1970-01-01') AS bucket,
         max(kind) AS kind,
         avg(cpu) AS cpu, avg(memory) AS memory, avg(disk) AS disk,
         max(cpu) AS cpu_max, max(memory) AS memory_max, max(disk) AS disk_max,
         max(network_rx) AS network_rx, max(network_tx) AS network_tx,
         count(*) AS samples, array_agg(values) AS documents
  FROM kept
  GROUP BY resource_id, 2
)
INSERT INTO metric_rollup (resource_id, bucket_start, bucket_seconds, kind, cpu, memory, disk,
                           cpu_max, memory_max, disk_max, network_rx, network_tx, values_max, samples)
SELECT b.resource_id, b.bucket, $1, b.kind,
       b.cpu, b.memory, b.disk,
       b.cpu_max, b.memory_max, b.disk_max,
       b.network_rx, b.network_tx,
       coalesce((SELECT jsonb_object_agg(per_key.key, per_key.peak)
                 FROM (SELECT e.key, max((e.value)::numeric) AS peak
                       FROM unnest(b.documents) AS d, jsonb_each(d) AS e
                       GROUP BY e.key) per_key), '{}'::jsonb),
       b.samples
FROM buckets b
ON CONFLICT (resource_id, bucket_seconds, bucket_start) DO UPDATE
SET kind = excluded.kind, cpu = excluded.cpu, memory = excluded.memory, disk = excluded.disk,
    cpu_max = excluded.cpu_max, memory_max = excluded.memory_max, disk_max = excluded.disk_max,
    network_rx = excluded.network_rx, network_tx = excluded.network_tx,
    values_max = excluded.values_max, samples = excluded.samples
WHERE (metric_rollup.kind, metric_rollup.cpu, metric_rollup.memory, metric_rollup.disk,
       metric_rollup.cpu_max, metric_rollup.memory_max, metric_rollup.disk_max,
       metric_rollup.network_rx, metric_rollup.network_tx, metric_rollup.values_max, metric_rollup.samples)
  IS DISTINCT FROM (excluded.kind, excluded.cpu, excluded.memory, excluded.disk,
       excluded.cpu_max, excluded.memory_max, excluded.disk_max,
       excluded.network_rx, excluded.network_tx, excluded.values_max, excluded.samples)`

// metricChunk is how much time one maintenance statement covers. The sweep
// and the pruning run beside the saves, not inside one; a save that touches
// the same rows waits only for the chunk holding them.
const metricChunk = 6 * time.Hour

// chunks calls run for each metricChunk-long window from from up to to,
// oldest first, each window starting on a bucket boundary. A window that
// fails is reported and the rest still run.
func (p *Postgres) chunks(ctx context.Context, from, to time.Time, run func(start, end time.Time) error) error {
	var firstErr error
	for start := bucketStart(from, p.rollupSeconds); start.Before(to) && ctx.Err() == nil; {
		end := bucketStart(start.Add(metricChunk), p.rollupSeconds)
		if !end.After(start) {
			end = start.Add(time.Duration(p.rollupSeconds) * time.Second)
		}
		if end.After(to) {
			end = to
		}
		if err := run(start, end); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("from %s: %w", start.Format(time.RFC3339), err)
		}
		start = end
	}
	if firstErr == nil {
		firstErr = ctx.Err()
	}
	return firstErr
}

// rollupSweepDocument records the bucket size of the last full sweep.
const rollupSweepDocument = "rollup_sweep"

// SweepRollups summarises recent samples again, which repairs buckets a save
// did not reach. Every save rolls up its own samples in the same transaction,
// and a sample older than domain.MetricSampleMaxAge is refused, so only that
// window can change after a save. It ends two buckets before now: the newest
// buckets are the saves' to write, and a sweep reading them from an older
// snapshot would overwrite a save's fresher row.
//
// When the bucket size differs from the one the last full sweep recorded,
// every retained bucket was written at the old size, so the sweep covers the
// whole raw window once and records the new size. It runs in chunks, each its
// own statement, and never inside a save.
func (p *Postgres) SweepRollups(ctx context.Context) error {
	now := time.Now().UTC()
	bucket := time.Duration(p.rollupSeconds) * time.Second
	var swept *int
	if err := p.pool.QueryRow(ctx, `SELECT (SELECT (payload->>'bucketSeconds')::int FROM kloudview_documents WHERE kind = $1)`, rollupSweepDocument).Scan(&swept); err != nil {
		return fmt.Errorf("rollup sweep: reading the last full sweep: %w", err)
	}
	full := swept == nil || *swept != p.rollupSeconds
	from := now.Add(-domain.MetricSampleMaxAge - bucket)
	if full {
		raw, _ := p.retention.longest()
		from = now.AddDate(0, 0, -raw)
	}
	to := bucketStart(now, p.rollupSeconds).Add(-bucket)
	unrolled := p.retention.unrolled()
	err := p.chunks(ctx, from, to, func(start, end time.Time) error {
		return p.rangedExec(ctx, rollupSQL, p.rollupSeconds, unrolled, start, end)
	})
	if err != nil {
		return fmt.Errorf("rollup sweep %w", err)
	}
	if full {
		if _, err := p.pool.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload, updated_at) VALUES ($1, jsonb_build_object('bucketSeconds', $2::int), now())
ON CONFLICT (kind) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`, rollupSweepDocument, p.rollupSeconds); err != nil {
			return fmt.Errorf("rollup sweep: recording the bucket size: %w", err)
		}
	}
	return nil
}

// PruneMetrics deletes what each kind no longer keeps: raw samples past its
// raw days and rollups past its rollup days, all of them for a kind that is
// never rolled up. A row takes its kind as the rollup does, and a kind with no
// retention of its own takes the default. It works in time chunks from where
// the last pass stopped, so a pass after the first covers only the hour or so
// since. The first pass in a process starts at each table's oldest row, which
// bounds every kind in it: walking from the longest retention instead was
// thousands of statements over ranges that hold nothing.
func (p *Postgres) PruneMetrics(ctx context.Context) error {
	now := time.Now().UTC()
	_, longestRollup := p.retention.longest()
	floor := now.AddDate(0, 0, -max(longestRollup, p.retention.Default.RawDays)-1)
	listed := p.retention.Kinds()
	var firstErr error
	oldest := map[string]time.Time{}
	start := func(table, column string) (time.Time, error) {
		if at, ok := oldest[table]; ok {
			return at, nil
		}
		// An empty table starts at now: there is nothing behind it to delete.
		var at *time.Time
		if err := p.pool.QueryRow(ctx, fmt.Sprintf(`SELECT min(%s) FROM %s`, column, table)).Scan(&at); err != nil {
			return time.Time{}, err
		}
		from := now
		if at != nil {
			from = maxTime(floor, at.UTC())
		}
		oldest[table] = from
		return from, nil
	}
	prune := func(table, column, kindExpr, key string, cutoff time.Time, kindCond string, kindArg any) {
		from, ok := p.prunedTo[key]
		if !ok {
			var err error
			if from, err = start(table, column); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("pruning %s for %s: finding its oldest row: %w", table, key, err)
				}
				return
			}
		}
		if !cutoff.After(from) {
			// Nothing this old; the next pass starts at this cutoff, as it
			// would had there been rows to delete.
			p.prunedTo[key] = cutoff
			return
		}
		statement := fmt.Sprintf(`DELETE FROM %s s WHERE s.%s >= $1 AND s.%s < $2 AND %s`, table, column, column, strings.ReplaceAll(kindCond, "KIND", kindExpr))
		err := p.chunks(ctx, from, cutoff, func(start, end time.Time) error {
			return p.rangedExec(ctx, statement, start, end, kindArg)
		})
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("pruning %s for %s %w", table, key, err)
			}
			return
		}
		p.prunedTo[key] = cutoff
	}
	if p.prunedTo == nil {
		p.prunedTo = map[string]time.Time{}
	}
	for _, kind := range append(listed, "") {
		retention, cond, arg := p.retention.Default, `NOT (KIND = ANY($3::text[]))`, any(listed)
		if kind != "" {
			retention, cond, arg = p.retention.ByKind[kind], `KIND = $3`, any(kind)
		}
		name := kind
		if name == "" {
			name = "default"
		}
		prune("metric_samples", "sampled_at", sampleKind, "raw:"+name, now.AddDate(0, 0, -retention.RawDays), cond, arg)
		rollupCutoff := now.AddDate(0, 0, -retention.RollupDays)
		// A rollup row has the same kind and resource_id columns, so its kind
		// is read the same way.
		prune("metric_rollup", "bucket_start", sampleKind, "rollup:"+name, rollupCutoff, cond, arg)
	}
	return firstErr
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// latestPerKey keeps the last of the samples that share a resource and an
// instant. An agent resends a request whose response it lost, and one insert
// cannot set the same row twice: a duplicate in the batch would fail every
// save until the queue overflowed.
func latestPerKey(samples []domain.MetricSample) []domain.MetricSample {
	type key struct {
		resourceID string
		at         int64
	}
	last := make(map[key]int, len(samples))
	for index, sample := range samples {
		last[key{sample.ResourceID, sample.Timestamp.UnixMicro()}] = index
	}
	if len(last) == len(samples) {
		return samples
	}
	kept := make([]domain.MetricSample, 0, len(last))
	for index, sample := range samples {
		if last[key{sample.ResourceID, sample.Timestamp.UnixMicro()}] == index {
			kept = append(kept, sample)
		}
	}
	return kept
}
