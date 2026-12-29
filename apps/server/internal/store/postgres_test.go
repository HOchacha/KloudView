package store

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func TestPostgresRoundTrip(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}
	memory := NewMemory()
	memory.PutGroup(domain.Group{ID: "rack-01", Name: "Rack 01", Type: "rack"})
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node", Type: domain.ResourceNode})
	memory.AddMetric(domain.MetricSample{ResourceID: "node-01", Timestamp: time.Now().UTC().Truncate(time.Microsecond), CPU: 42, Memory: 64, Disk: 30, NetworkRx: 100, NetworkTx: 200})
	accessData := []byte(`{"roles":{},"scopes":{},"bindings":{}}`)
	if err := database.Save(ctx, memory, accessData); err != nil {
		t.Fatal(err)
	}
	restored, restoredAccess, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.ListGroups()) != 1 {
		t.Fatalf("groups = %d", len(restored.ListGroups()))
	}
	if restored.MetricSummary("node-01").CPUAvg != 42 {
		t.Fatalf("metrics not restored")
	}
	var expectedAccess, actualAccess any
	if json.Unmarshal(accessData, &expectedAccess) != nil || json.Unmarshal(restoredAccess, &actualAccess) != nil || !reflect.DeepEqual(expectedAccess, actualAccess) {
		t.Fatalf("access state = %s", restoredAccess)
	}
}

// Resources are written by what changed rather than inside the state document,
// so the round trip and the incremental path both need proving against a real
// database.
func TestPostgresResourcesPersistIncrementally(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}

	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node", Type: domain.ResourceNode})
	memory.UpsertResource(domain.Resource{ID: "process-01", Name: "sh", Type: domain.ResourceProcess, AgentID: "agent-01"})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}

	// The document no longer carries them.
	var payload []byte
	if err := database.pool.QueryRow(ctx, `SELECT payload FROM kloudview_documents WHERE kind = 'state'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "process-01") {
		t.Fatal("the state document still carries resources")
	}

	restored, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.ListResources()) != 2 {
		t.Fatalf("restored %d resources, want 2", len(restored.ListResources()))
	}

	// A second save with one change writes one row and leaves the rest alone.
	terminated := time.Now().UTC()
	stopped, _ := restored.Resource("process-01")
	stopped.TerminatedAt = &terminated
	restored.UpsertResource(stopped)
	changed, removed := restored.PendingResourceChanges()
	if len(changed) != 1 || len(removed) != 0 {
		t.Fatalf("pending changes = %d changed, %d removed; want only the edited one", len(changed), len(removed))
	}
	if err := database.Save(ctx, restored, nil); err != nil {
		t.Fatal(err)
	}
	if changed, removed := restored.PendingResourceChanges(); len(changed) != 0 || len(removed) != 0 {
		t.Fatalf("changes still pending after a save: %d/%d", len(changed), len(removed))
	}

	// A deletion reaches the table.
	if err := restored.DeleteResource("process-01"); err != nil {
		t.Fatal(err)
	}
	if err := database.Save(ctx, restored, nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.pool.QueryRow(ctx, `SELECT count(*) FROM resources`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("resources table holds %d rows, want 1", count)
	}
}

// A state document may carry resources and inventories inline, from before they
// had their own tables. They have to be scheduled for writing, or the first save
// drops everything the tables have not seen.
func TestPostgresCarriesLegacyDocumentContentAcross(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}

	// A document in the old shape: resources and inventories inside it.
	legacy := NewMemory()
	legacy.UpsertResource(domain.Resource{ID: "node-01", Name: "node", Type: domain.ResourceNode})
	legacy.UpsertResource(domain.Resource{ID: "container-01", Name: "web", Type: domain.ResourceContainer, AgentID: "agent-01"})
	legacy.PutInventory(domain.AgentInventory{AgentID: "agent-01", NodeID: "node-01", ObservedAt: time.Now().UTC().Truncate(time.Microsecond), Data: map[string]any{"hostname": "node-01"}})
	document, err := legacy.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.pool.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload) VALUES ('state', $1)`, document); err != nil {
		t.Fatal(err)
	}

	loaded, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.ListResources()) != 2 || len(loaded.Inventories()) != 1 {
		t.Fatalf("legacy content not read: %d resources, %d inventories", len(loaded.ListResources()), len(loaded.Inventories()))
	}
	if err := database.Save(ctx, loaded, nil); err != nil {
		t.Fatal(err)
	}

	// The next start reads the tables, and nothing is lost.
	restarted, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.ListResources()) != 2 {
		t.Fatalf("resources lost across the split: %d", len(restarted.ListResources()))
	}
	if len(restarted.Inventories()) != 1 {
		t.Fatalf("inventories lost across the split: %d", len(restarted.Inventories()))
	}
	if _, ok := restarted.Resource("container-01"); !ok {
		t.Fatal("an agent-managed resource was dropped")
	}
}

