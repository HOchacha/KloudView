package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// aDRSheet is one snapshot day: the groups as they stood, each with the
// verdict it carried at the moment the snapshot was taken.
func aDRSheet(date string, generatedAt time.Time, verdicts map[string]domain.ReadinessVerdict) DRSheet {
	sheet := DRSheet{
		Date: date, Timezone: "Asia/Seoul", GeneratedAt: generatedAt,
		Status: domain.SheetGenerated, Groups: []DRSheetGroup{},
	}
	for _, groupID := range []string{"pg-1", "pg-2", "pg-3"} {
		verdict, judged := verdicts[groupID]
		status := ReadinessEvaluated
		if !judged {
			verdict, status = domain.ReadinessUnknown, ReadinessAwaitingEvaluation
		}
		sheet.Groups = append(sheet.Groups, DRSheetGroup{
			Status: status,
			Readiness: domain.GroupReadiness{
				GroupID: groupID, GroupName: "Group " + groupID, Verdict: verdict,
				EvaluatedAt: generatedAt, Since: generatedAt,
				Events: []domain.EventReadiness{}, NotChecked: []domain.ReadinessUnchecked{},
			},
		})
	}
	return sheet
}

func openDRSheets(t *testing.T) *PostgresDRSheets {
	t.Helper()
	database, err := OpenPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return database.DRSheets()
}

// A confirmed day is the signed record of that day. Nothing rewrites it, and
// the write is refused rather than quietly ignored.
func TestADRSheetIsNeverRewrittenOnceConfirmed(t *testing.T) {
	sheets := openDRSheets(t)
	ctx := context.Background()
	taken := time.Now().UTC().Truncate(time.Microsecond)
	first := aDRSheet("2026-12-28", taken, map[string]domain.ReadinessVerdict{"pg-1": domain.ReadinessNeedsWork})
	if err := sheets.SaveDRSheet(ctx, first); err != nil {
		t.Fatal(err)
	}
	confirmation := domain.JudgementConfirmation{By: "sujin", At: taken.Add(time.Minute), Note: "확인"}
	if err := sheets.ConfirmDRSheet(ctx, "2026-12-28", taken, confirmation); err != nil {
		t.Fatal(err)
	}
	again := aDRSheet("2026-12-28", taken.Add(time.Hour), map[string]domain.ReadinessVerdict{"pg-1": domain.ReadinessReady})
	if err := sheets.SaveDRSheet(ctx, again); !errors.Is(err, ErrReadinessSheetConfirmed) {
		t.Fatalf("rewriting a confirmed day = %v, want ErrReadinessSheetConfirmed", err)
	}
	stored, found, err := sheets.DRSheet(ctx, "2026-12-28")
	if err != nil || !found {
		t.Fatalf("reading the day back = %v %v", found, err)
	}
	if !stored.GeneratedAt.Equal(taken) || stored.Groups[0].Readiness.Verdict != domain.ReadinessNeedsWork {
		t.Fatalf("the confirmed day now reads %+v, want the judgement that was signed", stored)
	}
	if stored.Confirmation == nil || stored.Confirmation.By != "sujin" || stored.Confirmation.Note != "확인" {
		t.Fatalf("the confirmation reads %+v", stored.Confirmation)
	}
	if len(stored.Groups) != 3 || stored.Groups[2].Status != ReadinessAwaitingEvaluation {
		t.Fatalf("the stored groups are %+v, want each group with the status it had", stored.Groups)
	}
}

