package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A procedure that cuts a server's power and settles whether it is off. The
// steps are the engine's reserved server kind, and they obey the engine's two
// rules without being let off either: an outcome nobody can establish is never
// turned into a guess, and a request whose answer was lost is settled by
// reading the state rather than by sending it again.

const stepPowerFence = `{"name":"Cut the power","kind":"server","operation":"power.fence"}`
const stepAttested = `{"name":"Two people look","kind":"server","operation":"fence.attested"}`

// serverStepFixture is the engine fixture with a management controller on the
// run's node, pointing at a fake, and the node's interfaces reported so the
// controller can be tied to it.
type serverStepFixture struct {
	*engineFixture
	fake *redfishFake
}

func newServerStepFixture(t *testing.T) *serverStepFixture {
	t.Helper()
	f := newEngineFixture(t)
	f.server.outbound = loopbackGuard()
	f.server.fenceSettle = 5 * time.Millisecond
	fake := startRedfishFake(t, nodeMAC)
	f.server.credentials = credentialDir(t, map[string]string{
		"bmc-seoul":    "username = kloudview-fence\npassword = " + controllerPassword + "\n",
		"bmc-seoul-ca": string(fake.CAPEM),
	})
	f.memory.PutInventory(domain.AgentInventory{
		AgentID: "agent-01", NodeID: engineNode, ObservedAt: time.Now().UTC(),
		Data: map[string]any{"interfaces": []any{map[string]any{"name": "eno1", "mac": nodeMAC}}},
	})
	f.memory.PutPowerController(domain.PowerController{
		NodeID: engineNode, Kind: domain.ControllerRedfish, Address: strings.TrimPrefix(fake.URL, "https://"),
		Verify: domain.PowerVerifyCA, CARef: "bmc-seoul-ca", ServerName: "bmc.example.invalid", CredentialRef: "bmc-seoul",
	})
	return &serverStepFixture{engineFixture: f, fake: fake}
}

// silent makes the run's node look as though it has stopped reporting, which
// is the fourth leg of a proven fence.
func (f *serverStepFixture) silent(ago time.Duration) {
	f.t.Helper()
	agent, ok := f.memory.Agent("agent-01")
	if !ok {
		f.t.Fatal("no agent")
	}
	agent.LastSeenAt = time.Now().UTC().Add(-ago)
	f.memory.UpsertAgent(agent)
}

// A procedure cuts the power and the step is done only because the fence was
// proven.
func TestAProcedureCutsThePowerAndFinishesOnlyOnAProvenFence(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q, error %q", after.Steps[1].Status, after.Steps[1].Evidence, after.Steps[1].Error)
	}
	if after.Status != domain.RunSucceeded {
		t.Fatalf("run = %s", after.Status)
	}
	if !strings.Contains(after.Steps[1].Evidence, domain.FenceProven) {
		t.Fatalf("evidence = %q", after.Steps[1].Evidence)
	}
	if resets := f.fake.sawResets(); len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// A controller that takes the request and leaves the server running. The step
// rests unknown, the procedure stops there, and a person is asked -- which is
// the whole difference between this product and a script.
func TestAFenceThatProvesNothingAsksAPersonAndIsNotRepeated(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.acceptAndDoNothing = true })
	run := f.start(f.procedure("high", stepApprove, stepPowerFence, stepStatus), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", after.Steps[1].Status, after.Steps[1].Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	// The step after it never starts: a procedure does not go past a power cut
	// nobody can account for.
	if after.Steps[2].Status != domain.RunStepPending {
		t.Fatalf("the next step is %s", after.Steps[2].Status)
	}
	// And advancing again does not send a second power cut.
	f.server.advanceRun(context.Background(), run.ID)
	if resets := f.fake.sawResets(); len(resets) != 1 {
		t.Fatalf("the controller was asked for %v; a fence nobody could account for was sent again", resets)
	}
}

