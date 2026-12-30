package api

import (
	"context"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The two documents a person responsible for a group hands over: what one
// drill measured, and whether the group could be recovered over a period.
//
// Both are readings of records this server already keeps, and neither writes
// anything. The failover drill's is the failover record. The restore drill's is
// the record its host sent. The readiness report is the daily DR sheets of the
// period with the drills held in it, because a sheet is the one record of a
// past day that nothing rewrites.
//
// Every route here is registered through egress, so who took which report is in
// the audit log exactly as it is for a DR sheet.

const (
	readinessReportDefaultDays = 30
	readinessReportMaxDays     = 366
)

// failoverReportBody is a failover record with the two things one run cannot
// say about itself: whether the group came home from it, and when the next
// drill falls due.
type failoverReportBody struct {
	domain.FailoverRecord
	// Timezone is the site's own, which a report writes its times in.
	Timezone string                  `json:"timezone"`
	NextDue  readinessDueBody        `json:"nextDue"`
	WayBack  *domain.FailoverWayBack `json:"wayBack,omitempty"`
}

// failoverReport adds them, from every run of the group.
//
// The due date is counted from the runs up to and including this one, so the
// report of an old drill keeps the date it had. The way home is read from every
// run there is now, because it is always a later one.
func (s *Server) failoverReport(ctx context.Context, group domain.ProtectionGroup, run domain.RunbookRun) (failoverReportBody, error) {
	now := time.Now().UTC()
	record, err := s.failoverRecordOf(ctx, group, run, now)
	report := failoverReportBody{FailoverRecord: record, Timezone: s.siteLocation().String()}
	if err != nil {
		return report, err
	}
	runs, err := s.runs.GroupRuns(ctx, []string{run.GroupID}, math.MaxInt)
	if err != nil {
		return report, err
	}
	all := s.failoverDrillRecords(ctx, group, runs[run.GroupID], now)
	this := domain.FailoverDrillFrom(record)
	cutoff := this.DeclaredAt
	if cutoff.IsZero() {
		cutoff = run.CreatedAt
	}
	upTo := []domain.FailoverDrillRecord{}
	for _, record := range all {
		if !record.DeclaredAt.After(cutoff) {
			upTo = append(upTo, record)
		}
		if record.RunID == run.ID {
			this.WayBack = record.WayBack
		}
	}
	profile, _ := domain.Profile(report.Target.ProfileID, report.Target.ProfileVersion)
	report.WayBack = this.WayBack
	report.Parts = append(report.Parts, domain.WayBackPart(this))
	due := domain.SwitchoverDue(profile, report.Target.Tier, upTo, now)
	report.FailoverRecord.NextDue, report.NextDue = &due, readinessDueBodyOf(due)
	return report, nil
}

// restoreReportBody is one restore drill's report as the API gives it.
type restoreReportBody struct {
	domain.RestoreDrillReport
	Timezone   string           `json:"timezone"`
	NextDue    readinessDueBody `json:"nextDue"`
	Note       string           `json:"note"`
	NoteKorean string           `json:"noteKorean"`
}

func (s *Server) getRestoreDrillReport(w http.ResponseWriter, r *http.Request) {
	if s.drills == nil {
		writeError(w, http.StatusServiceUnavailable, "drills_unavailable", "this server keeps no restore drill records")
		return
	}
	drill, found, err := s.drills.Drill(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "drills_unreadable", "the drill records could not be read")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "drill not found")
		return
	}
	group, ok := s.reportGroup(w, r, drill.GroupID)
	if !ok {
		return
	}
	if !s.authorizeResourceTarget(r, protectionGroupResource, "read", drill.NodeID) {
		writeError(w, http.StatusForbidden, "access_denied", "the host this drill ran on is outside your scope")
		return
	}
	upTo, err := s.drills.DrillsUpTo(r.Context(), group.ID, drill.StartedAt.Add(time.Microsecond))
	if err != nil {
		writeError(w, http.StatusBadGateway, "drills_unreadable", "the drill records could not be read")
		return
	}
	report := domain.BuildRestoreDrillReport(drill, group, upTo, time.Now().UTC())
	writeJSON(w, http.StatusOK, restoreReportBody{
		RestoreDrillReport: report, Timezone: s.siteLocation().String(), NextDue: readinessDueBodyOf(report.NextDue),
		Note: domain.DrillIsNotAFailoverDrill, NoteKorean: domain.DrillIsNotAFailoverDrillKorean,
	})
}

