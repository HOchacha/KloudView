package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// protectionFixture is a server with two sites, two nodes whose agents report
// services, a team and a user to own a group, and an operator who may do
// everything.
type protectionFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	nodeA   string
	nodeB   string
	agentA  enrollResponse
	agentB  enrollResponse
	seoul   string
	busan   string
}

func newProtectionFixture(t *testing.T) *protectionFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	f := &protectionFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.agentA = f.enrol("node-01")
	f.agentB = f.enrol("node-02")
	f.nodeA, f.nodeB = f.agentA.Agent.NodeID, f.agentB.Agent.NodeID
	f.report(f.agentA, "node-01", mysqlRow, sshRow)
	f.report(f.agentB, "node-02", redisRow)
	memory.PutUser(domain.User{ID: "kim", Username: "kim", DisplayName: "Kim"})
	memory.PutUser(domain.User{ID: "lee", Username: "lee", DisplayName: "Lee"})
	memory.PutTeam(domain.Team{ID: "team-dba", Name: "DBA", MemberIDs: []string{"kim"}})
	f.seoul = f.site(`{"name":"Seoul IDC","role":"primary","nodeIds":["` + f.nodeA + `","` + f.nodeB + `"]}`)
	f.busan = f.site(`{"name":"Busan DR","role":"recovery"}`)
	return f
}

func (f *protectionFixture) enrol(hostname string) enrollResponse {
	f.t.Helper()
	body := `{"token":"test-token","hostname":"` + hostname + `","version":"0.1.0","protocolVersion":"1","capabilities":["inventory","services"]}`
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		f.t.Fatalf("enrol = %d %s", recorder.Code, recorder.Body.String())
	}
	var response enrollResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		f.t.Fatal(err)
	}
	return response
}

