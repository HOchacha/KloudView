package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// auditFixture enrols agent-node-01 and returns the handler the way main wires it.
func auditFixture(t *testing.T) (*store.Memory, http.Handler) {
	t.Helper()
	memory := store.NewMemory()
	return memory, auditFixtureOn(t, memory, memory)
}

// auditFixtureOn is auditFixture with the audit log kept in log.
func auditFixtureOn(t *testing.T, memory *store.Memory, log auditLog) http.Handler {
	t.Helper()
	handler := New(memory, "test-token", "").WithAuditLog(log).Handler()
	enroll := httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(`{"token":"test-token","hostname":"node-01","version":"0.1.0"}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, enroll)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("enroll status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	return handler
}

func serve(handler http.Handler, method, path, body string, credentials func(*http.Request)) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if credentials != nil {
		credentials(request)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func auditTargets(memory *store.Memory) []string {
	var targets []string
	for _, event := range memory.Audit() {
		targets = append(targets, event.Actor+" "+event.Action+" "+event.Target+" "+event.Result)
	}
	return targets
}

// What an agent reports every few seconds, each accepted.
func telemetryReports() []struct{ path, body string } {
	now := time.Now().UTC().Format(time.RFC3339)
	return []struct{ path, body string }{
		{"/api/v1/agents/agent-node-01/heartbeat", `{"nodeId":"node-node-01","hostname":"node-01","version":"0.1.0","protocolVersion":"1"}`},
		{"/api/v1/agents/agent-node-01/metrics", `{"resourceId":"node-node-01","cpu":10}`},
		{"/api/v1/agents/agent-node-01/inventory", `{"hostname":"node-01","processes":[{"pid":42,"name":"worker"}]}`},
		{"/api/v1/agents/agent-node-01/logs", `{"nodeId":"node-node-01","from":"` + now + `","to":"` + now + `","counters":{"info":1},"lines":[]}`},
	}
}

func TestAnAgentTelemetryFloodKeepsEveryPersonsEvent(t *testing.T) {
	memory, handler := auditFixture(t)
	if recorder := serve(handler, http.MethodPost, "/api/v1/groups", `{"name":"Rack-01","type":"rack"}`, authorize); recorder.Code != http.StatusCreated {
		t.Fatalf("person's POST status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	before := auditTargets(memory)
	reports := telemetryReports()
	for index := 0; index < 20000; index++ {
		report := reports[index%len(reports)]
		if recorder := serve(handler, http.MethodPost, report.path, report.body, agentAuthorize); recorder.Code >= 400 {
			t.Fatalf("report %d to %s refused: %d %s", index, report.path, recorder.Code, recorder.Body.String())
		}
	}
	after := auditTargets(memory)
	if strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("accepted telemetry changed the audit log:\nbefore %q\nafter  %q", before, after)
	}
	found := false
	for _, target := range after {
		found = found || target == "admin POST /api/v1/groups succeeded"
	}
	if !found {
		t.Fatalf("the person's POST is not in the audit log: %q", after)
	}
}

func TestARefusedAgentCredentialIsAuditedOnEveryTelemetryRoute(t *testing.T) {
	memory, handler := auditFixture(t)
	wrong := func(request *http.Request) { request.Header.Set("Authorization", "Bearer not-the-credential") }
	for _, report := range telemetryReports() {
		if recorder := serve(handler, http.MethodPost, report.path, report.body, wrong); recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s with a wrong credential: status %d", report.path, recorder.Code)
		}
	}
	targets := auditTargets(memory)
	for _, report := range telemetryReports() {
		want := "anonymous POST " + report.path + " failed"
		found := false
		for _, target := range targets {
			found = found || target == want
		}
		if !found {
			t.Errorf("missing %q in %q", want, targets)
		}
	}
}

func TestAnAcceptedAgentWhoseReportFailsIsAudited(t *testing.T) {
	memory, handler := auditFixture(t)
	if recorder := serve(handler, http.MethodPost, "/api/v1/agents/agent-node-01/metrics", `{"unknownField":true}`, agentAuthorize); recorder.Code < 400 {
		t.Fatalf("malformed report accepted: %d", recorder.Code)
	}
	events := memory.Audit()
	if len(events) == 0 || events[0].Actor != domain.AuditActorAgent || events[0].Result != "failed" || events[0].Target != "/api/v1/agents/agent-node-01/metrics" {
		t.Fatalf("audit = %q", auditTargets(memory))
	}
}

// An empty poll is not an event; a poll that hands out work and the report
// that completes it are.
func TestAgentPollsAreAuditedOnlyWhenTheyCarryWork(t *testing.T) {
	memory, handler := auditFixture(t)
	enrolled := len(memory.Audit())
	if recorder := serve(handler, http.MethodPost, "/api/v1/agents/agent-node-01/operations/claim", "", agentAuthorize); recorder.Code != http.StatusNoContent {
		t.Fatalf("empty claim status = %d", recorder.Code)
	}
	if recorder := serve(handler, http.MethodPost, "/api/v1/agents/agent-node-01/terminal/claim", "", agentAuthorize); recorder.Code != http.StatusNoContent {
		t.Fatalf("empty terminal claim status = %d", recorder.Code)
	}
	if targets := auditTargets(memory); len(targets) != enrolled {
		t.Fatalf("empty polls were recorded: %q", targets)
	}
	created := serve(handler, http.MethodPost, "/api/v1/operations", `{"type":"inventory.refresh","targetIds":["node-node-01"],"reason":"Inventory reconciliation"}`, authorize)
	var operation struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &operation); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	if recorder := serve(handler, http.MethodPost, "/api/v1/agents/agent-node-01/operations/claim", "", agentAuthorize); recorder.Code != http.StatusOK {
		t.Fatalf("claim status = %d", recorder.Code)
	}
	if recorder := serve(handler, http.MethodPut, "/api/v1/agents/agent-node-01/operations/"+operation.ID, `{"status":"succeeded","result":"ok"}`, agentAuthorize); recorder.Code != http.StatusOK {
		t.Fatalf("complete status = %d", recorder.Code)
	}
	got := strings.Join(auditTargets(memory), "\n")
	for _, want := range []string{
		"admin POST /api/v1/operations succeeded",
		"agent POST /api/v1/agents/agent-node-01/operations/claim succeeded",
		"agent PUT /api/v1/agents/agent-node-01/operations/" + operation.ID + " succeeded",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// An unauthenticated request is anonymous, not the fleet.
func TestAnUnauthenticatedRequestIsNotCalledAnAgent(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertAgent(domain.Agent{ID: "agent-1", Hostname: "node-1", NodeID: "node-1"})
	handler := NewWithAccess(memory, access.NewEngine(), "test-token", "").Handler()

	// A sign-in attempt from nobody.
	serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"nobody","password":"wrong-password"}`, nil)
	// An agent path without a credential.
	serve(handler, http.MethodPost, "/api/v1/agents/agent-1/terminal/claim", "", nil)

	events := memory.Audit()
	if len(events) != 2 {
		t.Fatalf("audit = %q, want both attempts", auditTargets(memory))
	}
	for _, event := range events {
		if event.Actor != domain.AuditActorAnonymous {
			t.Errorf("%s %s recorded as %q, want anonymous", event.Action, event.Target, event.Actor)
		}
	}
}

