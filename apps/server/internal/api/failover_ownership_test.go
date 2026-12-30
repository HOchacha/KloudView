package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The ways round "never two writers" that reading the run alone cannot see.
//
// WriteRefusedByRecord holds a run to the list the group gave it and to the
// nodes its own fence steps aimed at. Both are things the run says about
// itself. A hand-written procedure, a run that names no group, a one-off
// operation and a batch all say whatever their author wanted them to say, and
// every test here is one of those saying something false.
//
// What closes them is that the server derives, from its own records, which
// protection group the cluster, the address, the traffic or the unit belongs
// to, and who else could still be writing it. A run is held to that answer
// whatever it says about itself.

// ownershipFixture is two nodes with one PostgreSQL cluster between them --
// engineNode the live primary, ownershipStandby the standby -- and a third
// node, ownershipBystander, that has nothing to do with either and is there to
// be fenced in the attacker's place.
type ownershipFixture struct {
	*engineFixture
	groupID string
}

const (
	ownershipStandby   = "node-02"
	ownershipBystander = "node-03"
	// ledgerIdentity is the cluster's own identity, which both the primary's
	// and the standby's readings carry, and which a promote step names.
	ledgerIdentity = "7312345678901234567"
)

func newOwnershipFixture(t *testing.T) *ownershipFixture {
	t.Helper()
	f := newEngineFixture(t, fullCapabilities()...)
	f.secondNode(ownershipStandby, "agent-02")
	f.secondNode(ownershipBystander, "agent-03")
	f.memory.PutSite(domain.Site{ID: "site-seoul", Name: "Seoul", Role: domain.SitePrimary})
	f.memory.PutSite(domain.Site{ID: "site-busan", Name: "Busan", Role: domain.SiteRecovery})
	if _, ok := f.memory.AssignSiteNodes("site-seoul", []string{engineNode}); !ok {
		t.Fatal("the primary site would not take its node")
	}
	if _, ok := f.memory.AssignSiteNodes("site-busan", []string{ownershipStandby}); !ok {
		t.Fatal("the recovery site would not take its node")
	}
	rpo := 5
	group := f.memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-ledger", Name: "Ledger",
		PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
		ProfileID: "finance", Tier: "core", RPOMinutes: &rpo,
		Owner: domain.Principal{Kind: "user", ID: "kim"},
		Sources: []domain.ProtectionSource{
			{ID: "source-primary", Kind: domain.SourcePostgreSQLReplication, NodeID: engineNode, Name: "ledger"},
			{ID: "source-standby", Kind: domain.SourcePostgreSQLReplication, NodeID: ownershipStandby, Name: "ledger"},
		},
	})
	if _, ok := f.memory.AssignProtectionMembers(group.ID, []domain.ProtectionMember{
		{NodeID: engineNode, Service: "ledger-db.service", StartOrder: 1},
		{NodeID: ownershipStandby, Service: "ledger-db.service", StartOrder: 1},
	}); !ok {
		t.Fatal("the group would not take its members")
	}
	fixture := &ownershipFixture{engineFixture: f, groupID: group.ID}
	fixture.reportCluster(engineNode, "agent-01", "primary")
	fixture.reportCluster(ownershipStandby, "agent-02", "standby")
	return fixture
}

// reportCluster is one node's protection report saying what its copy of the
// ledger is: the primary that accepts writes, or a standby that does not.
func (f *ownershipFixture) reportCluster(nodeID, agentID, role string) {
	f.t.Helper()
	now := time.Now().UTC()
	cluster := &domain.ProtectionCluster{
		Role: role, SystemIdentifier: ledgerIdentity, DatabaseName: "ledger", TimelineID: 1,
	}
	if role == "standby" {
		pending := int64(0)
		cluster.Standby = &domain.ProtectionStandby{
			ReceiveLSN: "0/3000000", ReplayLSN: "0/3000000", PendingReplayBytes: &pending,
			Upstream: domain.ProtectionUpstream{Configured: true, Connected: true},
		}
	}
	report := domain.ProtectionReport{
		Schema: 1, ObservedAt: now,
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: "ledger", Source: "/var/run/postgresql:5432", ObservedAt: now, State: domain.ProtectionRead,
			},
			Engine: domain.ProtectionEnginePostgreSQL, Cluster: cluster,
		}},
	}
	if _, err := f.server.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: nodeID, AgentID: agentID, ObservedAt: now, ReceivedAt: now, Since: now,
		Signature: fmt.Sprintf("sig-%s-%d", nodeID, time.Now().UnixNano()), Report: report,
	}); err != nil {
		f.t.Fatal(err)
	}
}

