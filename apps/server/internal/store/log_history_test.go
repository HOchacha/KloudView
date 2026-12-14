package store

import (
	"context"
	"fmt"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

func openLogHistory(t *testing.T) *Postgres {
	t.Helper()
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	database, err := OpenPostgres(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if _, err := database.pool.Exec(context.Background(), `TRUNCATE log_lines, log_counts`); err != nil {
		t.Fatal(err)
	}
	return database
}

// What a node reported is still readable from the database after the server
// that received it is gone, and writing again does not write it twice.
func TestLogHistorySurvivesARestart(t *testing.T) {
	database := openLogHistory(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	memory := NewMemory()
	memory.KeepLogHistory()
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{From: now.Add(-20 * time.Second), To: now, Counts: map[string]int{"err": 2, "info": 50}, Containers: map[string]int{"warning": 7}, Dropped: 1},
		[]domain.LogLine{{At: now.Add(-10 * time.Second), Priority: 3, Unit: "kernel", Message: "I/O error, dev sda"}})
	memory.AddLogBatch("node-b", "agent-b", domain.LogCounters{From: now.Add(-20 * time.Second), To: now, Counts: map[string]int{"warning": 1}},
		[]domain.LogLine{{At: now.Add(-5 * time.Second), Priority: 4, Unit: "sshd", Message: "Failed password for root"}})
	if err := database.FlushLogs(ctx, memory); err != nil {
		t.Fatal(err)
	}
	// The same minute reported again in a later window adds to it.
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{From: now, To: now.Add(10 * time.Second), Counts: map[string]int{"err": 3}}, nil)
	for range 2 {
		if err := database.FlushLogs(ctx, memory); err != nil {
			t.Fatal(err)
		}
	}

	// A new server reads it back without anything in memory.
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	lines, err := database.LogLines(ctx, nil, from, to, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Message != "Failed password for root" || lines[1].Message != "I/O error, dev sda" {
		t.Fatalf("lines = %+v, want both, newest first, once each", lines)
	}
	if lines[1].NodeID != "node-a" || lines[1].AgentID != "agent-a" || lines[1].Priority != 3 || lines[1].Unit != "kernel" || lines[1].ID == "" {
		t.Fatalf("line fields = %+v", lines[1])
	}
	only, err := database.LogLines(ctx, map[string]bool{"node-a": true}, from, to, 100)
	if err != nil || len(only) != 1 || only[0].NodeID != "node-a" {
		t.Fatalf("one node's lines = %+v, %v", only, err)
	}
	none, err := database.LogLines(ctx, map[string]bool{}, from, to, 100)
	if err != nil || len(none) != 0 {
		t.Fatalf("no allowed node returned %+v, %v", none, err)
	}
	counters, err := database.LogCounters(ctx, map[string]bool{"node-a": true}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	total := map[string]int{}
	containers, dropped := 0, 0
	for _, window := range counters {
		for name, count := range window.Counts {
			total[name] += count
		}
		containers += window.Containers["warning"]
		dropped += window.Dropped
	}
	if total["err"] != 5 || total["info"] != 50 || containers != 7 || dropped != 1 {
		t.Fatalf("node-a counts = %v containers %d dropped %d, want err 5 info 50 containers 7 dropped 1", total, containers, dropped)
	}
	// Outside the range, nothing.
	later, err := database.LogLines(ctx, nil, now.Add(time.Hour), now.Add(2*time.Hour), 100)
	if err != nil || len(later) != 0 {
		t.Fatalf("lines after the range = %+v, %v", later, err)
	}
}

// A write that fails leaves what it carried owed, so the next one takes it.
func TestLogHistoryRetriesWhatAFailedWriteCarried(t *testing.T) {
	database := openLogHistory(t)
	now := time.Now().UTC()
	memory := NewMemory()
	memory.KeepLogHistory()
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"crit": 1}},
		[]domain.LogLine{{At: now, Priority: 2, Unit: "kernel", Message: "Out of memory: Killed process 4242"}})
	failed, cancel := context.WithCancel(context.Background())
	cancel()
	if err := database.FlushLogs(failed, memory); err == nil {
		t.Fatal("a write on a cancelled context succeeded")
	}
	if err := database.FlushLogs(context.Background(), memory); err != nil {
		t.Fatal(err)
	}
	lines, err := database.LogLines(context.Background(), nil, now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(lines) != 1 {
		t.Fatalf("lines after the retry = %+v, %v", lines, err)
	}
}

// Lines and counts past the retention are deleted; the rest stay.
func TestPruneLogsKeepsTheRetention(t *testing.T) {
	database := openLogHistory(t)
	database.WithLogRetention(14)
	ctx := context.Background()
	now := time.Now().UTC()
	memory := NewMemory()
	memory.KeepLogHistory()
	// Memory keeps a day, so older history is written straight to the tables.
	for _, at := range []time.Time{now.AddDate(0, 0, -15), now.AddDate(0, 0, -13)} {
		if _, err := database.pool.Exec(ctx, `INSERT INTO log_lines (node_id, at, id, agent_id, priority, unit, message) VALUES ('node-a', $1, 'x', 'agent-a', 3, 'kernel', 'old')`, at); err != nil {
			t.Fatal(err)
		}
		if _, err := database.pool.Exec(ctx, `INSERT INTO log_counts (node_id, minute, err) VALUES ('node-a', $1, 1)`, at.Truncate(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.PruneLogs(ctx); err != nil {
		t.Fatal(err)
	}
	from, to := now.AddDate(0, 0, -30), now
	lines, err := database.LogLines(ctx, nil, from, to, 10)
	if err != nil || len(lines) != 1 || lines[0].At.Before(now.AddDate(0, 0, -14)) {
		t.Fatalf("lines after pruning = %+v, %v", lines, err)
	}
	counters, err := database.LogCounters(ctx, nil, from, to)
	if err != nil || len(counters) != 1 {
		t.Fatalf("counts after pruning = %+v, %v", counters, err)
	}
}

// PostgreSQL refuses NUL and broken UTF-8 in text. A line carrying either is
// still written, so it cannot fail every history write after it.
func TestLogHistoryWritesLinesPostgresWouldRefuse(t *testing.T) {
	database := openLogHistory(t)
	now := time.Now().UTC()
	memory := NewMemory()
	memory.KeepLogHistory()
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": 2}}, []domain.LogLine{
		{At: now, Priority: 3, Unit: "ker\x00nel", Message: "before\x00after"},
		{At: now, Priority: 3, Unit: "kernel", Message: "cut through \xea\xb0"},
	})
	if err := database.FlushLogs(context.Background(), memory); err != nil {
		t.Fatal(err)
	}
	lines, err := database.LogLines(context.Background(), nil, now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(lines) != 2 {
		t.Fatalf("lines = %+v, %v", lines, err)
	}
}

// A count past what a column holds stops at the ceiling. Wrapping would store
// a negative count, and an addition that overflowed would fail every write
// after it.
func TestLogCountsStopAtTheColumnCeiling(t *testing.T) {
	database := openLogHistory(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	memory := NewMemory()
	memory.KeepLogHistory()
	for range 2 {
		memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": math.MaxInt32}}, nil)
		if err := database.FlushLogs(ctx, memory); err != nil {
			t.Fatal(err)
		}
	}
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": math.MaxInt32}}, nil)
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": math.MaxInt32}}, nil)
	if err := database.FlushLogs(ctx, memory); err != nil {
		t.Fatal(err)
	}
	counters, err := database.LogCounters(ctx, nil, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(counters) != 1 || counters[0].Counts["err"] != math.MaxInt32 {
		t.Fatalf("counts = %+v, %v; want err held at %d", counters, err, math.MaxInt32)
	}
}

// A write whose commit went through but whose reply was lost is retried, and
// the retry adds nothing: each line once, each count once.
func TestARetriedLogWriteIsNotAddedTwice(t *testing.T) {
	database := openLogHistory(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	memory := NewMemory()
	memory.KeepLogHistory()
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": 2}},
		[]domain.LogLine{{At: now, Priority: 3, Unit: "kernel", Message: "I/O error, dev sda"}})
	// Written, but the server never hears so.
	if err := database.writeLogBatch(ctx, memory.takeLogBatch()); err != nil {
		t.Fatal(err)
	}
	// What arrives meanwhile still goes out after the retry.
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": 1}}, nil)
	for range 2 {
		if err := database.FlushLogs(ctx, memory); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := database.LogLines(ctx, nil, now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(lines) != 1 {
		t.Fatalf("lines = %+v, %v; want the one line once", lines, err)
	}
	counters, err := database.LogCounters(ctx, nil, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(counters) != 1 || counters[0].Counts["err"] != 3 {
		t.Fatalf("counts = %+v, %v; want err 3", counters, err)
	}
}

// Log reads stuck behind the database leave the state save a connection,
// however many arrive at once.
func TestLogReadsLeaveTheStateSaveAConnection(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	locker, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close(ctx)
	lock, err := locker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, `LOCK TABLE log_lines, log_counts IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	var reads sync.WaitGroup
	for index := range 20 {
		reads.Add(1)
		go func() {
			defer reads.Done()
			allowed := map[string]bool{fmt.Sprintf("node-%d", index): true}
			if index%2 == 0 {
				_, _ = database.LogLines(readCtx, allowed, now.Add(-time.Hour), now, 100)
			} else {
				_, _ = database.LogCounters(readCtx, allowed, now.Add(-time.Hour), now)
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)
	saveCtx, cancelSave := context.WithTimeout(ctx, time.Second)
	defer cancelSave()
	if err := database.Save(saveCtx, NewMemory(), nil); err != nil {
		t.Fatalf("state save while log reads were stuck: %v", err)
	}
	cancel()
	reads.Wait()
}

// A read scoped to one node costs that node's page, however much the other
// nodes logged, and still does once the statement's plan is cached.
func TestAScopedLogReadDoesNotWalkOtherNodes(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	seeded, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	// Autovacuum would vacuum the busy node's day as it finds it, which can
	// be while the reads are counted.
	if _, err := seeded.pool.Exec(ctx, `ALTER TABLE log_lines SET (autovacuum_enabled = false)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// A busy node's day, and a quiet node's one line from last week.
	if _, err := seeded.pool.Exec(ctx, `
INSERT INTO log_lines (node_id, at, id, agent_id, priority, unit, message)
SELECT 'node-busy', $1::timestamptz - make_interval(secs => s), 'busy-' || s, 'agent-busy', 6, 'sshd', 'Accepted publickey for deploy'
FROM generate_series(1, 86400) AS s`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := seeded.pool.Exec(ctx, `INSERT INTO log_lines (node_id, at, id, agent_id, priority, unit, message) VALUES ('node-quiet', $1, 'quiet-1', 'agent-quiet', 3, 'kernel', 'I/O error')`, now.AddDate(0, 0, -7)); err != nil {
		t.Fatal(err)
	}
	if _, err := seeded.pool.Exec(ctx, `ANALYZE log_lines`); err != nil {
		t.Fatal(err)
	}
	seeded.Close()
	// The log's own blocks, so neither a session starting up nor an
	// autovacuum worker visiting the catalog counts.
	blocks := func() int64 {
		return settledStat(t, databaseURL, `SELECT heap_blks_hit + heap_blks_read + idx_blks_hit + idx_blks_read FROM pg_statio_all_tables WHERE relname = 'log_lines'`)
	}
	before := blocks()

	database := openWithoutMigrating(t, databaseURL)
	// pgx caches the statement; past five runs PostgreSQL may plan it once
	// for any arguments.
	const reads = 10
	for range reads {
		lines, err := database.LogLines(ctx, map[string]bool{"node-quiet": true}, now.AddDate(0, 0, -14), now, 100)
		if err != nil || len(lines) != 1 || lines[0].NodeID != "node-quiet" {
			t.Fatalf("quiet node's lines = %+v, %v", lines, err)
		}
	}
	database.Close()
	// Reading the quiet node's index is a few blocks a read. Walking the
	// busy node's day to find it is about 2,000 a read.
	if touched := blocks() - before; touched > 20*reads {
		t.Fatalf("%d reads of one quiet node touched %d blocks", reads, touched)
	}
}

// openWithoutMigrating opens databaseURL as OpenPostgres does but runs no
// statement on it, for tests that count what the database did.
func openWithoutMigrating(t *testing.T, databaseURL string) *Postgres {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	return &Postgres{pool: pool, logRetention: DefaultLogRetentionDays * 24 * time.Hour, logReads: make(chan struct{}, logReadSlots)}
}

// settledStat reads a statistic of databaseURL's database once every other
// session on it has ended: a session's counts reach the shared view when it
// does.
func settledStat(t *testing.T, databaseURL, query string) int64 {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for deadline := time.Now().Add(5 * time.Second); ; {
		var others int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`).Scan(&others); err != nil {
			t.Fatal(err)
		}
		if others == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sessions on the test database did not end")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var value int64
	if err := conn.QueryRow(ctx, query).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

// Writing counts creates no table per write. A temporary one per flush adds
// and deletes catalog rows every few seconds, which bloats the catalog.
func TestALogWriteLeavesTheCatalogAlone(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	migrated, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	migrated.Close()
	catalogInserts := func() int64 {
		return settledStat(t, databaseURL, `SELECT n_tup_ins FROM pg_stat_sys_tables WHERE relname = 'pg_class'`)
	}
	before := catalogInserts()

	database := openWithoutMigrating(t, databaseURL)
	now := time.Now().UTC()
	memory := NewMemory()
	memory.KeepLogHistory()
	for index := range 3 {
		memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": 1}},
			[]domain.LogLine{{At: now, Priority: 3, Unit: "kernel", Message: fmt.Sprintf("I/O error %d", index)}})
		if err := database.FlushLogs(ctx, memory); err != nil {
			t.Fatal(err)
		}
	}
	counters, err := database.LogCounters(ctx, nil, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(counters) != 1 || counters[0].Counts["err"] != 3 {
		t.Fatalf("counts = %+v, %v", counters, err)
	}
	database.Close()
	if after := catalogInserts(); after != before {
		t.Fatalf("three log writes added %d catalog rows", after-before)
	}
}
