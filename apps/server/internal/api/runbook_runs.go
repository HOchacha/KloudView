package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// How many executions a list answers with. A run is a few kilobytes of record
// and an operator reads the recent ones; the rest are read one at a time.
const runListLimit = 200

// auditRun links the audit log to a run's own record. The audit log answers
// "who reached for the fleet"; the run's timeline answers "and what did the
// fleet then do". An investigator should not have to guess which run a request
// started, so the event names it, and names a target so that the audit log's
// scope filtering hides it from a reader the run itself would be hidden from.
func (s *Server) auditRun(r *http.Request, run domain.RunbookRun, decision, reason string) {
	metadata := map[string]string{
		domain.AuditRunID: run.ID,
		"runbook":         run.RunbookID,
		"version":         strconv.Itoa(run.RunbookVersion),
		"decision":        decision,
		"status":          run.Status,
		"targets":         strings.Join(run.TargetIDs, " "),
		"scope":           r.Header.Get("X-KloudView-Scope"),
	}
	if len(run.TargetIDs) > 0 {
		metadata["resourceId"] = run.TargetIDs[0]
	}
	if reason != "" {
		metadata["reason"] = auditCut(reason, runDetailLimit)
	}
	s.audit.AddAudit(domain.AuditEvent{
		ID:        fmt.Sprintf("audit-%d", time.Now().UnixNano()),
		Timestamp: time.Now().UTC(),
		Actor:     s.subjectFromRequest(r),
		Action:    domain.AuditRunbookRun,
		Target:    "runbook-run/" + run.ID,
		Result:    "succeeded",
		SourceIP:  r.RemoteAddr,
		Metadata:  metadata,
	})
}

// runsUnavailable answers a server that keeps no executions. An execution is
// the record of what was done to a fleet, so the engine refuses to begin one
// it could not account for after a restart.
func (s *Server) runsUnavailable(w http.ResponseWriter) bool {
	if s.runs == nil {
		writeError(w, http.StatusServiceUnavailable, "runs_unavailable", "executions are kept in the database, and this server keeps none")
		return true
	}
	return false
}

