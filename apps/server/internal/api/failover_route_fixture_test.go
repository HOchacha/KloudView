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

// A disaster night, as the routes see it.
//
// One protection group over two sites, whose plan is runnable: the old primary
// can be held down by its own actuator, the standby declares the cluster the
// promote names and says it is connected, both hosts run an agent that records
// a step before it runs it, and the group has people who may declare. Every
// test below takes that group away from runnable in exactly one direction, so
// that what it refuses is the thing the test is about and not the fixture.
//
// The people are separate accounts holding one grant each, because the whole of
// this feature is that no single account carries a failover from the first word
// to the first fence.

const (
	// drPrimaryNode is the old primary: the server that could still be writing,
	// and the side a failover fences.
	drPrimaryNode = "node-pri"
	// drRecoveryNode carries the standby that would be promoted.
	drRecoveryNode = "node-rec"
	// drCluster is the declared PostgreSQL cluster on the recovery side, named
	// in the group's source, in the host's actuator declaration, and in the
	// promote step.
	drCluster = "ledger"
	// drService is the one member service of this group, on both sides.
	drService = "ledger-db.service"
	// drSystemIdentifier is the cluster's own identity, as the node reports it.
	// A promote names it so that it cannot run on a host that merely answered.
	drSystemIdentifier = "7312345678901234567"
	// drAddress is the one service address the recovery host declares, which is
	// what lets the plan write an address step at all.
	drAddress = "ledger-vip"
)

// The accounts. Each holds the grants its name says and no others, so a refusal
// in a test names the grant that is missing rather than an account that happens
// to carry everything.
const (
	// drDeclarer is on the group's list and may declare.
	drDeclarer = "han"
	// drApprover is on the list, may approve, and may start.
	drApprover = "seo"
	// drOutsider holds every grant and is on nobody's list.
	drOutsider = "oh"
	// drLeaver is on the list and has their account disabled mid-test.
	drLeaver = "nam"
	// drReader may only read the group.
	drReader = "pak"
	// drDeclareOnly holds declare and not approve-declaration; drApproveOnly
	// the reverse. Both are on the list.
	drDeclareOnly = "min"
	drApproveOnly = "yun"
	// drNoFence may create a run and may not cut a server's power.
	drNoFence = "cho"
	// drHalfScope may do everything, over the primary site alone.
	drHalfScope = "ryu"
)

// drFixture is that group, its two hosts, its people and a database to keep
// declarations and runs in.
type drFixture struct {
	t            *testing.T
	memory       *store.Memory
	server       *Server
	handler      http.Handler
	engine       *access.Engine
	protection   *store.MemoryProtection
	actuators    *store.MemoryActuatorDeclarations
	declarations *store.PostgresDeclarations
	runs         *store.PostgresRuns
	group        domain.ProtectionGroup
	seoul        string
	busan        string
}

func newDRFixture(t *testing.T) *drFixture {
	t.Helper()
	database, err := store.OpenPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)

	memory := store.NewMemory()
	engine := access.NewEngine()
	f := &drFixture{
		t: t, memory: memory, engine: engine,
		protection: store.NewMemoryProtection(), actuators: store.NewMemoryActuatorDeclarations(),
		declarations: database.Declarations(), runs: database.Runs(),
		seoul: "site-seoul", busan: "site-busan",
	}
	f.server = NewWithAccess(memory, engine, "test-token", "").
		WithProtection(f.protection).
		WithActuatorDeclarations(f.actuators).
		WithRunbookRuns(f.runs).
		WithDeclarations(f.declarations)
	f.handler = f.server.Handler()

	f.sites()
	f.nodes()
	f.people()
	f.theGroup()
	f.evidence()
	return f
}

// sites writes the two sites and puts one node in each. Which side a node is on
// is read from here and nowhere else, so a node in neither site is a node the
// plan refuses on rather than guesses about.
func (f *drFixture) sites() {
	f.t.Helper()
	f.memory.PutSite(domain.Site{ID: f.seoul, Name: "Seoul IDC", Role: domain.SitePrimary})
	f.memory.PutSite(domain.Site{ID: f.busan, Name: "Busan DR", Role: domain.SiteRecovery})
	if conflict, ok := f.memory.AssignSiteNodes(f.seoul, []string{drPrimaryNode}); !ok {
		f.t.Fatalf("the primary site would not take its node: %+v", conflict)
	}
	if conflict, ok := f.memory.AssignSiteNodes(f.busan, []string{drRecoveryNode}); !ok {
		f.t.Fatalf("the recovery site would not take its node: %+v", conflict)
	}
}

