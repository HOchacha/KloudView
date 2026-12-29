package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// What an operator asks of a host before a failover is planned: which units it
// would act on, which clusters it would promote, which addresses it would move.
// The answer has to keep "this host said no" apart from "nobody has asked this
// host", because the two have different fixes and only one of them is the
// operator's to make tonight.

// aDeclaration is one host's answer as its agent posts it: one unit that may be
// restarted and fenced, one that may only be restarted, one cluster and one
// address.
func aDeclaration(observedAt time.Time, digest string) string {
	return fmt.Sprintf(`{
  "state": "read",
  "digest": %q,
  "observedAt": %q,
  "services": [
    {"unit": "ledger-db.service", "verbs": ["restart", "fence"], "hold": "mask"},
    {"unit": "api.service", "verbs": ["restart"]}
  ],
  "clusters": ["pg-main"],
  "addresses": ["pg-vip"]
}`, digest, observedAt.UTC().Format(time.RFC3339Nano))
}

type declarationAnswer struct {
	Accepted   bool      `json:"accepted"`
	State      string    `json:"state"`
	Digest     string    `json:"digest"`
	ReceivedAt time.Time `json:"receivedAt"`
}

type declarationItem struct {
	NodeID      string                      `json:"nodeId"`
	AgentID     string                      `json:"agentId"`
	Status      string                      `json:"status"`
	ObservedAt  *time.Time                  `json:"observedAt"`
	ReceivedAt  *time.Time                  `json:"receivedAt"`
	State       string                      `json:"state"`
	Digest      string                      `json:"digest"`
	Declaration *domain.ActuatorDeclaration `json:"declaration"`
}

type declarationList struct {
	Items           []declarationItem `json:"items"`
	DeclarationPath string            `json:"declarationPath"`
}

func (l declarationList) node(nodeID string) (declarationItem, bool) {
	for _, item := range l.Items {
		if item.NodeID == nodeID {
			return item, true
		}
	}
	return declarationItem{}, false
}

// declarationFixture is a server with one node whose agent has an actuator to
// ask.
type declarationFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	agent   enrollResponse
	nodeID  string
}

func newDeclarationFixture(t *testing.T) *declarationFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	return newDeclarationFixtureOn(t, memory, server)
}

func newDeclarationFixtureOn(t *testing.T, memory *store.Memory, server *Server) *declarationFixture {
	t.Helper()
	f := &declarationFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.agent = f.enrol("node-01", `["inventory","actuator"]`)
	f.nodeID = f.agent.Agent.NodeID
	return f
}

func (f *declarationFixture) enrol(hostname, capabilities string) enrollResponse {
	f.t.Helper()
	body := `{"token":"test-token","hostname":"` + hostname + `","version":"0.1.0","protocolVersion":"1","capabilities":` + capabilities + `}`
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		f.t.Fatalf("enrol %s = %d %s", hostname, recorder.Code, recorder.Body.String())
	}
	var response enrollResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		f.t.Fatal(err)
	}
	return response
}

// post sends one body to an agent's declaration route as that agent.
func (f *declarationFixture) post(agent enrollResponse, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/actuator-declaration", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// report sends one declaration of f's node and insists it was accepted.
func (f *declarationFixture) report(declaration string) declarationAnswer {
	f.t.Helper()
	recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","declaration":`+declaration+`}`)
	if recorder.Code != http.StatusAccepted {
		f.t.Fatalf("declaration report = %d %s", recorder.Code, recorder.Body.String())
	}
	var answer declarationAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		f.t.Fatal(err)
	}
	return answer
}

