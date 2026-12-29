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
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// aProtectionReport is one node's evidence as an agent sends it: a primary
// with one streaming standby, archiving in the given mode, and one pgBackRest
// copy. archivedCount and lsn move on every report of a healthy node and are
// the knobs a test turns to send a different report that is not a different
// state; archiveMode is in the signature and is the knob that moves it.
func aProtectionReport(observedAt time.Time, archiveMode string, archivedCount int, lsn string) string {
	at := observedAt.UTC().Format(time.RFC3339Nano)
	return fmt.Sprintf(`{
  "schema": 1,
  "observedAt": %[1]q,
  "declaration": {"path": "/etc/kloudview/protection.json", "state": "read", "digest": "d41d8c", "sources": 2},
  "databases": [{
    "name": "main", "source": "/var/run/postgresql:5432", "observedAt": %[1]q, "durationMs": 12, "state": "read",
    "cluster": {
      "role": "primary", "systemIdentifier": "7311000000000000000", "timelineId": 1,
      "version": "16.2", "serverVersionNum": 160002, "databaseName": "postgres", "databaseSizeBytes": 42000000,
      "primary": {
        "currentLsn": %[4]q,
        "standbys": [{"applicationName": "r1n11", "clientAddress": "192.0.2.11", "state": "streaming", "syncState": "async", "sentLsn": %[4]q, "replayBehindBytes": 128}],
        "slots": [{"name": "r1n11", "type": "physical", "active": true, "walStatus": "reserved", "retainedBytes": 16777216}],
        "archive": {"mode": %[2]q, "archivedCount": %[3]d, "lastArchivedWal": "000000010000000000000003", "failedCount": 0}
      }
    }
  }],
  "backups": [{
    "name": "main", "source": "/etc/pgbackrest/pgbackrest.conf", "observedAt": %[1]q, "durationMs": 40, "state": "read",
    "tool": "pgbackrest", "repository": "repo1",
    "copies": [{
      "id": "20261228-010000F", "type": "full", "startedAt": "2026-12-28T01:00:00Z", "finishedAt": "2026-12-28T01:10:00Z",
      "sizeBytes": 1073741824, "result": "ok", "covers": {"database": "main"},
      "location": {"site": "seoul-idc", "medium": "nfs"}, "verification": {"result": "ok", "at": "2026-12-28T02:00:00Z"}
    }]
  }]
}`, at, archiveMode, archivedCount, lsn)
}

// protectionAnswer is what the ingest route replies.
type protectionAnswer struct {
	Accepted  bool      `json:"accepted"`
	Signature string    `json:"signature"`
	Since     time.Time `json:"since"`
}

// protectionItem is one node on the read route. Every field an operator reads
// is a pointer or a string so that "nothing reported" is visibly empty rather
// than a zero time that reads as 1970.
type protectionItem struct {
	NodeID     string                   `json:"nodeId"`
	AgentID    string                   `json:"agentId"`
	Status     string                   `json:"status"`
	ObservedAt *time.Time               `json:"observedAt"`
	ReceivedAt *time.Time               `json:"receivedAt"`
	Signature  string                   `json:"signature"`
	Since      *time.Time               `json:"since"`
	Report     *domain.ProtectionReport `json:"report"`
}

type protectionList struct {
	Items []protectionItem `json:"items"`
}

func (l protectionList) node(nodeID string) (protectionItem, bool) {
	for _, item := range l.Items {
		if item.NodeID == nodeID {
			return item, true
		}
	}
	return protectionItem{}, false
}

// protectionFixture is a server with one node whose agent reads protection.
type protectionFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	agent   enrollResponse
	nodeID  string
}

func newProtectionFixture(t *testing.T) *protectionFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	f := &protectionFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.agent = f.enrol("node-01", `["inventory","protection"]`)
	f.nodeID = f.agent.Agent.NodeID
	return f
}