// runApprovalView is the part of an approval the screen needs: who asked, who
// decided, why, and when it stops speaking for the fleet it was shown.
type runApprovalView struct {
	ID          string    `json:"id"`
	Status      string    `json:"status"`
	RequestedBy string    `json:"requestedBy"`
	ApprovedBy  string    `json:"approvedBy,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// runView is a run as one caller may see it. A reader without scope on every
// target is told that parts are hidden and how many, rather than being shown a
// record that looks complete.
type runView struct {
	domain.RunbookRun
	Approval      *runApprovalView `json:"approval,omitempty"`
	Partial       bool             `json:"partial"`
	HiddenTargets int              `json:"hiddenTargets"`
}

func viewRun(run domain.RunbookRun, readable func(string) bool) runView {
	view := runView{RunbookRun: run}
	view.TargetIDs = []string{}
	for _, id := range run.TargetIDs {
		if readable(id) {
			view.TargetIDs = append(view.TargetIDs, id)
			continue
		}
		view.HiddenTargets++
	}
	view.Partial = view.HiddenTargets > 0
	return view
}

// readableRun reports whether the caller may see a run at all: it must be able
// to read at least one of the nodes the run is about.
func readableRun(run domain.RunbookRun, readable func(string) bool) bool {
	for _, id := range run.TargetIDs {
		if readable(id) {
			return true
		}
	}
	return false
}

func (s *Server) listRunbookRuns(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	limit := runListLimit
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, runListLimit)
	}
	runs, err := s.runs.ListRuns(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, "runs_unreadable", "the executions could not be read")
		return
	}
	readable := s.resourceAuthorizer(r, "runbook-runs", "read")
	items := []runView{}
	for _, run := range runs {
		if readableRun(run, readable) {
			items = append(items, viewRun(run, readable))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// loadRun reads one run and checks the caller may see it. The scope is derived
// from the run's own targets, never taken from the header.
func (s *Server) loadRun(w http.ResponseWriter, r *http.Request) (domain.RunbookRun, func(string) bool, bool) {
	readable := s.resourceAuthorizer(r, "runbook-runs", "read")
	run, ok, err := s.runs.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "runs_unreadable", "the execution could not be read")
		return domain.RunbookRun{}, nil, false
	}
	if !ok || !readableRun(run, readable) {
		writeError(w, http.StatusNotFound, "not_found", "execution not found")
		return domain.RunbookRun{}, nil, false
	}
	return run, readable, true
}

func (s *Server) getRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	run, readable, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.decorateRun(r, run, readable))
}

// decorateRun adds the approval the run is waiting on, if any.
func (s *Server) decorateRun(r *http.Request, run domain.RunbookRun, readable func(string) bool) runView {
	view := viewRun(run, readable)
	if approval, ok, err := s.runs.ApprovalForRun(r.Context(), run.ID, run.Cursor); err == nil && ok {
		view.Approval = &runApprovalView{
			ID: approval.ID, Status: approval.Status, RequestedBy: approval.RequestedBy,
			ApprovedBy: approval.ApprovedBy, Reason: approval.Reason, ExpiresAt: approval.ExpiresAt,
		}
	}
	return view
}

// runRequest is what a person sends to ask for a run, or to see what one would
// do. The reason is required: the record answers "why" as well as "what".
type runRequest struct {
	RunbookID string   `json:"runbookId"`
	TargetIDs []string `json:"targetIds"`
	Reason    string   `json:"reason"`
	// Service is the unit a built-in procedure is about. A diagnosis is about
	// one service on one node, so a built-in request without it is refused.
	Service string `json:"service"`
	// CustomerDataBasis is what the person asking recorded about why this
	// procedure may restore a copy of real customer data onto a host. It is
	// asked for only where a group following the finance profile is involved,
	// it is kept verbatim on the run, on the drill record and in the audit log,
	// and nothing here reads it: whether a restore drill is a test under
	// 전자금융감독규정 제13조제1항제8호 is the customer's reading of the rule and
	// their regulator's, and a product that graded the answer would be
	// deciding it.
	CustomerDataBasis string `json:"customerDataBasis"`
	// GroupID is the protection group a failover, a failback or a planned
	// switch is of. It is not accepted here: a run about a group is started
	// from the group's own route, where the declaration that authorises it is
	// read. It is on this struct so that route and this one build the same run.
	GroupID string `json:"-"`
}

// resolveRunRequest validates a request and answers with the procedure it
// names. It does not check the caller's scope: the caller does, because asking
// and dry-running need different grants.
func (s *Server) resolveRunRequest(w http.ResponseWriter, r *http.Request, needReason bool) (domain.Runbook, runRequest, bool) {
	var input runRequest
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return domain.Runbook{}, input, false
	}
	if input.RunbookID == "" || len(input.TargetIDs) == 0 || (needReason && input.Reason == "") {
		writeError(w, http.StatusBadRequest, "fields_required", "runbookId, targetIds and reason are required")
		return domain.Runbook{}, input, false
	}
	if len(input.Reason) > ruleReasonLimit {
		writeError(w, http.StatusBadRequest, "invalid_reason", fmt.Sprintf("the reason is longer than %d characters", ruleReasonLimit))
		return domain.Runbook{}, input, false
	}
	// A built-in is about one service on one node, which is what a diagnosis is.
	// A run over a group of nodes exists -- a failover is one -- and its
	// procedure names a node per step; a built-in's does not, so every step of
	// it would go to every node named here. The count is checked before
	// validateRunTargets, which a group's run shares and which has to allow
	// more than one: otherwise the refusal an operator reads is about a node
	// that does not exist rather than about naming two in the first place.
	if strings.HasPrefix(input.RunbookID, domain.BuiltinPrefix) && len(input.TargetIDs) != 1 {
		writeError(w, http.StatusBadRequest, "invalid_target",
			fmt.Sprintf("a built-in procedure runs on exactly one node and this names %d: a diagnosis is about one "+
				"service on one node", len(input.TargetIDs)))
		return domain.Runbook{}, input, false
	}
	if err := s.validateRunTargets(input.TargetIDs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return domain.Runbook{}, input, false
	}
	// A built-in is not in the runbook table and never will be: the procedure
	// is built here from the catalogue, the run copies it into itself, and what
	// the run carried out is therefore on the run and not in a row somebody can
	// edit afterwards.
	if strings.HasPrefix(input.RunbookID, domain.BuiltinPrefix) {
		return s.resolveBuiltin(w, input)
	}
	runbook, ok := s.store.Runbook(input.RunbookID)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "runbook not found")
		return domain.Runbook{}, input, false
	}
	return runbook, input, true
}

// resolveBuiltin builds one of the procedures this product ships with, for the
// service and the node the request names. Each refusal says which of the three
// things was wrong, because "bad request" sends an operator looking.
func (s *Server) resolveBuiltin(w http.ResponseWriter, input runRequest) (domain.Runbook, runRequest, bool) {
	// A bad request rather than a missing one: the catalogue is fixed and the
	// caller already has it, so an id outside it is a request nobody could
	// have meant, and the message names the ids there are.
	if !slices.Contains(domain.BuiltinRunbooks(), input.RunbookID) {
		writeError(w, http.StatusBadRequest, "unknown_builtin",
			fmt.Sprintf("%s is not a procedure this product ships with; the built-in procedures are %s",
				input.RunbookID, strings.Join(domain.BuiltinRunbooks(), ", ")))
		return domain.Runbook{}, input, false
	}
	if strings.TrimSpace(input.Service) == "" {
		writeError(w, http.StatusBadRequest, "fields_required",
			"service is required for a built-in procedure: a diagnosis is about one service on one node")
		return domain.Runbook{}, input, false
	}
	if !validServiceName(input.Service) {
		writeError(w, http.StatusBadRequest, "invalid_service", "that is not a service name")
		return domain.Runbook{}, input, false
	}
	// resolveRunRequest has already held a built-in to exactly one node.
	resource, ok := s.store.Resource(input.TargetIDs[0])
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_target", "target must be managed by an agent")
		return domain.Runbook{}, input, false
	}
	now := time.Now().UTC()
	unit := domain.ServiceUnitName(input.Service)
	facts := s.serviceFacts(resource, unit, now)
	runbook, err := domain.BuiltinRunbook(input.RunbookID,
		builtinInput(facts.Service, domain.DiagnoseService(facts), now))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return domain.Runbook{}, input, false
	}
	input.Service = unit
	return runbook, input, true
}

// runPlanStep is one step of a dry run: what it would do, where, what it would
// check, and what it would be refused for.
type runPlanStep struct {
	Index     int      `json:"index"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Operation string   `json:"operation,omitempty"`
	TargetIDs []string `json:"targetIds"`
	Checks    string   `json:"checks,omitempty"`
	// WaitsForNewReading says this check will wait for the first reading the
	// node takes after the action before it, rather than reading what the node
	// has already said. It is time the operator will be spending, so the dry
	// run says so before anybody presses anything.
	WaitsForNewReading bool   `json:"waitsForNewReading,omitempty"`
	OnFailure          string `json:"onFailure"`
	TimeoutSeconds     int    `json:"timeoutSeconds"`
	Refusal            string `json:"refusal,omitempty"`
}

