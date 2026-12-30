package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The plan, as a page and as a run.
//
// Reading it changes nothing: the dry run is this route, and it answers every
// question that can be answered without touching a host -- whether each host's
// actuator allows what the plan would send, whether the cluster's own identity
// has reached this server, whether its standby is connected and how far behind
// it is, whether the controllers have been proven and their logins can be read,
// whether anybody could declare, whether the address is declared exactly once,
// whether the traffic settings and the service checks exist, and what cannot be
// known at all. Each gap names the one thing to do about it.
//
// Starting it needs a declaration two people have been through, and the run it
// creates carries that declaration, the group, and the list of servers that
// have to be fenced before anything may write.

// failoverPlanBody is one group's plan as the API answers it.
type failoverPlanBody struct {
	domain.FailoverPlan
	// Steps is the procedure in the shape the run screens already read, so a
	// plan and a run look the same to whoever is reading them at night.
	Steps []runPlanStep `json:"steps"`
	// Declaration is the live declaration for this group, if there is one, so
	// the page that shows the plan also shows what authorises it.
	Declaration *declarationBody `json:"declaration,omitempty"`
	// PlanFingerprint is what the start route demands back, to be sure the
	// procedure it runs is the procedure somebody read.
	//
	// It has to come from here. It is a hash of the steps as this server
	// marshals them, which nothing outside this server can reproduce, so a
	// console left to work it out would either guess or send nothing -- and
	// sending nothing is what turns the start's strongest check into a check
	// that is skipped. A failover that silently ran a different procedure from
	// the one on somebody's screen is the one mistake this route must not make.
	PlanFingerprint string `json:"planFingerprint"`
	// MayStart and StartRefusal are whether THIS reader may start this
	// failover, and why not.
	//
	// Without them a console can only gate its button on runbook-runs:create,
	// and the start additionally needs the grant for every server step the
	// procedure carries -- the power fence, the traffic switch -- which no
	// reader can work out from the outside. A button that looks available and
	// is refused is the opposite of one clear next step, and this is the page
	// somebody reads at three in the morning.
	//
	// It answers for the reader and not for the group, the same way the
	// declaration answers mayApprove and mayStart.
	MayStart     bool   `json:"mayStart"`
	StartRefusal string `json:"startRefusal,omitempty"`
}

func (s *Server) getFailoverPlan(w http.ResponseWriter, r *http.Request) {
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind == "" {
		kind = domain.PlanFailover
	}
	if !planKindAllowed(kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind",
			fmt.Sprintf("kind is one of %s", strings.Join(domain.PlanKinds(), ", ")))
		return
	}
	now := time.Now().UTC()
	facts := s.readGroupFacts(r.Context(), group, kind, now)
	// The declaration is read before the plan is built, not after, because a
	// drill's plan must say DRILL -- and it must say it on the by-hand copy,
	// which is the one thing somebody reads with no screen beside it to check
	// against. A plan with no declaration behind it says REAL, which is the
	// safe way round.
	var live *domain.DisasterDeclaration
	if s.declarations != nil {
		if found, ok, err := s.declarations.LiveDeclaration(r.Context(), group.ID); err == nil && ok {
			live = &found
		}
	}
	input := s.planInput(r.Context(), facts, kind)
	if live != nil {
		input.Drill, input.Declared = live.Drill, true
	}
	plan := domain.BuildFailoverPlan(input)
	body := failoverPlanBody{FailoverPlan: plan, Steps: []runPlanStep{},
		PlanFingerprint: domain.StepsFingerprint(plan.Procedure)}
	if len(plan.Procedure) > 0 {
		// The same refusals the start would hit, read now rather than on the
		// night. This is the half of the dry run that is about this server's
		// own rules, where the gaps are the half about the fleet.
		body.Steps = s.planSteps(domain.Runbook{Name: planWordsFor(kind, group.Name), Steps: plan.Procedure},
			plan.TargetIDs)
	}
	if live != nil {
		declaration := s.declarationBody(r, *live, facts.evidence, now)
		body.Declaration = &declaration
	}
	body.MayStart, body.StartRefusal = s.mayStartFailover(r, group, plan, live, now)
	writeJSON(w, http.StatusOK, body)
}

// runbookRunsResource is the resource a run is authorised against.
const runbookRunsResource = "runbook-runs"

