package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// A tag that a scope selects on decides who may act on a resource. Someone who
// may edit the resource but not the scope must not be able to move it in or
// out: that would hand them, or take from others, what the scope grants.
func TestScopingTagsAreChangedOnlyByWhoMayScope(t *testing.T) {
	memory := store.NewMemory()
	memory.PutGroup(domain.Group{ID: "prod", Name: "prod", Type: "environment", Path: "prod"})
	memory.UpsertResource(domain.Resource{ID: "node-x", Name: "x", Type: domain.ResourceNode, Health: domain.HealthHealthy, Tags: map[string]string{"owner": "a"}})
	memory.PutMembership(domain.GroupMembership{ID: "m", GroupID: "prod", ResourceID: "node-x"})
	server := New(memory, "test-token", "")
	server.access.PutRole(access.Role{ID: "role-editor", Name: "Editor", Permissions: []access.Permission{{Resource: "resources", Action: "update"}, {Resource: "resources", Action: "create"}, {Resource: "resources", Action: "read"}}})
	server.access.PutRole(access.Role{ID: "role-runner", Name: "Runner", Permissions: []access.Permission{{Resource: "operations", Action: "create"}}})
	server.access.PutScope(access.Scope{ID: "scope-prod", Name: "prod", Paths: []string{"prod"}})
	server.access.PutScope(access.Scope{ID: "scope-dev-tag", Name: "dev by tag", Tags: map[string]string{"env": "dev"}})
	server.access.PutBinding(access.Binding{ID: "u-edit", SubjectID: "user-u", RoleID: "role-editor", ScopeID: "scope-prod"})
	server.access.PutBinding(access.Binding{ID: "u-run", SubjectID: "user-u", RoleID: "role-runner", ScopeID: "scope-dev-tag"})
	handler := server.Handler()

	put := func(subject, tags string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/api/v1/resources/node-x", strings.NewReader(`{"name":"x","type":"node","health":"healthy","tags":`+tags+`}`))
		request.Header.Set("X-KloudView-Subject", subject)
		request.Header.Set("X-KloudView-Scope", "prod")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	tags := func() map[string]string {
		resource, _ := memory.Resource("node-x")
		return resource.Tags
	}

	if recorder := put("user-u", `{"owner":"a","env":"dev"}`); recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "scoping_tag") {
		t.Fatalf("setting a scoping tag = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
	if tags()["env"] != "" {
		t.Fatalf("the refused change was applied: %v", tags())
	}
	if recorder := put("user-u", `{"owner":"b"}`); recorder.Code != http.StatusOK || tags()["owner"] != "b" {
		t.Fatalf("an ordinary tag = %d %s, want it changed", recorder.Code, recorder.Body.String())
	}
	// Whoever may edit the scope may also move resources into it.
	if recorder := put("admin", `{"owner":"b","env":"dev"}`); recorder.Code != http.StatusOK || tags()["env"] != "dev" {
		t.Fatalf("admin setting a scoping tag = %d %s", recorder.Code, recorder.Body.String())
	}
	// Taking a resource out is refused the same way, and keeping the tag as
	// it is while changing another is not a change to it.
	if recorder := put("user-u", `{"owner":"b"}`); recorder.Code != http.StatusForbidden {
		t.Fatalf("removing a scoping tag = %d, want 403", recorder.Code)
	}
	if recorder := put("user-u", `{"owner":"c","env":"dev"}`); recorder.Code != http.StatusOK {
		t.Fatalf("keeping a scoping tag while changing another = %d %s", recorder.Code, recorder.Body.String())
	}

	create := httptest.NewRequest(http.MethodPost, "/api/v1/resources", strings.NewReader(`{"name":"y","type":"node","health":"healthy","tags":{"env":"dev"}}`))
	create.Header.Set("X-KloudView-Subject", "user-u")
	create.Header.Set("X-KloudView-Scope", "prod")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, create)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "scoping_tag") {
		t.Fatalf("creating a resource inside a tag scope = %d %s, want 403", recorder.Code, recorder.Body.String())
	}

	// The bulk change follows the same rule, host by host.
	bulk := func(body string) map[string]any {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/resources/bulk", strings.NewReader(body))
		request.Header.Set("X-KloudView-Subject", "user-u")
		request.Header.Set("X-KloudView-Scope", "prod")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("bulk %s = %d %s", body, recorder.Code, recorder.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		return out
	}
	if out := bulk(`{"resourceIds":["node-x"],"removeTags":["env"]}`); len(out["failed"].([]any)) != 1 || tags()["env"] != "dev" {
		t.Fatalf("bulk removing a scoping tag = %v, tags %v", out, tags())
	}
	if out := bulk(`{"resourceIds":["node-x"],"setTags":{"owner":"d"}}`); len(out["updated"].([]any)) != 1 || tags()["owner"] != "d" {
		t.Fatalf("bulk setting an ordinary tag = %v, tags %v", out, tags())
	}
}

// A dynamic group passes its path to what matches its selector, so a tag
// change that moves a resource into or out of it is a membership change.
func TestDynamicGroupMembershipByTagNeedsTheGroup(t *testing.T) {
	memory := store.NewMemory()
	memory.PutGroup(domain.Group{ID: "prod", Name: "prod", Type: "environment", Path: "prod"})
	memory.PutGroup(domain.Group{ID: "dev", Name: "dev", Type: "environment", Path: "dev", Mode: "dynamic", Selector: map[string]string{"env": "dev"}})
	memory.UpsertResource(domain.Resource{ID: "node-x", Name: "x", Type: domain.ResourceNode, Health: domain.HealthHealthy, Tags: map[string]string{"owner": "a"}})
	memory.PutMembership(domain.GroupMembership{ID: "m", GroupID: "prod", ResourceID: "node-x"})
	server := New(memory, "test-token", "")
	server.access.PutRole(access.Role{ID: "role-editor", Name: "Editor", Permissions: []access.Permission{{Resource: "resources", Action: "*"}}})
	server.access.PutRole(access.Role{ID: "role-runner", Name: "Runner", Permissions: []access.Permission{{Resource: "operations", Action: "create"}}})
	server.access.PutRole(access.Role{ID: "role-grouper", Name: "Grouper", Permissions: []access.Permission{{Resource: "groups", Action: "update"}}})
	server.access.PutScope(access.Scope{ID: "scope-prod", Name: "prod", Paths: []string{"prod"}})
	server.access.PutScope(access.Scope{ID: "scope-dev", Name: "dev", Paths: []string{"dev"}})
	for _, subject := range []string{"user-u", "user-g"} {
		server.access.PutBinding(access.Binding{ID: subject + "-edit", SubjectID: subject, RoleID: "role-editor", ScopeID: "scope-prod"})
		server.access.PutBinding(access.Binding{ID: subject + "-run", SubjectID: subject, RoleID: "role-runner", ScopeID: "scope-dev"})
	}
	server.access.PutBinding(access.Binding{ID: "g-group", SubjectID: "user-g", RoleID: "role-grouper", ScopeID: "scope-dev"})
	handler := server.Handler()
	send := func(subject, method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("X-KloudView-Subject", subject)
		request.Header.Set("X-KloudView-Scope", "prod")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	tags := func() map[string]string {
		resource, _ := memory.Resource("node-x")
		return resource.Tags
	}
	put := func(subject, tags string) *httptest.ResponseRecorder {
		return send(subject, http.MethodPut, "/api/v1/resources/node-x", `{"name":"x","type":"node","health":"healthy","tags":`+tags+`}`)
	}

	if recorder := put("user-u", `{"owner":"a","env":"dev"}`); recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "dynamic group") {
		t.Fatalf("tagging into a dynamic group = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
	if recorder := send("user-u", http.MethodPost, "/api/v1/resources/bulk", `{"resourceIds":["node-x"],"setTags":{"env":"dev"}}`); !strings.Contains(recorder.Body.String(), `"updated":[]`) || tags()["env"] != "" {
		t.Fatalf("bulk tagging into a dynamic group = %s, tags %v", recorder.Body.String(), tags())
	}
	if recorder := send("user-u", http.MethodPost, "/api/v1/resources", `{"name":"y","type":"node","health":"healthy","tags":{"env":"dev"}}`); recorder.Code != http.StatusForbidden {
		t.Fatalf("creating inside a dynamic group = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
	// A key the selector also uses, changed without changing the match.
	if recorder := put("user-u", `{"owner":"b","env":"staging"}`); recorder.Code != http.StatusOK || tags()["env"] != "staging" {
		t.Fatalf("a change that keeps the resource out = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := put("user-g", `{"owner":"b","env":"dev"}`); recorder.Code != http.StatusOK || tags()["env"] != "dev" {
		t.Fatalf("groups:update on the group = %d %s, want it allowed", recorder.Code, recorder.Body.String())
	}
	// Once in, the match is unchanged by unrelated edits, and leaving is
	// refused like entering.
	if recorder := put("user-u", `{"owner":"c","env":"dev"}`); recorder.Code != http.StatusOK {
		t.Fatalf("an unrelated change inside the group = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := put("user-u", `{"owner":"c"}`); recorder.Code != http.StatusForbidden {
		t.Fatalf("tagging out of a dynamic group = %d, want 403", recorder.Code)
	}
}

// An agent describes its host; it does not decide who may act on it.
func TestAgentLabelsDoNotSetKeysThatDecideAccess(t *testing.T) {
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	server.access.PutScope(access.Scope{ID: "scope-dev-tag", Name: "dev by tag", Tags: map[string]string{"env": "dev"}})
	memory.PutGroup(domain.Group{ID: "rack", Name: "rack a", Type: "rack", Path: "rack-a", Mode: "dynamic", Selector: map[string]string{"rack": "a"}})
	handler := server.Handler()
	enroll := httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(`{"token":"test-token","hostname":"node-01","version":"0.1.0","labels":{"env":"dev","rack":"a","os":"linux"}}`))
	handler.ServeHTTP(httptest.NewRecorder(), enroll)
	resource, _ := memory.Resource("node-node-01")
	if resource.Tags["env"] != "" || resource.Tags["rack"] != "" || resource.Tags["os"] != "linux" {
		t.Fatalf("after enrolment tags = %v, want os alone", resource.Tags)
	}

	// An operator's value stays, whatever the agent reports.
	resource.Tags["env"] = "prod"
	memory.UpsertResource(resource)
	heartbeat := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-node-01/heartbeat", strings.NewReader(`{"nodeId":"node-node-01","hostname":"node-01","version":"0.1.0","protocolVersion":"1","labels":{"env":"dev","os":"debian"}}`))
	agentAuthorize(heartbeat)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, heartbeat)
	if recorder.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", recorder.Code, recorder.Body.String())
	}
	resource, _ = memory.Resource("node-node-01")
	if resource.Tags["env"] != "prod" || resource.Tags["os"] != "debian" {
		t.Fatalf("after heartbeat tags = %v, want env kept as prod and os updated", resource.Tags)
	}
	// Enrolling again does not clear it either.
	enroll = httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(`{"token":"test-token","hostname":"node-01","version":"0.1.0","labels":{"os":"debian"}}`))
	handler.ServeHTTP(httptest.NewRecorder(), enroll)
	if resource, _ = memory.Resource("node-node-01"); resource.Tags["env"] != "prod" {
		t.Fatalf("after re-enrolment tags = %v, want env kept", resource.Tags)
	}
}