// enrol brings up an agent, advertising the capabilities given.
func (f *protectionFixture) enrol(hostname, capabilities string) enrollResponse {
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

// post sends one body to an agent's protection route as that agent.
func (f *protectionFixture) post(agent enrollResponse, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/protection", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// report sends one report of f's node and insists it was accepted.
func (f *protectionFixture) report(report string) protectionAnswer {
	f.t.Helper()
	recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","report":`+report+`}`)
	if recorder.Code != http.StatusAccepted {
		f.t.Fatalf("protection report = %d %s", recorder.Code, recorder.Body.String())
	}
	var answer protectionAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		f.t.Fatal(err)
	}
	if !answer.Accepted || answer.Signature == "" || answer.Since.IsZero() {
		f.t.Fatalf("report answered %+v, want an accepted report with a signature and a since", answer)
	}
	return answer
}

// read is the protection route as a subject with a scope: "admin" plain, or
// "reader /site" to ask within one scope path.
func (f *protectionFixture) read(subject, query string) *httptest.ResponseRecorder {
	f.t.Helper()
	name, scope, _ := strings.Cut(subject, " ")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/protection"+query, nil)
	request.Header.Set("X-KloudView-Subject", name)
	if scope != "" {
		request.Header.Set("X-KloudView-Scope", scope)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *protectionFixture) list(query string) protectionList {
	f.t.Helper()
	recorder := f.read("admin", query)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("protection read%s = %d %s", query, recorder.Code, recorder.Body.String())
	}
	var list protectionList
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

// What an operator asks of a node before a failover: what the agent read, when
// it read it, and how long the node has been in that state. The whole report
// comes back as it was sent, because the evidence is the answer.
func TestAProtectionReportComesBackAsItWasSent(t *testing.T) {
	f := newProtectionFixture(t)
	observedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	answer := f.report(aProtectionReport(observedAt, "on", 42, "0/3000000"))

	item, ok := f.list("").node(f.nodeID)
	if !ok {
		t.Fatalf("the node is not listed: %+v", f.list("").Items)
	}
	if item.Status != protectionStatusOK {
		t.Fatalf("status = %q, want %q", item.Status, protectionStatusOK)
	}
	if item.AgentID != f.agent.Agent.ID {
		t.Errorf("agentId = %q, want %q", item.AgentID, f.agent.Agent.ID)
	}
	if item.ObservedAt == nil || !item.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %v, want %v", item.ObservedAt, observedAt)
	}
	if item.ReceivedAt == nil || item.ReceivedAt.Before(observedAt) {
		t.Errorf("receivedAt = %v, want a time at or after the reading", item.ReceivedAt)
	}
	if item.Signature != answer.Signature || item.Since == nil || !item.Since.Equal(answer.Since) {
		t.Errorf("read says %q since %v, the report answered %q since %v", item.Signature, item.Since, answer.Signature, answer.Since)
	}
	if item.Report == nil {
		t.Fatal("the report itself is not returned")
	}
	if len(item.Report.Databases) != 1 || item.Report.Databases[0].Cluster == nil {
		t.Fatalf("databases = %+v", item.Report.Databases)
	}
	cluster := item.Report.Databases[0].Cluster
	if cluster.Role != domain.ProtectionRolePrimary || cluster.Primary == nil {
		t.Fatalf("cluster = %+v", cluster)
	}
	if len(cluster.Primary.Standbys) != 1 || cluster.Primary.Standbys[0].ClientAddress != "192.0.2.11" {
		t.Errorf("standbys = %+v", cluster.Primary.Standbys)
	}
	if cluster.Primary.Archive.Mode != "on" || cluster.Primary.Archive.ArchivedCount != 42 {
		t.Errorf("archive = %+v", cluster.Primary.Archive)
	}
	if len(item.Report.Backups) != 1 || len(item.Report.Backups[0].Copies) != 1 {
		t.Fatalf("backups = %+v", item.Report.Backups)
	}
	if copy := item.Report.Backups[0].Copies[0]; copy.ID != "20261228-010000F" || copy.FinishedAt == nil {
		t.Errorf("copy = %+v", copy)
	}
	// The signature leaves out everything that moves on its own, so a reader
	// cannot read it as a hash of the whole report.
	if item.Signature != domain.ProtectionSignature(*item.Report) {
		t.Errorf("signature %q is not the signature of the report returned", item.Signature)
	}
}

// The question the whole history exists to answer. Three readings of a node
// that has not changed differ in LSN and archived count on every report; the
// node has still been in one state the whole time, and "since" has to say so
// rather than resetting on every report. A reading that does differ moves it,
// and to its own arrival time.
func TestSinceMovesOnlyWhenTheStateMoves(t *testing.T) {
	f := newProtectionFixture(t)
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)

	first := f.report(aProtectionReport(start, "on", 40, "0/3000000"))
	second := f.report(aProtectionReport(start.Add(time.Minute), "on", 41, "0/4000000"))
	third := f.report(aProtectionReport(start.Add(2*time.Minute), "on", 42, "0/5000000"))
	if first.Signature != second.Signature || second.Signature != third.Signature {
		t.Fatalf("three readings of one state signed differently: %q %q %q", first.Signature, second.Signature, third.Signature)
	}
	if !second.Since.Equal(first.Since) || !third.Since.Equal(first.Since) {
		t.Fatalf("since moved without the state: %v then %v then %v", first.Since, second.Since, third.Since)
	}

	// Archiving stopped. That is what someone is called about.
	fourth := f.report(aProtectionReport(start.Add(3*time.Minute), "off", 42, "0/6000000"))
	if fourth.Signature == third.Signature {
		t.Fatal("archiving stopped and the signature did not move")
	}
	if !fourth.Since.After(first.Since) {
		t.Fatalf("since = %v after the state moved, want a time after %v", fourth.Since, first.Since)
	}
	item, _ := f.list("").node(f.nodeID)
	if item.Since == nil || !item.Since.Equal(fourth.Since) || item.ReceivedAt == nil || !item.Since.Equal(*item.ReceivedAt) {
		t.Errorf("since = %v, want the arrival time %v of the report that moved it", item.Since, item.ReceivedAt)
	}

	// And it stays where the change put it while the new state holds.
	fifth := f.report(aProtectionReport(start.Add(4*time.Minute), "off", 42, "0/7000000"))
	if !fifth.Since.Equal(fourth.Since) {
		t.Errorf("since = %v on the report after the change, want %v", fifth.Since, fourth.Since)
	}
}