// A signature stands behind one snapshot of a day. A day taken again since the
// reader read it is a snapshot they never saw, and the version is tested by the
// write itself rather than read beforehand.
func TestADRSheetConfirmationSignsTheVersionItWasShown(t *testing.T) {
	sheets := openDRSheets(t)
	ctx := context.Background()
	taken := time.Now().UTC().Truncate(time.Microsecond)
	confirmation := domain.JudgementConfirmation{By: "sujin", At: taken}
	if err := sheets.ConfirmDRSheet(ctx, "2026-12-28", taken, confirmation); !errors.Is(err, ErrReadinessSheetMissing) {
		t.Fatalf("confirming a day nobody took = %v, want ErrReadinessSheetMissing", err)
	}
	if err := sheets.SaveDRSheet(ctx, aDRSheet("2026-12-28", taken, nil)); err != nil {
		t.Fatal(err)
	}
	stale := taken.Add(-time.Hour)
	if err := sheets.ConfirmDRSheet(ctx, "2026-12-28", stale, confirmation); !errors.Is(err, ErrReadinessSheetChanged) {
		t.Fatalf("confirming a snapshot that moved = %v, want ErrReadinessSheetChanged", err)
	}
	if stored, _, _ := sheets.DRSheet(ctx, "2026-12-28"); stored.Confirmation != nil {
		t.Fatalf("a refused confirmation was written anyway: %+v", stored.Confirmation)
	}
	if err := sheets.ConfirmDRSheet(ctx, "2026-12-28", taken, confirmation); err != nil {
		t.Fatalf("confirming the snapshot that was read = %v", err)
	}
	if err := sheets.ConfirmDRSheet(ctx, "2026-12-28", taken, confirmation); !errors.Is(err, ErrReadinessSheetConfirmed) {
		t.Fatalf("confirming twice = %v, want ErrReadinessSheetConfirmed", err)
	}
}

// A day that could not be taken holds no judgement to stand behind, and
// signing it off would freeze it as untakeable: nothing rewrites a confirmed
// day, so the day could never be taken again.
func TestADRSheetThatFailedCannotBeConfirmed(t *testing.T) {
	sheets := openDRSheets(t)
	ctx := context.Background()
	taken := time.Now().UTC().Truncate(time.Microsecond)
	failed := aDRSheet("2026-12-28", taken, nil)
	failed.Status, failed.FailureReason, failed.Groups = domain.SheetFailed, "the verdicts could not be read", []DRSheetGroup{}
	if err := sheets.SaveDRSheet(ctx, failed); err != nil {
		t.Fatal(err)
	}
	err := sheets.ConfirmDRSheet(ctx, "2026-12-28", taken, domain.JudgementConfirmation{By: "sujin", At: taken})
	if !errors.Is(err, ErrReadinessSheetFailed) {
		t.Fatalf("confirming a failed day = %v, want ErrReadinessSheetFailed", err)
	}
	// And a failed day is taken again: its own refusal must not lock it.
	if err := sheets.SaveDRSheet(ctx, aDRSheet("2026-12-28", taken.Add(time.Hour), nil)); err != nil {
		t.Fatalf("taking a failed day again = %v", err)
	}
}

// The list screen reads a month of days at a time and never shows a finding,
// so it reads each group's verdict and leaves the snapshots in the database.
func TestTheDRSheetListCarriesEachGroupsVerdictWithoutItsFindings(t *testing.T) {
	sheets := openDRSheets(t)
	ctx := context.Background()
	taken := time.Now().UTC().Truncate(time.Microsecond)
	if err := sheets.SaveDRSheet(ctx, aDRSheet("2026-12-27", taken.Add(-24*time.Hour), map[string]domain.ReadinessVerdict{
		"pg-1": domain.ReadinessNeedsWork, "pg-2": domain.ReadinessNotRecoverable, "pg-3": domain.ReadinessNeedsWork,
	})); err != nil {
		t.Fatal(err)
	}
	if err := sheets.SaveDRSheet(ctx, aDRSheet("2026-12-28", taken, map[string]domain.ReadinessVerdict{
		"pg-1": domain.ReadinessNeedsWork,
	})); err != nil {
		t.Fatal(err)
	}
	days, err := sheets.ListDRSheets(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].Date != "2026-12-28" || days[1].Date != "2026-12-27" {
		t.Fatalf("the days listed are %+v, want the newest first", days)
	}
	if len(days[0].Groups) != 0 {
		t.Fatalf("the list carried %d snapshots, want none", len(days[0].Groups))
	}
	counted := map[domain.ReadinessVerdict]int{}
	for _, judged := range days[0].Verdicts {
		counted[judged.Verdict]++
	}
	if counted[domain.ReadinessNeedsWork] != 1 || counted[domain.ReadinessUnknown] != 2 {
		t.Fatalf("the newest day tallies %+v, want one needs-work and the two unjudged groups as unknown", counted)
	}
	if len(days[1].Verdicts) != 3 {
		t.Fatalf("the older day tallies %+v, want one entry per group", days[1].Verdicts)
	}
}