// nodes writes the two hosts, each with an agent that reports everything a
// failover needs of it, and puts each into a group whose path a scope can
// select on.
func (f *drFixture) nodes() {
	f.t.Helper()
	now := time.Now().UTC()
	for _, node := range []struct{ id, name, agent, group, path string }{
		{drPrimaryNode, "r1n10", "agent-pri", "grp-seoul", "seoul"},
		{drRecoveryNode, "r2n10", "agent-rec", "grp-busan", "busan"},
	} {
		f.memory.UpsertResource(domain.Resource{ID: node.id, Name: node.name, Type: domain.ResourceNode, AgentID: node.agent})
		f.memory.UpsertAgent(domain.Agent{
			ID: node.agent, NodeID: node.id, Hostname: node.name, Status: "online",
			Capabilities: []string{
				"inventory", "services", protectionCapability,
				domain.RunbookCapability, domain.RunbookSafeCapability, domain.ActuatorCapability,
			},
			LastSeenAt: now,
		})
		// A path of its own, so that a scope naming one site admits one node.
		// Both nodes need one: a node in no group carries the empty path, which
		// every scope that names no path admits.
		f.memory.PutGroup(domain.Group{ID: node.group, Name: node.path, Type: "site", Path: node.path})
		f.memory.PutMembership(domain.GroupMembership{ID: "member-" + node.id, GroupID: node.group, ResourceID: node.id})
	}
}

// people writes the accounts and binds each to the grants its name says.
func (f *drFixture) people() {
	f.t.Helper()
	// Every account's id is not its username, because that is what an account
	// made through the API looks like. A declarer list names ids and a session
	// carries a username, and a fixture whose two agreed could not see a check
	// that read one as the other.
	for id, username := range map[string]string{
		"user-101": drDeclarer, "user-102": drApprover, "user-103": drOutsider,
		"user-104": drLeaver, "user-105": drReader, "user-106": drDeclareOnly,
		"user-107": drApproveOnly, "user-108": drNoFence, "user-109": drHalfScope,
	} {
		f.memory.PutUser(domain.User{ID: id, Username: username, DisplayName: strings.ToUpper(username[:1]) + username[1:], Status: "active"})
	}

	read := access.Permission{Resource: protectionGroupResource, Action: "read"}
	declare := access.Permission{Resource: protectionGroupResource, Action: declarePermission}
	approve := access.Permission{Resource: protectionGroupResource, Action: approveDeclarationPermission}
	createRun := access.Permission{Resource: "runbook-runs", Action: "create"}
	readRun := access.Permission{Resource: "runbook-runs", Action: "read"}
	fence := access.Permission{Resource: powerFencingResource, Action: powerFencingFence}
	fenceRead := access.Permission{Resource: powerFencingResource, Action: powerFencingRead}
	everything := []access.Permission{read, declare, approve, createRun, readRun, fence, fenceRead,
		{Resource: "resources", Action: "read"}}

	f.engine.PutScope(access.Scope{ID: "scope-seoul", Name: "Seoul", Paths: []string{"", "seoul"}})
	f.role("role-dr-all", everything, drDeclarer, drApprover, drOutsider, drLeaver)
	f.role("role-dr-read", []access.Permission{read}, drReader)
	f.role("role-dr-declare", []access.Permission{read, declare}, drDeclareOnly)
	f.role("role-dr-approve", []access.Permission{read, approve}, drApproveOnly)
	// Somebody who may start a run and may not cut a server's power. The
	// procedure a failover generates holds a power fence, so this is the
	// account that proves a run is not a way round that grant.
	f.role("role-dr-no-fence", []access.Permission{read, declare, approve, createRun, readRun, fenceRead}, drNoFence)
	// And somebody who may do all of it over one site only.
	f.engine.PutRole(access.Role{ID: "role-dr-half", Name: "Half", Permissions: everything})
	f.engine.PutBinding(access.Binding{ID: "binding-" + drHalfScope, SubjectID: drHalfScope, RoleID: "role-dr-half", ScopeID: "scope-seoul"})
}

func (f *drFixture) role(id string, permissions []access.Permission, subjects ...string) {
	f.t.Helper()
	f.engine.PutRole(access.Role{ID: id, Name: id, Permissions: permissions})
	for _, subject := range subjects {
		f.engine.PutBinding(access.Binding{ID: "binding-" + id + "-" + subject, SubjectID: subject, RoleID: id, ScopeID: "scope-global"})
	}
}