func (f *protectionFixture) report(agent enrollResponse, hostname string, rows ...string) {
	f.t.Helper()
	body := `{"hostname":"` + hostname + `","services":[` + strings.Join(rows, ",") + `]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
}

func (f *protectionFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *protectionFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as("admin", method, path, body)
}

func (f *protectionFixture) site(body string) string {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/sites", body)
	if got.Code != http.StatusCreated {
		f.t.Fatalf("create site = %d %s", got.Code, got.Body.String())
	}
	var site siteBody
	if err := json.Unmarshal(got.Body.Bytes(), &site); err != nil {
		f.t.Fatal(err)
	}
	return site.ID
}

// create posts a group and returns what the API answered, or fails.
func (f *protectionFixture) create(body string) protectionGroupBody {
	f.t.Helper()
	return f.createAs("admin", body)
}

func (f *protectionFixture) createAs(subject, body string) protectionGroupBody {
	f.t.Helper()
	got := f.as(subject, http.MethodPost, "/api/v1/protection-groups", body)
	if got.Code != http.StatusCreated {
		f.t.Fatalf("create group = %d %s", got.Code, got.Body.String())
	}
	return f.decode(got)
}

func (f *protectionFixture) decode(got *httptest.ResponseRecorder) protectionGroupBody {
	f.t.Helper()
	var group protectionGroupBody
	if err := json.Unmarshal(got.Body.Bytes(), &group); err != nil {
		f.t.Fatalf("%v in %s", err, got.Body.String())
	}
	return group
}

func (f *protectionFixture) groupsAs(subject string) []protectionGroupBody {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, "/api/v1/protection-groups", "")
	var body struct{ Items []protectionGroupBody }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("list groups as %s = %d %s", subject, got.Code, got.Body.String())
	}
	return body.Items
}

func (f *protectionFixture) groups() []protectionGroupBody { return f.groupsAs("admin") }

// coreGroup is a bank's core banking group as the console would post it.
func (f *protectionFixture) coreGroup() string {
	return fmt.Sprintf(`{"name":"Core banking","description":"deposits and transfers",
		"primarySiteId":%q,"recoverySiteId":%q,"profileId":"finance","tier":"core",
		"rtoMinutes":120,"rpoMinutes":5,"coreBusinessFunction":true,
		"owner":{"kind":"team","id":"team-dba"},"declarers":[{"kind":"user","id":"kim"}],
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1},{"nodeId":%q,"service":"redis","startOrder":2}],
		"sources":[{"kind":"pgbackrest","nodeId":%[5]q,"name":"main","paths":["/var/lib/mysql"],"retentionDays":28},
		           {"kind":"restic","nodeId":%[4]q,"name":"nightly","paths":["/srv/redis"],"retentionDays":28}],
		"tags":{"region":"kr"}}`, f.seoul, f.busan, f.nodeA, f.nodeB, f.nodeA)
}

func findingNamed(group protectionGroupBody, code string) (domain.CriteriaFinding, bool) {
	for _, finding := range group.Findings {
		if finding.Code == code {
			return finding, true
		}
	}
	return domain.CriteriaFinding{}, false
}

func codesOf(group protectionGroupBody) string {
	codes := make([]string, 0, len(group.Findings))
	for _, finding := range group.Findings {
		codes = append(codes, finding.Code)
	}
	return strings.Join(codes, ",")
}

// An operator writes down what fails over together, reads it back, changes it,
// and removes it.
func TestAProtectionGroupIsCreatedListedEditedAndDeleted(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	if !strings.HasPrefix(group.ID, "pg-") || group.ProfileVersion != 1 || group.Tier != "core" {
		t.Fatalf("created group = %+v", group)
	}
	if len(group.Members) != 2 || group.Members[0].Service != "mysql.service" || group.Members[1].Service != "redis" {
		t.Fatalf("the group holds %+v, want mysql first and redis second", group.Members)
	}
	if len(group.Sources) != 2 || group.Sources[0].ID == "" || group.Sources[1].ID == "" {
		t.Fatalf("the sources are %+v, want two, each with an id of its own", group.Sources)
	}
	if len(group.Findings) != 0 {
		t.Fatalf("a group inside every limit was flagged %s", codesOf(group))
	}
	if group.CreatedAt.IsZero() || group.UpdatedAt.IsZero() {
		t.Fatalf("a created group has no timestamps: %+v", group)
	}

	listed := f.groups()
	if len(listed) != 1 || listed[0].Name != "Core banking" || len(listed[0].Members) != 2 {
		t.Fatalf("listed groups = %+v", listed)
	}

	edit := fmt.Sprintf(`{"name":"Core banking","primarySiteId":%q,"recoverySiteId":%q,"profileId":"finance","tier":"core",
		"rtoMinutes":60,"rpoMinutes":0,"coreBusinessFunction":true,"owner":{"kind":"user","id":"lee"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],
		"sources":[{"kind":"pgbackrest","nodeId":%q,"name":"main","paths":["/var/lib/mysql"],"retentionDays":28}]}`,
		f.seoul, f.busan, f.nodeA, f.nodeA)
	got := f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID, edit)
	if got.Code != http.StatusOK {
		t.Fatalf("update = %d %s", got.Code, got.Body.String())
	}
	updated := f.decode(got)
	// redis was dropped from the body, so it is in no group and free to join
	// another.
	if len(updated.Members) != 1 || updated.Members[0].Service != "mysql.service" {
		t.Fatalf("after the edit the group holds %+v", updated.Members)
	}
	if *updated.RPOMinutes != 0 || updated.Owner.ID != "lee" {
		t.Fatalf("after the edit: %+v", updated)
	}

	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/"+group.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	if listed := f.groups(); len(listed) != 0 {
		t.Fatalf("after the delete: %+v", listed)
	}
	if held := f.memory.ServiceProtectionGroups(); len(held) != 0 {
		t.Fatalf("a deleted group still holds %v", held)
	}
}

// An empty list reads as [] and not as null, so a console with no groups yet
// renders an empty list rather than failing on a missing array.
func TestNoProtectionGroupsReadsAsAnEmptyList(t *testing.T) {
	f := newProtectionFixture(t)
	if body := f.call(http.MethodGet, "/api/v1/protection-groups", "").Body.String(); !strings.Contains(body, `"items":[]`) {
		t.Fatalf("an empty list reads as %s", body)
	}
}

// The save goes through and the answer names the article the group does not
// meet. A bank writing down what it has today is how the gap becomes visible,
// and refusing the record would only keep it off the screen.
func TestALooserTargetIsSavedAndFlaggedWithItsArticle(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(strings.Replace(f.coreGroup(), `"rtoMinutes":120`, `"rtoMinutes":300`, 1))

	finding, ok := findingNamed(group, domain.FindingRTOOverLimit)
	if !ok {
		t.Fatalf("a 5-hour core function was flagged %s", codesOf(group))
	}
	if finding.Severity != domain.SeverityRequirement || finding.Source.Article != "제23조제9항" {
		t.Fatalf("the finding is %+v", finding)
	}
	if finding.LimitMinutes == nil || *finding.LimitMinutes != 180 {
		t.Fatalf("the finding's limit is %v", finding.LimitMinutes)
	}
	// It was saved: the record is there with the target as written.
	stored, ok := f.memory.ProtectionGroup(group.ID)
	if !ok || stored.RTOMinutes == nil || *stored.RTOMinutes != 300 {
		t.Fatalf("the group stored is %+v (found %v)", stored, ok)
	}
	// And a later read says the same thing, because nothing stored the verdict.
	if listed := f.groups(); len(listed) != 1 {
		t.Fatal("the group is not listed")
	} else if _, ok := findingNamed(listed[0], domain.FindingRTOOverLimit); !ok {
		t.Fatalf("the list flags %s", codesOf(listed[0]))
	}
}

// 제23조제9항 gives an insurance company 24 hours where it gives every other
// finance company three. The same target is a breach for one and compliant for
// the other.
func TestAnInsurerAndABankAreJudgedByTheirOwnTier(t *testing.T) {
	f := newProtectionFixture(t)
	bank := f.create(strings.Replace(f.coreGroup(), `"rtoMinutes":120`, `"rtoMinutes":480`, 1))
	if finding, ok := findingNamed(bank, domain.FindingRTOOverLimit); !ok || *finding.LimitMinutes != 180 {
		t.Fatalf("a bank's 8-hour core function is flagged %s", codesOf(bank))
	}
	insurer := f.call(http.MethodPut, "/api/v1/protection-groups/"+bank.ID,
		strings.NewReplacer(`"rtoMinutes":120`, `"rtoMinutes":480`, `"tier":"core"`, `"tier":"insurance-core"`).Replace(f.coreGroup()))
	if insurer.Code != http.StatusOK {
		t.Fatalf("moving it to the insurance tier = %d %s", insurer.Code, insurer.Body.String())
	}
	if group := f.decode(insurer); len(group.Findings) != 0 {
		t.Fatalf("an insurer's 8-hour core function is flagged %s", codesOf(group))
	}
}

// The regulation names no recovery point, so a group with none is asked for
// one and told the silence is the document's.
func TestAGroupWithNoRecoveryPointIsAskedForOne(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(strings.Replace(f.coreGroup(), `"rpoMinutes":5,`, ``, 1))
	finding, ok := findingNamed(group, domain.FindingRPORequired)
	if !ok {
		t.Fatalf("a group with no recovery point is flagged %s", codesOf(group))
	}
	if finding.Severity != domain.SeveritySuggestion || finding.Source.Article != "" {
		t.Fatalf("the finding is %+v, want a suggestion citing no article", finding)
	}
	// Zero is an answer and not a missing one, which is the whole reason the
	// field is sent as a number rather than left out.
	zero := fmt.Sprintf(`{"name":"Payments","primarySiteId":%q,"recoverySiteId":%q,"profileId":"finance","tier":"core",
		"rtoMinutes":120,"rpoMinutes":0,"coreBusinessFunction":true,"owner":{"kind":"team","id":"team-dba"},
		"members":[{"nodeId":%q,"service":"ssh.service","startOrder":1}],
		"sources":[{"kind":"restic","nodeId":%q,"name":"nightly","paths":["/srv"],"retentionDays":28}]}`,
		f.seoul, f.busan, f.nodeA, f.nodeA)
	if group := f.create(zero); len(group.Findings) != 0 {
		t.Fatalf("continuous replication was read as no answer: %s", codesOf(group))
	}
}

// A service is in one group. A second group naming it is refused, the refusal
// names the group that holds it, and nothing is written.
func TestAServiceIsInOneGroupAndTheRefusalNamesTheOther(t *testing.T) {
	f := newProtectionFixture(t)
	f.create(f.coreGroup())
	second := strings.NewReplacer(`"Core banking"`, `"Internet banking"`, `"tier":"core"`, `"tier":"other"`,
		`"coreBusinessFunction":true`, `"coreBusinessFunction":false`).Replace(f.coreGroup())
	got := f.call(http.MethodPost, "/api/v1/protection-groups", second)
	if got.Code != http.StatusConflict {
		t.Fatalf("a second group naming the same service = %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "service_in_other_group") || !strings.Contains(got.Body.String(), "Core banking") {
		t.Fatalf("the refusal reads %s", got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "mysql.service") || !strings.Contains(got.Body.String(), "node-01") {
		t.Fatalf("the refusal does not name the service and node an operator would recognise: %s", got.Body.String())
	}
	// Nothing was written: no half-made group is left behind.
	if listed := f.groups(); len(listed) != 1 {
		t.Fatalf("after the refusal there are %d groups", len(listed))
	}
}

// Someone scoped to part of the fleet is shown the members they may see and
// told how many more the group holds, members and protection sources alike.
func (f *protectionFixture) scopedTo() {
	f.t.Helper()
	f.memory.PutGroup(domain.Group{ID: "grp-seoul", Name: "seoul", Type: "site", Path: "seoul"})
	f.memory.PutGroup(domain.Group{ID: "grp-busan", Name: "busan", Type: "site", Path: "busan"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-a", GroupID: "grp-seoul", ResourceID: f.nodeA})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-b", GroupID: "grp-busan", ResourceID: f.nodeB})
	f.server.access.PutScope(access.Scope{ID: "scope-seoul", Name: "seoul", Paths: []string{"", "seoul"}})
	f.server.access.PutScope(access.Scope{ID: "scope-any", Name: "any", Paths: []string{"*"}})
	f.server.access.PutRole(access.Role{ID: "role-pg", Name: "Protection", Permissions: []access.Permission{{Resource: "protection-groups", Action: "*"}}})
	f.server.access.PutRole(access.Role{ID: "role-pg-read", Name: "Protection read", Permissions: []access.Permission{{Resource: "protection-groups", Action: "read"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-kim", SubjectID: "kim", RoleID: "role-pg", ScopeID: "scope-seoul"})
	// lee reads the whole fleet and writes only Seoul: the case where naming a
	// node is allowed and moving its service is not.
	f.server.access.PutBinding(access.Binding{ID: "b-lee-write", SubjectID: "lee", RoleID: "role-pg", ScopeID: "scope-seoul"})
	f.server.access.PutBinding(access.Binding{ID: "b-lee-read", SubjectID: "lee", RoleID: "role-pg-read", ScopeID: "scope-any"})
}

func TestAGroupReadNamesOnlyTheMembersTheReaderMaySee(t *testing.T) {
	f := newProtectionFixture(t)
	f.scopedTo()
	group := f.create(f.coreGroup())

	seen := f.groupsAs("kim")
	if len(seen) != 1 {
		t.Fatalf("kim sees %d groups", len(seen))
	}
	if len(seen[0].Members) != 1 || seen[0].Members[0].Service != "mysql.service" {
		t.Fatalf("kim sees members %+v, want mysql alone", seen[0].Members)
	}
	if seen[0].HiddenMembers != 1 {
		t.Fatalf("kim is told of %d hidden members, want 1: an empty remainder reads as the whole list", seen[0].HiddenMembers)
	}
	// The sources name nodes too, so the same holds for them.
	if len(seen[0].Sources) != 1 || seen[0].Sources[0].Name != "main" || seen[0].HiddenSources != 1 {
		t.Fatalf("kim sees sources %+v with %d hidden", seen[0].Sources, seen[0].HiddenSources)
	}
	whole := f.groups()
	if len(whole[0].Members) != 2 || whole[0].HiddenMembers != 0 {
		t.Fatalf("admin sees %+v with %d hidden", whole[0].Members, whole[0].HiddenMembers)
	}
	if len(whole[0].Sources) != 2 || whole[0].HiddenSources != 0 {
		t.Fatalf("admin sees sources %+v with %d hidden", whole[0].Sources, whole[0].HiddenSources)
	}
	_ = group
}

// The console can only send back what it was shown, so a PUT built from a
// partial view leaves the rest where it is. Releasing it would change a record
// the operator never saw.
func TestAnEditKeepsTheMembersItsAuthorCannotSee(t *testing.T) {
	f := newProtectionFixture(t)
	f.scopedTo()
	group := f.create(f.coreGroup())

	edit := fmt.Sprintf(`{"name":"Core banking","primarySiteId":%q,"recoverySiteId":%q,"profileId":"finance","tier":"core",
		"rtoMinutes":120,"rpoMinutes":5,"coreBusinessFunction":true,"owner":{"kind":"team","id":"team-dba"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],
		"sources":[{"kind":"pgbackrest","nodeId":%q,"name":"main","paths":["/var/lib/mysql"],"retentionDays":28}],
		"tags":{"region":"kr"}}`, f.seoul, f.busan, f.nodeA, f.nodeA)
	got := f.as("kim", http.MethodPut, "/api/v1/protection-groups/"+group.ID, edit)
	if got.Code != http.StatusOK {
		t.Fatalf("kim editing the group = %d %s", got.Code, got.Body.String())
	}
	held := f.memory.ServiceProtectionGroups()
	if held[domain.ProtectionMemberKey(f.nodeB, "redis")] != group.ID {
		t.Fatalf("redis was released by an operator who cannot see its node: it is now in %q", held[domain.ProtectionMemberKey(f.nodeB, "redis")])
	}
	// A protection source on a node they cannot see is kept for the same
	// reason: the form they were shown could not name it.
	stored, _ := f.memory.ProtectionGroup(group.ID)
	if len(stored.Sources) != 2 {
		t.Fatalf("the edit dropped a source its author could not see: %+v", stored.Sources)
	}
	// The answer says so rather than reading as "this group holds one service".
	answered := f.decode(got)
	if len(answered.Members) != 1 || answered.HiddenMembers != 1 {
		t.Fatalf("the edit answered %+v with %d hidden", answered.Members, answered.HiddenMembers)
	}
	if len(answered.Sources) != 1 || answered.HiddenSources != 1 {
		t.Fatalf("the edit answered sources %+v with %d hidden", answered.Sources, answered.HiddenSources)
	}
}

// Putting a service in a group is a statement about the node that runs it, so
// a write that moves one needs the grant for that node, in or out.
func TestEveryMemberAWriteMovesNeedsItsNodesGrant(t *testing.T) {
	f := newProtectionFixture(t)
	f.scopedTo()
	// kim may write groups but reaches only the Seoul node.
	outside := fmt.Sprintf(`{"name":"Busan only","primarySiteId":%q,"profileId":"custom",
		"owner":{"kind":"user","id":"kim"},"members":[{"nodeId":%q,"service":"redis","startOrder":1}],"sources":[]}`, f.seoul, f.nodeB)
	got := f.as("kim", http.MethodPost, "/api/v1/protection-groups", outside)
	if got.Code != http.StatusForbidden {
		t.Fatalf("kim naming a node outside their scope = %d %s", got.Code, got.Body.String())
	}
	// A source on a node they cannot reach is refused for the same reason: it
	// would tell them a node is there.
	source := fmt.Sprintf(`{"name":"Seoul only","primarySiteId":%q,"profileId":"custom","owner":{"kind":"user","id":"kim"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],
		"sources":[{"kind":"restic","nodeId":%q,"name":"nightly","paths":["/srv"],"retentionDays":28}]}`, f.seoul, f.nodeA, f.nodeB)
	if got := f.as("kim", http.MethodPost, "/api/v1/protection-groups", source); got.Code != http.StatusForbidden {
		t.Fatalf("kim naming a node outside their scope as a source = %d %s", got.Code, got.Body.String())
	}
	// Someone who may read a node but not write it is refused when they move
	// its service, though naming it is fine: reading and changing are not the
	// same grant, and the check is about the change.
	seoulOnly := fmt.Sprintf(`{"name":"Seoul only","primarySiteId":%q,"profileId":"custom","owner":{"kind":"user","id":"lee"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],"sources":[]}`, f.seoul, f.nodeA)
	theirs := f.createAs("lee", seoulOnly)
	grew := fmt.Sprintf(`{"name":"Seoul only","primarySiteId":%q,"profileId":"custom","owner":{"kind":"user","id":"lee"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1},{"nodeId":%q,"service":"redis","startOrder":2}],"sources":[]}`,
		f.seoul, f.nodeA, f.nodeB)
	refused := f.as("lee", http.MethodPut, "/api/v1/protection-groups/"+theirs.ID, grew)
	if refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), f.nodeB) {
		t.Fatalf("lee adding a service on a node they may only read = %d %s", refused.Code, refused.Body.String())
	}
	if held := f.memory.ServiceProtectionGroups(); held[domain.ProtectionMemberKey(f.nodeB, "redis")] != "" {
		t.Fatalf("the refused write took redis anyway: %v", held)
	}
	// And taking one out is the same statement, so it is refused the same way.
	if _, ok := f.memory.AssignProtectionMembers(theirs.ID, []domain.ProtectionMember{
		{NodeID: f.nodeA, Service: "mysql.service", StartOrder: 1},
		{NodeID: f.nodeB, Service: "redis", StartOrder: 2},
	}); !ok {
		t.Fatal("seeding the group with a service outside lee's write scope")
	}
	shrunk := f.as("lee", http.MethodPut, "/api/v1/protection-groups/"+theirs.ID, seoulOnly)
	if shrunk.Code != http.StatusForbidden || !strings.Contains(shrunk.Body.String(), f.nodeB) {
		t.Fatalf("lee releasing a service on a node they may only read = %d %s", shrunk.Code, shrunk.Body.String())
	}
	if held := f.memory.ServiceProtectionGroups(); held[domain.ProtectionMemberKey(f.nodeB, "redis")] != theirs.ID {
		t.Fatalf("the refused write released redis anyway: %v", held)
	}
	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/"+theirs.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("clearing the group = %d %s", got.Code, got.Body.String())
	}

	// Their own node is theirs to put in a group and to take out again.
	own := fmt.Sprintf(`{"name":"Seoul only","primarySiteId":%q,"profileId":"custom","owner":{"kind":"user","id":"kim"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],"sources":[]}`, f.seoul, f.nodeA)
	group := f.createAs("kim", own)
	empty := fmt.Sprintf(`{"name":"Seoul only","primarySiteId":%q,"profileId":"custom","owner":{"kind":"user","id":"kim"},"members":[],"sources":[]}`, f.seoul)
	if got := f.as("kim", http.MethodPut, "/api/v1/protection-groups/"+group.ID, empty); got.Code != http.StatusOK {
		t.Fatalf("kim releasing their own node's service = %d %s", got.Code, got.Body.String())
	}
}

// Two people open the same group. The second save must not write over what the
// first one changed, whether or not it was a service that moved.
func TestASaveOverSomebodyElsesIsRefused(t *testing.T) {
	f := newProtectionFixture(t)
	opened := f.create(f.coreGroup())
	path := "/api/v1/protection-groups/" + opened.ID

	first := opened
	rto := 60
	first.RTOMinutes, first.Sources = &rto, first.Sources[:1]
	if got := f.call(http.MethodPut, path, plainJSON(first)); got.Code != http.StatusOK {
		t.Fatalf("the first save = %d %s", got.Code, got.Body.String())
	}
	second := opened
	second.Description = "written from a form opened before the first save"
	got := f.call(http.MethodPut, path, plainJSON(second))
	if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "protection_group_changed") {
		t.Fatalf("a save over a newer one = %d %s, want 409 protection_group_changed", got.Code, got.Body.String())
	}
	stored, _ := f.memory.ProtectionGroup(opened.ID)
	if *stored.RTOMinutes != 60 || len(stored.Sources) != 1 {
		t.Fatalf("the refused save undid the first: RTO %d, %d sources", *stored.RTOMinutes, len(stored.Sources))
	}
	// Reading the group again is all it takes.
	again := f.groups()[0]
	again.Description = second.Description
	if got := f.call(http.MethodPut, path, plainJSON(again)); got.Code != http.StatusOK {
		t.Fatalf("a save from the version now stored = %d %s", got.Code, got.Body.String())
	}
}

// The check and the write are one step, because the check is about the
// membership as it was read: a service this write releases was authorized as
// the group held it a moment ago, and a concurrent write that moved it would
// make that check answer for a different service.
func TestAGroupWriteIsRefusedWhenItsServicesMovedUnderIt(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	stored, _ := f.memory.ProtectionGroup(group.ID)
	held := f.memory.ProtectionMembers(group.ID)
	stale := append(held, domain.ProtectionMember{NodeID: f.nodeA, Service: "gone.service", StartOrder: 3})

	// What the handler read a moment ago, against a membership that has since
	// changed.
	_, _, err := f.memory.UpdateProtectionGroup(stored, stored.UpdatedAt, held[:1], stale)
	if !errors.Is(err, store.ErrChanged) {
		t.Fatalf("an update against a stale membership = %v, want ErrChanged", err)
	}
	if after := f.memory.ProtectionMembers(group.ID); len(after) != 2 {
		t.Fatalf("the refused update wrote anyway: %+v", after)
	}
	// Deleting carries the same guarantee: it releases every service it
	// checked.
	if err := f.memory.DeleteProtectionGroup(group.ID, stale); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("a delete against a stale membership = %v, want ErrChanged", err)
	}
	if _, ok := f.memory.ProtectionGroup(group.ID); !ok {
		t.Fatal("the refused delete removed the group")
	}
}

// And the answer a client branches on for each refusal. These codes are in
// docs/openapi.json, so a console can tell "read it again" from "somebody else
// holds this" without reading the sentence.
func TestARefusedGroupWriteAnswersWithTheCodeForWhatHappened(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	for _, want := range []struct {
		err      error
		conflict store.MemberConflict
		status   int
		code     string
	}{
		{store.ErrChanged, store.MemberConflict{}, http.StatusConflict, "protection_group_changed"},
		{store.ErrMemberConflict, store.MemberConflict{NodeID: f.nodeA, Service: "mysql.service", GroupID: group.ID}, http.StatusConflict, "service_in_other_group"},
		{&store.ProtectionUse{GroupID: group.ID, GroupName: "Core banking", Field: "primary site"}, store.MemberConflict{}, http.StatusConflict, "in_protection_group"},
		{store.ErrNotFound, store.MemberConflict{}, http.StatusNotFound, "not_found"},
	} {
		recorder := httptest.NewRecorder()
		f.server.writeProtectionWriteError(recorder, want.err, want.conflict)
		if recorder.Code != want.status || !strings.Contains(recorder.Body.String(), want.code) {
			t.Fatalf("%v answered %d %s, want %d %s", want.err, recorder.Code, recorder.Body.String(), want.status, want.code)
		}
	}
}

// A group records the version of the standard it was written with, so a later
// version cannot change what it committed to without anybody saying so.
func TestAGroupPinsItsProfileVersion(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	if group.ProfileVersion != 1 || !group.ProfileKnown || group.ProfileLatestVersion != 1 {
		t.Fatalf("the pinned version is %+v", group)
	}
	// An edit that says nothing about the version keeps it.
	got := f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID, strings.Replace(f.coreGroup(), `"Core banking"`, `"Core"`, 1))
	if updated := f.decode(got); updated.ProfileVersion != 1 {
		t.Fatalf("an edit moved the group to version %d", updated.ProfileVersion)
	}
	// A version this server does not define is refused rather than rounded to
	// one it does.
	ahead := strings.Replace(f.coreGroup(), `"profileId":"finance"`, `"profileId":"finance","profileVersion":9`, 1)
	if got := f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID, ahead); got.Code != http.StatusBadRequest {
		t.Fatalf("pinning an undefined version = %d %s", got.Code, got.Body.String())
	}
	// With a second version of the standard published, a group that already
	// exists stays on the version it was written with, and only a write that
	// names the new one moves it. This is the whole point of pinning, and the
	// only way to show it is to publish one.
	f.publishProfileVersion2()
	listed := f.groups()
	if listed[0].ProfileVersion != 1 || listed[0].ProfileLatestVersion != 2 {
		t.Fatalf("a published version moved an existing group: %+v", listed[0])
	}
	// Version 2 loosens the core limit to four hours, so the group's own
	// four-hour target is a breach on version 1 and not on version 2.
	loose := strings.Replace(f.coreGroup(), `"rtoMinutes":120`, `"rtoMinutes":240`, 1)
	if group := f.decode(f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID, loose)); group.ProfileVersion != 1 {
		t.Fatalf("an edit moved the group to version %d", group.ProfileVersion)
	} else if _, ok := findingNamed(group, domain.FindingRTOOverLimit); !ok {
		t.Fatalf("the group is judged against version 2 after an edit: %s", codesOf(group))
	}
	moved := f.decode(f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID,
		strings.Replace(loose, `"profileId":"finance"`, `"profileId":"finance","profileVersion":2`, 1)))
	if moved.ProfileVersion != 2 {
		t.Fatalf("a write naming version 2 left the group on %d", moved.ProfileVersion)
	}
	if len(moved.Findings) != 0 {
		t.Fatalf("the group is still judged against version 1 after being moved: %s", codesOf(moved))
	}

	// A group stored against a version that no longer exists is readable and
	// unjudged: reading it against the newest is what pinning prevents.
	stored, _ := f.memory.ProtectionGroup(group.ID)
	stored.ProfileVersion = 9
	f.memory.PutProtectionGroup(stored)
	listed = f.groups()
	if listed[0].ProfileKnown || len(listed[0].Findings) != 0 {
		t.Fatalf("a group on an unknown version is judged: %+v", listed[0])
	}
	if listed[0].ProfileLatestVersion != 2 {
		t.Fatalf("the console is not told which version is current: %+v", listed[0])
	}
}

// publishProfileVersion2 adds a second version of the finance profile for the
// rest of this test, with a looser core limit. The built-in table has one
// version of each profile today, so there is no other way to show that a group
// stays on the version it was written with.
func (f *protectionFixture) publishProfileVersion2() {
	f.t.Helper()
	published := domain.CriteriaProfiles
	f.t.Cleanup(func() { domain.CriteriaProfiles = published })
	first, _ := domain.LatestProfile(domain.ProfileFinance)
	second := first
	second.Version = 2
	second.Tiers = append([]domain.CriteriaTier{}, first.Tiers...)
	for i, tier := range second.Tiers {
		if tier.Name == "core" {
			limit := 4 * 60
			tier.RTO.Minutes, tier.RTO.MaxMinutes = &limit, &limit
			second.Tiers[i] = tier
		}
	}
	domain.CriteriaProfiles = append(append([]domain.CriteriaProfile{}, published...), second)
}

// A site a group runs in or recovers to is not deleted out from under it, and
// the refusal names the group to change first.
func TestASiteAGroupUsesIsNotDeleted(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	for _, site := range []string{f.seoul, f.busan} {
		got := f.call(http.MethodDelete, "/api/v1/sites/"+site, "")
		if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "in_protection_group") {
			t.Fatalf("deleting a site a group uses = %d %s", got.Code, got.Body.String())
		}
		if !strings.Contains(got.Body.String(), "Core banking") {
			t.Fatalf("the refusal does not name the group: %s", got.Body.String())
		}
	}
	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/"+group.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete group = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodDelete, "/api/v1/sites/"+f.busan, ""); got.Code != http.StatusNoContent {
		t.Fatalf("deleting the site once no group names it = %d %s", got.Code, got.Body.String())
	}
}

// Nor is a node a group would start, or whose report would carry a group's
// evidence. Removing its agent is how a node usually goes.
func TestANodeAGroupUsesIsNotRemoved(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	got := f.call(http.MethodDelete, "/api/v1/agents/"+f.agentA.Agent.ID, "")
	if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "in_protection_group") {
		t.Fatalf("removing a member node's agent = %d %s", got.Code, got.Body.String())
	}
	if _, ok := f.memory.Agent(f.agentA.Agent.ID); !ok {
		t.Fatal("the refused removal took the agent anyway")
	}
	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/"+group.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete group = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodDelete, "/api/v1/agents/"+f.agentA.Agent.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("removing the agent once no group names it = %d %s", got.Code, got.Body.String())
	}
}

// The first thing a customer has to see: what holds data and no group
// protects.
func TestTheServiceListSaysWhichGroupProtectsEachServiceAndWhichNoneDoes(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(fmt.Sprintf(`{"name":"Core banking","primarySiteId":%q,"profileId":"custom","owner":{"kind":"team","id":"team-dba"},
		"members":[{"nodeId":%q,"service":"mysql.service","startOrder":1}],"sources":[]}`, f.seoul, f.nodeA))

	got := f.call(http.MethodGet, "/api/v1/services?stateful=yes&group=none", "")
	var body fleetList
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		t.Fatalf("unprotected services = %d %s", got.Code, got.Body.String())
	}
	if len(body.Items) != 1 || body.Items[0].Name != "redis" {
		names := []string{}
		for _, item := range body.Items {
			names = append(names, item.Name)
		}
		t.Fatalf("the services holding data and in no group are %v, want redis alone", names)
	}
	if body.Items[0].GroupID != "" || body.Items[0].GroupName != "" {
		t.Fatalf("an unprotected service names a group: %+v", body.Items[0])
	}
	// And the row of a protected service names the group an operator would
	// recognise, not an id they would have to look up.
	all := f.call(http.MethodGet, "/api/v1/services?q=mysql", "")
	if err := json.Unmarshal(all.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 1 || body.Items[0].GroupName != "Core banking" || body.Items[0].GroupID != group.ID {
		t.Fatalf("the protected service reads %+v", body.Items)
	}
	// Filtering by the group itself is the other way round of the same question.
	byGroup := f.call(http.MethodGet, "/api/v1/services?group="+group.ID, "")
	if err := json.Unmarshal(byGroup.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 1 || body.Items[0].Name != "mysql.service" {
		t.Fatalf("the group's own services are %+v", body.Items)
	}
}

// Every change is in the audit log field by field, with what it was and what
// it became: a group is what the customer is examined on.
func TestEveryGroupChangeIsAudited(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	f.call(http.MethodPut, "/api/v1/protection-groups/"+group.ID, strings.Replace(f.coreGroup(), `"rtoMinutes":120`, `"rtoMinutes":300`, 1))
	f.call(http.MethodDelete, "/api/v1/protection-groups/"+group.ID, "")

	page, err := f.memory.AuditPage(context.Background(), store.AuditQuery{Limit: 100, Visible: func(store.AuditKey) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	changes := []domain.AuditEvent{}
	for _, event := range page.Items {
		if event.Action == domain.AuditProtectionGroup {
			changes = append(changes, event)
		}
	}
	if len(changes) != 3 {
		t.Fatalf("%d group changes were recorded, want 3", len(changes))
	}
	kinds := map[string]domain.AuditEvent{}
	for _, event := range changes {
		kinds[event.Metadata["change"]] = event
		if event.Metadata["group"] != "Core banking" || event.Metadata["groupId"] != group.ID {
			t.Fatalf("an event does not name the group: %+v", event.Metadata)
		}
		if event.Actor != "admin" || event.Target != "/api/v1/protection-groups/"+group.ID {
			t.Fatalf("an event reads %+v", event)
		}
	}
	created, updated := kinds["created"].Metadata["fields"], kinds["updated"].Metadata["fields"]
	if !strings.Contains(created, `"field":"members"`) || !strings.Contains(created, "mysql.service") {
		t.Fatalf("the creation does not record what it protects: %s", created)
	}
	// The one changed field, old value and new.
	if !strings.Contains(updated, `{"field":"rtoMinutes","from":120,"to":300}`) {
		t.Fatalf("the edit does not record the target that changed: %s", updated)
	}
	if deleted := kinds["deleted"].Metadata["fields"]; !strings.Contains(deleted, `"from":"Core banking"`) {
		t.Fatalf("the delete does not record what was removed: %s", deleted)
	}
}

// Everything on the fleet is not everything about how the fleet is protected.
func TestProtectionGroupsNeedTheirOwnGrants(t *testing.T) {
	f := newProtectionFixture(t)
	if got := f.as("", http.MethodGet, "/api/v1/protection-groups", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("no subject = %d, want 401", got.Code)
	}
	f.server.access.PutRole(access.Role{ID: "role-fleet", Name: "Fleet", Permissions: []access.Permission{{Resource: "resources", Action: "*"}, {Resource: "sites", Action: "*"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-fleet", SubjectID: "user-fleet", RoleID: "role-fleet", ScopeID: "scope-global"})
	for _, path := range []string{"/api/v1/protection-groups", "/api/v1/criteria-profiles", "/api/v1/criteria-profiles/finance"} {
		if got := f.as("user-fleet", http.MethodGet, path, ""); got.Code != http.StatusForbidden {
			t.Fatalf("a subject holding resources:* and sites:* reading %s = %d, want 403", path, got.Code)
		}
	}
	f.server.access.PutRole(access.Role{ID: "role-read", Name: "Read", Permissions: []access.Permission{{Resource: "protection-groups", Action: "read"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-read", SubjectID: "reader", RoleID: "role-read", ScopeID: "scope-global"})
	if got := f.as("reader", http.MethodGet, "/api/v1/protection-groups", ""); got.Code != http.StatusOK {
		t.Fatalf("a subject holding protection-groups:read = %d %s", got.Code, got.Body.String())
	}
	if got := f.as("reader", http.MethodPost, "/api/v1/protection-groups", f.coreGroup()); got.Code != http.StatusForbidden {
		t.Fatalf("protection-groups:read creating a group = %d, want 403", got.Code)
	}
}

// A group that was never created cannot be edited or deleted.
func TestAnUnknownProtectionGroupIsNotFound(t *testing.T) {
	f := newProtectionFixture(t)
	if got := f.call(http.MethodPut, "/api/v1/protection-groups/pg-nope", f.coreGroup()); got.Code != http.StatusNotFound {
		t.Fatalf("editing an unknown group = %d", got.Code)
	}
	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/pg-nope", ""); got.Code != http.StatusNotFound {
		t.Fatalf("deleting an unknown group = %d", got.Code)
	}
}

// What a group may not be saved with. Each of these is a shape the rest of the
// model cannot read, which is why it is refused where a loose target is not.
func TestAGroupIsRefusedForWhatNothingCanRead(t *testing.T) {
	f := newProtectionFixture(t)
	cases := map[string]string{
		"fields_required":       `{"primarySiteId":"%[1]s","profileId":"finance","tier":"core","owner":{"kind":"team","id":"team-dba"}}`,
		"site_not_found":        `{"name":"G","primarySiteId":"site-nope","profileId":"custom","owner":{"kind":"team","id":"team-dba"}}`,
		"invalid_recovery_site": `{"name":"G","primarySiteId":"%[1]s","recoverySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"}}`,
		"invalid_profile":       `{"name":"G","primarySiteId":"%[1]s","profileId":"nonesuch","owner":{"kind":"team","id":"team-dba"}}`,
		"invalid_tier":          `{"name":"G","primarySiteId":"%[1]s","profileId":"general","tier":"a9","owner":{"kind":"team","id":"team-dba"}}`,
		"invalid_owner":         `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"user","id":"nobody"}}`,
		"invalid_declarer":      `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"},"declarers":[{"kind":"team","id":"team-nope"}]}`,
		"invalid_target":        `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"},"rtoMinutes":-5}`,
		"node_not_found":        `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"},"members":[{"nodeId":"node-nope","service":"a.service","startOrder":1}]}`,
		"invalid_members":       `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"},"members":[{"nodeId":"%[2]s","service":"mysql.service","startOrder":0}]}`,
		"invalid_source":        `{"name":"G","primarySiteId":"%[1]s","profileId":"custom","owner":{"kind":"team","id":"team-dba"},"sources":[{"kind":"rsync","nodeId":"%[2]s","name":"x","paths":["/srv"]}]}`,
	}
	for code, body := range cases {
		got := f.call(http.MethodPost, "/api/v1/protection-groups", fmt.Sprintf(body, f.seoul, f.nodeA))
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), code) {
			t.Fatalf("want %s: %d %s", code, got.Code, got.Body.String())
		}
	}
	// A tier is required where the profile has them, and free where it does
	// not: a customer's own grades are theirs.
	if got := f.call(http.MethodPost, "/api/v1/protection-groups",
		fmt.Sprintf(`{"name":"Own","primarySiteId":%q,"profileId":"custom","tier":"gold","owner":{"kind":"team","id":"team-dba"}}`, f.seoul)); got.Code != http.StatusCreated {
		t.Fatalf("a group on its own policy = %d %s", got.Code, got.Body.String())
	}
}

