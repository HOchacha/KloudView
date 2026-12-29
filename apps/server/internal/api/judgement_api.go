package api

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// sheetListDefault and sheetListMax bound the days one list answers. Each day
// is read whole because the verdict counts are of the rows the reader may see,
// so the list is a month by default rather than every day ever judged.
const (
	sheetListDefault = 30
	sheetListMax     = 180
)

// confirmNoteLimit bounds the note the person on duty leaves when signing a
// sheet off, in bytes, as a silence's reason is bounded.
const confirmNoteLimit = 1000

// sheetListEntry is one day on the list screen: enough to choose a day and to
// see at a glance whether it needs attention, without its rows.
type sheetListEntry struct {
	Date          string                        `json:"date"`
	From          string                        `json:"from"`
	To            string                        `json:"to"`
	Timezone      string                        `json:"timezone"`
	GeneratedAt   time.Time                     `json:"generatedAt"`
	Status        string                        `json:"status"`
	FailureReason string                        `json:"failureReason,omitempty"`
	Rows          int                           `json:"rows"`
	Counts        map[domain.Verdict]int        `json:"counts"`
	Confirmation  *domain.JudgementConfirmation `json:"confirmation,omitempty"`
}

// sheetUnavailable answers a server that keeps no sheets. A sheet outlives
// restarts or it is not a record, so there is no memory fallback.
func (s *Server) sheetUnavailable(w http.ResponseWriter) bool {
	if s.sheets == nil {
		writeError(w, http.StatusServiceUnavailable, "sheets_unavailable", "judgement sheets are kept in the database, and this server keeps none")
		return true
	}
	return false
}

// visibleSheet is the sheet as this reader may see it: only the rows for
// resources their scope admits, and whether that is the whole of the day. A
// reader who may see no part of a day still sees that the day was judged.
//
// Whether it is whole decides who may sign the day off: confirmation stands
// behind every stored row, so it is refused to a reader the day is partial to.
func (s *Server) visibleSheet(r *http.Request, sheet domain.JudgementSheet) (domain.JudgementSheet, bool) {
	allowed := s.resourceAuthorizer(r, "metrics", "read")
	rows := make([]domain.JudgementRow, 0, len(sheet.Rows))
	for _, row := range sheet.Rows {
		if allowed(row.ResourceID) {
			rows = append(rows, row)
		}
	}
	whole := len(rows) == len(sheet.Rows)
	sheet.Rows = rows
	return sheet, whole
}

// sheetDate is the day named in the path, refused before it reaches the
// database. A mistyped date is the request being wrong, and a date cast that
// fails in Postgres answers 502, which reads as the sheets being unreadable.
func (s *Server) sheetDate(w http.ResponseWriter, r *http.Request) (string, bool) {
	date := r.PathValue("date")
	if _, _, err := s.judgementPeriod(date); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", err.Error())
		return "", false
	}
	return date, true
}

// listJudgementSheets is the days the site has judged, newest first.
func (s *Server) listJudgementSheets(w http.ResponseWriter, r *http.Request) {
	if s.sheetUnavailable(w) {
		return
	}
	limit := sheetListDefault
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, sheetListMax)
	}
	sheets, err := s.sheets.ListJudgementSheets(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, "sheets_unreadable", "judgement sheets could not be read")
		return
	}
	allowed := s.resourceAuthorizer(r, "metrics", "read")
	items := make([]sheetListEntry, 0, len(sheets))
	for _, summary := range sheets {
		counts, total := map[domain.Verdict]int{}, 0
		for _, verdict := range domain.Verdicts {
			counts[verdict] = 0
		}
		for _, tally := range summary.Tallies {
			if !allowed(tally.ResourceID) {
				continue
			}
			counts[tally.Verdict] += tally.Rows
			total += tally.Rows
		}
		items = append(items, sheetListEntry{
			Date: summary.Date, From: summary.From, To: summary.To, Timezone: summary.Timezone,
			GeneratedAt: summary.GeneratedAt, Status: summary.Status, FailureReason: summary.FailureReason,
			Rows: total, Counts: counts, Confirmation: summary.Confirmation,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "coverageFloorPercent": judgementCoverageFloor * 100})
}

