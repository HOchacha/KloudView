package store

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// TestLogHistoryAtFleetScale measures the write and read paths at the
// production fleet's size against a scratch database. It deletes everything in
// the log tables of KLOUDVIEW_LOG_SCALE_DATABASE_URL, so it only runs when
// that is set:
//
//	KLOUDVIEW_LOG_SCALE_DATABASE_URL=postgres://.../scratch go test ./internal/store -run AtFleetScale -v
func TestLogHistoryAtFleetScale(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_LOG_SCALE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_LOG_SCALE_DATABASE_URL is not set")
	}
	const (
		nodes          = 43
		linesPerMinute = 20 // per node, an assumption; storage scales linearly with it
		days           = 14
	)
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.pool.Exec(ctx, `TRUNCATE log_lines, log_counts`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	// A fortnight of history, written by SQL: the read and storage numbers
	// need the volume, not the path it arrived by.
	started := time.Now()
	if _, err := database.pool.Exec(ctx, `
INSERT INTO log_lines (node_id, at, id, agent_id, priority, unit, message, repeat)
SELECT 'node-' || lpad(n::text, 3, '0'),
       $1::timestamptz - make_interval(secs => s * 60.0 / $2),
       'node-' || n || '-' || s, 'agent-' || n,
       CASE WHEN s % 10 = 0 THEN 3 ELSE 4 END,
       CASE WHEN s % 3 = 0 THEN 'kernel' ELSE 'sshd' END,
       'Failed password for invalid user admin' || (s % 97) || ' from 203.0.113.' || (s % 250) || ' port ' || (30000 + s % 30000) || ' ssh2',
       s % 5
FROM generate_series(1, $3) AS n, generate_series(0, $2 * 1440 * $4 - 1) AS s`, now, linesPerMinute, nodes, days); err != nil {
		t.Fatal(err)
	}
	if _, err := database.pool.Exec(ctx, `
INSERT INTO log_counts (node_id, minute, err, warning, notice, info, container_info, container_warning)
SELECT 'node-' || lpad(n::text, 3, '0'), date_trunc('minute', $1::timestamptz) - make_interval(mins => m),
       m % 3, 20, 40, 900, 300, 5
FROM generate_series(1, $2) AS n, generate_series(0, 1440 * $3 - 1) AS m`, now, nodes, days); err != nil {
		t.Fatal(err)
	}
	// What autovacuum leaves a table in between bursts, so neither the reads
	// nor the writes below pay for the bulk load's hint bits.
	if _, err := database.pool.Exec(ctx, `VACUUM ANALYZE log_lines`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.pool.Exec(ctx, `VACUUM ANALYZE log_counts`); err != nil {
		t.Fatal(err)
	}
	t.Logf("seeded %d days for %d nodes at %d lines/min/node in %v", days, nodes, linesPerMinute, time.Since(started).Round(time.Second))
	for _, table := range []string{"log_lines", "log_counts"} {
		var rows int64
		var total, heap string
		if err := database.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM `+table+`), pg_size_pretty(pg_total_relation_size($1::regclass)), pg_size_pretty(pg_relation_size($1::regclass))`, table).Scan(&rows, &total, &heap); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d rows, %s with indexes (%s heap)", table, rows, total, heap)
	}

	read := func(label string, run func() (int, error)) {
		var samples []time.Duration
		var count int
		for range 7 {
			begun := time.Now()
			n, err := run()
			if err != nil {
				t.Fatal(err)
			}
			samples = append(samples, time.Since(begun))
			count = n
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		t.Logf("read %s: %d items, min %v median %v max %v", label, count, samples[0].Round(time.Microsecond), samples[len(samples)/2].Round(time.Microsecond), samples[len(samples)-1].Round(time.Microsecond))
	}
	every := map[string]bool{}
	for n := range nodes {
		every[fmt.Sprintf("node-%03d", n+1)] = true
	}
	lines := func(allowed map[string]bool, from, to time.Time) func() (int, error) {
		return func() (int, error) {
			items, err := database.LogLines(ctx, allowed, from, to, 1000)
			return len(items), err
		}
	}
	counters := func(allowed map[string]bool, from, to time.Time) func() (int, error) {
		return func() (int, error) {
			items, err := database.LogCounters(ctx, allowed, from, to)
			return len(items), err
		}
	}
	one := map[string]bool{"node-007": true}
	read("lines, fleet, last hour", lines(every, now.Add(-time.Hour), now))
	read("lines, fleet, 14 days", lines(every, now.AddDate(0, 0, -14), now))
	read("lines, fleet, a day 10 days ago", lines(every, now.AddDate(0, 0, -10), now.AddDate(0, 0, -9)))
	read("lines, one node, 14 days", lines(one, now.AddDate(0, 0, -14), now))
	read("lines, one node, a day 10 days ago", lines(one, now.AddDate(0, 0, -10), now.AddDate(0, 0, -9)))
	read("counts, fleet, last hour", counters(every, now.Add(-time.Hour), now))
	read("counts, fleet, 24 hours", counters(every, now.Add(-24*time.Hour), now))
	read("counts, fleet, 14 days", counters(every, now.AddDate(0, 0, -14), now))
	read("counts, one node, 14 days", counters(one, now.AddDate(0, 0, -14), now))

	// One flush: what memory took in since the last, for every node.
	flush := func(label string, linesPerNode, windowsPerNode int) {
		var samples []time.Duration
		for round := range 7 {
			memory := NewMemory()
			memory.KeepLogHistory()
			at := time.Now().UTC().Add(-time.Duration(round) * time.Minute)
			for n := range nodes {
				node := fmt.Sprintf("node-%03d", n+1)
				for w := range windowsPerNode {
					lines := make([]domain.LogLine, 0, linesPerNode/windowsPerNode)
					for i := range linesPerNode / windowsPerNode {
						lines = append(lines, domain.LogLine{At: at.Add(time.Duration(i) * time.Millisecond), Priority: 4, Unit: "sshd", Message: fmt.Sprintf("Failed password for invalid user admin%d from 203.0.113.%d port %d ssh2", i%97, i%250, 30000+i)})
					}
					memory.AddLogBatch(node, "agent", domain.LogCounters{From: at.Add(-30 * time.Second), To: at.Add(time.Duration(w) * time.Second), Counts: map[string]int{"info": 900, "warning": len(lines)}}, lines)
				}
			}
			begun := time.Now()
			if err := database.FlushLogs(ctx, memory); err != nil {
				t.Fatal(err)
			}
			samples = append(samples, time.Since(begun))
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		t.Logf("flush %s (%d lines, %d windows): min %v median %v max %v over %d runs", label, nodes*linesPerNode, nodes*windowsPerNode, samples[0].Round(time.Microsecond), samples[len(samples)/2].Round(time.Microsecond), samples[len(samples)-1].Round(time.Microsecond), len(samples))
	}
	// A 5-second save at the assumed rate: under two lines and one reporting
	// window per node.
	flush("steady 5s save", 2, 1)
	// Every node at the agent's cap: 500 warning-and-worse and 500 routine lines.
	flush("every node at the agent cap", 1000, 1)
	// A database back after a day away: memory's whole cap for every node.
	flush("a day's backlog", 20000, 48)

	// Pruning an hour past the retention, as the hourly pass does.
	database.WithLogRetention(days)
	database.logRetention -= time.Hour
	begun := time.Now()
	if err := database.PruneLogs(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("prune of one hour: %v", time.Since(begun).Round(time.Millisecond))
}