// The restart case. A server that dies between cutting the power and recording
// it leaves the step pending, and the run is in Postgres, so the step runs
// again -- against a controller that now reports the power off. The cut goes
// out again, and the fence rests on it.
//
// This test asserted that nothing was sent, to protect "a server somebody may
// by then have brought back up on purpose". That protection was never there and
// is not needed here. A host somebody has brought back up reads On, not Off,
// and the On path has always sent the cut: the branch this guarded is the one
// where the controller says Off, where a ForceOff changes nothing on a machine
// that is really off. What it did instead was let a controller reporting Off
// about a running machine produce a proven fence with no request sent, measured
// live. A second ForceOff is the cost of not taking a controller's word for the
// thing being verified, and on an off machine the cost is nothing.
func TestAFenceThatFindsThePowerAlreadyOffStillSendsTheCut(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.state = "Off" })
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)

	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q, error %q", after.Steps[1].Status, after.Steps[1].Evidence, after.Steps[1].Error)
	}
	if resets := f.fake.sawResets(); len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v, want one ForceOff", resets)
	}
	if strings.Contains(after.Steps[1].Evidence, "nothing was sent") {
		t.Fatalf("evidence = %q; it counts a request nobody sent", after.Steps[1].Evidence)
	}
}

// A node with no controller at all. The step does not fail, because a failure
// is something a procedure's policy acts on and this needs a person: the other
// way to settle it is two people's word.
func TestAFenceWithNoControllerAsksAPersonAndSaysWhatElseThereIs(t *testing.T) {
	f := newServerStepFixture(t)
	if err := f.memory.DeletePowerController(engineNode); err != nil {
		t.Fatal(err)
	}
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s", after.Steps[1].Status)
	}
	if !strings.Contains(after.Steps[1].Error, "word") {
		t.Fatalf("error = %q; it does not say what else there is", after.Steps[1].Error)
	}
}

// The attested step waits while people look, and finishes when two of them
// have -- as attested, which the record says in as many words.
func TestTheAttestedStepWaitsForTwoPeopleAndSaysItIsNotProven(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", stepAttested), "alice")
	f.server.advanceRun(context.Background(), run.ID)
	if after := f.read(run.ID); after.Steps[0].Status != domain.RunStepRunning {
		t.Fatalf("step = %s with nobody having looked", after.Steps[0].Status)
	}

	attest := func(who, method, checked string) {
		t.Helper()
		body := fmt.Sprintf(`{"nodeId":%q,"state":"off","method":%q,"checked":%q}`, engineNode, method, checked)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	attest("alice", "pdu", "outlet 14 in rack B7 reads 0 W")
	f.server.advanceRun(context.Background(), run.ID)
	if after := f.read(run.ID); after.Steps[0].Status != domain.RunStepRunning {
		t.Fatalf("step = %s with one person having looked", after.Steps[0].Status)
	}

	attest("bob", "at-the-rack", "the chassis lights are out")
	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q", after.Steps[0].Status, after.Steps[0].Evidence)
	}
	if !strings.Contains(after.Steps[0].Decision, "attested") || !strings.Contains(after.Steps[0].Decision, "not proven") {
		t.Fatalf("decision = %q; a later reader cannot tell this from a proven fence", after.Steps[0].Decision)
	}
	if !strings.Contains(after.Steps[0].Evidence, "pdu") || !strings.Contains(after.Steps[0].Evidence, "outlet 14") {
		t.Fatalf("evidence = %q; it does not carry what was checked", after.Steps[0].Evidence)
	}
}

// What a procedure may hold. A server step names something this server does,
// takes only the parameters that step takes, and nothing can be smuggled in
// beside them.
func TestOnlyTheServerStepsThisServerDoesCanBeStored(t *testing.T) {
	f := newServerStepFixture(t)
	refused := []string{
		`{"name":"Bare","kind":"server"}`,
		`{"name":"Invented","kind":"server","operation":"power.obliterate"}`,
		`{"name":"An agent action","kind":"server","operation":"service.restart","parameters":{"service":"sshd"}}`,
		`{"name":"Smuggled","kind":"server","operation":"power.fence","parameters":{"address":"169.254.169.254"}}`,
		`{"name":"A credential","kind":"server","operation":"power.fence","parameters":{"password":"hunter2"}}`,
		`{"name":"Another node","kind":"server","operation":"power.fence","parameters":{"nodeId":"node-other"}}`,
		`{"name":"A bad state","kind":"server","operation":"fence.attested","parameters":{"state":"probably off"}}`,
	}
	for _, step := range refused {
		body := fmt.Sprintf(`{"name":"Procedure %d","risk":"high","steps":[%s]}`, time.Now().UnixNano(), step)
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", body))
		if code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", step, code, raw)
			continue
		}
		// An unapproved power cut is refused too, and that is not this test.
		if strings.Contains(raw, "approval step") {
			t.Errorf("%s was refused for the missing approval, not for itself: %s", step, raw)
		}
	}
	// And the two that are real, with the one parameter one of them takes. Only
	// the power cut needs an approval before it.
	for _, step := range []string{stepApprove + "," + stepPowerFence, stepAttested, `{"name":"Off, not merely cut off","kind":"server","operation":"fence.attested","parameters":{"state":"off"}}`} {
		body := fmt.Sprintf(`{"name":"Procedure %d","risk":"high","steps":[%s]}`, time.Now().UnixNano(), step)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", body)); code != http.StatusCreated {
			t.Errorf("%s was refused: %d %s", step, code, raw)
		}
	}
}

