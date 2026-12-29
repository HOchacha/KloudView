package store

import (
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A group's traffic switch is kept the way its protection group is: one map
// keyed by the group, snapshotted with the rest of the operator's records. It
// is low-churn operator writing, so it rides state.json rather than taking a
// table of its own, and it holds no secret: a credential reference is a file
// name, and the file stays on the server's host.
//
// The attempts are kept here too, and they are written before anything is sent.
// That order is the whole reason they are kept: a server that stops between
// sending an update and hearing the answer leaves an open attempt behind, and
// an open attempt is what tells the next look to settle the question by
// resolving the name rather than by sending the update a second time.

// trafficAttemptsKept is how many attempts one group keeps. A switch happens
// on a disaster day and a rehearsal, so a handful is a long history; the cap
// is here so a loop that re-ran a switch cannot grow the snapshot without
// bound.
const trafficAttemptsKept = 50

func (s *Memory) PutTrafficSwitch(switchRecord domain.TrafficSwitch) domain.TrafficSwitch {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trafficSwitches == nil {
		s.trafficSwitches = map[string]domain.TrafficSwitch{}
	}
	switchRecord.Updated.At = time.Now().UTC()
	s.trafficSwitches[switchRecord.GroupID] = switchRecord
	return switchRecord
}

func (s *Memory) TrafficSwitch(groupID string) (domain.TrafficSwitch, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switchRecord, ok := s.trafficSwitches[groupID]
	return switchRecord, ok
}

// DeleteTrafficSwitch removes a group's switch and every attempt recorded
// against it. It reports whether there was one, so a delete can answer "there
// was nothing here" rather than pretending it removed something.
func (s *Memory) DeleteTrafficSwitch(groupID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteTrafficSwitchLocked(groupID)
}

func (s *Memory) deleteTrafficSwitchLocked(groupID string) bool {
	_, existed := s.trafficSwitches[groupID]
	delete(s.trafficSwitches, groupID)
	for id, attempt := range s.trafficAttempts {
		if attempt.GroupID == groupID {
			delete(s.trafficAttempts, id)
		}
	}
	return existed
}

// BeginTrafficSwitchAttempt opens an attempt, and only while the group has no
// other attempt still waiting for an answer; it returns that other attempt
// instead when there is one.
//
// The check and the write are one step under one lock, and that is the point.
// Two requests that each read "nothing in flight" and then each opened an
// attempt would each send an update, which is the one thing a switch must
// never do: the second update differs from the first only in that nobody knows
// whether the first arrived.
func (s *Memory) BeginTrafficSwitchAttempt(attempt domain.TrafficSwitchAttempt) (domain.TrafficSwitchAttempt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, held := range s.trafficAttempts {
		if held.GroupID == attempt.GroupID && held.Open() {
			return held, false
		}
	}
	if s.trafficAttempts == nil {
		s.trafficAttempts = map[string]domain.TrafficSwitchAttempt{}
	}
	s.trafficAttempts[attempt.ID] = attempt
	return attempt, true
}

// PutTrafficSwitchAttempt writes one attempt, whether it is being opened before
// an update is sent or settled afterwards.
func (s *Memory) PutTrafficSwitchAttempt(attempt domain.TrafficSwitchAttempt) domain.TrafficSwitchAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trafficAttempts == nil {
		s.trafficAttempts = map[string]domain.TrafficSwitchAttempt{}
	}
	s.trafficAttempts[attempt.ID] = attempt
	s.trimTrafficAttemptsLocked(attempt.GroupID)
	return attempt
}

// trimTrafficAttemptsLocked drops the oldest finished attempts past the cap. An
// open attempt is never dropped: it is the record that stops a lost answer from
// being settled by sending the update again.
func (s *Memory) trimTrafficAttemptsLocked(groupID string) {
	held := []domain.TrafficSwitchAttempt{}
	for _, attempt := range s.trafficAttempts {
		if attempt.GroupID == groupID && !attempt.Open() {
			held = append(held, attempt)
		}
	}
	if len(held) <= trafficAttemptsKept {
		return
	}
	sort.Slice(held, func(i, j int) bool { return held[i].StartedAt.Before(held[j].StartedAt) })
	for _, attempt := range held[:len(held)-trafficAttemptsKept] {
		delete(s.trafficAttempts, attempt.ID)
	}
}

func (s *Memory) TrafficSwitchAttempt(id string) (domain.TrafficSwitchAttempt, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	attempt, ok := s.trafficAttempts[id]
	return attempt, ok
}

// TrafficSwitchAttempts are a group's attempts, newest first.
func (s *Memory) TrafficSwitchAttempts(groupID string) []domain.TrafficSwitchAttempt {
	s.mu.RLock()
	defer s.mu.RUnlock()
	attempts := []domain.TrafficSwitchAttempt{}
	for _, attempt := range s.trafficAttempts {
		if attempt.GroupID == groupID {
			attempts = append(attempts, attempt)
		}
	}
	sort.Slice(attempts, func(i, j int) bool {
		if !attempts[i].StartedAt.Equal(attempts[j].StartedAt) {
			return attempts[i].StartedAt.After(attempts[j].StartedAt)
		}
		return attempts[i].ID > attempts[j].ID
	})
	return attempts
}

// OpenTrafficSwitchAttempt is the group's attempt that never heard an answer,
// oldest first, if there is one. A server that restarts mid-switch finds it
// here.
func (s *Memory) OpenTrafficSwitchAttempt(groupID string) (domain.TrafficSwitchAttempt, bool) {
	for _, attempt := range s.TrafficSwitchAttempts(groupID) {
		if attempt.Open() {
			return attempt, true
		}
	}
	return domain.TrafficSwitchAttempt{}, false
}
