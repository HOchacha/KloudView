package api

import (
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

// A restore drill arrives from a host, is filed against one group, and is what
// that group's recovery verdict is then read from.

// drillServer is a server with one node, one group that node is a source of,
// and an agent key to post with.
type drillFixture struct {
	t       *testing.T
	memory  *store.Memory
	handler http.Handler
	agent   enrollResponse
	nodeID  string
}

func drillServer(t *testing.T) *drillFixture {
	t.Helper()
	memory := store.NewMemory()
	engine := access.NewEngine()
	engine.PutScope(access.Scope{ID: "everything", Paths: []string{"*"}})
	engine.PutRole(access.Role{ID: "boss", Permissions: []access.Permission{{Resource: "*", Action: "*"}}})
	engine.PutBinding(access.Binding{ID: "b", SubjectID: "operator", RoleID: "boss", ScopeID: "everything"})
	server := NewWithAccess(memory, engine, "test-token", "")
	f := &drillFixture{t: t, memory: memory, handler: server.Handler()}
	body := `{"token":"test-token","hostname":"node-1","version":"0.1.0","protocolVersion":"1","capabilities":["inventory","protection","actuator"]}`
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("enrol = %d %s", recorder.Code, recorder.Body.String())
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &f.agent); err != nil {
		t.Fatal(err)
	}
	f.nodeID = f.agent.Agent.NodeID

	memory.PutSite(domain.Site{ID: "site-seoul", Name: "Seoul"})
	memory.PutSite(domain.Site{ID: "site-busan", Name: "Busan"})
	if _, ok := memory.AssignSiteNodes("site-busan", []string{f.nodeID}); !ok {
		t.Fatal("the node could not be put in a site")
	}
	memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-1", Name: "Core banking", PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
		ProfileID: domain.ProfileFinance, ProfileVersion: 1,
		Sources: []domain.ProtectionSource{
			{ID: "src", Kind: domain.SourcePgBackRest, NodeID: f.nodeID, Name: "ledger"},
		},
	})
	return f
}

// postDrill sends one record as the fixture's agent.
func (f *drillFixture) postDrill(body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/drills", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// read is the group's drills as an operator sees them.
func (f *drillFixture) read(groupID string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/dr-drills?groupId="+groupID, nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-KloudView-Subject", "operator")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// aDrillRecord is a drill that worked, as an agent would send it.
func aDrillRecord(nodeID string, started, finished time.Time) string {
	return fmt.Sprintf(`{
  "nodeId":%q,"groupId":"group-1",
  "record":{
    "drill":"ledger","tool":"pgbackrest","source":"ledger","copy":"20261229-120000F",
    "requestedBy":"operator","approvedBy":"approver",
    "startedAt":%q,"finishedAt":%q,"status":"passed","stage":"done",
    "seconds":{"prepare":1,"restore":600,"recover":120,"checks":10,"cleanup":5,"total":736},
    "dataBytes":26879201,"systemIdentifier":"7312345678901234567","serverVersion":"17.2",
    "pointLsn":"0/3000158","pointAt":%q,
    "checks":[
      {"check":"restore-succeeded","target":"ledger","passed":true,"detail":"pgbackrest said it succeeded; that the files are there, not that they open"},
      {"check":"isolated-from-production","target":"/var/lib/kv-drill","passed":true,"detail":"every setting read back on the command line"},
      {"check":"recovery-finished","target":"ledger","passed":true,"detail":"the cluster finished recovery"}
    ],
    "disabled":["archive_mode=off","listen_addresses=(empty)"],
    "cleanup":"removed","cleanupProof":"the drill directory was read back and holds nothing"
  }}`,
		nodeID, started.Format(time.RFC3339Nano), finished.Format(time.RFC3339Nano),
		finished.Add(-time.Minute).Format(time.RFC3339Nano))
}

func TestAHostReportsARestoreDrill(t *testing.T) {
	f := drillServer(t)
	now := time.Now().UTC()
	response := f.postDrill(aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now.Add(-time.Minute)))
	if response.Code != http.StatusAccepted {
		t.Fatalf("the server answered %d: %s", response.Code, response.Body.String())
	}
	var accepted struct {
		Accepted bool   `json:"accepted"`
		ID       string `json:"id"`
		Passed   bool   `json:"passed"`
		Note     string `json:"note"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if !accepted.Accepted || accepted.ID == "" {
		t.Fatalf("the drill was not filed: %s", response.Body.String())
	}
	if !accepted.Passed {
		t.Error("a drill whose every check passed and whose data was removed is not read as one that worked")
	}
	// Every acceptance says what a restore drill is not, because that is the
	// sentence everything downstream depends on being understood.
	for _, words := range []string{"제23조제10항", "not a recovery switchover drill"} {
		if !strings.Contains(accepted.Note, words) {
			t.Errorf("the acceptance does not say %q: %s", words, accepted.Note)
		}
	}
}

// The server decides where the drill ran, not the host. A host that said it
// was at the recovery site could claim a drill proved something it did not.
func TestTheServerDecidesWhetherADrillRanAtTheRecoverySite(t *testing.T) {
	f := drillServer(t)
	now := time.Now().UTC()
	// The record below claims nothing about a site at all.
	if response := f.postDrill(aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now)); response.Code != http.StatusAccepted {
		t.Fatalf("the server answered %d: %s", response.Code, response.Body.String())
	}
	recorder := f.read("group-1")
	if recorder.Code != http.StatusOK {
		t.Fatalf("reading the drills answered %d: %s", recorder.Code, recorder.Body.String())
	}
	var listed struct {
		Items []struct {
			Drill domain.DrillRecord `json:"drill"`
		} `json:"items"`
		Note string `json:"note"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("the group has %d drills, expected 1", len(listed.Items))
	}
	record := listed.Items[0].Drill
	if record.SiteID != "site-busan" || record.SiteName != "Busan" {
		t.Errorf("the drill is recorded at %q/%q, expected the node's own site", record.SiteID, record.SiteName)
	}
	if !record.OnRecoverySite {
		t.Error("a drill on a host at the group's recovery site is not recorded as one")
	}
	if record.NodeID != f.nodeID {
		t.Errorf("the drill names the host %q", record.NodeID)
	}
	if !strings.Contains(listed.Note, "switchover") {
		t.Errorf("the list does not say what a restore drill is not: %s", listed.Note)
	}
}

