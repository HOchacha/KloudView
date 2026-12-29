package domain

import (
	"strings"
	"testing"
	"time"
)

// The invariant these tests hold the engine to is the whole product's first
// promise: nothing on the recovery side is promoted, given an address or given
// traffic until every server that could still write has been stopped from
// writing, by proof or by two people's word.
//
// It is checked over the procedure as a graph rather than as a list, because a
// procedure is edited, copied and hand-written, and a branch that skips the
// fence is exactly how an edited one gets round a rule read down the page.

func fenceStep(name string) RunbookStep {
	return RunbookStep{Name: name, Kind: RunStepServer, Operation: ServerStepPowerFence}
}

func attestStep(name string) RunbookStep {
	return RunbookStep{Name: name, Kind: RunStepServer, Operation: ServerStepFenceAttested}
}

func promoteStep(name string) RunbookStep {
	return RunbookStep{Name: name, Operation: "postgres.promote", Parameters: map[string]string{
		"cluster": "ledger", "systemIdentifier": "7312345678901234567",
	}}
}

func approvalStep(name string) RunbookStep {
	return RunbookStep{Name: name, Kind: RunStepApproval}
}

func branchStep(name, onTrue, onFalse, onUnknown string) RunbookStep {
	return RunbookStep{Name: name, Kind: RunStepBranch,
		Condition: &RunCondition{Fact: FactAgentOnline},
		Branch:    &RunbookBranch{OnTrue: onTrue, OnFalse: onFalse, OnUnknown: onUnknown}}
}

func TestPromoteWithNoFenceBeforeItIsRefused(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), promoteStep("Promote the standby")}
	violations := UnfencedWrites(steps)
	if len(violations) != 1 {
		t.Fatalf("a promote with nothing fenced before it: %d violations, want 1: %+v", len(violations), violations)
	}
	if violations[0].Index != 1 || violations[0].Name != "Promote the standby" {
		t.Fatalf("the violation names the wrong step: %+v", violations[0])
	}
	if !strings.Contains(violations[0].Reason, "fence") {
		t.Fatalf("the reason does not say what is missing: %q", violations[0].Reason)
	}
}

func TestFenceThenPromoteIsAllowed(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), fenceStep("Cut the power"), promoteStep("Promote")}
	if violations := UnfencedWrites(steps); len(violations) != 0 {
		t.Fatalf("a fence before the promote is the whole point: %+v", violations)
	}
}

func TestTwoPeoplesWordCountsAsAFence(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), attestStep("Send two people"), promoteStep("Promote")}
	if violations := UnfencedWrites(steps); len(violations) != 0 {
		t.Fatalf("attestation is the other way to settle a fence: %+v", violations)
	}
}

func TestHoldingTheServiceDownCountsAsAFence(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), {
		Name: "Hold the old primary down", Operation: "service.fence",
		Parameters: map[string]string{"service": "ledger-db.service"},
	}, promoteStep("Promote")}
	if violations := UnfencedWrites(steps); len(violations) != 0 {
		t.Fatalf("a service fence stops the old primary writing: %+v", violations)
	}
}

func TestABranchThatSkipsTheFenceIsRefused(t *testing.T) {
	// The edited procedure. One arm fences, the other jumps straight to the
	// promote. Read down the page a fence comes first; read as a graph it does
	// not, and the graph is what runs.
	steps := []RunbookStep{
		approvalStep("Approve"),
		branchStep("Can we reach the controller", "Cut the power", "Promote", "Promote"),
		fenceStep("Cut the power"),
		promoteStep("Promote"),
	}
	violations := UnfencedWrites(steps)
	if len(violations) != 1 {
		t.Fatalf("one arm reaches the promote unfenced: %d violations, want 1: %+v", len(violations), violations)
	}
	if violations[0].Name != "Promote" {
		t.Fatalf("the violation names the wrong step: %+v", violations[0])
	}
}

func TestABranchWhoseEveryArmFencesIsAllowed(t *testing.T) {
	steps := []RunbookStep{
		approvalStep("Approve"),
		branchStep("Does the controller answer", "Cut the power", "Send two people", "Send two people"),
		fenceStep("Cut the power"),
		branchStep("Skip the attestation", "Promote", "Promote", "Promote"),
		attestStep("Send two people"),
		promoteStep("Promote"),
	}
	if violations := UnfencedWrites(steps); len(violations) != 0 {
		t.Fatalf("both ways into the promote pass a fence: %+v", violations)
	}
}

