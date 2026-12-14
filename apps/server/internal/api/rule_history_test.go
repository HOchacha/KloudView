package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type historyChange struct {
	Actor, RuleID, RuleName, Change, Reason string
	Fields                                  []struct {
		Field    string
		From, To json.RawMessage
	}
}

// fields reads a change as field=from→to, one per changed field, with an
// absent value empty.
func (c historyChange) fields() string {
	show := func(raw json.RawMessage) string {
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return ""
		}
		return fmt.Sprint(value)
	}
	parts := []string{}
	for _, field := range c.Fields {
		parts = append(parts, field.Field+"="+show(field.From)+"→"+show(field.To))
	}
	return strings.Join(parts, " ")
}

// scopedGet reads as someone working in the production scope.
func (f *exportFixture) scopedGet(path string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("X-KloudView-Subject", "scoped-user")
	request.Header.Set("X-KloudView-Scope", "production")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *exportFixture) history(subject, id string) (int, []historyChange) {
	f.t.Helper()
	path := "/api/v1/alert-rules/" + id + "/history"
	got := f.as(subject, http.MethodGet, path, "")
	if subject == "scoped-user" {
		got = f.scopedGet(path)
	}
	var body struct{ Items []historyChange }
	_ = json.Unmarshal(got.Body.Bytes(), &body)
	return got.Code, body.Items
}

func (f *exportFixture) createRule(body string) domain.AlertRule {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/alert-rules", body)
	var rule domain.AlertRule
	if err := json.Unmarshal(got.Body.Bytes(), &rule); err != nil || got.Code != http.StatusCreated {
		f.t.Fatalf("create = %d %s", got.Code, got.Body.String())
	}
	return rule
}

const diskRule = `{"name":"Disk full","metric":"disk","operator":">","threshold":80,"duration":"5m","severity":"warning","enabled":true}`

// An inspector asks who changed a threshold, when, from what to what, and
// why. The rule's history answers, and so does the export of the period.
func TestAThresholdChangeRecordsWhoChangedItFromWhatToWhatAndWhy(t *testing.T) {
	f := newExportFixture(t)
	rule := f.createRule(diskRule)
	edit := `{"name":"Disk full","metric":"disk","operator":">","threshold":90,"duration":"5m","severity":"warning","enabled":true,"reason":"스토리지 증설로 상향 (CHG-1042)"}`
	if got := f.call(http.MethodPut, "/api/v1/alert-rules/"+rule.ID, edit); got.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", got.Code, got.Body.String())
	}

	code, changes := f.history("admin", rule.ID)
	if code != http.StatusOK || len(changes) != 2 {
		t.Fatalf("history = %d %+v, want the edit and the creation", code, changes)
	}
	edited, created := changes[0], changes[1]
	if edited.Change != "updated" || edited.Actor != "admin" || edited.Reason != "스토리지 증설로 상향 (CHG-1042)" || edited.fields() != "threshold=80→90" {
		t.Fatalf("edit recorded as %+v (%s)", edited, edited.fields())
	}
	if created.Change != "created" || !strings.Contains(created.fields(), "threshold=→80") || !strings.Contains(created.fields(), "severity=→warning") {
		t.Fatalf("creation recorded as %+v (%s)", created, created.fields())
	}

	from := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	rows := f.table("/api/v1/alert-rule-changes?format=csv&from=" + url.QueryEscape(from))
	found := false
	for _, row := range rows {
		if row["change"] == "updated" {
			found = row["ruleId"] == rule.ID && row["ruleName"] == "Disk full" && row["actor"] == "admin" && row["field"] == "threshold" &&
				row["from"] == "80" && row["to"] == "90" && row["reason"] == "스토리지 증설로 상향 (CHG-1042)" && row["at"] != ""
		}
	}
	if !found {
		t.Fatalf("export rows = %+v, want the threshold edit", rows)
	}

	// A delete keeps the history and says why.
	if got := f.call(http.MethodDelete, "/api/v1/alert-rules/"+rule.ID+"?reason="+url.QueryEscape("서비스 종료"), ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	if _, changes := f.history("admin", rule.ID); len(changes) != 3 || changes[0].Change != "deleted" || changes[0].Reason != "서비스 종료" || !strings.Contains(changes[0].fields(), "threshold=90→") {
		t.Fatalf("after delete = %+v", changes)
	}
}