// theGroup writes the protection group: one service on each side, the standby
// declared on the recovery node, and the people who may declare for it.
func (f *drFixture) theGroup() {
	f.t.Helper()
	rto, rpo := 120, 5
	f.group = f.memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "pg-ledger", Name: "Core banking", PrimarySiteID: f.seoul, RecoverySiteID: f.busan,
		ProfileID: "finance", ProfileVersion: 1, Tier: "core", RTOMinutes: &rto, RPOMinutes: &rpo,
		CoreBusinessFunction: true, Owner: domain.Principal{Kind: domain.PrincipalUser, ID: "user-101"},
		Declarers: []domain.Principal{
			{Kind: domain.PrincipalUser, ID: "user-101"}, {Kind: domain.PrincipalUser, ID: "user-102"},
			{Kind: domain.PrincipalUser, ID: "user-104"}, {Kind: domain.PrincipalUser, ID: "user-105"},
			{Kind: domain.PrincipalUser, ID: "user-106"}, {Kind: domain.PrincipalUser, ID: "user-107"},
			{Kind: domain.PrincipalUser, ID: "user-108"}, {Kind: domain.PrincipalUser, ID: "user-109"},
		},
		Sources: []domain.ProtectionSource{{
			ID: "src-ledger", Kind: domain.SourcePostgreSQLReplication, NodeID: drRecoveryNode,
			Name: drCluster, Paths: []string{"/var/lib/postgresql/16/ledger"}, RetentionDays: 28,
		}},
	})
	if conflict, ok := f.memory.AssignProtectionMembers(f.group.ID, []domain.ProtectionMember{
		{GroupID: f.group.ID, NodeID: drPrimaryNode, Service: drService, StartOrder: 1},
		{GroupID: f.group.ID, NodeID: drRecoveryNode, Service: drService, StartOrder: 1},
	}); !ok {
		f.t.Fatalf("the group would not take its members: %+v", conflict)
	}
}

// sourceKind changes what protects this group's data, which is what decides
// whether there is a promote this product will carry out at all.
func (f *drFixture) sourceKind(kind domain.ProtectionSourceKind) {
	f.t.Helper()
	group, ok := f.memory.ProtectionGroup(f.group.ID)
	if !ok {
		f.t.Fatal("the fixture's group is gone")
	}
	group.Sources[0].Kind = kind
	f.group = f.memory.PutProtectionGroup(group)
}

// evidence is what the two hosts say about themselves: what the old primary's
// actuator allows, what the standby's allows, and where the standby has got to.
func (f *drFixture) evidence() {
	f.t.Helper()
	f.holdDownAllowed(drPrimaryNode, true)
	f.promoteAllowed(drRecoveryNode, true)
	f.standbyBehind(120000)
	// A management controller is recorded for the old primary and nobody has
	// proven it. That is a warning and not a refusal, and it is what puts a
	// power fence into the procedure: without it the generated steps would hold
	// no power.fence at all and the grant that guards one would go untested.
	f.memory.PutPowerController(domain.PowerController{
		NodeID: drPrimaryNode, Kind: domain.ControllerRedfish, Address: "r1n10-bmc.example.com",
		Verify: domain.PowerVerifyPin, Pin: "sha256:" + strings.Repeat("ab", 32), CredentialRef: "bmc-r1n10",
	})
}

// holdDownAllowed says whether the old primary's host would hold its service
// down. It is the fence this group has, so turning it off is what makes the
// group one that cannot be fenced at all.
func (f *drFixture) holdDownAllowed(node string, allowed bool) {
	f.t.Helper()
	verbs := []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart}
	if allowed {
		verbs = append(verbs, domain.ActuatorVerbFence)
	}
	f.saveDeclaration(domain.ActuatorDeclaration{
		NodeID: node, State: domain.ActuatorDeclarationRead, Digest: "aaaaaaaaaaaaaaaa",
		Services: []domain.ActuatorService{{Unit: drService, Verbs: verbs, Hold: "mask"}},
		Clusters: []string{}, Addresses: []string{},
	})
}

// promoteAllowed says whether the standby's host would promote the cluster this
// group's source names, and declares the one service address the plan moves.
func (f *drFixture) promoteAllowed(node string, allowed bool) {
	f.t.Helper()
	clusters := []string{}
	if allowed {
		clusters = append(clusters, drCluster)
	}
	f.saveDeclaration(domain.ActuatorDeclaration{
		NodeID: node, State: domain.ActuatorDeclarationRead, Digest: "bbbbbbbbbbbbbbbb",
		Services:  []domain.ActuatorService{{Unit: drService, Verbs: []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart}}},
		Clusters:  clusters,
		Addresses: []string{drAddress},
	})
}

