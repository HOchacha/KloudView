package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The three server steps that are about a protection group rather than about
// one node: the standby's position, the traffic switch and the service proof.
//
// Each of them is held to the engine's two rules. An outcome nobody could read
// rests unknown and asks a person, and is never turned into a figure, a pass or
// a retry. And a step that changes something outside this server is settled by
// reading what it already recorded, never by sending the request again -- which
// is also what makes a restart in the middle of one safe.
//
// The tests below are mostly about the wrong answers. "Within the limit" about
// a standby nobody could place, "the service is up" about a timeout, and
// "nothing happened" about a switch the far end may have applied are each worse
// than no answer at all, and each one is a test here.

const (
	stepStandbyPosition = `{"name":"Read the standby's position","kind":"server","operation":"standby.position"}`
	stepTrafficSwitch   = `{"name":"Move the traffic","kind":"server","operation":"traffic.switch"}`
	stepServiceProve    = `{"name":"Prove the service answers","kind":"server","operation":"service.prove"}`
)

// recoveryNode is the node the group would come up on, beside engineNode, which
// is the side being left behind.
const recoveryNode = "node-02"

// groupStepFixture is the engine fixture with a protection group across two
// sites: engineNode on the primary side, recoveryNode on the recovery side,
// with one PostgreSQL replication source declared on each.
type groupStepFixture struct {
	*engineFixture
	groupID string
	hook    *fakeWebhook
	hookURL string
}

func newGroupStepFixture(t *testing.T) *groupStepFixture {
	t.Helper()
	f := newEngineFixture(t)
	f.server.outbound = loopbackGuard()
	f.server.credentials = credentialDir(t, map[string]string{
		"tsig-core": "algorithm = hmac-sha256\nkeyName = " + fakeTSIGName + "\nsecret = " + testTSIGSecret + "\n",
	})
	f.secondNode(recoveryNode, "agent-02")

	f.memory.PutSite(domain.Site{ID: "site-seoul", Name: "Seoul", Role: domain.SitePrimary})
	f.memory.PutSite(domain.Site{ID: "site-busan", Name: "Busan", Role: domain.SiteRecovery})
	if _, ok := f.memory.AssignSiteNodes("site-seoul", []string{engineNode}); !ok {
		t.Fatal("the primary site would not take its node")
	}
	if _, ok := f.memory.AssignSiteNodes("site-busan", []string{recoveryNode}); !ok {
		t.Fatal("the recovery site would not take its node")
	}

	rpo := 5
	group := f.memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-core", Name: "Core banking",
		PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
		ProfileID: "finance", Tier: "core", RPOMinutes: &rpo,
		Owner: domain.Principal{Kind: "user", ID: "kim"},
		Sources: []domain.ProtectionSource{
			{ID: "source-primary", Kind: domain.SourcePostgreSQLReplication, NodeID: engineNode, Name: "ledger"},
			{ID: "source-standby", Kind: domain.SourcePostgreSQLReplication, NodeID: recoveryNode, Name: "ledger"},
		},
	})
	if _, ok := f.memory.AssignProtectionMembers(group.ID, []domain.ProtectionMember{
		{NodeID: engineNode, Service: "postgresql", StartOrder: 1},
		{NodeID: recoveryNode, Service: "postgresql", StartOrder: 1},
	}); !ok {
		t.Fatal("the group would not take its members")
	}

	hook := &fakeWebhook{}
	server := httptest.NewServer(hook.handler())
	t.Cleanup(server.Close)
	return &groupStepFixture{engineFixture: f, groupID: group.ID, hook: hook, hookURL: server.URL + "/switch"}
}

// standbyBehind reports the recovery side as a standby connected to its primary
// and that many seconds behind. A negative age is a standby that has replayed
// no transaction at all, which is a figure nobody can read.
func (f *groupStepFixture) standbyBehind(seconds int) {
	f.t.Helper()
	f.reportStandby(recoveryNode, true, &seconds)
}

// standbyCutOff reports the measured ambiguity of docs/dr-protection.md: a
// standby not connected to its primary reports nothing waiting to be replayed,
// which is the same reading as one that is byte-for-byte current.
func (f *groupStepFixture) standbyCutOff() {
	f.t.Helper()
	behind := 0
	f.reportStandby(recoveryNode, false, &behind)
}

func (f *groupStepFixture) reportStandby(nodeID string, connected bool, behindSeconds *int) {
	f.t.Helper()
	now := time.Now().UTC()
	// A standby that is behind has bytes it has received and has not replayed.
	// Nothing pending means it has replayed everything it was sent, whatever
	// the age of the last transaction in it -- on an idle primary that age is
	// how long since anybody wrote, and reading it as a lag said a current
	// standby was minutes behind.
	pending, replayLSN := int64(0), "0/3000000"
	if behindSeconds != nil && *behindSeconds > 0 {
		pending, replayLSN = int64(*behindSeconds)*1_000_000, "0/2000000"
	}
	standby := &domain.ProtectionStandby{
		ReceiveLSN: "0/3000000", ReplayLSN: replayLSN, PendingReplayBytes: &pending,
		Upstream: domain.ProtectionUpstream{Configured: true, Connected: connected},
	}
	if behindSeconds != nil && *behindSeconds >= 0 {
		age := int64(*behindSeconds) * 1000
		replayed := now.Add(-time.Duration(*behindSeconds) * time.Second)
		standby.LastTransactionReplayAgeMS, standby.LastTransactionReplayAt = &age, &replayed
	}
	report := domain.ProtectionReport{
		Schema: 1, ObservedAt: now,
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: "ledger", Source: "/var/run/postgresql:5432", ObservedAt: now, State: domain.ProtectionRead,
			},
			Engine: domain.ProtectionEnginePostgreSQL,
			Cluster: &domain.ProtectionCluster{
				Role: "standby", SystemIdentifier: "7300000000000000001", DatabaseName: "ledger",
				Standby: standby,
			},
		}},
	}
	if _, err := f.server.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: nodeID, AgentID: "agent-02", ObservedAt: now, ReceivedAt: now, Since: now,
		Signature: fmt.Sprintf("sig-%d", time.Now().UnixNano()), Report: report,
	}); err != nil {
		f.t.Fatal(err)
	}
}

