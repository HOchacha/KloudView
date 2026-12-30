package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The server steps that are about a protection group rather than about one
// node: the standby's position, the traffic switch and the service proof.
//
// They keep the two rules runbook_server_steps.go sets out, and neither is
// relaxed here. An outcome nobody could read rests unknown and asks a person,
// never a figure, a pass or a retry. And the one of the three that changes
// something outside this server is settled by reading what it already recorded,
// never by sending the request again.
//
// None of the three rests in running. Each settles in the call that begins it,
// which is also what makes a restart in the middle of one safe: a server that
// dies before recording what it found leaves the step pending, the step runs
// again, and it reads state rather than acting. Two of them only ever read, so
// running them twice costs a second reading and changes nothing. The third is
// the traffic switch, and what it reads is the attempt it opened before a byte
// left this server -- see trafficSwitchStep.
//
// Every one of them reads the group through readGroupFacts, which is the same
// one reading the plan and the declaration are built from. A second gatherer
// here would be a second answer to "how far behind is the standby" that could
// disagree with the figure an approver was shown.

// groupStepFacts is one reading of the run's group, or the reason there is
// none. A group server step with nothing to read says so and asks a person: a
// run is refused before it starts when it carries one of these and names no
// group, so getting here with no group is a group deleted since, and that is
// not a thing to guess about on a disaster day.
func (s *Server) groupStepFacts(ctx context.Context, run *domain.RunbookRun, now time.Time) (groupFacts, string) {
	if run.GroupID == "" {
		return groupFacts{}, "this step reads a protection group and this run names none, so there is nothing for it to read"
	}
	group, ok := s.store.ProtectionGroup(run.GroupID)
	if !ok {
		return groupFacts{}, fmt.Sprintf("the protection group %s this run is about is no longer in KloudView, so nothing here can say what its recovery side holds", run.GroupID)
	}
	return s.readGroupFacts(ctx, group, run.Kind, now), ""
}

// groupStepUnknown is how each of the three ends when it cannot say what
// happened: the words go on the step as both its evidence and its error, and
// the run is handed to a person.
func (s *Server) groupStepUnknown(run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time, evidence, reason string) ([]domain.RunbookTimelineEvent, bool) {
	step.Evidence = auditCut(evidence, runEvidenceLimit)
	step.Error = reason
	return s.unknownStep(run, step, now, reason), true
}

// subjectHoldsGroupGrant answers for a person named on a run what
// authorizeConfiguredScope answers for a person holding a request. The engine
// has no request: it is advancing a run a sweep picked up, possibly on a server
// that has restarted since the run was asked for.
func (s *Server) subjectHoldsGroupGrant(subject, action string, group domain.ProtectionGroup) bool {
	return s.access.Evaluate(access.Request{
		SubjectID: subject, Resource: protectionGroupResource, Action: action, ResourcePath: "", Tags: group.Tags,
	}).Allowed
}

// ---- standby.position ----