// The rollup lower bound has to land on a bucket boundary. An instant part-way
// into a bucket selects part of its samples, and the upsert would replace a
// complete row with an average taken from the remainder.
func TestBucketStartFloorsToTheBucketHoldingTheInstant(t *testing.T) {
	at := time.Date(2026, 9, 28, 10, 7, 32, 500, time.UTC)
	if got := bucketStart(at, 60); !got.Equal(time.Date(2026, 9, 28, 10, 7, 0, 0, time.UTC)) {
		t.Errorf("60s bucket = %s", got)
	}
	if got := bucketStart(at, 300); !got.Equal(time.Date(2026, 9, 28, 10, 5, 0, 0, time.UTC)) {
		t.Errorf("300s bucket = %s", got)
	}
	// Already on a boundary: the bucket that holds it is its own.
	onBoundary := time.Date(2026, 9, 28, 10, 5, 0, 0, time.UTC)
	if got := bucketStart(onBoundary, 300); !got.Equal(onBoundary) {
		t.Errorf("boundary moved to %s", got)
	}
	if got := bucketStart(at, 0); !got.Equal(at) {
		t.Errorf("a bucket size of zero changed the instant to %s", got)
	}
}

func openTestPostgres(t *testing.T) (*Postgres, context.Context) {
	t.Helper()
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, metric_rollup, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}
	policy, err := ParseRetention(DefaultKindRetention, MetricRetention{RawDays: 30, RollupDays: 400})
	if err != nil {
		t.Fatal(err)
	}
	database.prunedTo = map[string]time.Time{}
	return database.WithRetention(30, 400, 60).WithKindRetention(policy.ByKind), ctx
}

func rollupCPU(t *testing.T, database *Postgres, ctx context.Context, resourceID string, at time.Time) (float64, bool) {
	t.Helper()
	var cpu float64
	err := database.pool.QueryRow(ctx, `SELECT cpu FROM metric_rollup WHERE resource_id = $1 AND bucket_start = $2`, resourceID, bucketStart(at, 60)).Scan(&cpu)
	if err != nil {
		return 0, false
	}
	return cpu, true
}