// declareAddress is what one host's privileged helper says it would do: the
// units, the clusters and the one service address it may move.
func (f *ownershipFixture) declareAddress(nodeID, address string) {
	f.t.Helper()
	if _, err := f.server.actuatorDeclarations.SaveActuatorDeclaration(context.Background(), domain.ActuatorDeclaration{
		NodeID: nodeID, State: "read", Digest: "digest-" + nodeID,
		Services:   []domain.ActuatorService{{Unit: "ledger-db.service", Verbs: []string{"fence", "start"}}},
		Clusters:   []string{"ledger"},
		Addresses:  []string{address},
		ObservedAt: time.Now().UTC(), ReceivedAt: time.Now().UTC(),
	}); err != nil {
		f.t.Fatal(err)
	}
}

// promoteOn is a promote of the ledger on one named node.
func promoteOn(node string) string {
	return fmt.Sprintf(`{"name":"Promote the standby","targetId":%q,"operation":"postgres.promote",`+
		`"parameters":{"cluster":"ledger","systemIdentifier":%q}}`, node, ledgerIdentity)
}

// fenceOn is a service fence aimed at one named node.
func fenceOn(node string) string {
	return fmt.Sprintf(`{"name":"Hold %s down","targetId":%q,"operation":"service.fence",`+
		`"parameters":{"service":"ledger-db.service"}}`, node, node)
}

// attestedOn is two people's word about one named node.
func attestedOn(node string) string {
	return fmt.Sprintf(`{"name":"Two people look at %s","targetId":%q,"kind":"server","operation":"fence.attested"}`, node, node)
}

// addressOn is an address move on one named node.
func addressOn(node, address string) string {
	return fmt.Sprintf(`{"name":"Add the address on %s","targetId":%q,"operation":"vip.add",`+
		`"parameters":{"vip":%q}}`, node, node, address)
}

// startOn is a start of the group's own unit on one named node.
func startOn(node string) string {
	return fmt.Sprintf(`{"name":"Start the ledger on %s","targetId":%q,"operation":"service.start",`+
		`"parameters":{"service":"ledger-db.service"}}`, node, node)
}

// runSteps stores a procedure, starts it against the named nodes and answers
// with the run. The procedure goes through the API, so it has passed every
// check a stored procedure passes.
func (f *ownershipFixture) runSteps(t *testing.T, steps []string, targets ...string) runView {
	t.Helper()
	code, raw := f.saveProcedure("high", steps...)
	if code != http.StatusCreated {
		t.Fatalf("storing the procedure -> %d: %s", code, raw)
	}
	id := idOf(t, raw)
	startCode, refusals := f.startRefusals(id, targets...)
	if startCode != http.StatusCreated {
		t.Fatalf("starting it -> %d: %+v", startCode, refusals)
	}
	return f.latestRun()
}

func idOf(t *testing.T, raw string) string {
	t.Helper()
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body.ID == "" {
		t.Fatalf("no id in %s", raw)
	}
	return body.ID
}

// ---- 1. a run that names no group ----

