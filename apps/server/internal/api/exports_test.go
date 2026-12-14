package api

import (
	"encoding/csv"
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

type exportFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
}

func newExportFixture(t *testing.T) *exportFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	return &exportFixture{t: t, memory: memory, server: server, handler: server.Handler()}
}

func (f *exportFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *exportFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as("admin", method, path, body)
}

// table reads a CSV export into rows keyed by column name.
func (f *exportFixture) table(path string) []map[string]string {
	f.t.Helper()
	got := f.call(http.MethodGet, path, "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("%s = %d %s", path, got.Code, got.Body.String())
	}
	if kind := got.Header().Get("Content-Type"); !strings.HasPrefix(kind, "text/csv") {
		f.t.Fatalf("%s content type = %q", path, kind)
	}
	records, err := csv.NewReader(got.Body).ReadAll()
	if err != nil {
		f.t.Fatal(err)
	}
	rows := []map[string]string{}
	for _, record := range records[1:] {
		row := map[string]string{}
		for index, column := range records[0] {
			row[column] = record[index]
		}
		rows = append(rows, row)
	}
	return rows
}

func at(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func TestAlertExportKeepsDeletedAndSilencedAlertsToTheMinute(t *testing.T) {
	f := newExportFixture(t)
	resolved := at("2026-12-01T09:47:10Z")
	f.memory.PutAlert(domain.Alert{ID: "alert-disk", RuleID: "rule-disk", Name: "Disk full", Severity: "critical", Status: "resolved", ResourceID: "node-01", StartedAt: at("2026-12-01T09:05:59Z"), ResolvedAt: &resolved})
	f.memory.PutAlert(domain.Alert{ID: "alert-cpu", RuleID: "rule-cpu", Name: "CPU high", Severity: "warning", Status: "firing", ResourceID: "node-02", StartedAt: at("2026-12-02T00:00:00Z")})
	f.memory.PutAlert(domain.Alert{ID: "alert-old", Name: "Before the period", Severity: "warning", Status: "resolved", ResourceID: "node-01", StartedAt: at("2026-10-01T00:00:00Z"), ResolvedAt: &[]time.Time{at("2026-10-01T01:00:00Z")}[0]})

	// Silenced while it fired, then resolved: the history still says so.
	cpu, _ := f.memory.Alert("alert-cpu")
	cpu.Status = "silenced"
	f.memory.PutAlert(cpu)
	cpu.Status = "resolved"
	f.memory.PutAlert(cpu)

	if got := f.call(http.MethodDelete, "/api/v1/alerts/alert-disk", ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	var live struct{ Items []domain.Alert }
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/v1/alerts", "").Body.Bytes(), &live)
	for _, alert := range live.Items {
		if alert.ID == "alert-disk" {
			t.Fatal("a deleted alert is still on the live list")
		}
	}

	rows := f.table("/api/v1/alerts/export?format=csv&from=2026-11-15T00:00:00Z&to=2026-12-15T00:00:00Z&tz=Asia/Seoul")
	if len(rows) != 2 {
		t.Fatalf("rows = %v, want the disk and cpu alerts only", rows)
	}
	disk, cpuRow := rows[0], rows[1]
	want := map[string]string{"id": "alert-disk", "alert": "Disk full", "ruleId": "rule-disk", "severity": "critical", "targetId": "node-01", "firedAt": "2026-12-01T18:05+09:00", "resolvedAt": "2026-12-01T18:47+09:00", "status": "resolved", "silenced": "no"}
	for column, value := range want {
		if disk[column] != value {
			t.Errorf("disk %s = %q, want %q", column, disk[column], value)
		}
	}
	if disk["deletedAt"] == "" {
		t.Error("the deleted alert does not say it was deleted")
	}
	if disk["durationMinutes"] != "41.2" {
		t.Errorf("disk durationMinutes = %q, want 41.2", disk["durationMinutes"])
	}
	if cpuRow["silenced"] != "yes" || cpuRow["silencedAt"] == "" || cpuRow["status"] != "resolved" {
		t.Errorf("cpu row = %v, want silenced and resolved", cpuRow)
	}
}

func TestAnExportIsAuditedWithWhatWasAskedFor(t *testing.T) {
	f := newExportFixture(t)
	f.call(http.MethodGet, "/api/v1/alerts", "")
	f.call(http.MethodGet, "/api/v1/alerts/export?format=csv", "")
	f.as("nobody", http.MethodGet, "/api/v1/agents/coverage", "")
	events := f.memory.Audit()
	if len(events) != 2 {
		t.Fatalf("audit = %v, want the two exports and not the list", auditTargets(f.memory))
	}
	for _, event := range events {
		if event.Action != http.MethodGet {
			t.Errorf("event %+v", event)
		}
		switch event.Target {
		case "/api/v1/alerts/export":
			if event.Actor != "admin" || event.Result != "succeeded" || event.Metadata["query"] != "format=csv" {
				t.Errorf("alert export event = %+v", event)
			}
		case "/api/v1/agents/coverage":
			if event.Result != "failed" {
				t.Errorf("a refused export = %+v, want failed", event)
			}
		default:
			t.Errorf("unexpected event %+v", event)
		}
	}
}

// An expected list as long as a URL may be is still exported, and its audit
// event keeps the start of the query and how long it was, not all of it.
func TestAnExportsAuditedQueryIsCapped(t *testing.T) {
	f := newExportFixture(t)
	hosts := strings.Repeat("hv-0123456789,", 1000)
	query := "expected=" + url.QueryEscape(hosts)
	if got := f.call(http.MethodGet, "/api/v1/agents/coverage?"+query, ""); got.Code != http.StatusOK {
		t.Fatalf("coverage = %d %s", got.Code, got.Body.String())
	}
	events := f.memory.Audit()
	if len(events) != 1 {
		t.Fatalf("audit = %v", auditTargets(f.memory))
	}
	recorded := events[0].Metadata["query"]
	marker := fmt.Sprintf("...[truncated, %d bytes]", len(query))
	if len(recorded) > auditQueryLimit+len(marker) || !strings.HasPrefix(recorded, query[:100]) || !strings.HasSuffix(recorded, marker) {
		t.Fatalf("recorded query is %d bytes: %.80q...%q", len(recorded), recorded, recorded[max(0, len(recorded)-40):])
	}
}

func TestOutageExportOutlivesDeletingTheAlert(t *testing.T) {
	f := newExportFixture(t)
	agent := enrolAgent(t, f.handler).Agent
	quiet := at("2026-12-10T01:00:30Z")
	stored, _ := f.memory.Agent(agent.ID)
	stored.LastSeenAt = quiet
	f.memory.UpsertAgent(stored)
	f.server.sweepConnectivity(quiet.Add(time.Minute))
	stored.LastSeenAt = at("2026-12-10T02:30:00Z")
	f.memory.UpsertAgent(stored)
	f.server.sweepConnectivity(at("2026-12-10T02:30:05Z"))

	for _, alert := range f.memory.ListAlerts() {
		if got := f.call(http.MethodDelete, "/api/v1/alerts/"+alert.ID, ""); got.Code != http.StatusNoContent {
			t.Fatalf("delete = %d", got.Code)
		}
	}
	rows := f.table("/api/v1/agents/outages?format=csv&from=2026-12-10T00:00:00Z&to=2026-12-11T00:00:00Z")
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	want := map[string]string{"hostname": "node-01", "agentId": agent.ID, "disconnectedAt": "2026-12-10T01:00Z", "recoveredAt": "2026-12-10T02:30Z", "durationMinutes": "89.6", "ongoing": "no"}
	for column, value := range want {
		if rows[0][column] != value {
			t.Errorf("%s = %q, want %q", column, rows[0][column], value)
		}
	}
}

func TestCoverageMarksExpectedHostsWithNoAgent(t *testing.T) {
	f := newExportFixture(t)
	enrolAgent(t, f.handler)
	var body struct {
		Items []coverageRecord
	}
	got := f.call(http.MethodGet, "/api/v1/agents/coverage?expected="+url.QueryEscape("NODE-01.example.local, hv-02\nhv-03"), "")
	if got.Code != http.StatusOK {
		t.Fatalf("coverage = %d %s", got.Code, got.Body.String())
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, item := range body.Items {
		statuses[item.Hostname] = item.Status + "/" + item.Expected
	}
	want := map[string]string{"node-01": "online/yes", "hv-02": "missing/yes", "hv-03": "missing/yes"}
	if len(statuses) != len(want) {
		t.Fatalf("rows = %v, want %v", statuses, want)
	}
	for host, value := range want {
		if statuses[host] != value {
			t.Errorf("%s = %q, want %q", host, statuses[host], value)
		}
	}
	rows := f.table("/api/v1/agents/coverage?format=csv")
	if len(rows) != 1 || rows[0]["version"] != "0.1.0" || rows[0]["lastSeenAt"] == "" || rows[0]["expected"] != "" {
		t.Fatalf("rows without a list = %v", rows)
	}
}

// A user whose scope is production gets the production agent and not the
// staging one, as the resource list would show them.
func TestCoverageExportKeepsAScopedUserInTheirScope(t *testing.T) {
	memory := store.NewMemory()
	for _, env := range []string{"production", "staging"} {
		memory.PutGroup(domain.Group{ID: env, Name: env, Path: env})
		memory.UpsertResource(domain.Resource{ID: "node-" + env, Name: env + "-node", Type: domain.ResourceNode})
		memory.PutMembership(domain.GroupMembership{ID: env + "-member", GroupID: env, ResourceID: "node-" + env})
		memory.UpsertAgent(domain.Agent{ID: "agent-" + env, NodeID: "node-" + env, Hostname: env + "-host", LastSeenAt: time.Now().UTC()})
	}
	engine := access.NewEngine()
	engine.PutRole(access.Role{ID: "scoped-reader", Name: "Scoped reader", Permissions: []access.Permission{{Resource: "resources", Action: "read"}}})
	engine.PutScope(access.Scope{ID: "production-only", Name: "Production", Paths: []string{"production"}})
	engine.PutBinding(access.Binding{ID: "scoped-binding", SubjectID: "scoped-user", RoleID: "scoped-reader", ScopeID: "production-only"})
	f := &exportFixture{t: t, memory: memory}
	f.server = NewWithAccess(memory, engine, "test-token", "")
	f.handler = f.server.Handler()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/agents/coverage", nil)
	request.Header.Set("X-KloudView-Subject", "scoped-user")
	request.Header.Set("X-KloudView-Scope", "production")
	got := httptest.NewRecorder()
	f.handler.ServeHTTP(got, request)
	if got.Code != http.StatusOK {
		t.Fatalf("coverage = %d %s", got.Code, got.Body.String())
	}
	var body struct{ Items []coverageRecord }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 1 || body.Items[0].AgentID != "agent-production" {
		t.Fatalf("scoped coverage = %+v, want only the production agent", body.Items)
	}
	if rows := f.table("/api/v1/agents/coverage?format=csv"); len(rows) != 2 {
		t.Fatalf("admin coverage = %v, want both agents", rows)
	}
}

func TestACSVCellCannotRunAsAFormula(t *testing.T) {
	f := newExportFixture(t)
	f.memory.PutAlert(domain.Alert{ID: "alert-x", Name: "=HYPERLINK(\"http://x\")", Severity: "warning", Status: "firing", ResourceID: "node-01"})
	rows := f.table("/api/v1/alerts/export?format=csv")
	if len(rows) != 1 || !strings.HasPrefix(rows[0]["alert"], "'=") {
		t.Fatalf("rows = %v", rows)
	}
}

func TestExportRefusesAMalformedPeriod(t *testing.T) {
	f := newExportFixture(t)
	for _, query := range []string{"format=xml", "tz=Mars/Base", "from=yesterday", "from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z"} {
		if got := f.call(http.MethodGet, "/api/v1/alerts/export?"+query, ""); got.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", query, got.Code)
		}
	}
}