// planRunbookRun shows what a procedure would do without doing any of it: each
// step, its targets, what would be checked and what would be refused.
func (s *Server) planRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	runbook, input, ok := s.resolveRunRequest(w, r, false)
	if !ok {
		return
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "read", input.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	now := time.Now().UTC()
	limits := s.runLimitsOf()
	refusals := s.checkRunPrerequisites(r.Context(), runbook, input, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"runbookId": runbook.ID, "runbookName": runbook.Name, "runbookVersion": domain.RunbookVersion(runbook),
		"steps":    s.planSteps(runbook, input.TargetIDs),
		"refusals": refusals, "runTimeoutSeconds": int(limits.RunTimeout.Seconds()),
	})
}

// planSteps is each step of a procedure as a dry run reports it: what it would
// do, where, what it would check and how long it has.
//
// It is one function because a group's failover plan is read through the same
// screens a hand-written procedure is, and a second copy of this loop would be
// a second answer to "what would this do".
func (s *Server) planSteps(runbook domain.Runbook, targetIDs []string) []runPlanStep {
	limits := s.runLimitsOf()
	steps := make([]runPlanStep, 0, len(runbook.Steps))
	for index, step := range runbook.Steps {
		timeout := int(limits.StepTimeout.Seconds())
		if step.TimeoutSeconds > 0 {
			timeout = step.TimeoutSeconds
		}
		plan := runPlanStep{
			Index: index, Name: step.Name, Kind: domain.RunStepKind(step), Operation: step.Operation,
			// The nodes this step would act on, which is the step's own node
			// where it names one. A failover fences one server and promotes
			// another, so a dry run that reported every step against every node
			// would be describing a procedure nobody wrote.
			TargetIDs: domain.StepTargets(step, targetIDs),
			OnFailure: domain.RunStepFailurePolicy(step), TimeoutSeconds: timeout,
		}
		switch plan.Kind {
		case domain.RunStepWait, domain.RunStepVerify, domain.RunStepBranch:
			plan.Checks = conditionWords(step.Condition)
			plan.WaitsForNewReading = step.Condition != nil && actionBefore(runbook.Steps, index)
		case domain.RunStepApproval:
			plan.Checks = fmt.Sprintf("a person, within %s", limits.ApprovalValidity)
		case domain.RunStepNotify:
			plan.Checks = fmt.Sprintf("%d notification routes", len(step.NotifyRouteIDs))
		}
		steps = append(steps, plan)
	}
	return steps
}