// The attack this whole file exists for. The procedure is beyond reproach read
// as a procedure: a person approves, a fence settles, and only then is anything
// promoted. What it fences is a server that has nothing to do with the ledger,
// and what it promotes is the ledger's standby while the ledger's primary is up
// and accepting writes on another host. Read as a run, every rule passes.
//
// It is refused because the server knows, from its own records, that the ledger
// belongs to a protection group and that engineNode reports a primary of it.
func TestAPromoteOfAnotherGroupsClusterBehindAnUnrelatedFenceIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, fenceOn(ownershipBystander), promoteOn(ownershipStandby)},
		engineNode, ownershipStandby, ownershipBystander)
	f.approve(run.ID)
	f.answerOn(ownershipBystander, run, 1, "succeeded", "the service is held down and proven", "")

	promote := f.read(run.ID).Steps[2]
	if promote.OperationID != "" {
		t.Fatalf("the promote was sent to the host while the ledger's primary was up: %+v", promote)
	}
	if promote.Status != domain.RunStepUnknown {
		t.Fatalf("the promote is %s, and nothing fenced the server that holds the ledger: %+v", promote.Status, promote)
	}
	for _, want := range []string{"Ledger", "not that group's failover"} {
		if !strings.Contains(promote.Error, want) {
			t.Fatalf("the refusal does not say %q: %s", want, promote.Error)
		}
	}
}

// Even with the right server fenced, a run that names no group may not promote
// a group's cluster. A failover of a group is declared and approved for that
// group; a procedure that reaches the same end by another road is a recovery
// with nobody's name on it.
func TestAPromoteOfAGroupsClusterOutsideItsFailoverIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, attestedOn(engineNode), promoteOn(ownershipStandby)},
		engineNode, ownershipStandby)
	f.approve(run.ID)
	for _, who := range []string{"alice", "bob"} {
		body := fmt.Sprintf(`{"nodeId":%q,"state":"off","method":"pdu","checked":"outlet 14 reads 0 W"}`, engineNode)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	f.server.advanceRun(context.Background(), run.ID)

	promote := f.read(run.ID).Steps[2]
	if promote.OperationID != "" {
		t.Fatalf("a group's cluster was promoted by a run that names no group: %+v", promote)
	}
	for _, want := range []string{"Ledger", "declares", "approves"} {
		if !strings.Contains(promote.Error, want) {
			t.Fatalf("the refusal does not say %q: %s", want, promote.Error)
		}
	}
}

// ---- 2. the address ----

// Two hosts declare an address of the same name, which is how a service address
// is declared: one on each side. Adding it on the recovery side while the other
// host is up and holding it is how two hosts answer for one address.
func TestAnAddressMoveWhileAnotherHostHoldsItIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	f.declareAddress(engineNode, "ledger-vip")
	f.declareAddress(ownershipStandby, "ledger-vip")
	run := f.runSteps(t, []string{stepApprove, fenceOn(ownershipBystander), addressOn(ownershipStandby, "ledger-vip")},
		engineNode, ownershipStandby, ownershipBystander)
	f.approve(run.ID)
	f.answerOn(ownershipBystander, run, 1, "succeeded", "the service is held down and proven", "")

	move := f.read(run.ID).Steps[2]
	if move.OperationID != "" {
		t.Fatalf("the address was added while another host declares it: %+v", move)
	}
	if !strings.Contains(move.Error, "Ledger") {
		t.Fatalf("the refusal does not name the group the address belongs to: %s", move.Error)
	}
}

// ---- 3. starting a service ----

// A start on the recovery side is a second writer where the group's primary is
// reported elsewhere: a database unit comes up as a primary when its data
// directory holds no standby signal, and an application unit's own scheduled
// jobs start writing the moment it does.
func TestStartingAGroupsUnitWhereItsPrimaryIsElsewhereIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, fenceOn(ownershipBystander), startOn(ownershipStandby)},
		engineNode, ownershipStandby, ownershipBystander)
	f.approve(run.ID)
	f.answerOn(ownershipBystander, run, 1, "succeeded", "the service is held down and proven", "")

	start := f.read(run.ID).Steps[2]
	if start.OperationID != "" {
		t.Fatalf("the group's unit was started where its primary is on another host: %+v", start)
	}
	if !strings.Contains(start.Error, engineNode) {
		t.Fatalf("the refusal does not name the host that holds the primary: %s", start.Error)
	}
}

