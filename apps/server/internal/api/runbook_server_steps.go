package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Carrying out a server step.
//
// An outcome that is not known is never turned into a guess and never retried:
// the step rests as unknown and a person is asked.
//
// That holds across a restart. A power cut is recorded before it goes out,
// under the key of the step that asked, so a server that died before the run
// was saved finds that record when the step runs again and settles the step
// from it. The cut is not sent a second time, because by then somebody may have
// brought the server back up on purpose. See power_fence_record.go.

// serverStepGrants is the grant each server step needs of the person who asks
// for the procedure. Without this a procedure is a way round every one of
// them: somebody refused at /fence starts a run that carries a power.fence step
// and the power goes anyway, which would make the separate grant worth nothing.
//
// It is checked where the run is asked for, so the refusal arrives before
// anything has happened, and again inside the step, because a run reaching the
// engine by any other road must not be the exception.
var serverStepGrants = map[string]stepGrant{
	domain.ServerStepPowerFence:    {powerFencingResource, powerFencingFence, false},
	domain.ServerStepFenceAttested: {powerFencingResource, powerFencingRead, false},
	// Moving a group's traffic is the group's own grant, not a node's: traffic
	// belongs to the group and the scope that admits it is the group's. Without
	// this row the step held its own grant at the moment it ran and nothing
	// held it at the door, so somebody refused at the traffic switch could
	// start a run that reached the same place and only find out half way
	// through a failover -- after the fence and after the promote.
	domain.ServerStepTrafficSwitch: {protectionGroupResource, trafficSwitchAction, true},
}

// stepGrant is what a server step needs of whoever asks for the procedure.
// OfTheGroup separates the two kinds: a node's grant is checked against every
// server the step would act on, a group's against the group the run is for.
type stepGrant struct {
	Resource   string
	Action     string
	OfTheGroup bool
}

// serverStepsRefused is why a person may not ask for this procedure, empty
// where they may. Every server step the procedure holds is checked against the
// grant it needs, over the scope of the targets the run would act on.
func (s *Server) serverStepsRefused(r *http.Request, runbook domain.Runbook, targetIDs []string,
	group domain.ProtectionGroup) string {
	for _, step := range runbook.Steps {
		if step.Kind != domain.RunStepServer {
			continue
		}
		grant, ok := serverStepGrants[step.Operation]
		if !ok {
			continue
		}
		if grant.OfTheGroup {
			// A group step in a run that names no group is refused by
			// checkRunPrerequisites, as LimitGroupStep, which is the check whose
			// job the shape of a run is. Answering it here too would shadow a
			// 400 that says what is wrong with the request with a 403 that says
			// the person may not do it, which is a different and untrue thing.
			if group.ID == "" {
				continue
			}
			if !s.authorizeConfiguredScope(r, grant.Resource, grant.Action, "", group.Tags) {
				return fmt.Sprintf(
					"%q in this procedure needs the %s:%s grant on %s. A procedure is not a way round a grant: "+
						"somebody who may not move this group's traffic directly may not move it by starting a run",
					step.Name, grant.Resource, grant.Action, group.Name)
			}
			continue
		}
		acting := domain.StepTargets(step, targetIDs)
		if !s.authorizeAllTargets(r, grant.Resource, grant.Action, acting) {
			return fmt.Sprintf(
				"%q in this procedure needs the %s:%s grant on every server it would act on. A procedure is not a way round a grant: somebody who may not cut a server's power directly may not cut it by starting a run",
				step.Name, grant.Resource, grant.Action)
		}
	}
	return ""
}

// subjectHoldsGrant answers the same question authorizeResourceTarget answers,
// for a person named on a record rather than a person holding a request. The
// engine has no request: it is advancing a run a sweep picked up, possibly on a
// server that has restarted since the run was asked for.
func (s *Server) subjectHoldsGrant(subject, resourceName, action, targetID string) bool {
	paths, tags, ok := s.store.ResourceAccessContext(targetID)
	return s.authorizeWithContext(subject, resourceName, action, store.AccessContext{Paths: paths, Tags: tags}, ok)
}

// serverStepTarget is the server a server step is about: the run's target. A
// procedure runs against one node, so there is nothing to choose and nothing
// for a procedure to name wrongly.
func (s *Server) serverStepTarget(run *domain.RunbookRun, declared domain.RunbookStep) (domain.Resource, bool) {
	targets := domain.StepTargets(declared, run.TargetIDs)
	if len(targets) == 0 {
		return domain.Resource{}, false
	}
	// A fence is about one server. Where a step names none and the run carries
	// several, the first is the run's own subject, which is what a procedure
	// about one node has always meant.
	return s.store.Resource(targets[0])
}

