package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The same rule read from the other end: a real failover, declared and
// approved, has to go through it.
//
// A rule that refuses every attack and also refuses the thing the product is
// for has closed nothing; it has only moved the failure to the night. So the
// first test here is the one that matters most, and every other test in this
// file takes that same run away from allowed in exactly one direction.

// liveRun reads a run from the record, which is what the engine advances.
func (f *drFixture) liveRun(runID string) domain.RunbookRun {
	f.t.Helper()
	run, ok, err := f.runs.Run(context.Background(), runID)
	if err != nil || !ok {
		f.t.Fatalf("reading %s -> %v %v", runID, ok, err)
	}
	return run
}

// startedFailover declares, approves and starts one, and answers with the run.
func (f *drFixture) startedFailover() domain.RunbookRun {
	f.t.Helper()
	approved := f.approved(f.declared())
	got := f.startAs(drApprover, approved.ID, domain.PlanFailover, f.fingerprint())
	if got.Code != http.StatusCreated {
		f.t.Fatalf("starting the failover = %d %s", got.Code, got.Body.String())
	}
	return f.liveRun(decodeRunView(f.t, got.Body.Bytes()).ID)
}

// settleFences marks every fence step of this run as having settled, which is
// what the fence steps themselves do when the host answers. It is done by hand
// because what these tests are about is the step after the fence.
func (f *drFixture) settleFences(run domain.RunbookRun) domain.RunbookRun {
	f.t.Helper()
	now := time.Now().UTC()
	stored := f.liveRun(run.ID)
	for index := range stored.Steps {
		declared := stored.Procedure[stored.Steps[index].Index]
		switch {
		case domain.RunStepKind(declared) == domain.RunStepApproval,
			domain.FenceProvingStep(declared):
			stored.Steps[index].Status = domain.RunStepSucceeded
			stored.Steps[index].FinishedAt = &now
		}
	}
	return stored
}

// firstWriteStep is the first step of this run that would let a side write.
func firstWriteStep(t *testing.T, run domain.RunbookRun) int {
	t.Helper()
	for index, step := range run.Procedure {
		if len(domain.StepWriteClaims(step, run.TargetIDs)) > 0 {
			return index
		}
	}
	t.Fatalf("this procedure has no step that writes: %+v", run.Procedure)
	return -1
}

// ---- the failover the product is for ----

// A declared, approved failover of the group, with the old primary settled,
// reaches its promote. Nothing in the ownership rule stands in its way: the
// cluster belongs to this group, this run is this group's failover, it carries
// the declaration that authorised it, and the one server that could still be
// writing has been stopped.
func TestADeclaredFailoverReachesItsPromote(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	index := firstWriteStep(t, run)
	if refusal := f.server.writeRefused(context.Background(), run, index); refusal != "" {
		t.Fatalf("the failover this product exists for was refused at %q: %s", run.Procedure[index].Name, refusal)
	}
}

// And every write-enabling step of it, not only the first. The promote, the
// start of the group's own unit on the recovery side and the address move all
// come after the fence, and a rule that let the promote through and stopped the
// address would have broken the failover just as completely.
func TestEveryWriteOfADeclaredFailoverIsAllowedOnceTheOldPrimaryIsSettled(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	writes := 0
	for index, step := range run.Procedure {
		if len(domain.StepWriteClaims(step, run.TargetIDs)) == 0 {
			continue
		}
		writes++
		if refusal := f.server.writeRefused(context.Background(), run, index); refusal != "" {
			t.Errorf("%q was refused: %s", step.Name, refusal)
		}
	}
	if writes == 0 {
		t.Fatal("this plan holds no step that writes, so the test proved nothing")
	}
}

// With nothing settled, the same run is refused at its first write and the
// refusal names the server that could still be writing. This is the rule doing
// its own job inside the run it was written for.
func TestADeclaredFailoverWithNothingSettledIsRefusedAtItsFirstWrite(t *testing.T) {
	f := newDRFixture(t)
	run := f.startedFailover()
	index := firstWriteStep(t, run)
	refusal := f.server.writeRefused(context.Background(), run, index)
	if refusal == "" {
		t.Fatalf("%q was allowed with the old primary untouched", run.Procedure[index].Name)
	}
	if !strings.Contains(refusal, drPrimaryNode) {
		t.Fatalf("the refusal does not name the server that could still be writing: %s", refusal)
	}
}

// ---- the group edited after the approval ----