func (f *drFixture) saveDeclaration(declaration domain.ActuatorDeclaration) {
	f.t.Helper()
	now := time.Now().UTC()
	declaration.ObservedAt, declaration.ReceivedAt = now, now
	if _, err := f.actuators.SaveActuatorDeclaration(context.Background(), declaration); err != nil {
		f.t.Fatal(err)
	}
}

// standbyBehind writes the recovery side's evidence: a connected standby whose
// last replayed transaction was this many milliseconds ago, which is where the
// loss figure an approver has to acknowledge comes from.
func (f *drFixture) standbyBehind(ageMS int64) {
	f.t.Helper()
	f.putReport(f.standbyReport(&ageMS, true))
}

// standbyCutOff writes a standby that is not connected to its primary. Nothing
// waiting to be replayed then means nobody is sending rather than nothing is
// left, so how much would be lost cannot be known.
func (f *drFixture) standbyCutOff() {
	f.t.Helper()
	f.putReport(f.standbyReport(nil, false))
}

func (f *drFixture) standbyReport(ageMS *int64, connected bool) domain.ProtectionReport {
	f.t.Helper()
	now := time.Now().UTC()
	return domain.ProtectionReport{
		Schema: 1, ObservedAt: now,
		Declaration: domain.ProtectionDeclaration{Path: "/etc/kloudview/protection.json", State: "read", Sources: 1},
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: drCluster, Source: "/var/run/postgresql:5432", ObservedAt: now, State: domain.ProtectionRead,
			},
			Engine: domain.ProtectionEnginePostgreSQL,
			Cluster: &domain.ProtectionCluster{
				Role: domain.ProtectionRoleStandby, SystemIdentifier: drSystemIdentifier,
				TimelineID: 3, Version: "16.4", DatabaseName: "ledger",
				Standby: &domain.ProtectionStandby{
					LastTransactionReplayAgeMS: ageMS,
					Upstream:                   domain.ProtectionUpstream{Configured: true, Connected: connected},
				},
			},
		}},
		Backups: []domain.ProtectionBackup{},
	}
}

func (f *drFixture) putReport(report domain.ProtectionReport) {
	f.t.Helper()
	now := time.Now().UTC()
	if _, err := f.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: drRecoveryNode, AgentID: "agent-rec", ObservedAt: now, ReceivedAt: now,
		Signature: domain.ProtectionSignature(report), Since: now, Report: report,
	}); err != nil {
		f.t.Fatal(err)
	}
}

// ---- asking ----

func (f *drFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// declarePath and the rest are the routes themselves, written once.
func (f *drFixture) declarePath() string {
	return "/api/v1/protection-groups/" + f.group.ID + "/declarations"
}

func (f *drFixture) planPath(kind string) string {
	path := "/api/v1/protection-groups/" + f.group.ID + "/failover-plan"
	if kind != "" {
		path += "?kind=" + kind
	}
	return path
}

func (f *drFixture) failoverPath() string {
	return "/api/v1/protection-groups/" + f.group.ID + "/failover"
}

// declareAs declares and insists it was taken, answering with the declaration.
func (f *drFixture) declareAs(subject, event string, drill bool) declarationBody {
	f.t.Helper()
	got := f.as(subject, http.MethodPost, f.declarePath(), fmt.Sprintf(
		`{"event":%q,"observed":"r1n10 stopped answering at 02:11 and its console is dark","why":%q,"drill":%t}`,
		event, "the ledger is this bank's core banking function", drill))
	if got.Code != http.StatusCreated {
		f.t.Fatalf("declaring as %s = %d %s", subject, got.Code, got.Body.String())
	}
	return decodeDeclaration(f.t, got.Body.Bytes())
}

// declared is the ordinary case: han declares a lost server, for real.
func (f *drFixture) declared() declarationBody {
	f.t.Helper()
	return f.declareAs(drDeclarer, domain.EventServerLost, false)
}

// approveAs approves with a loss figure, answering with the raw response so a
// test can read a refusal.
func (f *drFixture) approveAs(subject, id string, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as(subject, http.MethodPost, "/api/v1/disaster-declarations/"+id+"/approve", body)
}

// approved takes a declaration through its second person and answers with it.
func (f *drFixture) approved(declaration declarationBody) declarationBody {
	f.t.Helper()
	got := f.approveAs(drApprover, declaration.ID, acknowledging(declaration, "I read the evidence and agree"))
	if got.Code != http.StatusOK {
		f.t.Fatalf("approving = %d %s", got.Code, got.Body.String())
	}
	return decodeDeclaration(f.t, got.Body.Bytes())
}

// acknowledging is an approval naming the loss figure the declaration itself
// reports, which is the figure the page would have shown.
func acknowledging(declaration declarationBody, why string) string {
	seconds := -1
	if declaration.Loss.Known && declaration.Loss.WorstBehindSeconds != nil {
		seconds = *declaration.Loss.WorstBehindSeconds
	}
	return fmt.Sprintf(`{"why":%q,"acknowledgedLossSeconds":%d}`, why, seconds)
}

// startAs asks for the failover a declaration authorises. It gives no reason of
// its own, which is what a console does: the route then writes the product's own
// words, and those are where a run says whether it is a drill.
func (f *drFixture) startAs(subject, declarationID, kind, fingerprint string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as(subject, http.MethodPost, f.failoverPath(), fmt.Sprintf(
		`{"declarationId":%q,"kind":%q,"planFingerprint":%q}`,
		declarationID, kind, fingerprint))
}

// plan reads the plan and insists it was answered.
func (f *drFixture) plan(subject, kind string) failoverPlanBody {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, f.planPath(kind), "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("reading the %s plan as %s = %d %s", kind, subject, got.Code, got.Body.String())
	}
	return decodePlan(f.t, got.Body.Bytes())
}

