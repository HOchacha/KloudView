package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The engine carries out a written procedure. It is the only place a run
// moves, and it moves one step of the state machine per call, so every move is
// recorded before the next begins and a crash between two of them leaves the
// run exactly where its record says it is.
//
// Nothing here starts a run. A run begins when a person asks for one.

// runbookRuns is where executions are kept. Nil on a server with no database:
// a run is the record of what was done to a fleet and must outlive a restart,
// and the engine refuses to begin one it could not account for afterwards.
type runbookRuns interface {
	CreateRun(ctx context.Context, run domain.RunbookRun, approval *domain.RunbookApproval, events []domain.RunbookTimelineEvent) error
	// SaveRun commits a move of a run, the lines it wrote to the record and,
	// when the move decided one, the approval, all in one transaction. It
	// refuses with ErrRunChanged when expected is no longer the stored stamp.
	SaveRun(ctx context.Context, run domain.RunbookRun, expected time.Time, events []domain.RunbookTimelineEvent, approval *domain.RunbookApproval) error
	Run(ctx context.Context, id string) (domain.RunbookRun, bool, error)
	ListRuns(ctx context.Context, limit int) ([]domain.RunbookRun, error)
	// GroupRuns is each named group's finished runs, newest first and capped
	// per group. Readiness reads it on its own slower round.
	GroupRuns(ctx context.Context, groupIDs []string, perGroup int) (map[string][]domain.RunbookRun, error)
	LiveRuns(ctx context.Context) ([]domain.RunbookRun, error)
	RunsHoldingTarget(ctx context.Context, targetID string) ([]domain.RunbookRun, error)
	CountUnfinishedRuns(ctx context.Context) (int, error)
	StepByOperation(ctx context.Context, operationID string) (string, int, string, bool, error)
	StepByKey(ctx context.Context, key string) (string, int, string, bool, error)
	Approval(ctx context.Context, id string) (domain.RunbookApproval, bool, error)
	ApprovalForRun(ctx context.Context, runID string, stepIndex int) (domain.RunbookApproval, bool, error)
	SaveApproval(ctx context.Context, approval domain.RunbookApproval) error
	Timeline(ctx context.Context, runID string) ([]domain.RunbookTimelineEvent, error)
	RecordAction(ctx context.Context, targetID, action string, at time.Time) error
	CountActionsSince(ctx context.Context, targetID, action string, since time.Time) (int, error)
	PruneActions(ctx context.Context, before time.Time) (int64, error)
}

// WithRunbookRuns names where executions are kept.
func (s *Server) WithRunbookRuns(runs runbookRuns) *Server {
	s.runs = runs
	return s
}

// WithRunLimits replaces the engine's bounds.
func (s *Server) WithRunLimits(limits domain.RunLimits) *Server {
	s.runLimits = limits
	return s
}

// ParseRunLimits reads the engine's bounds from their settings, falling back to
// the defaults for anything unset or unreadable. One execution per node is not
// among them: two procedures on one node write over each other's work whatever
// an operator would prefer.
func ParseRunLimits(actionsPerHour, parallel, stepSeconds, runSeconds, approvalSeconds string) (domain.RunLimits, error) {
	limits := domain.DefaultRunLimits()
	type field struct {
		name  string
		raw   string
		apply func(int)
	}
	fields := []field{
		{"KLOUDVIEW_RUN_ACTIONS_PER_HOUR", actionsPerHour, func(v int) { limits.ActionsPerTargetPerHour = v }},
		{"KLOUDVIEW_RUN_PARALLEL", parallel, func(v int) { limits.ParallelRuns = v }},
		{"KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS", stepSeconds, func(v int) { limits.StepTimeout = time.Duration(v) * time.Second }},
		{"KLOUDVIEW_RUN_TIMEOUT_SECONDS", runSeconds, func(v int) { limits.RunTimeout = time.Duration(v) * time.Second }},
		{"KLOUDVIEW_RUN_APPROVAL_SECONDS", approvalSeconds, func(v int) { limits.ApprovalValidity = time.Duration(v) * time.Second }},
	}
	for _, f := range fields {
		if strings.TrimSpace(f.raw) == "" {
			continue
		}
		value, err := parsePositive(f.raw)
		if err != nil {
			return domain.DefaultRunLimits(), fmt.Errorf("%s must be a whole number above zero", f.name)
		}
		f.apply(value)
	}
	if limits.StepTimeout > limits.RunTimeout {
		return domain.DefaultRunLimits(), errors.New("KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS is longer than the whole run is allowed to take")
	}
	return limits, nil
}

// runLimitsOf is the engine's bounds, defaulted for a server built without any.
func (s *Server) runLimitsOf() domain.RunLimits {
	if s.runLimits.RunTimeout == 0 {
		return domain.DefaultRunLimits()
	}
	return s.runLimits
}

// runRefusal names the limit or check that refused a run, so the message an
// operator reads and the word the screen shows are the same.
type runRefusal struct {
	Limit  string `json:"limit"`
	Reason string `json:"reason"`
}

func (r runRefusal) Error() string { return r.Reason }