func TestAuditEventsFilterByActorAndAction(t *testing.T) {
	memory := store.NewMemory()
	now := time.Now().UTC()
	for _, event := range []domain.AuditEvent{
		{ID: "person-post", Actor: "operator", Action: http.MethodPost},
		{ID: "person-delete", Actor: "admin", Action: http.MethodDelete},
		{ID: "agent-claim", Actor: domain.AuditActorAgent, Action: http.MethodPost},
		{ID: "anonymous-login", Actor: domain.AuditActorAnonymous, Action: http.MethodPost},
	} {
		now = now.Add(-time.Second)
		event.Timestamp = now
		memory.AddAudit(event)
	}
	handler := New(memory, "test-token", "").Handler()
	for query, want := range map[string]string{
		"":                           "person-post,person-delete,agent-claim,anonymous-login",
		"?actor=people":              "person-post,person-delete",
		"?actor=agent":               "agent-claim",
		"?actor=anonymous":           "anonymous-login",
		"?actor=admin":               "person-delete",
		"?action=DELETE":             "person-delete",
		"?actor=people&action=post":  "person-post",
		"?actor=agent&action=DELETE": "",
	} {
		recorder := serve(handler, http.MethodGet, "/api/v1/audit-events"+query, "", authorize)
		var result struct {
			Items []domain.AuditEvent `json:"items"`
			Total int                 `json:"total"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range result.Items {
			ids = append(ids, item.ID)
		}
		if got := strings.Join(ids, ","); got != want || result.Total != len(ids) {
			t.Errorf("%q: got %q (total %d), want %q", query, got, result.Total, want)
		}
	}
}

// A person named like the machine would have their actions filed as its.
func TestTheMachineActorNamesAreReservedUsernames(t *testing.T) {
	_, handler := auditFixture(t)
	for _, name := range []string{domain.AuditActorAgent, domain.AuditActorAnonymous} {
		recorder := serve(handler, http.MethodPost, "/api/v1/users", `{"username":"`+name+`","password":"long-enough-password"}`, authorize)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("creating user %q: status %d, body %s", name, recorder.Code, recorder.Body.String())
		}
	}
}

// The console asks access/evaluate-batch about every action it can show, on
// every render. More of those than people's cap holds must not push out what a
// person did, and none of them is an event.
func TestConsoleAccessQuestionsKeepEveryPersonsEvent(t *testing.T) {
	backends := map[string]func(t *testing.T) (auditLog, func() []string){
		"memory": func(*testing.T) (auditLog, func() []string) {
			memory := store.NewMemory()
			return memory, func() []string { return auditTargets(memory) }
		},
		"postgres": func(t *testing.T) (auditLog, func() []string) {
			table := openAuditTable(t)
			return table, func() []string {
				page, err := table.AuditPage(context.Background(), store.AuditQuery{Limit: 1000, Visible: func(store.AuditKey) bool { return true }})
				if err != nil {
					t.Fatal(err)
				}
				targets := []string{fmt.Sprintf("total %d", page.Total)}
				for _, event := range page.Items {
					targets = append(targets, event.Actor+" "+event.Action+" "+event.Target+" "+event.Result)
				}
				return targets
			}
		},
	}
	for name, open := range backends {
		t.Run(name, func(t *testing.T) {
			log, targets := open(t)
			handler := auditFixtureOn(t, store.NewMemory(), log)
			if recorder := serve(handler, http.MethodPost, "/api/v1/groups", `{"name":"Rack-01","type":"rack"}`, authorize); recorder.Code != http.StatusCreated {
				t.Fatalf("person's POST status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			before := targets()
			if len(before) < 2 {
				t.Fatalf("the person's POST was not recorded: %q", before)
			}
			for index := 0; index < store.DefaultAuditRetention.MaxPeople+1000; index++ {
				path, question := "/api/v1/access/evaluate-batch", `{"requests":[{"resource":"resources","action":"read"},{"resource":"roles","action":"update"}]}`
				if index%2 == 1 {
					path, question = "/api/v1/access/evaluate", `{"resource":"resources","action":"read"}`
				}
				if recorder := serve(handler, http.MethodPost, path, question, authorize); recorder.Code != http.StatusOK {
					t.Fatalf("question %d to %s: %d %s", index, path, recorder.Code, recorder.Body.String())
				}
			}
			after := targets()
			if strings.Join(after, "\n") != strings.Join(before, "\n") {
				t.Fatalf("the questions changed the audit log: before %q, after (newest) %q", before, after[:min(len(after), 4)])
			}
		})
	}
}

// A refused question is still recorded: who asked without a session is an event.
func TestARefusedAccessQuestionIsAudited(t *testing.T) {
	memory, handler := auditFixture(t)
	if recorder := serve(handler, http.MethodPost, "/api/v1/access/evaluate-batch", `{"requests":[]}`, nil); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated question: status %d", recorder.Code)
	}
	if targets := auditTargets(memory); len(targets) == 0 || targets[0] != "anonymous POST /api/v1/access/evaluate-batch failed" {
		t.Fatalf("audit = %q", targets)
	}
}
