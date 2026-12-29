package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// ruleReasonLimit bounds why a rule was changed, in bytes: a sentence or two
// and a ticket number.
const ruleReasonLimit = 1000

// ruleValueLimit bounds one recorded value. A rule's unit, process or port
// list can be long, and the audit row keeps the old and the new of each field.
const ruleValueLimit = 512

// ruleHistoryLimit is the most changes one read returns: the history of one
// rule, or an export's period.
const ruleHistoryLimit = 10000

// ruleChange is one change to an alert rule as the audit log keeps it: who
// made it, when, why, and each field's value before and after. A created rule
// has no before and a deleted rule no after.
type ruleChange struct {
	At       time.Time     `json:"at"`
	Actor    string        `json:"actor"`
	RuleID   string        `json:"ruleId"`
	RuleName string        `json:"ruleName"`
	Change   string        `json:"change"`
	Reason   string        `json:"reason"`
	Fields   []fieldChange `json:"fields"`
	// scopes are where the rule applied before and after: a reader must be
	// able to read the rule in each to see the change.
	scopes []ruleScope
}

type fieldChange struct {
	Field string          `json:"field"`
	From  json.RawMessage `json:"from,omitempty"`
	To    json.RawMessage `json:"to,omitempty"`
}

type ruleScope struct {
	ScopePath string            `json:"scopePath"`
	Selector  map[string]string `json:"selector,omitempty"`
}

// ruleReason reads why a rule is changed, or refuses one that is too long.
func ruleReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if len(reason) > ruleReasonLimit {
		return "", fmt.Errorf("reason is longer than %d characters", ruleReasonLimit)
	}
	return reason, nil
}

// ruleFields is a rule's criteria by JSON name: everything but its id and
// the times the store stamps.
func ruleFields(rule *domain.AlertRule) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if rule == nil {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(rule)), &fields)
	delete(fields, "id")
	delete(fields, "createdAt")
	delete(fields, "updatedAt")
	return fields
}

// plainJSON writes a value as compact JSON, with < > & as themselves: the audit
// log is read by people, and "\u003e" is not how anyone writes ">".
func plainJSON(value any) string {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(out.String(), "\n")
}

// boundedValue keeps a value whole up to ruleValueLimit bytes. A longer one is
// recorded as its cut text.
func boundedValue(value json.RawMessage) json.RawMessage {
	if len(value) <= ruleValueLimit {
		return value
	}
	return json.RawMessage(plainJSON(auditCut(string(value), ruleValueLimit)))
}

// diffRule lists each field whose value differs, by name.
func diffRule(before, after *domain.AlertRule) []fieldChange {
	return diffFields(ruleFields(before), ruleFields(after))
}

// diffFields lists each field whose value differs, by name. Shared by every
// audit event that records what somebody changed, so the shape of "what
// changed" is written once.
func diffFields(old, next map[string]json.RawMessage) []fieldChange {
	names := map[string]bool{}
	for name := range old {
		names[name] = true
	}
	for name := range next {
		names[name] = true
	}
	changes := []fieldChange{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if !bytes.Equal(old[name], next[name]) {
			changes = append(changes, fieldChange{Field: name, From: boundedValue(old[name]), To: boundedValue(next[name])})
		}
	}
	return changes
}

// recordRuleChange writes one change to the audit log. before is nil for a
// created rule and after for a deleted one.
func (s *Server) recordRuleChange(r *http.Request, before, after *domain.AlertRule, reason string) {
	rule, change := after, "updated"
	switch {
	case before == nil:
		change = "created"
	case after == nil:
		rule, change = before, "deleted"
	}
	scopes := []ruleScope{}
	for _, state := range []*domain.AlertRule{before, after} {
		if state == nil {
			continue
		}
		scope := ruleScope{ScopePath: state.ScopePath, Selector: state.Selector}
		if !slices.ContainsFunc(scopes, func(seen ruleScope) bool { return sameConfig(seen, scope) }) {
			scopes = append(scopes, scope)
		}
	}
	// The audit page shows an event to readers of its scope. A rule moved
	// between scopes names both, so only a Global reader sees that event there.
	scope := rule.ScopePath
	if len(scopes) > 1 && scopes[0].ScopePath != scopes[1].ScopePath {
		scope = ""
	}
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditAlertRule, Target: rulePath(rule.ID), Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{"scope": scope, "ruleId": rule.ID, "ruleName": auditCut(rule.Name, ruleValueLimit), "change": change, "reason": reason, "fields": plainJSON(diffRule(before, after)), "ruleScopes": plainJSON(scopes)},
	})
}