// checkRunPrerequisites is every reason a run would be refused before a step
// runs, in the order an operator would want to hear them. It reads and writes
// nothing, so the dry run calls exactly the same function as the start.
func (s *Server) checkRunPrerequisites(ctx context.Context, runbook domain.Runbook, input runRequest, now time.Time) []runRefusal {
	refusals := []runRefusal{}
	limits := s.runLimitsOf()
	targetIDs, groupID := input.TargetIDs, input.GroupID

	// A procedure stored before a drill needed an approval step, or one
	// written against a server that did not ask for it, is refused here
	// rather than part way through: the dry run calls this same function, so
	// an operator reads it before they start anything.
	if reason := domain.DrillApprovalRefusal(runbook.Steps); reason != "" {
		refusals = append(refusals, runRefusal{Limit: "drill_approval", Reason: reason})
	}
	// And a drill about a group following the finance profile is not asked for
	// until the person asking has recorded on what basis a copy of real
	// customer data may be restored. The rule is in the refusal rather than
	// behind a link, because the point of asking is that they read it: the dry
	// run calls this same function, so it is on the screen before anything
	// starts.
	refusals = append(refusals, s.drillCustomerDataRefusals(runbook, input.CustomerDataBasis)...)

	for _, target := range targetIDs {
		// Only the steps that act on this node. A procedure whose promote names
		// the standby asks nothing of the old primary, and refusing the run
		// because the old primary cannot promote would refuse every failover.
		steps := stepsForTarget(runbook.Steps, targetIDs, target)
		// A host whose agent cannot honour an idempotency key could be given a
		// step it has already run, so the procedure is refused here rather
		// than part way through, and the host is named.
		resource, ok := s.store.Resource(target)
		if !ok || resource.AgentID == "" {
			refusals = append(refusals, runRefusal{Limit: "target", Reason: fmt.Sprintf("%s is not managed by an agent", s.resourceName(target))})
			continue
		}
		agent, ok := s.store.Agent(resource.AgentID)
		if !ok || !slices.Contains(agent.Capabilities, domain.RunbookCapability) ||
			!slices.Contains(agent.Capabilities, domain.RunbookSafeCapability) {
			refusals = append(refusals, runRefusal{
				Limit: "agent_capability",
				Reason: fmt.Sprintf("the agent on %s does not report that it records a step before it runs it, refuses a repeated one, "+
					"and says when it collected what it reports, so this procedure cannot be run there until it is upgraded", s.resourceName(target)),
			})
		}
		// The privileged helper. Without it the agent can read a service's
		// state and change nothing: it runs as an unprivileged account with
		// NoNewPrivileges=true, and systemd refuses it every systemctl verb
		// but a read. A procedure that stops a service, promotes a standby or
		// moves an address is refused here rather than failing its first
		// action on the host, and the refusal says what to install.
		if needs := procedureNeedsActuator(steps); len(needs) > 0 {
			if !ok || !slices.Contains(agent.Capabilities, domain.ActuatorCapability) {
				refusals = append(refusals, runRefusal{
					Limit: "actuator_missing",
					Reason: fmt.Sprintf("%s has no KloudView actuator, so it cannot carry out %s. %s",
						s.resourceName(target), strings.Join(needs, ", "), domain.ActuatorInstallInstruction),
				})
			}
		}
		if held, err := s.runs.RunsHoldingTarget(ctx, target); err == nil && len(held) > 0 {
			refusals = append(refusals, runRefusal{
				Limit:  domain.LimitRunsPerTarget,
				Reason: fmt.Sprintf("%s is already running a procedure, %s; one node carries out one procedure at a time", s.resourceName(target), held[0].RunbookName),
			})
		}
		// The agent's own allow list is what decides whether a restart can
		// work at all, so a procedure that would be refused on the host is
		// refused here instead, where the message can name the setting and the
		// line to change. A list the agent did not report does not refuse:
		// unknown is not "no", and the restart would then fail on the agent's
		// own check, which is the honest outcome.
		for _, unit := range procedureServiceUnits(steps) {
			allowance := s.serviceAllowance(target, unit)
			if allowance.Known && !allowance.Allowed {
				refusals = append(refusals, runRefusal{
					Limit: "service_not_allowed",
					Reason: fmt.Sprintf("the agent on %s will not act on %s: %s does not list it. "+
						"To allow it, set this in the agent's environment file and restart the agent: %s",
						s.resourceName(target), unit, domain.AllowedServicesSetting, allowance.Change),
				})
			}
		}
		for _, action := range procedureActions(steps) {
			count, err := s.runs.CountActionsSince(ctx, target, action, now.Add(-time.Hour))
			if err != nil {
				continue
			}
			if count >= limits.ActionsPerTargetPerHour {
				refusals = append(refusals, runRefusal{
					Limit:  domain.LimitActionsPerHour,
					Reason: fmt.Sprintf("%s has already been sent %s %d times in the last hour, the most this node takes; more than that is a crash loop rather than a recovery", s.resourceName(target), action, count),
				})
			}
		}
	}

	// Never two writers, checked a second time. The procedure was held to this
	// when it was saved, and a procedure written by an older build or imported
	// was not: this is where such a one is refused, before a host is touched.
	for _, violation := range domain.UnapprovedChanges(runbook.Steps) {
		refusals = append(refusals, runRefusal{
			Limit:  domain.LimitUnapprovedChange,
			Reason: fmt.Sprintf("%q: %s", violation.Name, violation.Reason),
		})
	}
	for _, violation := range domain.UnfencedWrites(runbook.Steps) {
		refusals = append(refusals, runRefusal{
			Limit:  domain.LimitUnfencedWrite,
			Reason: fmt.Sprintf("%q: %s", violation.Name, violation.Reason),
		})
	}
	if groupID == "" {
		refusals = append(refusals, s.procedureStopsRefused(ctx, runbook.Steps, targetIDs)...)
	}
	// A step may name which of the run's nodes it acts on, which is what makes
	// a group's failover one procedure: the old primary is fenced and the
	// standby is promoted. A step naming a node this run does not carry would
	// act on nothing, and a procedure that silently does nothing on a disaster
	// day is worse than one that is refused.
	for _, step := range runbook.Steps {
		if step.TargetID == "" {
			continue
		}
		if !slices.Contains(targetIDs, step.TargetID) {
			refusals = append(refusals, runRefusal{
				Limit: domain.LimitStepTarget,
				Reason: fmt.Sprintf("%q acts on %s, which is not one of the nodes this run was asked for (%s)",
					step.Name, step.TargetID, strings.Join(targetIDs, ", ")),
			})
		}
	}
	// A step that reads a protection group -- the evidence recheck, the
	// standby's position, the traffic switch, the service proof -- has nothing
	// to read in a run that names no group.
	if groupID == "" {
		for _, step := range runbook.Steps {
			if domain.RunStepKind(step) != domain.RunStepServer || !domain.GroupServerStep(step.Operation) {
				continue
			}
			refusals = append(refusals, runRefusal{
				Limit: domain.LimitGroupStep,
				Reason: fmt.Sprintf("%q is %s, which reads a protection group, and this run names none. "+
					"A failover, a failback and a planned switch are started from the group they are about",
					step.Name, step.Operation),
			})
		}
	}
	if running, err := s.runs.CountUnfinishedRuns(ctx); err == nil && running >= limits.ParallelRuns {
		refusals = append(refusals, runRefusal{
			Limit:  domain.LimitParallelRuns,
			Reason: fmt.Sprintf("%d procedures are already under way, the most this server carries at once", running),
		})
	}
	return refusals
}