// A reason too long to be a reason is refused, and the rule is not changed.
func TestAnOverLongReasonIsRefusedAndChangesNothing(t *testing.T) {
	f := newExportFixture(t)
	rule := f.createRule(diskRule)
	long := strings.Repeat("a", ruleReasonLimit+1)
	edit := `{"name":"Disk full","metric":"disk","operator":">","threshold":95,"duration":"5m","severity":"warning","enabled":true,"reason":"` + long + `"}`
	if got := f.call(http.MethodPut, "/api/v1/alert-rules/"+rule.ID, edit); got.Code != http.StatusBadRequest {
		t.Fatalf("edit with an over-long reason = %d, want 400", got.Code)
	}
	if got := f.call(http.MethodDelete, "/api/v1/alert-rules/"+rule.ID+"?reason="+long, ""); got.Code != http.StatusBadRequest {
		t.Fatalf("delete with an over-long reason = %d, want 400", got.Code)
	}
	if stored, _ := f.memory.AlertRule(rule.ID); stored.Threshold != 80 {
		t.Fatalf("threshold = %v, want 80 unchanged", stored.Threshold)
	}
	if _, changes := f.history("admin", rule.ID); len(changes) != 1 {
		t.Fatalf("history = %+v, want the creation alone", changes)
	}
}

// A person who reads production's rules reads their history and no other
// rule's, including a rule moved into production from a scope they cannot
// read: where it was before is not theirs to see.
func TestRuleHistoryIsScopedLikeTheRules(t *testing.T) {
	memory := store.NewMemory()
	for _, env := range []string{"production", "staging"} {
		memory.PutGroup(domain.Group{ID: env, Name: env, Path: env})
	}
	engine := access.NewEngine()
	engine.PutRole(access.Role{ID: "rule-reader", Name: "Rule reader", Permissions: []access.Permission{{Resource: "alert-rules", Action: "read"}}})
	engine.PutScope(access.Scope{ID: "production-only", Name: "Production", Paths: []string{"production"}})
	engine.PutBinding(access.Binding{ID: "rule-binding", SubjectID: "scoped-user", RoleID: "rule-reader", ScopeID: "production-only"})
	server := NewWithAccess(memory, engine, "test-token", "")
	f := &exportFixture{t: t, memory: memory, server: server, handler: server.Handler()}

	production := f.createRule(`{"name":"Prod disk","metric":"disk","operator":">","threshold":80,"duration":"5m","severity":"warning","scopePath":"production","enabled":true}`)
	staging := f.createRule(`{"name":"Staging disk","metric":"disk","operator":">","threshold":70,"duration":"5m","severity":"warning","scopePath":"staging","enabled":true}`)
	moved := f.createRule(`{"name":"Moved disk","metric":"disk","operator":">","threshold":60,"duration":"5m","severity":"warning","scopePath":"staging","enabled":true}`)
	if got := f.call(http.MethodPut, "/api/v1/alert-rules/"+moved.ID, `{"name":"Moved disk","metric":"disk","operator":">","threshold":60,"duration":"5m","severity":"warning","scopePath":"production","enabled":true}`); got.Code != http.StatusOK {
		t.Fatalf("move = %d %s", got.Code, got.Body.String())
	}

	if code, changes := f.history("scoped-user", production.ID); code != http.StatusOK || len(changes) != 1 {
		t.Fatalf("own rule history = %d %+v", code, changes)
	}
	if code, changes := f.history("scoped-user", staging.ID); code != http.StatusForbidden || len(changes) != 0 {
		t.Fatalf("staging rule history = %d %+v, want 403", code, changes)
	}
	if code, changes := f.history("scoped-user", moved.ID); code != http.StatusOK || len(changes) != 0 {
		t.Fatalf("moved rule history = %d %+v, want none of what happened in staging", code, changes)
	}
	if _, changes := f.history("admin", moved.ID); len(changes) != 2 || changes[0].fields() != "scopePath=staging→production" {
		t.Fatalf("admin sees the move as %+v", changes)
	}

	got := f.scopedGet("/api/v1/alert-rule-changes")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "Prod disk") || strings.Contains(got.Body.String(), "Staging disk") || strings.Contains(got.Body.String(), "Moved disk") {
		t.Fatalf("scoped export = %d %s", got.Code, got.Body.String())
	}
}