// fingerprint is the procedure the plan currently holds, as the start route
// would be given it.
func (f *drFixture) fingerprint() string {
	f.t.Helper()
	return domain.StepsFingerprint(f.plan(drApprover, "").Procedure)
}

// stored reads a declaration back out of the database, past the routes.
func (f *drFixture) stored(id string) domain.DisasterDeclaration {
	f.t.Helper()
	declaration, found, err := f.declarations.Declaration(context.Background(), id)
	if err != nil || !found {
		f.t.Fatalf("reading %s back: found=%v err=%v", id, found, err)
	}
	return declaration
}

// write puts a declaration back as it stands, which is how a test moves a
// window or marks that a host has been touched: both are things the night does
// to a record and neither has a route.
func (f *drFixture) write(declaration domain.DisasterDeclaration) {
	f.t.Helper()
	previous := declaration.UpdatedAt
	declaration.UpdatedAt = previous.Add(time.Millisecond)
	if err := f.declarations.SaveDeclaration(context.Background(), declaration, previous); err != nil {
		f.t.Fatal(err)
	}
}

// ran out moves a declaration's window into the past, leaving everything else
// as it was.
func (f *drFixture) ranOut(id string) {
	f.t.Helper()
	declaration := f.stored(id)
	declaration.ExpiresAt = time.Now().UTC().Add(-time.Minute)
	f.write(declaration)
}

// runs is every run this server holds.
func (f *drFixture) runCount() int {
	f.t.Helper()
	runs, err := f.runs.ListRuns(context.Background(), 50)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(runs)
}

// declarationCount is every declaration this server holds, of any status.
func (f *drFixture) declarationCount() int {
	f.t.Helper()
	declarations, err := f.declarations.ListDeclarations(context.Background(), "", 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(declarations)
}

// auditOf is every audit record of one action.
func (f *drFixture) auditOf(action string) []domain.AuditEvent {
	f.t.Helper()
	events := []domain.AuditEvent{}
	for _, event := range f.memory.Audit() {
		if event.Action == action {
			events = append(events, event)
		}
	}
	return events
}

// ---- reading the answers ----

func decodeDeclaration(t *testing.T, body []byte) declarationBody {
	t.Helper()
	var declaration declarationBody
	if err := json.Unmarshal(body, &declaration); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return declaration
}

func decodePlan(t *testing.T, body []byte) failoverPlanBody {
	t.Helper()
	var plan failoverPlanBody
	if err := json.Unmarshal(body, &plan); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return plan
}

func decodeRunView(t *testing.T, body []byte) runView {
	t.Helper()
	var view runView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return view
}

// gapNamed finds one gap of a plan by its code.
func gapNamed(plan failoverPlanBody, code string) (domain.FailoverGap, bool) {
	for _, gap := range plan.Gaps {
		if gap.Code == code {
			return gap, true
		}
	}
	return domain.FailoverGap{}, false
}

// saysAll fails unless the body names every one of these, so a refusal is held
// to saying what is wrong and what to do rather than only to its status code.
func saysAll(t *testing.T, what string, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(strings.ToLower(body), strings.ToLower(want)) {
			t.Fatalf("%s does not say %q: %s", what, want, body)
		}
	}
}