// stepsForTarget is the steps of a procedure that act on one node: the ones
// naming it, and the ones naming no node at all, which act on every target.
func stepsForTarget(steps []domain.RunbookStep, runTargets []string, target string) []domain.RunbookStep {
	acting := make([]domain.RunbookStep, 0, len(steps))
	for _, step := range steps {
		if slices.Contains(domain.StepTargets(step, runTargets), target) {
			acting = append(acting, step)
		}
	}
	return acting
}

// procedureServiceUnits is every unit a procedure would act on, counted once.
// It reads the step's own parameter rather than the run's subject, so a
// procedure an operator wrote is held to the same list as a built-in, and it
// covers every verb and not only the restart: a node whose allow list does not
// name a unit will not let the agent fence or start it either.
func procedureServiceUnits(steps []domain.RunbookStep) []string {
	units := []string{}
	for _, step := range steps {
		if domain.ServiceUnitAction(step.Operation) && step.Parameters["service"] != "" {
			units = append(units, domain.ServiceUnitName(step.Parameters["service"]))
		}
		if domain.ServiceUnitAction(step.UndoOperation) && step.UndoParameters["service"] != "" {
			units = append(units, domain.ServiceUnitName(step.UndoParameters["service"]))
		}
	}
	slices.Sort(units)
	return slices.Compact(units)
}

// procedureNeedsActuator names the actions in a procedure that a host cannot
// carry out without the privileged helper, counted once and in a stable order.
// service.restart is not among them: a host installed before the helper
// existed, where the agent was given root, still restarts services.
func procedureNeedsActuator(steps []domain.RunbookStep) []string {
	actions := []string{}
	for _, action := range procedureActions(steps) {
		if domain.ActuatorActionNeedsHelper(action) {
			actions = append(actions, action)
		}
	}
	return actions
}

// procedureActions is every typed action a procedure would send, counted once.
func procedureActions(steps []domain.RunbookStep) []string {
	actions := []string{}
	for _, step := range steps {
		if domain.RunStepKind(step) == domain.RunStepAction && step.Operation != "" {
			actions = append(actions, step.Operation)
		}
		if step.UndoOperation != "" {
			actions = append(actions, step.UndoOperation)
		}
	}
	slices.Sort(actions)
	return slices.Compact(actions)
}

// ---- starting ----