// reportPrimaryWithStandby reports the side being left behind as this
// cluster's primary, saying whether a commit it acknowledges waits for its
// standby. It is the only reading that answers whether nought behind on the
// recovery side means nothing was lost, so a test about a limit of nought has
// to set it.
func (f *groupStepFixture) reportPrimaryWithStandby(syncState string) {
	f.t.Helper()
	now := time.Now().UTC()
	report := domain.ProtectionReport{
		Schema: 1, ObservedAt: now,
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: "ledger", Source: "/var/run/postgresql:5432", ObservedAt: now, State: domain.ProtectionRead,
			},
			Engine: domain.ProtectionEnginePostgreSQL,
			Cluster: &domain.ProtectionCluster{
				Role: domain.ProtectionRolePrimary, SystemIdentifier: "7300000000000000001", DatabaseName: "ledger",
				Primary: &domain.ProtectionPrimary{
					CurrentLSN: "0/3000000",
					Standbys: []domain.ProtectionReplica{{
						ApplicationName: "standby-02", State: "streaming", SyncState: syncState,
					}},
				},
			},
		}},
	}
	if _, err := f.server.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: engineNode, AgentID: "agent-01", ObservedAt: now, ReceivedAt: now, Since: now,
		Signature: fmt.Sprintf("sig-primary-%d", time.Now().UnixNano()), Report: report,
	}); err != nil {
		f.t.Fatal(err)
	}
}

// firstGroupStep is where a test's own steps start. Every procedure below
// opens with the two steps the safety rules insist on before anything may move
// traffic: a fence that settled, and a person's approval.
const firstGroupStep = 2

// startGroupRun creates a run of these steps against the group, the way a
// failover does: both nodes as targets, the group named, and the side being
// left behind pinned as what must be fenced.
//
// The fence and the approval are recorded as already done. They are what this
// product insists on before a recovery side may write, and they are not what
// the tests below are about; the fence in particular has to have settled in the
// run's own record, or every traffic switch here would be refused by
// WriteRefusedByRecord before it ran.
func (f *groupStepFixture) startGroupRun(steps ...string) domain.RunbookRun {
	f.t.Helper()
	runbookID := f.procedure("high", append([]string{fenceStep, stepApprove}, steps...)...)
	runbook, ok := f.memory.Runbook(runbookID)
	if !ok {
		f.t.Fatalf("the procedure %s is not stored", runbookID)
	}
	now := time.Now().UTC()
	run := f.server.buildRun(runbook, runRequest{TargetIDs: []string{engineNode, recoveryNode},
		GroupID: f.groupID, Reason: "the ledger primary does not answer"}, "alice", now)
	run.FenceRequired = []string{engineNode}
	// A run that names a group carries the declaration that authorised it:
	// there is no route that makes one without. It is set here because a group
	// run with none is refused at its first write, and what these tests are
	// about is the step after that.
	run.DeclarationID = "declaration-" + f.groupID
	for index := 0; index < firstGroupStep; index++ {
		run.Steps[index].Status = domain.RunStepSucceeded
		run.Steps[index].FinishedAt = &now
	}
	run.Cursor = firstGroupStep
	if err := f.server.runs.CreateRun(context.Background(), run, nil, nil); err != nil {
		f.t.Fatal(err)
	}
	return run
}

// advance moves the run as far as it will go and answers with it.
func (f *groupStepFixture) advance(runID string) domain.RunbookRun {
	f.t.Helper()
	f.server.advanceRun(context.Background(), runID)
	return f.readGroupRun(runID)
}

func (f *groupStepFixture) readGroupRun(runID string) domain.RunbookRun {
	f.t.Helper()
	run, ok, err := f.server.runs.Run(context.Background(), runID)
	if err != nil || !ok {
		f.t.Fatalf("reading %s -> %v %v", runID, ok, err)
	}
	return run
}

// crashBefore puts a step back to pending with the run running, which is
// exactly the state a server leaves behind when it dies after touching the
// outside world and before recording what it found.
func (f *groupStepFixture) crashBefore(runID string, index int) {
	f.t.Helper()
	run := f.readGroupRun(runID)
	run.Steps[index].Status = domain.RunStepPending
	run.Steps[index].FinishedAt = nil
	run.Steps[index].Evidence, run.Steps[index].Error, run.Steps[index].Decision = "", "", ""
	run.Status, run.Cursor = domain.RunRunning, index
	expected := run.UpdatedAt
	run.UpdatedAt = expected.Add(time.Millisecond)
	if err := f.server.runs.SaveRun(context.Background(), run, expected, nil, nil); err != nil {
		f.t.Fatal(err)
	}
}