// Agents retry. A report that was delayed must not land on top of a newer one
// and roll the evidence backwards: the node would read as having changed twice
// and "since" would say the newest state began before it did.
func TestADelayedReportDoesNotRollTheEvidenceBackwards(t *testing.T) {
	f := newProtectionFixture(t)
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)

	stale := aProtectionReport(start, "on", 40, "0/3000000")
	current := f.report(aProtectionReport(start.Add(5*time.Minute), "off", 41, "0/4000000"))

	answer := f.report(stale)
	if answer.Signature != current.Signature || !answer.Since.Equal(current.Since) {
		t.Errorf("the retry answered %q since %v, want the state the server holds, %q since %v",
			answer.Signature, answer.Since, current.Signature, current.Since)
	}
	item, _ := f.list("").node(f.nodeID)
	if item.ObservedAt == nil || !item.ObservedAt.Equal(start.Add(5*time.Minute)) {
		t.Errorf("observedAt = %v, want the newer reading %v", item.ObservedAt, start.Add(5*time.Minute))
	}
	if item.Signature != current.Signature || item.Since == nil || !item.Since.Equal(current.Since) {
		t.Errorf("the node reads %q since %v, want %q since %v", item.Signature, item.Since, current.Signature, current.Since)
	}
	if item.Report == nil || item.Report.Databases[0].Cluster.Primary.Archive.Mode != "off" {
		t.Error("the older report overwrote the newer one")
	}
}