// buildRun is the run a procedure and its targets would make, with every step
// pending and its key already settled. Nothing is written.
//
// service names the unit a recovery is about, empty for a procedure that is
// not. Where it is named, the run records what was wrong with that service at
// this moment and never recomputes it: a run outlives the reading it was
// started from, and a record that cannot say what was decided on is not a
// record.
func (s *Server) buildRun(runbook domain.Runbook, input runRequest, requestedBy string, now time.Time) domain.RunbookRun {
	version := domain.RunbookVersion(runbook)
	targetIDs, reason, service := input.TargetIDs, input.Reason, input.Service
	run := domain.RunbookRun{
		ID:                 fmt.Sprintf("run-%d", now.UnixNano()),
		RunbookID:          runbook.ID,
		RunbookName:        runbook.Name,
		RunbookVersion:     version,
		StepsFingerprint:   domain.StepsFingerprint(runbook.Steps),
		Procedure:          runbook.Steps,
		TargetIDs:          targetIDs,
		TargetsFingerprint: domain.TargetsFingerprint(targetIDs),
		Status:             domain.RunRunning,
		RequestedBy:        requestedBy,
		Reason:             reason,
		CustomerDataBasis:  input.CustomerDataBasis,
		// The group a failover, a failback or a planned switch is of. A
		// hand-written run names none, and the prerequisite check reads the
		// same field, so the run and the refusals cannot disagree about it.
		GroupID:   input.GroupID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	deadline := now.Add(s.runLimitsOf().RunTimeout)
	run.DeadlineAt = &deadline
	if service != "" {
		if resource, ok := s.store.Resource(targetIDs[0]); ok {
			run.Subject = s.runSubject(resource, domain.ServiceUnitName(service), now)
		}
	}
	for index, step := range runbook.Steps {
		run.Steps = append(run.Steps, domain.RunbookRunStep{
			Index:          index,
			Name:           step.Name,
			Kind:           domain.RunStepKind(step),
			Operation:      step.Operation,
			OnFailure:      domain.RunStepFailurePolicy(step),
			Status:         domain.RunStepPending,
			IdempotencyKey: domain.StepIdempotencyKey(run.ID, index, version, 0),
		})
	}
	return run
}

// ---- the engine loop ----

// advanceRun does as much of a run as can be done without waiting. It is
// serialized across the server: two advances racing, an agent's completion and
// the sweep, must not both send the same step.
func (s *Server) advanceRun(ctx context.Context, runID string) {
	if s.runs == nil {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	// A procedure has at most twenty steps, each of which can move a bounded
	// number of times, so this bound is a guard against a logic error rather
	// than a real ceiling.
	for turn := 0; turn < 200; turn++ {
		run, ok, err := s.runs.Run(ctx, runID)
		if err != nil || !ok {
			return
		}
		if !domain.RunLive(run.Status) {
			// Once the run is over, the declaration that authorised it is
			// spent. Nothing else wrote that status, which left a group that
			// had been failed over once with a started declaration standing
			// for ever: declaring again was refused as already declared,
			// withdrawing was refused because a host had been touched, and
			// starting again was refused because one declaration authorises
			// one run. The way home was the first thing to hit it and a second
			// failover years later would have hit it the same way.
			//
			// A run waiting for a person is not over: it goes on from what
			// they record, so its declaration still stands.
			if domain.RunFinished(run.Status) {
				s.spendDeclaration(ctx, run)
			}
			return
		}
		expected := run.UpdatedAt
		now := time.Now().UTC()
		advance := s.stepRun(ctx, &run, now)
		if !advance.moved {
			return
		}
		// The save is a compare-and-set on this stamp, so a move has to carry
		// one strictly later than the move it read. Two advances inside one
		// tick of the clock would otherwise both land.
		if !now.After(expected) {
			now = expected.Add(time.Microsecond)
		}
		run.UpdatedAt = now
		if err := s.runs.SaveRun(ctx, run, expected, advance.events, advance.approval); err != nil {
			// ErrRunChanged means somebody else moved it; their advance is as
			// good as this one and the next trigger picks it up.
			return
		}
	}
}

// runAdvance is one move of a run: the lines it wrote to the record, and the
// approval decision that has to land in the same transaction as the move, or
// not at all. An approval committed on its own can leave the record saying one
// person approved while the approval itself names another, or says it expired
// while the run says it was granted. In an incident that record is the only
// account of who authorised what, so the two move together or neither moves.
type runAdvance struct {
	events   []domain.RunbookTimelineEvent
	approval *domain.RunbookApproval
	moved    bool
}

// advanced lifts a move that touches no approval into a runAdvance.
func advanced(events []domain.RunbookTimelineEvent, moved bool) runAdvance {
	return runAdvance{events: events, moved: moved}
}

// stepRun moves a run by one move of the state machine and returns what it
// wrote to the record. It returns false when there is nothing to do yet,
// which is how a wait, an approval and a dispatched step all come to rest.
func (s *Server) stepRun(ctx context.Context, run *domain.RunbookRun, now time.Time) runAdvance {
	if run.DeadlineAt != nil && !now.Before(*run.DeadlineAt) {
		return advanced(s.moveRun(run, domain.RunEventRunTimeout, now, -1, "", fmt.Sprintf("the procedure passed its %s limit", s.runLimitsOf().RunTimeout)), true)
	}
	if run.Status == domain.RunAwaitingApproval {
		return s.pollApproval(ctx, run, now)
	}
	if run.Cursor < 0 || run.Cursor >= len(run.Steps) {
		return advanced(s.moveRun(run, domain.RunEventFinished, now, -1, "", "every step is done"), true)
	}
	step := &run.Steps[run.Cursor]
	// An undo in flight outranks the step's own status: the step has already
	// failed, and what is still open is whether its rollback worked.
	if step.Undo != nil && step.Undo.Status == domain.RunStepDispatched {
		return advanced(s.pollUndo(run, step, now))
	}
	switch step.Status {
	case domain.RunStepPending:
		return s.beginStep(ctx, run, step, now)
	case domain.RunStepDispatched:
		return advanced(s.pollDispatchedStep(ctx, run, step, now))
	case domain.RunStepRunning:
		// A condition step is the only kind that rests in running: a wait, or a
		// check with nothing wrong but the node not having reported since the
		// action. An approval also rests here, and is reached by the status of
		// the run rather than of the step.
		switch step.Kind {
		case domain.RunStepWait, domain.RunStepVerify, domain.RunStepBranch:
			return advanced(s.pollCondition(ctx, run, step, now))
		case domain.RunStepServer:
			// A server step waiting on people rather than on a host.
			return advanced(s.pollServerStep(run, step, now))
		}
		return runAdvance{}
	default:
		return runAdvance{}
	}
}

// beginStep starts the step the cursor is on, by its kind.
// noteFirstAction writes the moment a run first changed a host onto the
// declaration that authorised it, once. A failure to write it is logged and
// does not stop the run: the alternative is a failover that stops half way
// because a record of when it started could not be kept, and the run is the
// thing somebody is depending on.
func (s *Server) noteFirstAction(ctx context.Context, run domain.RunbookRun, step domain.RunbookStep,
	now time.Time) {
	if s.declarations == nil || run.DeclarationID == "" || !domain.StepChangesAHost(step) {
		return
	}
	declaration, found, err := s.declarations.Declaration(ctx, run.DeclarationID)
	if err != nil || !found || declaration.FirstActionAt != nil {
		return
	}
	expected := declaration.UpdatedAt
	declaration.FirstActionAt = &now
	declaration.UpdatedAt = now
	if err := s.declarations.SaveDeclaration(ctx, declaration, expected); err != nil {
		slog.Warn("first action not recorded on the declaration", "run", run.ID,
			"declaration", run.DeclarationID, "error", err)
	}
}

func (s *Server) beginStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) runAdvance {
	declared := run.Procedure[step.Index]
	deadline := domain.StepDeadline(declared, now, s.runLimitsOf(), run.DeadlineAt)
	step.StartedAt = &now
	step.DeadlineAt = &deadline

	// Never two writers, the third and last place. The procedure was held to
	// carrying a fence on every path into this step when it was saved and again
	// when the run was asked for; what is read here is the run's own record, so
	// a fence that was asked for and proved nothing stops the run even though
	// the procedure was right.
	//
	// It rests unknown rather than failing. A failure is something a procedure's
	// policy acts on, and there is no policy for this: a person has to settle
	// whether the old server can still write, and nothing else moves until they
	// have.
	// Two questions, and the run has to satisfy both. The first is what this
	// run itself did: the servers the group named and the nodes its own fence
	// steps aimed at. The second is what this server's own records say -- which
	// protection group the cluster, the address, the traffic or the unit
	// belongs to, and who else could still be writing it -- because the run says
	// whatever its author wanted it to say. See write_ownership.go.
	//
	// The second is asked again at every step, so a group edited after the
	// approval, or a host that began reporting a primary a minute ago, is
	// caught before the next write rather than only at the first.
	if refusal := s.writeRefused(ctx, *run, step.Index); refusal != "" {
		step.Error = refusal
		step.Evidence = refusal
		return advanced(s.unknownStep(run, step, now, refusal), true)
	}

	// And never a group's live primary stopped by a run that is not that
	// group's own. A power cut is held to the same rule inside its own step,
	// after reading whether it already went out before a restart.
	if step.Kind == domain.RunStepAction {
		if refusal := s.stepStopRefused(ctx, *run, step.Index); refusal != "" {
			step.Error, step.Evidence = refusal, refusal
			return advanced(s.unknownStep(run, step, now, refusal), true)
		}
	}

	// Once a host has been changed there is nothing to withdraw, and the
	// declaration has to know. It is recorded before the step runs rather than
	// after: a step that reached a host and then failed still reached it.
	s.noteFirstAction(ctx, *run, declared, now)

	switch step.Kind {
	case domain.RunStepAction:
		return advanced(s.dispatchAction(ctx, run, step, declared, now))
	case domain.RunStepVerify, domain.RunStepWait, domain.RunStepBranch:
		return advanced(s.pollCondition(ctx, run, step, now))
	case domain.RunStepApproval:
		return s.openApproval(ctx, run, step, now)
	case domain.RunStepNotify:
		return advanced(s.sendNotify(run, step, declared, now))
	case domain.RunStepServer:
		// Work this server does itself, from outside a host that may not be
		// answering. See runbook_server_steps.go.
		return advanced(s.runServerStep(ctx, run, step, declared, now))
	default:
		step.Error = step.Kind + " is not a step kind the engine carries out"
		return advanced(s.failStep(ctx, run, step, declared, now, step.Error), true)
	}
}

func derefCondition(condition *domain.RunCondition) domain.RunCondition {
	if condition == nil {
		return domain.RunCondition{}
	}
	return *condition
}

// dispatchAction sends one typed action to the node's agent. The operation
// carries the step's idempotency key, which is what lets the agent refuse a
// repeat and answer with the result it recorded.
func (s *Server) dispatchAction(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	// A step that already carries an operation was sent before a restart. It is
	// never sent again: the record says it went out, and what it did is
	// something only the agent can answer. stepRun reaches a dispatched step
	// through pollDispatchedStep rather than here, so in the engine as it
	// stands this is the second line and not the first. It is kept because a
	// node restarted twice is the thing this whole item exists to prevent, and
	// the cost of a guard that is usually redundant is one branch.
	if step.OperationID != "" {
		step.Status = domain.RunStepDispatched
		return nil, false
	}
	// The nodes this step acts on: the one it names, or every target of the
	// run. A promote that went to both sides of a failover is the failure this
	// whole product is against, so the step's own node is what is sent to.
	targets := domain.StepTargets(declared, run.TargetIDs)
	if len(targets) == 0 {
		step.Error = fmt.Sprintf("%s acts on %s, which is not one of this run's nodes", declared.Operation, declared.TargetID)
		return s.unknownStep(run, step, now, step.Error), true
	}
	operation := domain.Operation{
		ID:             fmt.Sprintf("operation-%s-%d", run.ID, step.Index),
		Type:           declared.Operation,
		Status:         "pending",
		TargetIDs:      targets,
		Parameters:     declared.Parameters,
		RequestedBy:    run.RequestedBy,
		Reason:         run.Reason,
		CreatedAt:      now,
		UpdatedAt:      now,
		RunID:          run.ID,
		IdempotencyKey: step.IdempotencyKey,
		StepIndex:      step.Index,
	}
	s.store.PutOperation(operation)
	for _, target := range targets {
		_ = s.runs.RecordAction(ctx, target, declared.Operation, now)
	}
	step.OperationID = operation.ID
	step.Status = domain.RunStepDispatched
	step.Attempts++
	return s.moveRun(run, domain.RunEventStepDispatched, now, step.Index, "",
		fmt.Sprintf("%s sent to %s", declared.Operation, s.resourceNames(targets))), true
}

// factsTouched records that an action has just finished on this run's nodes.
// From here a condition about one of them is read only from a reading the node
// collected afterwards, because what it said before describes the state the
// action was meant to change. The node is asked for that reading now rather
// than on its five-minute cadence, which no recovery can wait out.
//
// The instant is the server's own clock as it records the outcome, which is at
// or after the moment the host was touched, so the line is never drawn early.
// It is the engine's only answer for a step the agent answered from its ledger,
// where the host was touched before this server was even running.
func (s *Server) factsTouched(run *domain.RunbookRun, now time.Time) {
	if run.FactsAfter == nil {
		run.FactsAfter = map[string]time.Time{}
	}
	for _, target := range run.TargetIDs {
		if held, ok := run.FactsAfter[target]; !ok || held.Before(now) {
			run.FactsAfter[target] = now
		}
		if resource, ok := s.store.Resource(target); ok {
			s.facts.askForInventory(resource.AgentID, now)
		}
	}
}

// askForReading asks this run's nodes to collect now, because a check is
// resting on a reading taken after the action and the five-minute cadence is
// no use to a recovery. The instant asked from is the same line the check is
// waiting on, so a reading already in flight does not answer it.
func (s *Server) askForReading(run *domain.RunbookRun) {
	for _, target := range run.TargetIDs {
		if resource, ok := s.store.Resource(target); ok {
			s.facts.askForInventory(resource.AgentID, run.FactsAfter[target])
		}
	}
}

// pollDispatchedStep reads what became of a step the agent holds.
func (s *Server) pollDispatchedStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	declared := run.Procedure[step.Index]
	operation, ok := s.store.Operation(step.OperationID)
	if !ok {
		// The operation is gone and the step went out. Whether it ran is
		// something nobody can answer, so nobody guesses.
		step.Status = domain.RunStepUnknown
		step.Error = "the record of this step is gone and whether it ran cannot be established"
		step.FinishedAt = &now
		s.factsTouched(run, now)
		return s.moveRun(run, domain.RunEventStepUnknown, now, step.Index, "", step.Error), true
	}
	switch operation.Status {
	case "succeeded":
		step.Evidence = operation.Result
		s.factsTouched(run, now)
		return s.finishStep(run, step, now, domain.ConditionTrue, "the node reported it done"), true
	case "failed":
		step.Evidence = operation.Result
		step.Error = operation.Error
		s.factsTouched(run, now)
		if operation.OutcomeUnknown {
			// The agent holds a start for this step and no finish: it was
			// carried out, or part of it was, and nobody can say which. It is
			// not run again and it is not read as a failure the procedure can
			// recover from. A person is asked.
			step.Status = domain.RunStepUnknown
			step.FinishedAt = &now
			return s.moveRun(run, domain.RunEventStepUnknown, now, step.Index, "", step.Error), true
		}
		return s.failStep(ctx, run, step, declared, now, operation.Error), true
	}
	if step.DeadlineAt != nil && !now.Before(*step.DeadlineAt) {
		// Out of time while the node holds it. The operation is closed so no
		// agent can pick it up later, and a person is asked, because what the
		// node did with it is unknown and repeating it is not safe.
		operation.Status = "failed"
		operation.Error = "the procedure stopped waiting for this step; whether it ran is unknown"
		finished := now
		operation.FinishedAt = &finished
		operation.LeaseUntil = nil
		s.store.PutOperation(operation)
		step.Status = domain.RunStepUnknown
		step.Error = operation.Error
		step.FinishedAt = &now
		s.factsTouched(run, now)
		return s.moveRun(run, domain.RunEventStepUnknown, now, step.Index, "", step.Error), true
	}
	return nil, false
}

