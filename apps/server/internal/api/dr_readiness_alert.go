package api

import (
	"fmt"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// readinessAlertPrefix names a group's DR readiness alert. One alert stays open
// per group, and its id carries the group so the open one is found again after a
// restart without a map to rebuild.
const readinessAlertPrefix = "alert-dr-readiness-"

// readinessSeverity is how loudly each verdict is reported. Not knowing whether
// a recovery works is as serious as knowing it does not: both are critical,
// because an operator who believes a group is protected and is wrong is in the
// same position either way. A group that is ready raises nothing.
func readinessSeverity(verdict domain.ReadinessVerdict) string {
	switch verdict {
	case domain.ReadinessNotRecoverable, domain.ReadinessUnknown:
		return "critical"
	case domain.ReadinessMissesTarget, domain.ReadinessNeedsWork:
		return "warning"
	default:
		return ""
	}
}

// readinessAlertSummary is the sentence an operator reads. A unit-bearing alert
// is shown verbatim rather than through a label dictionary, so this is the whole
// of what they are told: it names the group and the verdict in words.
func readinessAlertSummary(group domain.ProtectionGroup, verdict domain.ReadinessVerdict) string {
	switch verdict {
	case domain.ReadinessNotRecoverable:
		return fmt.Sprintf("Protection group %s cannot be recovered: read its DR readiness page for which event it fails and why.", group.Name)
	case domain.ReadinessUnknown:
		return fmt.Sprintf("Whether protection group %s can be recovered cannot be told: part of the evidence could not be read. Read its DR readiness page for what is missing.", group.Name)
	case domain.ReadinessMissesTarget:
		return fmt.Sprintf("Protection group %s can be recovered but not within its own recovery point: read its DR readiness page for how far behind it is.", group.Name)
	default:
		return fmt.Sprintf("Protection group %s needs work before a recovery can be relied on: read its DR readiness page for what to do next.", group.Name)
	}
}

// readinessAlert reports one group's verdict moving.
//
// A notification goes out only when the stored verdict changes, and the stored
// verdict is the dedupe state, so nothing repeats while nothing changes and a
// restart does not report the whole fleet again.
func (s *Server) readinessAlert(group domain.ProtectionGroup, members []domain.ProtectionMember, saved store.ReadinessSave, now time.Time) {
	verdict := saved.Readiness.Verdict
	if saved.Before == verdict || !verdict.Valid() {
		return
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	open, isOpen := s.openReadinessAlert(group.ID)
	if verdict == domain.ReadinessReady {
		if isOpen {
			s.resolveReadinessAlert(open, members, now)
		}
		return
	}
	// Planned work is planned work: a group whose every member node is under an
	// active silence raises nothing. A group reaching ready still closes its
	// alert above, because an alert left open about a recovery that now works
	// is the same false reading in the other direction.
	if s.readinessSilenced(members, now) {
		return
	}
	severity := readinessSeverity(verdict)
	alert := domain.Alert{
		ID: readinessAlertPrefix + group.ID,
		// A protection group is not a resource. The console renders an alert's
		// "Inspect resource" link and guards its Silence button on ResourceID,
		// so a group id there would give an operator a link that opens nothing
		// and a silence covering nothing. Unit is the field that already means
		// "the target this alert is about".
		ResourceID: "", Unit: group.ID,
		Name: "DR readiness: " + group.Name, Severity: severity, Status: "firing",
		Summary: readinessAlertSummary(group, verdict), StartedAt: now, UpdatedAt: now,
	}
	if isOpen {
		// The same trouble carrying on: the alert keeps the moment it started
		// and whoever took it, and only says what it now says.
		alert.ID, alert.StartedAt, alert.Assignee = open.ID, open.StartedAt, open.Assignee
		alert.Status = open.Status
		alert.SilencedAt = open.SilencedAt
	}
	stored := s.store.PutAlert(alert)
	// Every change this far delivers as "firing", improvements included, and
	// only resolveReadinessAlert sends "resolved".
	//
	// Improvements were "resolved" at first, on the reasoning that the alert
	// stays open with the better severity and the word only marks the
	// direction. A live run showed what an operator actually receives from
	// that: a group whose verdict moved not-recoverable -> unknown delivered
	// the title "[CRITICAL] DR readiness: Core banking resolved" above the
	// sentence "whether it can be recovered cannot be told". The notification
	// layer renders the event into the title on every channel, so the one word
	// an operator skims said the opposite of the paragraph under it. That is
	// the same failure as a false "ready", reached through the alert rather
	// than the page, and worse than one on the page: a title is read in
	// passing, a page has to be opened.
	//
	// So the word is kept for the only thing it can truthfully mean here, a
	// group that reached ready -- which this phase's fencing rule makes
	// unreachable, and that is the honest answer rather than a gap. Getting
	// better still notifies: same alert, new severity, new summary. "Alert
	// when it recovers" is honoured by telling the operator the verdict moved,
	// not by telling them it is over.
	s.deliverReadinessAlert(stored, "firing", members)
}

// closeReadinessAlert resolves a group's alert because the group is gone. It
// is dispatched to nobody: a group that no longer exists is not news of a
// recovery that now works, and the routes are matched by member nodes the group
// no longer holds.
func (s *Server) closeReadinessAlert(groupID string, now time.Time) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	open, isOpen := s.openReadinessAlert(groupID)
	if !isOpen {
		return
	}
	open.Status, open.ResolvedAt, open.UpdatedAt = "resolved", &now, now
	s.store.PutAlert(open)
}

// resolveReadinessAlert closes a group's alert because the group is ready.
func (s *Server) resolveReadinessAlert(open domain.Alert, members []domain.ProtectionMember, now time.Time) {
	open.Status = "resolved"
	open.ResolvedAt = &now
	open.UpdatedAt = now
	s.deliverReadinessAlert(s.store.PutAlert(open), "resolved", members)
}

// openReadinessAlert is the group's alert that is still open, if it has one.
// It is read from the stored alerts rather than from the in-memory index of
// firing conditions, because that index is rebuilt on start from rule-driven
// alerts alone and a readiness alert has no rule.
func (s *Server) openReadinessAlert(groupID string) (domain.Alert, bool) {
	alert, ok := s.store.Alert(readinessAlertPrefix + groupID)
	if !ok || alert.Status == "resolved" || alert.DeletedAt != nil {
		return domain.Alert{}, false
	}
	return alert, true
}

// readinessSilenced says whether every member node of the group is under an
// active silence. A group with no members is not silenced: there is nothing
// anybody declared planned work on.
func (s *Server) readinessSilenced(members []domain.ProtectionMember, now time.Time) bool {
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if !s.alertSilenced(member.NodeID, now) {
			return false
		}
	}
	return true
}

// deliverReadinessAlert sends a group's alert to the routes that cover any of
// its member nodes: a route scoped to part of the fleet hears about a group
// that holds a node in that part.
//
// It does not recompute inhibitions. An inhibition matches its source and
// target by the scope of their resource, and a group alert names no resource,
// so no inhibition can reach one; recomputing on every tick of a one-minute job
// would test every alert against every rule for nothing.
func (s *Server) deliverReadinessAlert(alert domain.Alert, event string, members []domain.ProtectionMember) {
	if alert.Inhibited {
		return
	}
	if event == "firing" && alert.Status != "firing" {
		return
	}
	s.dispatchNotificationMatching(alert, event, func(route domain.NotificationRoute) bool {
		if len(members) == 0 {
			return s.store.ResourceMatchesScope("", route.ScopePath, route.Selector)
		}
		for _, member := range members {
			if s.store.ResourceMatchesScope(member.NodeID, route.ScopePath, route.Selector) {
				return true
			}
		}
		return false
	})
}