// A report is evidence and is kept whole or not at all: a partly accepted one
// would be evidence with a hole in it that nothing names. Each refusal leaves
// what the server already holds exactly as it was.
func TestABadReportIsRefusedWholeAndChangesNothing(t *testing.T) {
	f := newProtectionFixture(t)
	observedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	good := f.report(aProtectionReport(observedAt, "on", 42, "0/3000000"))

	databases := make([]string, domain.MaxProtectionDatabases+1)
	for index := range databases {
		databases[index] = fmt.Sprintf(`{"name":"db%d","source":"/var/run/postgresql:5432","observedAt":%q,"state":"unreadable","reason":"not-configured"}`, index, observedAt.Format(time.RFC3339))
	}
	cases := map[string]string{
		"an unknown field":                 `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","sources":1},"databases":[],"backups":[],"rootPassword":"hunter2"}`,
		"a schema from the future":         `{"schema":99,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","sources":1},"databases":[],"backups":[]}`,
		"no observedAt":                    `{"schema":1,"declaration":{"path":"/etc/p.json","state":"read","sources":1},"databases":[],"backups":[]}`,
		"a declaration state nobody reads": `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"shrugged","sources":1},"databases":[],"backups":[]}`,
		"a backup tool nobody reads": `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","sources":1},"databases":[],` +
			`"backups":[{"name":"main","source":"/etc/x.conf","observedAt":"` + observedAt.Format(time.RFC3339) + `","state":"read","tool":"tarball","copies":[]}]}`,
		"a cluster on a database that could not be read": `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","sources":1},` +
			`"databases":[{"name":"main","source":"/var/run/postgresql:5432","observedAt":"` + observedAt.Format(time.RFC3339) + `","state":"unreadable","reason":"no-permission",` +
			`"cluster":{"role":"primary","systemIdentifier":"7","timelineId":1,"version":"16.2","serverVersionNum":160002,"databaseName":"postgres","primary":{"standbys":[],"slots":[],"archive":{"mode":"on","archivedCount":0,"failedCount":0}}}}],"backups":[]}`,
		"more databases than one node has": `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","sources":1},` +
			`"databases":[` + strings.Join(databases, ",") + `],"backups":[]}`,
	}
	for name, report := range cases {
		recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","report":`+report+`}`)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, recorder.Code, recorder.Body.String())
			continue
		}
		if !strings.Contains(recorder.Body.String(), "invalid_request") {
			t.Errorf("%s answered %s, want invalid_request", name, recorder.Body.String())
		}
	}
	item, ok := f.list("").node(f.nodeID)
	if !ok || item.Signature != good.Signature || item.Since == nil || !item.Since.Equal(good.Since) {
		t.Errorf("after the refusals the node reads %+v, want the good report %q since %v", item, good.Signature, good.Since)
	}
	if item.Report == nil || item.Report.Databases[0].Cluster.Primary.Archive.ArchivedCount != 42 {
		t.Error("a refused report changed what the node holds")
	}
}

// A report past the cap is refused rather than truncated: half a report is a
// different state from the one the node is in.
func TestAProtectionBodyPastTheCapIsRefused(t *testing.T) {
	f := newProtectionFixture(t)
	observedAt := time.Now().UTC().Truncate(time.Second)
	f.report(aProtectionReport(observedAt, "on", 42, "0/3000000"))

	// One oversized field rather than many sources: the caps on sources are
	// the domain's, this is the cap on the body.
	huge := `{"schema":1,"observedAt":"` + observedAt.Format(time.RFC3339) + `","declaration":{"path":"/etc/p.json","state":"read","digest":"` +
		strings.Repeat("a", domain.MaxProtectionBytes) + `","sources":1},"databases":[],"backups":[]}`
	recorder := f.post(f.agent, `{"nodeId":"`+f.nodeID+`","report":`+huge+`}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("an oversized report = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
	if item, _ := f.list("").node(f.nodeID); item.Report == nil || item.Report.Declaration.Digest != "d41d8c" {
		t.Error("an oversized report reached the store")
	}
}

// A node is evidence about one agent's host. An agent reporting another
// agent's node would be writing evidence it never read.
func TestAProtectionReportOnlyComesFromTheAgentThatManagesTheNode(t *testing.T) {
	f := newProtectionFixture(t)
	other := f.enrol("node-02", `["inventory","protection"]`)
	report := aProtectionReport(time.Now().UTC(), "on", 42, "0/3000000")

	recorder := f.post(other, `{"nodeId":"`+f.nodeID+`","report":`+report+`}`)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "resource_ownership_mismatch") {
		t.Errorf("another agent's report = %d %s, want 403 resource_ownership_mismatch", recorder.Code, recorder.Body.String())
	}
	recorder = f.post(f.agent, `{"nodeId":"node-nowhere","report":`+report+`}`)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "resource_not_found") {
		t.Errorf("a report of an unregistered node = %d %s, want 404 resource_not_found", recorder.Code, recorder.Body.String())
	}
	// Nothing was written for either, and the node is still awaiting its own.
	if item, _ := f.list("").node(f.nodeID); item.Status != protectionStatusAwaiting {
		t.Errorf("the node reads %q, want %q", item.Status, protectionStatusAwaiting)
	}
}

// An unenrolled caller cannot write evidence at all.
func TestTheProtectionRouteNeedsAnAgentCredential(t *testing.T) {
	f := newProtectionFixture(t)
	body := `{"nodeId":"` + f.nodeID + `","report":` + aProtectionReport(time.Now().UTC(), "on", 42, "0/3000000") + `}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/protection", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated report = %d %s, want 401", recorder.Code, recorder.Body.String())
	}
}