// conditionReading is what the engine reads a condition against: the run's
// node, the server's clock, and the instant an action last finished on each
// node, which is the line a reading has to have been collected after.
func (s *Server) conditionReading(run *domain.RunbookRun, step domain.RunbookStep, now time.Time) domain.ConditionReading {
	// The node the check is about, in order: the one the condition names, the
	// one the step acts on, and the run's first target. A condition has named
	// its node since the engine was written; a step that names one says which
	// node the check beneath it is about without the condition repeating it.
	target := run.TargetIDs[0]
	if targets := domain.StepTargets(step, run.TargetIDs); len(targets) == 1 {
		target = targets[0]
	}
	return domain.ConditionReading{
		Target: target, Now: now, FreshAfter: run.FactsAfter, Facts: runFacts{server: s},
	}
}

// readCondition is what a step's condition says now, or what the step before it
// said when a branch names no condition of its own.
func (s *Server) readCondition(run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) domain.ConditionResult {
	if declared.Condition == nil && step.Kind == domain.RunStepBranch {
		if step.Index == 0 {
			return domain.ConditionResult{Outcome: domain.ConditionUnknown,
				Evidence: "the branch is the first step, so there is no result before it to read"}
		}
		previous := run.Steps[step.Index-1]
		outcome := domain.ConditionFalse
		if previous.Status == domain.RunStepSucceeded {
			outcome = domain.ConditionTrue
		}
		return domain.ConditionResult{Outcome: outcome,
			Evidence: fmt.Sprintf("the step before it, %s, is %s", previous.Name, previous.Status)}
	}
	return domain.EvaluateCondition(derefCondition(declared.Condition), s.conditionReading(run, declared, now))
}