// standbyPositionStep is the last look at how far behind the side coming up is,
// after the fences and before the promote. It is where the recovery point stops
// being a forecast and becomes a figure.
//
// It changes nothing. What it decides is whether the run may go on to a promote
// that makes the figure permanent: a standby further behind than the group
// committed to, and a standby nobody could place at all, both stop the run and
// ask a person. The second of those is the one this step exists for. A standby
// cut off from its primary reports nothing waiting to be replayed, which is the
// same reading as one that is byte-for-byte current, so a step that read "no
// figure" as "inside the limit" would promote a copy nobody had placed, with a
// record saying the position was checked.
func (s *Server) standbyPositionStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	step.Attempts++
	facts, refusal := s.groupStepFacts(ctx, run, now)
	if refusal != "" {
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	loss := facts.loss
	limit, held, limitWords := standbyPositionLimit(declared, facts.group)
	evidence := standbyPositionWords(loss, limitWords)
	// The figure itself, beside the sentence, so the failover record reports it
	// against the group's recovery point objective rather than parsing it back
	// out of prose. It is set wherever the position could be placed at all,
	// including a standby further behind than this step allows: that one is a
	// figure, and the record has to say what it was.
	//
	// It stays nil where nothing could be placed. Nil is "this step placed no
	// figure", and writing nought there would be the exact confusion this step
	// exists to prevent -- a standby cut off from its primary reads as nought
	// behind everywhere else too.
	if loss.Known && loss.WorstBehindSeconds != nil {
		behind := *loss.WorstBehindSeconds
		step.BehindSeconds = &behind
	}
	switch {
	case !held:
		return s.groupStepUnknown(run, step, now, evidence,
			"this procedure names no maxBehindSeconds and this group has no recovery point objective, so there is no "+
				"figure to hold the copy to and any distance is one nobody agreed to")
	case !loss.Known || loss.WorstBehindSeconds == nil:
		return s.groupStepUnknown(run, step, now, evidence,
			"how far behind "+loss.SideWords()+" is cannot be read from this group's evidence. A position nobody could "+
				"place is not a position inside the limit, and promoting on it would lose an amount of data this "+
				"record could never say")
	case *loss.WorstBehindSeconds > limit:
		return s.groupStepUnknown(run, step, now, evidence, fmt.Sprintf(
			"%s is %s behind, and this step allows %s. Promoting it now loses more than that, and "+
				"whether to is a person's decision", loss.SideWords(),
			domain.TrafficDuration(*loss.WorstBehindSeconds), domain.TrafficDuration(limit)))
	}
	// A limit of nought is the only one that promises something this reading
	// cannot see. Every figure here is taken on the recovery side, and the
	// recovery side can only answer for what it received: with asynchronous
	// replication a commit the primary already told a client about need never
	// have left that host. Measured on a real pair, with the old primary alive
	// and reporting throughout, a planned switch passed this step at nought
	// and lost exactly one acknowledged write.
	//
	// So nought is passed on evidence and not on arithmetic: where the host
	// holding the primary says a commit it acknowledges waits for this
	// standby, nought outstanding is nothing lost. Where it says otherwise, or
	// where nothing says, this step stops and a person decides -- which costs
	// a planned switch nothing, because nobody is waiting on an outage.
	if limit == 0 {
		if refusal := domain.NoLossUnproven(loss); refusal != "" {
			return s.groupStepUnknown(run, step, now, evidence, refusal)
		}
	}
	step.Evidence = auditCut(evidence, runEvidenceLimit)
	return s.finishStep(run, step, now, domain.ConditionTrue, fmt.Sprintf(
		"%s is %s behind, inside the %s this step allows", loss.SideWords(),
		domain.TrafficDuration(*loss.WorstBehindSeconds), domain.TrafficDuration(limit))), true
}

// standbyPositionLimit is how far behind this step will accept, whether there
// is such a figure at all, and where it came from.
//
// A procedure may hold the standby to a tighter figure than the group's own
// recovery point objective; where it does not, the group's figure is what it is
// held to. Zero is a figure and not an absence: a planned switch passes
// maxBehindSeconds of 0 because everything is up and nothing has to be lost.
func standbyPositionLimit(declared domain.RunbookStep, group domain.ProtectionGroup) (int, bool, string) {
	if raw, ok := declared.Parameters["maxBehindSeconds"]; ok {
		// Read the same way ValidateServerStep read it when the procedure was
		// stored, where it was held to a whole number between 0 and a day. A
		// value that will not read here is a record written by another build,
		// and it leaves this step with no figure rather than a guessed one.
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds < 0 {
			return 0, false, "this procedure's maxBehindSeconds could not be read, so this step has no figure to hold the copy to"
		}
		return seconds, true, fmt.Sprintf("this procedure allows %s behind", domain.TrafficDuration(seconds))
	}
	if group.RPOMinutes != nil {
		return *group.RPOMinutes * 60, true, fmt.Sprintf("this step is held to this group's own recovery point objective of %s", domain.Duration(*group.RPOMinutes))
	}
	return 0, false, "this procedure names no maxBehindSeconds and this group has no recovery point objective"
}

