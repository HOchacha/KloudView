package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// A period read that runs past its statement timeout stops and says so,
// rather than holding a connection the saves need for as long as it takes.
func TestPeriodMetricsStopsAtTheStatementTimeout(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	previous := periodMetricsTimeout
	periodMetricsTimeout = 200 * time.Millisecond
	t.Cleanup(func() { periodMetricsTimeout = previous })

	// A lock the read waits on stands in for a read that is slow.
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	lock, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, `LOCK TABLE metric_rollup IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	_, err = database.PeriodMetrics(read, []string{"node-01"}, now.Add(-24*time.Hour), now, nil)
	if !errors.Is(err, ErrPeriodMetricsTimeout) {
		t.Fatalf("a read past its timeout returned %v, want ErrPeriodMetricsTimeout", err)
	}
}
