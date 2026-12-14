package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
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
