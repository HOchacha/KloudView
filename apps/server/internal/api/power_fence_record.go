package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Writing down what is asked of a server's power, before and after.
//
// The record of the request commits before the request goes out, and the
// outcome commits before anything rests on it. So a server that dies in between
// comes back to "it went out and nobody knows what came of it", which is what
// happened, and never to nothing at all.

// fenceAttemptStore is where attempts are kept. A production server is wired to
// (*store.Postgres).FenceAttempts().
type fenceAttemptStore interface {
	SaveFenceAttempt(ctx context.Context, attempt domain.FenceAttempt) error
	PruneFenceAttempts(ctx context.Context, nodeID string) error
	FenceAttempts(ctx context.Context, nodeID string) ([]domain.FenceAttempt, error)
	FenceAttemptForStep(ctx context.Context, stepKey string) (domain.FenceAttempt, bool, error)
}

// WithFenceAttempts supplies the store attempts on a server's power are kept in.
func (s *Server) WithFenceAttempts(attempts fenceAttemptStore) *Server {
	s.fenceAttempts = attempts
	return s
}

// recordSending commits that a request to change the power is about to go out.
//
// Where that cannot be stored, the request does not go out. A cut nobody could
// account for after a restart is worse than one made a minute later or by hand:
// a server somebody has since switched back on would be cut again, or a
// replacement would start on no evidence. The refusal names the way that needs
// no database.
func (s *Server) recordSending(ctx context.Context, attempt *domain.FenceAttempt) error {
	at := time.Now().UTC()
	if err := s.fenceAttempts.SaveFenceAttempt(ctx, attempt.Sending(at)); err != nil {
		slog.Error("a power request was not sent, because it could not be recorded first",
			"node", attempt.NodeID, "action", attempt.Action, "error", err)
		return refuse("this could not be written down first, so nothing was sent to the controller: a restart would " +
			"leave no sign that this server's power was changed. Try again once KloudView's own database answers. If it " +
			"cannot wait, change the power at the rack, at the power strip or on the controller's own screen, and have " +
			"two people record what they saw once the database is back")
	}
	attempt.SentAt = at
	return nil
}

// recordOutcome commits what came of an attempt and answers with what may be
// relied on. An outcome that could not be stored is not one: the record still
// says the request went out and nothing more, so that is what is answered.
//
// It runs on a deadline of its own, because the caller may have gone or the
// step may have run out of time while the controller was being waited for.
func (s *Server) recordOutcome(ctx context.Context, attempt domain.FenceAttempt) domain.FenceAttempt {
	ctx = context.WithoutCancel(ctx)
	if err := s.fenceAttempts.SaveFenceAttempt(ctx, attempt); err != nil {
		slog.Error("the outcome of a power request could not be recorded",
			"node", attempt.NodeID, "action", attempt.Action, "outcome", attempt.Outcome, "error", err)
		words := "this answer could not be stored, so nothing may rest on it and a restart will not remember it"
		if !attempt.SentAt.IsZero() {
			attempt.Outcome = domain.FenceUnknown
			words = "this outcome could not be stored, so nothing may rest on it: the record says only that the request went out"
		}
		attempt.Unproven = append(attempt.Unproven, words)
		return attempt
	}
	if err := s.fenceAttempts.PruneFenceAttempts(ctx, attempt.NodeID); err != nil {
		slog.Warn("old power attempts could not be dropped", "node", attempt.NodeID, "error", err)
	}
	return attempt
}
