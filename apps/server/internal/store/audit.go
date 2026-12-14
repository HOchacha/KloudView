package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// AuditRetention is how long the audit log keeps an event, and the most it
// keeps of each kind. People's events and machine events (agents and anonymous
// callers) are capped apart: a revoked agent retrying every few seconds fills
// its own cap, never people's. With a database, people's events are bounded by
// MaxAge alone and MaxPeople only bounds what waits to be written.
type AuditRetention struct {
	MaxAge     time.Duration
	MaxPeople  int
	MaxMachine int
}

// DefaultAuditRetention keeps a year. Without a database the log lives in
// memory and in the state file, and the caps hold it near 9 MB: an event is
// 250 to 320 bytes.
var DefaultAuditRetention = AuditRetention{MaxAge: 365 * 24 * time.Hour, MaxPeople: 25000, MaxMachine: 5000}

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
	machine   []domain.AuditEvent
}

func (l *auditLog) add(event domain.AuditEvent) {
	if event.ByPerson() {
		l.people = append(l.people, event)
	} else {
		l.machine = append(l.machine, event)
	}
	l.prune(time.Now())
}

func (l *auditLog) prune(now time.Time) {
	cutoff := now.Add(-l.retention.MaxAge)
	l.people = trimAudit(l.people, cutoff, l.retention.MaxPeople)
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
	return append(append(make([]domain.AuditEvent, 0, len(l.people)+len(l.machine)), l.people...), l.machine...)
}

func (s *Memory) AddAudit(event domain.AuditEvent) {
	event = cleanAuditText(event)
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

// AuditQuery asks for one page of the audit log, newest first.
type AuditQuery struct {
	// Actor is "" for everyone, "people" for every signed-in person, or one
	// actor by name.
	Actor string
	// Action is an HTTP method in any case, or "" for every action.
	Action        string
	Limit, Offset int
	// Visible says whether the reader may see events with this key. It is asked
	// once per distinct key, not once per event.
	Visible func(AuditKey) bool
}

// AuditKey is what an event is authorized by: the resource it names, or failing
// that the scope it was made in.
type AuditKey struct {
	ResourceID string
	Scope      string
}

func auditKey(event domain.AuditEvent) AuditKey {
	return AuditKey{ResourceID: event.Metadata["resourceId"], Scope: event.Metadata["scope"]}
}

// AuditPage is one page and how many events match in all. Offset is the
// query's, no further than Total.
type AuditPage struct {
	Items  []domain.AuditEvent
	Total  int
	Offset int
}

func (q AuditQuery) matches(event domain.AuditEvent) bool {
	switch q.Actor {
	case "":
	case "people":
		if !event.ByPerson() {
			return false
		}
	default:
		if event.Actor != q.Actor {
			return false
		}
	}
	return q.Action == "" || strings.EqualFold(event.Action, q.Action)
}

// AuditPage answers the query from what memory holds.
func (s *Memory) AuditPage(_ context.Context, query AuditQuery) (AuditPage, error) {
	items := []domain.AuditEvent{}
	for _, event := range s.Audit() {
		if query.matches(event) && query.Visible(auditKey(event)) {
			items = append(items, event)
		}
	}
	offset := min(query.Offset, len(items))
	end := min(offset+query.Limit, len(items))
	return AuditPage{Items: items[offset:end], Total: len(items), Offset: offset}, nil
}

// Audit is every event held, newest first.
func (s *Memory) Audit() []domain.AuditEvent {
	s.mu.RLock()
	items := s.audit.all()
	s.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Timestamp.After(items[j].Timestamp) })
	return items
}

// cleanAuditText replaces NUL and invalid UTF-8 in what a caller controls. A
// request path is the caller's text: one unauthenticated POST to
// /api/v1/%00 put a NUL in an event, the state document then carried \u0000,
// which Postgres jsonb refuses, and every later save of the whole document
// failed.
func cleanAuditText(event domain.AuditEvent) domain.AuditEvent {
	clean := func(text string) string {
		return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "\uFFFD")
	}
	event.Actor, event.Action, event.Target = clean(event.Actor), clean(event.Action), clean(event.Target)
	event.Result, event.SourceIP = clean(event.Result), clean(event.SourceIP)
	if len(event.Metadata) > 0 {
		metadata := make(map[string]string, len(event.Metadata))
		for key, value := range event.Metadata {
			metadata[clean(key)] = clean(value)
		}
		event.Metadata = metadata
	}
	return event
}
