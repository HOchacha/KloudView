package api

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// drSheetListDefault and drSheetListMax bound the days one list answers, as the
// judgement sheet list is bounded: a month by default rather than every day
// ever taken.
const (
	drSheetListDefault = 30
	drSheetListMax     = 180
)

// drSheetListEntry is one snapshot day on the list screen: enough to choose a
// day and to see at a glance whether it needs attention, without the snapshots.
type drSheetListEntry struct {
	Date          string                          `json:"date"`
	Timezone      string                          `json:"timezone"`
	GeneratedAt   time.Time                       `json:"generatedAt"`
	Status        string                          `json:"status"`
	FailureReason string                          `json:"failureReason"`
	Groups        int                             `json:"groups"`
	Counts        map[domain.ReadinessVerdict]int `json:"counts"`
	Confirmation  *domain.JudgementConfirmation   `json:"confirmation,omitempty"`
}

// drSheetBody is one day whole: the groups as they stood, frozen. They are the
// same objects the live readiness route sends, so one renderer draws both and a
// day read back next year reads exactly as it did on the day.
type drSheetBody struct {
	Date          string                        `json:"date"`
	Timezone      string                        `json:"timezone"`
	GeneratedAt   time.Time                     `json:"generatedAt"`
	Status        string                        `json:"status"`
	FailureReason string                        `json:"failureReason"`
	Groups        []groupReadinessBody          `json:"groups"`
	Confirmation  *domain.JudgementConfirmation `json:"confirmation"`
}

// drSheetsUnavailable answers a server that keeps no DR sheets. A sheet
// outlives restarts or it is not a record, so there is no memory fallback.
func (s *Server) drSheetsUnavailable(w http.ResponseWriter) bool {
	if s.drSheets == nil {
		writeError(w, http.StatusServiceUnavailable, "dr_sheets_unavailable", "DR sheets are kept in the database, and this server keeps none")
		return true
	}
	return false
}

// drSheetDateOf is the day named in the path, refused before it reaches the
// database: a mistyped date is the request being wrong, and a date cast that
// fails in Postgres answers 502, which reads as the sheets being unreadable.
func drSheetDateOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	date := r.PathValue("date")
	if _, err := time.Parse("2006-01-02", date); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", "date is a calendar day such as 2026-12-29")
		return "", false
	}
	return date, true
}

// visibleDRSheet is a day as this reader may see it: each group it may read,
// with the findings about nodes outside its scope removed, and whether that is
// the whole of the day.
//
// Whether it is whole decides who may sign the day off: a confirmation stands
// behind every group the snapshot holds, so it is refused to a reader the day
// is partial to.
func (s *Server) visibleDRSheet(r *http.Request, sheet store.DRSheet) (drSheetBody, bool) {
	body := drSheetBody{
		Date: sheet.Date, Timezone: sheet.Timezone, GeneratedAt: sheet.GeneratedAt,
		Status: sheet.Status, FailureReason: sheet.FailureReason,
		Groups: []groupReadinessBody{}, Confirmation: sheet.Confirmation,
	}
	visible := s.resourceAuthorizer(r, "protection-groups", "read")
	whole := true
	for _, group := range sheet.Groups {
		if !s.drSheetGroupReadable(r, group) {
			whole = false
			continue
		}
		shown := s.drSheetGroupBody(group, visible)
		whole = whole && shown.FullyVisible
		body.Groups = append(body.Groups, shown)
	}
	return body, whole
}

// drSheetGroupReadable says whether this reader may read a frozen group at all.
// The group's tags decide, exactly as they decide the live group list, and a
// group deleted since the snapshot was taken carries no tags anybody can be
// judged against, so it is not shown.
func (s *Server) drSheetGroupReadable(r *http.Request, group store.DRSheetGroup) bool {
	stored, found := s.store.ProtectionGroup(group.Readiness.GroupID)
	return found && s.authorizeConfiguredScope(r, "protection-groups", "read", "", stored.Tags)
}

// drSheetGroupBody renders one frozen group, keeping the status it had when the
// snapshot was taken: a group nobody had judged that day is in the record as
// one nobody had judged, never as one with nothing wrong.
func (s *Server) drSheetGroupBody(group store.DRSheetGroup, visible func(string) bool) groupReadinessBody {
	if group.Status != store.ReadinessEvaluated {
		body := awaitingReadiness(domain.ProtectionGroup{ID: group.Readiness.GroupID, Name: group.Readiness.GroupName})
		return body
	}
	return visibleReadiness(group.Readiness, visible)
}