func rulePath(id string) string { return "/api/v1/alert-rules/" + id }

// readRuleChanges reads recorded rule changes, newest first, and keeps those
// the caller may read the rule in every scope of. complete is false when more
// matched than one read returns.
func (s *Server) readRuleChanges(r *http.Request, query store.AuditQuery) (changes []ruleChange, complete bool, err error) {
	query.Action, query.Limit = domain.AuditAlertRule, ruleHistoryLimit
	query.Visible = func(store.AuditKey) bool { return true }
	page, err := s.audit.AuditPage(r.Context(), query)
	if err != nil {
		return nil, false, err
	}
	changes = []ruleChange{}
	for _, event := range page.Items {
		change := ruleChange{At: event.Timestamp, Actor: event.Actor, RuleID: event.Metadata["ruleId"], RuleName: event.Metadata["ruleName"],
			Change: event.Metadata["change"], Reason: event.Metadata["reason"], Fields: []fieldChange{}}
		_ = json.Unmarshal([]byte(event.Metadata["fields"]), &change.Fields)
		_ = json.Unmarshal([]byte(event.Metadata["ruleScopes"]), &change.scopes)
		// An event that does not say where its rule applied is shown to
		// Global readers only.
		if len(change.scopes) == 0 {
			change.scopes = []ruleScope{{}}
		}
		if s.mayReadRuleScopes(r, change.scopes) {
			changes = append(changes, change)
		}
	}
	return changes, len(page.Items) == page.Total, nil
}

func (s *Server) mayReadRuleScopes(r *http.Request, scopes []ruleScope) bool {
	for _, scope := range scopes {
		if !s.mayReadAlertRule(r, domain.AlertRule{ScopePath: scope.ScopePath, Selector: scope.Selector}) {
			return false
		}
	}
	return true
}

// alertRuleHistory is every recorded change to one rule, newest first. A
// deleted rule keeps its history.
func (s *Server) alertRuleHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if rule, ok := s.store.AlertRule(id); ok && !s.mayReadAlertRule(r, rule) {
		writeError(w, http.StatusForbidden, "access_denied", "alert rule scope is not assigned")
		return
	}
	changes, complete, err := s.readRuleChanges(r, store.AuditQuery{Target: rulePath(id)})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": changes, "complete": complete})
}

// ruleChangeRecord is one field of one change in the export.
type ruleChangeRecord struct {
	At       string          `json:"at"`
	Actor    string          `json:"actor"`
	RuleID   string          `json:"ruleId"`
	RuleName string          `json:"ruleName"`
	Change   string          `json:"change"`
	Field    string          `json:"field"`
	From     json.RawMessage `json:"from,omitempty"`
	To       json.RawMessage `json:"to,omitempty"`
	Reason   string          `json:"reason"`
}

var ruleChangeColumns = []string{"at", "actor", "ruleId", "ruleName", "change", "field", "from", "to", "reason"}

// cellValue writes a recorded value for a spreadsheet: text as itself, other
// values as JSON.
func cellValue(value json.RawMessage) string {
	var text string
	if json.Unmarshal(value, &text) == nil {
		return text
	}
	return string(value)
}

func (c ruleChangeRecord) cells() []string {
	return []string{c.At, c.Actor, c.RuleID, c.RuleName, c.Change, c.Field, cellValue(c.From), cellValue(c.To), c.Reason}
}

// exportRuleChanges is every recorded rule change in the period, one row per
// changed field, oldest first.
func (s *Server) exportRuleChanges(w http.ResponseWriter, r *http.Request) {
	query, err := parseExportQuery(r, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	changes, complete, err := s.readRuleChanges(r, store.AuditQuery{From: query.from, To: query.to})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable", err.Error())
		return
	}
	if !complete {
		writeError(w, http.StatusBadRequest, "invalid_export", fmt.Sprintf("more than %d rule changes in the period; choose a shorter one", ruleHistoryLimit))
		return
	}
	items := []ruleChangeRecord{}
	for _, change := range slices.Backward(changes) {
		// To the second, unlike the other exports: two edits a minute apart
		// must read in their order.
		row := ruleChangeRecord{At: change.At.In(query.location).Format(time.RFC3339), Actor: change.Actor, RuleID: change.RuleID, RuleName: change.RuleName, Change: change.Change, Reason: change.Reason}
		if len(change.Fields) == 0 {
			items = append(items, row)
		}
		for _, field := range change.Fields {
			row.Field, row.From, row.To = field.Field, field.From, field.To
			items = append(items, row)
		}
	}
	writeExport(w, "rule-changes", query, true, ruleChangeColumns, items, ruleChangeRecord.cells)
}