// The approver read a plan that fenced one server. Between their approval and
// the promote, somebody put a third host into the group, holding a source of
// the same cluster. That host could be writing and nothing in this run has
// stopped it, and the run says nothing about it: its fence list was written
// before the host existed.
//
// It is caught because the derivation is run again at the step rather than kept
// from the start.
func TestAHostAddedToTheGroupAfterTheApprovalIsRefusedAtTheNextWrite(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	index := firstWriteStep(t, run)
	if refusal := f.server.writeRefused(context.Background(), run, index); refusal != "" {
		t.Fatalf("the run was already refused before the group was edited: %s", refusal)
	}

	f.memory.UpsertResource(domain.Resource{ID: "node-third", Name: "node-third",
		Type: domain.ResourceNode, AgentID: "agent-third"})
	group := f.group
	group.Sources = append(group.Sources, domain.ProtectionSource{
		ID: "source-third", Kind: domain.SourcePostgreSQLReplication, NodeID: "node-third", Name: drCluster,
	})
	f.memory.PutProtectionGroup(group)

	refusal := f.server.writeRefused(context.Background(), run, index)
	if refusal == "" {
		t.Fatal("a host added to the group after the approval could still be writing, and the promote was allowed")
	}
	if !strings.Contains(refusal, "node-third") {
		t.Fatalf("the refusal does not name the host that was added: %s", refusal)
	}
}

// The same again, from the other side: a host that was not in the group and has
// begun reporting that it holds a primary of this exact cluster. Nobody edited
// anything; the fleet changed under the run.
func TestAHostThatBeganReportingAPrimaryIsRefusedAtTheNextWrite(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	index := firstWriteStep(t, run)

	f.memory.UpsertResource(domain.Resource{ID: "node-other", Name: "node-other",
		Type: domain.ResourceNode, AgentID: "agent-other"})
	now := time.Now().UTC()
	report := domain.ProtectionReport{
		Schema: 1, ObservedAt: now,
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: drCluster, Source: "/var/run/postgresql:5432", ObservedAt: now, State: domain.ProtectionRead,
			},
			Engine: domain.ProtectionEnginePostgreSQL,
			Cluster: &domain.ProtectionCluster{
				Role: domain.ProtectionRolePrimary, SystemIdentifier: drSystemIdentifier,
				TimelineID: 3, DatabaseName: "ledger",
			},
		}},
	}
	if _, err := f.protection.SaveProtectionReport(context.Background(), domain.StoredProtectionReport{
		NodeID: "node-other", AgentID: "agent-other", ObservedAt: now, ReceivedAt: now, Since: now,
		Signature: domain.ProtectionSignature(report), Report: report,
	}); err != nil {
		t.Fatal(err)
	}

	refusal := f.server.writeRefused(context.Background(), run, index)
	if refusal == "" {
		t.Fatal("another host reports a primary of this very cluster, and the promote was allowed")
	}
	if !strings.Contains(refusal, "node-other") {
		t.Fatalf("the refusal does not name it: %s", refusal)
	}
}

// ---- a person who chose to carry on ----

// A fence that came back unknown and a person who read what was found and chose
// "continue" is somebody taking responsibility. It settles nothing, and the
// ownership rule does not read the choice at all: it reads who could write.
func TestCarryingOnPastAnUnprovenFenceDoesNotSettleTheServerThatCouldWrite(t *testing.T) {
	f := newDRFixture(t)
	run := f.startedFailover()
	index := firstWriteStep(t, run)
	now := time.Now().UTC()
	stored := f.liveRun(run.ID)
	// Every fence step ran out of time and came back unknown, which is exactly
	// what the run looks like when a person has chosen to go on past one.
	for i := range stored.Steps {
		declared := stored.Procedure[stored.Steps[i].Index]
		if domain.FenceProvingStep(declared) {
			stored.Steps[i].Status = domain.RunStepUnknown
			stored.Steps[i].FinishedAt = &now
		}
	}
	refusal := f.server.writeRefused(context.Background(), stored, index)
	if refusal == "" {
		t.Fatal("a person's choice to carry on was read as a fence")
	}
	if !strings.Contains(refusal, drPrimaryNode) {
		t.Fatalf("the refusal does not name the server that could still be writing: %s", refusal)
	}
}

// ---- two groups over one thing ----