// pollCondition reads the condition of a wait, a verify or a branch, and acts
// on what each of the three does with it. The three differ only in what a
// reading that is not true means:
//
//   - wait: keep waiting, whatever the reading says, until the step's time runs
//     out. That is what a wait step is.
//   - verify: fail now, and let the step's failure policy decide.
//   - branch: take the way the reading points, or hand over when it points
//     nowhere.
//
// All three rest while the only thing missing is the first reading the node
// takes after the action: that reading is on its way, and answering without it
// is how an engine comes to report a recovery that did not happen. It is also
// not a failure, so a check does not fail at once either.
func (s *Server) pollCondition(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	declared := run.Procedure[step.Index]
	result := s.readCondition(run, step, declared, now)
	step.Evidence = result.Evidence
	expired := step.DeadlineAt != nil && !now.Before(*step.DeadlineAt)

	if !expired && result.Outcome != domain.ConditionTrue && (result.Pending || step.Kind == domain.RunStepWait) {
		step.WaitingForNewReading = result.Pending
		// Asked again on every turn of the sweep, for as long as the wait
		// lasts. The ask costs a flag on a heartbeat answer, and asking
		// once only would leave a run waiting out its whole limit when the
		// one ask was lost: a server restarted since, or a node that sent
		// a reading it had already collected and so answered nothing.
		//
		// A wait step asks whether or not it is resting on a pending reading,
		// because a wait step is by definition resting on a future reading:
		// its condition is false now and the only thing that can change it is
		// a reading the node has not taken yet. Without the ask, a
		// sixty-second watch would sit out the five-minute inventory cadence
		// and run out before the node said anything, which is no use to an
		// operator under pressure.
		s.askForReading(run)
		if step.Status == domain.RunStepRunning {
			return nil, false
		}
		step.Status = domain.RunStepRunning
		return s.moveRun(run, domain.RunEventWaitStarted, now, step.Index, "", waitWords(declared, result)), true
	}
	step.WaitingForNewReading = false

	if step.Kind == domain.RunStepBranch {
		// A branch with nowhere to send a reading it could not make hands over
		// rather than picking a way through a procedure on somebody's behalf.
		if result.Outcome == domain.ConditionUnknown && (declared.Branch == nil || declared.Branch.OnUnknown == "") {
			step.Error = "the branch could not be read and names no way for that: " + step.Evidence
			return s.failStep(ctx, run, step, declared, now, step.Error), true
		}
		return s.finishStep(run, step, now, result.Outcome, "branched on "+result.Outcome), true
	}
	if result.Outcome == domain.ConditionTrue {
		if run.Status == domain.RunWaiting {
			events := s.moveRun(run, domain.RunEventConditionMet, now, step.Index, "", result.Evidence)
			return append(events, s.finishStep(run, step, now, result.Outcome, "the condition holds")...), true
		}
		return s.finishStep(run, step, now, result.Outcome, "the check holds"), true
	}
	if step.Status == domain.RunStepRunning {
		step.Error = "the condition did not hold within the time this step allows: " + result.Evidence
	} else {
		step.Error = "the check does not hold: " + result.Evidence
	}
	return s.failStep(ctx, run, step, declared, now, step.Error), true
}

// waitWords says what a resting step is resting on, in the words the record and
// the console both show.
func waitWords(declared domain.RunbookStep, result domain.ConditionResult) string {
	if result.Pending {
		return fmt.Sprintf("waiting for the first reading the node takes after the step before it, then %s",
			conditionWords(declared.Condition))
	}
	return fmt.Sprintf("waiting until %s", conditionWords(declared.Condition))
}

// openApproval stops the run and asks a person, binding the request to the
// version of the procedure and the targets in front of them.
func (s *Server) openApproval(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) runAdvance {
	approval := domain.RunbookApproval{
		// A fresh id each time it is asked. An approval that went stale stays
		// on the record and a new one is asked for; reusing an id would hand
		// the new request the old request's expiry and fingerprints, so it
		// would speak for the fleet that had already changed.
		ID:                 fmt.Sprintf("approval-%s-%d-%d", run.ID, step.Index, now.UnixNano()),
		RunID:              run.ID,
		StepIndex:          step.Index,
		RunbookVersion:     run.RunbookVersion,
		StepsFingerprint:   run.StepsFingerprint,
		TargetsFingerprint: run.TargetsFingerprint,
		RequestedBy:        run.RequestedBy,
		Status:             domain.ApprovalPending,
		CreatedAt:          now,
		ExpiresAt:          now.Add(s.runLimitsOf().ApprovalValidity),
	}
	step.Status = domain.RunStepRunning
	step.ApprovalID = approval.ID
	return runAdvance{
		events: s.moveRun(run, domain.RunEventApprovalGate, now, step.Index, "",
			fmt.Sprintf("waiting for a person; the approval expires at %s", approval.ExpiresAt.Format(time.RFC3339))),
		approval: &approval,
		moved:    true,
	}
}

