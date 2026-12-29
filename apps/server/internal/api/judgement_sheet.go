package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// judgementCoverageFloor is how much of a day must have been collected for the
// day to count as collected at all. Below it the day is a collection failure
// (수집 실패), which is 판정 대기 on its own and 이상 two days running.
//
// ASSUMPTION, and the one number in the sheet the site may want to change:
// 90% of the period, measured as the gaps the daily summary finds, which it
// counts as any stretch over a minute with no sample. At the agent's
// ten-second interval a day of 90% coverage has lost about two and a half
// hours. A site that reboots its fleet during the inspection window may want
// this lower; one that expects an unbroken day may want it higher.
const judgementCoverageFloor = 0.90

// judgementSheets is where sheets are kept. A sheet is the record of a day
// that someone signs off, so there is no memory implementation: a server with
// no database keeps no sheets and says so.
type judgementSheets interface {
	SaveJudgementSheet(ctx context.Context, sheet domain.JudgementSheet) error
	JudgementSheet(ctx context.Context, date string) (domain.JudgementSheet, bool, error)
	ListJudgementSheets(ctx context.Context, limit int) ([]store.JudgementSheetSummary, error)
	ConfirmJudgementSheet(ctx context.Context, date string, generatedAt time.Time, confirmation domain.JudgementConfirmation) error
}

// What a failed day tells its readers, one line per class of failure. Every
// reader with metrics:read sees a failed sheet, and the error behind it names
// hosts, ports and connection strings, so the sheet records the class and the
// server's log keeps the error. The console holds a Korean entry for each.
const (
	sheetFailureHistory  = "the metric history could not be read"
	sheetFailureTimeout  = "the day took too long to read"
	sheetFailureInternal = "the day could not be judged"
)

// errSheetHistory marks a failure that came out of the database rather than
// out of judging: the period read, or the sheet for the day before.
var errSheetHistory = errors.New("read from the metric history")

// sheetFailureReason is the line a failed day carries for a build error.
func sheetFailureReason(err error) string {
	switch {
	case errors.Is(err, store.ErrPeriodMetricsTimeout), errors.Is(err, context.DeadlineExceeded):
		return sheetFailureTimeout
	case errors.Is(err, errSheetHistory):
		return sheetFailureHistory
	default:
		return sheetFailureInternal
	}
}

// WithJudgementSheets supplies the store judgement sheets are kept in.
// Without it the sheet endpoints answer 503: a sheet read from memory would be
// lost on the next restart, and a day's judgement is evidence.
func (s *Server) WithJudgementSheets(sheets judgementSheets) *Server {
	s.sheets = sheets
	return s
}

// judgementDateFormat is how a sheet's date is written, in the site's zone.
const judgementDateFormat = "2006-01-02"

// judgementPeriod is the inspection period a sheet's date covers: 09:00 the
// day before to 09:00 on the date itself, in the site's zone.
func (s *Server) judgementPeriod(date string) (time.Time, time.Time, error) {
	location := s.siteLocation()
	day, err := time.ParseInLocation(judgementDateFormat, date, location)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("date must be YYYY-MM-DD")
	}
	to := time.Date(day.Year(), day.Month(), day.Day(), inspectionDayStarts, 0, 0, 0, location)
	return to.AddDate(0, 0, -1).UTC(), to.UTC(), nil
}

// judgementDateAt is the date of the last inspection period to have ended at
// the given moment: the sheet the site should hold.
func (s *Server) judgementDateAt(now time.Time) string {
	local := now.In(s.siteLocation())
	end := time.Date(local.Year(), local.Month(), local.Day(), inspectionDayStarts, 0, 0, 0, s.siteLocation())
	if end.After(local) {
		end = end.AddDate(0, 0, -1)
	}
	return end.Format(judgementDateFormat)
}

// previousJudgementDate is the date of the sheet before this one.
func previousJudgementDate(date string) string {
	day, err := time.Parse(judgementDateFormat, date)
	if err != nil {
		return ""
	}
	return day.AddDate(0, 0, -1).Format(judgementDateFormat)
}