// And the other way round, which is the rule's whole cost if it is wrong:
// restarting the group's own unit on the side that holds the primary is
// ordinary service recovery, it is what most of this product is for, and
// nothing here may stand in its way.
func TestStartingAGroupsUnitWhereItsPrimaryIsIsLeftAlone(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, startOn(engineNode)}, engineNode, ownershipStandby)
	f.approve(run.ID)
	if start := f.read(run.ID).Steps[1]; start.OperationID == "" {
		t.Fatalf("service recovery on the side that holds the primary was refused: %+v", start)
	}
}

// A unit no protection group names is one host's own service. Nothing here is
// about it, and a rule that refused it would refuse every built-in recovery
// this product ships.
func TestStartingAUnitNoGroupNamesIsLeftAlone(t *testing.T) {
	f := newOwnershipFixture(t)
	run := f.runSteps(t, []string{stepApprove, stepStart}, engineNode)
	f.approve(run.ID)
	if start := f.read(run.ID).Steps[1]; start.OperationID == "" {
		t.Fatalf("a unit in no group was refused: %+v", start)
	}
}

// ---- 4. the one-off operation and the batch ----

// The route that has no run at all. There is no fence to read, no declaration
// and no record, so a promote asked for here can be held to nothing -- which is
// why it is refused outright and told where the failover lives.
func TestAOneOffPromoteOfAGroupsClusterIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	body := fmt.Sprintf(`{"type":"postgres.promote","targetIds":[%q],"reason":"bring the ledger up",`+
		`"parameters":{"cluster":"ledger","systemIdentifier":%q}}`, ownershipStandby, ledgerIdentity)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/operations", "alice", "", body))
	if code != http.StatusConflict {
		t.Fatalf("a one-off promote of a group's cluster -> %d: %s", code, raw)
	}
	for _, want := range []string{"Ledger", "failover"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("the refusal does not say %q: %s", want, raw)
		}
	}
}

func TestABatchPromoteOfAGroupsClusterIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	body := fmt.Sprintf(`{"type":"postgres.promote","targetIds":[%q],"reason":"bring the ledger up",`+
		`"batchSize":1,"maxFailures":0,"parameters":{"cluster":"ledger","systemIdentifier":%q}}`,
		ownershipStandby, ledgerIdentity)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/operation-batches", "alice", "", body))
	if code != http.StatusConflict {
		t.Fatalf("a batch promote of a group's cluster -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "Ledger") {
		t.Fatalf("the refusal does not name the group: %s", raw)
	}
}

// A one-off address move on a host nothing else declares the address on, in no
// group, is left alone. It is the one case the records can answer safely, and
// refusing it would take away a thing this product has always done.
func TestAOneOffAddressMoveNobodyElseDeclaresIsLeftAlone(t *testing.T) {
	f := newOwnershipFixture(t)
	f.declareAddress(ownershipBystander, "lonely-vip")
	body := fmt.Sprintf(`{"type":"vip.add","targetIds":[%q],"reason":"the address is not up",`+
		`"parameters":{"vip":"lonely-vip"}}`, ownershipBystander)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/operations", "alice", "", body))
	if code != http.StatusCreated {
		t.Fatalf("an address nobody else declares -> %d: %s", code, raw)
	}
}

// ---- a built-in somebody copied ----

// The service recovery procedures this product ships are stored procedures
// like any other, and a copy of one with a promote added to it goes through
// every gate a hand-written procedure goes through. The gate that catches this
// one is the first: it cannot be stored at all.
func TestACopyOfABuiltinWithAPromoteAddedCannotBeStored(t *testing.T) {
	f := newOwnershipFixture(t)
	code, raw := f.saveProcedure("high",
		stepApprove,
		`{"name":"Restart the ledger","operation":"service.restart","parameters":{"service":"ledger-db.service"}}`,
		promoteOn(ownershipStandby))
	if code != http.StatusBadRequest {
		t.Fatalf("a copied built-in with a promote added -> %d: %s", code, raw)
	}
	if !strings.Contains(strings.ToLower(raw), "two servers writing") {
		t.Fatalf("the refusal does not say what it is about: %s", raw)
	}
}