// actionBefore reports whether any step before this one touches the host. A
// check that follows one reads only what the node reported afterwards, so it
// waits for that reading; a check with no action before it reads what the node
// has already said.
//
// It reads the procedure as written rather than the way a branch may take
// through it, so a check that only sometimes follows an action is shown as
// waiting. Promising a wait that does not happen costs an operator nothing;
// the other way round costs them the wait they did not plan for.
func actionBefore(steps []domain.RunbookStep, index int) bool {
	for _, step := range steps[:min(index, len(steps))] {
		if domain.RunStepKind(step) == domain.RunStepAction {
			return true
		}
	}
	return false
}

// createRunbookRun starts a procedure. A run begins because a person asked for
// one; nothing in the product starts one on its own.
func (s *Server) createRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	runbook, input, ok := s.resolveRunRequest(w, r, true)
	if !ok {
		return
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "create", input.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	// A procedure is not a way round a grant. See runbook_server_steps.go.
	if refusal := s.serverStepsRefused(r, runbook, input.TargetIDs, domain.ProtectionGroup{}); refusal != "" {
		writeError(w, http.StatusForbidden, "access_denied", refusal)
		return
	}
	now := time.Now().UTC()
	if refusals := s.checkRunPrerequisites(r.Context(), runbook, input, now); len(refusals) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    map[string]string{"code": "run_refused", "message": refusals[0].Reason},
			"refusals": refusals,
		})
		return
	}
	run := s.buildRun(runbook, input, s.subjectFromRequest(r), now)
	events := []domain.RunbookTimelineEvent{{
		RunID: run.ID, At: now, Event: "requested", StepIndex: -1, Actor: run.RequestedBy,
		Detail:   fmt.Sprintf("%s version %d on %s", run.RunbookName, run.RunbookVersion, s.resourceName(input.TargetIDs[0])),
		Evidence: auditCut(runRequestedEvidence(run), runEvidenceLimit),
	}}
	if err := s.runs.CreateRun(r.Context(), run, nil, events); err != nil {
		status, code, message := runStoreError(err)
		writeError(w, status, code, message)
		return
	}
	s.advanceRun(r.Context(), run.ID)
	stored, _, err := s.runs.Run(r.Context(), run.ID)
	if err != nil {
		stored = run
	}
	s.auditRun(r, stored, "requested", runRequestedEvidence(run))
	readable := s.resourceAuthorizer(r, "runbook-runs", "read")
	writeJSON(w, http.StatusCreated, s.decorateRun(r, stored, readable))
}

// approveRunbookRun records one person's decision. The approval binds to the
// exact version of the procedure and the exact targets that were shown; if
// either changed, a fresh approval is asked for instead.
func (s *Server) approveRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	run, readable, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "approve", run.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "execution target scope is not assigned")
		return
	}
	if run.Status != domain.RunAwaitingApproval {
		writeError(w, http.StatusConflict, "run_not_awaiting_approval", "this execution is not waiting for an approval")
		return
	}
	approval, found, err := s.runs.ApprovalForRun(r.Context(), run.ID, run.Cursor)
	if err != nil || !found {
		writeError(w, http.StatusConflict, "run_not_awaiting_approval", "this execution has no approval to decide")
		return
	}
	approver := s.subjectFromRequest(r)
	if approval.RequestedBy == approver && !s.authorizeAllTargets(r, "runbook-runs", "approve-self", run.TargetIDs) {
		writeError(w, http.StatusConflict, "self_approval_refused",
			"the requester cannot approve their own execution; this needs a second identity, or a role holding runbook-runs:approve-self")
		return
	}
	now := time.Now().UTC()
	if err := domain.ApprovalUsable(approval, now); err != nil {
		writeError(w, http.StatusConflict, "approval_expired", err.Error())
		return
	}
	// What was on the screen must still be what is in front of the engine.
	if err := domain.ApprovalMatches(approval, run); err != nil {
		approval.Status = domain.ApprovalStale
		approval.DecidedAt = &now
		_ = s.runs.SaveApproval(r.Context(), approval)
		writeError(w, http.StatusConflict, "approval_stale", err.Error()+"; ask for it again")
		return
	}
	if run.DeclarationID == "" {
		if refusals := s.procedureStopsRefused(r.Context(), run.Procedure[run.Cursor:], run.TargetIDs); len(refusals) > 0 {
			writeError(w, http.StatusConflict, "stop_refused", refusals[0].Reason)
			return
		}
	}
	approval.Status = domain.ApprovalGranted
	approval.ApprovedBy = approver
	approval.Reason = auditCut(input.Reason, ruleReasonLimit)
	approval.DecidedAt = &now

	expected := run.UpdatedAt
	if run.Cursor >= 0 && run.Cursor < len(run.Steps) {
		step := &run.Steps[run.Cursor]
		step.Status = domain.RunStepSucceeded
		step.FinishedAt = &now
		step.Decision = "approved by " + approver
		step.Evidence = approval.Reason
	}
	events := s.moveRun(&run, domain.RunEventApproved, now, run.Cursor, approver, "approved")
	next, done := domain.NextStep(run.Procedure, run.Cursor, domain.ConditionTrue)
	if done {
		run.Cursor = len(run.Steps)
		events = append(events, s.moveRun(&run, domain.RunEventFinished, now, -1, approver, "every step is done")...)
	} else {
		run.Cursor = next
	}
	run.UpdatedAt = now
	// The decision and the move it authorises commit together, so the record
	// can never say one person approved while the approval names another.
	if err := s.runs.SaveRun(r.Context(), run, expected, events, &approval); err != nil {
		status, code, message := runStoreError(err)
		writeError(w, status, code, message)
		return
	}
	s.advanceRun(r.Context(), run.ID)
	stored, _, _ := s.runs.Run(r.Context(), run.ID)
	s.auditRun(r, stored, "approved", approval.Reason)
	writeJSON(w, http.StatusOK, s.decorateRun(r, stored, readable))
}