func TestADrillIsRefusedWhenItDoesNotBelongHere(t *testing.T) {
	f := drillServer(t)
	now := time.Now().UTC()
	good := aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now)
	for _, testCase := range []struct {
		name string
		body string
		code int
	}{
		{"a node this agent does not manage",
			strings.Replace(good, `"nodeId":"`+f.nodeID+`"`, `"nodeId":"node-somebody-elses"`, 1), http.StatusNotFound},
		{"a group that does not exist",
			strings.Replace(good, `"groupId":"group-1"`, `"groupId":"group-9"`, 1), http.StatusNotFound},
		{"a status nobody reads",
			strings.Replace(good, `"status":"passed"`, `"status":"splendid"`, 1), http.StatusBadRequest},
		{"a clean-up outcome nobody reads",
			strings.Replace(good, `"cleanup":"removed"`, `"cleanup":"probably"`, 1), http.StatusBadRequest},
		{"a drill that finished before it started",
			strings.Replace(good, `"finishedAt":"`+now.Format(time.RFC3339Nano)+`"`,
				`"finishedAt":"`+now.Add(-time.Hour).Format(time.RFC3339Nano)+`"`, 1), http.StatusBadRequest},
		{"a check that says nothing about what it proves",
			strings.Replace(good, `"detail":"the cluster finished recovery"`, `"detail":""`, 1), http.StatusBadRequest},
		{"a drill with no name",
			strings.Replace(good, `"drill":"ledger"`, `"drill":""`, 1), http.StatusBadRequest},
		{"a drill dated in the future",
			strings.Replace(good, `"startedAt":"`+now.Add(-20*time.Minute).Format(time.RFC3339Nano)+`"`,
				`"startedAt":"`+now.Add(48*time.Hour).Format(time.RFC3339Nano)+`"`, 1), http.StatusBadRequest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if response := f.postDrill(testCase.body); response.Code != testCase.code {
				t.Errorf("the server answered %d, expected %d: %s", response.Code, testCase.code, response.Body.String())
			}
		})
	}
}

// A host may not file a drill against a group it is no part of. Without this
// an agent could write a passing drill against any group on the server, which
// is the one lie that would turn a group green.
func TestAHostCannotFileADrillAgainstAGroupItIsNoPartOf(t *testing.T) {
	f := drillServer(t)
	f.memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-elsewhere", Name: "Somebody else's", PrimarySiteID: "site-seoul",
		ProfileID: domain.ProfileFinance, ProfileVersion: 1,
	})
	now := time.Now().UTC()
	body := strings.Replace(aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now),
		`"groupId":"group-1"`, `"groupId":"group-elsewhere"`, 1)
	response := f.postDrill(body)
	if response.Code != http.StatusForbidden {
		t.Fatalf("a host filed a drill against a group it is no part of: %d %s", response.Code, response.Body.String())
	}
}