func (f *declarationFixture) read(subject, query string) *httptest.ResponseRecorder {
	f.t.Helper()
	name, scope, _ := strings.Cut(subject, " ")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/actuator-declarations"+query, nil)
	request.Header.Set("X-KloudView-Subject", name)
	if scope != "" {
		request.Header.Set("X-KloudView-Scope", scope)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *declarationFixture) list(query string) declarationList {
	f.t.Helper()
	recorder := f.read("admin", query)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("declaration read%s = %d %s", query, recorder.Code, recorder.Body.String())
	}
	var list declarationList
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

// A declaration comes back as the host said it, because what the host said is
// the whole answer: a plan checks the step it would send against these names.
func TestADeclarationComesBackAsTheHostSaidIt(t *testing.T) {
	f := newDeclarationFixture(t)
	observedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	answer := f.report(aDeclaration(observedAt, "9b1d4e2f7a0c8351"))
	if !answer.Accepted || answer.State != domain.ActuatorDeclarationRead || answer.Digest != "9b1d4e2f7a0c8351" {
		t.Fatalf("the report was answered %+v", answer)
	}

	list := f.list("")
	if list.DeclarationPath != domain.ActuatorDeclarationPath() {
		t.Errorf("declarationPath = %q, want %q", list.DeclarationPath, domain.ActuatorDeclarationPath())
	}
	item, ok := list.node(f.nodeID)
	if !ok {
		t.Fatalf("the node is not listed: %+v", list.Items)
	}
	if item.Status != declarationStatusOK {
		t.Fatalf("status = %q, want %q", item.Status, declarationStatusOK)
	}
	if item.AgentID != f.agent.Agent.ID {
		t.Errorf("agentId = %q, want %q", item.AgentID, f.agent.Agent.ID)
	}
	if item.ObservedAt == nil || !item.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %v, want %v", item.ObservedAt, observedAt)
	}
	if item.ReceivedAt == nil || item.ReceivedAt.IsZero() {
		t.Errorf("receivedAt = %v", item.ReceivedAt)
	}
	if item.Declaration == nil {
		t.Fatal("the entry carries no declaration")
	}
	declaration := *item.Declaration
	if declaration.NodeID != f.nodeID {
		t.Errorf("the stored declaration names node %q, want %q", declaration.NodeID, f.nodeID)
	}
	service, found := declaration.Service("ledger-db.service")
	if !found || !service.Allows(domain.ActuatorVerbFence) || service.Hold != "mask" {
		t.Errorf("ledger-db.service = %+v (found %v)", service, found)
	}
	if !declaration.HasCluster("pg-main") || !declaration.HasAddress("pg-vip") {
		t.Errorf("the declared cluster and address did not survive: %+v", declaration)
	}
	// And what the plan will ask of it: this host would refuse a fence of a
	// unit it does not name, and allow the one it does.
	if why := declaration.Allows("service.fence", "ledger-db.service"); why != "" {
		t.Errorf("a declared fence is refused: %s", why)
	}
	if why := declaration.Allows("service.fence", "api.service"); why == "" {
		t.Error("a unit declared without a fence allows one")
	}
}

// The distinction the whole feature rests on. A host nobody has heard from is
// "nobody has said", in two kinds: one with no privileged helper at all, and
// one whose helper has not answered yet -- an agent that has just enrolled, or
// one whose actuator is too old to know the question. Neither carries a
// declaration, because a declaration is what a host said and neither said
// anything.
func TestAHostThatHasNotReportedIsNotAHostThatAllowsNothing(t *testing.T) {
	f := newDeclarationFixture(t)
	noHelper := f.enrol("node-02", `["inventory"]`)

	list := f.list("")
	waiting, ok := list.node(f.nodeID)
	if !ok {
		t.Fatalf("the node with a helper is not listed: %+v", list.Items)
	}
	if waiting.Status != declarationStatusAwaiting {
		t.Errorf("a host whose helper has not answered reads %q, want %q", waiting.Status, declarationStatusAwaiting)
	}
	none, ok := list.node(noHelper.Agent.NodeID)
	if !ok {
		t.Fatalf("the node with no helper is not listed: %+v", list.Items)
	}
	if none.Status != declarationStatusNotReported {
		t.Errorf("a host with no helper reads %q, want %q", none.Status, declarationStatusNotReported)
	}
	// Neither of them says anything about what the host allows. An entry that
	// carried an empty declaration would answer every Allows with "this host's
	// declaration is , so it allows nothing", which is a no nobody said.
	for _, item := range []declarationItem{waiting, none} {
		if item.Declaration != nil {
			t.Errorf("%s carries a declaration nobody sent: %+v", item.Status, item.Declaration)
		}
		if item.State != "" {
			t.Errorf("%s carries state %q; silence is not a state", item.Status, item.State)
		}
		if item.ObservedAt != nil || item.ReceivedAt != nil {
			t.Errorf("%s carries a reading time: %+v", item.Status, item)
		}
	}
}

// And the other side of it: a host that really does allow nothing says so, with
// which of the five states it is in, and its no is a no. This is the pair that
// proves the two are told apart rather than both answered with an empty row.
func TestAHostThatAllowsNothingSaysSo(t *testing.T) {
	f := newDeclarationFixture(t)
	observedAt := time.Now().UTC().Truncate(time.Second)
	f.report(fmt.Sprintf(`{"state":"missing","reason":"this host has no declaration, so it allows nothing",
	 "observedAt":%q,"services":[],"clusters":[],"addresses":[]}`, observedAt.Format(time.RFC3339Nano)))

	item, ok := f.list("").node(f.nodeID)
	if !ok {
		t.Fatalf("the node is not listed")
	}
	// The host has reported, so the report is the answer: status ok, state
	// missing. Those two words together are the only way to say "this host was
	// asked and it allows nothing".
	if item.Status != declarationStatusOK {
		t.Errorf("status = %q, want %q: the host did report", item.Status, declarationStatusOK)
	}
	if item.State != "missing" {
		t.Errorf("state = %q, want missing", item.State)
	}
	if item.Declaration == nil {
		t.Fatal("a host that allows nothing carries no declaration to read it off")
	}
	why := item.Declaration.Allows("postgres.promote", "pg-main")
	if why == "" {
		t.Error("a host whose declaration is missing allows a promote")
	}
	if !strings.Contains(why, "missing") {
		t.Errorf("the refusal does not say which state it is in: %s", why)
	}
}