// standbyPositionWords is what this step read, for whoever decides whether the
// promote may go ahead: the figure or the reason there is none, what the step
// was held to, what the group committed to, and everything the figure does not
// cover.
func standbyPositionWords(loss domain.ExpectedLoss, limitWords string) string {
	lines := []string{}
	switch {
	case !loss.Known:
		lines = append(lines, "how far behind "+loss.SideWords()+" is cannot be placed from this group's evidence")
	case loss.WorstBehindSeconds == nil:
		lines = append(lines, loss.SideWords()+" is connected to its primary and has replayed everything it received, "+
			"and no transaction time places how far behind it is")
	default:
		lines = append(lines, fmt.Sprintf("%s last replayed a transaction written %s ago", loss.SideWords(),
			domain.TrafficDuration(*loss.WorstBehindSeconds)))
	}
	lines = append(lines, limitWords)
	if loss.RPOMinutes != nil {
		lines = append(lines, "this group's recovery point objective is "+domain.Duration(*loss.RPOMinutes))
	} else {
		lines = append(lines, "this group has no recovery point objective")
	}
	for _, source := range loss.Sources {
		if source.PendingBytes != nil {
			lines = append(lines, fmt.Sprintf("%s has %d bytes received and not replayed", source.Name, *source.PendingBytes))
		}
		if source.UnstoredBytes != nil {
			lines = append(lines, fmt.Sprintf("the side being left had %d bytes of %s that this side had not stored, read %s",
				*source.UnstoredBytes, source.Name, domain.AgoWords(*source.UpstreamObservedAt, loss.ObservedAt)))
		}
		// How old the reading is, beside every figure read from it. A person
		// deciding whether to promote on a position is deciding on a position
		// as it was when an agent took it, and an agent reports on a round of
		// its own: a failover declared just after one is judged on a reading
		// two minutes old without this sentence saying so.
		if source.ObservedAt != nil {
			lines = append(lines, fmt.Sprintf("%s's own reading was taken %s", source.Name,
				domain.AgoWords(*source.ObservedAt, loss.ObservedAt)))
		} else if source.Reason != "" {
			lines = append(lines, source.Name+": "+source.Reason)
		}
	}
	if len(loss.Unknowns) > 0 {
		lines = append(lines, "what this does not cover: "+strings.Join(loss.Unknowns, "; "))
	}
	return strings.Join(lines, ". ")
}

// ---- traffic.switch ----