// reportGroup is the group a report is about, where this reader may read it.
// A group deleted since has no tags anybody can be judged against, so there is
// no report of it, exactly as it is on no DR sheet.
func (s *Server) reportGroup(w http.ResponseWriter, r *http.Request, id string) (domain.ProtectionGroup, bool) {
	group, ok := s.store.ProtectionGroup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return group, false
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return group, false
	}
	return group, true
}

// Where the verdict of a readiness report was read from.
const (
	reportFromSheet = "sheet"
	reportFromLive  = "live"
	reportFromNone  = "none"
)

// What one day of a period holds about a group.
const (
	reportDayJudged      = "judged"
	reportDayNotJudged   = "not-judged"
	reportDayFailed      = "failed"
	reportDayNotInSheet  = "not-in-sheet"
	reportDayMissing     = "missing"
	reportDayBeforeGroup = "before-group"
	reportDayNotYet      = "not-yet"
)

type reportDayBody struct {
	Date  string `json:"date"`
	State string `json:"state"`
	// Reason is why a day failed, in the sheet's own words.
	Reason       string                        `json:"reason,omitempty"`
	Verdict      domain.ReadinessVerdict       `json:"verdict,omitempty"`
	Events       []store.ReadinessEventVerdict `json:"events,omitempty"`
	TakenAt      *time.Time                    `json:"takenAt,omitempty"`
	EvaluatedAt  *time.Time                    `json:"evaluatedAt,omitempty"`
	Confirmation *domain.JudgementConfirmation `json:"confirmation,omitempty"`
}

type reportTargetChange struct {
	Date   string                `json:"date"`
	Target domain.RecoveryTarget `json:"target"`
}

type reportChangeBody struct {
	At      time.Time                     `json:"at"`
	Verdict domain.ReadinessVerdict       `json:"verdict"`
	Events  []store.ReadinessEventVerdict `json:"events"`
}

// reportChangesBody is the moments a verdict moved, from the change history.
// Unlike the days, that history is not kept for good: MissingBefore is set
// where changes of this period may have been dropped from it.
type reportChangesBody struct {
	Before        *reportChangeBody  `json:"before,omitempty"`
	Items         []reportChangeBody `json:"items"`
	OtherMoves    int                `json:"otherMoves"`
	Complete      bool               `json:"complete"`
	MissingBefore *time.Time         `json:"missingBefore,omitempty"`
}

// reportSwitchBody is one switch held in the period, against the target it was
// held to. NotFinished is one that had not ended when the period did: nothing
// it came to later is in the report of a period that was already over.
type reportSwitchBody struct {
	domain.FailoverDrillRecord
	NotFinished bool `json:"notFinished"`
	Stands      bool `json:"stands"`
	// Timing and Parts say why a figure is missing: never taken, or not known.
	Timing          domain.FailoverTiming   `json:"timing"`
	Parts           []domain.RehearsedPart  `json:"parts"`
	WithinRPO       *bool                   `json:"withinRpo,omitempty"`
	Ceiling         *domain.FailoverCeiling `json:"ceiling,omitempty"`
	PointCeiling    *domain.FailoverCeiling `json:"pointCeiling,omitempty"`
	Target          domain.TargetAccount    `json:"target"`
	UnansweredSteps []string                `json:"unansweredSteps"`
}

type readinessReportBody struct {
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	From      string `json:"from"`
	To        string `json:"to"`
	Timezone  string `json:"timezone"`
	// Closed is a period that is over, so nothing dated in it can still move.
	Closed bool `json:"closed"`
	// AsOf is the moment everything below is read as of: the end of a closed
	// period, and now for one still running.
	AsOf time.Time `json:"asOf"`

	Target        domain.TargetAccount `json:"target"`
	TargetChanges []reportTargetChange `json:"targetChanges"`

	Readiness        groupReadinessBody `json:"readiness"`
	ReadinessFrom    string             `json:"readinessFrom"`
	ReadinessDate    string             `json:"readinessDate,omitempty"`
	ReadinessTakenAt *time.Time         `json:"readinessTakenAt,omitempty"`

	Days    []reportDayBody   `json:"days"`
	Changes reportChangesBody `json:"changes"`

	Switches       []reportSwitchBody          `json:"switches"`
	HiddenSwitches int                         `json:"hiddenSwitches"`
	RestoreDrills  []domain.RestoreDrillReport `json:"restoreDrills"`
	HiddenDrills   int                         `json:"hiddenDrills"`

	Due []readinessDueBody `json:"due"`
	// NotRecorded is what the group's document asks every year that nothing
	// here records, so this report cannot say whether it was done.
	NotRecorded []domain.CriteriaRequirement `json:"notRecorded"`
	GeneratedAt time.Time                    `json:"generatedAt"`
}