// listDRSheets is the days the site has snapshotted, newest first.
func (s *Server) listDRSheets(w http.ResponseWriter, r *http.Request) {
	if s.drSheetsUnavailable(w) {
		return
	}
	limit := drSheetListDefault
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, drSheetListMax)
	}
	days, err := s.drSheets.ListDRSheets(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, "dr_sheets_unreadable", "DR sheets could not be read")
		return
	}
	items := make([]drSheetListEntry, 0, len(days))
	for _, day := range days {
		counts, groups := map[domain.ReadinessVerdict]int{}, 0
		for _, verdict := range domain.ReadinessVerdicts {
			counts[verdict] = 0
		}
		// Counted over the groups this reader may see, so a stored total is
		// never the wrong total for a scoped reader.
		for _, judged := range day.Verdicts {
			stored, found := s.store.ProtectionGroup(judged.GroupID)
			if !found || !s.authorizeConfiguredScope(r, "protection-groups", "read", "", stored.Tags) {
				continue
			}
			counts[judged.Verdict]++
			groups++
		}
		items = append(items, drSheetListEntry{
			Date: day.Date, Timezone: day.Timezone, GeneratedAt: day.GeneratedAt,
			Status: day.Status, FailureReason: day.FailureReason,
			Groups: groups, Counts: counts, Confirmation: day.Confirmation,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}

// getDRSheet answers one day, as JSON or as a spreadsheet.
func (s *Server) getDRSheet(w http.ResponseWriter, r *http.Request) {
	if s.drSheetsUnavailable(w) {
		return
	}
	date, ok := drSheetDateOf(w, r)
	if !ok {
		return
	}
	sheet, found, err := s.drSheets.DRSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "dr_sheets_unreadable", "DR sheets could not be read")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "no DR sheet for "+date)
		return
	}
	visible, whole := s.visibleDRSheet(r, sheet)
	switch r.URL.Query().Get("format") {
	case "", "json":
		s.writeDRSheet(w, http.StatusOK, visible, whole)
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="kloudview-dr-readiness-`+visible.Date+`.csv"`)
		// With the byte order mark, because this file is read in Excel and a
		// Korean reason without one is read as the system code page.
		writeCSV(w, true, drSheetRowColumns, drSheetRows(visible), drSheetRow.cells)
	default:
		writeError(w, http.StatusBadRequest, "invalid_export", "format must be csv or json")
	}
}

func (s *Server) writeDRSheet(w http.ResponseWriter, status int, sheet drSheetBody, whole bool) {
	writeJSON(w, status, map[string]any{
		"sheet": sheet, "counts": readinessVerdictCounts(sheet.Groups), "fullyVisible": whole,
	})
}

// takeDRSheetRequest names the day to snapshot. An absent date is today.
type takeDRSheetRequest struct {
	Date string `json:"date"`
}

// takeDRSheet freezes the groups as they stand now, replacing an unconfirmed
// snapshot of today. A confirmed day is the signed record of that day and is
// never rewritten.
func (s *Server) takeDRSheet(w http.ResponseWriter, r *http.Request) {
	if s.drSheetsUnavailable(w) {
		return
	}
	var input takeDRSheetRequest
	if r.ContentLength != 0 {
		if err := readJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	now := time.Now().UTC()
	today := s.drSheetDate(now)
	if input.Date == "" {
		input.Date = today
	}
	if _, err := time.Parse("2006-01-02", input.Date); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", "date is a calendar day such as "+today)
		return
	}
	// A snapshot is of now. Dating one as another day would record today's
	// evidence as that day's, which is the one thing a frozen record may not do.
	if input.Date != today {
		writeError(w, http.StatusBadRequest, "not_today",
			"a DR sheet is a snapshot of how things stand now, so only "+today+" can be taken in "+s.siteLocation().String())
		return
	}
	// Existing and already signed off: refuse before spending the read.
	if existing, found, err := s.drSheets.DRSheet(r.Context(), input.Date); err == nil && found && existing.Confirmation != nil {
		writeError(w, http.StatusConflict, "dr_sheet_confirmed", "the DR sheet for "+input.Date+" is confirmed and cannot be taken again")
		return
	}
	sheet := s.buildDRSheet(r.Context(), input.Date, now)
	if err := s.drSheets.SaveDRSheet(r.Context(), sheet); err != nil {
		if errors.Is(err, store.ErrReadinessSheetConfirmed) {
			writeError(w, http.StatusConflict, "dr_sheet_confirmed", "the DR sheet for "+input.Date+" is confirmed and cannot be taken again")
			return
		}
		writeError(w, http.StatusBadGateway, "dr_sheet_not_saved", "the DR sheet could not be saved")
		return
	}
	if sheet.Status != domain.SheetGenerated {
		writeError(w, http.StatusBadGateway, "dr_sheet_failed", sheet.FailureReason)
		return
	}
	s.recordDRSheetEvent(r, "generated", sheet.Date, map[string]string{"groups": strconv.Itoa(len(sheet.Groups))})
	stored, _, err := s.drSheets.DRSheet(r.Context(), sheet.Date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "dr_sheets_unreadable", "DR sheets could not be read")
		return
	}
	visible, whole := s.visibleDRSheet(r, stored)
	s.writeDRSheet(w, http.StatusCreated, visible, whole)
}

// confirmDRSheetRequest is what the person on duty writes when they sign a day
// off: the note, and the generatedAt of the snapshot they read. A day is taken
// again until somebody signs it, so a confirmation is of one snapshot of a day
// rather than of the date.
type confirmDRSheetRequest struct {
	GeneratedAt *time.Time `json:"generatedAt"`
	Note        string     `json:"note"`
}

// drSheetChanged is what a reader is told when the day moved under them. It is
// the same answer whether the snapshot was already stale when they pressed the
// button or changed while the write was landing, because there is one thing to
// do about it either way.
const drSheetChanged = "the DR sheet changed; read it again and confirm"

// confirmDRSheet records that the person on duty has read the day and stands
// behind it. After this the day never changes.
func (s *Server) confirmDRSheet(w http.ResponseWriter, r *http.Request) {
	if s.drSheetsUnavailable(w) {
		return
	}
	var input confirmDRSheetRequest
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
	date, ok := drSheetDateOf(w, r)
	if !ok {
		return
	}
	// Without the version there is nothing to sign: the confirmation would
	// stand behind whichever snapshot of the day the write happened to land on.
	if input.GeneratedAt == nil {
		writeError(w, http.StatusBadRequest, "generated_at_required",
			"generatedAt must be the generatedAt of the DR sheet you read, so the confirmation signs the snapshot you read")
		return
	}
	stored, found, err := s.drSheets.DRSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "dr_sheets_unreadable", "DR sheets could not be read")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "no DR sheet for "+date)
		return
	}
	// Signing a day off stands behind every group the snapshot holds, while the
	// reader saw only the groups their scope admits. Confirming a day they
	// cannot read whole would sign for groups and nodes they never saw, so the
	// permission to confirm is not enough on its own.
	if _, whole := s.visibleDRSheet(r, stored); !whole {
		writeError(w, http.StatusForbidden, "dr_sheet_not_fully_visible",
			"the DR sheet for "+date+" covers protection groups outside your scope, and confirming it would sign for every group of it")
		return
	}
	// The snapshot the reader read, not the day as it stands. The same version
	// goes into the write below, which is what makes the refusal hold against a
	// snapshot landing between here and there.
	if !input.GeneratedAt.Equal(stored.GeneratedAt) {
		writeError(w, http.StatusConflict, "sheet_changed", drSheetChanged)
		return
	}
	confirmation := domain.JudgementConfirmation{By: s.subjectFromRequest(r), At: time.Now().UTC(), Note: input.Note}
	switch err := s.drSheets.ConfirmDRSheet(r.Context(), date, *input.GeneratedAt, confirmation); {
	case errors.Is(err, store.ErrReadinessSheetMissing):
		writeError(w, http.StatusNotFound, "not_found", "no DR sheet for "+date)
		return
	case errors.Is(err, store.ErrReadinessSheetConfirmed):
		writeError(w, http.StatusConflict, "dr_sheet_confirmed", "the DR sheet for "+date+" is already confirmed")
		return
	case errors.Is(err, store.ErrReadinessSheetFailed):
		writeError(w, http.StatusConflict, "dr_sheet_failed_not_confirmable",
			"the DR sheet for "+date+" could not be taken, so there is nothing to sign off; take the day again first")
		return
	case errors.Is(err, store.ErrReadinessSheetChanged):
		writeError(w, http.StatusConflict, "sheet_changed", drSheetChanged)
		return
	case err != nil:
		writeError(w, http.StatusBadGateway, "dr_sheet_not_saved", "the confirmation could not be saved")
		return
	}
	s.recordDRSheetEvent(r, "confirmed", date, map[string]string{
		"note":        auditCut(input.Note, confirmNoteLimit),
		"generatedAt": input.GeneratedAt.UTC().Format(time.RFC3339Nano),
	})
	sheet, _, err := s.drSheets.DRSheet(r.Context(), date)
	if err != nil {
		writeError(w, http.StatusBadGateway, "dr_sheets_unreadable", "DR sheets could not be read")
		return
	}
	visible, whole := s.visibleDRSheet(r, sheet)
	s.writeDRSheet(w, http.StatusOK, visible, whole)
}

// recordDRSheetEvent audits a change to a DR sheet. The scope is carried so the
// event is readable by whoever may read that part of the site, as every other
// domain event is.
func (s *Server) recordDRSheetEvent(r *http.Request, change, date string, extra map[string]string) {
	metadata := map[string]string{"scope": r.Header.Get("X-KloudView-Scope"), "date": date, "change": change}
	maps.Copy(metadata, extra)
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(),
		Actor: s.subjectFromRequest(r), Action: domain.AuditDRSheet,
		Target: "/api/v1/dr-sheets/" + date, Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: metadata,
	})
}

// drSheetRowColumns are the CSV's columns: one line per rule that fired,
// carrying the evidence the verdict was read from, so an auditor reads the day
// without the console.
var drSheetRowColumns = []string{
	"date", "group", "groupId", "verdict", "event", "eventVerdict", "item", "itemVerdict",
	"code", "subject", "reason", "nextStep", "basis", "evidence", "evidenceAt", "since",
}

// drSheetRow is one finding with the day and the group it belongs to, so a line
// of the CSV stands on its own.
type drSheetRow struct {
	date     string
	location *time.Location
	group    groupReadinessBody
	event    readinessEventBody
	item     readinessItemBody
	finding  readinessFindingBody
	// findings is false for the row a group with nothing to report gets. A
	// group missing from the file would read as a group the day did not judge.
	findings bool
}

// drSheetRows is every line of one day: a line per finding, and one line for a
// group that has none.
func drSheetRows(sheet drSheetBody) []drSheetRow {
	location, err := time.LoadLocation(sheet.Timezone)
	if err != nil {
		location = time.UTC
	}
	rows := []drSheetRow{}
	for _, group := range sheet.Groups {
		found := false
		for _, event := range group.Events {
			for _, item := range event.Items {
				for _, finding := range item.Findings {
					rows = append(rows, drSheetRow{
						date: sheet.Date, location: location, group: group,
						event: event, item: item, finding: finding, findings: true,
					})
					found = true
				}
			}
		}
		if !found {
			rows = append(rows, drSheetRow{date: sheet.Date, location: location, group: group})
		}
	}
	return rows
}

func (line drSheetRow) cells() []string {
	group := line.group
	if !line.findings {
		return []string{
			line.date, group.GroupName, group.GroupID, string(group.Verdict),
			"", "", "", "", "", "", "", "", "", "", "", drSheetTime(group.Since, line.location),
		}
	}
	finding := line.finding
	basis := make([]string, 0, len(finding.Basis))
	for _, one := range finding.Basis {
		if one.ProductRule {
			basis = append(basis, "KloudView's own rule")
			continue
		}
		basis = append(basis, strings.TrimSpace(one.Article+" "+one.Document))
	}
	evidence := make([]string, 0, len(finding.Evidence))
	var newest *time.Time
	for _, piece := range finding.Evidence {
		evidence = append(evidence, strings.TrimSpace(piece.Kind+" "+piece.Name))
		for _, at := range []*time.Time{piece.ObservedAt, piece.ReceivedAt} {
			if at != nil && (newest == nil || at.After(*newest)) {
				newest = at
			}
		}
	}
	return []string{
		line.date, group.GroupName, group.GroupID, string(group.Verdict),
		string(line.event.Event), string(line.event.Verdict),
		string(line.item.Item), string(line.item.Verdict),
		finding.Code, finding.Subject, finding.Reason, finding.NextStep,
		strings.Join(basis, "; "), strings.Join(evidence, "; "),
		drSheetTime(newest, line.location), drSheetTime(finding.Since, line.location),
	}
}

// drSheetTime writes a time to the minute in the day's own zone, with its
// offset, so a reader never has to guess which zone a cell is in.
func drSheetTime(value *time.Time, location *time.Location) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.In(location).Format("2006-01-02T15:04Z07:00")
}