// runServerStep begins one. Each kind either settles here or rests running and
// is read again by pollServerStep.
func (s *Server) runServerStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	node, ok := s.serverStepTarget(run, declared)
	if !ok {
		step.Error = "the server this procedure is about is no longer in KloudView"
		return s.unknownStep(run, step, now, step.Error), true
	}
	switch declared.Operation {
	case domain.ServerStepPowerFence:
		return s.fenceStep(ctx, run, step, node, now)
	case domain.ServerStepFenceAttested:
		step.Attempts++
		return s.attestedStep(run, step, declared, node, now)
	// The steps that are about the run's protection group rather than about one
	// node. Each reads the group through readGroupFacts and settles in this one
	// call; none of them rests, so none is reached by pollServerStep.
	case domain.ServerStepEvidenceRecheck:
		return s.evidenceRecheckStep(ctx, run, step, now)
	case domain.ServerStepStandbyPosition:
		return s.standbyPositionStep(ctx, run, step, declared, now)
	case domain.ServerStepTrafficSwitch:
		return s.trafficSwitchStep(ctx, run, step, now)
	case domain.ServerStepServiceProve:
		return s.serviceProveStep(ctx, run, step, declared, now)
	default:
		// Unreachable from a stored procedure: ValidateServerStep refuses
		// anything else at the door. It is here because the alternative to a
		// branch is a procedure that silently does nothing.
		step.Error = fmt.Sprintf("%q is not something this server does", declared.Operation)
		return s.unknownStep(run, step, now, step.Error), true
	}
}

// pollServerStep reads a server step that is resting. Only the attested step
// rests: a fence settles in one go, because the waiting it does is the settle
// wait between its two readings and that belongs inside the proof.
func (s *Server) pollServerStep(run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	declared := run.Procedure[step.Index]
	node, ok := s.serverStepTarget(run, declared)
	if !ok {
		step.Error = "the server this procedure is about is no longer in KloudView"
		return s.unknownStep(run, step, now, step.Error), true
	}
	if declared.Operation != domain.ServerStepFenceAttested {
		return nil, false
	}
	return s.attestedStep(run, step, declared, node, now)
}

// fenceStep cuts the target's power and finishes only on a proven fence.
//
// Anything else -- a controller that took the request and left the server
// running, one that died with the power it was asked to cut, one that cannot be
// shown to belong to this server -- rests as unknown with the reason in words.
// It is not retried, because the next thing to happen is a person reading what
// was proven and what was not and deciding whether the replacement may start.
func (s *Server) fenceStep(ctx context.Context, run *domain.RunbookRun, step *domain.RunbookRunStep, node domain.Resource, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	step.Attempts++
	// This step's own attempt from before a restart, if there is one.
	held, found, err := s.fenceAttempts.FenceAttemptForStep(ctx, step.IdempotencyKey)
	if err != nil {
		step.Error = "whether this step had already cut the power could not be read, so nothing was sent. " +
			"Two people's word is the way to settle this that needs no controller"
		return s.unknownStep(run, step, now, step.Error), true
	}
	if found {
		s.recordFenceAttempt(run.RequestedBy, "", "the procedure "+run.RunbookName, node, held)
		return s.settleFenceStep(run, step, held, now), true
	}
	if refusal := s.stepStopRefused(ctx, *run, step.Index); refusal != "" {
		step.Error = refusal
		return s.unknownStep(run, step, now, refusal), true
	}
	// The person who asked for this recovery, checked again here. The run was
	// refused at the door without this grant; a run that reached the engine by
	// any other road is refused here, because the power going is not something
	// to find out about afterwards.
	if !s.subjectHoldsGrant(run.RequestedBy, powerFencingResource, powerFencingFence, node.ID) {
		step.Error = fmt.Sprintf("%s does not hold the %s:%s grant on %s, so this procedure may not cut its power",
			run.RequestedBy, powerFencingResource, powerFencingFence, node.DisplayName())
		return s.unknownStep(run, step, now, step.Error), true
	}
	controller, ok := s.store.PowerController(node.ID)
	if !ok {
		step.Error = fmt.Sprintf("%s has no management controller recorded, so its power cannot be cut from here. Two people's word is the other way to settle this", node.DisplayName())
		return s.unknownStep(run, step, now, step.Error), true
	}
	// Bounded by the step's own deadline where it has one, so a controller that
	// hangs cannot hold a recovery open past the limit the procedure set.
	if step.DeadlineAt != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, *step.DeadlineAt)
		defer cancel()
	}
	// Cutting the power and proving it off takes as long as the controller
	// takes, and the engine's clock stopped before the request went out.
	//
	// Measured in the field, before this: every leg whose fence proved
	// recorded startedAt equal to finishedAt to the nanosecond, while the real
	// ten seconds showed only as the gap to the following branch. The one step
	// in a recovery that waits on a device outside this product read as
	// instant, in the record whose whole purpose is to say where the recovery
	// time went. A fence that failed to prove already recorded its real
	// elapsed time -- measured at 20.4s in a leg whose controller never
	// answered -- because those legs settle on a later engine pass than the one
	// that dispatched them. So this was the success path alone, which is the
	// path a recovery takes.
	//
	// settleFenceStep settles at stepSettledAt: the later of the engine's clock
	// and the clock now, so the path that already read correctly is unaffected.
	attempt := s.powerAttempt(ctx, node, controller, domain.FenceAttempt{
		Action: domain.PowerActionOff, RunID: run.ID, StepKey: step.IdempotencyKey,
		RequestedBy: run.RequestedBy, Reason: run.Reason,
	})
	// Audited as the person who asked for the recovery, because they are who
	// asked for this. A fence in the middle of a procedure is the one an
	// examiner asks about first, and the one nobody is watching a screen for.
	s.recordFenceAttempt(run.RequestedBy, "", "the procedure "+run.RunbookName, node, attempt)
	return s.settleFenceStep(run, step, attempt, now), true
}