// A declaration the server would not store is refused whole and nothing is
// written, so a host never half-says what it allows.
func TestADeclarationThatIsNotOneIsRefusedWhole(t *testing.T) {
	f := newDeclarationFixture(t)
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, bad := range []struct{ name, declaration string }{
		{"a state that is not one of the five", `{"state":"broken","observedAt":%[1]q,"services":[],"clusters":[],"addresses":[]}`},
		{"no state at all", `{"observedAt":%[1]q,"services":[],"clusters":[],"addresses":[]}`},
		{"a verb no declaration grants", `{"state":"read","observedAt":%[1]q,"services":[{"unit":"a.service","verbs":["delete"]}],"clusters":[],"addresses":[]}`},
		{"a service with no unit name", `{"state":"read","observedAt":%[1]q,"services":[{"unit":"","verbs":["restart"]}],"clusters":[],"addresses":[]}`},
		{"one unit named twice", `{"state":"read","observedAt":%[1]q,"services":[{"unit":"a.service","verbs":["restart"]},{"unit":"a.service","verbs":["fence"]}],"clusters":[],"addresses":[]}`},
		// Without a reading time nothing can order two reports, so the first
		// one to land would be the node's answer for good.
		{"no reading time", `{"state":"read","services":[],"clusters":[],"addresses":[]}`},
	} {
		recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","declaration":`+fmt.Sprintf(bad.declaration, observedAt)+`}`)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", bad.name, recorder.Code, recorder.Body.String())
		}
	}
	// Nothing was written: the host still reads as one nobody has heard from.
	if item, ok := f.list("").node(f.nodeID); !ok || item.Status != declarationStatusAwaiting {
		t.Errorf("a refused declaration left the node reading %+v", item)
	}
}

// A host declares a handful, not a fleet's worth, and the bound is the
// actuator's own.
func TestADeclarationOverTheCeilingIsRefused(t *testing.T) {
	f := newDeclarationFixture(t)
	clusters := make([]string, 0, domain.MaxActuatorEntries+1)
	for i := range domain.MaxActuatorEntries + 1 {
		clusters = append(clusters, fmt.Sprintf(`"pg-%d"`, i))
	}
	body := fmt.Sprintf(`{"state":"read","observedAt":%q,"services":[],"clusters":[%s],"addresses":[]}`,
		time.Now().UTC().Format(time.RFC3339Nano), strings.Join(clusters, ","))
	if recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","declaration":`+body+`}`); recorder.Code != http.StatusBadRequest {
		t.Errorf("a declaration of %d clusters = %d %s, want 400", len(clusters), recorder.Code, recorder.Body.String())
	}
}

