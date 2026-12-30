package store

import (
	"context"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

func TestOneGroupIsReadOffEachDayWithoutTheOthers(t *testing.T) {
	ctx, sheets := context.Background(), openDRSheets(t)
	rto := 30
	at := time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC)
	for index, date := range []string{"2026-12-01", "2026-12-02", "2026-12-04"} {
		sheet := aDRSheet(date, at.AddDate(0, 0, index), map[string]domain.ReadinessVerdict{"pg-1": domain.ReadinessNeedsWork})
		sheet.Groups[0].Readiness.Target = &domain.RecoveryTarget{GroupName: "Ledger", RTOMinutes: &rto}
		sheet.Groups[0].Readiness.Events = []domain.EventReadiness{
			{Event: domain.EventServerFailure, Verdict: domain.ReadinessReady}, {Event: domain.EventSiteDisaster, Verdict: domain.ReadinessNeedsWork}}
		if err := sheets.SaveDRSheet(ctx, sheet); err != nil {
			t.Fatal(err)
		}
	}
	days, err := sheets.GroupDRSheetDays(ctx, "pg-1", "2026-12-02", "2026-12-04")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].Date != "2026-12-02" || days[1].Date != "2026-12-04" {
		t.Fatalf("days = %+v", days)
	}
	line := days[0].Group
	if line == nil || line.Status != ReadinessEvaluated || line.Verdict != domain.ReadinessNeedsWork || *line.Target.RTOMinutes != 30 ||
		len(line.Events) != 2 || line.Events[1].Event != domain.EventSiteDisaster || line.Events[1].Verdict != domain.ReadinessNeedsWork {
		t.Fatalf("the group's line = %+v", line)
	}
	if waiting, _ := sheets.GroupDRSheetDays(ctx, "pg-2", "2026-12-02", "2026-12-02"); waiting[0].Group.Status != ReadinessAwaitingEvaluation {
		t.Fatalf("a group nobody had judged reads %+v", waiting[0].Group)
	}
	if other, _ := sheets.GroupDRSheetDays(ctx, "pg-9", "2026-12-02", "2026-12-02"); len(other) != 1 || other[0].Group != nil {
		t.Fatalf("a group the day does not hold reads %+v", other)
	}
}

func TestAGroupsChangesOverAPeriodSayWhatWasInForceAndWhatMayBeGone(t *testing.T) {
	ctx := context.Background()
	_, readiness, _ := openReadiness(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	save := func(moment time.Time, verdict domain.ReadinessVerdict, subject string) {
		t.Helper()
		if _, err := readiness.SaveGroupReadiness(ctx, aReadiness("pg-1", moment, verdict, "copy.failed", subject, 1, moment)); err != nil {
			t.Fatal(err)
		}
	}
	save(at, domain.ReadinessReady, "a")
	save(at.Add(24*time.Hour), domain.ReadinessNeedsWork, "b")
	save(at.Add(48*time.Hour), domain.ReadinessUnknown, "c")
	history, err := readiness.GroupReadinessHistory(ctx, "pg-1", at.Add(12*time.Hour), at.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if history.Before == nil || !history.Before.At.Equal(at) || len(history.Changes) != 1 || history.Changes[0].Verdict != domain.ReadinessNeedsWork {
		t.Fatalf("history = %+v", history)
	}
	if history.Full || !history.KeptSince.Equal(at) {
		t.Fatalf("three changes read as a history that was cut: %+v", history)
	}
	for index := range domain.MaxReadinessHistory {
		save(at.Add(72*time.Hour+time.Duration(index)*time.Minute), []domain.ReadinessVerdict{domain.ReadinessReady, domain.ReadinessUnknown}[index%2], "d")
	}
	cut, err := readiness.GroupReadinessHistory(ctx, "pg-1", at, at.Add(48*time.Hour))
	if err != nil || !cut.Full || !cut.KeptSince.After(at.Add(48*time.Hour)) || len(cut.Changes) != 0 {
		t.Fatalf("a history whose old changes were dropped = %+v, %v", cut, err)
	}
	if none, err := readiness.GroupReadinessHistory(ctx, "pg-none", at, at.Add(time.Hour)); err != nil || none.KeptSince != nil {
		t.Fatalf("a group nobody judged = %+v, %v", none, err)
	}
}

func TestEveryDrillUpToAMomentIsReadNotTheNewestFifty(t *testing.T) {
	ctx := context.Background()
	database, err := OpenPostgres(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, drills := range []interface {
		SaveDrill(context.Context, domain.DrillRecord) (domain.DrillRecord, error)
		DrillsUpTo(context.Context, string, time.Time) ([]domain.DrillRecord, error)
	}{database.Drills(), NewMemoryDrills()} {
		for index := range drillsPerGroup + 5 {
			started := at.AddDate(0, 0, index)
			if _, err := drills.SaveDrill(ctx, domain.DrillRecord{ID: started.Format("drill-0102"), GroupID: "g", NodeID: "n",
				Drill: "d", Tool: "t", Status: domain.DrillRefused, StartedAt: started, FinishedAt: &started, ReceivedAt: started}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := drills.DrillsUpTo(ctx, "g", at.AddDate(0, 0, drillsPerGroup+4))
		if err != nil || len(got) != drillsPerGroup+4 || !got[len(got)-1].StartedAt.Equal(at) {
			t.Fatalf("%d drills, %v", len(got), err)
		}
	}
}

func TestARunKeepsTheTargetItWasStartedUnder(t *testing.T) {
	ctx, runs, _ := openRuns(t)
	rto := 30
	run := aRun("run-target", "node-1", domain.RunSucceeded, aMoment(-time.Hour))
	run.GroupID, run.Target = "g", &domain.RecoveryTarget{GroupName: "Ledger", RTOMinutes: &rto}
	if err := runs.CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	stored, _, err := runs.Run(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected := stored.UpdatedAt
	stored.UpdatedAt = expected.Add(time.Second)
	if err := runs.SaveRun(ctx, stored, expected, nil, nil); err != nil {
		t.Fatal(err)
	}
	if read, _, err := runs.Run(ctx, run.ID); err != nil || read.Target == nil || *read.Target.RTOMinutes != 30 {
		t.Fatalf("the target came back as %+v, %v", read.Target, err)
	}
}
