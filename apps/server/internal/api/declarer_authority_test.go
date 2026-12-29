package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Who may declare a disaster is the shortest list in this product and the one
// with the most behind it. Changing it is a grant of its own, nobody may put
// themselves on it, and whoever is on it has to still be on it, and still
// working here, on the day it matters.

// authorityFixture is the protection-group fixture with people to put on a
// list and roles that hold one grant each.
func authorityFixture(t *testing.T) *protectionFixture {
	t.Helper()
	f := newProtectionFixture(t)
	// The administrator this fixture's unnamed calls are made as. The rule
	// binds them like everybody else, so they have to be a real account for a
	// test to show it.
	f.memory.PutUser(domain.User{ID: "admin", Username: "admin", DisplayName: "Admin", Status: "active"})
	f.memory.PutUser(domain.User{ID: "kim", Username: "kim", DisplayName: "Kim", Status: "active"})
	f.memory.PutUser(domain.User{ID: "lee", Username: "lee", DisplayName: "Lee", Status: "active"})
	f.memory.PutUser(domain.User{ID: "park", Username: "park", DisplayName: "Park", Status: "active"})
	f.memory.PutTeam(domain.Team{ID: "team-dba", Name: "DBA", MemberIDs: []string{"kim"}})

	engine := f.server.access
	// Somebody who may edit a group in every other way.
	editor := engine.PutRole(access.Role{ID: "role-group-editor", Name: "Group editor", Permissions: []access.Permission{
		{Resource: "protection-groups", Action: "read"}, {Resource: "protection-groups", Action: "create"},
		{Resource: "protection-groups", Action: "update"}, {Resource: "resources", Action: "read"},
	}})
	engine.PutBinding(access.Binding{ID: "binding-group-editor", SubjectID: "lee", RoleID: editor.ID, ScopeID: "scope-global"})
	// And somebody who may also change who declares.
	authority := engine.PutRole(access.Role{ID: "role-authority", Name: "Declare authority", Permissions: []access.Permission{
		{Resource: "protection-groups", Action: "read"}, {Resource: "protection-groups", Action: "update"},
		{Resource: "protection-groups", Action: domain.DeclareAuthority}, {Resource: "resources", Action: "read"},
	}})
	engine.PutBinding(access.Binding{ID: "binding-authority", SubjectID: "park", RoleID: authority.ID, ScopeID: "scope-global"})
	return f
}

// groupWithDeclarers is the core group with a named list of declarers.
func groupWithDeclarers(f *protectionFixture, declarers string) string {
	return fmt.Sprintf(`{"name":"Core banking","primarySiteId":%q,"recoverySiteId":%q,"profileId":"finance","tier":"core",
		"rtoMinutes":120,"rpoMinutes":5,"coreBusinessFunction":true,
		"owner":{"kind":"team","id":"team-dba"},"declarers":[%s],
		"members":[{"nodeId":%[4]q,"service":"mysql.service","startOrder":1}],
		"sources":[{"kind":"pgbackrest","nodeId":%[4]q,"name":"main","paths":["/var/lib/mysql"],"retentionDays":28}]}`,
		f.seoul, f.busan, declarers, f.nodeA)
}

