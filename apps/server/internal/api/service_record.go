package api

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The recovery record: what was wrong, who decided what, what each step did,
// and how long each part took. It is the thing a manager or an auditor reads
// afterwards, and it is answered as JSON or CSV through the same export
// machinery every other download uses.

// RecoveryTimes are the instants a recovery is measured by. Every one of them
// is the server's own clock except DownSince, which is the node's and is
// labelled as the node's wherever it appears. Each is nil when it did not
// happen.
//
// Measured names the times that were measured and Unknown names what cannot be
// known and why, in plain words, so a reader never has to work out which is
// which. A record that showed a zero where it meant "nobody can say" would be
// worse than one that showed nothing.
type RecoveryTimes struct {
	// FailureSeen is when the product read the facts the run was asked on. It
	// is not when the failure began.
	FailureSeen *time.Time `json:"failureSeen"`
	// DownSince is what systemd said, on the node's clock.
	DownSince *time.Time `json:"downSince"`
	Requested time.Time  `json:"requested"`
	Approved  *time.Time `json:"approved"`
	// FirstAction is when the first step that touches the host was sent.
	FirstAction *time.Time `json:"firstAction"`
	// ProvenRecovery is when the last check of a run that succeeded passed.
	// Nil on any run that did not succeed: nothing was proven.
	ProvenRecovery *time.Time        `json:"provenRecovery"`
	Measured       []string          `json:"measured"`
	Unknown        map[string]string `json:"unknown"`
}

// recoveryStep is one step of the run as the record reads it.
type recoveryStep struct {
	Index      int        `json:"index"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Operation  string     `json:"operation,omitempty"`
	Status     string     `json:"status"`
	Evidence   string     `json:"evidence,omitempty"`
	Error      string     `json:"error,omitempty"`
	Decision   string     `json:"decision,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// recoveryApproval is one decision the record keeps: who, why and when.
type recoveryApproval struct {
	ApprovedBy string     `json:"approvedBy"`
	Reason     string     `json:"reason,omitempty"`
	DecidedAt  *time.Time `json:"decidedAt,omitempty"`
}

// recoveryRunFacts is the header of the record: what was run, by whom, under
// what authority, and how it ended.
type recoveryRunFacts struct {
	ID          string             `json:"id"`
	RunbookID   string             `json:"runbookId"`
	RunbookName string             `json:"runbookName"`
	Version     int                `json:"version"`
	Status      string             `json:"status"`
	RequestedBy string             `json:"requestedBy"`
	Reason      string             `json:"reason"`
	Approvals   []recoveryApproval `json:"approvals"`
	StoppedBy   string             `json:"stoppedBy"`
	StopReason  string             `json:"stopReason"`
}

// recoveryRecord is the whole record, which is what both formats are written
// from so the two can never say different things.
type recoveryRecord struct {
	Run      recoveryRunFacts              `json:"run"`
	Subject  *domain.RunSubject            `json:"subject,omitempty"`
	Times    RecoveryTimes                 `json:"times"`
	Steps    []recoveryStep                `json:"steps"`
	Timeline []domain.RunbookTimelineEvent `json:"timeline"`
}

// recoveryRecordColumns is the CSV, which is the step table with the header
// facts repeated on every line. One section rather than two, because a
// spreadsheet reads one table and a reader filtering by step would otherwise
// lose the header.
var recoveryRecordColumns = []string{
	"run", "runbook_id", "runbook_name", "version", "run_status", "requested_by", "reason",
	"node", "service", "verdict", "summary", "down_since_node_clock", "failure_seen", "requested",
	"approved", "first_action", "proven_recovery", "not_knowable",
	"step", "step_name", "step_kind", "operation", "step_status", "started_at", "finished_at",
	"decision", "error", "evidence",
}

// recoveryRow is one line of the CSV: one step, with the record's header facts
// beside it.
type recoveryRow struct{ cells []string }

func (r recoveryRow) values() []string { return r.cells }

// getRunbookRunRecord answers a run's recovery record. It carries the same
// evidence the run itself does, so it is answered only to a reader who may read
// every node the run names, exactly as the timeline is.
func (s *Server) getRunbookRunRecord(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	run, _, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "read", run.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "a node this record names is outside your scope")
		return
	}
	query, err := parseExportQuery(r, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	events, err := s.runs.Timeline(r.Context(), run.ID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "runs_unreadable", "the record could not be read")
		return
	}
	record := s.recoveryRecord(r, run, events)
	if query.csv {
		writeExport(w, "recovery-"+run.ID, query, false, recoveryRecordColumns,
			recoveryRows(record, query), recoveryRow.values)
		return
	}
	// The record goes out in the same envelope every export here uses --
	// {generatedAt, timezone, items} with the record as the one item -- rather
	// than as a bare object, so the console reads a download from this route
	// exactly as it reads one from the timeline. writeExport reads the cells
	// function only for a CSV, so there is none to give it here.
	//
	// The shape is held on both sides: the test below decodes items[0], and the
	// console's own test answers in this envelope.
	writeExport[recoveryRecord](w, "recovery-"+run.ID, query, false, nil, []recoveryRecord{record}, nil)
}