// fenceStep is the attested fence every one of these procedures starts with.
const fenceStep = `{"name":"Two people look","kind":"server","operation":"fence.attested"}`

// saveTrafficSwitch writes the group's traffic settings straight into the
// store, which is where the step reads them from.
func (f *groupStepFixture) saveTrafficSwitch(record domain.TrafficSwitch) {
	f.t.Helper()
	record.GroupID = f.groupID
	f.memory.PutTrafficSwitch(record)
}

// webhookOnlySwitch moves traffic by one request to a load balancer and by
// nothing else, which is the shape whose outcome is never took-effect.
func (f *groupStepFixture) webhookOnlySwitch() domain.TrafficSwitch {
	return domain.TrafficSwitch{Webhook: &domain.TrafficWebhook{
		Method: http.MethodPost, URL: f.hookURL, TimeoutSeconds: 1,
	}}
}

// httpCheck declares a service check against a fake this test started.
func (f *groupStepFixture) httpCheck(id, nodeID, base string, timeoutSeconds int, status int) domain.ServiceCheck {
	f.t.Helper()
	host, port := splitFakeAddress(f.t, base)
	return f.memory.PutServiceCheck(domain.ServiceCheck{
		ID: id, NodeID: nodeID, Service: "postgresql", Name: id, Kind: domain.ServiceCheckHTTP,
		Address: host, Port: port, TimeoutSeconds: timeoutSeconds,
		HTTP: &domain.HTTPServiceCheck{Method: http.MethodGet, Path: "/healthz", AcceptStatus: []int{status}},
	})
}

// fakeServiceEndpoint is a service a check can ask, and a count of how often it
// was asked. The count is what says a check was not run at all, which no step
// record could show.
type fakeServiceEndpoint struct {
	*httptest.Server
	asked atomic.Int64
}

// fakeService answers every request with this status after this delay.
func fakeService(t *testing.T, status int, delay time.Duration) *fakeServiceEndpoint {
	t.Helper()
	endpoint := &fakeServiceEndpoint{}
	endpoint.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint.asked.Add(1)
		if delay > 0 {
			time.Sleep(delay)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(endpoint.Close)
	return endpoint
}

// ---- standby.position ----

// The whole reason this step exists: a standby further behind than the group
// committed to is not promoted quietly. The run stops and a person reads how far
// behind it is and what the group's own recovery point was.
func TestAStandbyFurtherBehindThanTheLimitStopsTheRun(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyBehind(900)
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"60"}}`)
	after := f.advance(run.ID)

	position := after.Steps[firstGroupStep]
	if position.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", position.Status, position.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	// How far behind, in plain words, and what the group itself committed to.
	for _, want := range []string{"15 minutes", "5 minutes"} {
		if !strings.Contains(position.Evidence, want) {
			t.Fatalf("evidence = %q; it does not say %q", position.Evidence, want)
		}
	}
}

// A standby inside the limit, which is the only way this step finishes.
func TestAStandbyInsideTheLimitGoesOnWithItsFiguresOnTheRecord(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyBehind(4)
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"60"}}`)
	after := f.advance(run.ID)

	position := after.Steps[firstGroupStep]
	if position.Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q, error %q", position.Status, position.Evidence, position.Error)
	}
	if after.Status != domain.RunSucceeded {
		t.Fatalf("run = %s", after.Status)
	}
	if !strings.Contains(position.Evidence, "4 seconds") {
		t.Fatalf("evidence = %q; the figure this step read is not on the record", position.Evidence)
	}
	// The figure itself, beside the sentence, and read back through the store:
	// the failover record reports it against the group's recovery point
	// objective, and a number parsed back out of prose is one that gets parsed
	// wrong one day.
	if position.BehindSeconds == nil {
		t.Fatal("the step placed no figure, and this standby's position was readable")
	}
	if *position.BehindSeconds != 4 {
		t.Fatalf("behindSeconds = %d, want 4", *position.BehindSeconds)
	}
	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID, "alice", "", ""))
	if !strings.Contains(raw, `"behindSeconds":4`) {
		t.Fatalf("the figure did not survive the store: %s", raw)
	}
}

// The one that matters most. A standby cut off from its primary reports nothing
// waiting to be replayed, which reads exactly like a standby that is
// byte-for-byte current. Treating that as "inside the limit" would promote a
// copy nobody placed, so it rests unknown however loose the limit is.
func TestAStandbyPositionNobodyCouldReadIsNotWithinTheLimit(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyCutOff()
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"86400"}}`)
	after := f.advance(run.ID)

	position := after.Steps[firstGroupStep]
	if position.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q; a position nobody could read passed a limit", position.Status, position.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if !strings.Contains(position.Evidence, "not connected to its primary") {
		t.Fatalf("evidence = %q; it does not say why nothing could be placed", position.Evidence)
	}
	// And no figure, which is not the same as nought. A standby cut off from
	// its primary reports nought pending bytes, and a record that wrote nought
	// here would read as a standby that had lost nothing.
	if position.BehindSeconds != nil {
		t.Fatalf("behindSeconds = %d; a position nobody could place was written down as a figure", *position.BehindSeconds)
	}
}

// A node that has sent no recovery evidence at all is the same answer: not
// known, and not a pass.
func TestAStandbyThatSentNoEvidenceStopsTheRun(t *testing.T) {
	f := newGroupStepFixture(t)
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"3600"}}`)
	after := f.advance(run.ID)

	position := after.Steps[firstGroupStep]
	if position.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", position.Status, position.Evidence)
	}
	if !strings.Contains(position.Evidence, "no recovery evidence") {
		t.Fatalf("evidence = %q; it does not say the node has sent nothing", position.Evidence)
	}
}