// oneOff posts one operation on one host through the ordinary route.
func (f *ownershipFixture) oneOff(operation string, parameters map[string]string, node string) (int, string) {
	f.t.Helper()
	encoded, err := json.Marshal(parameters)
	if err != nil {
		f.t.Fatalf("encoding the parameters: %v", err)
	}
	body := fmt.Sprintf(`{"type":%q,"targetIds":[%q],"reason":"recover the service","parameters":%s}`,
		operation, node, encoded)
	return send(f.handler, asSubject(http.MethodPost, "/api/v1/operations", "alice", "", body))
}

// ---- the one-off route and ordinary service recovery ----

// The commonest thing anybody does with the one-off route: restart a group's
// database on the host that holds its primary. It is service recovery, it is
// most of what this product is for, and it goes straight through.
//
// The first version of the one-off gate refused it. Every claim the records
// placed in a protection group was refused there outright, and a group's own
// unit is such a claim -- so the fix for "a promote must go through the
// group's failover" had quietly made "restart the ledger" impossible on every
// protected service in the fleet. No existing test did a one-off start of a
// protected member, so the whole suite passed.
func TestAOneOffRestartOfAGroupsUnitWhereItsPrimaryIsGoesThrough(t *testing.T) {
	f := newOwnershipFixture(t)
	// The fixture already has node-01 reporting the primary and node-02 the
	// standby, which is the ordinary state of a protected group.
	code, raw := f.oneOff("service.restart", map[string]string{"service": "ledger-db.service"}, engineNode)
	if code != http.StatusCreated {
		t.Fatalf("restarting a group's database where its primary is -> %d: %s", code, raw)
	}
}