// A save summarises only the buckets its own samples landed in. Re-reading the
// whole raw window inside a save held the state document uncommitted for as
// long as that took, which on a large database was minutes.
func TestSaveSummarisesOnlyWhatItCarries(t *testing.T) {
	database, ctx := openTestPostgres(t)
	old := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values) VALUES ('node-old', $1, 10, 0, 0, 0, 0, '{}')`, old); err != nil {
		t.Fatal(err)
	}
	memory := NewMemory()
	now := time.Now().UTC().Truncate(time.Second)
	memory.AddMetric(domain.MetricSample{ResourceID: "node-new", Timestamp: now, CPU: 70})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	if cpu, ok := rollupCPU(t, database, ctx, "node-new", now); !ok || cpu != 70 {
		t.Fatalf("the saved sample's bucket = %v %v, want 70", cpu, ok)
	}
	if _, ok := rollupCPU(t, database, ctx, "node-old", old); ok {
		t.Fatal("a save summarised a bucket it carried no sample for")
	}
}

// The sweep covers the whole raw window, chunk by chunk, and repairs a bucket
// no save would revisit.
func TestSweepRollupsCoversTheRawWindow(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	samples := []struct {
		at  time.Time
		cpu float64
	}{
		{now.Add(-29 * 24 * time.Hour), 20},
		{now.Add(-3 * 24 * time.Hour), 30},
		// Two in one bucket, either side of nothing: averaged together.
		{bucketStart(now.Add(-7*time.Hour), 60).Add(5 * time.Second), 40},
		{bucketStart(now.Add(-7*time.Hour), 60).Add(25 * time.Second), 60},
		{bucketStart(now, 60).Add(-150 * time.Second), 90},
		// Past the raw window: retention, not the sweep, decides it.
		{now.Add(-31 * 24 * time.Hour), 99},
	}
	for _, sample := range samples {
		if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values) VALUES ('node-a', $1, $2, 0, 0, 0, 0, '{"load":1}')`, sample.at, sample.cpu); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		at  time.Time
		cpu float64
	}{{samples[0].at, 20}, {samples[1].at, 30}, {samples[2].at, 50}, {samples[4].at, 90}} {
		if cpu, ok := rollupCPU(t, database, ctx, "node-a", want.at); !ok || cpu != want.cpu {
			t.Errorf("bucket at %s = %v %v, want %v", want.at, cpu, ok, want.cpu)
		}
	}
	if _, ok := rollupCPU(t, database, ctx, "node-a", samples[5].at); ok {
		t.Error("the sweep summarised a sample past the raw window")
	}
	var rows int
	if err := database.pool.QueryRow(ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id = 'node-a'`).Scan(&rows); err != nil || rows != 4 {
		t.Fatalf("rollup rows = %d %v, want 4", rows, err)
	}
}

// The sweep after the first covers the window late samples can still land
// in, not the whole raw window, and a change of bucket size brings back one
// full sweep. It never touches the two newest buckets, which are the saves'.
func TestTheSweepCoversTheLateWindowUntilTheBucketSizeChanges(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	day := 24 * time.Hour
	old := now.Add(-3 * day)
	recent := now.Add(-2 * time.Hour)
	for _, at := range []time.Time{old, recent} {
		insertSample(t, database, ctx, "node-a", "node", at, 10)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{old, recent} {
		if _, ok := rollupCPU(t, database, ctx, "node-a", at); !ok {
			t.Fatalf("the first sweep left the bucket at %s unsummarised", at)
		}
	}

	// Both buckets go wrong; only the one late samples can reach is repaired.
	if _, err := database.pool.Exec(ctx, `UPDATE metric_rollup SET cpu = 999`); err != nil {
		t.Fatal(err)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if cpu, _ := rollupCPU(t, database, ctx, "node-a", recent); cpu != 10 {
		t.Errorf("the recent bucket after the second sweep = %v, want 10", cpu)
	}
	if cpu, _ := rollupCPU(t, database, ctx, "node-a", old); cpu != 999 {
		t.Errorf("the second sweep reached a bucket three days back: %v", cpu)
	}

	// A new bucket size: every retained bucket is summarised at it once.
	database.WithRetention(30, 400, 300)
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE bucket_seconds = 300`); n != 2 {
		t.Fatalf("buckets at the new size = %d, want both", n)
	}
	if _, err := database.pool.Exec(ctx, `UPDATE metric_rollup SET cpu = 999 WHERE bucket_seconds = 300`); err != nil {
		t.Fatal(err)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE bucket_seconds = 300 AND cpu = 999 AND bucket_start < $1`, now.Add(-2*day)); n != 1 {
		t.Errorf("the sweep after the full one went back past the late window: %d old buckets left as they were, want 1", n)
	}
}

// A save's rollup of the newest buckets stands: the sweep stops two buckets
// short of now, so it cannot overwrite them from an older snapshot.
func TestTheSweepLeavesTheNewestBucketsToTheSaves(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC()
	current := bucketStart(now, 60)
	for _, at := range []time.Time{current, current.Add(-time.Minute), current.Add(-2 * time.Minute)} {
		insertSample(t, database, ctx, "node-a", "node", at, 10)
		insertRollup(t, database, ctx, "node-a", "node", at)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if bucketStart(time.Now().UTC(), 60) != current {
		t.Skip("the minute turned during the sweep")
	}
	for at, want := range map[time.Time]float64{current: 1, current.Add(-time.Minute): 1, current.Add(-2 * time.Minute): 10} {
		if cpu, _ := rollupCPU(t, database, ctx, "node-a", at); cpu != want {
			t.Errorf("bucket %s after the sweep = %v, want %v", at.Format(time.TimeOnly), cpu, want)
		}
	}
}

func insertSample(t *testing.T, database *Postgres, ctx context.Context, id, kind string, at time.Time, cpu float64) {
	t.Helper()
	if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values, kind) VALUES ($1, $2, $3, 0, 0, 0, 0, '{}', $4)`, id, at, cpu, kind); err != nil {
		t.Fatal(err)
	}
}