// trafficSwitchStep moves the group's traffic by whatever its traffic settings
// name, and reads the answer off the world outside.
//
// One switch per run, ever. Before anything is sent the step looks for an
// attempt this run already opened, and where there is one it reads that instead
// of sending a second update. That covers the two ways a second one could
// happen: a person who sends the run on again past an unknown, and a server
// that died between sending the switch and writing down what came back. The
// first update may have been applied, and a second differs from the first only
// in that nobody knows whether the first arrived.
//
// The attempt itself is opened in the store before a byte leaves this server --
// see carryOutTrafficSwitch -- which is what makes that look worth taking.
func (s *Server) trafficSwitchStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	facts, refusal := s.groupStepFacts(ctx, run, now)
	if refusal != "" {
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	group := facts.group
	record, found := s.store.TrafficSwitch(group.ID)
	if !found {
		// A generated plan leaves this step out of a group with no traffic
		// settings. A hand-written procedure may still carry one, and doing
		// nothing silently on a disaster day is worse than being refused.
		refusal := fmt.Sprintf("%s has no traffic switch written down, so this step has nothing to move its traffic "+
			"with. Write the group's traffic switch, or take this step out of the procedure", group.Name)
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	// The person who asked for this recovery, checked again here. Moving a
	// bank's traffic is its own grant, and a procedure is not a way round one.
	if !s.subjectHoldsGroupGrant(run.RequestedBy, trafficSwitchAction, group) {
		refusal := fmt.Sprintf("%s does not hold the %s:%s grant on %s, so this procedure may not move its traffic",
			run.RequestedBy, protectionGroupResource, trafficSwitchAction, group.Name)
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	if held, already := s.runTrafficAttempt(group.ID, run.ID); already {
		return s.settledTrafficStep(ctx, run, step, now, held, true)
	}

	// Bounded by the step's own deadline where it has one, as a fence is, so a
	// DNS server or a load balancer that hangs cannot hold a recovery open past
	// the limit the procedure set. A switch cut off part way through is a
	// request the far end may be holding, which is what leaves the attempt open
	// and the step unknown.
	if step.DeadlineAt != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, *step.DeadlineAt)
		defer cancel()
	}
	// Counted where the switch is sent and nowhere else, so Attempts on this
	// step reads as how many times this run moved the group's traffic. By the
	// rule above that is never more than one.
	step.Attempts++
	attempt, err := s.carryOutTrafficSwitch(ctx, group, record, s.trafficExchange(record), run.RequestedBy, run.ID)
	var inFlight *trafficInFlightError
	switch {
	case errors.As(err, &inFlight):
		// Another switch of this group is still waiting for an answer, so
		// nothing was sent. It may have been applied, and settling it is a
		// person's job with the group's own traffic screen.
		refusal := err.Error()
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	case err != nil:
		// Every credential is read before the first byte leaves, so a refusal
		// here is a switch that has not happened at all.
		refusal := fmt.Sprintf("nothing was sent: %s", err)
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	s.recordProcedureTrafficSwitch(run, group, attempt)
	return s.settledTrafficStep(ctx, run, step, now, attempt, false)
}

// runTrafficAttempt is the switch this run has already sent for this group, if
// it has sent one.
func (s *Server) runTrafficAttempt(groupID, runID string) (domain.TrafficSwitchAttempt, bool) {
	for _, attempt := range s.store.TrafficSwitchAttempts(groupID) {
		if attempt.RunID == runID {
			return attempt, true
		}
	}
	return domain.TrafficSwitchAttempt{}, false
}

// settledTrafficStep reads one attempt's outcome onto the step.
//
// took-effect is the only one that finishes it. did-not-take-effect is a
// finding -- every part of the switch was proven not to have moved -- so the
// step fails and the procedure's own policy decides what happens next. Unknown
// is the ordinary answer while customers may still hold the old address, and it
// is neither: the step rests unknown, a person is asked, and nothing is sent
// again.
func (s *Server) settledTrafficStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time, attempt domain.TrafficSwitchAttempt, already bool) ([]domain.RunbookTimelineEvent, bool) {
	evidence := trafficStepWords(attempt, already)
	switch attempt.Outcome {
	case domain.TrafficTookEffect:
		step.Evidence = auditCut(evidence, runEvidenceLimit)
		return s.finishStep(run, step, now, domain.ConditionTrue, "every name this switch moves answers with the new address at every resolver it names"), true
	case domain.TrafficDidNotTakeEffect:
		step.Evidence = auditCut(evidence, runEvidenceLimit)
		step.Error = evidence
		declared := run.Procedure[step.Index]
		return s.failStep(ctx, run, step, declared, now, evidence), true
	default:
		return s.groupStepUnknown(run, step, now, evidence,
			"whether this group's traffic moved is not known yet, which is the ordinary answer while customers may "+
				"still hold the old address. It is not a failure and it is not a reason to send the switch again: "+
				"look from outside with the group's traffic screen")
	}
}

// trafficStepWords is the attempt in the words an operator reads on the day,
// with the one number nobody can read again afterwards beside it: how long
// customers may keep the old address.
func trafficStepWords(attempt domain.TrafficSwitchAttempt, already bool) string {
	lines := []string{}
	if already {
		lines = append(lines, fmt.Sprintf("this run already sent this switch at %s, and nothing here sends a second one",
			attempt.StartedAt.UTC().Format(time.RFC3339)))
	}
	lines = append(lines, "the switch is "+string(attempt.Outcome), attempt.Summary)
	if attempt.DNS != nil {
		for _, record := range attempt.DNS.Records {
			lines = append(lines, fmt.Sprintf("%s: how long clients may keep the old address -- %s", record.Name, record.OldTTLSummary))
		}
	}
	if attempt.Webhook != nil && attempt.Webhook.AnswerLost {
		lines = append(lines, "the request to the far end was sent and never answered, so it may have been carried out")
	}
	return strings.Join(lines, ". ")
}