// mayStartFailover is whether this reader could start this failover now, and
// why not. It asks the same questions the start route asks, in the same order,
// so the page and the button agree.
//
// It never acts and never writes. A reader who holds nothing gets the whole
// list of what is in the way, which is what they need in order to go and find
// whoever does hold it.
func (s *Server) mayStartFailover(r *http.Request, group domain.ProtectionGroup, plan domain.FailoverPlan,
	live *domain.DisasterDeclaration, now time.Time) (bool, string) {
	if !plan.Fenceable {
		return false, plan.NotFenceable
	}
	if blocking := plan.Blocking(); len(blocking) > 0 {
		return false, fmt.Sprintf("%s. Close that first", blocking[0].Problem)
	}
	if !s.authorizeConfiguredScope(r, runbookRunsResource, "create", "", group.Tags) {
		return false, fmt.Sprintf("starting a failover needs the %s:create grant, and on every server it touches",
			runbookRunsResource)
	}
	runbook := domain.Runbook{Name: planWordsFor(plan.Kind, group.Name), Steps: plan.Procedure}
	if refusal := s.serverStepsRefused(r, runbook, plan.TargetIDs, group); refusal != "" {
		return false, refusal
	}
	if !s.authorizeAllTargets(r, runbookRunsResource, "create", plan.TargetIDs) {
		return false, fmt.Sprintf("starting this failover needs the %s:create grant on %s, and this plan touches "+
			"every one of them", runbookRunsResource, s.resourceNames(plan.TargetIDs))
	}
	switch {
	case live == nil:
		return false, "nobody has declared a disaster for this group. A failover takes one declaration and one " +
			"approval, and they are two people"
	case live.GroupID != group.ID:
		return false, "the declaration on this page is for another group"
	}
	if refusal := live.MayStart(now); refusal != "" {
		return false, refusal
	}
	if plan.Kind != planKindFor(live.Event) {
		return false, fmt.Sprintf("the declaration is for %s, which this product carries out as a %s, and this is "+
			"the %s plan", live.Event, planKindFor(live.Event), plan.Kind)
	}
	return true, ""
}

// planKindAllowed reports whether a kind is one of the three.
func planKindAllowed(kind string) bool {
	for _, allowed := range domain.PlanKinds() {
		if kind == allowed {
			return true
		}
	}
	return false
}

// planWordsFor is what the generated procedure is called, which is what appears
// on the run screen and in the record.
func planWordsFor(kind, groupName string) string {
	switch kind {
	case domain.PlanPlannedSwitch:
		return "Planned switch of " + groupName
	case domain.PlanFailback:
		return "Failback of " + groupName
	default:
		return "Failover of " + groupName
	}
}

// failoverRequest is what starts one.
type failoverRequest struct {
	// DeclarationID is what authorises this. It is named rather than looked up,
	// so that somebody starting a failover is starting the one they read.
	DeclarationID string `json:"declarationId"`
	Kind          string `json:"kind"`
	Reason        string `json:"reason"`
	// PlanFingerprint is the procedure the person was shown. If the plan has
	// changed since -- a host's actuator declaration arrived, a controller was
	// proven, a standby became a primary -- the start is refused and they read
	// it again. A failover that silently ran a different procedure from the one
	// on the screen is the worst thing this route could do.
	PlanFingerprint string `json:"planFingerprint"`
}