func insertRollup(t *testing.T, database *Postgres, ctx context.Context, id, kind string, at time.Time) {
	t.Helper()
	if _, err := database.pool.Exec(ctx, `INSERT INTO metric_rollup (resource_id, bucket_start, bucket_seconds, kind, cpu, memory, disk, cpu_max, memory_max, disk_max, network_rx, network_tx, values_max, samples) VALUES ($1, $2, 60, $3, 1, 1, 1, 1, 1, 1, 0, 0, '{}', 1)`, id, bucketStart(at, 60), kind); err != nil {
		t.Fatal(err)
	}
}

func insertResource(t *testing.T, database *Postgres, ctx context.Context, id, kind string) {
	t.Helper()
	if _, err := database.pool.Exec(ctx, `INSERT INTO resources (id, payload) VALUES ($1, jsonb_build_object('id', $1::text, 'type', $2::text))`, id, kind); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, database *Postgres, ctx context.Context, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A save records each sample's kind, and a kind that is never rolled up gets
// no rollup rows.
func TestSaveRecordsKindsAndSkipsUnrolledKinds(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "vm-1", Name: "vm", Type: domain.ResourceVM})
	memory.UpsertResource(domain.Resource{ID: "proc-1", Name: "p", Type: domain.ResourceProcess})
	now := time.Now().UTC().Truncate(time.Second)
	memory.AddMetric(domain.MetricSample{ResourceID: "vm-1", Timestamp: now, CPU: 10})
	memory.AddMetric(domain.MetricSample{ResourceID: "proc-1", Timestamp: now, CPU: 20})
	memory.AddMetric(domain.MetricSample{ResourceID: "gone", Timestamp: now, CPU: 30})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[string]string{"vm-1": "vm", "proc-1": "process", "gone": ""} {
		if n := count(t, database, ctx, `SELECT count(*) FROM metric_samples WHERE resource_id = $1 AND kind = $2`, id, kind); n != 1 {
			t.Errorf("%s stored with kind %q: %d rows", id, kind, n)
		}
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id = 'vm-1' AND kind = 'vm'`); n != 1 {
		t.Errorf("vm rollup rows = %d, want 1 with its kind", n)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id = 'proc-1'`); n != 0 {
		t.Errorf("process rollup rows = %d, want none", n)
	}
}

