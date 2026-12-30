package store

import (
	"slices"
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A node's management controller, the attempts to cut its power, and the words
// people have given for a server they looked at themselves.
//
// The controller record is an operator's low-churn writing-down, so it rides
// the state document the way sites and protection groups do. It holds no secret:
// a credential reference names a file on the KloudView server's host.
//
// An attestation rides the same document, and the reason that is safe is worth
// saying. A snapshot is written every few seconds, so a restart can lose the
// newest attestation. Losing one costs a person a second visit to the screen
// and can never make a pair out of one person's word, because an attestation is
// keyed by who gave it: the same person's second attestation replaces their
// first rather than joining it. Every attestation is also written to the audit
// log, which is a table and commits, so the record of who said what about a
// server outlives the operational state whatever happens.

// PutPowerController writes a node's controller.
func (s *Memory) PutPowerController(controller domain.PowerController) domain.PowerController {
	s.mu.Lock()
	defer s.mu.Unlock()
	controller.UpdatedAt = time.Now().UTC()
	s.powerControllers[controller.NodeID] = controller
	return controller
}

// PowerController is one node's controller.
func (s *Memory) PowerController(nodeID string) (domain.PowerController, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	controller, ok := s.powerControllers[nodeID]
	return controller, ok
}

// ListPowerControllers is every controller, by node.
func (s *Memory) ListPowerControllers() []domain.PowerController {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.PowerController, 0, len(s.powerControllers))
	for _, controller := range s.powerControllers {
		items = append(items, controller)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].NodeID < items[j].NodeID })
	return items
}

// DeletePowerController forgets a node's controller.
func (s *Memory) DeletePowerController(nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.powerControllers[nodeID]; !ok {
		return ErrNotFound
	}
	delete(s.powerControllers, nodeID)
	return nil
}

// fenceAttemptsKept is how many attempts one node keeps. A fence is a rare and
// deliberate act, so a handful is the whole history anybody reads on the day;
// the audit log keeps the rest for as long as audit is kept.
const fenceAttemptsKept = 20

// PutFenceAttempt records one attempt to read or cut a node's power, newest
// first.
//
// One reading is held per node, and a new one replaces it. A reading changed
// nothing, so a history of them would bury the three or four attempts that did
// -- but the latest one is the whole of what says where a controller stands,
// and dropping it was why a plan's controller-unproven gap could never be
// closed by the check the gap itself tells an operator to run.
func (s *Memory) PutFenceAttempt(attempt domain.FenceAttempt) domain.FenceAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.fenceAttempts[attempt.NodeID]
	if attempt.Action == domain.PowerActionRead {
		kept = slices.DeleteFunc(slices.Clone(kept), func(held domain.FenceAttempt) bool {
			return held.Action == domain.PowerActionRead
		})
	}
	held := append([]domain.FenceAttempt{attempt}, kept...)
	if len(held) > fenceAttemptsKept {
		held = held[:fenceAttemptsKept]
	}
	s.fenceAttempts[attempt.NodeID] = held
	return attempt
}

// FenceAttempts is what has been tried on one node, newest first.
func (s *Memory) FenceAttempts(nodeID string) []domain.FenceAttempt {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.fenceAttempts[nodeID])
}

// PutFenceAttestation records one person's word about one server in one run.
// It is keyed by run, node and who gave it, so the same person attesting twice
// replaces their own word rather than becoming a second person.
func (s *Memory) PutFenceAttestation(attestation domain.FenceAttestation) domain.FenceAttestation {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fenceAttestations[domain.FenceAttestationKey(attestation.RunID, attestation.NodeID, attestation.By)] = attestation
	return attestation
}

// FenceAttestations is every word given about one server in one run, oldest
// first.
func (s *Memory) FenceAttestations(runID, nodeID string) []domain.FenceAttestation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.FenceAttestation{}
	for _, attestation := range s.fenceAttestations {
		if attestation.RunID == runID && attestation.NodeID == nodeID {
			items = append(items, attestation)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].At.Equal(items[j].At) {
			return items[i].At.Before(items[j].At)
		}
		return items[i].By < items[j].By
	})
	return items
}

// PruneFenceAttestations drops the words that have run out, so a long-running
// server does not keep an expired attestation anybody could mistake for a live
// one. It returns how many went.
func (s *Memory) PruneFenceAttestations(before time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	gone := 0
	for key, attestation := range s.fenceAttestations {
		if attestation.ExpiresAt.Before(before) {
			delete(s.fenceAttestations, key)
			gone++
		}
	}
	return gone
}