func (s *Server) startFailover(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	var request failoverRequest
	if err := readJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	kind := strings.TrimSpace(request.Kind)
	if kind == "" {
		kind = domain.PlanFailover
	}
	if !planKindAllowed(kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind",
			fmt.Sprintf("kind is one of %s", strings.Join(domain.PlanKinds(), ", ")))
		return
	}
	if s.declarations == nil {
		writeError(w, http.StatusServiceUnavailable, "no_store", "this server has no database, so it keeps no declarations")
		return
	}
	now := time.Now().UTC()
	if _, err := s.declarations.ExpireDeclarations(r.Context(), now); err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be read")
		return
	}
	declaration, found, err := s.declarations.Declaration(r.Context(), strings.TrimSpace(request.DeclarationID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be read")
		return
	}
	if !found || declaration.GroupID != group.ID {
		writeError(w, http.StatusNotFound, "not_found",
			"no declaration of that id authorises a failover of this group. A failover is started from a "+
				"declaration two people have been through, and never from a group on its own")
		return
	}
	if refusal := declaration.MayStart(now); refusal != "" {
		writeError(w, http.StatusConflict, "cannot_start", refusal)
		return
	}
	if kind != planKindFor(declaration.Event) {
		writeError(w, http.StatusConflict, "wrong_kind", fmt.Sprintf(
			"this declaration is for %s, which this product carries out as a %s, and you asked for a %s. "+
				"Declare the one you mean", declaration.Event, planKindFor(declaration.Event), kind))
		return
	}
	facts := s.readGroupFacts(r.Context(), group, kind, now)
	startInput := s.planInput(r.Context(), facts, kind)
	startInput.Drill, startInput.Declared = declaration.Drill, true
	plan := domain.BuildFailoverPlan(startInput)
	if !plan.Fenceable {
		writeError(w, http.StatusConflict, "cannot_be_fenced", plan.NotFenceable)
		return
	}
	if !plan.Runnable {
		blocking := plan.Blocking()
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]string{"code": "plan_blocked", "message": blocking[0].Problem + " " + blocking[0].Close},
			"gaps":  blocking,
		})
		return
	}
	fingerprint := domain.StepsFingerprint(plan.Procedure)
	if want := strings.TrimSpace(request.PlanFingerprint); want != "" && want != fingerprint {
		writeError(w, http.StatusConflict, "plan_changed",
			"the plan has changed since it was shown to you. Read it again: starting a failover that is not the "+
				"procedure on your screen is the one mistake this route will not make for you")
		return
	}
	runbook := domain.Runbook{
		ID: "failover/" + group.ID, Name: planWordsFor(kind, group.Name), Risk: "high", Steps: plan.Procedure,
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "create", plan.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	// A procedure is not a way round a grant: whoever starts this has to hold
	// the grant for every server step in it, the power fence included.
	if refusal := s.serverStepsRefused(r, runbook, plan.TargetIDs, group); refusal != "" {
		writeError(w, http.StatusForbidden, "access_denied", refusal)
		return
	}
	if refusals := s.checkRunPrerequisites(r.Context(), runbook, runRequest{TargetIDs: plan.TargetIDs, GroupID: group.ID}, now); len(refusals) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    map[string]string{"code": "run_refused", "message": refusals[0].Reason},
			"refusals": refusals,
		})
		return
	}
	reason := strings.TrimSpace(request.Reason)
	if reason == "" {
		reason = fmt.Sprintf("%s %s declared by %s, approved by %s",
			domain.DrillWords(declaration.Drill), declaration.Event, declaration.DeclaredBy, declaration.ApprovedBy)
	}
	run := s.buildRun(runbook, runRequest{TargetIDs: plan.TargetIDs, GroupID: group.ID, Reason: reason}, s.subjectFromRequest(r), now)
	// What makes this run a group's failover rather than a procedure that
	// happens to fence things. FenceRequired is what the engine holds every
	// write behind, and Drill is on the run so that no screen, message or
	// record has to resolve anything to say so. The group itself is set by
	// buildRun, from the same field the prerequisite check read.
	run.FenceRequired = plan.FenceRequired
	run.DeclarationID, run.Drill = declaration.ID, declaration.Drill
	// Which of the three this is, from the plan that was approved rather than
	// from the procedure's title. A record and a readiness verdict both turn
	// on telling the way back from the way out.
	run.Kind = kind
	target := domain.TargetOf(group, now)
	run.Target = &target
	events := []domain.RunbookTimelineEvent{{
		RunID: run.ID, At: now, Event: "requested", StepIndex: -1, Actor: run.RequestedBy,
		Detail: fmt.Sprintf("%s %s of %s, on %s, under declaration %s", domain.DrillWords(declaration.Drill),
			kind, group.Name, s.resourceNames(plan.TargetIDs), declaration.ID),
		Evidence: auditCut(reason, runEvidenceLimit),
	}}
	if err := s.runs.CreateRun(r.Context(), run, nil, events); err != nil {
		status, code, message := runStoreError(err)
		writeError(w, status, code, message)
		return
	}
	// The declaration is spent on this run from here. It is written after the
	// run rather than before, because a declaration marked started with no run
	// behind it would authorise nothing and refuse everything.
	previous := declaration.UpdatedAt
	declaration.Status, declaration.RunID, declaration.UpdatedAt = domain.DeclarationStarted, run.ID, now
	if err := s.declarations.SaveDeclaration(r.Context(), declaration, previous); err != nil {
		// The run exists and is authorised; what failed is the record saying
		// which run this declaration went to. Saying so is better than either
		// pretending it worked or leaving a run nobody can trace.
		s.recordDeclaration(r, declaration, "start-not-recorded", err.Error())
	} else {
		s.recordDeclaration(r, declaration, "started", reason)
	}
	s.advanceRun(r.Context(), run.ID)
	stored, _, err := s.runs.Run(r.Context(), run.ID)
	if err != nil {
		stored = run
	}
	s.auditRun(r, stored, "requested", reason)
	readable := s.resourceAuthorizer(r, "runbook-runs", "read")
	writeJSON(w, http.StatusCreated, s.decorateRun(r, stored, readable))
}
