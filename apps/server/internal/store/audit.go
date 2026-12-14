package store

import (
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// MaxRefusedSignIns caps refused sign-ins apart from the rest of people's
// events. They are filed under People, but anyone who can reach the sign-in
// page can make them, so a guessing run evicts its own kind first.
const MaxRefusedSignIns = 2000

// AuditRetention is how long the audit log keeps an event, and the most it
// keeps of each kind so the state document stays bounded. People's events and
// machine events (agents and anonymous callers) are capped apart: a revoked
// agent retrying every few seconds fills its own cap, never people's.
type AuditRetention struct {
	MaxAge     time.Duration
	MaxPeople  int
	MaxMachine int
}

// DefaultAuditRetention keeps 90 days. An event is 250 to 320 bytes of the
// state document, which is rewritten whole every few seconds, so the caps hold
// the audit part of it near 9 MB. 25,000 is about 280 of people's actions a day
// for the whole window. MaxRefusedSignIns adds at most 2000 more.
var DefaultAuditRetention = AuditRetention{MaxAge: 90 * 24 * time.Hour, MaxPeople: 25000, MaxMachine: 5000}

// MaxAuditRetentionDays bounds a configured window. Days past about 106,000
// overflow time.Duration into a negative age, which puts the cutoff in the
// future and drops every event.
const MaxAuditRetentionDays = 3650

// AuditRetentionDays is a configured number of days as a window, at most
// MaxAuditRetentionDays.
func AuditRetentionDays(days int) time.Duration {
	return time.Duration(min(days, MaxAuditRetentionDays)) * 24 * time.Hour
}

// auditLog holds each kind oldest first, in the order events were added.
type auditLog struct {
	retention AuditRetention
	people    []domain.AuditEvent
	refused   []domain.AuditEvent
	machine   []domain.AuditEvent
}

func (l *auditLog) add(event domain.AuditEvent) {
	if event.RefusedSignIn() {
		l.refused = append(l.refused, event)
	} else if event.ByPerson() {
		l.people = append(l.people, event)
	} else {
		l.machine = append(l.machine, event)
	}
	l.prune(time.Now())
}

func (l *auditLog) prune(now time.Time) {
	cutoff := now.Add(-l.retention.MaxAge)
	l.people = trimAudit(l.people, cutoff, l.retention.MaxPeople)
	l.refused = trimAudit(l.refused, cutoff, MaxRefusedSignIns)
	l.machine = trimAudit(l.machine, cutoff, l.retention.MaxMachine)
}

// trimAudit drops what is past the cutoff or over the cap from the front. The
// slice is advanced, not copied; append reallocates once the array runs out.
func trimAudit(events []domain.AuditEvent, cutoff time.Time, limit int) []domain.AuditEvent {
	drop := max(len(events)-limit, 0)
	for drop < len(events) && events[drop].Timestamp.Before(cutoff) {
		drop++
	}
	clear(events[:drop])
	return events[drop:]
}

func (l *auditLog) all() []domain.AuditEvent {
	items := make([]domain.AuditEvent, 0, len(l.people)+len(l.refused)+len(l.machine))
	return append(append(append(items, l.people...), l.refused...), l.machine...)
}

func (s *Memory) AddAudit(event domain.AuditEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit.add(event)
}

// SetAuditRetention applies to what is already held as well as what comes.
func (s *Memory) SetAuditRetention(retention AuditRetention) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit.retention = retention
	s.audit.prune(time.Now())
}

// Audit is every event held, newest first.
func (s *Memory) Audit() []domain.AuditEvent {
	s.mu.RLock()
	items := s.audit.all()
	s.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Timestamp.After(items[j].Timestamp) })
	return items
}
