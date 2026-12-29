package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// siteFixture is a server holding three nodes an operator can put in sites.
type siteFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
}

func newSiteFixture(t *testing.T) *siteFixture {
	t.Helper()
	memory := store.NewMemory()
	for _, id := range []string{"node-a", "node-b", "node-c"} {
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: domain.ResourceNode, Health: domain.HealthHealthy})
	}
	server := New(memory, "test-token", "")
	return &siteFixture{t: t, memory: memory, server: server, handler: server.Handler()}
}

func (f *siteFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *siteFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as("admin", method, path, body)
}

// siteOf posts a site and returns the record the API answered with.
func (f *siteFixture) create(body string) siteBody {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/sites", body)
	if got.Code != http.StatusCreated {
		f.t.Fatalf("create site = %d %s", got.Code, got.Body.String())
	}
	var site siteBody
	if err := json.Unmarshal(got.Body.Bytes(), &site); err != nil {
		f.t.Fatal(err)
	}
	return site
}

func (f *siteFixture) sites() []siteBody {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/sites", "")
	var body struct{ Items []siteBody }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("list sites = %d %s", got.Code, got.Body.String())
	}
	return body.Items
}

// An operator writes down where nodes run, reads it back, renames it, and
// removes it.
func TestASiteIsCreatedListedEditedAndDeleted(t *testing.T) {
	f := newSiteFixture(t)
	site := f.create(`{"name":"Seoul IDC","role":"primary","description":"main room","tags":{"region":"kr"},"nodeIds":["node-a","node-b"]}`)
	if !strings.HasPrefix(site.ID, "site-") || site.Role != domain.SitePrimary || len(site.NodeIDs) != 2 {
		t.Fatalf("created site = %+v", site)
	}
	if site.CreatedAt.IsZero() || site.UpdatedAt.IsZero() {
		t.Fatalf("a created site has no timestamps: %+v", site)
	}

	listed := f.sites()
	if len(listed) != 1 || listed[0].Name != "Seoul IDC" || strings.Join(listed[0].NodeIDs, ",") != "node-a,node-b" {
		t.Fatalf("listed sites = %+v", listed)
	}

	got := f.call(http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul DR","role":"recovery","nodeIds":["node-b","node-c"]}`)
	if got.Code != http.StatusOK {
		t.Fatalf("update = %d %s", got.Code, got.Body.String())
	}
	updated := f.sites()
	if len(updated) != 1 || updated[0].Name != "Seoul DR" || updated[0].Role != domain.SiteRecovery {
		t.Fatalf("after the edit: %+v", updated)
	}
	// node-a was dropped from the body, so it is in no site and free to join
	// another; node-c was added.
	if strings.Join(updated[0].NodeIDs, ",") != "node-b,node-c" {
		t.Fatalf("after the edit the nodes are %v", updated[0].NodeIDs)
	}

	if got := f.call(http.MethodDelete, "/api/v1/sites/"+site.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	if listed := f.sites(); len(listed) != 0 {
		t.Fatalf("after the delete: %+v", listed)
	}
	// The nodes it held are in no site, rather than in one nobody can open.
	if held := f.memory.NodeSites(); len(held) != 0 {
		t.Fatalf("a deleted site still holds %v", held)
	}
}

// An empty list reads as [] and not as null, so a console with no sites yet
// renders an empty list rather than failing on a missing array.
func TestNoSitesReadsAsAnEmptyList(t *testing.T) {
	f := newSiteFixture(t)
	if body := f.call(http.MethodGet, "/api/v1/sites", "").Body.String(); !strings.Contains(body, `"items":[]`) {
		t.Fatalf("an empty site list reads %s", body)
	}
}

// A node is in at most one site. Putting it in a second is refused and names
// the site that holds it, rather than quietly moving it out of a record the
// operator was not looking at.
func TestANodeIsInOneSiteAndMovingItIsRefused(t *testing.T) {
	f := newSiteFixture(t)
	first := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`)

	got := f.call(http.MethodPost, "/api/v1/sites", `{"name":"Busan","role":"recovery","nodeIds":["node-b","node-c"]}`)
	// The refusal names the site in words, not by id: the console shows this
	// message and nothing else, and has no second request to resolve an id.
	if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "node_in_other_site") || !strings.Contains(got.Body.String(), first.Name) {
		t.Fatalf("taking a node from another site = %d %s, want 409 naming %q", got.Code, got.Body.String(), first.Name)
	}
	if strings.Contains(got.Body.String(), first.ID) {
		t.Fatalf("the refusal shows a site id an operator cannot read: %s", got.Body.String())
	}
	// The first site still holds it, and the refused site was not created.
	if held := f.memory.NodeSites(); held["node-b"] != first.ID {
		t.Fatalf("node-b is now in %q, want %s", held["node-b"], first.ID)
	}
	if listed := f.sites(); len(listed) != 1 {
		t.Fatalf("the refused site was created anyway: %+v", listed)
	}
	// node-c was named by the refused request and joined nothing.
	if held := f.memory.NodeSites(); held["node-c"] != "" {
		t.Fatalf("node-c joined a site that was refused: %q", held["node-c"])
	}

	second := f.create(`{"name":"Busan","role":"recovery","nodeIds":["node-c"]}`)
	if got := f.call(http.MethodPut, "/api/v1/sites/"+second.ID, `{"name":"Busan","role":"recovery","nodeIds":["node-a","node-c"]}`); got.Code != http.StatusConflict {
		t.Fatalf("an edit taking another site's node = %d %s, want 409", got.Code, got.Body.String())
	}
	if held := f.memory.NodeSites(); held["node-a"] != first.ID {
		t.Fatalf("the refused edit moved node-a to %q", held["node-a"])
	}
	// Once the first site lets it go, the second may take it.
	if got := f.call(http.MethodPut, "/api/v1/sites/"+first.ID, `{"name":"Seoul","role":"primary","nodeIds":["node-b"]}`); got.Code != http.StatusOK {
		t.Fatalf("releasing node-a = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodPut, "/api/v1/sites/"+second.ID, `{"name":"Busan","role":"recovery","nodeIds":["node-a","node-c"]}`); got.Code != http.StatusOK {
		t.Fatalf("taking a released node = %d %s", got.Code, got.Body.String())
	}
}

// The role decides where a recovery would go, so only the three roles are
// taken and a site with none is refused rather than guessed at.
func TestASiteTakesOnlyAKnownRole(t *testing.T) {
	f := newSiteFixture(t)
	for _, role := range []string{"primary", "recovery"} {
		if got := f.call(http.MethodPost, "/api/v1/sites", `{"name":"Site `+role+`","role":"`+role+`"}`); got.Code != http.StatusCreated {
			t.Fatalf("%s = %d %s", role, got.Code, got.Body.String())
		}
	}
	for _, role := range []string{"", "backup", "PRIMARY"} {
		got := f.call(http.MethodPost, "/api/v1/sites", `{"name":"Site","role":"`+role+`"}`)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "invalid_role") {
			t.Fatalf("%s = %d %s, want 400 invalid_role", role, got.Code, got.Body.String())
		}
	}
	// A site a role was never written on reads as primary: it is where
	// services run, which claims nothing about taking over.
	f.memory.PutSite(domain.Site{ID: "site-old", Name: "Before roles"})
	for _, site := range f.sites() {
		if site.ID == "site-old" && site.Role != domain.SitePrimary {
			t.Fatalf("a site stored before roles reads %q", site.Role)
		}
	}
}

// A site names only nodes that exist: an id nobody has is a typo, not an
// assignment to make.
func TestASiteNamesOnlyNodesThatExist(t *testing.T) {
	f := newSiteFixture(t)
	got := f.call(http.MethodPost, "/api/v1/sites", `{"name":"Seoul","role":"primary","nodeIds":["node-a","node-zz"]}`)
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "node_not_found") {
		t.Fatalf("an unknown node = %d %s, want 400 node_not_found", got.Code, got.Body.String())
	}
	if held := f.memory.NodeSites(); len(held) != 0 {
		t.Fatalf("the refused request assigned %v", held)
	}
}

// The name rule is the one every named thing answers.
func TestASiteAnswersTheNameRule(t *testing.T) {
	f := newSiteFixture(t)
	for _, name := range []string{`""`, `"   "`, `"` + repeat("n", nameLimit+1) + `"`} {
		got := f.call(http.MethodPost, "/api/v1/sites", `{"name":`+name+`,"role":"primary"}`)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "fields_required") {
			t.Fatalf("name %s = %d %s, want 400 fields_required", name, got.Code, got.Body.String())
		}
	}
}

// A site is an operator record, so reading and changing one needs the grant
// for sites rather than the one for resources.
func TestASiteNeedsItsOwnGrant(t *testing.T) {
	f := newSiteFixture(t)
	if got := f.as("nobody", http.MethodGet, "/api/v1/sites", ""); got.Code != http.StatusForbidden {
		t.Fatalf("a subject with no binding = %d %s, want 403", got.Code, got.Body.String())
	}
	if got := f.as("", http.MethodGet, "/api/v1/sites", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("no subject = %d, want 401", got.Code)
	}
	// Everything on the fleet is not everything about where the fleet runs.
	f.server.access.PutRole(access.Role{ID: "role-fleet", Name: "Fleet", Permissions: []access.Permission{{Resource: "resources", Action: "*"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-fleet", SubjectID: "user-fleet", RoleID: "role-fleet", ScopeID: "scope-global"})
	if got := f.as("user-fleet", http.MethodGet, "/api/v1/sites", ""); got.Code != http.StatusForbidden {
		t.Fatalf("a subject holding resources:* = %d %s, want 403 on sites", got.Code, got.Body.String())
	}
	f.server.access.PutRole(access.Role{ID: "role-sites", Name: "Sites", Permissions: []access.Permission{{Resource: "sites", Action: "read"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-sites", SubjectID: "user-sites", RoleID: "role-sites", ScopeID: "scope-global"})
	if got := f.as("user-sites", http.MethodGet, "/api/v1/sites", ""); got.Code != http.StatusOK {
		t.Fatalf("a subject holding sites:read = %d %s", got.Code, got.Body.String())
	}
	if got := f.as("user-sites", http.MethodPost, "/api/v1/sites", `{"name":"Seoul","role":"primary"}`); got.Code != http.StatusForbidden {
		t.Fatalf("sites:read creating a site = %d %s, want 403", got.Code, got.Body.String())
	}
}

// A site that was never created cannot be edited or deleted.
func TestAnUnknownSiteIsNotFound(t *testing.T) {
	f := newSiteFixture(t)
	if got := f.call(http.MethodPut, "/api/v1/sites/site-nope", `{"name":"x","role":"primary"}`); got.Code != http.StatusNotFound {
		t.Fatalf("editing an unknown site = %d", got.Code)
	}
	if got := f.call(http.MethodDelete, "/api/v1/sites/site-nope", ""); got.Code != http.StatusNotFound {
		t.Fatalf("deleting an unknown site = %d", got.Code)
	}
}

// Sites ride the state document, so a restart does not lose where nodes run.
func TestSitesSurviveARestart(t *testing.T) {
	f := newSiteFixture(t)
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a"]}`)
	state, err := f.memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := restored.Site(site.ID); !ok || got.Name != "Seoul" || got.Role != domain.SitePrimary {
		t.Fatalf("after a restart the site is %+v (found %v)", got, ok)
	}
	if nodes := restored.SiteNodes(site.ID); len(nodes) != 1 || nodes[0] != "node-a" {
		t.Fatalf("after a restart the site holds %v", nodes)
	}
}

// scopedTo puts the fixture's nodes in two groups and binds two subjects:
// "kim" may read and write sites and the Seoul nodes alone, and "lee" may read
// every node but write only the Seoul ones. A site record itself is reached on
// the empty path, so a scope that can edit one lists "" beside its groups.
func (f *siteFixture) scopedTo() {
	f.t.Helper()
	f.memory.PutGroup(domain.Group{ID: "grp-seoul", Name: "seoul", Type: "site", Path: "seoul"})
	f.memory.PutGroup(domain.Group{ID: "grp-busan", Name: "busan", Type: "site", Path: "busan"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-a", GroupID: "grp-seoul", ResourceID: "node-a"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-c", GroupID: "grp-seoul", ResourceID: "node-c"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-b", GroupID: "grp-busan", ResourceID: "node-b"})
	f.server.access.PutScope(access.Scope{ID: "scope-seoul", Name: "seoul", Paths: []string{"", "seoul"}})
	f.server.access.PutScope(access.Scope{ID: "scope-any", Name: "any", Paths: []string{"*"}})
	f.server.access.PutRole(access.Role{ID: "role-sites-all", Name: "Sites", Permissions: []access.Permission{{Resource: "sites", Action: "*"}}})
	f.server.access.PutRole(access.Role{ID: "role-sites-read", Name: "Sites read", Permissions: []access.Permission{{Resource: "sites", Action: "read"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-kim", SubjectID: "kim", RoleID: "role-sites-all", ScopeID: "scope-seoul"})
	f.server.access.PutBinding(access.Binding{ID: "b-lee-write", SubjectID: "lee", RoleID: "role-sites-all", ScopeID: "scope-seoul"})
	f.server.access.PutBinding(access.Binding{ID: "b-lee-read", SubjectID: "lee", RoleID: "role-sites-read", ScopeID: "scope-any"})
}

func (f *siteFixture) siteAs(subject, id string) siteBody {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, "/api/v1/sites", "")
	var body struct{ Items []siteBody }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("list sites as %s = %d %s", subject, got.Code, got.Body.String())
	}
	for _, site := range body.Items {
		if site.ID == id {
			return site
		}
	}
	f.t.Fatalf("%s cannot see site %s: %s", subject, id, got.Body.String())
	return siteBody{}
}

// A site's node list is a statement about those nodes, so a reader scoped to
// part of the fleet is told the nodes they may see and how many more the site
// holds, rather than being handed ids they have no access to.
func TestASiteReadNamesOnlyTheNodesTheReaderMaySee(t *testing.T) {
	f := newSiteFixture(t)
	f.scopedTo()
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`)

	seen := f.siteAs("kim", site.ID)
	if strings.Join(seen.NodeIDs, ",") != "node-a" {
		t.Fatalf("kim sees nodes %v, want node-a alone", seen.NodeIDs)
	}
	if seen.HiddenNodes != 1 {
		t.Fatalf("kim is told of %d hidden nodes, want 1: an empty remainder reads as the whole list", seen.HiddenNodes)
	}
	// Whoever may see the whole fleet still does, with nothing hidden.
	whole := f.siteAs("admin", site.ID)
	if strings.Join(whole.NodeIDs, ",") != "node-a,node-b" || whole.HiddenNodes != 0 {
		t.Fatalf("admin sees %v with %d hidden", whole.NodeIDs, whole.HiddenNodes)
	}
}

// The console cannot name a node its reader may not see, so a PUT built from
// what they were shown leaves those nodes where they are. The alternative,
// releasing them, changes a record the operator never saw.
func TestAnEditKeepsTheNodesItsAuthorCannotSee(t *testing.T) {
	f := newSiteFixture(t)
	f.scopedTo()
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`)

	got := f.as("kim", http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul DC","role":"primary","nodeIds":["node-a"]}`)
	if got.Code != http.StatusOK {
		t.Fatalf("kim editing the site = %d %s", got.Code, got.Body.String())
	}
	if held := f.memory.NodeSites(); held["node-b"] != site.ID {
		t.Fatalf("node-b was released by an operator who cannot see it: it is now in %q", held["node-b"])
	}
	// The answer says so rather than reading as "this site holds one node".
	var answered siteBody
	if err := json.Unmarshal(got.Body.Bytes(), &answered); err != nil {
		t.Fatal(err)
	}
	if strings.Join(answered.NodeIDs, ",") != "node-a" || answered.HiddenNodes != 1 {
		t.Fatalf("the edit answered %v with %d hidden", answered.NodeIDs, answered.HiddenNodes)
	}
	// A node they can see is theirs to add and to release.
	if got := f.as("kim", http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul DC","role":"primary","nodeIds":["node-c"]}`); got.Code != http.StatusOK {
		t.Fatalf("kim moving their own nodes = %d %s", got.Code, got.Body.String())
	}
	held := f.memory.NodeSites()
	if held["node-a"] != "" || held["node-c"] != site.ID || held["node-b"] != site.ID {
		t.Fatalf("after the edit the assignment is %v", held)
	}
}

// Leaving a node out of the list is how it is released, so it needs the same
// grant as putting it in. A node the caller can see and may not act on is
// refused by name rather than quietly dropped.
func TestReleasingANodeNeedsTheGrantForThatNode(t *testing.T) {
	f := newSiteFixture(t)
	f.scopedTo()
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`)

	got := f.as("lee", http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul","role":"primary","nodeIds":["node-a"]}`)
	if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "node-b") {
		t.Fatalf("lee dropping a node they may not act on = %d %s, want 403 naming node-b", got.Code, got.Body.String())
	}
	if held := f.memory.NodeSites(); held["node-b"] != site.ID {
		t.Fatalf("the refused edit released node-b: it is in %q", held["node-b"])
	}
	// The same edit that changes nothing about node-b is allowed.
	if got := f.as("lee", http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul DC","role":"primary","nodeIds":["node-a","node-b"]}`); got.Code != http.StatusOK {
		t.Fatalf("lee editing the site without moving node-b = %d %s", got.Code, got.Body.String())
	}
	// And adding a node outside their scope is refused as it always was.
	if got := f.as("kim", http.MethodPut, "/api/v1/sites/"+site.ID, `{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b","node-c"]}`); got.Code != http.StatusForbidden {
		t.Fatalf("kim adding a node outside their scope = %d %s, want 403", got.Code, got.Body.String())
	}
}

// Deleting a site releases every node it holds, which is a change to each of
// them. It therefore needs the grant for each, exactly as taking one out by
// hand does.
func TestDeletingASiteNeedsTheGrantForEveryNodeItReleases(t *testing.T) {
	f := newSiteFixture(t)
	f.scopedTo()
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`)

	got := f.as("kim", http.MethodDelete, "/api/v1/sites/"+site.ID, "")
	if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "node-b") {
		t.Fatalf("deleting a site holding a node outside scope = %d %s, want 403 naming node-b", got.Code, got.Body.String())
	}
	if _, ok := f.memory.Site(site.ID); !ok {
		t.Fatal("the refused delete removed the site anyway")
	}
	if held := f.memory.NodeSites(); held["node-a"] != site.ID || held["node-b"] != site.ID {
		t.Fatalf("the refused delete released nodes: %v", held)
	}
	// A site holding only their own nodes is theirs to delete.
	own := f.create(`{"name":"Seoul two","role":"recovery","nodeIds":["node-c"]}`)
	if got := f.as("kim", http.MethodDelete, "/api/v1/sites/"+own.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("kim deleting a site of their own nodes = %d %s", got.Code, got.Body.String())
	}
}

// The check and the write are one step, because the check is about the
// assignment as it was read: a node released by this write was authorized as
// the site held it a moment ago, and a concurrent write that moved it would
// make that check answer for a different node.
func TestASiteWriteIsRefusedWhenItsNodesMovedUnderIt(t *testing.T) {
	f := newSiteFixture(t)
	site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a"]}`)
	stored, _ := f.memory.Site(site.ID)

	// What the handler read a moment ago, against an assignment that has since
	// changed.
	_, _, err := f.memory.UpdateSite(stored, []string{"node-b"}, []string{"node-a", "node-zz"})
	if !errors.Is(err, store.ErrChanged) {
		t.Fatalf("an update against a stale assignment = %v, want ErrChanged", err)
	}
	if held := f.memory.NodeSites(); held["node-a"] != site.ID || held["node-b"] != "" {
		t.Fatalf("the refused update wrote anyway: %v", held)
	}
	// Deleting carries the same guarantee: it releases every node it checked.
	if err := f.memory.DeleteSite(site.ID, []string{}); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("a delete against a stale assignment = %v, want ErrChanged", err)
	}
	if _, ok := f.memory.Site(site.ID); !ok {
		t.Fatal("the refused delete removed the site")
	}
}

// An update that was in flight when the site was deleted must not write the
// record back: the site would return holding whatever that request named, and
// nobody asked for it. A delete that answered 204 is a site that is gone.
func TestAnUpdateRacingADeleteDoesNotBringTheSiteBack(t *testing.T) {
	f := newSiteFixture(t)
	for round := range 300 {
		site := f.create(`{"name":"Seoul","role":"primary","nodeIds":["node-a"]}`)
		body := `{"name":"Seoul","role":"primary","nodeIds":["node-a","node-b"]}`
		var wait sync.WaitGroup
		var deleted int
		wait.Add(2)
		go func() {
			defer wait.Done()
			f.call(http.MethodPut, "/api/v1/sites/"+site.ID, body)
		}()
		go func() {
			defer wait.Done()
			deleted = f.call(http.MethodDelete, "/api/v1/sites/"+site.ID, "").Code
		}()
		wait.Wait()
		if deleted != http.StatusNoContent {
			// The update landed first and the delete answered on the site as it
			// then was; either way the site is to be removed before the next round.
			f.call(http.MethodDelete, "/api/v1/sites/"+site.ID, "")
		} else if _, alive := f.memory.Site(site.ID); alive {
			t.Fatalf("round %d: the site came back after a delete answered 204", round)
		}
		for node, siteID := range f.memory.NodeSites() {
			if siteID == site.ID {
				t.Fatalf("round %d: %s is in site %s, which is gone", round, node, siteID)
			}
		}
	}
}
