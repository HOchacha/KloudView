package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// aJudgedDay is one day on record, with no rows: this is about the columns the
// confirming write tests, not about what the day found.
func aJudgedDay(date string, generatedAt time.Time) domain.JudgementSheet {
	return domain.JudgementSheet{
		Date: date, From: "2026-12-22T09:00+09:00", To: "2026-12-23T09:00+09:00",
		Timezone: "Asia/Seoul", GeneratedAt: generatedAt,
		Status: domain.SheetGenerated, Rows: []domain.JudgementRow{},
	}
}

// waitForABlockedStatement waits until something in this database is waiting on
// a lock, so the race below runs in a known order instead of on a sleep.
func waitForABlockedStatement(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := context.Background()
	watcher, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close(ctx)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var blocked int
		if err := watcher.QueryRow(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND state = 'active' AND wait_event_type = 'Lock'`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no statement is waiting on a lock, so the race never happened")
		}
	}
}

// A confirmation waits for the row while a regeneration holds it, so the write
// tests a day it was never shown. The reason it gives has to be that day: read
// alongside the write, the day still reads as the generated, unsigned day the
// statement began with, and a refusal built from that tells the person on duty
// their day is already signed off when nobody has signed anything.
func TestARefusedConfirmationNamesTheDayTheWriteMet(t *testing.T) {
	ctx := context.Background()
	databaseURL := pgtest.Fresh(t)
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	sheets := database.Sheets()
	date, version := "2026-12-23", time.Now().UTC().Truncate(time.Microsecond)
	if err := sheets.SaveJudgementSheet(ctx, aJudgedDay(date, version)); err != nil {
		t.Fatal(err)
	}

	// The regeneration takes the row first and keeps it.
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	regeneration, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer regeneration.Rollback(ctx)
	if _, err := regeneration.Exec(ctx, `SELECT 1 FROM judgement_sheets WHERE sheet_date = $1::date FOR UPDATE`, date); err != nil {
		t.Fatal(err)
	}

	// The person on duty signs the day they read, and the write waits.
	refused := make(chan error, 1)
	go func() {
		refused <- sheets.ConfirmJudgementSheet(ctx, date, version,
			domain.JudgementConfirmation{By: "duty", At: time.Now().UTC(), Note: "야간 점검 확인"})
	}()
	waitForABlockedStatement(t, databaseURL)

	// The day is judged again while that write waits, and this time it could
	// not be judged at all.
	if _, err := regeneration.Exec(ctx, `
UPDATE judgement_sheets SET status = $2, failure_reason = $3, generated_at = $4, payload = '{"rows":[]}'::jsonb
WHERE sheet_date = $1::date`, date, domain.SheetFailed, "the metric history could not be read", version.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := regeneration.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-refused; !errors.Is(err, ErrSheetFailed) {
		t.Fatalf("confirming a day that failed while the write waited -> %v, want %v", err, ErrSheetFailed)
	}
	stored, found, err := sheets.JudgementSheet(ctx, date)
	if err != nil || !found {
		t.Fatalf("reading the day back -> %v, found %v", err, found)
	}
	if stored.Confirmation != nil {
		t.Fatalf("a day nobody read was signed off: %+v", stored.Confirmation)
	}
}
