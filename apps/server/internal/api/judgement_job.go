package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const (
	// sheetGrace is how long after an inspection period ends the sheet for it
	// is built. A sample may arrive late, and a day judged at 09:00 sharp
	// would count the last minutes of it as uncollected.
	sheetGrace = 5 * time.Minute
	// sheetBackfillDays is how far back the job looks for a day it never
	// judged, so a server down over a long weekend judges the days it missed
	// when it comes back. Further back than this is a POST per date.
	sheetBackfillDays = 7
	// sheetRetryWindow is how long a day that could not be judged is tried
	// again on each pass. After it the failure stands on the list with its
	// reason until someone asks for the day again.
	sheetRetryWindow = 24 * time.Hour
)

// BuildJudgementSheets keeps the site's sheets up to date: on start, and then
// on every pass, it judges each inspection day it has no sheet for. A day it
// already judged is left alone, so a restart mid-way judges that day once.
//
// It waits for the single period-read slot rather than giving up on it: a day
// skipped is a day with no judgement, and nothing would say so afterwards.
func (s *Server) BuildJudgementSheets(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		s.buildMissingSheets(ctx, time.Now().UTC())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// buildMissingSheets judges every day in the backfill window with no sheet,
// oldest first: a day's verdict reads the day before it, so the days have to
// be judged in the order they happened.
func (s *Server) buildMissingSheets(ctx context.Context, now time.Time) {
	if s.sheets == nil || s.periodMetrics == nil {
		return
	}
	latest := s.judgementDateAt(now.Add(-sheetGrace))
	dates := []string{latest}
	for range sheetBackfillDays - 1 {
		dates = append([]string{previousJudgementDate(dates[0])}, dates...)
	}
	for _, date := range dates {
		if ctx.Err() != nil {
			return
		}
		if !s.sheetWanted(ctx, date, now) {
			continue
		}
		s.buildOneSheet(ctx, date, now)
	}
}

// sheetWanted says whether the day still needs judging: no sheet at all, or
// one that failed recently enough to be worth another try. A confirmed sheet
// is never rebuilt.
func (s *Server) sheetWanted(ctx context.Context, date string, now time.Time) bool {
	sheet, ok, err := s.sheets.JudgementSheet(ctx, date)
	if err != nil {
		slog.Warn("judgement sheet could not be read", "date", date, "error", err)
		return false
	}
	if !ok {
		return true
	}
	if sheet.Confirmed() || sheet.Status != domain.SheetFailed {
		return false
	}
	_, to, err := s.judgementPeriod(date)
	return err == nil && now.Sub(to) < sheetRetryWindow
}

// buildOneSheet judges one day and records it, failure included: a day that
// could not be judged is on the list as a failure with its reason, never as a
// day that quietly never arrived.
func (s *Server) buildOneSheet(ctx context.Context, date string, now time.Time) {
	if err := s.takeSummarySlot(ctx); err != nil {
		return
	}
	defer func() { <-s.summaryRuns }()
	started := time.Now()
	sheet, err := s.buildJudgementSheet(ctx, date, now)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		slog.Error("judgement sheet could not be built", "date", date, "error", err)
		sheet.Status, sheet.FailureReason, sheet.Rows = domain.SheetFailed, sheetFailureReason(err), []domain.JudgementRow{}
	}
	if err := s.sheets.SaveJudgementSheet(ctx, sheet); err != nil {
		if ctx.Err() == nil {
			slog.Error("judgement sheet could not be saved", "date", date, "error", err)
		}
		return
	}
	if sheet.Status == domain.SheetGenerated {
		counts := sheet.VerdictCounts()
		slog.Info("judgement sheet built", "date", date, "rows", len(sheet.Rows),
			"abnormal", counts[domain.VerdictAbnormal], "pending", counts[domain.VerdictPending],
			"duration", time.Since(started).Round(time.Second))
	}
}
