package store

import (
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Service checks are kept the way an operator's service decisions are, and for
// the same reason: they are what a person wrote down about one service on one
// node, they change rarely, and they must outlive a restart. They ride the
// state document rather than taking a table of their own.
//
// Nothing secret is in them. A check names a credential by reference; the
// credential itself lives in a root-owned directory on this server's host and
// never in the database, because the database is snapshotted, replicated to
// the recovery site, backed up and exported.

// PutServiceCheck writes one check and returns it as stored.
func (s *Memory) PutServiceCheck(check domain.ServiceCheck) domain.ServiceCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serviceChecks == nil {
		s.serviceChecks = map[string]domain.ServiceCheck{}
	}
	now := time.Now().UTC()
	if previous, ok := s.serviceChecks[check.ID]; ok {
		check.CreatedAt = previous.CreatedAt
	} else {
		check.CreatedAt = now
	}
	check.UpdatedAt = now
	s.serviceChecks[check.ID] = check
	return check
}

// ServiceCheck is one check by id.
func (s *Memory) ServiceCheck(id string) (domain.ServiceCheck, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	check, ok := s.serviceChecks[id]
	return check, ok
}

// ServiceChecks are every check, in a fixed order: by the service they prove
// and then by name, so two reads of a list agree.
func (s *Memory) ServiceChecks() []domain.ServiceCheck {
	s.mu.RLock()
	defer s.mu.RUnlock()
	checks := make([]domain.ServiceCheck, 0, len(s.serviceChecks))
	for _, check := range s.serviceChecks {
		checks = append(checks, check)
	}
	sortServiceChecks(checks)
	return checks
}

// ServiceChecksOf are the checks that prove one service.
func (s *Memory) ServiceChecksOf(nodeID, service string) []domain.ServiceCheck {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serviceChecksOfLocked(nodeID, service)
}

func (s *Memory) serviceChecksOfLocked(nodeID, service string) []domain.ServiceCheck {
	wanted := domain.ServiceCheckService(nodeID, service)
	checks := []domain.ServiceCheck{}
	for _, check := range s.serviceChecks {
		if domain.ServiceCheckService(check.NodeID, check.Service) == wanted {
			checks = append(checks, check)
		}
	}
	sortServiceChecks(checks)
	return checks
}

// DeleteServiceCheck removes one check. A check is a read with no history, so
// deleting one leaves nothing behind to reconcile.
func (s *Memory) DeleteServiceCheck(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.serviceChecks[id]; !ok {
		return ErrNotFound
	}
	delete(s.serviceChecks, id)
	return nil
}

// UpdateServiceCheck writes a check only while it is still the one the caller
// read, so two consoles editing the same check do not write over each other.
func (s *Memory) UpdateServiceCheck(check domain.ServiceCheck, read time.Time) (domain.ServiceCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.serviceChecks[check.ID]
	if !ok {
		return domain.ServiceCheck{}, ErrNotFound
	}
	if !current.UpdatedAt.Equal(read) {
		return domain.ServiceCheck{}, ErrChanged
	}
	now := time.Now().UTC()
	check.CreatedAt, check.UpdatedAt = current.CreatedAt, now
	s.serviceChecks[check.ID] = check
	return check, nil
}

func sortServiceChecks(checks []domain.ServiceCheck) {
	sort.Slice(checks, func(i, j int) bool {
		left := domain.ServiceCheckService(checks[i].NodeID, checks[i].Service)
		right := domain.ServiceCheckService(checks[j].NodeID, checks[j].Service)
		if left != right {
			return left < right
		}
		if checks[i].Name != checks[j].Name {
			return checks[i].Name < checks[j].Name
		}
		return checks[i].ID < checks[j].ID
	})
}

// forgetNodeChecksLocked drops the checks of a node that is gone. Left behind,
// they would be instructions to dial an address on behalf of a node nothing
// else in this product can open.
func (s *Memory) forgetNodeChecksLocked(id string) {
	for key, check := range s.serviceChecks {
		if check.NodeID == id {
			delete(s.serviceChecks, key)
		}
	}
}