// Editing a group and changing who may declare for it are two grants. Somebody
// who may rewrite every other field of a group may not touch this one.
func TestChangingWhoMayDeclareIsASeparateGrantFromEditingTheGroup(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"}`))

	// lee may edit the group, and may not change its declarers. The name being
	// added is somebody else's, so what is refused is the change and not the
	// self-addition rule.
	edit := groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"lee"}`)
	got := f.as("lee", http.MethodPut, "/api/v1/protection-groups/"+group.ID, edit)
	if got.Code != http.StatusForbidden {
		t.Fatalf("a group editor changed the declarers: %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), domain.DeclareAuthority) {
		t.Fatalf("the refusal does not name the grant that is missing: %s", got.Body.String())
	}
	// The same editor may still change everything else about the group.
	same := strings.Replace(groupWithDeclarers(f, `{"kind":"user","id":"kim"}`), "deposits", "deposits", 1)
	same = strings.Replace(same, `"rtoMinutes":120`, `"rtoMinutes":90`, 1)
	if got := f.as("lee", http.MethodPut, "/api/v1/protection-groups/"+group.ID, same); got.Code != http.StatusOK {
		t.Fatalf("a group editor could not change the recovery time: %d %s", got.Code, got.Body.String())
	}
	// And park, who has the grant, may change the list.
	if got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID, edit); got.Code != http.StatusOK {
		t.Fatalf("the authority grant did not let park change the declarers: %d %s", got.Code, got.Body.String())
	}
}

// The rule that makes "add yourself and declare alone" impossible: there is no
// first step. Nobody puts themselves on the list, however many other grants
// they hold.
func TestNobodyMayPutThemselvesOnTheDeclarerList(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"}`))
	got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"park"}`))
	if got.Code != http.StatusForbidden {
		t.Fatalf("park added park: %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "yourself") {
		t.Fatalf("the refusal does not say why: %s", got.Body.String())
	}
	// An administrator is nobody's exception. The whole control is worth
	// nothing if the account everybody uses on the day can walk round it.
	if got := f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"admin"}`)); got.Code != http.StatusForbidden {
		t.Fatalf("the administrator added the administrator: %d %s", got.Code, got.Body.String())
	}
}

// A team is a way round the rule if nobody looks through it. Adding a team you
// are in is adding yourself.
func TestAddingATeamYouAreInIsAddingYourself(t *testing.T) {
	f := authorityFixture(t)
	f.memory.PutTeam(domain.Team{ID: "team-oncall", Name: "On call", MemberIDs: []string{"park", "lee"}})
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"}`))
	got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"team","id":"team-oncall"}`))
	if got.Code != http.StatusForbidden {
		t.Fatalf("park added a team park is in: %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "team-oncall") && !strings.Contains(got.Body.String(), "On call") {
		t.Fatalf("the refusal does not name the team: %s", got.Body.String())
	}
	// A team they are not in is somebody else's list and is allowed.
	f.memory.PutTeam(domain.Team{ID: "team-net", Name: "Network", MemberIDs: []string{"lee"}})
	if got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"team","id":"team-net"}`)); got.Code != http.StatusOK {
		t.Fatalf("park could not add a team park is not in: %d %s", got.Code, got.Body.String())
	}
}

// Taking yourself off the list is allowed. Somebody standing down from an
// on-call rota must not need a second person to let them.
func TestTakingYourselfOffTheListIsAllowed(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"park"}`))
	if got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"}`)); got.Code != http.StatusOK {
		t.Fatalf("park could not take park off the list: %d %s", got.Code, got.Body.String())
	}
}

// Who may declare, read back with each person's standing now. This is the
// question the next item asks at the moment somebody declares, and the answer
// has to be about this moment and not about the day the list was written.
func TestWhoMayDeclareIsReadBackWithEachPersonsStandingNow(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"lee"},{"kind":"team","id":"team-dba"}`))

	// Lee leaves.
	lee, _ := f.memory.User("lee")
	lee.Status = "disabled"
	f.memory.PutUser(lee)
	// And somebody who was on the list is deleted outright.
	if err := f.memory.DeleteUser("kim"); err != nil {
		t.Fatal(err)
	}

	got := f.call(http.MethodGet, "/api/v1/protection-groups/"+group.ID+"/declarers", "")
	if got.Code != http.StatusOK {
		t.Fatalf("declarers = %d %s", got.Code, got.Body.String())
	}
	var body declarerListBody
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatalf("%v in %s", err, got.Body.String())
	}
	if len(body.Declarers) != 3 {
		t.Fatalf("declarers = %+v", body.Declarers)
	}
	standing := map[string]declarerStanding{}
	for _, declarer := range body.Declarers {
		standing[declarer.ID] = declarer
	}
	if standing["kim"].MayDeclare || !strings.Contains(standing["kim"].Reason, "no longer") {
		t.Fatalf("a deleted user reads as %+v", standing["kim"])
	}
	if standing["lee"].MayDeclare || !strings.Contains(standing["lee"].Reason, "disabled") {
		t.Fatalf("a disabled user reads as %+v", standing["lee"])
	}
	// The team's one member is the deleted user, so the team can field nobody.
	if standing["team-dba"].MayDeclare {
		t.Fatalf("a team whose only member is gone reads as %+v", standing["team-dba"])
	}
}

// The check the next item calls at the moment of a declaration. A name on a
// list is not a person who may declare.
func TestWhetherSomebodyMayDeclareIsCheckedAtTheMoment(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"team","id":"team-dba"}`))
	stored, ok := f.memory.ProtectionGroup(group.ID)
	if !ok {
		t.Fatal("no group")
	}

	if allowed, reason := f.server.mayDeclare(stored, "kim"); !allowed {
		t.Fatalf("kim may not declare: %s", reason)
	}
	// kim is also in team-dba, so the team covers them too.
	if allowed, _ := f.server.mayDeclare(stored, "park"); allowed {
		t.Fatal("park, who is on no list, may declare")
	}
	kim, _ := f.memory.User("kim")
	kim.Status = "disabled"
	f.memory.PutUser(kim)
	allowed, reason := f.server.mayDeclare(stored, "kim")
	if allowed {
		t.Fatal("a disabled user may still declare")
	}
	if !strings.Contains(reason, "disabled") {
		t.Fatalf("reason = %q", reason)
	}
}

