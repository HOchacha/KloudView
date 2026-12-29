package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// aReadiness is one group judged, as the evaluation job hands it to the store:
// one finding under one item of one event, the rest ready. The figures and the
// evidence times are arguments, because what this store has to get right is
// that neither of them is a change.
func aReadiness(groupID string, evaluatedAt time.Time, verdict domain.ReadinessVerdict, code, subject string, sizeBytes int64, observedAt time.Time) domain.GroupReadiness {
	finding := domain.ReadinessFinding{
		Code: code, Event: domain.EventServerFailure, Item: domain.ItemIntegrity, Verdict: verdict,
		Subject: subject, Reason: "the newest copy is smaller than the ones before it",
		Figures: map[string]int64{"sizeBytes": sizeBytes}, NextStep: "read the copy back",
		Basis: []domain.ReadinessBasis{{}},
		Evidence: []domain.ReadinessEvidence{{
			Kind: domain.EvidenceCopy, NodeID: "node-1", Name: "pgbackrest main",
			ObservedAt: &observedAt,
		}},
	}
	group := domain.GroupReadiness{
		GroupID: groupID, GroupName: "Core banking", EvaluatedAt: evaluatedAt,
		Verdict: verdict, Events: []domain.EventReadiness{}, NotChecked: []domain.ReadinessUnchecked{},
	}
	for _, event := range domain.RecoveryEvents {
		judged := domain.EventReadiness{Event: event, Verdict: domain.ReadinessReady, Items: []domain.ItemReadiness{}}
		for _, item := range domain.EventItems[event] {
			answer := domain.ItemReadiness{Item: item, Verdict: domain.ReadinessReady, Findings: []domain.ReadinessFinding{}}
			if event == domain.EventServerFailure && item == domain.ItemIntegrity {
				answer.Verdict, answer.Findings = verdict, []domain.ReadinessFinding{finding}
				judged.Verdict = verdict
			}
			judged.Items = append(judged.Items, answer)
		}
		group.Events = append(group.Events, judged)
	}
	return group
}