// recordProcedureTrafficSwitch audits a switch a procedure carried out, as the
// person who asked for the recovery. It is the switch an examiner asks about
// first, and the one nobody was watching a screen for.
func (s *Server) recordProcedureTrafficSwitch(run *domain.RunbookRun, group domain.ProtectionGroup, attempt domain.TrafficSwitchAttempt) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: run.RequestedBy,
		Action: domain.AuditTrafficSwitch, Target: "/api/v1/protection-groups/" + group.ID + "/traffic-switch",
		// "succeeded" is the house word for the action having been carried out,
		// as the hand-asked switch writes it. Whether the traffic moved is a
		// different question and is the outcome below, not this.
		Result: "succeeded",
		Metadata: map[string]string{
			"groupId": group.ID, "group": auditCut(group.Name, ruleValueLimit), "change": "switched",
			"outcome": string(attempt.Outcome), "runId": run.ID,
			"source":  "the procedure " + auditCut(run.RunbookName, ruleValueLimit),
			"summary": auditCut(attempt.Summary, runDetailLimit),
		},
	})
}

// ---- service.prove ----

// serviceProveStep asks the group's service checks, from this server and from
// outside every host, whether the service answers and whether it accepts
// writes. A listening socket a node reported about itself was never that: an
// agent answering at all means the node it runs on is the node that was
// supposed to be dead.
//
// It reads and changes nothing, so a restart in the middle costs a second
// reading. What it must never do is read a silence as an answer. Every check
// has to have answered as its declaration asks for the step to finish; one
// check nobody could read leaves the whole step unknown, because a proof with a
// hole in it is not a proof, and a timeout says you were not told.
func (s *Server) serviceProveStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	step.Attempts++
	facts, refusal := s.groupStepFacts(ctx, run, now)
	if refusal != "" {
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}
	checks, refusal := s.groupServiceChecks(facts, run.Kind, declared.Parameters["check"])
	if refusal != "" {
		return s.groupStepUnknown(run, step, now, refusal, refusal)
	}

	// Bounded by the step's own deadline where it has one, as a fence is. A
	// group of fifty services, each with its own timeout, must not be able to
	// hold a recovery open past the limit the procedure set; a check cut off by
	// it reads as a check nobody could take, which is unknown and not a pass.
	if step.DeadlineAt != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, *step.DeadlineAt)
		defer cancel()
	}

	// One at a time. A recovery walking a group of fifty services must not turn
	// this server into a load generator against a database that is still
	// replaying its log, which is what ServiceChecksAtOnce is for; asking them
	// in order keeps this step inside that bound rather than queueing behind it.
	results := make([]domain.ServiceCheckResult, 0, len(checks))
	for _, check := range checks {
		result := s.readServiceCheck(ctx, check)
		// Audited the same way a reading somebody asked for by hand is. A
		// reading is not a write, but it is this server opening a connection to
		// a customer's service, and the ones a procedure took are the ones
		// nobody was watching a screen for.
		s.recordProcedureServiceCheck(run, check, result)
		results = append(results, result)
	}
	outcome := serviceProofOutcome(results)
	evidence := serviceProofWords(results)
	switch outcome {
	case domain.ServiceCheckAnswered:
		step.Evidence = auditCut(evidence, runEvidenceLimit)
		return s.finishStep(run, step, now, domain.ConditionTrue, fmt.Sprintf(
			"every one of this group's %d service checks answered as it asks, which is an answer at one moment and not a service proven well", len(results))), true
	case domain.ServiceCheckNotAsExpected:
		step.Evidence = auditCut(evidence, runEvidenceLimit)
		step.Error = evidence
		return s.failStep(ctx, run, step, declared, now, evidence), true
	default:
		return s.groupStepUnknown(run, step, now, evidence,
			"at least one of this group's service checks could not be read, and a reading nobody took is never the "+
				"service being up. A timeout says you were not told")
	}
}