// A protection source says what protects which data. One that covers nothing
// is not a statement about data, and is refused; what the operator keeps
// outside this product is the exception, and recording it is the point.
func TestAProtectionSourceCoversSomethingOrSaysItIsElsewhere(t *testing.T) {
	f := newProtectionFixture(t)
	body := func(source string) string {
		return fmt.Sprintf(`{"name":"G","primarySiteId":%q,"profileId":"custom","owner":{"kind":"team","id":"team-dba"},"sources":[%s]}`, f.seoul, source)
	}
	empty := fmt.Sprintf(`{"kind":"restic","nodeId":%q,"name":"nightly"}`, f.nodeA)
	if got := f.call(http.MethodPost, "/api/v1/protection-groups", body(empty)); got.Code != http.StatusBadRequest {
		t.Fatalf("a source covering nothing = %d %s", got.Code, got.Body.String())
	}
	elsewhere := fmt.Sprintf(`{"kind":"other","nodeId":%q,"name":"tape robot","note":"offline tapes, kept by the data centre"}`, f.nodeA)
	got := f.call(http.MethodPost, "/api/v1/protection-groups", body(elsewhere))
	if got.Code != http.StatusCreated {
		t.Fatalf("a source outside this product = %d %s", got.Code, got.Body.String())
	}
	// A report for a source may not have arrived yet, and that is not an
	// error: the group is saved and says what it expects to see.
	database := fmt.Sprintf(`{"kind":"postgresql-replication","nodeId":%q,"name":"kloudview","database":"kloudview","retentionDays":0}`, f.nodeA)
	if got := f.call(http.MethodPost, "/api/v1/protection-groups",
		strings.Replace(body(database), `"name":"G"`, `"name":"H"`, 1)); got.Code != http.StatusCreated {
		t.Fatalf("a source whose report has not arrived = %d %s", got.Code, got.Body.String())
	}
}