// An agent may say what its own host allows and nothing else. The declaration
// decides what may be done to a host, so an agent that could write another
// node's row could tell the fleet that host allows a fence of anything.
func TestAnAgentMaySpeakOnlyForItsOwnNode(t *testing.T) {
	f := newDeclarationFixture(t)
	other := f.enrol("node-02", `["inventory","actuator"]`)
	observedAt := time.Now().UTC().Truncate(time.Second)

	recorder := f.post(other, `{"nodeId":"`+f.nodeID+`","declaration":`+aDeclaration(observedAt, "aaaa")+`}`)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("one agent reporting for another node = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
	if item, ok := f.list("").node(f.nodeID); !ok || item.Declaration != nil {
		t.Errorf("another agent's report landed on the node: %+v", item)
	}
	// And a node the fleet does not have is not registered.
	if recorder := f.post(f.agent, `{"nodeId":"node-nowhere","declaration":`+aDeclaration(observedAt, "bbbb")+`}`); recorder.Code != http.StatusNotFound {
		t.Errorf("a report for an unknown node = %d, want 404", recorder.Code)
	}
}

// Agents retry, so an older read can arrive after a newer one. Keeping it would
// roll the answer backwards: an operator who has just fixed a declaration would
// watch the console go back to saying it is broken.
func TestAnOlderReadDoesNotRollTheDeclarationBack(t *testing.T) {
	f := newDeclarationFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	f.report(aDeclaration(now, "newer-digest-01"))
	answer := f.report(aDeclaration(now.Add(-5*time.Minute), "older-digest-02"))
	if answer.Digest != "newer-digest-01" {
		t.Errorf("the report was answered with %q, want what the server holds", answer.Digest)
	}
	item, ok := f.list("").node(f.nodeID)
	if !ok || item.Digest != "newer-digest-01" {
		t.Errorf("the stored declaration is %q, want the newer one", item.Digest)
	}
}

// The read is a fact about a node, so it is scoped like one: a reader who may
// not see the node may not see what it allows either.
func TestTheDeclarationReadIsScopedToTheNode(t *testing.T) {
	f := newDeclarationFixture(t)
	f.report(aDeclaration(time.Now().UTC().Truncate(time.Second), "9b1d4e2f7a0c8351"))
	if recorder := f.read("reader /nowhere", "?nodeId="+f.nodeID); recorder.Code != http.StatusForbidden {
		t.Errorf("an out-of-scope read = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
	if recorder := f.read("admin", "?nodeId=node-nowhere"); recorder.Code != http.StatusNotFound {
		t.Errorf("a read of an unknown node = %d, want 404", recorder.Code)
	}
	if list := f.list("?nodeId=" + f.nodeID); len(list.Items) != 1 || list.Items[0].NodeID != f.nodeID {
		t.Errorf("a read of one node answered %+v", list.Items)
	}
}

// The five words are the actuator's own, so a reader of this report and a
// reader of `actuator check` on the host see the same answer. Neither module
// can import the other's constants, so the contract file is the only thing
// holding them together.
func TestTheDeclarationStatesMatchTheAgentContract(t *testing.T) {
	var contract struct {
		States []string `json:"actuatorDeclarationStates"`
	}
	raw, err := os.ReadFile(declarationContractPath(t))
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	if !slices.Equal(contract.States, domain.ActuatorDeclarationStates) {
		t.Fatalf("the contract lists %v and this server stores %v", contract.States, domain.ActuatorDeclarationStates)
	}
	if !slices.Contains(domain.ActuatorDeclarationStates, domain.ActuatorDeclarationRead) {
		t.Fatalf("%q is not one of the states", domain.ActuatorDeclarationRead)
	}
}

// declarationContractPath finds docs/contracts/agent-server.json by walking up,
// which locates it under the repository layout and the per-module build alike.
func declarationContractPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("docs/contracts/agent-server.json not found; the agent and server contract is unverified")
	return ""
}

// The same server wired to the database it runs on in production rather than to
// memory, because that is the copy a plan reads. The rules that decide what one
// report does to a node's row have to hold in the SQL too.
func TestDeclarationsSurviveARestartOnADatabaseServer(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	memory := store.NewMemory()
	server := New(memory, "test-token", "").WithActuatorDeclarations(database.ActuatorDeclarations())
	f := newDeclarationFixtureOn(t, memory, server)

	now := time.Now().UTC().Truncate(time.Second)
	f.report(aDeclaration(now, "9b1d4e2f7a0c8351"))
	// An older read, through the SQL this time.
	f.report(aDeclaration(now.Add(-time.Hour), "older-digest-02"))
	item, ok := f.list("").node(f.nodeID)
	if !ok || item.Declaration == nil {
		t.Fatalf("the node reads %+v", item)
	}
	if item.Digest != "9b1d4e2f7a0c8351" {
		t.Errorf("the database kept %q, want the newer declaration", item.Digest)
	}
	if service, found := item.Declaration.Service("ledger-db.service"); !found || service.Hold != "mask" {
		t.Errorf("the declared hold did not survive the database: %+v", service)
	}
	if item.ObservedAt == nil || !item.ObservedAt.Equal(now) {
		t.Errorf("observedAt = %v, want %v", item.ObservedAt, now)
	}

	// A second server over the same database answers the same, which is what
	// "outlives a restart" means here.
	second := New(store.NewMemory(), "test-token", "").WithActuatorDeclarations(database.ActuatorDeclarations())
	declarations, err := second.actuatorDeclarations.ActuatorDeclarations(ctx, []string{f.nodeID})
	if err != nil {
		t.Fatal(err)
	}
	if len(declarations) != 1 || declarations[0].Digest != "9b1d4e2f7a0c8351" {
		t.Fatalf("a second server reads %+v", declarations)
	}
	// And a node that never reported is absent rather than empty, which is how
	// the read route can tell silence from a refusal at all.
	missing, err := second.actuatorDeclarations.ActuatorDeclarations(ctx, []string{"node-nobody"})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 0 {
		t.Fatalf("a node that never reported reads %+v", missing)
	}
}