// The distinction an operator has to see before trusting an empty answer: a
// node nobody reads is not a node with nothing to protect. An agent too old to
// read protection says so in one word, and one that reads it and has not
// reported yet says something different.
func TestANodeNobodyReadsIsNotANodeWithNothingToProtect(t *testing.T) {
	f := newProtectionFixture(t)
	old := f.enrol("node-02", `["inventory"]`)
	reading := f.enrol("node-03", `["inventory","protection"]`)
	f.report(aProtectionReport(time.Now().UTC(), "on", 42, "0/3000000"))

	list := f.list("")
	reported, _ := list.node(f.nodeID)
	if reported.Status != protectionStatusOK || reported.Report == nil {
		t.Errorf("the reporting node reads %q with report %v", reported.Status, reported.Report)
	}
	older, ok := list.node(old.Agent.NodeID)
	if !ok || older.Status != protectionStatusNotReported {
		t.Errorf("an agent without the capability reads %q, want %q", older.Status, protectionStatusNotReported)
	}
	silent, ok := list.node(reading.Agent.NodeID)
	if !ok || silent.Status != protectionStatusAwaiting {
		t.Errorf("an agent that reads protection and has sent nothing reads %q, want %q", silent.Status, protectionStatusAwaiting)
	}
	// Neither carries an evidence field it has no evidence for.
	for _, item := range []protectionItem{older, silent} {
		if item.Report != nil || item.Signature != "" || item.Since != nil || item.ObservedAt != nil {
			t.Errorf("%s carries evidence it never had: %+v", item.NodeID, item)
		}
		if item.AgentID == "" {
			t.Errorf("%s names no agent, so nobody knows who to update", item.NodeID)
		}
	}
}

// One node at a time, for the console's node page.
func TestTheProtectionReadFiltersToOneNode(t *testing.T) {
	f := newProtectionFixture(t)
	other := f.enrol("node-02", `["inventory","protection"]`)
	f.report(aProtectionReport(time.Now().UTC(), "on", 42, "0/3000000"))

	list := f.list("?nodeId=" + f.nodeID)
	if len(list.Items) != 1 || list.Items[0].NodeID != f.nodeID {
		t.Fatalf("one node asked for, %d returned: %+v", len(list.Items), list.Items)
	}
	if list.Items[0].Status != protectionStatusOK {
		t.Errorf("status = %q", list.Items[0].Status)
	}
	if list := f.list("?nodeId=" + other.Agent.NodeID); len(list.Items) != 1 || list.Items[0].Status != protectionStatusAwaiting {
		t.Errorf("the other node = %+v, want one awaiting entry", list.Items)
	}
	recorder := f.read("admin", "?nodeId=node-nowhere")
	if recorder.Code != http.StatusNotFound {
		t.Errorf("an unknown node = %d %s, want 404", recorder.Code, recorder.Body.String())
	}
}

