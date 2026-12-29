package api

import (
	"context"
	"encoding/json"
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

// A restore drill restores real customer data onto a host. 전자금융감독규정
// 제13조제1항제8호 forbids using customer information in a test; 제13조제1항제7호
// of the same article obliges the institution to verify its backups. Whether a
// drill is the first or the second is the customer's reading of the rule and
// their regulator's, and this product does not decide it -- it asks, before
// the data is on the host, and keeps the answer.
//
// These tests are about the asking and the keeping. None of them is about
// whether an answer is a good one: nothing in this product reads one.

// customerDataServer is a server holding one group on the given profile, one
// node, and a procedure that starts a drill on that group.
func customerDataServer(t *testing.T, profileID string) (http.Handler, *store.Memory) {
	t.Helper()
	// A run is kept in the database, and these are about what happens before
	// one is created, so the route has to be the real one.
	database, err := store.OpenPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	memory := store.NewMemory()
	memory.UpsertAgent(domain.Agent{ID: "agent-1", Hostname: "node-1", NodeID: "node-1", Status: "online",
		Capabilities: []string{domain.RunbookCapability, "runbook_safe", domain.ActuatorCapability},
		LastSeenAt:   time.Now().UTC()})
	memory.UpsertResource(domain.Resource{ID: "node-1", Name: "node-1", Type: domain.ResourceNode, AgentID: "agent-1"})
	memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-core-banking", Name: "Core banking", PrimarySiteID: "site-seoul", ProfileID: profileID,
	})
	memory.PutRunbook(domain.Runbook{ID: "drill", Name: "restore drill", Risk: "high",
		Steps: []domain.RunbookStep{
			{Name: "let a person decide", Kind: domain.RunStepApproval},
			drillActionStep(),
		}})
	engine := access.NewEngine()
	engine.PutScope(access.Scope{ID: "everything", Paths: []string{"*"}})
	engine.PutRole(access.Role{ID: "boss", Permissions: []access.Permission{{Resource: "*", Action: "*"}}})
	engine.PutBinding(access.Binding{ID: "b", SubjectID: "operator", RoleID: "boss", ScopeID: "everything"})
	return NewWithAccess(memory, engine, "test-token", "").WithRunbookRuns(database.Runs()).Handler(), memory
}

func customerDataPost(t *testing.T, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-KloudView-Subject", "operator")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

// The refusal carries the rule itself rather than a reference to it. An
// operator who is told only that a field is required goes looking for the
// rule; the point of asking is that they read it first.
func TestADrillOnAFinanceGroupIsRefusedUntilSomebodyRecordsWhyItIsAllowed(t *testing.T) {
	handler, _ := customerDataServer(t, domain.ProfileFinance)
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs",
		`{"runbookId":"drill","targetIds":["node-1"],"reason":"the monthly verification"}`)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("a drill on a finance group was asked for with nothing recorded: %d %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, want := range []string{
		"제13조제1항제8호",         // the rule that forbids it
		"제13조제1항제7호",         // the rule that obliges the verification
		"KloudView does not", // and that this product does not decide between them
		"corporate customer", // the first exception, in plain words
		"converted",          // the second
		"in your own words",  // what is being asked for
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the refusal does not say %q: %s", want, body)
		}
	}
}

// The same request with the basis recorded is accepted, and nothing here reads
// what was written: a product that graded the answer would be deciding the
// question it has just said is not its to decide.
func TestADrillOnAFinanceGroupRunsOnceTheBasisIsRecorded(t *testing.T) {
	handler, _ := customerDataServer(t, domain.ProfileFinance)
	const basis = "이사회 승인 2026-12-01, 금융감독원 질의회신 2026-11-20에 따라 제13조제1항제7호 검증으로 수행"
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs",
		`{"runbookId":"drill","targetIds":["node-1"],"reason":"the monthly verification",`+
			`"customerDataBasis":`+quoteJSON(basis)+`}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("a drill with a recorded basis was refused: %d %s", recorder.Code, recorder.Body.String())
	}
	var run map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &run); err != nil {
		t.Fatalf("the run could not be read back: %v", err)
	}
	if run["customerDataBasis"] != basis {
		t.Errorf("the run does not carry what was recorded, word for word: %v", run["customerDataBasis"])
	}
}

// A group that pinned another profile is not asked. 전자금융감독규정 binds the
// institutions it names and nobody else, which is the rule every other
// citation in this product follows.
func TestADrillOnAGroupOutsideTheFinanceProfileIsNotAskedForABasis(t *testing.T) {
	handler, _ := customerDataServer(t, domain.ProfileGeneral)
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs",
		`{"runbookId":"drill","targetIds":["node-1"],"reason":"the monthly verification"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("a drill on a group the rule does not speak to was refused: %d %s", recorder.Code, recorder.Body.String())
	}
}

