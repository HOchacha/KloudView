package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Checking that the evidence still says what it said.
//
// Between the moment a second person approved a declaration and the moment the
// first host is touched, minutes pass. In those minutes the server everybody
// thought was gone may have come back, or the standby everybody was about to
// promote may have become a primary because somebody else is half way through
// their own failover. Either of those turns the next step from a recovery into
// a second writer.
//
// So the first thing a failover does, before it fences anything, is read the
// same facts again and compare them with the ones the approver read. A fact
// that moved stops the run and asks a person -- it does not decide for them,
// because on a real disaster night a server coming back for ten seconds is
// sometimes the thing to ignore and sometimes the thing that saves the data,
// and nothing here can tell which.

// evidenceRecheckStep carries out the evidence.recheck server step.
//
// It is always Unknowable: a group whose facts could not be read again is a run
// that stops, never a run that carries on because nothing contradicted it.
func (s *Server) evidenceRecheckStep(ctx context.Context, run *domain.RunbookRun,
	step *domain.RunbookRunStep, now time.Time) ([]domain.RunbookTimelineEvent, bool) {
	if run.GroupID == "" {
		step.Error = "this run is not about a protection group, so there is no evidence to read again. A step " +
			"that checks a group's evidence belongs in a group's failover and nowhere else"
		return s.unknownStep(run, step, now, step.Error), true
	}
	group, ok := s.store.ProtectionGroup(run.GroupID)
	if !ok {
		step.Error = fmt.Sprintf("protection group %s is no longer in KloudView, so its evidence cannot be read "+
			"again", run.GroupID)
		return s.unknownStep(run, step, now, step.Error), true
	}
	facts := s.readGroupFacts(ctx, group, run.Kind, now)
	// The declaration is what the comparison is against. A run with none -- a
	// hand-written procedure carrying this step -- has nothing to compare, and
	// saying so is the honest answer rather than passing on an empty set.
	if s.declarations == nil || run.DeclarationID == "" {
		step.Error = "nothing authorised this run with a declaration, so there is no earlier reading of the " +
			"evidence to compare this one with. Start a failover from its group's declaration"
		return s.unknownStep(run, step, now, step.Error), true
	}
	declaration, found, err := s.declarations.Declaration(ctx, run.DeclarationID)
	if err != nil {
		step.Error = "the declaration that authorised this run could not be read, so nothing can say whether the " +
			"evidence has moved since it was approved"
		return s.unknownStep(run, step, now, step.Error), true
	}
	if !found {
		step.Error = fmt.Sprintf("declaration %s is not in KloudView any more", run.DeclarationID)
		return s.unknownStep(run, step, now, step.Error), true
	}
	changes := domain.EvidenceChanges(declaration.Evidence, facts.evidence)
	if len(changes) > 0 {
		words := make([]string, 0, len(changes))
		for _, change := range changes {
			words = append(words, change.Words())
		}
		step.Error = fmt.Sprintf("the evidence has moved since %s approved this at %s: %s. Read it and decide. "+
			"A server that has come back is not something this product will decide about for you, and a standby "+
			"that has become a primary means somebody else may already be promoting it",
			declaration.ApprovedBy, declaration.ApprovedAt.UTC().Format(time.RFC3339), strings.Join(words, "; "))
		step.Evidence = auditCut(step.Error, runEvidenceLimit)
		return s.unknownStep(run, step, now, step.Error), true
	}
	// Nothing moved. The record says which reading this was, by its
	// fingerprint, so that the record page can show that the run started
	// against the same facts the approval was given on.
	step.Evidence = auditCut(fmt.Sprintf(
		"every fact reads as it did when %s approved this: %s. Expected loss: %s",
		declaration.ApprovedBy, facts.evidence.Fingerprint16(), facts.loss.Summary), runEvidenceLimit)
	return s.finishStep(run, step, now, domain.ConditionTrue, "the evidence has not moved"), true
}