// A planned switch is the case for zero: everything is up, so nothing has to be
// lost. maxBehindSeconds of 0 therefore has to mean "nothing lost or stop", and
// not "no limit".
func TestAPlannedSwitchAcceptsNothingLostAndStopsOnAnything(t *testing.T) {
	for _, row := range []struct {
		name   string
		behind int
		sync   string
		want   string
	}{
		// Nought behind, and the primary says it waited for this standby: the
		// one case in which nothing was lost is a fact and not arithmetic.
		{"nothing behind, and the primary waits for it", 0, "sync", domain.RunStepSucceeded},
		{"nothing behind, and the primary is in a quorum set", 0, "quorum", domain.RunStepSucceeded},
		// Nought behind and asynchronous. Every figure here reads nought and a
		// commit the primary acknowledged may never have left it: measured on
		// a real pair, this lost an acknowledged write.
		{"nothing behind, and the primary waits for nobody", 0, "async", domain.RunStepUnknown},
		{"nothing behind, and this standby is only a candidate", 0, "potential", domain.RunStepUnknown},
		{"behind at all", 1, "sync", domain.RunStepUnknown},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := newGroupStepFixture(t)
			f.standbyBehind(row.behind)
			f.reportPrimaryWithStandby(row.sync)
			run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"0"}}`)
			after := f.advance(run.ID)
			if position := after.Steps[firstGroupStep]; position.Status != row.want {
				t.Fatalf("step = %s, want %s; evidence %q", position.Status, row.want, position.Evidence)
			}
		})
	}
}

// With nobody reporting the primary at all, a limit of nought cannot be met.
// This is the state a real failover is in -- the old primary is gone -- and it
// is why a procedure that must not lose anything is a planned switch and not a
// failover.
func TestNothingMayBeLostIsNotMetWithNobodyReportingThePrimary(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyBehind(0)
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"0"}}`)
	after := f.advance(run.ID)
	position := after.Steps[firstGroupStep]
	if position.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, want unknown; evidence %q", position.Status, position.Evidence)
	}
	if !strings.Contains(position.Error, "allows nothing to be lost") {
		t.Errorf("the step does not say why nought could not be met: %q", position.Error)
	}
	// And the figure is still on the record. A step that stopped still read a
	// position, and the record has to say what it was.
	if position.BehindSeconds == nil || *position.BehindSeconds != 0 {
		t.Errorf("the position it read is not on the step: %+v", position.BehindSeconds)
	}
}