func TestAnAddressMoveAndATrafficSwitchAreWritesToo(t *testing.T) {
	for _, step := range []RunbookStep{
		{Name: "Add the address", Operation: "vip.add", Parameters: map[string]string{"vip": "ledger-service"}},
		{Name: "Move the traffic", Kind: RunStepServer, Operation: ServerStepTrafficSwitch},
	} {
		violations := UnfencedWrites([]RunbookStep{approvalStep("Approve"), step})
		if len(violations) != 1 {
			t.Fatalf("%s with nothing fenced: %d violations, want 1", step.Name, len(violations))
		}
	}
}

func TestAStepNoPathReachesIsNotRefused(t *testing.T) {
	// A branch jumps over the promote from every outcome, so nothing arrives at
	// it. Refusing a procedure for a step that cannot run would be refusing it
	// for nothing.
	steps := []RunbookStep{
		approvalStep("Approve"),
		branchStep("Always skip", "The end", "The end", "The end"),
		promoteStep("Promote"),
		{Name: "The end", Kind: RunStepVerify, Condition: &RunCondition{Fact: FactAgentOnline}},
	}
	if violations := UnfencedWrites(steps); len(violations) != 0 {
		t.Fatalf("a step nothing reaches is not a way round the rule: %+v", violations)
	}
}

func TestEveryDangerousActionNeedsAnApprovalBeforeIt(t *testing.T) {
	dangerous := []RunbookStep{
		fenceStep("Cut the power"),
		{Name: "Hold it down", Operation: "service.fence", Parameters: map[string]string{"service": "ledger-db.service"}},
		promoteStep("Promote"),
		{Name: "Add the address", Operation: "vip.add", Parameters: map[string]string{"vip": "ledger-service"}},
		{Name: "Take the address off", Operation: "vip.remove", Parameters: map[string]string{"vip": "ledger-service"}},
		{Name: "Move the traffic", Kind: RunStepServer, Operation: ServerStepTrafficSwitch},
	}
	for _, step := range dangerous {
		unapproved := UnapprovedChanges([]RunbookStep{step})
		if len(unapproved) != 1 {
			t.Fatalf("%s with no approval before it: %d violations, want 1", step.Name, len(unapproved))
		}
		if approved := UnapprovedChanges([]RunbookStep{approvalStep("Approve"), step}); len(approved) != 0 {
			t.Fatalf("%s after an approval: %+v", step.Name, approved)
		}
	}
}

func TestWaitingForTwoPeopleIsNotItselfADangerousAction(t *testing.T) {
	// It changes nothing. It waits for two people to say what they saw, and the
	// approval the rule is about is the one before the power goes.
	if unapproved := UnapprovedChanges([]RunbookStep{attestStep("Send two people")}); len(unapproved) != 0 {
		t.Fatalf("waiting for a person is not a change: %+v", unapproved)
	}
}

func TestAnApprovalOnOnlyOneArmIsRefused(t *testing.T) {
	steps := []RunbookStep{
		branchStep("Which way", "Approve", "Cut the power", "Cut the power"),
		approvalStep("Approve"),
		fenceStep("Cut the power"),
	}
	unapproved := UnapprovedChanges(steps)
	if len(unapproved) != 1 || unapproved[0].Name != "Cut the power" {
		t.Fatalf("an arm that reaches the fence unapproved: %+v", unapproved)
	}
}

func TestTheBuiltinRecoveryProceduresPassBothRules(t *testing.T) {
	// They are what an operator copies. A rule that refused one of them would
	// be a rule nobody could follow.
	input := BuiltinInput{Service: "core-banking-api.service", Now: time.Unix(1767056047, 0).UTC()}
	for _, id := range BuiltinRunbooks() {
		book, err := BuiltinRunbook(id, input)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if violations := UnfencedWrites(book.Steps); len(violations) != 0 {
			t.Fatalf("%s writes unfenced: %+v", id, violations)
		}
		if unapproved := UnapprovedChanges(book.Steps); len(unapproved) != 0 {
			t.Fatalf("%s changes something unapproved: %+v", id, unapproved)
		}
	}
}

// ---- the third place: the run's own record ----

// runOf is a run of one procedure over some nodes, with every step pending.
func runOf(steps []RunbookStep, targets, fenceRequired []string) RunbookRun {
	run := RunbookRun{Procedure: steps, TargetIDs: targets, FenceRequired: fenceRequired}
	for index, step := range steps {
		run.Steps = append(run.Steps, RunbookRunStep{
			Index: index, Name: step.Name, Kind: RunStepKind(step),
			Operation: step.Operation, Status: RunStepPending,
		})
	}
	return run
}