// A procedure that insists on the power being off is not satisfied by two
// people saying the server is merely cut off from its storage and network.
func TestAProcedureMayInsistOnOffRatherThanIsolated(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", `{"name":"Two people look","kind":"server","operation":"fence.attested","parameters":{"state":"off"}}`), "alice")
	for _, who := range []string{"alice", "bob"} {
		body := fmt.Sprintf(`{"nodeId":%q,"state":"isolated","method":"switch-port","checked":"both uplinks are shut"}`, engineNode)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Steps[0].Status == domain.RunStepSucceeded {
		t.Fatalf("isolated satisfied a step that asks for off: %q", after.Steps[0].Evidence)
	}
	if !strings.Contains(after.Steps[0].Evidence, "off") {
		t.Fatalf("evidence = %q; it does not say what the procedure asks for", after.Steps[0].Evidence)
	}
}

// Nothing a fence step writes into a run carries the controller's login, and a
// run is the most widely read record this product keeps.
func TestNothingAFenceStepWritesIntoARunCarriesTheLogin(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.unauthorised = true })
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)
	// A fence that never ran would have no login to leak.
	if fence := f.read(run.ID).Steps[1]; fence.Status != domain.RunStepUnknown {
		t.Fatalf("the fence is %s, and the controller refused the login", fence.Status)
	}
	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID, "alice", "", ""))
	for _, secret := range []string{controllerPassword, "kloudview-fence"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the run carries %q: %s", secret, raw)
		}
	}
	_, timeline := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/timeline", "alice", "", ""))
	for _, secret := range []string{controllerPassword, "kloudview-fence"} {
		if strings.Contains(timeline, secret) {
			t.Fatalf("the timeline carries %q: %s", secret, timeline)
		}
	}
}

// The fence an examiner asks about first is the one a procedure carried out in
// the middle of a recovery, and it is the one nobody was watching a screen for.
// It goes to the audit log like any other.
func TestAFenceAProcedureCarriedOutIsAudited(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)
	f.server.advanceRun(context.Background(), run.ID)

	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/audit-events?limit=200", "alice", "", ""))
	if !strings.Contains(raw, domain.AuditPowerFencing) {
		t.Fatalf("a fence a procedure carried out is not in the audit log: %s", raw)
	}
	for _, want := range []string{domain.FenceProven, "alice", run.ID} {
		if !strings.Contains(raw, want) {
			t.Fatalf("the audit record does not carry %q: %s", want, raw)
		}
	}
}