// recordProcedureServiceCheck audits one reading a procedure took, as the
// person who asked for the recovery.
func (s *Server) recordProcedureServiceCheck(run *domain.RunbookRun, check domain.ServiceCheck, result domain.ServiceCheckResult) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: run.RequestedBy,
		Action: domain.AuditServiceCheckRun, Target: "/api/v1/service-checks/" + check.ID + "/run",
		Result: "succeeded",
		Metadata: map[string]string{
			"checkId": check.ID, "nodeId": check.NodeID,
			"service": auditCut(check.Service, ruleValueLimit), "check": auditCut(check.Name, ruleValueLimit),
			"kind": string(check.Kind), "target": result.Target, "outcome": string(result.Outcome),
			"runId":   run.ID,
			"source":  "the procedure " + auditCut(run.RunbookName, ruleValueLimit),
			"summary": auditCut(result.Summary, ruleValueLimit),
		},
	})
}

// groupServiceChecks is the checks this step asks, or why there are none to
// ask. They are the checks on the side this run brings the group up on: the
// recovery side, or the original side on the way home. A check on the side
// being left behind would read the old primary answering as the new one being
// up, which is the one answer that must not happen here.
//
// Where the procedure names one check, that check and no other. It has to be
// one of the group's own: a procedure that could name any check in the fleet
// would be a procedure that proves a recovery with another group's service.
func (s *Server) groupServiceChecks(facts groupFacts, kind, named string) ([]domain.ServiceCheck, string) {
	nodes, side := facts.sides.recovery, "recovery side"
	if kind == domain.PlanFailback {
		nodes, side = facts.sides.primary, "original side"
	}
	if len(nodes) == 0 {
		return nil, fmt.Sprintf("%s has no node on its %s, so there is nothing for this step to ask", facts.group.Name, side)
	}
	checks := []domain.ServiceCheck{}
	for _, check := range s.store.ServiceChecks() {
		if slices.Contains(nodes, check.NodeID) {
			checks = append(checks, check)
		}
	}
	if named != "" {
		for _, check := range checks {
			if check.ID == named {
				return []domain.ServiceCheck{check}, ""
			}
		}
		return nil, fmt.Sprintf("this procedure names the service check %s, and %s has no such check on its %s. "+
			"Nothing was asked", named, facts.group.Name, side)
	}
	if len(checks) == 0 {
		return nil, fmt.Sprintf("%s has no service check on its %s, so nothing here can say whether its service "+
			"answers from outside. Write one for that side", facts.group.Name, side)
	}
	return checks, ""
}

// serviceProofOutcome is what several readings make of one proof.
//
// Unknown wins over a failure, and both win over an answer. A proof with a
// reading nobody could take in it says nothing about the service as a whole,
// and reporting the failure instead would put a definite word on an answer that
// has a hole in it.
func serviceProofOutcome(results []domain.ServiceCheckResult) domain.ServiceCheckOutcome {
	if len(results) == 0 {
		return domain.ServiceCheckUnknown
	}
	failed := false
	for _, result := range results {
		switch result.Outcome {
		case domain.ServiceCheckUnknown:
			return domain.ServiceCheckUnknown
		case domain.ServiceCheckNotAsExpected:
			failed = true
		}
	}
	if failed {
		return domain.ServiceCheckNotAsExpected
	}
	return domain.ServiceCheckAnswered
}

// serviceProofWords is every reading, named, with what it proved and what it
// did not. The second half is never left off: a reader who takes "answered" for
// "the service is well" is the failure this record exists to prevent.
func serviceProofWords(results []domain.ServiceCheckResult) string {
	lines := []string{}
	for _, result := range results {
		line := fmt.Sprintf("%s on %s is %s: %s", result.Name, result.Target, result.Outcome, result.Summary)
		if len(result.NotProven) > 0 {
			line += ". Not proven: " + strings.Join(result.NotProven, "; ")
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