// openReadiness is a fresh database and its readiness store.
func openReadiness(t *testing.T) (*Postgres, *PostgresReadiness, string) {
	t.Helper()
	databaseURL := pgtest.Fresh(t)
	database, err := OpenPostgres(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return database, database.Readiness(), databaseURL
}

// readinessHistory is what the change table holds for one group, newest first.
// There is no read route for it: a duration is read from it by whatever shows
// a group's verdict, so a test reads it the same way.
func readinessHistory(t *testing.T, databaseURL, groupID string) []domain.GroupReadiness {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT at, verdict, signature, readiness FROM dr_readiness_changes WHERE group_id = $1 ORDER BY at DESC`, groupID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	changes := []domain.GroupReadiness{}
	for rows.Next() {
		var change domain.GroupReadiness
		var document []byte
		if err := rows.Scan(&change.Since, &change.Verdict, &change.Signature, &document); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(document, &change); err != nil {
			t.Fatal(err)
		}
		changes = append(changes, change)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return changes
}

// A verdict is only worth anything with "since when" beside it, and since when
// is the one thing a restart would lose.
func TestAGroupsReadinessHistorySurvivesARestart(t *testing.T) {
	database, readiness, databaseURL := openReadiness(t)
	ctx := context.Background()
	first := time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Hour)
	second := first.Add(time.Hour)

	saved, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", first, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, first))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Changed || saved.Before != "" {
		t.Fatalf("the first verdict of a group = %+v, want a change with nothing before it", saved)
	}
	worse := aReadiness("pg-1", second, domain.ReadinessNotRecoverable, "coverage.data-path-uncovered", "/var/lib/postgresql", 0, second)
	saved, err = readiness.SaveGroupReadiness(ctx, worse)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Changed || saved.Before != domain.ReadinessNeedsWork {
		t.Fatalf("a group getting worse = %+v, want a change from needs-work", saved)
	}
	database.Close()

	reopened, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	rows, err := reopened.Readiness().GroupReadinessRows(ctx, []string{"pg-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Verdict != domain.ReadinessNotRecoverable {
		t.Fatalf("after a restart the group reads %+v", rows)
	}
	if !rows[0].Since.Equal(second) {
		t.Fatalf("since = %s, want the moment the verdict last moved, %s", rows[0].Since, second)
	}
	if len(rows[0].Events) != len(domain.RecoveryEvents) {
		t.Fatalf("the stored readiness lost its events: %+v", rows[0].Events)
	}
	changes := readinessHistory(t, databaseURL, "pg-1")
	if len(changes) != 2 || changes[0].Verdict != domain.ReadinessNotRecoverable || changes[1].Verdict != domain.ReadinessNeedsWork {
		t.Fatalf("the history after a restart = %+v, want both verdicts newest first", changes)
	}
}

// A byte count and a reading time move on every round. If either moved the
// signature, every group would read "since a few seconds ago" and nobody could
// tell how long a group had been in trouble.
func TestTheReadinessSignatureDoesNotMoveWhenOnlyAByteCountOrATimeMoves(t *testing.T) {
	_, readiness, databaseURL := openReadiness(t)
	ctx := context.Background()
	first := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	saved, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", first, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, first))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Changed {
		t.Fatal("the first verdict of a group is a change")
	}
	later := first.Add(30 * time.Minute)
	again, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", later, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 999, later))
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed {
		t.Fatal("a bigger byte count and a later reading read as the group having changed")
	}
	if !again.Readiness.Since.Equal(first) {
		t.Fatalf("since = %s, want the first reading %s", again.Readiness.Since, first)
	}
	if again.Readiness.Signature != saved.Readiness.Signature {
		t.Fatalf("the signature moved from %s to %s", saved.Readiness.Signature, again.Readiness.Signature)
	}
	if !again.Readiness.EvaluatedAt.Equal(later) {
		t.Fatalf("evaluatedAt = %s, want the latest reading %s: a reader has to know the verdict is current", again.Readiness.EvaluatedAt, later)
	}
	if changes := readinessHistory(t, databaseURL, "pg-1"); len(changes) != 1 {
		t.Fatalf("%d change rows for one state, want 1", len(changes))
	}
}

// Each finding carries when it was first true, because "this has been wrong
// since Tuesday" is what an operator acts on.
func TestAReadinessFindingKeepsTheTimeItWasFirstTrue(t *testing.T) {
	_, readiness, _ := openReadiness(t)
	ctx := context.Background()
	first := time.Now().UTC().Truncate(time.Microsecond).Add(-3 * time.Hour)
	if _, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", first, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, first)); err != nil {
		t.Fatal(err)
	}
	later := first.Add(2 * time.Hour)
	// The same finding, with the group now worse for another reason.
	next := aReadiness("pg-1", later, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 50, later)
	next.Verdict = domain.ReadinessNotRecoverable
	saved, err := readiness.SaveGroupReadiness(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	found := readinessFindingNamed(t, saved.Readiness, "integrity.size-drop")
	if found.Since == nil || !found.Since.Equal(first) {
		t.Fatalf("the finding says since %v, want the first time it was true, %s", found.Since, first)
	}
}

// A finding nobody has seen before is true from now, not from whenever the
// group last changed.
func TestANewReadinessFindingIsTrueFromNow(t *testing.T) {
	_, readiness, _ := openReadiness(t)
	ctx := context.Background()
	first := time.Now().UTC().Truncate(time.Microsecond).Add(-3 * time.Hour)
	if _, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", first, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, first)); err != nil {
		t.Fatal(err)
	}
	later := first.Add(time.Hour)
	saved, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", later, domain.ReadinessNotRecoverable, "coverage.data-path-uncovered", "/var/lib/postgresql", 0, later))
	if err != nil {
		t.Fatal(err)
	}
	found := readinessFindingNamed(t, saved.Readiness, "coverage.data-path-uncovered")
	if found.Since == nil || !found.Since.Equal(later) {
		t.Fatalf("a finding first seen now says since %v, want %s", found.Since, later)
	}
}

func readinessFindingNamed(t *testing.T, group domain.GroupReadiness, code string) domain.ReadinessFinding {
	t.Helper()
	for _, event := range group.Events {
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				if finding.Code == code {
					return finding
				}
			}
		}
	}
	t.Fatalf("no finding %s in %+v", code, group)
	return domain.ReadinessFinding{}
}

// A group that has flapped a hundred times holds a hundred changes and no
// more: the list is the times its readiness was different, not a sample log.
func TestAGroupsReadinessHistoryIsCappedAtTheNewest(t *testing.T) {
	_, readiness, databaseURL := openReadiness(t)
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Microsecond).Add(-200 * time.Minute)
	verdicts := []domain.ReadinessVerdict{domain.ReadinessNeedsWork, domain.ReadinessNotRecoverable}
	for round := range domain.MaxReadinessHistory + 5 {
		at := start.Add(time.Duration(round) * time.Minute)
		if _, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", at, verdicts[round%2], "integrity.size-drop", "pgbackrest main", 100, at)); err != nil {
			t.Fatal(err)
		}
	}
	changes := readinessHistory(t, databaseURL, "pg-1")
	if len(changes) != domain.MaxReadinessHistory {
		t.Fatalf("%d change rows, want the cap of %d", len(changes), domain.MaxReadinessHistory)
	}
	newest := start.Add(time.Duration(domain.MaxReadinessHistory+4) * time.Minute)
	if !changes[0].Since.Equal(newest) {
		t.Fatalf("the newest change is at %s, want %s: the oldest are the ones to drop", changes[0].Since, newest)
	}
}

// A deleted group's verdict goes with it. A verdict for a group nobody can
// name is a row nothing will ever read and a name nobody deleted.
func TestADeletedGroupsVerdictGoesWithIt(t *testing.T) {
	_, readiness, databaseURL := openReadiness(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", now, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, now)); err != nil {
		t.Fatal(err)
	}
	if err := readiness.DeleteGroupReadiness(ctx, "pg-1"); err != nil {
		t.Fatal(err)
	}
	rows, err := readiness.GroupReadinessRows(ctx, []string{"pg-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("a deleted group still reads %+v", rows)
	}
	if changes := readinessHistory(t, databaseURL, "pg-1"); len(changes) != 0 {
		t.Fatalf("a deleted group keeps %d changes", len(changes))
	}
}

// A server with no database still answers the readiness routes, and says the
// same things about a change as the database does.
func TestMemoryReadinessAnswersTheSameAndKeepsNoHistory(t *testing.T) {
	readiness := NewMemoryReadiness()
	ctx := context.Background()
	first := time.Now().UTC().Add(-time.Hour)
	saved, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", first, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 100, first))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Changed || saved.Before != "" {
		t.Fatalf("the first verdict in memory = %+v", saved)
	}
	later := first.Add(time.Minute)
	again, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", later, domain.ReadinessNeedsWork, "integrity.size-drop", "pgbackrest main", 7, later))
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed || !again.Readiness.Since.Equal(first) {
		t.Fatalf("memory read a byte count as a change: %+v", again)
	}
	rows, err := readiness.GroupReadinessRows(ctx, []string{"pg-1", "pg-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].GroupID != "pg-1" {
		t.Fatalf("memory rows = %+v, want the one group it holds", rows)
	}
	if err := readiness.DeleteGroupReadiness(ctx, "pg-1"); err != nil {
		t.Fatal(err)
	}
	if rows, _ := readiness.GroupReadinessRows(ctx, []string{"pg-1"}); len(rows) != 0 {
		t.Fatalf("a deleted group still reads %+v in memory", rows)
	}
}
