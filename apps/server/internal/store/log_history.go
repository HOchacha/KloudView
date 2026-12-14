package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/textclean"
)

// DefaultLogRetentionDays is how long streamed lines and counts are kept
// unless KLOUDVIEW_LOG_RETENTION_DAYS says otherwise: long enough for the next
// morning's inspection to read yesterday, and for a week-old incident to be
// looked at again.
const DefaultLogRetentionDays = 14

// logCountColumns are the per-priority columns of log_counts: the host's own
// journal, then its containers', each in priority order.
var logCountColumns = func() []string {
	columns := make([]string, 0, 2*len(domain.LogPriorityNames))
	for _, name := range domain.LogPriorityNames {
		columns = append(columns, name)
	}
	for _, name := range domain.LogPriorityNames {
		columns = append(columns, "container_"+name)
	}
	return columns
}()

// logHistorySchema keeps lines as they arrived and counts one row per node
// and minute. Counts are columns rather than a document so a sum over a range
// is plain SQL, and so a minute that arrives in two windows adds up in place.
var logHistorySchema = `
CREATE TABLE IF NOT EXISTS log_lines (
    node_id text NOT NULL,
    at timestamptz NOT NULL,
    id text NOT NULL,
    agent_id text NOT NULL,
    priority smallint NOT NULL,
    unit text NOT NULL,
    message text NOT NULL,
    repeat integer NOT NULL DEFAULT 0
);
-- One node's range, and the fleet's newest first.
CREATE INDEX IF NOT EXISTS log_lines_node_at ON log_lines (node_id, at);
CREATE INDEX IF NOT EXISTS log_lines_at ON log_lines (at);
CREATE TABLE IF NOT EXISTS log_counts (
    node_id text NOT NULL,
    minute timestamptz NOT NULL,
    ` + strings.Join(logCountColumns, " integer NOT NULL DEFAULT 0,\n    ") + ` integer NOT NULL DEFAULT 0,
    dropped integer NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, minute)
);
CREATE INDEX IF NOT EXISTS log_counts_minute ON log_counts (minute);
`

// WithLogRetention sets how many days lines and counts are kept.
func (p *Postgres) WithLogRetention(days int) *Postgres {
	if days > 0 {
		p.logRetention = time.Duration(days) * 24 * time.Hour
	}
	return p
}

// LogRetention is how far back the history reaches.
func (p *Postgres) LogRetention() time.Duration {
	return p.logRetention
}

// logMinute is one node's counts for one minute, in logCountColumns order.
type logMinute struct {
	counts  [2 * len(domain.LogPriorityNames)]int
	dropped int
}

// countsByMinute folds reporting windows into minutes. A window is filed
// under the minute holding its midpoint; the agent reports at least once a
// minute, so a window never spans more than about one.
func countsByMinute(windows []domain.LogCounters) map[[2]string]*logMinute {
	index := map[string]int{}
	for position, name := range domain.LogPriorityNames {
		index[name] = position
	}
	minutes := map[[2]string]*logMinute{}
	for _, window := range windows {
		at := window.To
		if !window.From.IsZero() && window.From.Before(window.To) {
			at = window.From.Add(window.To.Sub(window.From) / 2)
		}
		key := [2]string{window.NodeID, at.UTC().Truncate(time.Minute).Format(time.RFC3339)}
		minute := minutes[key]
		if minute == nil {
			minute = &logMinute{}
			minutes[key] = minute
		}
		for name, count := range window.Counts {
			if position, ok := index[name]; ok {
				minute.counts[position] += count
			}
		}
		for name, count := range window.Containers {
			if position, ok := index[name]; ok {
				minute.counts[len(domain.LogPriorityNames)+position] += count
			}
		}
		minute.dropped += window.Dropped
	}
	return minutes
}

// FlushLogs writes what memory holds that the database does not: every line
// and window that arrived since the last flush committed. It is its own
// transaction, so a log write that fails never holds up the state document,
// and what it did not write is still owed on the next call.
func (p *Postgres) FlushLogs(ctx context.Context, memory *Memory) error {
	batch := memory.unflushedLogs()
	if len(batch.lines) == 0 && len(batch.windows) == 0 {
		memory.markLogsFlushed(batch.upTo)
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if len(batch.lines) > 0 {
		rows := make([][]any, 0, len(batch.lines))
		for _, line := range batch.lines {
			rows = append(rows, []any{textclean.Text(line.NodeID), line.At, textclean.Text(line.ID), textclean.Text(line.AgentID), int16(line.Priority), textclean.Text(line.Unit), textclean.Text(line.Message), int32(line.Repeat)})
		}
		columns := []string{"node_id", "at", "id", "agent_id", "priority", "unit", "message", "repeat"}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"log_lines"}, columns, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("log lines: %w", err)
		}
	}
	if minutes := countsByMinute(batch.windows); len(minutes) > 0 {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE log_counts_stage (LIKE log_counts INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
			return err
		}
		columns := append([]string{"node_id", "minute"}, logCountColumns...)
		columns = append(columns, "dropped")
		rows := make([][]any, 0, len(minutes))
		for key, minute := range minutes {
			at, _ := time.Parse(time.RFC3339, key[1])
			row := []any{textclean.Text(key[0]), at}
			for _, count := range minute.counts {
				row = append(row, int32(count))
			}
			rows = append(rows, append(row, int32(minute.dropped)))
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"log_counts_stage"}, columns, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("log counts: %w", err)
		}
		// A minute reported in two windows, or across two flushes, adds up.
		sums := make([]string, 0, len(columns)-2)
		for _, column := range columns[2:] {
			sums = append(sums, fmt.Sprintf("%s = log_counts.%s + excluded.%s", column, column, column))
		}
		statement := `INSERT INTO log_counts SELECT * FROM log_counts_stage ON CONFLICT (node_id, minute) DO UPDATE SET ` + strings.Join(sums, ", ")
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("log counts: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	memory.markLogsFlushed(batch.upTo)
	return nil
}

