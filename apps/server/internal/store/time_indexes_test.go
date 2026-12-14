package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

func openFreshPostgres(t *testing.T) (*Postgres, string, context.Context) {
	t.Helper()
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return database, databaseURL, ctx
}

// indexState is "missing", "valid" or "invalid", and whether it is unique.
func indexState(t *testing.T, database *Postgres, ctx context.Context, name string) (string, bool) {
	t.Helper()
	var valid, unique *bool
	if err := database.pool.QueryRow(ctx, `SELECT indisvalid, indisunique FROM pg_index WHERE indexrelid = to_regclass($1)`, name).Scan(&valid, &unique); err != nil {
		if err == pgx.ErrNoRows {
			return "missing", false
		}
		t.Fatal(err)
	}
	if *valid {
		return "valid", *unique
	}
	return "invalid", *unique
}

func TestTheTimeIndexesAreBuiltOnceAndLeftAlone(t *testing.T) {
	database, _, ctx := openFreshPostgres(t)
	for range 2 {
		if busy, err := database.EnsureTimeIndexes(ctx); err != nil || busy {
			t.Fatalf("ensure = busy %v, %v", busy, err)
		}
		for _, name := range []string{"metric_samples_sampled_at", "metric_rollup_bucket_start"} {
			if state, _ := indexState(t, database, ctx, name); state != "valid" {
				t.Fatalf("%s is %s", name, state)
			}
		}
	}
}

// A build interrupted part-way leaves an index PostgreSQL marks invalid: it
// costs every write and serves no read. The next start drops and rebuilds it.
func TestAnInvalidTimeIndexIsDroppedAndRebuilt(t *testing.T) {
	database, _, ctx := openFreshPostgres(t)
	at := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"node-a", "node-b"} {
		if _, err := database.pool.Exec(ctx, `INSERT INTO metric_samples (resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx) VALUES ($1, $2, 1, 1, 1, 0, 0)`, id, at); err != nil {
			t.Fatal(err)
		}
	}
	// A concurrent build that fails leaves its index behind, invalid: a
	// unique one over two rows sharing a time does.
	if _, err := database.pool.Exec(ctx, `CREATE UNIQUE INDEX CONCURRENTLY metric_samples_sampled_at ON metric_samples (sampled_at)`); err == nil {
		t.Fatal("the unique build succeeded")
	}
	if state, _ := indexState(t, database, ctx, "metric_samples_sampled_at"); state != "invalid" {
		t.Fatalf("the failed build left the index %s", state)
	}
	if busy, err := database.EnsureTimeIndexes(ctx); err != nil || busy {
		t.Fatalf("ensure = busy %v, %v", busy, err)
	}
	if state, unique := indexState(t, database, ctx, "metric_samples_sampled_at"); state != "valid" || unique {
		t.Fatalf("after the rebuild the index is %s, unique %v; want a valid plain index", state, unique)
	}
}

// Two servers overlapping during a deploy: the one that finds the build under
// way skips it rather than building beside it, and saving, pruning and the
// sweep all go on while the build has not finished.
func TestASecondServerSkipsTheBuildAndNothingWaitsForIt(t *testing.T) {
	first, databaseURL, ctx := openFreshPostgres(t)
	second, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	first.WithRetention(30, 400, 60)
	second.WithRetention(30, 400, 60)

	// Another session holds the samples table in a mode that lets writes
	// through but makes a concurrent index build wait, as a long build would.
	holder, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close(ctx)
	hold, err := holder.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hold.Exec(ctx, `LOCK TABLE metric_samples IN SHARE UPDATE EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		busy bool
		err  error
	}
	building := make(chan result, 1)
	go func() {
		busy, err := first.EnsureTimeIndexes(ctx)
		building <- result{busy, err}
	}()
	waitFor(t, func() bool {
		return count(t, first, ctx, `SELECT count(*) FROM pg_stat_activity WHERE query LIKE 'CREATE INDEX CONCURRENTLY%' AND wait_event_type = 'Lock'`) == 1
	})

	quick, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if busy, err := second.EnsureTimeIndexes(quick); err != nil || !busy {
		t.Fatalf("the second server's build = busy %v, %v; want it skipped as busy", busy, err)
	}
	memory := NewMemory()
	now := time.Now().UTC().Truncate(time.Second)
	memory.AddMetric(domain.MetricSample{ResourceID: "node-a", Timestamp: now, CPU: 40})
	if err := second.Save(quick, memory, nil); err != nil {
		t.Fatalf("a save during the build: %v", err)
	}
	if err := second.PruneMetrics(quick); err != nil {
		t.Fatalf("pruning during the build: %v", err)
	}
	if err := second.SweepRollups(quick); err != nil {
		t.Fatalf("the sweep during the build: %v", err)
	}
	if cpu, ok := rollupCPU(t, second, ctx, "node-a", now); !ok || cpu != 40 {
		t.Fatalf("the rollup during the build = %v %v, want 40", cpu, ok)
	}
	select {
	case got := <-building:
		t.Fatalf("the build finished while it was held: %+v", got)
	default:
	}

	if err := hold.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-building; got.err != nil || got.busy {
		t.Fatalf("the first server's build = %+v", got)
	}
	if state, _ := indexState(t, first, ctx, "metric_samples_sampled_at"); state != "valid" {
		t.Fatalf("after the build the samples index is %s", state)
	}
	// With the first server done, the second finds nothing left to do.
	if busy, err := second.EnsureTimeIndexes(ctx); err != nil || busy {
		t.Fatalf("the second server after the build = busy %v, %v", busy, err)
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