// A procedure whose last step is two people's word finishes when they give it.
// Resting in waiting after the step is done reads, on a disaster day, as
// nothing having happened.
func TestAProcedureSettledByTwoPeopleFinishes(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", stepAttested), "alice")
	f.server.advanceRun(context.Background(), run.ID)
	if after := f.read(run.ID); after.Status != domain.RunWaiting {
		t.Fatalf("run = %s while nobody has looked", after.Status)
	}
	for _, who := range []string{"alice", "bob"} {
		body := fmt.Sprintf(`{"nodeId":%q,"state":"off","method":"pdu","checked":"outlet 14 reads 0 W"}`, engineNode)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	f.server.advanceRun(context.Background(), run.ID)
	after := f.read(run.ID)
	if after.Status != domain.RunSucceeded {
		t.Fatalf("run = %s after two people gave their word, want %s", after.Status, domain.RunSucceeded)
	}
}

// A restart in the middle of a server step. The run is in Postgres and the
// words are in the state document, so what a restarted server has to do is read
// both again -- not start the step over, and not conclude anything on its own.
func TestARestartInTheMiddleOfAServerStepReadsBothRecordsAgain(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", stepAttested), "alice")
	f.server.advanceRun(context.Background(), run.ID)
	if after := f.read(run.ID); after.Steps[0].Status != domain.RunStepRunning {
		t.Fatalf("step = %s", after.Steps[0].Status)
	}
	// One person looked, and then the server went down.
	body := fmt.Sprintf(`{"nodeId":%q,"state":"off","method":"pdu","checked":"outlet 14 reads 0 W"}`, engineNode)
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", "alice", "", body)); code != http.StatusCreated {
		t.Fatalf("alice = %d %s", code, raw)
	}

	// A restarted server takes up every run that is still live. It must not
	// decide anything: one person's word is one person's word.
	f.server.ResumeRunbookRuns(context.Background())
	resumed := f.read(run.ID)
	if resumed.Steps[0].Status != domain.RunStepRunning {
		t.Fatalf("a restart settled a step one person had spoken to: %s", resumed.Steps[0].Status)
	}
	if !strings.Contains(resumed.Steps[0].Evidence, "alice") {
		t.Fatalf("evidence = %q; the restarted server did not read the word that was already given", resumed.Steps[0].Evidence)
	}
	if !strings.Contains(resumed.Steps[0].Evidence, "one person more") {
		t.Fatalf("evidence = %q; it does not say what is still wanted", resumed.Steps[0].Evidence)
	}

	// And the second person finishes it, across the restart.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", "bob", "", body)); code != http.StatusCreated {
		t.Fatalf("bob = %d %s", code, raw)
	}
	f.server.ResumeRunbookRuns(context.Background())
	if after := f.read(run.ID); after.Status != domain.RunSucceeded {
		t.Fatalf("run = %s", after.Status)
	}
}

// A procedure is not a way round a grant. Somebody refused at the fencing route
// must not be able to cut the same server's power by starting a run that
// carries a fence step -- which would make the separate grant worth nothing,
// and is the more dangerous road of the two because it works at any risk level
// and the approval such a procedure carries says only that somebody agreed to
// the recovery, never that they may cut this server's power.
func TestAProcedureIsNotAWayRoundTheFenceGrant(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	engine := f.server.access
	// Somebody who may start procedures and read the fleet, and who may not cut
	// a server's power.
	role := engine.PutRole(access.Role{ID: "role-runner-only", Name: "Runner", Permissions: []access.Permission{
		{Resource: "runbooks", Action: "read"}, {Resource: "runbook-runs", Action: "create"},
		{Resource: "runbook-runs", Action: "read"}, {Resource: "resources", Action: "read"},
		{Resource: powerFencingResource, Action: powerFencingRead},
	}})
	engine.PutBinding(access.Binding{ID: "binding-runner-only", SubjectID: "erin", RoleID: role.ID, ScopeID: "scope-global"})

	// The direct road is refused, as it always was.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/power-controllers/"+engineNode+"/fence", "erin", "", `{"reason":"it does not answer"}`)); code != http.StatusForbidden {
		t.Fatalf("the direct fence = %d %s", code, raw)
	}
	// And so is the road through a procedure, before the run is created.
	procedure := f.procedure("low", stepApprove, stepPowerFence)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "erin", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"it does not answer"}`, procedure, engineNode)))
	if code != http.StatusForbidden {
		t.Fatalf("a run carrying a fence step was accepted from somebody who may not fence: %d %s", code, raw)
	}
	if !strings.Contains(raw, powerFencingFence) {
		t.Fatalf("the refusal does not name the grant that is missing: %s", raw)
	}
	// Nothing was sent to the controller and no run exists.
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
	// Somebody who does hold the grant may still start it.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"it does not answer"}`, procedure, engineNode))); code != http.StatusCreated {
		t.Fatalf("somebody who may fence could not start the procedure: %d %s", code, raw)
	}
}