// An import writes each rule it changes into that rule's history, with the
// fields it changed and "import" as the reason. A channel's secrets in the
// same file reach neither the history nor the audit log.
func TestAnImportRecordsEachRuleItChanges(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	file, raw := f.export("?secrets=include")
	rule := file.Rules[0]
	raw = strings.Replace(raw, `"threshold":90`, `"threshold":95`, 1)
	raw = strings.Replace(raw, `"rules":[`, `"rules":[{"id":"imported-mem","name":"Memory high","metric":"memory","operator":">","threshold":85,"duration":"10m","severity":"warning","enabled":true},`, 1)
	if got := f.importFile(raw); got.Code != http.StatusOK {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}

	_, changes := f.history("admin", rule.ID)
	if len(changes) != 2 || changes[0].Change != "updated" || changes[0].Reason != "import" || changes[0].fields() != "threshold=90→95" {
		t.Fatalf("imported edit recorded as %+v", changes)
	}
	if _, changes := f.history("admin", "imported-mem"); len(changes) != 1 || changes[0].Change != "created" || changes[0].Reason != "import" || !strings.Contains(changes[0].fields(), "threshold=→85") {
		t.Fatalf("imported rule recorded as %+v", changes)
	}

	audit, _ := json.Marshal(f.memory.Audit())
	exported := f.call(http.MethodGet, "/api/v1/alert-rule-changes", "").Body.String()
	for _, secret := range []string{"secretpart", "hunter2"} {
		if strings.Contains(string(audit), secret) || strings.Contains(exported, secret) {
			t.Fatalf("channel secret %q was recorded", secret)
		}
	}
}

// One value is bounded, so a rule's long unit list cannot bloat its audit row.
func TestARecordedValueIsBounded(t *testing.T) {
	units := []string{}
	for index := range 60 {
		units = append(units, strings.Repeat("u", 40)+string(rune('a'+index%26)))
	}
	before := domain.AlertRule{Kind: domain.RuleKindService, Units: units}
	changes := diffRule(&before, &domain.AlertRule{Kind: domain.RuleKindService})
	if len(changes) != 1 || changes[0].Field != "units" || len(changes[0].From) > ruleValueLimit+64 || !strings.Contains(string(changes[0].From), "truncated") {
		t.Fatalf("changes = %+v", changes)
	}
}

// With the database, a rule's history and the export are read from the audit
// table: by the rule, and by the period.
func TestRuleHistoryIsReadFromTheAuditTable(t *testing.T) {
	audit := openAuditSchema(t, "kloudview_api_rule_history")
	memory := store.NewMemory()
	server := New(memory, "test-token", "").WithAuditLog(audit)
	f := &exportFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	rule := f.createRule(diskRule)
	other := f.createRule(`{"name":"CPU high","metric":"cpu","operator":">","threshold":90,"duration":"5m","severity":"critical","enabled":true}`)
	time.Sleep(10 * time.Millisecond)
	beforeEdit := time.Now().UTC()
	edit := `{"name":"Disk full","metric":"disk","operator":">=","threshold":90,"duration":"5m","severity":"warning","enabled":true,"reason":"CHG-1042"}`
	if got := f.call(http.MethodPut, "/api/v1/alert-rules/"+rule.ID, edit); got.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", got.Code, got.Body.String())
	}

	_, changes := f.history("admin", rule.ID)
	if len(changes) != 2 || changes[0].Reason != "CHG-1042" || changes[0].fields() != "operator=>→>= threshold=80→90" || changes[1].Change != "created" {
		t.Fatalf("history = %+v", changes)
	}
	if _, changes := f.history("admin", other.ID); len(changes) != 1 || changes[0].RuleName != "CPU high" {
		t.Fatalf("the other rule's history = %+v", changes)
	}

	period := func(from, to time.Time) []map[string]string {
		return f.table("/api/v1/alert-rule-changes?format=csv&from=" + url.QueryEscape(from.Format(time.RFC3339Nano)) + "&to=" + url.QueryEscape(to.Format(time.RFC3339Nano)))
	}
	if rows := period(beforeEdit, time.Now().UTC().Add(time.Minute)); len(rows) != 2 || rows[0]["field"] != "operator" || rows[1]["field"] != "threshold" || rows[1]["reason"] != "CHG-1042" {
		t.Fatalf("export of the edit's period = %+v", rows)
	}
	if rows := period(beforeEdit.Add(-time.Hour), beforeEdit); len(rows) == 0 || rows[0]["change"] != "created" {
		t.Fatalf("export before the edit = %+v, want the creations alone", rows)
	} else {
		for _, row := range rows {
			if row["change"] != "created" {
				t.Fatalf("export before the edit holds %+v", row)
			}
		}
	}
}