// reportPeriod is the days a report covers, in the site's own zone.
type reportPeriod struct {
	from, to   string
	start, end time.Time
	today      string
	closed     bool
	asOf       time.Time
}

func (s *Server) reportPeriodOf(r *http.Request, now time.Time) (reportPeriod, string) {
	location := s.siteLocation()
	period := reportPeriod{today: s.drSheetDate(now)}
	period.to = r.URL.Query().Get("to")
	if period.to == "" {
		period.to = period.today
	}
	to, err := time.ParseInLocation(time.DateOnly, period.to, location)
	if err != nil {
		return period, "to is a calendar day such as " + period.today
	}
	period.from = r.URL.Query().Get("from")
	if period.from == "" {
		period.from = to.AddDate(0, 0, 1-readinessReportDefaultDays).Format(time.DateOnly)
	}
	from, err := time.ParseInLocation(time.DateOnly, period.from, location)
	switch {
	case err != nil:
		return period, "from is a calendar day such as " + period.today
	case from.After(to):
		return period, "from must not be after to"
	case period.to > period.today:
		return period, "to must not be after today, " + period.today + " in " + location.String()
	case from.AddDate(0, 0, readinessReportMaxDays).Before(to.AddDate(0, 0, 1)):
		return period, "a report covers at most 366 days"
	}
	period.start, period.end = from, to.AddDate(0, 0, 1)
	period.closed = period.to < period.today
	period.asOf = now
	if period.closed {
		period.asOf = period.end
	}
	return period, ""
}