// The profiles are read-only and are the one place the figures live, so a
// console draws its form from exactly what the API will judge against.
func TestTheCriteriaProfilesAreReadable(t *testing.T) {
	f := newProtectionFixture(t)
	got := f.call(http.MethodGet, "/api/v1/criteria-profiles", "")
	var body struct{ Items []domain.CriteriaProfile }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		t.Fatalf("profiles = %d %s", got.Code, got.Body.String())
	}
	if len(body.Items) != len(domain.CriteriaProfiles) {
		t.Fatalf("%d profiles are offered, want %d", len(body.Items), len(domain.CriteriaProfiles))
	}
	one := f.call(http.MethodGet, "/api/v1/criteria-profiles/finance", "")
	var profile domain.CriteriaProfile
	if err := json.Unmarshal(one.Body.Bytes(), &profile); err != nil || one.Code != http.StatusOK {
		t.Fatalf("the finance profile = %d %s", one.Code, one.Body.String())
	}
	if profile.Version != 1 || len(profile.Tiers) != 3 || len(profile.Requirements) != 5 {
		t.Fatalf("the finance profile reads %+v", profile)
	}
	// A pinned version is readable by its number, which is how a console draws
	// a group that is behind.
	if got := f.call(http.MethodGet, "/api/v1/criteria-profiles/finance?version=1", ""); got.Code != http.StatusOK {
		t.Fatalf("version 1 = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodGet, "/api/v1/criteria-profiles/finance?version=9", ""); got.Code != http.StatusNotFound {
		t.Fatalf("an undefined version = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodGet, "/api/v1/criteria-profiles/nonesuch", ""); got.Code != http.StatusNotFound {
		t.Fatalf("an unknown profile = %d", got.Code)
	}
}

// Groups ride the state document, so a restart does not lose what protects
// what.
func TestProtectionGroupsSurviveARestartThroughTheAPI(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	state, err := f.memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	stored, ok := restored.ProtectionGroup(group.ID)
	if !ok || stored.Tier != "core" || len(stored.Sources) != 2 {
		t.Fatalf("after a restart the group is %+v (found %v)", stored, ok)
	}
	if members := restored.ProtectionMembers(group.ID); len(members) != 2 {
		t.Fatalf("after a restart the group holds %+v", members)
	}
}

// docs/api.md quotes the profile table, because an operator reads the article
// behind a figure there before they ever open the console. A figure the doc
// leaves out, or one it keeps after the code changed, is the two drifting
// apart, so the doc is checked against the table rather than against a memory
// of it.
func TestTheAPIDocQuotesEveryProfileFigure(t *testing.T) {
	doc, err := os.ReadFile("../../../../docs/api.md")
	// The image build runs these tests without docs/ in its context. CI's own
	// test job has the whole checkout, so there a missing file still fails.
	if errors.Is(err, fs.ErrNotExist) && os.Getenv("CI") == "" {
		t.Skip("docs/api.md is not in this build context")
	}
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	for _, profile := range domain.CriteriaProfiles {
		if !strings.Contains(text, "`"+profile.ID+"`") {
			t.Errorf("docs/api.md does not name the %s profile", profile.ID)
		}
		for _, tier := range profile.Tiers {
			if !strings.Contains(text, "`"+tier.Name+"`") {
				t.Errorf("docs/api.md does not list the %s tier %s", profile.ID, tier.Name)
			}
			for _, written := range []string{tier.RTO.Text, tier.RPO.Text} {
				if written != "" && written != "정한 바 없음" && !strings.Contains(text, written) {
					t.Errorf("docs/api.md does not quote %s %s as %q", profile.ID, tier.Name, written)
				}
			}
		}
		for _, requirement := range profile.Requirements {
			if !strings.Contains(text, requirement.Source.Article) {
				t.Errorf("docs/api.md does not cite %s for %s", requirement.Source.Article, requirement.Code)
			}
			if !strings.Contains(text, "`"+requirement.Code+"`") {
				t.Errorf("docs/api.md does not list the %s requirement", requirement.Code)
			}
		}
		for _, backup := range profile.Backups {
			if !strings.Contains(text, backup.DataType) {
				t.Errorf("docs/api.md does not list the %s backup row", backup.DataType)
			}
		}
	}
	// And every refusal and finding a client branches on.
	for _, code := range []string{
		domain.FindingRTORequired, domain.FindingRTOOverLimit, domain.FindingRPORequired, domain.FindingRPOOverLimit,
		domain.FindingRecoverySiteRequired, domain.FindingCoreTierMismatch, domain.FindingTierRequired,
	} {
		if !strings.Contains(text, "`"+code+"`") {
			t.Errorf("docs/api.md does not list the %s finding", code)
		}
	}
}