// A limit above nought is not a promise that nothing was lost, so it is not
// held to this evidence. A failover of a group with a five minute recovery
// point objective must not stop because replication is asynchronous: almost
// every pair in the field is, and that group accepted the loss when it set the
// objective.
func TestAnOrdinaryRecoveryPointObjectiveIsNotHeldToSynchronousReplication(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyBehind(0)
	f.reportPrimaryWithStandby("async")
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"300"}}`)
	after := f.advance(run.ID)
	if position := after.Steps[firstGroupStep]; position.Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, want succeeded: an asynchronous pair inside its objective is inside it; evidence %q",
			position.Status, position.Evidence)
	}
}

// A restart in the middle. The step reads records and touches nothing outside,
// so a server that died before writing what it found reads them again and
// reaches the same verdict.
func TestAStandbyPositionSurvivesARestartInTheMiddle(t *testing.T) {
	f := newGroupStepFixture(t)
	f.standbyBehind(900)
	run := f.startGroupRun(`{"name":"Read the standby's position","kind":"server","operation":"standby.position","parameters":{"maxBehindSeconds":"60"}}`)
	before := f.advance(run.ID)
	if before.Steps[firstGroupStep].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s", before.Steps[firstGroupStep].Status)
	}

	f.crashBefore(run.ID, firstGroupStep)
	f.server.ResumeRunbookRuns(context.Background())
	after := f.readGroupRun(run.ID)
	if after.Steps[firstGroupStep].Status != domain.RunStepUnknown {
		t.Fatalf("a restart settled the step differently: %s", after.Steps[firstGroupStep].Status)
	}
	if after.Steps[firstGroupStep].Evidence != before.Steps[firstGroupStep].Evidence {
		t.Fatalf("evidence changed across a restart:\nbefore %q\nafter  %q", before.Steps[firstGroupStep].Evidence, after.Steps[firstGroupStep].Evidence)
	}
}

// ---- traffic.switch ----

// A group with no traffic settings. The generated plan leaves the step out
// altogether, so this is a hand-written procedure, and doing nothing silently
// on a disaster day is the one answer that must not happen.
func TestATrafficSwitchStepOnAGroupWithNoTrafficSettingsRefusesClearly(t *testing.T) {
	f := newGroupStepFixture(t)
	run := f.startGroupRun(stepTrafficSwitch)
	after := f.advance(run.ID)

	traffic := after.Steps[firstGroupStep]
	if traffic.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", traffic.Status, traffic.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if !strings.Contains(traffic.Error, "traffic switch") {
		t.Fatalf("error = %q; it does not say what this group has not got", traffic.Error)
	}
}

// Unknown is the ordinary answer while customers may still hold the old
// address. It is not a failure and it is not a reason to send the switch again:
// the first one may have been applied.
func TestATrafficSwitchThatIsUnknownAsksAPersonAndIsNeverSentTwice(t *testing.T) {
	f := newGroupStepFixture(t)
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	run := f.startGroupRun(stepTrafficSwitch)
	after := f.advance(run.ID)

	traffic := after.Steps[firstGroupStep]
	if traffic.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", traffic.Status, traffic.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if requests, _, _ := f.hook.seen(); requests != 1 {
		t.Fatalf("the far end saw %d requests, want the one this step sent", requests)
	}
	// Advancing again sends nothing. An unknown is never retried.
	f.server.advanceRun(context.Background(), run.ID)
	if requests, _, _ := f.hook.seen(); requests != 1 {
		t.Fatalf("the far end saw %d requests: an unknown switch was sent again", requests)
	}
}

// The restart case, and the reason the attempt is recorded before a byte leaves
// this server: a server that dies between sending the switch and writing down
// what it found must not send a second one when it comes back. By then the far
// end may already have moved the traffic.
func TestATrafficSwitchIsNotSentAgainAfterARestartInTheMiddle(t *testing.T) {
	f := newGroupStepFixture(t)
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	run := f.startGroupRun(stepTrafficSwitch)
	if after := f.advance(run.ID); after.Steps[firstGroupStep].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s", after.Steps[firstGroupStep].Status)
	}
	if requests, _, _ := f.hook.seen(); requests != 1 {
		t.Fatalf("the far end saw %d requests before the restart", requests)
	}

	f.crashBefore(run.ID, firstGroupStep)
	f.server.ResumeRunbookRuns(context.Background())
	after := f.readGroupRun(run.ID)
	if requests, _, _ := f.hook.seen(); requests != 1 {
		t.Fatalf("the far end saw %d requests: the switch was sent again after a restart", requests)
	}
	if after.Steps[firstGroupStep].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s after a restart, want %s", after.Steps[firstGroupStep].Status, domain.RunStepUnknown)
	}
	if !strings.Contains(after.Steps[firstGroupStep].Evidence, "already") {
		t.Fatalf("evidence = %q; it does not say this run had already sent one", after.Steps[firstGroupStep].Evidence)
	}
}

// A request that left this server and was never answered. The far end holds it
// and may have carried it out, so the attempt stays open, the step is unknown,
// and nothing is sent again.
func TestATrafficSwitchWhoseAnswerWasLostIsUnknownAndStaysOpen(t *testing.T) {
	f := newGroupStepFixture(t)
	f.hook.silent = true
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	run := f.startGroupRun(stepTrafficSwitch)
	after := f.advance(run.ID)

	if after.Steps[firstGroupStep].Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", after.Steps[firstGroupStep].Status, after.Steps[firstGroupStep].Evidence)
	}
	open, inFlight := f.memory.OpenTrafficSwitchAttempt(f.groupID)
	if !inFlight {
		t.Fatal("the attempt closed on a lost answer, so nothing refuses the next switch")
	}
	if open.Outcome != domain.TrafficUnknown {
		t.Fatalf("attempt outcome = %s", open.Outcome)
	}
	f.server.advanceRun(context.Background(), run.ID)
	if requests, _, _ := f.hook.seen(); requests != 1 {
		t.Fatalf("the far end saw %d requests over a lost answer", requests)
	}
}

// A far end that refused the request. Every part of this switch is proven not
// to have taken effect, which is a finding and not a silence, so the step fails
// and the procedure's own policy decides what happens next.
func TestATrafficSwitchProvenNotToHaveTakenEffectFails(t *testing.T) {
	f := newGroupStepFixture(t)
	f.hook.status = http.StatusInternalServerError
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	run := f.startGroupRun(stepTrafficSwitch)
	after := f.advance(run.ID)

	traffic := after.Steps[firstGroupStep]
	if traffic.Status != domain.RunStepFailed {
		t.Fatalf("step = %s, evidence %q", traffic.Status, traffic.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
}

// A switch every declared resolver agrees with is the only thing that finishes
// this step.
func TestATrafficSwitchEveryResolverAgreesWithFinishes(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := startFakeDNS(t, map[string]string{"core.example.com|A": "198.51.100.10"}, 1)
	f.saveTrafficSwitch(domain.TrafficSwitch{DNS: &domain.TrafficDNSPlan{
		Server: fake.Addr, Zone: "example.com", TSIGRef: "tsig-core",
		Records:        []domain.TrafficRecord{{Name: "core.example.com", Type: "A", Value: "203.0.113.10", TTL: 30}},
		Resolvers:      []string{fake.Addr},
		TimeoutSeconds: 2,
	}})
	run := f.startGroupRun(stepTrafficSwitch)
	after := f.advance(run.ID)

	traffic := after.Steps[firstGroupStep]
	if traffic.Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q, error %q", traffic.Status, traffic.Evidence, traffic.Error)
	}
	if after.Status != domain.RunSucceeded {
		t.Fatalf("run = %s", after.Status)
	}
	// How long customers may keep the old address is the number nobody can read
	// again afterwards, so the step's record carries it.
	if !strings.Contains(traffic.Evidence, "old address") {
		t.Fatalf("evidence = %q; it does not say how long the old address may be held", traffic.Evidence)
	}
}

// ---- service.prove ----

// Every check answered, which is the only way this step finishes.
func TestTheServiceProofFinishesWhenEveryCheckAnswered(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusOK, 0)
	f.httpCheck("check-front", recoveryNode, fake.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q, error %q", prove.Status, prove.Evidence, prove.Error)
	}
	if !strings.Contains(prove.Evidence, "check-front") {
		t.Fatalf("evidence = %q; it does not name the check that answered", prove.Evidence)
	}
	// What a reading leaves open is never left off the record.
	if !strings.Contains(prove.Evidence, "not") {
		t.Fatalf("evidence = %q; it does not say what this proof does not cover", prove.Evidence)
	}
}

// The way home comes up on the original side, so that is the side asked. The
// recovery side is the one being left, and it answering proves nothing.
func TestTheServiceProofOfAWayHomeAsksTheOriginalSide(t *testing.T) {
	f := newGroupStepFixture(t)
	up, down := fakeService(t, http.StatusOK, 0), fakeService(t, http.StatusInternalServerError, 0)
	f.httpCheck("check-home", engineNode, up.URL, 3, http.StatusOK)
	f.httpCheck("check-left", recoveryNode, down.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	stored, _, err := f.runs.Run(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected := stored.UpdatedAt
	stored.Kind, stored.UpdatedAt = domain.PlanFailback, expected.Add(time.Millisecond)
	if err := f.runs.SaveRun(context.Background(), stored, expected, nil, nil); err != nil {
		t.Fatal(err)
	}
	prove := f.advance(run.ID).Steps[firstGroupStep]
	if prove.Status != domain.RunStepSucceeded || !strings.Contains(prove.Evidence, "check-home") ||
		strings.Contains(prove.Evidence, "check-left") {
		t.Fatalf("step = %s, evidence %q, error %q", prove.Status, prove.Evidence, prove.Error)
	}
}

// A timeout is never "up". It says you were not told, so the step rests unknown
// and a person is asked -- and in particular the procedure does not go on to
// tell the people waiting that the service is back.
func TestATimeoutIsNeverUpForTheServiceProof(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusOK, 2*time.Second)
	f.httpCheck("check-slow", recoveryNode, fake.URL, 1, http.StatusOK)
	run := f.startGroupRun(stepServiceProve, stepStatus)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q; a timeout was read as the service being up", prove.Status, prove.Evidence)
	}
	if after.Status != domain.RunNeedsPerson {
		t.Fatalf("run = %s, want %s", after.Status, domain.RunNeedsPerson)
	}
	if after.Steps[firstGroupStep+1].Status != domain.RunStepPending {
		t.Fatalf("the step after it is %s; a procedure does not go past a proof nobody could take", after.Steps[firstGroupStep+1].Status)
	}
	// The record says which check was not answered and what the silence covers,
	// because "unknown" with nothing beside it is read as "probably fine".
	for _, want := range []string{"check-slow", string(domain.ServiceCheckUnknown), "did not answer"} {
		if !strings.Contains(prove.Evidence, want) {
			t.Fatalf("evidence = %q; it does not say %q", prove.Evidence, want)
		}
	}
}

// A group of services, each with a timeout of its own, must not be able to hold
// a recovery open past the limit the procedure set. The step's own deadline
// bounds the whole proof, and a check cut off by it is a check nobody could
// take -- which is unknown, and still not a pass.
func TestTheServiceProofStopsAtTheLimitTheProcedureSet(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusOK, 5*time.Second)
	f.httpCheck("check-slow", recoveryNode, fake.URL, int(domain.ServiceCheckTimeoutMax), http.StatusOK)
	run := f.startGroupRun(`{"name":"Prove the service answers","kind":"server","operation":"service.prove","timeoutSeconds":1}`)

	started := time.Now()
	after := f.advance(run.ID)
	took := time.Since(started)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", prove.Status, prove.Evidence)
	}
	// Inside the 5 seconds the service takes to answer, let alone the 30 the
	// check itself allows. That is the point of the test: the step gave up on
	// the procedure's own limit rather than on the check's.
	if took > 4*time.Second {
		t.Fatalf("the step took %s; the procedure's own limit did not bound it", took)
	}
}

// One check that answered and failed, beside none that are unknown. That is a
// finding, so the step fails.
func TestAServiceCheckThatAnsweredAndFailedFailsTheProof(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusServiceUnavailable, 0)
	f.httpCheck("check-front", recoveryNode, fake.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepFailed {
		t.Fatalf("step = %s, evidence %q", prove.Status, prove.Evidence)
	}
	if !strings.Contains(prove.Evidence, string(domain.ServiceCheckNotAsExpected)) {
		t.Fatalf("evidence = %q; it does not say the service answered with something else", prove.Evidence)
	}
}

// One check unknown beside one that answered is unknown for the whole step: a
// proof with a hole in it is not a proof.
func TestOneCheckNobodyCouldReadMakesTheWholeProofUnknown(t *testing.T) {
	f := newGroupStepFixture(t)
	good := fakeService(t, http.StatusOK, 0)
	slow := fakeService(t, http.StatusOK, 2*time.Second)
	f.httpCheck("check-front", recoveryNode, good.URL, 3, http.StatusOK)
	f.httpCheck("check-back", recoveryNode, slow.URL, 1, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", prove.Status, prove.Evidence)
	}
	// Both readings are on the record. The one that answered is not left out
	// because the other did not.
	for _, want := range []string{"check-front", "check-back"} {
		if !strings.Contains(prove.Evidence, want) {
			t.Fatalf("evidence = %q; it does not name %q", prove.Evidence, want)
		}
	}
}

// A procedure that proves one service at a time names its check.
func TestTheServiceProofAsksOnlyTheCheckTheProcedureNames(t *testing.T) {
	f := newGroupStepFixture(t)
	good := fakeService(t, http.StatusOK, 0)
	bad := fakeService(t, http.StatusServiceUnavailable, 0)
	f.httpCheck("check-front", recoveryNode, good.URL, 3, http.StatusOK)
	f.httpCheck("check-back", recoveryNode, bad.URL, 3, http.StatusOK)
	run := f.startGroupRun(`{"name":"Prove the service answers","kind":"server","operation":"service.prove","parameters":{"check":"check-front"}}`)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s, evidence %q", prove.Status, prove.Evidence)
	}
	if strings.Contains(prove.Evidence, "check-back") {
		t.Fatalf("evidence = %q; it asked a check the procedure did not name", prove.Evidence)
	}
	if asked := bad.asked.Load(); asked != 0 {
		t.Fatalf("the check the procedure did not name was asked %d times", asked)
	}
}

// A group whose recovery side has no check at all. Nothing was asked, so
// nothing is proven, and the step says so rather than finishing.
func TestAGroupWithNoServiceChecksProvesNothing(t *testing.T) {
	f := newGroupStepFixture(t)
	run := f.startGroupRun(stepServiceProve)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q", prove.Status, prove.Evidence)
	}
	if !strings.Contains(prove.Error, "service check") {
		t.Fatalf("error = %q; it does not say what this group has not got", prove.Error)
	}
}

// A check on the side being left behind is not what a recovery proves. Asking
// it would read the old primary answering as the recovery side being up.
func TestTheServiceProofAsksTheRecoverySideAndNotTheSideBeingLeft(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusOK, 0)
	f.httpCheck("check-old-primary", engineNode, fake.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	after := f.advance(run.ID)

	prove := after.Steps[firstGroupStep]
	if prove.Status != domain.RunStepUnknown {
		t.Fatalf("step = %s, evidence %q; the old primary's own check proved the recovery side", prove.Status, prove.Evidence)
	}
	if !strings.Contains(prove.Error, "recovery side") {
		t.Fatalf("error = %q; it does not say the check it found is on the wrong side", prove.Error)
	}
	if asked := fake.asked.Load(); asked != 0 {
		t.Fatalf("the old primary's own check was asked %d times", asked)
	}
}

// A restart in the middle of the proof. Nothing outside this server changed, so
// the step is read again and reaches the same verdict.
func TestTheServiceProofSurvivesARestartInTheMiddle(t *testing.T) {
	f := newGroupStepFixture(t)
	fake := fakeService(t, http.StatusOK, 0)
	f.httpCheck("check-front", recoveryNode, fake.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepServiceProve)
	if after := f.advance(run.ID); after.Steps[firstGroupStep].Status != domain.RunStepSucceeded {
		t.Fatalf("step = %s", after.Steps[firstGroupStep].Status)
	}

	f.crashBefore(run.ID, firstGroupStep)
	f.server.ResumeRunbookRuns(context.Background())
	if after := f.readGroupRun(run.ID); after.Steps[firstGroupStep].Status != domain.RunStepSucceeded {
		t.Fatalf("a restart settled the proof differently: %s", after.Steps[firstGroupStep].Status)
	}
}

// ---- all three ----

// A run whose group has been deleted since it started. Every one of the three
// reads that group, so none of them can say anything, and none of them guesses.
func TestEveryGroupStepRestsUnknownWhenTheGroupIsGone(t *testing.T) {
	for _, step := range []string{stepStandbyPosition, stepTrafficSwitch, stepServiceProve} {
		t.Run(step, func(t *testing.T) {
			f := newGroupStepFixture(t)
			run := f.startGroupRun(step)
			if err := f.memory.DeleteProtectionGroup(f.groupID, f.memory.ProtectionMembers(f.groupID)); err != nil {
				t.Fatal(err)
			}
			after := f.advance(run.ID)
			if after.Steps[firstGroupStep].Status != domain.RunStepUnknown {
				t.Fatalf("step = %s, evidence %q", after.Steps[firstGroupStep].Status, after.Steps[firstGroupStep].Evidence)
			}
			if after.Status != domain.RunNeedsPerson {
				t.Fatalf("run = %s", after.Status)
			}
			if !strings.Contains(after.Steps[firstGroupStep].Evidence, f.groupID) {
				t.Fatalf("evidence = %q; it does not name the group it could not read", after.Steps[firstGroupStep].Evidence)
			}
		})
	}
}

// Nothing a group step writes into a run carries a credential, and a run is the
// most widely read record this product keeps.
func TestNothingAGroupStepWritesCarriesACredential(t *testing.T) {
	f := newGroupStepFixture(t)
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	f.standbyBehind(4)
	fake := fakeService(t, http.StatusOK, 0)
	f.httpCheck("check-front", recoveryNode, fake.URL, 3, http.StatusOK)
	run := f.startGroupRun(stepStandbyPosition, stepTrafficSwitch, stepServiceProve)
	f.advance(run.ID)

	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID, "alice", "", ""))
	for _, secret := range []string{testTSIGSecret, testWebhookTokn} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the run carries %q: %s", secret, raw)
		}
	}
}

// What a procedure did outside this server is on the audit log, the same as the
// same work asked for by hand, and it names the run that did it. The question
// after a bad night is "who moved the traffic at 03:14 and what answered", and
// the steps nobody was watching a screen for are the ones that have to answer it.
func TestWhatAProcedureDidOutsideThisServerIsOnTheAuditLog(t *testing.T) {
	f := newGroupStepFixture(t)
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	fake := fakeService(t, http.StatusOK, 0)
	f.httpCheck("check-api", recoveryNode, fake.URL, 5, http.StatusOK)
	// Two runs, because a webhook-only switch rests unknown and a run that is
	// asking a person does not walk on to the next step.
	// The proof first, because it finishes and lets go of the node; the switch
	// second, because a webhook-only one rests unknown and holds on.
	proved := f.startGroupRun(stepServiceProve)
	f.advance(proved.ID)
	moved := f.startGroupRun(stepTrafficSwitch)
	f.advance(moved.ID)
	runOf := map[string]domain.RunbookRun{
		domain.AuditTrafficSwitch:   moved,
		domain.AuditServiceCheckRun: proved,
	}

	// Visible is not optional: store.Memory.AuditPage calls it for every event.
	page, err := f.memory.AuditPage(context.Background(), store.AuditQuery{
		Limit: 200, Visible: func(store.AuditKey) bool { return true },
	})
	if err != nil {
		t.Fatalf("audit page: %v", err)
	}
	seen := map[string]domain.AuditEvent{}
	for _, event := range page.Items {
		for action, run := range runOf {
			if event.Action == action && event.Metadata["runId"] == run.ID {
				seen[action] = event
			}
		}
	}
	for action, run := range runOf {
		event, ok := seen[action]
		if !ok {
			t.Fatalf("no %s event names run %s; a procedure's reach outside is off the record", action, run.ID)
		}
		if event.Actor != run.RequestedBy {
			t.Fatalf("%s actor = %q, want the person who asked for the recovery (%q)", action, event.Actor, run.RequestedBy)
		}
		if event.Metadata["outcome"] == "" {
			t.Fatalf("%s carries no outcome; the record does not say what answered", action)
		}
		if !strings.Contains(event.Metadata["source"], "the procedure") {
			t.Fatalf("%s source = %q; it does not say a procedure did this", action, event.Metadata["source"])
		}
	}
}

// traffic.switch is write-enabling: it lets the recovery side take traffic. So
// it is held to the record as well as to the procedure, and a run that reaches
// it with a fence that never settled is refused at beginStep -- before the step
// runs, not by the step. Asserted here rather than worked round, because a
// switch sent while the old primary may still be answering is the split this
// whole feature exists to prevent.
func TestATrafficSwitchIsRefusedWhileAFenceHasNotSettled(t *testing.T) {
	f := newGroupStepFixture(t)
	f.saveTrafficSwitch(f.webhookOnlySwitch())
	run := f.startGroupRun(stepTrafficSwitch)

	// The fence ran and nobody could prove it: unknown, not succeeded, which is
	// the state SettledFences does not count.
	stored := f.readGroupRun(run.ID)
	stored.Steps[0].Status = domain.RunStepUnknown
	stored.Status, stored.Cursor = domain.RunRunning, firstGroupStep
	expected := stored.UpdatedAt
	stored.UpdatedAt = expected.Add(time.Millisecond)
	if err := f.server.runs.SaveRun(context.Background(), stored, expected, nil, nil); err != nil {
		t.Fatal(err)
	}

	after := f.advance(run.ID)
	switch step := after.Steps[firstGroupStep]; step.Status {
	case domain.RunStepSucceeded, domain.RunStepDispatched:
		t.Fatalf("the switch was carried out past an unsettled fence: step = %s, evidence %q", step.Status, step.Evidence)
	}
	if after.Status == domain.RunSucceeded {
		t.Fatalf("run = %s; it walked past an unsettled fence", after.Status)
	}
	// Nothing was sent to the far end, which is the part that matters.
	// And the reason on the record is the fence, not something this step
	// happened to find: a pass for the wrong reason is not a pass.
	if words := after.Steps[firstGroupStep].Error + after.Steps[firstGroupStep].Evidence; !strings.Contains(words, engineNode) {
		t.Fatalf("the record says %q; it does not name the server whose fence never settled", words)
	}
	if sent, _, _ := f.hook.seen(); sent != 0 {
		t.Fatalf("the far end saw %d requests; the switch was sent while a fence was unsettled", sent)
	}
}