// settleFenceStep finishes a fence step on a proven attempt, and on anything
// else rests it as unknown with the attempt's own words.
func (s *Server) settleFenceStep(run *domain.RunbookRun, step *domain.RunbookRunStep, attempt domain.FenceAttempt, now time.Time) []domain.RunbookTimelineEvent {
	step.Evidence = fenceWords(attempt)
	if attempt.Outcome != domain.FenceProven {
		step.Error = step.Evidence
		return s.unknownStep(run, step, stepSettledAt(now), step.Evidence)
	}
	return s.finishStep(run, step, stepSettledAt(now), domain.ConditionTrue, "the controller reported the power off twice and the server went quiet, which settles the fence")
}

// attestedStep waits for two people. It is the one step in the product whose
// evidence is a person's word, so what it writes says that in as many words.
func (s *Server) attestedStep(run *domain.RunbookRun, step *domain.RunbookRunStep, declared domain.RunbookStep, node domain.Resource, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	body := s.attestationBody(run.ID, node.ID)
	held := step.Evidence
	step.Evidence = body.Words
	wanted := declared.Parameters["state"]
	if body.Attested && wanted != "" {
		// Only the words the verdict rests on. Reading the whole history here
		// let one word that had run out, or one somebody had already corrected,
		// block two live words that said exactly what the procedure asked for.
		for _, attestation := range body.Counted {
			if attestation.State != wanted {
				body.Attested = false
				step.Evidence = fmt.Sprintf("this procedure asks for %q, and %s says %q: %s",
					wanted, attestation.By, attestation.State, body.Words)
				break
			}
		}
	}
	if body.Attested {
		// Never ConditionTrue dressed up as a proven fence: the decision this
		// writes to the record is the word "attested", and every later screen
		// reads it from here.
		decision := "attested by two people, which is not proven"
		if run.Status == domain.RunWaiting {
			// The run has been resting on this step, and a run moves out of
			// waiting before it can finish. Without this a procedure whose last
			// step is two people's word succeeds and then sits in waiting for
			// ever, which on a disaster day reads as nothing having happened.
			events := s.moveRun(run, domain.RunEventConditionMet, now, step.Index, "", body.Words)
			return append(events, s.finishStep(run, step, now, domain.ConditionTrue, decision)...), true
		}
		return s.finishStep(run, step, now, domain.ConditionTrue, decision), true
	}
	if step.DeadlineAt != nil && !now.Before(*step.DeadlineAt) {
		step.Error = "nobody finished saying what they checked before this step ran out of time: " + body.Words
		return s.unknownStep(run, step, now, step.Error), true
	}
	// Resting. The run shows what is still wanted and from whom, and the next
	// sweep or the next word reads it again. The first rest is written down,
	// the ones after it are not: a run whose record changed on every sweep
	// would bury the few events a person is reading it for.
	if step.Status == domain.RunStepRunning {
		// Written down again only when the words changed, which is somebody
		// having looked, or somebody's word having run out. A person watching a
		// recovery sees each of those and nothing in between.
		return nil, step.Evidence != held
	}
	step.Status = domain.RunStepRunning
	return s.moveRun(run, domain.RunEventWaitStarted, now, step.Index, "", body.Words), true
}

// unknownStep is how every server step that cannot say what happened ends: not
// failed, because a failure is something a procedure's policy can act on, and
// not done. A person is asked, and the step is never run again.
func (s *Server) unknownStep(run *domain.RunbookRun, step *domain.RunbookRunStep, now time.Time, reason string) []domain.RunbookTimelineEvent {
	step.Status = domain.RunStepUnknown
	step.FinishedAt = &now
	return s.moveRun(run, domain.RunEventStepUnknown, now, step.Index, "", reason)
}

// fenceWords is one attempt as a line somebody under pressure can read: what
// was proven first, then what was not.
func fenceWords(attempt domain.FenceAttempt) string {
	words := "the power is " + attempt.Outcome
	if attempt.Outcome == domain.FenceProven {
		words = "fenced, on the management controller's report"
	}
	for _, line := range attempt.Proven {
		words += "; " + line
	}
	for _, line := range attempt.Unproven {
		words += "; not proven: " + line
	}
	return auditCut(words, runDetailLimit)
}

// stepSettledAt is when a step that waited on something outside this product
// actually settled: the later of the engine's own clock and the clock now.
//
// The later of the two, and not simply the clock now, because a test advances
// the engine with a time of its own choosing and a step must not finish before
// it started. In a real run the clock now is always the later, and it is the
// only one that has the wait in it.
func stepSettledAt(now time.Time) time.Time {
	settled := time.Now().UTC()
	if settled.After(now) {
		return settled
	}
	return now
}