// A drill that says it passed while one of its checks did not is not read as
// one that worked. The host's own word for it is not what decides.
func TestADrillWithAFailedCheckIsNotReadAsOneThatWorked(t *testing.T) {
	f := drillServer(t)
	now := time.Now().UTC()
	body := strings.Replace(aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now),
		`{"check":"recovery-finished","target":"ledger","passed":true`,
		`{"check":"recovery-finished","target":"ledger","passed":false`, 1)
	response := f.postDrill(body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("the server answered %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), `"passed":true`) {
		t.Errorf("a drill with a failed check is read as one that worked: %s", response.Body.String())
	}
}

// And the same for a drill that worked and left the data on the host. A drill
// that restored a bank's ledger and left it there is not one anybody should be
// told passed.
func TestADrillThatLeftTheDataBehindIsNotReadAsOneThatWorked(t *testing.T) {
	f := drillServer(t)
	now := time.Now().UTC()
	body := strings.Replace(aDrillRecord(f.nodeID, now.Add(-20*time.Minute), now),
		`"cleanup":"removed"`, `"cleanup":"failed"`, 1)
	response := f.postDrill(body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("the server answered %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), `"passed":true`) {
		t.Errorf("a drill that left customer data on a host is read as one that worked: %s", response.Body.String())
	}
}

// The whole path, once: a host files a drill, the judging pass reads it, and
// the group's own restore-test item stops saying nothing has been read back.
// Each half is tested on its own above and in the domain package; this is the
// join, which is where a wiring mistake would leave a product that records
// drills nobody's verdict reads.
func TestADrillArrivingChangesTheGroupsVerdict(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	f.judge()

	before, found := readinessFindingWithCode(f.readinessAs("admin")[0], "restore-test.not-recorded")
	if !found {
		t.Fatalf("a group with no drill does not say so: %v", findingCodes(f.readinessAs("admin")[0]))
	}
	if before.Verdict == domain.ReadinessReady {
		t.Fatal("a group nobody has read a copy of reads as ready")
	}

	now := time.Now().UTC()
	body := strings.NewReader(fmt.Sprintf(`{"nodeId":%q,"groupId":%q,"record":{
  "drill":"main","tool":"pgbackrest","source":"main","copy":"20261229-120000F",
  "requestedBy":"kim","approvedBy":"sujin",
  "startedAt":%q,"finishedAt":%q,"status":"passed","stage":"done",
  "seconds":{"restore":600,"recover":120,"total":730},
  "dataBytes":1073741824,"serverVersion":"16.2","pointLsn":"0/3000158","pointAt":%q,
  "checks":[{"check":"answers-a-query","target":"postgres","passed":true,
             "detail":"the restored cluster answered; not that every table in it is sound"}],
  "cleanup":"removed","cleanupProof":"the drill directory was read back and holds nothing"}}`,
		f.nodeA, group.ID, now.Add(-20*time.Minute).Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano), now.Add(-time.Minute).Format(time.RFC3339Nano)))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agentA.Agent.ID+"/drills", body)
	request.Header.Set("Authorization", "Bearer "+f.agentA.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("the drill was not filed: %d %s", recorder.Code, recorder.Body.String())
	}

	f.judge()
	after := f.readinessAs("admin")[0]
	if _, still := readinessFindingWithCode(after, "restore-test.not-recorded"); still {
		t.Errorf("after a drill was filed the group still says none has been: %v", findingCodes(after))
	}
	// The restore took 12 minutes against a 120 minute target, so nothing says
	// it is too slow either.
	if _, slow := readinessFindingWithCode(after, "restore-test.slower-than-the-target"); slow {
		t.Error("a 12 minute restore against a 120 minute target reads as too slow")
	}
	// It ran beside the primary, so the site-disaster event alone still says
	// nothing proves the copies can be read at the other site.
	if _, elsewhere := readinessFindingWithCode(after, "restore-test.primary-site-only"); !elsewhere {
		t.Errorf("a drill that only ran beside the primary is read as proving the recovery site: %v", findingCodes(after))
	}
}