func (s *Server) getReadinessReport(w http.ResponseWriter, r *http.Request) {
	group, ok := s.reportGroup(w, r, r.PathValue("id"))
	if !ok || s.drSheetsUnavailable(w) || s.runsUnavailable(w) {
		return
	}
	now := time.Now().UTC()
	period, refusal := s.reportPeriodOf(r, now)
	if refusal != "" {
		writeError(w, http.StatusBadRequest, "invalid_period", refusal)
		return
	}
	report, err := s.readinessReport(r, group, period, now)
	if err != nil {
		// Never a report with a part left out: a missing part reads as a part
		// with nothing in it.
		writeError(w, http.StatusBadGateway, "report_unreadable", "a record this report is read from could not be read")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) readinessReport(r *http.Request, group domain.ProtectionGroup, period reportPeriod, now time.Time) (readinessReportBody, error) {
	report := readinessReportBody{
		GroupID: group.ID, GroupName: group.Name, From: period.from, To: period.to,
		Timezone: s.siteLocation().String(), Closed: period.closed, AsOf: period.asOf,
		TargetChanges: []reportTargetChange{}, Switches: []reportSwitchBody{},
		RestoreDrills: []domain.RestoreDrillReport{}, NotRecorded: []domain.CriteriaRequirement{},
		GeneratedAt: now,
	}
	target, err := s.reportDays(r, group, period, &report)
	if err != nil {
		return report, err
	}
	report.Target, _ = domain.AccountForTarget(group, target, now)
	history, err := s.readiness.GroupReadinessHistory(r.Context(), group.ID, period.start, period.asOf)
	if err != nil {
		return report, err
	}
	report.Changes = reportChanges(history, period.start)

	switches, err := s.reportSwitches(r, group, period, &report)
	if err != nil {
		return report, err
	}
	drills, err := s.reportRestoreDrills(r, group, period, &report)
	if err != nil {
		return report, err
	}
	profile, _ := domain.Profile(report.Target.ProfileID, report.Target.ProfileVersion)
	report.Due = []readinessDueBody{
		readinessDueBodyOf(domain.SwitchoverDue(profile, report.Target.Tier, switches, period.asOf)),
		readinessDueBodyOf(domain.RestoreDrillDue(drills, period.asOf)),
	}
	asked, _ := domain.FailoverDrillObligation(profile, report.Target.Tier)
	for _, requirement := range profile.Requirements {
		if requirement.Every == "year" && requirement.Code != asked.Code {
			report.NotRecorded = append(report.NotRecorded, requirement)
		}
	}
	return report, nil
}

// reportDays reads every day of the period and the verdict the report opens
// with, and returns the target that verdict was held against where it was kept.
//
// A closed period opens with the last day of it that judged this group, which
// nothing rewrites. One that includes today opens with the verdict as it
// stands, which the report calls live.
func (s *Server) reportDays(r *http.Request, group domain.ProtectionGroup, period reportPeriod, report *readinessReportBody) (*domain.RecoveryTarget, error) {
	taken, err := s.drSheets.GroupDRSheetDays(r.Context(), group.ID, period.from, period.to)
	if err != nil {
		return nil, err
	}
	byDate := make(map[string]store.DRSheetDay, len(taken))
	for _, day := range taken {
		byDate[day.Date] = day
	}
	created, seen := s.drSheetDate(group.CreatedAt), false
	var last *store.DRSheetDay
	var held *domain.RecoveryTarget
	for at := period.start; at.Before(period.end); at = at.AddDate(0, 0, 1) {
		date := at.Format(time.DateOnly)
		body := reportDayBody{Date: date, State: reportDayMissing}
		day, found := byDate[date]
		switch {
		case found && day.Status != domain.SheetGenerated:
			body.State, body.Reason = reportDayFailed, day.FailureReason
		case !seen && date < created && (!found || day.Group == nil):
			body.State = reportDayBeforeGroup
		case found && day.Group == nil:
			body.State = reportDayNotInSheet
		case found && day.Group.Status != store.ReadinessEvaluated:
			body.State = reportDayNotJudged
		case found:
			body.State, body.Verdict, body.Events = reportDayJudged, day.Group.Verdict, day.Group.Events
			body.EvaluatedAt = &day.Group.EvaluatedAt
			last = &day
			if target := day.Group.Target; target != nil {
				if held != nil && !held.SameFigures(*target) {
					report.TargetChanges = append(report.TargetChanges, reportTargetChange{Date: date, Target: *target})
				}
				held = target
			}
		case date == period.today:
			body.State = reportDayNotYet
		}
		seen = seen || found && day.Group != nil
		if found {
			body.TakenAt, body.Confirmation = &day.GeneratedAt, day.Confirmation
		}
		report.Days = append(report.Days, body)
	}

	report.ReadinessFrom, report.Readiness = reportFromNone, awaitingReadiness(group)
	if !period.closed {
		bodies, err := s.readinessBodies(r, []domain.ProtectionGroup{group})
		if err != nil {
			return nil, err
		}
		report.Readiness = bodies[0]
		if report.Readiness.Status == store.ReadinessEvaluated {
			report.ReadinessFrom = reportFromLive
		}
		return nil, nil
	}
	if last == nil {
		return nil, nil
	}
	sheet, found, err := s.drSheets.DRSheet(r.Context(), last.Date)
	if err != nil || !found {
		return nil, err
	}
	visible := s.resourceAuthorizer(r, protectionGroupResource, "read")
	for _, line := range sheet.Groups {
		if line.Readiness.GroupID == group.ID {
			report.Readiness = s.drSheetGroupBody(line, visible)
			report.GroupName = report.Readiness.GroupName
			report.ReadinessFrom, report.ReadinessDate = reportFromSheet, last.Date
			report.ReadinessTakenAt = &sheet.GeneratedAt
		}
	}
	return last.Group.Target, nil
}

// reportChanges keeps the changes in which a verdict moved, and counts the ones
// where only what was behind it did.
func reportChanges(history store.ReadinessHistory, start time.Time) reportChangesBody {
	body := reportChangesBody{Items: []reportChangeBody{}, Complete: true}
	if history.Full && (history.KeptSince == nil || history.KeptSince.After(start)) {
		body.Complete, body.MissingBefore = false, history.KeptSince
	}
	bodyOf := func(change store.ReadinessChange) reportChangeBody {
		return reportChangeBody{At: change.At, Verdict: change.Verdict, Events: change.Events}
	}
	previous := history.Before
	if previous != nil {
		before := bodyOf(*previous)
		body.Before = &before
	}
	for _, change := range history.Changes {
		if previous != nil && sameVerdicts(*previous, change) {
			body.OtherMoves++
		} else {
			body.Items = append(body.Items, bodyOf(change))
		}
		previous = &change
	}
	return body
}

func sameVerdicts(a, b store.ReadinessChange) bool {
	if a.Verdict != b.Verdict || len(a.Events) != len(b.Events) {
		return false
	}
	for index := range a.Events {
		if a.Events[index] != b.Events[index] {
			return false
		}
	}
	return true
}

// reportSwitches fills in the switches declared in the period, and returns
// every switch of the group that had ended by the moment the report is as of.
func (s *Server) reportSwitches(r *http.Request, group domain.ProtectionGroup, period reportPeriod, report *readinessReportBody) ([]domain.FailoverDrillRecord, error) {
	runs, err := s.runs.GroupRuns(r.Context(), []string{group.ID}, math.MaxInt)
	if err != nil {
		return nil, err
	}
	ended := []domain.FailoverDrillRecord{}
	held := map[string]reportSwitchBody{}
	order := []string{}
	readable := s.resourceAuthorizer(r, "runbook-runs", "read")
	for _, run := range runs[group.ID] {
		if !run.CreatedAt.Before(period.asOf) {
			continue
		}
		record, err := s.failoverRecordOf(r.Context(), group, run, report.GeneratedAt)
		if err != nil {
			return nil, err
		}
		drill := domain.FailoverDrillFrom(record)
		if drill.DeclaredAt.IsZero() {
			// Nothing declared this one, so the only date it has is its own.
			drill.DeclaredAt = run.CreatedAt
		}
		finished := drill.Finished && drill.FinishedAt != nil && !drill.FinishedAt.After(period.asOf)
		if finished {
			ended = append(ended, domain.FailoverDrillFrom(record))
		}
		if drill.DeclaredAt.Before(period.start) || !drill.DeclaredAt.Before(period.asOf) {
			continue
		}
		if slices.ContainsFunc(run.TargetIDs, func(node string) bool { return !readable(node) }) {
			report.HiddenSwitches++
			continue
		}
		body := reportSwitchBody{FailoverDrillRecord: drill, NotFinished: !finished,
			Target: record.Target, UnansweredSteps: []string{}}
		if finished {
			body.Stands, body.Timing, body.Parts = drill.Stands(), record.Timing, record.Parts
			body.WithinRPO, body.Ceiling, body.PointCeiling = record.WithinRPO, record.Ceiling, record.PointCeiling
			for _, step := range record.Steps {
				if step.Unanswered {
					body.UnansweredSteps = append(body.UnansweredSteps, step.Name)
				}
			}
		} else {
			body.FailoverDrillRecord = domain.FailoverDrillRecord{
				RunID: drill.RunID, GroupID: drill.GroupID, Drill: drill.Drill, Kind: drill.Kind,
				DeclaredAt: drill.DeclaredAt, DeclaredBy: drill.DeclaredBy, ApprovedBy: drill.ApprovedBy, Unsettled: []string{},
			}
		}
		held[run.ID] = body
		order = append(order, run.ID)
	}
	ended = domain.LinkFailoverWayBack(ended)
	for _, record := range ended {
		if body, ok := held[record.RunID]; ok {
			body.WayBack = record.WayBack
			held[record.RunID] = body
		}
	}
	for _, id := range order {
		report.Switches = append(report.Switches, held[id])
	}
	return ended, nil
}

// reportRestoreDrills does the same for the restore drills.
func (s *Server) reportRestoreDrills(r *http.Request, group domain.ProtectionGroup, period reportPeriod, report *readinessReportBody) ([]domain.DrillRecord, error) {
	if s.drills == nil {
		return nil, nil
	}
	drills, err := s.drills.DrillsUpTo(r.Context(), group.ID, period.asOf)
	if err != nil {
		return nil, err
	}
	ended := []domain.DrillRecord{}
	readable := s.resourceAuthorizer(r, protectionGroupResource, "read")
	for _, drill := range drills {
		if drill.FinishedAt != nil && !drill.FinishedAt.After(period.asOf) {
			ended = append(ended, drill)
		} else {
			drill = domain.DrillRecord{
				ID: drill.ID, GroupID: drill.GroupID, NodeID: drill.NodeID, NodeName: drill.NodeName,
				SiteID: drill.SiteID, SiteName: drill.SiteName, OnRecoverySite: drill.OnRecoverySite,
				Drill: drill.Drill, Tool: drill.Tool, Source: drill.Source, RequestedBy: drill.RequestedBy,
				ApprovedBy: drill.ApprovedBy, RunID: drill.RunID, StartedAt: drill.StartedAt, Target: drill.Target,
				CustomerDataBasisRequired: drill.CustomerDataBasisRequired, CustomerDataBasis: drill.CustomerDataBasis,
				Status: domain.DrillRunning, Cleanup: domain.DrillCleanupPending, ReceivedAt: drill.ReceivedAt,
			}
		}
		if drill.StartedAt.Before(period.start) {
			continue
		}
		if !readable(drill.NodeID) {
			report.HiddenDrills++
			continue
		}
		one := domain.BuildRestoreDrillReport(drill, group, nil, report.GeneratedAt)
		// The report it is part of says when it was read.
		one.GeneratedAt = time.Time{}
		report.RestoreDrills = append(report.RestoreDrills, one)
	}
	return ended, nil
}