// The dry run is where the rule is read: the console calls it to show what a
// procedure would do, so the rule and the question are on the screen before
// anybody asks for the drill at all.
func TestTheDryRunShowsTheRuleBeforeADrillIsAskedFor(t *testing.T) {
	handler, _ := customerDataServer(t, domain.ProfileFinance)
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs/plan",
		`{"runbookId":"drill","targetIds":["node-1"]}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("the dry run answered %d: %s", recorder.Code, recorder.Body.String())
	}
	var plan struct {
		Refusals []struct{ Limit, Reason string } `json:"refusals"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &plan); err != nil {
		t.Fatalf("the plan could not be read: %v", err)
	}
	found := ""
	for _, refusal := range plan.Refusals {
		if refusal.Limit == "drill_customer_data" {
			found = refusal.Reason
		}
	}
	if found == "" {
		t.Fatalf("the dry run of a drill on a finance group said nothing about customer data: %s", recorder.Body.String())
	}
	if !strings.Contains(found, "제13조제1항제8호") || !strings.Contains(found, "Core banking") {
		t.Errorf("the dry run's refusal does not name the rule and the group: %s", found)
	}
}

// A drill writes a copy of real customer data onto a host. If nothing here can
// say which rules the group it is evidence about is held to, the answer is not
// to assume the lenient ones.
func TestADrillAboutAGroupThisServerDoesNotKnowIsRefused(t *testing.T) {
	handler, memory := customerDataServer(t, domain.ProfileFinance)
	memory.PutRunbook(domain.Runbook{ID: "drill", Name: "restore drill", Risk: "high",
		Steps: []domain.RunbookStep{
			{Name: "let a person decide", Kind: domain.RunStepApproval},
			{Name: "restore the copy", Operation: "drill.start",
				Parameters: map[string]string{"drill": "ledger-restore", "group": "group-nobody-has"}},
		}})
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs",
		`{"runbookId":"drill","targetIds":["node-1"],"reason":"r","customerDataBasis":"b"}`)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("a drill about a group this server does not know was asked for: %d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "group-nobody-has") {
		t.Errorf("the refusal does not name the group: %s", recorder.Body.String())
	}
}

// What the rule says is not decided by this product, and neither is what a
// basis has to contain. The one thing checked is its length, because it
// travels into a record and an audit entry.
func TestARecordedBasisLongerThanTheRecordHoldsIsRefused(t *testing.T) {
	handler, _ := customerDataServer(t, domain.ProfileFinance)
	long := strings.Repeat("a", domain.MaxDrillCustomerDataBasis+1)
	recorder := customerDataPost(t, handler, "/api/v1/runbook-runs",
		`{"runbookId":"drill","targetIds":["node-1"],"reason":"r","customerDataBasis":"`+long+`"}`)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("a basis longer than the record holds was accepted: %d", recorder.Code)
	}
}

// The question is worth nothing if the answer is not kept beside the thing it
// allowed. It goes on the run's own record of why it was asked for, which is
// what the audit entry and the timeline are built from.
func TestWhatWasRecordedTravelsWithTheRun(t *testing.T) {
	run := domain.RunbookRun{Reason: "the monthly verification", CustomerDataBasis: "board minute 2026-12-01"}
	evidence := runRequestedEvidence(run)
	for _, want := range []string{"the monthly verification", "board minute 2026-12-01", domain.DrillCustomerDataArticle} {
		if !strings.Contains(evidence, want) {
			t.Errorf("the record of the request does not carry %q: %s", want, evidence)
		}
	}
	// A run nobody was asked about reads as its reason and nothing else.
	if plain := runRequestedEvidence(domain.RunbookRun{Reason: "a restart"}); plain != "a restart" {
		t.Errorf("a run with no basis recorded carries %q", plain)
	}
}

// Nothing in the product reads a basis, so nothing in the product can be
// confused by one. What it does do is tell a reader of the record apart: a
// drill with no basis on a group that was never asked is not the same thing as
// a drill with no basis on a group that was.
func TestOnlyAGroupThatIsAskedIsSaidToNeedOne(t *testing.T) {
	if !domain.DrillCustomerDataBasisRequired(domain.ProfileFinance) {
		t.Error("a group following the finance profile is not asked for a basis")
	}
	if domain.DrillCustomerDataBasisRequired(domain.ProfileGeneral) {
		t.Error("a group following the general profile is asked for one")
	}
	if domain.DrillCustomerDataBasisRefusal(domain.ProfileFinance, "   ") == "" {
		t.Error("a basis of nothing but spaces counted as one")
	}
}

// The group the question is asked about is read off the procedure's own drill
// steps, which is what makes it possible to ask before the run starts rather
// than once the data is on the host.
func TestTheGroupsADrillIsAboutAreReadOffTheProcedure(t *testing.T) {
	steps := []domain.RunbookStep{
		{Name: "approve", Kind: domain.RunStepApproval},
		{Name: "one", Operation: "drill.start", Parameters: map[string]string{"drill": "a", "group": "g1"}},
		{Name: "again", Operation: "drill.start", Parameters: map[string]string{"drill": "b", "group": "g1"}},
		{Name: "two", Operation: "drill.start", Parameters: map[string]string{"drill": "c", "group": "g2"}},
		// A status reads a record and touches nothing, so it is not asked about.
		{Name: "read", Operation: "drill.status", Parameters: map[string]string{"drill": "c", "group": "g3"}},
		{Name: "restart", Operation: "service.restart", Parameters: map[string]string{"service": "pg"}},
	}
	groups := domain.DrillGroupsInProcedure(steps)
	if len(groups) != 2 || groups[0] != "g1" || groups[1] != "g2" {
		t.Errorf("the groups a procedure's drills are about read as %v", groups)
	}
}

// quoteJSON is the shortest honest way to put a Korean sentence in a request
// body in a test.
func quoteJSON(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}
