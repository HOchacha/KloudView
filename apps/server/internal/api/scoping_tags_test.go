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