// stopRunbookRun ends an execution wherever it is. What was already done stays
// recorded, and the record says what each step was left at.
func (s *Server) stopRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	run, readable, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "stop", run.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "execution target scope is not assigned")
		return
	}
	if domain.RunFinished(run.Status) {
		writeError(w, http.StatusConflict, "run_finished", "this execution is already "+run.Status)
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	// Re-read under the engine's lock: a step may have moved between the scope
	// check and here, and the stop must record where it really was.
	current, found, err := s.runs.Run(r.Context(), run.ID)
	if err != nil || !found {
		writeError(w, http.StatusBadGateway, "runs_unreadable", "the execution could not be read")
		return
	}
	if domain.RunFinished(current.Status) {
		writeError(w, http.StatusConflict, "run_finished", "this execution is already "+current.Status)
		return
	}
	now := time.Now().UTC()
	expected := current.UpdatedAt
	stopper := s.subjectFromRequest(r)
	current.StoppedBy = stopper
	current.StopReason = auditCut(input.Reason, ruleReasonLimit)
	events := []domain.RunbookTimelineEvent{}
	for index := range current.Steps {
		step := &current.Steps[index]
		switch step.Status {
		case domain.RunStepPending:
			step.Status = domain.RunStepSkipped
			step.Decision = "the execution was stopped before this step"
		case domain.RunStepRunning, domain.RunStepDispatched:
			// A step the node holds is left as it was found: whether it ran is
			// not something stopping the procedure can answer.
			left := step.Status
			step.Status = domain.RunStepStopped
			step.FinishedAt = &now
			step.Decision = fmt.Sprintf("stopped while %s", left)
			events = append(events, s.event(&current, now, "step-stopped", index, stopper, step.Decision, step.Evidence))
			if step.OperationID != "" {
				if operation, ok := s.store.Operation(step.OperationID); ok && operation.Status == "pending" {
					operation.Status = "failed"
					operation.Error = "the execution was stopped before this step was claimed"
					operation.FinishedAt = &now
					s.store.PutOperation(operation)
				}
			}
		}
	}
	events = append(events, s.moveRun(&current, domain.RunEventStopped, now, current.Cursor, stopper, current.StopReason)...)
	current.UpdatedAt = now
	if err := s.runs.SaveRun(r.Context(), current, expected, events, nil); err != nil {
		status, code, message := runStoreError(err)
		writeError(w, status, code, message)
		return
	}
	s.auditRun(r, current, "stopped", current.StopReason)
	writeJSON(w, http.StatusOK, s.decorateRun(r, current, readable))
}

// ---- the record, downloaded ----

// timelineRecord is one line of a run's record as a download reads it.
type timelineRecord struct {
	Run       string `json:"run"`
	RunbookID string `json:"runbookId"`
	Sequence  string `json:"sequence"`
	At        string `json:"at"`
	Event     string `json:"event"`
	Step      string `json:"step"`
	StepName  string `json:"stepName"`
	Actor     string `json:"actor"`
	Detail    string `json:"detail"`
	Evidence  string `json:"evidence"`
}

var timelineRecordColumns = []string{"run", "runbook_id", "sequence", "at", "event", "step", "step_name", "actor", "detail", "evidence"}

func (t timelineRecord) cells() []string {
	return []string{t.Run, t.RunbookID, t.Sequence, t.At, t.Event, t.Step, t.StepName, t.Actor, t.Detail, t.Evidence}
}

