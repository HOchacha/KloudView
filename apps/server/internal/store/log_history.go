package store

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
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
-- Each batch written, so one retried after its commit reply was lost is not
-- added twice.
CREATE TABLE IF NOT EXISTS log_flushes (
    id text PRIMARY KEY,
    at timestamptz NOT NULL DEFAULT now()
);
`

// Log reads take at most logReadSlots of the pool's connections, so a burst
// of them, or a slow one per user, always leaves the state save and the
// history writer a connection. Each statement is cut off after
// logReadTimeout.
const (
	logReadSlots   = 3
	logReadTimeout = 10 * time.Second
)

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

// FlushLogs writes the next batch of lines and counts that memory holds and
// the database does not. It is its own transaction, apart from the state
// save. A batch whose write fails is retried as it was; one whose commit
// went through but whose reply was lost is found in log_flushes and not
// written again.
func (p *Postgres) FlushLogs(ctx context.Context, memory *Memory) error {
	batch := memory.takeLogBatch()
	if batch == nil {
		return nil
	}
	if err := p.writeLogBatch(ctx, batch); err != nil {
		return err
	}
	memory.logBatchWritten(batch)
	return nil
}

func (p *Postgres) writeLogBatch(ctx context.Context, batch *logBatch) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO log_flushes (id) VALUES ($1) ON CONFLICT DO NOTHING`, batch.id)
	if err != nil {
		return fmt.Errorf("log batch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if len(batch.lines) > 0 {
		rows := make([][]any, 0, len(batch.lines))
		for _, line := range batch.lines {
			rows = append(rows, []any{textclean.Text(line.NodeID), line.At, textclean.Text(line.ID), textclean.Text(line.AgentID), int16(line.Priority), textclean.Text(line.Unit), textclean.Text(line.Message), saturateInt32(line.Repeat)})
		}
		columns := []string{"node_id", "at", "id", "agent_id", "priority", "unit", "message", "repeat"}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"log_lines"}, columns, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("log lines: %w", err)
		}
	}
	if len(batch.minutes) > 0 {
		if _, err := tx.Exec(ctx, logCountsUpsert, logCountArrays(batch.minutes)...); err != nil {
			return fmt.Errorf("log counts: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// logCountsUpsert adds one row per node and minute from parallel arrays: a
// minute reported in two batches adds up in place. The sum stops at the
// column's ceiling rather than failing every write after it.
var logCountsUpsert = func() string {
	columns := append(append([]string{}, logCountColumns...), "dropped")
	arrays := []string{"$1::text[]", "$2::timestamptz[]"}
	sums := make([]string, 0, len(columns))
	for index, column := range columns {
		arrays = append(arrays, fmt.Sprintf("$%d::integer[]", index+3))
		sums = append(sums, fmt.Sprintf("%s = least(log_counts.%s::bigint + excluded.%s, 2147483647)", column, column, column))
	}
	return `INSERT INTO log_counts (node_id, minute, ` + strings.Join(columns, ", ") + `)
SELECT * FROM unnest(` + strings.Join(arrays, ", ") + `)
ON CONFLICT (node_id, minute) DO UPDATE SET ` + strings.Join(sums, ", ")
}()

// logCountArrays are logCountsUpsert's arguments: a node, a minute, then one
// array per count column.
func logCountArrays(minutes map[logMinuteKey]*logMinute) []any {
	nodes := make([]string, 0, len(minutes))
	ats := make([]time.Time, 0, len(minutes))
	columns := make([][]int32, len(logCountColumns)+1)
	for key, minute := range minutes {
		nodes = append(nodes, textclean.Text(key.node))
		ats = append(ats, time.Unix(key.minute, 0).UTC())
		for index, count := range minute.counts {
			columns[index] = append(columns[index], saturateInt32(count))
		}
		columns[len(columns)-1] = append(columns[len(columns)-1], saturateInt32(minute.dropped))
	}
	arguments := []any{nodes, ats}
	for _, column := range columns {
		arguments = append(arguments, column)
	}
	return arguments
}

func saturateInt32(value int) int32 {
	return int32(min(max(value, 0), math.MaxInt32))
}

// logRead runs one history read: in a read-only transaction whose statements
// stop after logReadTimeout, on one of the slots log reads may hold.
func (p *Postgres) logRead(ctx context.Context, read func(pgx.Tx) error) error {
	select {
	case p.logReads <- struct{}{}:
		defer func() { <-p.logReads }()
	case <-ctx.Done():
		return ctx.Err()
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Each read is planned for its own range and nodes. The plan a cached
	// statement settles on after a few runs is made without them; it guesses
	// any time range is narrow, walks the fleet's at index back and filters
	// for the node, which for a quiet node is the whole retention.
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d; SET LOCAL plan_cache_mode = force_custom_plan", logReadTimeout.Milliseconds())); err != nil {
		return err
	}
	return read(tx)
}

// logReadFrom is from moved up to the retention edge: what is older is about
// to be pruned, and a read never reaches past it.
func (p *Postgres) logReadFrom(from time.Time) time.Time {
	edge := time.Now().UTC().Add(-p.logRetention)
	if from.Before(edge) {
		return edge
	}
	return from
}

// The fleet's lines walk the at index backwards and stop at the page. Listed
// nodes walk each node's (node_id, at) index the same way, so a scoped read
// costs the page per node whatever the other nodes logged; one statement for
// both, with "every node" as a parameter, is planned once for any value and
// can use neither index well. Each node's range is written as a range of
// (node_id, at) and ordered the same way, which only that index answers
// without a sort: written as node_id = $node and ordered by time, the
// planner guesses the node holds an even share of the lines, and for a quiet
// node walks the fleet's at index back through everyone else's.
const (
	logLinesAllNodes = `SELECT id, node_id, agent_id, at, priority, unit, message, repeat FROM log_lines
WHERE at > $1 AND at <= $2 ORDER BY at DESC LIMIT $3`
	logLinesListedNodes = `SELECT line.id, line.node_id, line.agent_id, line.at, line.priority, line.unit, line.message, line.repeat
FROM unnest($4::text[]) AS node(id) CROSS JOIN LATERAL (
    SELECT id, node_id, agent_id, at, priority, unit, message, repeat FROM log_lines
    WHERE (log_lines.node_id, at) > (node.id, $1) AND (log_lines.node_id, at) <= (node.id, $2)
    ORDER BY log_lines.node_id DESC, at DESC LIMIT $3
) AS line
ORDER BY line.at DESC LIMIT $3`
)

// LogLines returns lines after from and up to to, newest first, for the nodes
// in allowed, or every node when allowed is nil.
func (p *Postgres) LogLines(ctx context.Context, allowed map[string]bool, from, to time.Time, limit int) ([]domain.LogLine, error) {
	items := []domain.LogLine{}
	from = p.logReadFrom(from)
	if allowed != nil && len(allowed) == 0 || !from.Before(to) {
		return items, nil
	}
	statement, arguments := logLinesAllNodes, []any{from, to, limit}
	if allowed != nil {
		statement, arguments = logLinesListedNodes, append(arguments, slices.Collect(maps.Keys(allowed)))
	}
	err := p.logRead(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, statement, arguments...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line domain.LogLine
			var priority int16
			var repeat int32
			if err := rows.Scan(&line.ID, &line.NodeID, &line.AgentID, &line.At, &priority, &line.Unit, &line.Message, &repeat); err != nil {
				return err
			}
			line.Priority, line.Repeat = int(priority), int(repeat)
			items = append(items, line)
		}
		return rows.Err()
	})
	return items, err
}

// logCounterBuckets is about how many buckets a counts read returns per node,
// whatever the range, so a fortnight costs the reader what an hour does.
const logCounterBuckets = 240

// LogCounters returns each node's counts between from and to, oldest first,
// summed into buckets of at least a minute.
func (p *Postgres) LogCounters(ctx context.Context, allowed map[string]bool, from, to time.Time) ([]domain.LogCounters, error) {
	items := []domain.LogCounters{}
	from = p.logReadFrom(from)
	if allowed != nil && len(allowed) == 0 || !from.Before(to) {
		return items, nil
	}
	bucket := max(to.Sub(from)/logCounterBuckets, time.Minute).Truncate(time.Minute)
	sums := make([]string, 0, len(logCountColumns)+1)
	for _, column := range append(append([]string{}, logCountColumns...), "dropped") {
		sums = append(sums, "sum("+column+")::bigint")
	}
	where, arguments := "", []any{from.Truncate(time.Minute), to, bucket.Seconds()}
	if allowed != nil {
		where, arguments = "node_id = ANY($4) AND ", append(arguments, slices.Collect(maps.Keys(allowed)))
	}
	statement := `SELECT node_id, date_bin(make_interval(secs => $3), minute, timestamptz '1970-01-01') AS bucket, ` + strings.Join(sums, ", ") + `
FROM log_counts WHERE ` + where + `minute >= $1 AND minute < $2
GROUP BY 1, 2 ORDER BY 2, 1`
	err := p.logRead(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, statement, arguments...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var window domain.LogCounters
			values := make([]int64, len(logCountColumns)+1)
			targets := []any{&window.NodeID, &window.From}
			for index := range values {
				targets = append(targets, &values[index])
			}
			if err := rows.Scan(targets...); err != nil {
				return err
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
		return rows.Err()
	})
	return items, err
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
	if _, err := p.pool.Exec(ctx, `DELETE FROM log_flushes WHERE at < $1`, cutoff); err != nil {
		return fmt.Errorf("pruning log batches: %w", err)
	}
	return nil
}