// takeSummarySlot waits for the one period read the server allows at a time.
// The sheet job waits rather than failing: a day it skipped is a day with no
// judgement.
func (s *Server) takeSummarySlot(ctx context.Context) error {
	select {
	case s.summaryRuns <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// silenceWindows are the stretches of from..to that a silence covering the
// resource was in force for, merged and in order. Expired silences are kept,
// so a past day can still be read.
func (s *Server) silenceWindows(resourceID string, from, to time.Time) [][2]time.Time {
	windows := [][2]time.Time{}
	for _, silence := range s.store.ListAlertSilences() {
		if !s.silenceCovers(silence, resourceID) {
			continue
		}
		if start, stop, ok := silence.Intersect(from, to); ok {
			windows = append(windows, [2]time.Time{start, stop})
		}
	}
	slices.SortFunc(windows, func(a, b [2]time.Time) int { return a[0].Compare(b[0]) })
	merged := [][2]time.Time{}
	for _, window := range windows {
		if last := len(merged) - 1; last >= 0 && !window[0].After(merged[last][1]) {
			if window[1].After(merged[last][1]) {
				merged[last][1] = window[1]
			}
			continue
		}
		merged = append(merged, window)
	}
	return merged
}

// silencedWhole reports whether every moment of from..to falls inside the
// windows. A breach only partly silenced is still a breach: part of it went
// unheld and nobody was told.
func silencedWhole(windows [][2]time.Time, from, to time.Time) bool {
	covered := time.Duration(0)
	for _, window := range windows {
		start, stop := window[0], window[1]
		if start.Before(from) {
			start = from
		}
		if stop.After(to) {
			stop = to
		}
		if stop.After(start) {
			covered += stop.Sub(start)
		}
	}
	return covered >= to.Sub(from)
}

// buildJudgementSheet judges one inspection day for every node and hypervisor:
// each enabled rule that reaches it, plus its collection. The caller holds the
// summary slot. Nothing here filters by who is asking; a sheet records the
// whole site and a reader sees the part their scope admits.
func (s *Server) buildJudgementSheet(ctx context.Context, date string, now time.Time) (domain.JudgementSheet, error) {
	from, to, err := s.judgementPeriod(date)
	if err != nil {
		return domain.JudgementSheet{}, err
	}
	if to.After(now) {
		return domain.JudgementSheet{}, fmt.Errorf("the period for %s ends at %s and has not ended yet", date, to.Format(time.RFC3339))
	}
	location := s.siteLocation()
	sheet := domain.JudgementSheet{
		// GeneratedAt names this judgement of the day, and a confirmation signs
		// the version it names, so every reader has to see the same value: the
		// one the sheets table keeps, to the microsecond it keeps timestamps
		// to. Reported any finer, the version the judgement answers with would
		// never match the version the confirming write binds to.
		Date: date, Timezone: location.String(), GeneratedAt: now.UTC().Truncate(time.Microsecond),
		Status: domain.SheetGenerated, Rows: []domain.JudgementRow{},
	}
	query := exportQuery{from: from, to: to, location: location}
	sheet.From, sheet.To = query.at(&from), query.at(&to)
	if s.periodMetrics == nil {
		return sheet, errors.New("the server keeps no metric history to judge a day from")
	}
	everyone := func(string) bool { return true }
	nodes, ids := s.summaryNodes(everyone, from)
	rules := []domain.AlertRule{}
	for _, rule := range s.store.ListAlertRules() {
		if judgeable(rule) {
			rules = append(rules, rule)
		}
	}
	data, err := s.periodMetrics(ctx, ids, from, to, summaryReadings(rules))
	if err != nil {
		return sheet, fmt.Errorf("%w: %w", errSheetHistory, err)
	}
	// The day before, as its own sheet recorded it: two days of failed
	// collection in a row is 이상. A sheet that is simply not there is the
	// ordinary case at the start of a site's history, and today's failure then
	// stands alone as 판정 대기. A sheet that cannot be read is not: judging
	// the day on a chain that broke would report 판정 대기 for what may be
	// 이상, so the day is not judged at all.
	failedBefore := map[string]bool{}
	previous, ok, err := s.sheets.JudgementSheet(ctx, previousJudgementDate(date))
	if err != nil {
		return sheet, fmt.Errorf("%w: the sheet for the day before: %w", errSheetHistory, err)
	}
	if ok {
		for _, row := range previous.Rows {
			if row.Check == domain.CollectionCheck && row.CollectionFailed {
				failedBefore[row.ResourceID] = true
			}
		}
	}
	periodMinutes := to.Sub(from).Minutes()
	for _, node := range nodes {
		applied := []domain.AlertRule{}
		for _, rule := range rules {
			if s.store.ResourceMatchesScope(node.ID, rule.ScopePath, rule.Selector) {
				applied = append(applied, rule)
			}
		}
		summary := summarizeNode(query, to, node, data[node.ID], applied)
		coverage := 0.0
		if periodMinutes > 0 {
			coverage = max(0, periodMinutes-summary.GapMinutes) / periodMinutes
		}
		collection := collectionState{
			failed:     coverage < judgementCoverageFloor,
			before:     failedBefore[node.ID],
			gapMinutes: summary.GapMinutes,
			coverage:   math.Round(coverage*1000) / 10,
		}
		row := domain.JudgementRow{
			ResourceID: node.ID, Resource: summary.Node, ResourceType: node.Type,
			Check: domain.CollectionCheck, Over: []domain.JudgementInterval{}, Silenced: []domain.JudgementInterval{},
		}
		collection.apply(&row)
		row.Verdict, row.Reason = collection.verdict()
		sheet.Rows = append(sheet.Rows, row)

		windows := s.silenceWindows(node.ID, from, to)
		for _, metric := range summary.Metrics {
			for _, judged := range metric.Rules {
				rule, ok := findRule(applied, judged.RuleID)
				if !ok {
					continue
				}
				sheet.Rows = append(sheet.Rows, judgeRow(query, node, summary, metric, judged, rule, data[node.ID].Samples, windows, collection))
			}
		}
	}
	sortJudgementRows(sheet.Rows)
	return sheet, nil
}

func findRule(rules []domain.AlertRule, id string) (domain.AlertRule, bool) {
	for _, rule := range rules {
		if rule.ID == id {
			return rule, true
		}
	}
	return domain.AlertRule{}, false
}

// collectionState is what the day's collection says about one resource, shared
// by its 수집 row and by every rule row, which all carry the gap as evidence.
type collectionState struct {
	failed     bool
	before     bool
	gapMinutes float64
	coverage   float64
}

func (c collectionState) apply(row *domain.JudgementRow) {
	row.GapMinutes, row.CoveragePercent = c.gapMinutes, c.coverage
	row.CollectionFailed, row.CollectionFailedBefore = c.failed, c.before
}

// verdict judges collection alone: the 수집 row, and the fallback for a rule
// row with nothing of its own to say.
func (c collectionState) verdict() (domain.Verdict, string) {
	switch {
	case c.failed && c.before:
		return domain.VerdictAbnormal, domain.ReasonCollectionFailedTwice
	case c.failed:
		return domain.VerdictPending, domain.ReasonCollectionFailed
	default:
		return domain.VerdictNormal, domain.ReasonWithinThreshold
	}
}

// judgeRow judges one resource against one rule. The order of the clauses is
// the order of the verdict rules: a breach nothing silenced, then two days
// without collection, then a breach a silence held, then one day without
// collection, then a reading that never arrived.
func judgeRow(query exportQuery, node domain.Resource, summary nodeSummary, metric metricSummary, judged ruleSummary, rule domain.AlertRule, samples []domain.MetricSample, windows [][2]time.Time, collection collectionState) domain.JudgementRow {
	row := domain.JudgementRow{
		ResourceID: node.ID, Resource: summary.Node, ResourceType: node.Type,
		Check: rule.ID, Metric: metric.Metric, Unit: string(metric.Unit),
		Rule: &domain.JudgementRule{
			ID: rule.ID, Name: rule.Name, Metric: rule.Metric, Operator: rule.Operator,
			Threshold: rule.Threshold, Duration: rule.Duration, Severity: rule.Severity,
		},
		Max: metric.Max, MaxAt: metric.MaxAt,
		Over: []domain.JudgementInterval{}, Silenced: []domain.JudgementInterval{},
	}
	collection.apply(&row)
	unheld := 0
	for _, run := range breaches(rule, samples) {
		interval := domain.JudgementInterval{From: query.at(&run.from), To: query.at(&run.to), Minutes: roundMinutes(run.to.Sub(run.from).Minutes())}
		row.Over = append(row.Over, interval)
		if silencedWhole(windows, run.from, run.to) {
			row.Silenced = append(row.Silenced, interval)
			continue
		}
		unheld++
	}
	switch {
	case unheld > 0:
		row.Verdict, row.Reason = domain.VerdictAbnormal, domain.ReasonOverThreshold
	case collection.failed && collection.before:
		row.Verdict, row.Reason = domain.VerdictAbnormal, domain.ReasonCollectionFailedTwice
	case len(row.Silenced) > 0:
		row.Verdict, row.Reason = domain.VerdictPending, domain.ReasonSilencedBreach
	case collection.failed:
		row.Verdict, row.Reason = domain.VerdictPending, domain.ReasonCollectionFailed
	case metric.Max == nil:
		// Nothing was ever reported for the reading the rule names, and the
		// day was collected, so the host has no such reading to give: an older
		// agent, or a mount or device it does not have.
		row.Verdict, row.Reason = domain.VerdictNoStatus, domain.ReasonNeverReported
	default:
		row.Verdict, row.Reason = domain.VerdictNormal, domain.ReasonWithinThreshold
	}
	return row
}

// sortJudgementRows puts what needs attention first, then holds one resource's
// rows together, with its collection row ahead of its rules.
func sortJudgementRows(rows []domain.JudgementRow) {
	rank := map[domain.Verdict]int{}
	for index, verdict := range domain.Verdicts {
		rank[verdict] = index
	}
	slices.SortFunc(rows, func(a, b domain.JudgementRow) int {
		if a.Verdict != b.Verdict {
			return rank[a.Verdict] - rank[b.Verdict]
		}
		if a.Resource != b.Resource {
			return strings.Compare(a.Resource, b.Resource)
		}
		if a.ResourceID != b.ResourceID {
			return strings.Compare(a.ResourceID, b.ResourceID)
		}
		// Collection comes before the rules it decides the evidence for.
		if first, second := a.Check == domain.CollectionCheck, b.Check == domain.CollectionCheck; first != second {
			if first {
				return -1
			}
			return 1
		}
		if a.Rule != nil && b.Rule != nil && a.Rule.Name != b.Rule.Name {
			return strings.Compare(a.Rule.Name, b.Rule.Name)
		}
		return strings.Compare(a.Check, b.Check)
	})
}