// getRunbookRunTimeline answers a run's record as JSON or CSV. It is the
// record of who asked, who approved and why, the version of the procedure, and
// each step's start, end, result, evidence and the decision that followed.
func (s *Server) getRunbookRunTimeline(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	run, _, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	// A record names every node the run touched, so it is answered only to a
	// reader who may read all of them.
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
	stepName := func(index int) string {
		if index < 0 || index >= len(run.Steps) {
			return ""
		}
		return run.Steps[index].Name
	}
	items := make([]timelineRecord, 0, len(events))
	for _, event := range events {
		step := ""
		if event.StepIndex >= 0 {
			step = strconv.Itoa(event.StepIndex)
		}
		stamp := event.At
		items = append(items, timelineRecord{
			Run: event.RunID, RunbookID: run.RunbookID, Sequence: strconv.Itoa(event.Sequence),
			At: query.at(&stamp), Event: event.Event, Step: step, StepName: stepName(event.StepIndex),
			Actor: event.Actor, Detail: event.Detail, Evidence: event.Evidence,
		})
	}
	writeExport(w, "run-"+run.ID, query, false, timelineRecordColumns, items, timelineRecord.cells)
}

// ---- what a person found on the host ----

// The three things a person may do with a run the engine handed over. Each is
// a sentence about the host, not about the screen: the engine stopped because
// it could not tell whether the step took effect, and only somebody who has
// looked can say.
const (
	observeContinue = "continue"
	observeAgain    = "again"
	observeStop     = "stop"
)