// recoveryRecord assembles the record from the run, its approvals and its
// timeline.
func (s *Server) recoveryRecord(r *http.Request, run domain.RunbookRun, events []domain.RunbookTimelineEvent) recoveryRecord {
	record := recoveryRecord{
		Run: recoveryRunFacts{
			ID: run.ID, RunbookID: run.RunbookID, RunbookName: run.RunbookName,
			Version: run.RunbookVersion, Status: run.Status,
			RequestedBy: run.RequestedBy, Reason: run.Reason,
			Approvals: []recoveryApproval{}, StoppedBy: run.StoppedBy, StopReason: run.StopReason,
		},
		Subject:  run.Subject,
		Steps:    make([]recoveryStep, 0, len(run.Steps)),
		Timeline: events,
	}
	if record.Timeline == nil {
		record.Timeline = []domain.RunbookTimelineEvent{}
	}
	for _, step := range run.Steps {
		record.Steps = append(record.Steps, recoveryStep{
			Index: step.Index, Name: step.Name, Kind: step.Kind, Operation: step.Operation,
			Status: step.Status, Evidence: step.Evidence, Error: step.Error, Decision: step.Decision,
			StartedAt: step.StartedAt, FinishedAt: step.FinishedAt,
		})
		if step.Kind != domain.RunStepApproval || step.ApprovalID == "" {
			continue
		}
		if approval, found, err := s.runs.Approval(r.Context(), step.ApprovalID); err == nil && found {
			record.Run.Approvals = append(record.Run.Approvals, recoveryApproval{
				ApprovedBy: approval.ApprovedBy, Reason: approval.Reason, DecidedAt: approval.DecidedAt,
			})
		}
	}
	record.Times = recoveryTimes(run)
	return record
}

// recoveryTimes reads the instants out of the run's own record. Every one of
// them is read from something that was written down rather than inferred, and
// what cannot be read is named with the reason instead.
func recoveryTimes(run domain.RunbookRun) RecoveryTimes {
	times := RecoveryTimes{Requested: run.CreatedAt, Measured: []string{"requested"}, Unknown: map[string]string{}}
	if run.Subject != nil {
		seen := run.Subject.Diagnosis.SeenAt
		times.FailureSeen = &seen
		times.Measured = append(times.Measured, "failureSeen")
		if down := run.Subject.Diagnosis.DownSince; down != nil {
			stamp := *down
			times.DownSince = &stamp
			times.Measured = append(times.Measured, "downSince, on the node's own clock")
		} else {
			times.Unknown["downSince"] = "systemd reports no time for when this service last went down. " +
				"A unit that has never run has none, and systemd releases the recorded state of a cleanly " +
				"stopped unit that nothing references."
		}
	}
	for _, step := range run.Steps {
		if step.Kind == domain.RunStepApproval && step.FinishedAt != nil && times.Approved == nil {
			times.Approved = step.FinishedAt
			times.Measured = append(times.Measured, "approved")
		}
		if step.Kind == domain.RunStepAction && step.StartedAt != nil && times.FirstAction == nil {
			times.FirstAction = step.StartedAt
			times.Measured = append(times.Measured, "firstAction")
		}
	}
	if times.Approved == nil {
		times.Unknown["approved"] = "nobody has approved this recovery yet."
	}
	if times.FirstAction == nil {
		times.Unknown["firstAction"] = "nothing has been sent to the host yet."
	}
	// Proven means proven: the last check of a run that succeeded. A run that
	// did not succeed proved nothing, whatever its steps did on the way.
	if run.Status == domain.RunSucceeded && run.FinishedAt != nil {
		times.ProvenRecovery = run.FinishedAt
		times.Measured = append(times.Measured, "provenRecovery")
	} else {
		times.Unknown["provenRecovery"] = "this recovery did not finish with every check passing, so nothing about " +
			"the service is proven. The run is " + run.Status + "."
	}
	// Always said, on every record. The product reads a node's services about
	// every five minutes, so the moment a failure began is between two
	// readings and is not something any record here can carry.
	times.Unknown["failureBegan"] = "the product reads a node's services about every five minutes, so the failure " +
		"began somewhere between the last reading that said the service was running and the first that said it was " +
		"not. Where systemd reported a time it is in downSince, on the node's own clock; and where the service was " +
		"already down when the agent was installed, even that window is unknown."
	return times
}

// recoveryRows is the CSV: one line per step, with the header facts repeated.
func recoveryRows(record recoveryRecord, query exportQuery) []recoveryRow {
	node, service, verdict, summary := "", "", "", ""
	if record.Subject != nil {
		node, service = record.Subject.NodeID, record.Subject.Service
		verdict, summary = string(record.Subject.Diagnosis.Verdict), record.Subject.Diagnosis.Summary
	}
	notKnowable := make([]string, 0, len(record.Times.Unknown))
	for name, reason := range record.Times.Unknown {
		notKnowable = append(notKnowable, name+": "+reason)
	}
	slices.Sort(notKnowable)
	header := []string{
		record.Run.ID, record.Run.RunbookID, record.Run.RunbookName, strconv.Itoa(record.Run.Version),
		record.Run.Status, record.Run.RequestedBy, record.Run.Reason,
		node, service, verdict, summary,
		query.at(record.Times.DownSince), query.at(record.Times.FailureSeen), query.at(&record.Times.Requested),
		query.at(record.Times.Approved), query.at(record.Times.FirstAction), query.at(record.Times.ProvenRecovery),
		strings.Join(notKnowable, "\n"),
	}
	rows := make([]recoveryRow, 0, len(record.Steps))
	for _, step := range record.Steps {
		rows = append(rows, recoveryRow{cells: append(append([]string{}, header...),
			strconv.Itoa(step.Index), step.Name, step.Kind, step.Operation, step.Status,
			query.at(step.StartedAt), query.at(step.FinishedAt), step.Decision, step.Error, step.Evidence)})
	}
	if len(rows) == 0 {
		// A run with no steps still has a record: the header on its own, so a
		// download is never an empty file somebody reads as a missing record.
		rows = append(rows, recoveryRow{cells: append(append([]string{}, header...),
			"", "", "", "", "", "", "", "", "", "")})
	}
	return rows
}