// pollApproval ends a run whose approval ran out. An approval that expired
// spoke for a fleet that is no longer the fleet in front of anyone.
func (s *Server) pollApproval(ctx context.Context, run *domain.RunbookRun, now time.Time) runAdvance {
	approval, ok, err := s.runs.ApprovalForRun(ctx, run.ID, run.Cursor)
	if err != nil || !ok {
		return runAdvance{}
	}
	if approval.Status != domain.ApprovalPending || now.Before(approval.ExpiresAt) {
		return runAdvance{}
	}
	approval.Status = domain.ApprovalExpired
	decided := now
	approval.DecidedAt = &decided
	if run.Cursor >= 0 && run.Cursor < len(run.Steps) {
		step := &run.Steps[run.Cursor]
		step.Status = domain.RunStepFailed
		step.Error = "nobody approved this step before the approval expired"
		step.FinishedAt = &now
	}
	return runAdvance{
		events: s.moveRun(run, domain.RunEventApprovalExpired, now, run.Cursor, "",
			fmt.Sprintf("the approval expired at %s without a decision", approval.ExpiresAt.Format(time.RFC3339))),
		approval: &approval,
		moved:    true,
	}
}

// pollUndo settles a step's rollback. An undo that worked leaves the run
// failed: the step still failed, and the undo only put the node back. An undo
// that failed, or one nobody can account for, asks a person, because a node
// left half undone is the one case somebody has to look at.
func (s *Server) pollUndo(run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	undo := step.Undo
	operation, ok := s.store.Operation(undo.OperationID)
	if !ok {
		undo.Status = domain.RunStepUnknown
		undo.Error = "the record of this undo is gone and whether it ran cannot be established"
		return append(
			[]domain.RunbookTimelineEvent{s.event(run, now, "undo-unknown", step.Index, "", undo.Operation, undo.Error)},
			s.moveRun(run, domain.RunEventUndoFailed, now, step.Index, "", undo.Error)...), true
	}
	switch operation.Status {
	case "succeeded":
		undo.Status = domain.RunStepSucceeded
		undo.Evidence = operation.Result
		s.factsTouched(run, now)
		return append(
			[]domain.RunbookTimelineEvent{s.event(run, now, "undo-done", step.Index, "", undo.Operation, operation.Result)},
			s.moveRun(run, domain.RunEventUndoSucceeded, now, step.Index, "", "the step was undone")...), true
	case "failed":
		undo.Status = domain.RunStepFailed
		undo.Evidence = operation.Result
		undo.Error = operation.Error
		s.factsTouched(run, now)
		return append(
			[]domain.RunbookTimelineEvent{s.event(run, now, "undo-failed", step.Index, "", undo.Operation, operation.Error)},
			s.moveRun(run, domain.RunEventUndoFailed, now, step.Index, "",
				"the undo failed, so this node was left part way through "+step.Name)...), true
	}
	if step.DeadlineAt != nil && !now.Before(*step.DeadlineAt) {
		operation.Status = "failed"
		operation.Error = "the procedure stopped waiting for this undo; whether it ran is unknown"
		finished := now
		operation.FinishedAt = &finished
		operation.LeaseUntil = nil
		s.store.PutOperation(operation)
		undo.Status = domain.RunStepUnknown
		undo.Error = operation.Error
		s.factsTouched(run, now)
		return append(
			[]domain.RunbookTimelineEvent{s.event(run, now, "undo-unknown", step.Index, "", undo.Operation, undo.Error)},
			s.moveRun(run, domain.RunEventUndoFailed, now, step.Index, "", undo.Error)...), true
	}
	return nil, false
}

// sendNotify checks the declared routes. It does not send to them: nothing in
// this function reaches a channel, and the alert path -- which does deliver --
// is not called from here. The step said "told %d of %d routes" and recorded
// the decision as "notified", so a procedure that named three routes read, in
// the record of a real failover, as three sets of people having been told that
// a bank's core system had moved sites. Nobody had been told anything.
//
// It still does not fail the run and still finishes true, because a procedure
// that stopped here would stop a recovery over a message. What changed is only
// that it now says what it did, which is to check that the routes a person
// named are still there. Whether this step should deliver, and what a drill's
// message must say if it does, is a decision for whoever owns the product.
//
// A notify step never fails the run: a webhook that is down must not stop a
// recovery. What happened to it is in the record, so it is not silent either.
func (s *Server) sendNotify(run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	found, missing := 0, []string{}
	for _, id := range declared.NotifyRouteIDs {
		if _, ok := s.store.NotificationRoute(id); ok {
			found++
			continue
		}
		missing = append(missing, id)
	}
	step.Evidence = fmt.Sprintf("%d of %d routes exist; this step sends nothing to them",
		found, len(declared.NotifyRouteIDs))
	if len(missing) > 0 {
		step.Evidence += fmt.Sprintf("; %d no longer exist", len(missing))
	}
	// The message the procedure's author wrote is stored on the step and read
	// by nothing. Saying its length rather than its text keeps a record line
	// printable while telling whoever wrote it that it went nowhere.
	if len(declared.NotifyMessage) > 0 {
		step.Evidence += fmt.Sprintf("; the %d character message on this step is not sent anywhere",
			len(declared.NotifyMessage))
	}
	return s.finishStep(run, step, now, domain.ConditionTrue, "the named routes were checked, not told"), true
}

// finishStep records a step as done and moves the run to whatever comes next.
func (s *Server) finishStep(run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time, outcome, decision string) []domain.RunbookTimelineEvent {
	step.Status = domain.RunStepSucceeded
	step.FinishedAt = &now
	step.Decision = decision
	events := []domain.RunbookTimelineEvent{s.event(run, now, "step-done", step.Index, "", decision, step.Evidence)}

	next, done := domain.NextStep(run.Procedure, step.Index, outcome)
	if done {
		run.Cursor = len(run.Steps)
		return append(events, s.moveRun(run, domain.RunEventFinished, now, -1, "", "every step is done")...)
	}
	for _, skipped := range domain.SkippedBetween(step.Index, next) {
		run.Steps[skipped].Status = domain.RunStepSkipped
		run.Steps[skipped].Decision = "the branch went another way"
		events = append(events, s.event(run, now, "step-skipped", skipped, "", "the branch went another way", ""))
	}
	run.Cursor = next
	return append(events, s.moveRun(run, domain.RunEventStepSucceeded, now, next, "", "moving on to "+run.Steps[next].Name)...)
}