// The same guard inside the step, for a run that reached the engine by another
// road -- a sweep on a restarted server, a run created before the grant was
// taken away. The power going is not something to find out about afterwards.
func TestTheFenceStepChecksTheGrantAgainWhenItRuns(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	// An approval before the fence, so the run is resting when the grant
	// changes rather than already done. This is the shape of the real case: a
	// recovery asked for, a person's sign-off waited on, and the grant taken
	// away in between.
	run := f.start(f.procedure("high", stepApproval, stepPowerFence), "alice")
	// alice's grant to cut power is taken away between the run being asked for
	// and the step being carried out. She keeps everything else, so what the
	// step refuses is the fence and not the whole run.
	engine := f.server.access
	reader := engine.PutRole(access.Role{ID: "role-alice-after", Name: "Alice after", Permissions: []access.Permission{
		{Resource: "runbook-runs", Action: "*"}, {Resource: "runbooks", Action: "*"},
		{Resource: "resources", Action: "read"}, {Resource: powerFencingResource, Action: powerFencingRead},
	}})
	engine.PutBinding(access.Binding{ID: "binding-0", SubjectID: "alice", RoleID: reader.ID, ScopeID: "scope-global"})
	// Somebody else signs it off, and the procedure reaches the fence.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/approve", "bob", "", `{"reason":"I checked"}`)); code != http.StatusOK {
		t.Fatalf("approve = %d %s", code, raw)
	}
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	fence := after.Steps[1]
	if fence.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s; a fence went ahead for somebody who no longer holds the grant", fence.Status)
	}
	if !strings.Contains(fence.Error, powerFencingFence) {
		t.Fatalf("error = %q", fence.Error)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// A procedure that asks for the power to be off, where somebody said
// "isolated" an hour ago and two people have since said "off". The stale word
// is history, not a veto: reading it as one left a recovery stuck behind a
// word that had already run out, which on a disaster day is a procedure that
// will not move and nobody can see why.
func TestAWordThatHasRunOutDoesNotBlockTwoThatAreGood(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", `{"name":"Two people look","kind":"server","operation":"fence.attested","parameters":{"state":"off"}}`), "alice")

	// An hour ago somebody said the server was merely cut off from its storage.
	stale := domain.FenceAttestation{
		ID: "attest-stale", RunID: run.ID, NodeID: engineNode,
		State: domain.AttestStateIsolated, Method: domain.AttestSwitchPort, Checked: "both uplinks were shut",
		By: "carol", At: time.Now().UTC().Add(-2 * domain.FenceAttestationValidity),
	}
	stale.ExpiresAt = stale.At.Add(domain.FenceAttestationValidity)
	f.memory.PutFenceAttestation(stale)

	// Since then two people have been to the rack and found the power off.
	for _, who := range []string{"alice", "bob"} {
		body := fmt.Sprintf(`{"nodeId":%q,"state":"off","method":"at-the-rack","checked":"the chassis lights are out"}`, engineNode)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	f.server.advanceRun(context.Background(), run.ID)

	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q; a word that ran out blocked two that are good", after.Steps[0].Status, after.Steps[0].Evidence)
	}
	// And the record still says what it rests on, and that it is not proof.
	if !strings.Contains(after.Steps[0].Decision, "not proven") {
		t.Fatalf("decision = %q", after.Steps[0].Decision)
	}
}

// The same shape with a correction rather than an expiry: somebody says
// "isolated" and then goes to the rack and says "off". Their corrected word is
// the one that counts, and their first must not veto the procedure.
func TestACorrectedWordDoesNotBlockTheProcedureEither(t *testing.T) {
	f := newServerStepFixture(t)
	run := f.start(f.procedure("high", `{"name":"Two people look","kind":"server","operation":"fence.attested","parameters":{"state":"off"}}`), "alice")
	post := func(who, state, method, checked string) {
		t.Helper()
		body := fmt.Sprintf(`{"nodeId":%q,"state":%q,"method":%q,"checked":%q}`, engineNode, state, method, checked)
		if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations", who, "", body)); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	post("alice", "isolated", "switch-port", "both uplinks are shut")
	post("alice", "off", "at-the-rack", "and now the chassis lights are out too")
	post("bob", "off", "pdu", "outlet 14 reads 0 W")
	f.server.advanceRun(context.Background(), run.ID)

	if after := f.read(run.ID); after.Steps[0].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q", after.Steps[0].Status, after.Steps[0].Evidence)
	}
}