// Each kind keeps what its own retention says. A row written before kinds
// were recorded takes its resource's kind while the resource exists, and the
// kind its ID was derived for once it does not, and the default when the ID
// names none; a deleted resource's rows keep the kind they were written with.
func TestPruneMetricsKeepsEachKindsOwnRetention(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	day := 24 * time.Hour
	insertResource(t, database, ctx, "proc-legacy", "process")
	raw := []struct {
		id, kind string
		age      time.Duration
		kept     bool
	}{
		{"proc-1", "process", 20 * day, false},
		{"proc-1", "process", 10 * day, true},
		{"vm-1", "vm", 35 * day, false},
		{"vm-1", "vm", 20 * day, true},
		{"node-1", "node", 20 * day, true},
		{"proc-legacy", "", 20 * day, false},
		{"gone-legacy", "", 35 * day, false},
		{"gone-legacy", "", 20 * day, true},
		{"process-node-a-42", "", 20 * day, false},
		{"process-node-a-42", "", 10 * day, true},
		{"vm-node-a-web", "", 35 * day, false},
		{"vm-node-a-web", "", 20 * day, true},
		{"node-gone", "", 35 * day, false},
		{"node-gone", "", 20 * day, true},
	}
	for _, row := range raw {
		insertSample(t, database, ctx, row.id, row.kind, now.Add(-row.age), 1)
	}
	rollups := []struct {
		id, kind string
		age      time.Duration
		kept     bool
	}{
		{"proc-1", "process", 2 * day, false},
		{"proc-legacy", "", 2 * day, false},
		{"vm-1", "vm", 100 * day, false},
		{"vm-1", "vm", 50 * day, true},
		{"node-1", "node", 300 * day, true},
		{"node-1", "node", 401 * day, false},
		{"gone-legacy", "", 300 * day, true},
		{"process-node-a-42", "", 2 * day, false},
		{"vm-node-a-web", "", 100 * day, false},
		{"vm-node-a-web", "", 50 * day, true},
		{"container-node-a-db", "", 100 * day, false},
		{"node-gone", "", 300 * day, true},
	}
	for _, row := range rollups {
		insertRollup(t, database, ctx, row.id, row.kind, now.Add(-row.age))
	}
	if err := database.PruneMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	for _, row := range raw {
		n := count(t, database, ctx, `SELECT count(*) FROM metric_samples WHERE resource_id = $1 AND sampled_at = $2`, row.id, now.Add(-row.age))
		if (n == 1) != row.kept {
			t.Errorf("raw %s %q %s old: kept = %v, want %v", row.id, row.kind, row.age, n == 1, row.kept)
		}
	}
	for _, row := range rollups {
		n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id = $1 AND bucket_start = $2`, row.id, bucketStart(now.Add(-row.age), 60))
		if (n == 1) != row.kept {
			t.Errorf("rollup %s %q %s old: kept = %v, want %v", row.id, row.kind, row.age, n == 1, row.kept)
		}
	}
	// A second pass starts where the first stopped and finds nothing more.
	if err := database.PruneMetrics(ctx); err != nil {
		t.Fatal(err)
	}
}

// The sweep does not roll up a kind that keeps no rollups, legacy rows of it
// included, and a process's history past the rollup boundary is read raw.
func TestUnrolledKindsAreNeitherSweptNorReadFromRollups(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	insertResource(t, database, ctx, "proc-legacy", "process")
	insertSample(t, database, ctx, "proc-1", "process", now.Add(-time.Hour), 5)
	insertSample(t, database, ctx, "proc-legacy", "", now.Add(-time.Hour), 6)
	insertSample(t, database, ctx, "vm-1", "vm", now.Add(-time.Hour), 7)
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id IN ('proc-1', 'proc-legacy')`); n != 0 {
		t.Fatalf("process rollup rows = %d, want none", n)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup WHERE resource_id = 'vm-1' AND kind = 'vm'`); n != 1 {
		t.Fatalf("vm rollup rows = %d, want 1", n)
	}
	// 40 days back is past every raw window, so a vm reads rollups and a
	// process, having none, reads what raw it has.
	items, err := database.MetricRange(ctx, "proc-1", now.Add(-40*24*time.Hour), now)
	if err != nil || len(items) != 1 || items[0].CPU != 5 {
		t.Fatalf("process history = %v %v, want its raw sample", items, err)
	}
	items, err = database.MetricRange(ctx, "vm-1", now.Add(-40*24*time.Hour), now)
	if err != nil || len(items) != 1 {
		t.Fatalf("vm history = %v %v, want its rollup", items, err)
	}
}

// One request path with a NUL in it must not stop every later save: jsonb
// refuses \u0000, and the state document is saved whole.
func TestAnAuditEventWithANulStillSaves(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	memory.AddAudit(domain.AuditEvent{ID: "nul", Timestamp: time.Now().UTC(), Actor: domain.AuditActorAnonymous, Action: "POST", Target: "/api/v1/\x00\xff", Result: "failed", Metadata: map[string]string{"status": "404"}})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatalf("save after a NUL path: %v", err)
	}
	restored, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if target := restored.Audit()[0].Target; target != "/api/v1/\uFFFD\uFFFD" {
		t.Fatalf("target saved as %q", target)
	}
}

// A restart reloads recent samples only for resources the store holds: a
// pruned process's rows wait in the table for retention, not in memory.
func TestLoadSkipsSamplesOfResourcesNoLongerHeld(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-kept", Name: "node", Type: domain.ResourceNode})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	for _, id := range []string{"node-kept", "process-pruned"} {
		if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values) VALUES ($1, $2, 10, 0, 0, 0, 0, '{}')`, id, at); err != nil {
			t.Fatal(err)
		}
	}
	restored, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	latest := restored.LatestMetrics()
	if _, ok := latest["node-kept"]; !ok {
		t.Fatal("the held node's samples were not reloaded")
	}
	if _, ok := latest["process-pruned"]; ok {
		t.Fatal("a pruned process's samples were reloaded")
	}
}

// statementLog records the SQL a pool sends.
type statementLog struct {
	mu         sync.Mutex
	statements []string
}

func (l *statementLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	l.mu.Lock()
	l.statements = append(l.statements, data.SQL)
	l.mu.Unlock()
	return ctx
}