// Evidence follows the fleet's scopes: a reader sees the nodes their scope
// admits and is refused the ones it does not, rather than reading an empty
// report of a node they may not see.
func TestProtectionIsScopedPerNode(t *testing.T) {
	f := newProtectionFixture(t)
	other := f.enrol("node-02", `["inventory","protection"]`)
	f.report(aProtectionReport(time.Now().UTC(), "on", 42, "0/3000000"))

	f.memory.PutGroup(domain.Group{ID: "grp-seoul", Name: "seoul", Type: "site", Path: "seoul"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-seoul", GroupID: "grp-seoul", ResourceID: f.nodeID})
	f.server.access.PutRole(access.Role{ID: "role-protection", Name: "Protection", Permissions: []access.Permission{{Resource: "resources", Action: "read"}}})
	f.server.access.PutScope(access.Scope{ID: "scope-seoul", Name: "seoul", Paths: []string{"seoul"}})
	f.server.access.PutBinding(access.Binding{ID: "b-seoul", SubjectID: "user-seoul", RoleID: "role-protection", ScopeID: "scope-seoul"})

	recorder := f.read("user-seoul seoul", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("a scoped read = %d %s", recorder.Code, recorder.Body.String())
	}
	var list protectionList
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].NodeID != f.nodeID {
		t.Fatalf("a reader scoped to seoul sees %+v, want only its own node", list.Items)
	}
	if recorder := f.read("user-seoul seoul", "?nodeId="+other.Agent.NodeID); recorder.Code != http.StatusForbidden {
		t.Errorf("a node outside the scope = %d %s, want 403", recorder.Code, recorder.Body.String())
	}
}

// An agent that reads no protection at all keeps working exactly as it did:
// nothing added here may make its heartbeat or its inventory fail.
func TestAnAgentThatReportsNoProtectionKeepsWorking(t *testing.T) {
	f := newProtectionFixture(t)
	old := f.enrol("node-02", `["inventory"]`)

	asAgent := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+old.Agent.ID+path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+old.Credential)
		recorder := httptest.NewRecorder()
		f.handler.ServeHTTP(recorder, request)
		return recorder
	}
	beat := asAgent("/heartbeat", `{"nodeId":"`+old.Agent.NodeID+`","hostname":"node-02","version":"0.1.0","protocolVersion":"1","capabilities":["inventory"]}`)
	if beat.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", beat.Code, beat.Body.String())
	}
	var rotated beatResponse
	if err := json.Unmarshal(beat.Body.Bytes(), &rotated); err == nil && rotated.Credential != "" {
		old.Credential = rotated.Credential
	}
	inventory := `{"hostname":"node-02","services":[{"name":"ssh.service","load":"loaded","active":"active","sub":"running"}]}`
	if recorder := asAgent("/inventory", inventory); recorder.Code != http.StatusOK {
		t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
	if item, ok := f.list("").node(old.Agent.NodeID); !ok || item.Status != protectionStatusNotReported {
		t.Errorf("the node reads %q, want %q", item.Status, protectionStatusNotReported)
	}
}

// The same server, wired to the database it runs on in production rather than
// to memory. The rule that decides "since" has to hold there, because that is
// the copy a later verdict reads.
func TestSinceMovesOnlyWhenTheStateMovesOnADatabaseServer(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	memory := store.NewMemory()
	server := New(memory, "test-token", "").WithProtection(database.Protection())
	f := &protectionFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.agent = f.enrol("node-01", `["inventory","protection"]`)
	f.nodeID = f.agent.Agent.NodeID

	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	first := f.report(aProtectionReport(start, "on", 40, "0/3000000"))
	second := f.report(aProtectionReport(start.Add(time.Minute), "on", 41, "0/4000000"))
	if !second.Since.Equal(first.Since) {
		t.Errorf("since moved without the state: %v then %v", first.Since, second.Since)
	}
	moved := f.report(aProtectionReport(start.Add(2*time.Minute), "off", 41, "0/5000000"))
	if !moved.Since.After(first.Since) {
		t.Errorf("since = %v after the state moved, want a time after %v", moved.Since, first.Since)
	}
	item, ok := f.list("").node(f.nodeID)
	if !ok || item.Since == nil || !item.Since.Equal(moved.Since) || item.Report == nil {
		t.Fatalf("the node reads %+v", item)
	}
	if item.Report.Databases[0].Cluster.Primary.Archive.Mode != "off" {
		t.Errorf("the database kept the wrong report: %+v", item.Report.Databases[0].Cluster.Primary.Archive)
	}
}