// LogLines returns lines after from and up to to, newest first, for the nodes
// in allowed, or every node when allowed is nil.
func (p *Postgres) LogLines(ctx context.Context, allowed map[string]bool, from, to time.Time, limit int) ([]domain.LogLine, error) {
	nodes, all := nodeList(allowed)
	rows, err := p.pool.Query(ctx, `SELECT id, node_id, agent_id, at, priority, unit, message, repeat FROM log_lines
WHERE ($1 OR node_id = ANY($2)) AND at > $3 AND at <= $4 ORDER BY at DESC LIMIT $5`, all, nodes, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.LogLine{}
	for rows.Next() {
		var line domain.LogLine
		var priority int16
		var repeat int32
		if err := rows.Scan(&line.ID, &line.NodeID, &line.AgentID, &line.At, &priority, &line.Unit, &line.Message, &repeat); err != nil {
			return nil, err
		}
		line.Priority, line.Repeat = int(priority), int(repeat)
		items = append(items, line)
	}
	return items, rows.Err()
}

// logCounterBuckets is about how many buckets a counts read returns per node,
// whatever the range, so a fortnight costs the reader what an hour does.
const logCounterBuckets = 240

// LogCounters returns each node's counts between from and to, oldest first,
// summed into buckets of at least a minute.
func (p *Postgres) LogCounters(ctx context.Context, allowed map[string]bool, from, to time.Time) ([]domain.LogCounters, error) {
	nodes, all := nodeList(allowed)
	bucket := max(to.Sub(from)/logCounterBuckets, time.Minute).Truncate(time.Minute)
	sums := make([]string, 0, len(logCountColumns)+1)
	for _, column := range append(append([]string{}, logCountColumns...), "dropped") {
		sums = append(sums, "sum("+column+")::bigint")
	}
	rows, err := p.pool.Query(ctx, `SELECT node_id, date_bin(make_interval(secs => $5), minute, timestamptz '1970-01-01') AS bucket, `+strings.Join(sums, ", ")+`
FROM log_counts WHERE ($1 OR node_id = ANY($2)) AND minute >= $3 AND minute < $4
GROUP BY 1, 2 ORDER BY 2, 1`, all, nodes, from.Truncate(time.Minute), to, bucket.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.LogCounters{}
	for rows.Next() {
		var window domain.LogCounters
		values := make([]int64, len(logCountColumns)+1)
		targets := []any{&window.NodeID, &window.From}
		for index := range values {
			targets = append(targets, &values[index])
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		window.To = window.From.Add(bucket)
		window.Counts, window.Containers = map[string]int{}, map[string]int{}
		for index, name := range domain.LogPriorityNames {
			if count := values[index]; count > 0 {
				window.Counts[name] = int(count)
			}
			if count := values[len(domain.LogPriorityNames)+index]; count > 0 {
				window.Containers[name] = int(count)
			}
		}
		window.Dropped = int(values[len(values)-1])
		items = append(items, window)
	}
	return items, rows.Err()
}

func nodeList(allowed map[string]bool) ([]string, bool) {
	if allowed == nil {
		return []string{}, true
	}
	nodes := make([]string, 0, len(allowed))
	for node := range allowed {
		nodes = append(nodes, node)
	}
	return nodes, false
}

// PruneLogs deletes lines and counts older than the retention.
func (p *Postgres) PruneLogs(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-p.logRetention)
	if _, err := p.pool.Exec(ctx, `DELETE FROM log_lines WHERE at < $1`, cutoff); err != nil {
		return fmt.Errorf("pruning log lines: %w", err)
	}
	if _, err := p.pool.Exec(ctx, `DELETE FROM log_counts WHERE minute < $1`, cutoff); err != nil {
		return fmt.Errorf("pruning log counts: %w", err)
	}
	return nil
}