func (l *statementLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (l *statementLog) count(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, statement := range l.statements {
		if strings.HasPrefix(strings.TrimSpace(statement), prefix) {
			n++
		}
	}
	return n
}

// tracedCopy is the same database reached through a pool that logs each
// statement, with an empty pruning memory, as a restarted server has.
func tracedCopy(t *testing.T, database *Postgres) (*Postgres, *statementLog) {
	t.Helper()
	log := &statementLog{}
	config := database.pool.Config()
	config.ConnConfig.Tracer = log
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	copied := &Postgres{pool: pool, retention: database.retention, rollupSeconds: database.rollupSeconds, prunedTo: map[string]time.Time{}}
	return copied, log
}

// The first pass after a start begins at each table's oldest row, not at the
// longest retention: the old walk was ten thousand statements over ranges
// that held nothing, an hour and a half on production.
func TestPruningAfterARestartStartsAtTheOldestRow(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	day := 24 * time.Hour
	insertSample(t, database, ctx, "node-1", "node", now.Add(-31*day), 1)
	insertSample(t, database, ctx, "node-1", "node", now.Add(-day), 1)
	insertRollup(t, database, ctx, "node-1", "node", now.Add(-31*day))
	insertRollup(t, database, ctx, "vm-1", "vm", now.Add(-91*day))

	restarted, log := tracedCopy(t, database)
	if err := restarted.PruneMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	// One six-hour statement per kind and table over the time that holds
	// rows: the oldest is 91 days back, and only processes, whose rollups are
	// kept for no time at all, walk all of it. Starting from the longest
	// retention instead walks 401 days for each of the eight.
	if n := log.count("DELETE"); n > 91*4+31*4+16 {
		t.Errorf("the first pass after a start issued %d deletes; want it bounded by the oldest row", n)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_samples WHERE sampled_at < $1`, now.Add(-30*day)); n != 0 {
		t.Errorf("%d raw samples past retention were kept", n)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_samples`); n != 1 {
		t.Errorf("raw samples = %d, want the recent one", n)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM metric_rollup`); n != 1 {
		t.Errorf("rollups = %d, want the node's; the vm's is past its 90 days", n)
	}

	// The next pass in the same process covers only the time since.
	before := log.count("DELETE")
	if err := restarted.PruneMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	if n := log.count("DELETE") - before; n > 8 {
		t.Errorf("the pass after issued %d deletes; want one per kind and table", n)
	}
}

// The sweep leaves a bucket whose summary has not changed as it is, and still
// repairs one that is wrong.
func TestTheSweepRewritesOnlyBucketsThatChanged(t *testing.T) {
	database, ctx := openTestPostgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	for i, cpu := range []float64{10, 30, 50, 70} {
		at := bucketStart(now.Add(-time.Duration(i+2)*time.Hour), 60)
		for j, value := range []string{`{"load":1,"oom":0}`, `{"load":3}`} {
			if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values) VALUES ('node-a', $1, $2, 0, 0, 0, 0, $3)`,
				at.Add(time.Duration(j)*10*time.Second), cpu+float64(j), value); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	versions := func() map[string]string {
		rows, err := database.pool.Query(ctx, `SELECT bucket_start::text, xmin::text FROM metric_rollup`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
			var pair [2]string
			return pair, row.Scan(&pair[0], &pair[1])
		})
		if err != nil {
			t.Fatal(err)
		}
		byBucket := map[string]string{}
		for _, pair := range got {
			byBucket[pair[0]] = pair[1]
		}
		return byBucket
	}
	swept := versions()
	if len(swept) != 4 {
		t.Fatalf("buckets = %d, want 4", len(swept))
	}
	var peaks string
	if err := database.pool.QueryRow(ctx, `SELECT values_max::text FROM metric_rollup WHERE bucket_start = $1`, bucketStart(now.Add(-2*time.Hour), 60)).Scan(&peaks); err != nil || peaks != `{"oom": 0, "load": 3}` {
		t.Fatalf("peaks = %s %v", peaks, err)
	}

	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if again := versions(); !maps.Equal(again, swept) {
		t.Fatalf("a sweep over unchanged samples rewrote rollups: %v then %v", swept, again)
	}

	wrong := bucketStart(now.Add(-3*time.Hour), 60)
	if _, err := database.pool.Exec(ctx, `UPDATE metric_rollup SET cpu = 999 WHERE bucket_start = $1`, wrong); err != nil {
		t.Fatal(err)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if cpu, ok := rollupCPU(t, database, ctx, "node-a", wrong); !ok || cpu != 30.5 {
		t.Fatalf("the wrong bucket after the sweep = %v %v, want 30.5", cpu, ok)
	}
}

// An agent that lost the response to a delivered request sends it again, so
// one save can carry the same sample twice. The save still commits, with the
// later copy.
func TestASampleSentTwiceStillSaves(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node", Type: domain.ResourceNode})
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	memory.AddMetric(domain.MetricSample{ResourceID: "node-01", Timestamp: at, CPU: 30})
	memory.AddMetric(domain.MetricSample{ResourceID: "node-01", Timestamp: at.Add(10 * time.Second), CPU: 31})
	memory.AddMetric(domain.MetricSample{ResourceID: "node-01", Timestamp: at, CPU: 40})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatalf("a batch holding a resent sample failed to save: %v", err)
	}
	var rows int
	var cpu float64
	if err := database.pool.QueryRow(ctx, `SELECT count(*), max(cpu) FILTER (WHERE sampled_at = $1) FROM metric_samples WHERE resource_id = 'node-01'`, at).Scan(&rows, &cpu); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || cpu != 40 {
		t.Fatalf("stored %d rows with cpu %v at the resent instant, want 2 rows and the later copy's 40", rows, cpu)
	}
}