// sheetRowColumns are the CSV's columns: one line per resource and check item,
// carrying the evidence the verdict was read from.
var sheetRowColumns = []string{
	"date", "resource", "resourceId", "resourceType", "check", "checkName", "metric", "unit",
	"verdict", "reason", "severity", "operator", "threshold", "duration",
	"max", "maxAt", "overCount", "overMinutes", "over", "silencedCount", "silenced",
	"gapMinutes", "coveragePercent", "collectionFailed", "collectionFailedBefore",
}

// sheetRow is one judgement row with the date it belongs to, so a line of the
// CSV stands on its own.
type sheetRow struct {
	date string
	row  domain.JudgementRow
}

func (line sheetRow) cells() []string {
	number := func(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
	spans := func(intervals []domain.JudgementInterval) (string, float64) {
		parts, total := make([]string, len(intervals)), 0.0
		for index, interval := range intervals {
			parts[index] = interval.From + "/" + interval.To
			total += interval.Minutes
		}
		return strings.Join(parts, " "), total
	}
	row := line.row
	name, severity, operator, threshold, duration := row.Check, "", "", "", ""
	if rule := row.Rule; rule != nil {
		name, severity, operator, threshold, duration = rule.Name, rule.Severity, rule.Operator, number(rule.Threshold), rule.Duration
	}
	maximum := ""
	if row.Max != nil {
		maximum = number(*row.Max)
	}
	over, overMinutes := spans(row.Over)
	silenced, _ := spans(row.Silenced)
	return []string{
		line.date, row.Resource, row.ResourceID, string(row.ResourceType), row.Check, name, row.Metric, row.Unit,
		string(row.Verdict), row.Reason, severity, operator, threshold, duration,
		maximum, row.MaxAt, strconv.Itoa(len(row.Over)), number(roundMinutes(overMinutes)), over,
		strconv.Itoa(len(row.Silenced)), silenced,
		number(row.GapMinutes), number(row.CoveragePercent), yesNo(row.CollectionFailed), yesNo(row.CollectionFailedBefore),
	}
}

// getJudgementSheet answers one day, as JSON or as a spreadsheet.
func (s *Server) getJudgementSheet(w http.ResponseWriter, r *http.Request) {
	if s.sheetUnavailable(w) {
		return
	}
	date, ok := s.sheetDate(w, r)
	if !ok {
		return
	}
	sheet, ok, err := s.sheets.JudgementSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "sheets_unreadable", "judgement sheets could not be read")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no judgement sheet for "+date)
		return
	}
	visible, whole := s.visibleSheet(r, sheet)
	switch r.URL.Query().Get("format") {
	case "", "json":
		writeJSON(w, http.StatusOK, map[string]any{
			"sheet": visible, "counts": visible.VerdictCounts(),
			"fullyVisible":         whole,
			"coverageFloorPercent": judgementCoverageFloor * 100,
		})
	case "csv":
		rows := make([]sheetRow, 0, len(visible.Rows))
		for _, row := range visible.Rows {
			rows = append(rows, sheetRow{date: visible.Date, row: row})
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="kloudview-judgement-`+visible.Date+`.csv"`)
		// Every time on a sheet is already written in the sheet's own zone.
		writeCSV(w, true, sheetRowColumns, rows, sheetRow.cells)
	default:
		writeError(w, http.StatusBadRequest, "invalid_export", "format must be csv or json")
	}
}

// generateJudgementSheetRequest names the day to judge. An absent date is the
// last period to have ended.
type generateJudgementSheetRequest struct {
	Date string `json:"date"`
}

// generateJudgementSheet judges a day now, replacing an unconfirmed sheet for
// it. A confirmed sheet is the signed record of that day and is never rewritten.
func (s *Server) generateJudgementSheet(w http.ResponseWriter, r *http.Request) {
	if s.sheetUnavailable(w) {
		return
	}
	var input generateJudgementSheetRequest
	if r.ContentLength != 0 {
		if err := readJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	now := time.Now().UTC()
	if input.Date == "" {
		input.Date = s.judgementDateAt(now)
	}
	if _, to, err := s.judgementPeriod(input.Date); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", err.Error())
		return
	} else if to.After(now) {
		writeError(w, http.StatusBadRequest, "period_not_ended", "the inspection period for "+input.Date+" has not ended yet")
		return
	}
	if s.periodMetrics == nil {
		writeError(w, http.StatusServiceUnavailable, "history_unavailable", "a sheet is judged from the metric history, and this server keeps none")
		return
	}
	// Existing and already signed off: refuse before spending a period read.
	if existing, ok, err := s.sheets.JudgementSheet(r.Context(), input.Date); err == nil && ok && existing.Confirmed() {
		writeError(w, http.StatusConflict, "sheet_confirmed", "the sheet for "+input.Date+" is confirmed and cannot be regenerated")
		return
	}
	select {
	case s.summaryRuns <- struct{}{}:
		defer func() { <-s.summaryRuns }()
	default:
		w.Header().Set("Retry-After", strconv.Itoa(int(summaryRetryAfter.Seconds())))
		writeError(w, http.StatusTooManyRequests, "summary_busy", "a daily summary is already being read")
		return
	}
	sheet, err := s.buildJudgementSheet(r.Context(), input.Date, now)
	if err != nil {
		// A period older than the samples are kept is the request being wrong
		// about which day to judge, not the day failing to be judged. Recording
		// it would leave a failed sheet on the list for a date somebody
		// mistyped, for good.
		if errors.Is(err, store.ErrBeforeRawWindow) {
			writeError(w, http.StatusBadRequest, "invalid_date", err.Error())
			return
		}
		// The day could not be judged. The sheet says which kind of failure it
		// was, so the list shows a failed day rather than no day at all, and
		// the error itself stays here in the log.
		slog.Error("judgement sheet could not be built", "date", input.Date, "error", err)
		reason := sheetFailureReason(err)
		sheet.Status, sheet.FailureReason, sheet.Rows = domain.SheetFailed, reason, []domain.JudgementRow{}
		if saveErr := s.sheets.SaveJudgementSheet(r.Context(), sheet); saveErr != nil {
			writeError(w, http.StatusBadGateway, "sheet_not_saved", "the sheet could not be saved")
			return
		}
		status, code := http.StatusBadGateway, "sheet_failed"
		if errors.Is(err, store.ErrPeriodMetricsTimeout) {
			status, code = http.StatusGatewayTimeout, "summary_timeout"
		}
		writeError(w, status, code, reason)
		return
	}
	if err := s.sheets.SaveJudgementSheet(r.Context(), sheet); err != nil {
		if errors.Is(err, store.ErrSheetConfirmed) {
			writeError(w, http.StatusConflict, "sheet_confirmed", "the sheet for "+input.Date+" is confirmed and cannot be regenerated")
			return
		}
		writeError(w, http.StatusBadGateway, "sheet_not_saved", "the sheet could not be saved")
		return
	}
	s.recordSheetEvent(r, "generated", sheet.Date, map[string]string{"rows": strconv.Itoa(len(sheet.Rows))})
	visible, whole := s.visibleSheet(r, sheet)
	writeJSON(w, http.StatusCreated, map[string]any{"sheet": visible, "counts": visible.VerdictCounts(), "fullyVisible": whole})
}

// confirmJudgementSheetRequest is what the person on duty writes when they
// sign a sheet off: the note, and the sheet's generatedAt as the day was read.
// A sheet is judged again until somebody signs it off, so a confirmation is of
// one judgement of a day rather than of the date.
type confirmJudgementSheetRequest struct {
	GeneratedAt *time.Time `json:"generatedAt"`
	Note        string     `json:"note"`
}

// sheetChanged is what a reader is told when the day moved under them. It is
// the same answer whether the version was already stale when they pressed the
// button or changed while the write was landing, because there is one thing to
// do about it either way.
const sheetChanged = "the sheet changed; read it again and confirm"

// confirmJudgementSheet records that the person on duty has read the day and
// stands behind it. After this the sheet never changes.
func (s *Server) confirmJudgementSheet(w http.ResponseWriter, r *http.Request) {
	if s.sheetUnavailable(w) {
		return
	}
	var input confirmJudgementSheetRequest
	if r.ContentLength != 0 {
		if err := readJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	input.Note = strings.TrimSpace(input.Note)
	if len(input.Note) > confirmNoteLimit {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("note is longer than %d characters", confirmNoteLimit))
		return
	}
	date, ok := s.sheetDate(w, r)
	if !ok {
		return
	}
	// Without the version there is nothing to sign: the confirmation would
	// stand behind whichever judgement of the day the write happened to land on.
	if input.GeneratedAt == nil {
		writeError(w, http.StatusBadRequest, "generated_at_required",
			"generatedAt must be the generatedAt of the sheet you read, so the confirmation signs the day you read")
		return
	}
	// Signing a day off stands behind every row the sheet stores, while the
	// reader saw only the rows their scope admits. Confirming a day they
	// cannot read whole would sign for resources they never saw, so the
	// permission to confirm is not enough on its own.
	stored, found, err := s.sheets.JudgementSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "sheets_unreadable", "judgement sheets could not be read")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "no judgement sheet for "+date)
		return
	}
	if _, whole := s.visibleSheet(r, stored); !whole {
		writeError(w, http.StatusForbidden, "sheet_not_fully_visible",
			"the sheet for "+date+" judges resources outside your scope, and confirming it would sign for every row of it")
		return
	}
	// The day the reader read, not the day as it stands: a sheet judged again
	// since they read it holds rows they never checked. The same version goes
	// into the write below, which is what makes the refusal hold against a
	// regeneration landing between here and there.
	if !input.GeneratedAt.Equal(stored.GeneratedAt) {
		writeError(w, http.StatusConflict, "sheet_changed", sheetChanged)
		return
	}
	subject := s.subjectFromRequest(r)
	confirmation := domain.JudgementConfirmation{By: subject, At: time.Now().UTC(), Note: input.Note}
	switch err := s.sheets.ConfirmJudgementSheet(r.Context(), date, *input.GeneratedAt, confirmation); {
	case errors.Is(err, store.ErrSheetMissing):
		writeError(w, http.StatusNotFound, "not_found", "no judgement sheet for "+date)
		return
	case errors.Is(err, store.ErrSheetConfirmed):
		writeError(w, http.StatusConflict, "sheet_confirmed", "the sheet for "+date+" is already confirmed")
		return
	case errors.Is(err, store.ErrSheetFailed):
		writeError(w, http.StatusConflict, "sheet_failed_not_confirmable",
			"the sheet for "+date+" could not be judged, so there is nothing to sign off; generate the day again first")
		return
	case errors.Is(err, store.ErrSheetChanged):
		writeError(w, http.StatusConflict, "sheet_changed", sheetChanged)
		return
	case err != nil:
		writeError(w, http.StatusBadGateway, "sheet_not_saved", "the confirmation could not be saved")
		return
	}
	// The version is what was signed: the audit log alone must tell which
	// judgement of the day the person on duty stood behind.
	s.recordSheetEvent(r, "confirmed", date, map[string]string{
		"note":        auditCut(input.Note, confirmNoteLimit),
		"generatedAt": input.GeneratedAt.UTC().Format(time.RFC3339Nano),
	})
	sheet, _, err := s.sheets.JudgementSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "sheets_unreadable", "judgement sheets could not be read")
		return
	}
	visible, whole := s.visibleSheet(r, sheet)
	writeJSON(w, http.StatusOK, map[string]any{"sheet": visible, "counts": visible.VerdictCounts(), "fullyVisible": whole})
}

// recordSheetEvent audits a change to a sheet. The scope is carried so the
// event is readable by whoever may read that part of the site, as every other
// domain event is.
func (s *Server) recordSheetEvent(r *http.Request, change, date string, extra map[string]string) {
	metadata := map[string]string{"scope": r.Header.Get("X-KloudView-Scope"), "date": date, "change": change}
	maps.Copy(metadata, extra)
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(),
		Actor: s.subjectFromRequest(r), Action: domain.AuditJudgementSheet,
		Target: "/api/v1/judgement-sheets/" + date, Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: metadata,
	})
}
