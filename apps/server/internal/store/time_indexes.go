package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// timeIndexes are plain btree indexes on the metric tables' time columns.
// Pruning and the rollup sweep select by time alone; without these the
// planner walks the whole primary key, which leads with resource_id, for every
// six-hour chunk. The BRIN indexes stop narrowing anything once deleted space
// is reused and rows land out of time order.
//
// They are a background schema step, not a numbered migration. Migrations run
// in one transaction at startup, and a plain CREATE INDEX would hold every save
// for as long as the build takes; CREATE INDEX CONCURRENTLY cannot run inside
// a transaction at all. Nothing depends on them existing: until the build
// finishes, pruning and the sweep take the slower plans they always had.
var timeIndexes = []struct{ name, table, column string }{
	{"metric_samples_sampled_at", "metric_samples", "sampled_at"},
	{"metric_rollup_bucket_start", "metric_rollup", "bucket_start"},
}

// timeIndexLock is the advisory lock a server holds while it checks and builds
// the time indexes, so two servers overlapping during a deploy do not both
// build. Distinct from the migration lock, which is transaction-scoped.
const timeIndexLock = 1263292750

// timeIndexBuildMemory is the sort memory of the build session only. The
// server's default (64 MB) sends a sort of hundreds of millions of timestamps
// to disk in many runs; this is set on the build's own connection and goes
// away with it.
const timeIndexBuildMemory = "1GB"

// EnsureTimeIndexes builds whichever time index is missing, and drops and
// rebuilds one an interrupted build left invalid. It returns busy when another
// session holds the build lock, so the caller can try again later rather than
// wait on it.
func (p *Postgres) EnsureTimeIndexes(ctx context.Context) (busy bool, err error) {
	// A connection of its own rather than one from the pool: the session lock
	// and the memory setting end with it, whatever happens to the build.
	conn, err := pgx.ConnectConfig(ctx, p.pool.Config().ConnConfig.Copy())
	if err != nil {
		return false, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, timeIndexLock).Scan(&locked); err != nil {
		return false, err
	}
	if !locked {
		return true, nil
	}
	for _, index := range timeIndexes {
		// NULL when the index does not exist.
		var valid *bool
		if err := conn.QueryRow(ctx, `SELECT (SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1))`, index.name).Scan(&valid); err != nil {
			return false, err
		}
		if valid != nil && *valid {
			continue
		}
		if valid != nil {
			slog.Warn("index left invalid by an interrupted build; dropping it to rebuild", "index", index.name)
			if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+index.name); err != nil {
				return false, fmt.Errorf("dropping invalid index %s: %w", index.name, err)
			}
		}
		if _, err := conn.Exec(ctx, `SET maintenance_work_mem = '`+timeIndexBuildMemory+`'`); err != nil {
			return false, err
		}
		started := time.Now()
		slog.Info("index build started", "index", index.name)
		if _, err := conn.Exec(ctx, fmt.Sprintf(`CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s (%s)`, index.name, index.table, index.column)); err != nil {
			return false, fmt.Errorf("building index %s: %w", index.name, err)
		}
		slog.Info("index build finished", "index", index.name, "duration", time.Since(started).Round(time.Millisecond))
	}
	return false, nil
}