func TestAProvenFenceInTheRecordLetsThePromoteGo(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), fenceStep("Cut the power"), promoteStep("Promote")}
	run := runOf(steps, []string{"node-a"}, nil)
	run.Steps[1].Status = RunStepSucceeded
	if refusal := WriteRefusedByRecord(run, 2); refusal != "" {
		t.Fatalf("a fence that finished is what the promote waits for: %s", refusal)
	}
}

func TestAPersonCarryingOnPastAnUnprovenFenceDoesNotUnlockThePromote(t *testing.T) {
	// The case the procedure checks cannot see. The fence ran, the controller
	// could not prove anything, a second person read what was found and chose
	// to carry on. The run may go on; the promote may not.
	steps := []RunbookStep{approvalStep("Approve"), fenceStep("Cut the power"), promoteStep("Promote")}
	run := runOf(steps, []string{"node-a"}, nil)
	run.Steps[1].Status = RunStepUnknown
	run.Steps[1].Decision = "a person found that this step took effect: bob"
	refusal := WriteRefusedByRecord(run, 2)
	if refusal == "" {
		t.Fatal("a promote behind an unproven fence has to stop")
	}
	for _, want := range []string{"two people", "responsibility"} {
		if !strings.Contains(refusal, want) {
			t.Fatalf("the refusal does not say %q: %s", want, refusal)
		}
	}
}

func TestEveryNodeThatCouldWriteHasToBeSettled(t *testing.T) {
	steps := []RunbookStep{
		approvalStep("Approve"),
		RunbookStep{Name: "Hold the old primary down", TargetID: "node-a", Operation: "service.fence",
			Parameters: map[string]string{"service": "ledger-db.service"}},
		RunbookStep{Name: "Promote", TargetID: "node-b", Operation: "postgres.promote",
			Parameters: map[string]string{"cluster": "ledger", "systemIdentifier": "7312345678901234567"}},
	}
	run := runOf(steps, []string{"node-a", "node-b"}, []string{"node-a", "node-batch"})
	run.Steps[1].Status = RunStepSucceeded
	refusal := WriteRefusedByRecord(run, 2)
	if !strings.Contains(refusal, "node-batch") {
		t.Fatalf("the refusal has to name the server nobody fenced: %s", refusal)
	}
	if strings.Contains(refusal, "node-a ") {
		t.Fatalf("the refusal names a server that was fenced: %s", refusal)
	}
	run.FenceRequired = []string{"node-a"}
	if refusal := WriteRefusedByRecord(run, 2); refusal != "" {
		t.Fatalf("every node that could write is settled: %s", refusal)
	}
}

func TestAFenceOnOneNodeSettlesOnlyThatNode(t *testing.T) {
	steps := []RunbookStep{
		approvalStep("Approve"),
		RunbookStep{Name: "Hold one down", TargetID: "node-a", Operation: "service.fence",
			Parameters: map[string]string{"service": "ledger-db.service"}},
		promoteStep("Promote"),
	}
	run := runOf(steps, []string{"node-a", "node-b"}, []string{"node-a", "node-b"})
	run.Steps[1].Status = RunStepSucceeded
	settled := SettledFences(run)
	if len(settled) != 1 || settled[0].NodeID != "node-a" || settled[0].How != SettledHeld {
		t.Fatalf("a step that names its node settles that node and no other: %+v", settled)
	}
}

func TestAStepThatChangesNothingIsNeverRefusedByTheRecord(t *testing.T) {
	steps := []RunbookStep{approvalStep("Approve"), {Name: "Look", Kind: RunStepVerify,
		Condition: &RunCondition{Fact: FactAgentOnline}}}
	run := runOf(steps, []string{"node-a"}, []string{"node-a"})
	for index := range steps {
		if refusal := WriteRefusedByRecord(run, index); refusal != "" {
			t.Fatalf("step %d writes nothing and was refused: %s", index, refusal)
		}
	}
}

func TestAStepNamingANodeTheRunDoesNotCarryActsOnNothing(t *testing.T) {
	step := RunbookStep{Name: "Fence", TargetID: "node-gone", Operation: "service.fence"}
	if targets := StepTargets(step, []string{"node-a"}); len(targets) != 0 {
		t.Fatalf("a step naming a node this run does not carry must act on nothing, not on all of them: %v", targets)
	}
	if targets := StepTargets(RunbookStep{Name: "Fence"}, []string{"node-a", "node-b"}); len(targets) != 2 {
		t.Fatalf("a step naming no node acts on every target: %v", targets)
	}
}