// The day read back after a restart does not bring back a resource removed
// while it was read, and a read that fails leaves the store saying it is
// still loading, so readers keep answering from the database.
func TestTheDayReadBackKeepsRemovalsAndSurvivesAFailedRead(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Microsecond)
	for _, id := range []string{"node-kept", "node-removed"} {
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: domain.ResourceNode})
		for minute := range 3 {
			memory.AddMetric(domain.MetricSample{ResourceID: id, Timestamp: at.Add(time.Duration(minute) * time.Minute), CPU: 10})
		}
	}
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	restored, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(restored.Metrics("node-kept")); got != 1 {
		t.Fatalf("samples before the day is read = %d, want the newest only", got)
	}

	closed, err := OpenPostgres(ctx, os.Getenv("KLOUDVIEW_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	if _, err := closed.LoadRecentMetrics(ctx, restored); err == nil || !restored.RecentMetricsLoading() {
		t.Fatalf("a failed read = %v, loading %v; want an error and still loading", err, restored.RecentMetricsLoading())
	}

	// Removed after the read started and before it landed.
	loaded, err := database.recentMetrics(ctx, restored.resourceIDs())
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.DeleteResource("node-removed"); err != nil {
		t.Fatal(err)
	}
	restored.mergeRecentMetrics(loaded)
	if got := len(restored.Metrics("node-kept")); got != 3 {
		t.Fatalf("samples after the day is read = %d, want 3", got)
	}
	if got := restored.Metrics("node-removed"); len(got) != 0 {
		t.Fatalf("a resource removed during the read came back with %d samples", len(got))
	}
}

// Postgres may settle on one generic plan for a statement a connection has run
// five times, made without its time range. The sweep's wide ranges make that
// plan look cheap, and a save on the same connection then walks the whole
// primary key for its last few minutes. Here the connection starts out
// preferring generic plans; every time-ranged metric statement must still be
// planned for its own range.
func TestTimeRangedMetricStatementsArePlannedForTheirRange(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, metric_rollup, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 1
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SET plan_cache_mode = force_generic_plan`)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	database.pool = pool

	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx, values, kind)
VALUES ('node-01', $1, 1, 1, 1, 0, 0, '{}', 'node')`, now.AddDate(0, 0, -40)); err != nil {
		t.Fatal(err)
	}
	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node", Type: domain.ResourceNode})
	for i := range 6 {
		memory.AddMetric(domain.MetricSample{ResourceID: "node-01", Timestamp: now.Add(time.Duration(i-6) * time.Second), CPU: 42})
		if err := database.Save(ctx, memory, []byte(`{"roles":{},"scopes":{},"bindings":{}}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.PruneMetrics(ctx); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, `SELECT statement, generic_plans, custom_plans FROM pg_prepared_statements
WHERE statement ~ '(sampled_at|bucket_start) >= \$'`)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for rows.Next() {
		var statement string
		var generic, custom int64
		if err := rows.Scan(&statement, &generic, &custom); err != nil {
			t.Fatal(err)
		}
		seen++
		if generic != 0 {
			t.Errorf("ran %d times on a generic plan:\n%.200s", generic, strings.TrimSpace(statement))
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen < 2 {
		t.Fatalf("found %d time-ranged metric statements on the connection, want the rollup and the prunes", seen)
	}
}