// Every change to the list is audited, field by field, because the list is
// what an examiner asks about first.
func TestEveryChangeToTheDeclarerListIsAudited(t *testing.T) {
	f := authorityFixture(t)
	group := f.create(groupWithDeclarers(f, `{"kind":"user","id":"kim"}`))
	if got := f.as("park", http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		groupWithDeclarers(f, `{"kind":"user","id":"kim"},{"kind":"user","id":"lee"}`)); got.Code != http.StatusOK {
		t.Fatalf("change = %d %s", got.Code, got.Body.String())
	}
	body := f.call(http.MethodGet, "/api/v1/audit-events?limit=200", "").Body.String()
	if !strings.Contains(body, domain.AuditDeclareAuthority) {
		t.Fatalf("no authority change in the audit log: %s", body)
	}
	if !strings.Contains(body, "declarers") || !strings.Contains(body, "lee") {
		t.Fatalf("the audit record does not say what changed: %s", body)
	}
}

// Creating a group with declarers already on it needs the grant too, or the
// list could be written on the way in and never changed again.
func TestCreatingAGroupWithDeclarersNeedsTheGrant(t *testing.T) {
	f := authorityFixture(t)
	got := f.as("lee", http.MethodPost, "/api/v1/protection-groups", groupWithDeclarers(f, `{"kind":"user","id":"kim"}`))
	if got.Code != http.StatusForbidden {
		t.Fatalf("a group editor created a group with declarers: %d %s", got.Code, got.Body.String())
	}
	// With no declarers it is an ordinary group, and an editor may create it.
	if got := f.as("lee", http.MethodPost, "/api/v1/protection-groups", groupWithDeclarers(f, "")); got.Code != http.StatusCreated {
		t.Fatalf("a group editor could not create a group with no declarers: %d %s", got.Code, got.Body.String())
	}
}

// Every grant this product needs can be given through the API. A permission
// the engine checks for and a role cannot hold is a control nobody can turn
// on, which is worse than no control at all: the screens read as though
// somebody is restricted when nothing is.
func TestTheDisasterDayGrantsCanBeGivenThroughTheAPI(t *testing.T) {
	f := authorityFixture(t)
	for _, permission := range []string{
		`{"resource":"power-fencing","action":"read"}`,
		`{"resource":"power-fencing","action":"fence"}`,
		`{"resource":"power-fencing","action":"power-on"}`,
		`{"resource":"power-fencing","action":"attest"}`,
		`{"resource":"protection-groups","action":"declare-authority"}`,
		`{"resource":"protection-groups","action":"switch-traffic"}`,
	} {
		body := fmt.Sprintf(`{"name":"Role %d","permissions":[%s]}`, time.Now().UnixNano(), permission)
		got := f.call(http.MethodPost, "/api/v1/roles", body)
		if got.Code != http.StatusCreated {
			t.Errorf("%s cannot be granted: %d %s", permission, got.Code, got.Body.String())
		}
	}
}