// And the side that does not hold the primary is still refused, by the writers
// rule rather than the declaration rule: starting the unit there is a second
// writer whatever route it comes in on.
func TestAOneOffStartOfAGroupsUnitWhereItsPrimaryIsElsewhereIsRefused(t *testing.T) {
	f := newOwnershipFixture(t)
	// The fixture already has node-01 reporting the primary and node-02 the
	// standby, which is the ordinary state of a protected group.
	code, raw := f.oneOff("service.start", map[string]string{"service": "ledger-db.service"}, ownershipStandby)
	if code != http.StatusConflict {
		t.Fatalf("starting a group's database where its primary is elsewhere -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, engineNode) {
		t.Fatalf("the refusal does not name the host that holds the primary: %s", raw)
	}
}

// A unit no protection group names is one host's own service, and nothing here
// is about it.
func TestAOneOffRestartOfAUnitNoGroupNamesGoesThrough(t *testing.T) {
	f := newOwnershipFixture(t)
	code, raw := f.oneOff("service.restart", map[string]string{"service": "nginx.service"}, ownershipBystander)
	if code != http.StatusCreated {
		t.Fatalf("restarting a service in no group -> %d: %s", code, raw)
	}
}

// ---- a cluster no group names ----

// A standby's own report says a cluster of this identity exists. It says
// nothing about who is writing it: the primary may be up on a host this server
// has never heard from. So the records cannot place the writer, and a one-off
// promote, which fences nothing, is refused.
func TestAOneOffPromoteOfAnUngroupedStandbyWhosePrimaryNobodyReportsIsRefused(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	f.secondNode(ownershipStandby, "agent-02")
	fixture := &ownershipFixture{engineFixture: f}
	fixture.reportCluster(ownershipStandby, "agent-02", "standby")
	code, raw := fixture.oneOff("postgres.promote",
		map[string]string{"cluster": "ledger", "systemIdentifier": ledgerIdentity}, ownershipStandby)
	if code != http.StatusConflict {
		t.Fatalf("promoting a standby whose primary nobody has reported -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "primary") {
		t.Fatalf("the refusal does not say the primary is what is missing: %s", raw)
	}
}

// Neither host is in a group. The one already answering for the address is still
// a second holder, when the move is asked for and when it is approved.
func TestAnAddressDeclaredByAHostInNoGroupIsSeen(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	f.secondNode(ownershipStandby, "agent-02")
	f.secondNode(ownershipBystander, "agent-03")
	fixture := &ownershipFixture{engineFixture: f}
	f.server.actuatorDeclarations = f.database.ActuatorDeclarations()
	fixture.declareAddress(ownershipStandby, "lonely-vip")
	fixture.declareAddress(ownershipBystander, "another-vip")
	move := map[string]string{"vip": "lonely-vip"}
	code, raw := fixture.oneOff("vip.add", move, ownershipStandby)
	if code != http.StatusCreated {
		t.Fatalf("an address nobody else declares -> %d: %s", code, raw)
	}
	id := idOf(t, raw)
	fixture.declareAddress(engineNode, "lonely-vip")
	code, raw = fixture.oneOff("vip.add", move, ownershipStandby)
	if code != http.StatusConflict || !strings.Contains(raw, engineNode) {
		t.Fatalf("asking while %s declares it -> %d: %s", engineNode, code, raw)
	}
	code, raw = send(f.handler, asSubject(http.MethodPost, "/api/v1/operations/"+id+"/approve", "bob", "", `{}`))
	if code != http.StatusConflict || !strings.Contains(raw, engineNode) {
		t.Fatalf("approving while %s declares it -> %d: %s", engineNode, code, raw)
	}
}

type addressesUnreadable struct{ actuatorDeclarationStore }

func (addressesUnreadable) AddressDeclarations(context.Context, []string) ([]domain.ActuatorDeclaration, error) {
	return nil, errors.New("the connection was closed")
}

// Hosts that could not be asked are not hosts that declare nothing.
func TestAnAddressMoveIsRefusedWhileTheDeclarationsCannotBeRead(t *testing.T) {
	f := newOwnershipFixture(t)
	f.declareAddress(ownershipBystander, "lonely-vip")
	f.server.actuatorDeclarations = addressesUnreadable{f.server.actuatorDeclarations}
	code, raw := f.oneOff("vip.add", map[string]string{"vip": "lonely-vip"}, ownershipBystander)
	if code != http.StatusConflict || !strings.Contains(raw, "could not be read") {
		t.Fatalf("moving an address while nobody could be asked -> %d: %s", code, raw)
	}
}

// primariesUnreadable is a protection store whose one question about primaries
// fails, the way it does when the database drops the connection.
type primariesUnreadable struct{ protectionStore }

func (primariesUnreadable) ClusterPrimaries(context.Context, []string, []string) ([]domain.ClusterPrimary, error) {
	return nil, errors.New("the connection was closed")
}

// A list of primaries that could not be read is not an empty list.
func TestAPromoteIsRefusedWhileThePrimariesCannotBeRead(t *testing.T) {
	f := newEngineFixture(t, fullCapabilities()...)
	f.secondNode(ownershipStandby, "agent-02")
	fixture := &ownershipFixture{engineFixture: f}
	fixture.reportCluster(engineNode, "agent-01", "primary")
	fixture.reportCluster(ownershipStandby, "agent-02", "standby")
	f.server.protection = primariesUnreadable{f.server.protection}
	code, raw := fixture.oneOff("postgres.promote",
		map[string]string{"cluster": "ledger", "systemIdentifier": ledgerIdentity}, ownershipStandby)
	if code != http.StatusConflict || !strings.Contains(raw, "could not be read") {
		t.Fatalf("promoting while the primaries cannot be read -> %d: %s", code, raw)
	}
}

// Approving is what sends the action, so the records are read again there. The
// address was nobody else's when it was asked for and is by the time a second
// person agrees.
func TestApprovingAnActionReadsWhoElseCouldBeWritingAgain(t *testing.T) {
	f := newOwnershipFixture(t)
	f.declareAddress(ownershipBystander, "lonely-vip")
	code, raw := f.oneOff("vip.add", map[string]string{"vip": "lonely-vip"}, ownershipBystander)
	if code != http.StatusCreated {
		t.Fatalf("an address nobody else declares -> %d: %s", code, raw)
	}
	f.declareAddress(engineNode, "lonely-vip")
	code, raw = send(f.handler, asSubject(http.MethodPost, "/api/v1/operations/"+idOf(t, raw)+"/approve", "bob", "", `{}`))
	if code != http.StatusConflict || !strings.Contains(raw, "write_refused") {
		t.Fatalf("approving it once another host declares the address -> %d: %s", code, raw)
	}
}