// runID is the run one declaration authorised, read from the database.
func (f *drFixture) runID(declarationID string) string {
	f.t.Helper()
	id := f.stored(declarationID).RunID
	if id == "" {
		f.t.Fatalf("declaration %s names no run", declarationID)
	}
	return id
}

// finishRun puts a run into a status that is not live and then lets the server
// see it, which is what happens when the last step of a procedure lands: the
// engine saves the move, comes round again, finds the run finished and stops.
func (f *drFixture) finishRun(runID, status string) {
	f.t.Helper()
	ctx := context.Background()
	run, found, err := f.runs.Run(ctx, runID)
	if err != nil || !found {
		f.t.Fatalf("reading run %s: found=%v err=%v", runID, found, err)
	}
	expected := run.UpdatedAt
	run.Status = status
	run.UpdatedAt = expected.Add(time.Millisecond)
	if err := f.runs.SaveRun(ctx, run, expected, nil, nil); err != nil {
		f.t.Fatal(err)
	}
	f.server.advanceRun(ctx, runID)
}

// putReportFor stores a protection report against a chosen node, which is how a
// test says the way home exists: after a hand rebuild it is the old primary
// that reports itself a standby, of the side that took over.
func (f *drFixture) putReportFor(node, agentID string, report domain.ProtectionReport) {
	f.t.Helper()
	now := time.Now().UTC()
	if _, err := f.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: node, AgentID: agentID, ObservedAt: now, ReceivedAt: now,
		Signature: domain.ProtectionSignature(report), Since: now, Report: report,
	}); err != nil {
		f.t.Fatal(err)
	}
}

// wayHome is the world after a failover and a hand rebuild: the recovery side
// is serving and can be held down, and the old primary is back as a standby of
// it and would promote. Everything a failback needs and nothing it does not.
func (f *drFixture) wayHome() {
	f.t.Helper()
	// The side now serving has to be stoppable, or there is no failback for
	// the same reason there is no failover without a fence.
	f.saveDeclaration(domain.ActuatorDeclaration{
		NodeID: drRecoveryNode, State: domain.ActuatorDeclarationRead, Digest: "cccccccccccccccc",
		Services: []domain.ActuatorService{{
			Unit: drService,
			Verbs: []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart,
				domain.ActuatorVerbFence},
			Hold: "mask",
		}},
		Clusters:  []string{drCluster},
		Addresses: []string{drAddress},
	})
	// And the old primary has to be able to take the cluster back.
	f.saveDeclaration(domain.ActuatorDeclaration{
		NodeID: drPrimaryNode, State: domain.ActuatorDeclarationRead, Digest: "dddddddddddddddd",
		Services: []domain.ActuatorService{{
			Unit: drService,
			Verbs: []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart,
				domain.ActuatorVerbFence},
			Hold: "mask",
		}},
		Clusters:  []string{drCluster},
		Addresses: []string{drAddress},
	})
	// The group's source says where the copy of its data is, and after the
	// rebuild the copy is on the old primary. Nothing moves this by itself:
	// somebody has to say that the thing being replicated is now over there,
	// the same hand that did the rebuild.
	group, ok := f.memory.ProtectionGroup(f.group.ID)
	if !ok {
		f.t.Fatal("the fixture's group is gone")
	}
	group.Sources[0].NodeID = drPrimaryNode
	f.group = f.memory.PutProtectionGroup(group)

	behind := int64(0)
	f.putReportFor(drPrimaryNode, "agent-pri", f.standbyReport(&behind, true))
	f.servingFromBusan(0)
}

// servingFromBusan is the side being left saying it is the primary, and how
// much of what it has written its one standby has not stored.
func (f *drFixture) servingFromBusan(unstored int64) {
	f.t.Helper()
	report := f.standbyReport(nil, true)
	cluster := report.Databases[0].Cluster
	cluster.Role, cluster.Standby = domain.ProtectionRolePrimary, nil
	cluster.Primary = &domain.ProtectionPrimary{Standbys: []domain.ProtectionReplica{{
		ApplicationName: "r1n10", State: "streaming", SyncState: "async", FlushBehindBytes: &unstored,
	}}}
	f.putReport(report)
}