// observeRunbookRun records what a person found on a host the engine could not
// account for, and carries out what they chose to do about it. It is the only
// way out of needs_person other than stopping, and it exists because the
// alternative -- a run that can only ever be stopped -- means every unknown
// outcome in a recovery ends with somebody doing the rest of the recovery by
// hand, outside the record.
//
// What makes it safe is not the endpoint but what it demands: the approve
// permission, a second identity, and a sentence saying what was seen. Running
// the step again is a new idempotency key, which is the one way to make an
// action really reach a host that may already have had it -- so it happens
// only on an explicit choice, never on a retry, a sweep or a restart.
func (s *Server) observeRunbookRun(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	var input struct {
		Observation string `json:"observation"`
		Choice      string `json:"choice"`
		// ExtendSeconds is more time for a run already past its limit, which
		// is refused unless the person asking for it says how much.
		ExtendSeconds int `json:"extendSeconds"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	switch input.Choice {
	case observeContinue, observeAgain, observeStop:
	default:
		writeError(w, http.StatusBadRequest, "invalid_choice",
			"choice is continue (the step did take effect), again (it did not) or stop")
		return
	}
	observation := strings.TrimSpace(input.Observation)
	if observation == "" {
		// The record of why a half-finished recovery was let through is the
		// whole point of asking a person, so there is no path past this.
		writeError(w, http.StatusBadRequest, "invalid_reason", "say what you found on the host")
		return
	}
	observation = auditCut(observation, ruleReasonLimit)
	run, readable, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	// The same permission as approving the run, because it is the same
	// judgement: whether this fleet may be acted on next.
	if !s.authorizeAllTargets(r, "runbook-runs", "approve", run.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "execution target scope is not assigned")
		return
	}
	observer := s.subjectFromRequest(r)
	// The same separation rule as an approval. Somebody has to have looked
	// who is not the person whose procedure this was.
	if run.RequestedBy == observer && !s.authorizeAllTargets(r, "runbook-runs", "approve-self", run.TargetIDs) {
		writeError(w, http.StatusConflict, "self_observation_refused",
			"the person who asked for this execution cannot also record what was found on the host; "+
				"this needs a second identity, or a role holding runbook-runs:approve-self")
		return
	}
	// Held while the run is read and written, and released before the engine
	// is asked to carry on: advanceRun takes the same lock. Two people looking
	// at the same handover is the ordinary case, and the second one's choice
	// must land on the run as the first one left it or not at all.
	s.runMu.Lock()
	decided := false
	defer func() {
		if !decided {
			s.runMu.Unlock()
		}
	}()
	current, found, err := s.runs.Run(r.Context(), run.ID)
	if err != nil || !found {
		writeError(w, http.StatusBadGateway, "runs_unreadable", "the execution could not be read")
		return
	}
	if current.Status != domain.RunNeedsPerson {
		writeError(w, http.StatusConflict, "run_not_awaiting_person",
			"this execution is "+current.Status+" and is not waiting for anybody to record what they found")
		return
	}
	now := time.Now().UTC()
	expected := current.UpdatedAt
	events := []domain.RunbookTimelineEvent{}
	step := &current.Steps[min(max(current.Cursor, 0), len(current.Steps)-1)]
	// What was found goes on the record before anything is decided on it, so
	// the record reads the way it happened even if the move below is refused.
	events = append(events, s.event(&current, now, "observed", step.Index, observer,
		observationDetail(input.Choice, s.resourceName(current.TargetIDs[0])), observation))

	if input.Choice != observeStop {
		if extended, refusal := s.extendRun(&current, input.ExtendSeconds, now, observer); refusal != nil {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    map[string]string{"code": refusal.Limit, "message": refusal.Reason},
				"refusals": []runRefusal{*refusal},
			})
			return
		} else if extended != nil {
			events = append(events, *extended)
		}
	}

	switch input.Choice {
	case observeStop:
		current.StoppedBy = observer
		current.StopReason = observation
		step.Decision = "stopped by " + observer
		step.Observation, step.ObservedBy = observation, observer
		step.AnsweredAt = &now
		events = append(events, s.moveRun(&current, domain.RunEventStopped, now, step.Index, observer, observation)...)
	case observeContinue:
		// The step keeps the status the engine gave it. Nothing was verified:
		// a person says the host carries the change, and the record says that
		// is who says so. A run that reads "succeeded" on the strength of
		// somebody's word is the thing this whole item is against.
		//
		// And the record does not say what they found, because this product
		// does not know. Carrying on past a step whose outcome is unknown is
		// one answer to two different situations -- the person checked the
		// host by hand and it had taken effect, or it had not and they want
		// the run to go on anyway -- and nothing here can tell them apart.
		// Measured in the field: an operator wrote that side A's agent was
		// gone so the hold could never settle and the run should carry on to
		// the power fence, and this line said they had found that the step
		// took effect, while the branch immediately after it branched on the
		// step being unknown. One run asserting both.
		step.Decision = "a person decided this execution should carry on past this step: " + observer
		step.Observation, step.ObservedBy = observation, observer
		// The step finished when it finished. Answering it is a separate
		// moment and gets a field of its own.
		//
		// This overwrote finishedAt, so a step's own duration absorbed
		// however long the person took to answer. Measured on a real run: a
		// fence step that gave up after 123.97s read 124.96s once the answer
		// landed, and the only way to get the step's own figure was to read
		// the run before anybody answered. The record exists to say where the
		// recovery time went, and the wait for a person is the part of it an
		// examiner asks about -- which means it has to be a figure beside the
		// step's, not added into it.
		step.AnsweredAt = &now
		if step.FinishedAt == nil {
			step.FinishedAt = &now
		}
		step.WaitingForNewReading = false
		events = append(events, s.moveRun(&current, domain.RunEventObservedDone, now, step.Index, observer, observation)...)
		next, done := domain.NextStep(current.Procedure, step.Index, domain.ConditionTrue)
		if done {
			current.Cursor = len(current.Steps)
			events = append(events, s.moveRun(&current, domain.RunEventFinished, now, -1, observer, "every step is done")...)
		} else {
			current.Cursor = next
		}
	case observeAgain:
		if refusal := s.rerunRefusal(r.Context(), current, *step, now); refusal != nil {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    map[string]string{"code": "run_refused", "message": refusal.Reason},
				"refusals": []runRefusal{*refusal},
			})
			return
		}
		step.Reruns++
		step.Observation, step.ObservedBy = observation, observer
		step.AnsweredAt = &now
		if step.Kind == domain.RunStepAction {
			// A new key, because the agent answers a key it has already seen
			// from its ledger without touching the host. This is the only
			// place a key is ever replaced, and it takes a person saying they
			// looked.
			step.IdempotencyKey = domain.StepIdempotencyKey(current.ID, step.Index, current.RunbookVersion, step.Reruns)
		} else {
			// A check reads a fact and touches nothing, so there is no key to
			// replace. What it must not do is answer from the reading it
			// already failed on: whatever the person did to the host happened
			// after that, so the check waits for a reading taken after now --
			// and the node is asked for one, because a person who has just
			// put a host right is not going to wait out the five-minute
			// cadence to hear whether it worked.
			s.factsTouched(&current, now)
		}
		step.Status = domain.RunStepPending
		step.OperationID = ""
		step.Error = ""
		step.Evidence = ""
		step.FinishedAt = nil
		step.WaitingForNewReading = false
		// Not "found that this step did not take effect": the detail beside it
		// stopped claiming that and this did not, so the two surfaces of one
		// answer said different things about what the person had established.
		// Asking for a step again is a request, and their own words say why.
		step.Decision = fmt.Sprintf("a person asked for this step to be sent again: %s", observer)
		current.Cursor = step.Index
		events = append(events, s.moveRun(&current, domain.RunEventObservedRedo, now, step.Index, observer, observation)...)
	}
	current.UpdatedAt = now
	if err := s.runs.SaveRun(r.Context(), current, expected, events, nil); err != nil {
		status, code, message := runStoreError(err)
		writeError(w, status, code, message)
		return
	}
	// The decision is on the record; from here the engine owns the run again.
	decided = true
	s.runMu.Unlock()
	s.advanceRun(r.Context(), current.ID)
	stored, _, _ := s.runs.Run(r.Context(), current.ID)
	s.auditRun(r, stored, "observed-"+input.Choice, observation)
	writeJSON(w, http.StatusOK, s.decorateRun(r, stored, readable))
}

// observationDetail is the line the record carries beside what was found: what
// the person decided, in the words the console offered them.
func observationDetail(choice, node string) string {
	switch choice {
	case observeContinue:
		return "a person looked at " + node + " and decided this execution should carry on past this step. " +
			"What the step itself said is unchanged, and their own words are beside this"
	case observeAgain:
		return "a person looked at " + node + " and asked for the step to be sent again"
	default:
		return "a person looked at " + node + " and stopped the execution"
	}
}

// extendRun gives a run past its time limit more time, which only an explicit
// number of seconds from the person recording what they found can do. The run
// limit exists because a procedure that has been going for an hour is no
// longer the thing that will fix the incident; carrying on past it is a
// decision, so it is made by a person, in writing, and bounded.
func (s *Server) extendRun(run *domain.RunbookRun, seconds int, now time.Time, observer string) (*domain.RunbookTimelineEvent, *runRefusal) {
	if run.DeadlineAt == nil || now.Before(*run.DeadlineAt) {
		if seconds > 0 {
			return nil, &runRefusal{Limit: "run_not_past_deadline",
				Reason: "this execution still has time on its limit, so it cannot be given more"}
		}
		return nil, nil
	}
	limits := s.runLimitsOf()
	if seconds <= 0 {
		return nil, &runRefusal{Limit: "run_past_deadline",
			Reason: fmt.Sprintf("this execution has passed its %s limit, so carrying on needs more time asked for in so many seconds, "+
				"and no execution may run longer than %s from when it started", limits.RunTimeout, domain.RunLifetimeCap)}
	}
	started := run.CreatedAt
	if run.StartedAt != nil {
		started = *run.StartedAt
	}
	cap := started.Add(domain.RunLifetimeCap)
	if !now.Before(cap) {
		return nil, &runRefusal{Limit: "run_past_lifetime_cap",
			Reason: fmt.Sprintf("this execution started %s ago and no execution runs longer than %s, "+
				"so it cannot be given more time; what is left of this recovery is a new procedure", now.Sub(started).Round(time.Minute), domain.RunLifetimeCap)}
	}
	deadline := now.Add(time.Duration(seconds) * time.Second)
	if deadline.After(cap) {
		deadline = cap
	}
	run.DeadlineAt = &deadline
	event := s.event(run, now, "run-extended", run.Cursor, observer,
		fmt.Sprintf("a person gave this execution until %s, within the %s cap", deadline.Format(time.RFC3339), domain.RunLifetimeCap), "")
	return &event, nil
}

// rerunRefusal is every limit that still applies to sending a step again. The
// per-hour cap on one action against one node is the one that matters here: it
// is what stands between a recovery and a restart loop, and a person pressing
// the button is exactly the hand a loop needs.
func (s *Server) rerunRefusal(ctx context.Context, run domain.RunbookRun, step domain.RunbookRunStep, now time.Time) *runRefusal {
	declared := run.Procedure[step.Index]
	switch step.Kind {
	case domain.RunStepAction:
	case domain.RunStepWait, domain.RunStepVerify, domain.RunStepBranch:
		// A check reads a fact and sends nothing to a host, so it answers to
		// no action limit. Reading it again is what a person asks for when
		// they have put the host right by hand.
		return nil
	default:
		return &runRefusal{Limit: "step_kind",
			Reason: "a " + step.Kind + " step cannot be done again; carry on from the next step, or stop the execution"}
	}
	target := run.TargetIDs[0]
	limits := s.runLimitsOf()
	count, err := s.runs.CountActionsSince(ctx, target, declared.Operation, now.Add(-time.Hour))
	if err == nil && count >= limits.ActionsPerTargetPerHour {
		return &runRefusal{Limit: domain.LimitActionsPerHour,
			Reason: fmt.Sprintf("%s has already been sent %s %d times in the last hour, the most this node takes; "+
				"more than that is a crash loop rather than a recovery", s.resourceName(target), declared.Operation, count)}
	}
	return nil
}