// Two protection groups that each declare a replicated source of the same name.
// Nothing can say which group's failover a promote of it would be, so it is
// refused and the refusal names both, which is how the operator finds out their
// two groups are describing one cluster.
func TestAClusterTwoGroupsBothClaimIsRefusedNamingBoth(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	index := firstWriteStep(t, run)

	f.memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "group-twin", Name: "Twin", PrimarySiteID: f.seoul, RecoverySiteID: f.busan,
		ProfileID: "finance", Owner: domain.Principal{Kind: domain.PrincipalUser, ID: drDeclarer},
		Sources: []domain.ProtectionSource{
			{ID: "source-twin", Kind: domain.SourcePostgreSQLReplication, NodeID: drPrimaryNode, Name: drCluster},
		},
	})

	refusal := f.server.writeRefused(context.Background(), run, index)
	if refusal == "" {
		t.Fatal("two groups claim this cluster and the promote was allowed")
	}
	for _, want := range []string{f.group.Name, "Twin", "which of them"} {
		if !strings.Contains(refusal, want) {
			t.Fatalf("the refusal does not say %q: %s", want, refusal)
		}
	}
}

// ---- a cluster nothing in this server knows about ----

// A hand-written promote of a cluster no group declares and no host reports.
// Nothing here can place it, so every other server this run names has to have
// been stopped from writing -- which is the whole of what a run can do about a
// thing nobody recorded. One of them was left alone, and that is how an
// unrelated fence stands in for the real one.
func TestAPromoteOfAClusterNothingKnowsAboutIsRefusedWhileAServerIsUntouched(t *testing.T) {
	f := newDRFixture(t)
	run := f.startedFailover()
	index := firstWriteStep(t, run)
	run.Procedure[index] = domain.RunbookStep{
		Name: "Promote something else", TargetID: drRecoveryNode, Operation: "postgres.promote",
		Parameters: map[string]string{"cluster": "nowhere", "systemIdentifier": "7399999999999999999"},
	}
	if refusal := f.server.writeRefused(context.Background(), run, index); refusal == "" {
		t.Fatal("a cluster this server knows nothing about was promoted with a server still writing")
	}
	// The record's own rule speaks first here, because the group named the old
	// primary. What this test is about is the half that reads the records, so
	// it is read on its own as well.
	refusal := f.server.writeRefusedByOwnership(context.Background(), run, index)
	if refusal == "" {
		t.Fatal("the records let a cluster they know nothing about be promoted")
	}
	for _, want := range []string{"nowhere", "protection group", drPrimaryNode} {
		if !strings.Contains(refusal, want) {
			t.Fatalf("the refusal does not say %q: %s", want, refusal)
		}
	}
}

// And the stop the rule leaves open. The same promote, with every other server
// this run names stopped from writing, goes through. A customer whose cluster
// is not in a protection group still has the hand-written procedure this
// product shipped before groups existed, and that procedure fences the old
// primary before it promotes; refusing it would be refusing on no evidence
// rather than on evidence of danger.
func TestAPromoteOfAClusterNothingKnowsAboutIsAllowedOnceEveryServerIsStopped(t *testing.T) {
	f := newDRFixture(t)
	run := f.settleFences(f.startedFailover())
	index := firstWriteStep(t, run)
	run.Procedure[index] = domain.RunbookStep{
		Name: "Promote something else", TargetID: drRecoveryNode, Operation: "postgres.promote",
		Parameters: map[string]string{"cluster": "nowhere", "systemIdentifier": "7399999999999999999"},
	}
	if refusal := f.server.writeRefused(context.Background(), run, index); refusal != "" {
		t.Fatalf("every other server this run names was stopped, and it was still refused: %s", refusal)
	}
}

// ---- two runs over one group ----

// Two failovers of one group at once would be two sets of fences and two
// promotes, each reading the other's half-done work. It cannot happen, and the
// reason is worth holding in a test: one declaration authorises one run, a
// group holds one live declaration, and a node carries one procedure at a time.
func TestTwoRunsOverOneGroupCannotBothBeStarted(t *testing.T) {
	f := newDRFixture(t)
	first := f.approved(f.declared())
	if got := f.startAs(drApprover, first.ID, domain.PlanFailover, ""); got.Code != http.StatusCreated {
		t.Fatalf("starting the first failover = %d %s", got.Code, got.Body.String())
	}
	// A second declaration for the same group, while the first is under way.
	second := f.as(drDeclarer, http.MethodPost, f.declarePath(),
		`{"event":"`+domain.EventServerLost+`","observed":"the ledger primary does not answer",`+
			`"why":"a second person wants their own run"}`)
	if second.Code == http.StatusCreated {
		t.Fatalf("a second declaration stands for a group whose failover is running: %s", second.Body.String())
	}
	if f.runCount() != 1 {
		t.Fatalf("%d runs are under way for one group", f.runCount())
	}
}
