package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// MetricPeak is the highest value a reading reached in a period, and the
// start of the first rollup bucket it reached it in.
type MetricPeak struct {
	Value float64
	At    time.Time
}

// PeriodMetrics is what a period summary reads of one resource: the peak of
// every reading, and the raw samples carrying only the named readings asked
// for.
type PeriodMetrics struct {
	Peaks   map[string]MetricPeak
	Samples []domain.MetricSample
}

// ErrBeforeRawWindow is a period that starts before the raw samples of nodes
// are kept.
var ErrBeforeRawWindow = errors.New("the period starts before raw samples are kept")

// ErrPeriodMetricsTimeout is a period read cut off by periodMetricsTimeout.
var ErrPeriodMetricsTimeout = errors.New("the period took too long to read")

// periodMetricsTimeout stops each statement of a period read. A day of a
// production fleet reads in a few seconds and a week in about thirty; past
// this the read is holding a pool connection the saves need. A variable so
// a test can shorten it.
var periodMetricsTimeout = 2 * time.Minute

// periodPeaksSQL takes every reading's peak from the rollups whose bucket
// starts in the period. The array keeps the earliest bucket at that peak:
// arrays compare element by element, and the second is the bucket's negated
// start.
const periodPeaksSQL = `
SELECT m.resource_id, v.reading, max(ARRAY[v.value, -extract(epoch FROM m.bucket_start)::float8])
FROM metric_rollup m,
     LATERAL (SELECT 'cpu', m.cpu_max UNION ALL SELECT 'memory', m.memory_max UNION ALL SELECT 'disk', m.disk_max
              UNION ALL SELECT e.key, (e.value)::float8 FROM jsonb_each(m.values_max) e) v(reading, value)
WHERE m.resource_id = ANY($1) AND m.bucket_seconds = $2 AND m.bucket_start >= $3 AND m.bucket_start < $4
GROUP BY 1, 2`

// periodSamplesSQL reads the raw samples with only the named readings in $4,
// in that order, null where a sample lacks one. The value documents are most
// of a row, and a summary needs only what its rules name.
const periodSamplesSQL = `
SELECT resource_id, sampled_at, cpu, memory, disk, network_rx, network_tx,
       ARRAY(SELECT (values->k)::float8 FROM unnest($4::text[]) k)
FROM metric_samples
WHERE resource_id = ANY($1) AND sampled_at >= $2 AND sampled_at < $3
ORDER BY resource_id, sampled_at`

// PeriodMetrics reads a period of the given nodes. Peaks come from the
// rollups, which keep each bucket's peak, so a day is a minute's row per node
// rather than every sample's document. Both reads walk the primary keys,
// which lead with the resource, and are planned for this period.
func (p *Postgres) PeriodMetrics(ctx context.Context, resourceIDs []string, from, to time.Time, readings []string) (map[string]PeriodMetrics, error) {
	rawDays := min(p.retention.For(string(domain.ResourceNode)).RawDays, p.retention.For(string(domain.ResourceHypervisor)).RawDays)
	if from.Before(time.Now().UTC().AddDate(0, 0, -rawDays)) {
		return nil, fmt.Errorf("%w: %d days", ErrBeforeRawWindow, rawDays)
	}
	if readings == nil {
		readings = []string{}
	}
	items := make(map[string]PeriodMetrics, len(resourceIDs))
	for _, id := range resourceIDs {
		items[id] = PeriodMetrics{Peaks: map[string]MetricPeak{}}
	}
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d; SET LOCAL plan_cache_mode = force_custom_plan", periodMetricsTimeout.Milliseconds())); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, periodPeaksSQL, resourceIDs, p.rollupSeconds, from, to)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, reading string
			var peak []float64
			if err := rows.Scan(&id, &reading, &peak); err != nil {
				rows.Close()
				return err
			}
			items[id].Peaks[reading] = MetricPeak{Value: peak[0], At: time.Unix(int64(-peak[1]), 0).UTC()}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, periodSamplesSQL, resourceIDs, from, to, readings)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sample domain.MetricSample
			var values []*float64
			if err := rows.Scan(&sample.ResourceID, &sample.Timestamp, &sample.CPU, &sample.Memory, &sample.Disk, &sample.NetworkRx, &sample.NetworkTx, &values); err != nil {
				return err
			}
			for index, value := range values {
				if value == nil {
					continue
				}
				if sample.Values == nil {
					sample.Values = map[string]float64{}
				}
				sample.Values[readings[index]] = *value
			}
			item := items[sample.ResourceID]
			item.Samples = append(item.Samples, sample)
			items[sample.ResourceID] = item
		}
		return rows.Err()
	})
	// 57014 is query_canceled, which statement_timeout raises.
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return nil, fmt.Errorf("%w: %w", ErrPeriodMetricsTimeout, err)
	}
	return items, err
}