// failStep applies the step's failure policy. No policy carries on to the next
// step, so a procedure never continues past something that went wrong.
func (s *Server) failStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time, reason string) []domain.RunbookTimelineEvent {
	policy := domain.RunStepFailurePolicy(declared)
	step.Status = domain.RunStepFailed
	step.FinishedAt = &now
	step.Decision = policy
	events := []domain.RunbookTimelineEvent{s.event(run, now, "step-failed", step.Index, "", policy, reason)}

	if policy == domain.OnFailureUndo && declared.UndoOperation != "" && ctx != nil {
		// The nodes the step itself acted on, and no other node of the run.
		targets := domain.StepTargets(declared, run.TargetIDs)
		// Read again, because the undo is sent some time after the step was let
		// through and may itself hold a service down.
		if refusal := s.undoStopRefused(ctx, *run, declared, targets); refusal != "" {
			return append(events, s.moveRun(run, domain.RunEventFailedHandover, now, step.Index, "",
				"the undo was not sent: "+refusal)...)
		}
		step.Undo = &domain.RunbookStepUndo{
			Operation:      declared.UndoOperation,
			IdempotencyKey: domain.UndoIdempotencyKey(run.ID, step.Index, run.RunbookVersion),
			Status:         domain.RunStepDispatched,
		}
		operation := domain.Operation{
			ID:             fmt.Sprintf("operation-%s-%d-undo", run.ID, step.Index),
			Type:           declared.UndoOperation,
			Status:         "pending",
			TargetIDs:      targets,
			Parameters:     declared.UndoParameters,
			RequestedBy:    run.RequestedBy,
			Reason:         "undoing " + step.Name,
			CreatedAt:      now,
			UpdatedAt:      now,
			RunID:          run.ID,
			IdempotencyKey: step.Undo.IdempotencyKey,
			StepIndex:      step.Index,
		}
		s.store.PutOperation(operation)
		for _, target := range targets {
			_ = s.runs.RecordAction(ctx, target, declared.UndoOperation, now)
		}
		step.Undo.OperationID = operation.ID
		return append(events, s.moveRun(run, domain.RunEventFailedUndo, now, step.Index, "", "undoing "+step.Name)...)
	}
	return append(events, s.moveRun(run, domain.FailureEvent(policy), now, step.Index, "", reason)...)
}

// moveRun applies one move of the state machine and records it. A move the
// table does not hold leaves the run exactly as it was.
func (s *Server) moveRun(run *domain.RunbookRun, event domain.RunEvent, now time.Time, stepIndex int, actor, detail string) []domain.RunbookTimelineEvent {
	to, ok := domain.NextRunStatus(run.Status, event)
	if !ok {
		return nil
	}
	run.Status = to
	if run.StartedAt == nil && to == domain.RunRunning {
		run.StartedAt = &now
	}
	if domain.RunFinished(to) {
		run.FinishedAt = &now
	}
	return []domain.RunbookTimelineEvent{s.event(run, now, string(event), stepIndex, actor, detail, "")}
}

// event is one line of a run's record.
func (s *Server) event(run *domain.RunbookRun, now time.Time, name string, stepIndex int, actor, detail, evidence string) domain.RunbookTimelineEvent {
	return domain.RunbookTimelineEvent{
		RunID: run.ID, At: now, Event: name, StepIndex: stepIndex,
		Actor: actor, Detail: auditCut(detail, runDetailLimit), Evidence: auditCut(evidence, runEvidenceLimit),
	}
}

const (
	// A detail is one sentence the screen shows; evidence is the node's own
	// answer, kept long enough to be the proof and short enough that a record
	// of a run stays a record rather than a log.
	runDetailLimit   = 1000
	runEvidenceLimit = 4 << 10
)

// ---- what an agent's completion reaches ----

// runStepCompleted is called when an operation the engine sent has finished.
// A result for a step the record already closed changes nothing: the first
// answer stands and the repeat is recorded as one.
func (s *Server) runStepCompleted(ctx context.Context, operation domain.Operation) {
	if s.runs == nil || operation.RunID == "" {
		return
	}
	runID, _, _, ok, err := s.runs.StepByOperation(ctx, operation.ID)
	if err != nil || !ok {
		return
	}
	s.advanceRun(ctx, runID)
}

// ---- the sweep ----

// SweepRunbookRuns moves every live run on a timer, so a wait, an approval
// that ran out and a step whose node went quiet are all noticed without
// anybody pressing anything.
func (s *Server) SweepRunbookRuns(ctx context.Context, every time.Duration) {
	if s.runs == nil {
		return
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runs, err := s.runs.LiveRuns(ctx)
			if err != nil {
				continue
			}
			for _, run := range runs {
				s.advanceRun(ctx, run.ID)
			}
			s.spendFinishedDeclarations(ctx)
			// Action notes are only read over the last hour; a day of them is
			// generous and keeps the table from growing without end.
			_, _ = s.runs.PruneActions(ctx, time.Now().UTC().Add(-24*time.Hour))
		}
	}
}

// ResumeRunbookRuns picks up where a restart left off. A step the record says
// was dispatched is asked about, never sent again.
func (s *Server) ResumeRunbookRuns(ctx context.Context) {
	if s.runs == nil {
		return
	}
	runs, err := s.runs.LiveRuns(ctx)
	if err != nil {
		return
	}
	for _, run := range runs {
		s.advanceRun(ctx, run.ID)
	}
	s.spendFinishedDeclarations(ctx)
}

// parsePositive reads a whole number above zero, for the engine's settings.
func parsePositive(raw string) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return 0, errors.New("not a whole number above zero")
	}
	return value, nil
}

// runStoreError turns a store refusal into the words an operator reads.
func runStoreError(err error) (int, string, string) {
	switch {
	case errors.Is(err, store.ErrRunInFlight):
		return 409, "run_in_flight", err.Error()
	case errors.Is(err, store.ErrRunChanged):
		return 409, "run_changed", err.Error()
	default:
		return 502, "runs_unwritable", "the execution could not be written"
	}
}