// The run's own procedure is a second source of which servers must be settled,
// independent of what the group said.
//
// This exists because FenceRequired travels through a store, and a store that
// did not write it would leave the engine holding a two-host failover to
// nothing more than "some fence somewhere settled" -- which on a primary side
// of two hosts is exactly two writers. The procedure cannot go missing: it is
// the thing the run is made of.
func TestAFenceThatRanAndDidNotSettleRefusesTheWriteEvenWithNoGroupBehindIt(t *testing.T) {
	run := RunbookRun{
		TargetIDs: []string{"node-a", "node-b"},
		Procedure: []RunbookStep{
			{Name: "Hold A down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-a"},
			{Name: "Hold B down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-b"},
			{Name: "Promote", Kind: RunStepAction, Operation: "postgres.promote", TargetID: "node-c"},
		},
		Steps: []RunbookRunStep{
			{Index: 0, Name: "Hold A down", Operation: "service.fence", Status: RunStepSucceeded,
				Evidence: SettledProven},
			{Index: 1, Name: "Hold B down", Operation: "service.fence", Status: RunStepUnknown},
			{Index: 2, Name: "Promote", Operation: "postgres.promote", Status: RunStepPending},
		},
	}
	// FenceRequired is deliberately empty: this is the run as it comes back
	// from a store that dropped it.
	refusal := WriteRefusedByRecord(run, 2)
	if refusal == "" {
		t.Fatal("A settled and B unsettled let a promote through: that is two writers")
	}
	if !strings.Contains(refusal, "node-b") {
		t.Fatalf("the refusal does not name the server still writing: %s", refusal)
	}
	if strings.Contains(refusal, "node-a") {
		t.Fatalf("the refusal names a server that did settle: %s", refusal)
	}
}

func TestEveryServerTheGroupNamedAndEveryOneItsFenceStepsAimedAtMustSettle(t *testing.T) {
	run := RunbookRun{
		GroupID: "group-ledger", FenceRequired: []string{"node-a"},
		TargetIDs: []string{"node-a", "node-b"},
		Procedure: []RunbookStep{
			{Name: "Hold A down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-a"},
			{Name: "Hold B down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-b"},
			{Name: "Promote", Kind: RunStepAction, Operation: "postgres.promote", TargetID: "node-c"},
		},
		Steps: []RunbookRunStep{
			{Index: 0, Name: "Hold A down", Operation: "service.fence", Status: RunStepSucceeded,
				Evidence: SettledProven},
			{Index: 1, Name: "Hold B down", Operation: "service.fence", Status: RunStepFailed},
			{Index: 2, Name: "Promote", Operation: "postgres.promote", Status: RunStepPending},
		},
	}
	// The group named only A. The procedure fenced B as well, and B did not
	// settle. Satisfying the group's list is not enough.
	refusal := WriteRefusedByRecord(run, 2)
	if refusal == "" || !strings.Contains(refusal, "node-b") {
		t.Fatalf("a server the procedure fenced and never settled did not refuse the write: %q", refusal)
	}
}

func TestAFenceStepAfterTheWriteIsNotRequiredBeforeIt(t *testing.T) {
	// Only the fences BEFORE this step are read. A procedure with a fence
	// after a write is a procedure the saving check refuses, but the runtime
	// gate must not deadlock on one that exists.
	run := RunbookRun{
		TargetIDs: []string{"node-a", "node-b"},
		Procedure: []RunbookStep{
			{Name: "Hold A down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-a"},
			{Name: "Promote", Kind: RunStepAction, Operation: "postgres.promote", TargetID: "node-c"},
			{Name: "Hold B down", Kind: RunStepAction, Operation: "service.fence", TargetID: "node-b"},
		},
		Steps: []RunbookRunStep{
			{Index: 0, Name: "Hold A down", Operation: "service.fence", Status: RunStepSucceeded,
				Evidence: SettledProven},
			{Index: 1, Name: "Promote", Operation: "postgres.promote", Status: RunStepPending},
			{Index: 2, Name: "Hold B down", Operation: "service.fence", Status: RunStepPending},
		},
	}
	if refusal := WriteRefusedByRecord(run, 1); refusal != "" {
		t.Fatalf("a fence that has not come round yet blocked the write for ever: %s", refusal)
	}
}
