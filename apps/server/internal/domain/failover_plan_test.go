package domain

import (
	"strings"
	"testing"
	"time"
)

// One protection group becomes one procedure. These hold the generator to the
// product's own rules rather than to its own output: the fence comes before
// the promote on every path, a group that cannot be fenced has no plan at all,
// and an engine this product cannot promote is refused in words rather than
// faked.

const (
	oldPrimary = "node-r1n10"
	newPrimary = "node-r2n10"
)

func planMinutes(value int) *int { return &value }

func planTime() time.Time { return time.Date(2026, 12, 29, 2, 14, 7, 0, time.UTC) }

// postgresPair is a group of one database and one application service, with
// the database replicating from the old primary to the new one, and both
// hosts carrying an actuator that allows everything the plan needs.
func postgresPair() PlanInput {
	group := ProtectionGroup{
		ID: "group-ledger", Name: "Ledger", PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
		RTOMinutes: planMinutes(30), RPOMinutes: planMinutes(5),
		Sources: []ProtectionSource{
			{ID: "source-a", Kind: SourcePostgreSQLReplication, NodeID: oldPrimary, Name: "ledger"},
			{ID: "source-b", Kind: SourcePostgreSQLReplication, NodeID: newPrimary, Name: "ledger"},
		},
		Declarers: []Principal{{Kind: PrincipalUser, ID: "user-1"}},
	}
	members := []ProtectionMember{
		{NodeID: oldPrimary, Service: "ledger-db.service", StartOrder: 1},
		{NodeID: oldPrimary, Service: "core-banking-api.service", StartOrder: 2},
		{NodeID: newPrimary, Service: "ledger-db.service", StartOrder: 1},
		{NodeID: newPrimary, Service: "core-banking-api.service", StartOrder: 2},
	}
	actuator := func(node string) ActuatorDeclaration {
		return ActuatorDeclaration{
			NodeID: node, State: ActuatorDeclarationRead, Digest: "9b1d4e2f7a0c8351",
			Services: []ActuatorService{
				{Unit: "ledger-db.service", Verbs: []string{ActuatorVerbRestart, ActuatorVerbStart, ActuatorVerbFence}, Hold: "control-mask"},
				{Unit: "core-banking-api.service", Verbs: []string{ActuatorVerbRestart, ActuatorVerbStart, ActuatorVerbFence}, Hold: "mask"},
			},
			Clusters: []string{"ledger"}, Addresses: []string{"ledger-service"}, ObservedAt: planTime(),
		}
	}
	standing := AgentStanding{Known: true, Online: true, LastSeen: planTime(), HasActuator: true, HasRunbook: true}
	return PlanInput{
		Kind: PlanFailover, Group: group, Members: members,
		PrimarySideNodes: []string{oldPrimary}, RecoverySideNodes: []string{newPrimary},
		NodeNames: map[string]string{oldPrimary: "r1n10", newPrimary: "r2n10"},
		Reports: map[string]ProtectionReport{
			oldPrimary: {ObservedAt: planTime(), Databases: []ProtectionDatabase{{
				ProtectionObservation: ProtectionObservation{Name: "ledger", State: ProtectionRead, ObservedAt: planTime()},
				Engine:                ProtectionEnginePostgreSQL,
				Cluster:               &ProtectionCluster{Role: "primary", SystemIdentifier: "7312345678901234567"},
			}}},
			newPrimary: {ObservedAt: planTime(), Databases: []ProtectionDatabase{{
				ProtectionObservation: ProtectionObservation{Name: "ledger", State: ProtectionRead, ObservedAt: planTime()},
				Engine:                ProtectionEnginePostgreSQL,
				Cluster: &ProtectionCluster{Role: "standby", SystemIdentifier: "7312345678901234567",
					Standby: &ProtectionStandby{Upstream: ProtectionUpstream{Configured: true, Connected: true}}},
			}}},
		},
		Actuators:   map[string]ActuatorDeclaration{oldPrimary: actuator(oldPrimary), newPrimary: actuator(newPrimary)},
		Agents:      map[string]AgentStanding{oldPrimary: standing, newPrimary: standing},
		Controllers: map[string]ControllerStanding{oldPrimary: {Recorded: true, Proven: true, CredentialReadable: true}},
		Traffic:     &TrafficSwitch{GroupID: "group-ledger"},
		Checks:      []ServiceCheck{{ID: "check-1", NodeID: newPrimary, Service: "ledger-db.service", Name: "the new ledger"}},
		Attesters:   2, Declarers: 1,
		Loss: ExpectedLoss{Known: true, RPOMinutes: planMinutes(5), WorstBehindSeconds: planMinutes(3)},
		Now:  planTime(),
	}
}

func stepNamed(steps []RunbookStep, operation string) (int, RunbookStep, bool) {
	for index, step := range steps {
		if step.Operation == operation {
			return index, step, true
		}
	}
	return 0, RunbookStep{}, false
}

func gapNamed(gaps []FailoverGap, code string) (FailoverGap, bool) {
	for _, gap := range gaps {
		if gap.Code == code {
			return gap, true
		}
	}
	return FailoverGap{}, false
}

func TestAPostgresGroupGetsAPlanThatFencesBeforeItPromotes(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	if !plan.Fenceable || !plan.Runnable {
		t.Fatalf("fenceable=%v runnable=%v, gaps %+v", plan.Fenceable, plan.Runnable, plan.Blocking())
	}
	if violations := UnfencedWrites(plan.Procedure); len(violations) != 0 {
		t.Fatalf("the generator wrote a step that gets round its own rule: %+v", violations)
	}
	if violations := UnapprovedChanges(plan.Procedure); len(violations) != 0 {
		t.Fatalf("the generator wrote a change nobody approves: %+v", violations)
	}
	if RunStepKind(plan.Procedure[0]) != RunStepApproval {
		t.Fatalf("the first step is %s, and one approval covers the whole of this", RunStepKind(plan.Procedure[0]))
	}
	promote, step, ok := stepNamed(plan.Procedure, "postgres.promote")
	if !ok {
		t.Fatalf("no promote: %s", procedureWords(plan.Procedure))
	}
	if step.TargetID != newPrimary {
		t.Fatalf("the promote acts on %s, and only the standby should have it", step.TargetID)
	}
	if step.Parameters["systemIdentifier"] != "7312345678901234567" {
		t.Fatalf("the promote carries %q as the cluster's identity", step.Parameters["systemIdentifier"])
	}
	fence, _, ok := stepNamed(plan.Procedure, "service.fence")
	if !ok || fence > promote {
		t.Fatalf("the fence is at %d and the promote at %d: %s", fence, promote, procedureWords(plan.Procedure))
	}
}

func TestEveryFenceStepActsOnTheSideBeingStopped(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	for _, step := range plan.Procedure {
		if !FenceProvingStep(step) {
			continue
		}
		if step.TargetID != oldPrimary {
			t.Fatalf("%q fences %s, and the side being stopped is %s", step.Name, step.TargetID, oldPrimary)
		}
	}
	if len(plan.FenceRequired) != 1 || plan.FenceRequired[0] != oldPrimary {
		t.Fatalf("the run must fence %v", plan.FenceRequired)
	}
}

func TestTheOldSideIsStoppedInTheReverseOfItsStartOrder(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	held := []string{}
	for _, step := range plan.Procedure {
		if step.Operation == "service.fence" {
			held = append(held, step.Parameters["service"])
		}
	}
	want := []string{"core-banking-api.service", "ledger-db.service"}
	if strings.Join(held, ",") != strings.Join(want, ",") {
		t.Fatalf("held down in the order %v, and what needs the database goes down before it: want %v", held, want)
	}
}

func TestTheRecoverySideStartsInTheOrderTheOperatorWroteDown(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	started := []string{}
	for _, step := range plan.Procedure {
		if step.Operation == "service.start" {
			started = append(started, step.Parameters["service"])
		}
	}
	// The database is a promote rather than a start, so what is started is
	// what depends on it, in order.
	want := []string{"ledger-db.service", "core-banking-api.service"}
	if strings.Join(started, ",") != strings.Join(want, ",") {
		t.Fatalf("started in the order %v, want %v", started, want)
	}
}

func TestThePromoteIsThePointOfNoReturn(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	promote, _, _ := stepNamed(plan.Procedure, "postgres.promote")
	for index, state := range plan.States {
		switch {
		case index < promote && state.NoUndo:
			t.Fatalf("step %d (%s) is marked past the point of no return and comes before the promote", index, state.Name)
		case index >= promote && !state.NoUndo:
			t.Fatalf("step %d (%s) is at or past the promote and is not marked", index, state.Name)
		}
	}
	if !strings.Contains(plan.States[promote].Unsafe, "failback") {
		t.Fatalf("the promote's state does not say the way home is a failback: %s", plan.States[promote].Unsafe)
	}
}

func TestEveryStepSaysWhereTheGroupIsIfItStopsThere(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	if len(plan.States) != len(plan.Procedure) {
		t.Fatalf("%d steps and %d states", len(plan.Procedure), len(plan.States))
	}
	for index, state := range plan.States {
		if state.After == "" || state.Safe == "" || state.Unsafe == "" {
			t.Fatalf("step %d (%s) does not say what it leaves behind: %+v", index, state.Name, state)
		}
	}
}

func TestAMySQLGroupIsRefusedInWordsAndNotFaked(t *testing.T) {
	input := postgresPair()
	for index := range input.Group.Sources {
		input.Group.Sources[index].Kind = SourceMySQLReplication
	}
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapEngineHasNoPromotion)
	if !ok || gap.Severity != GapBlocking {
		t.Fatalf("a MySQL group has to be refused with a reason: %+v", plan.Gaps)
	}
	if !strings.Contains(gap.Close, "by hand") {
		t.Fatalf("the refusal does not say what to do instead: %s", gap.Close)
	}
	if plan.Runnable {
		t.Fatal("a group this product cannot promote is not runnable")
	}
	if _, _, ok := stepNamed(plan.Procedure, "postgres.promote"); ok {
		t.Fatal("a MySQL group was given a postgres promote")
	}
}

func TestAGroupThatCannotBeFencedHasNoPlanAndSaysWhy(t *testing.T) {
	input := postgresPair()
	input.Agents[oldPrimary] = AgentStanding{Known: true, Online: false, HasRunbook: true}
	delete(input.Actuators, oldPrimary)
	input.Controllers = map[string]ControllerStanding{}
	input.Attesters = 1
	plan := BuildFailoverPlan(input)
	if plan.Fenceable || plan.Runnable {
		t.Fatalf("fenceable=%v runnable=%v", plan.Fenceable, plan.Runnable)
	}
	for _, want := range []string{"r1n10", "actuator", "controller", PowerFencingAttestGrant} {
		if !strings.Contains(plan.NotFenceable, want) {
			t.Fatalf("the reason does not name %q: %s", want, plan.NotFenceable)
		}
	}
	if len(plan.Procedure) != 0 {
		t.Fatalf("a group that cannot be fenced was given %d steps", len(plan.Procedure))
	}
	if len(plan.ByHand) == 0 || !strings.Contains(plan.ByHand[len(plan.ByHand)-1], "NO PLAN") {
		t.Fatalf("the paper copy does not say there is no plan: %v", plan.ByHand)
	}
}

func TestAClusterWithNoIdentityIsNotPromoted(t *testing.T) {
	input := postgresPair()
	report := input.Reports[newPrimary]
	report.Databases[0].Cluster.SystemIdentifier = ""
	input.Reports[newPrimary] = report
	plan := BuildFailoverPlan(input)
	if _, ok := gapNamed(plan.Gaps, GapClusterIdentity); !ok {
		t.Fatalf("a cluster with no identity has to be a gap: %+v", plan.Gaps)
	}
	if _, _, ok := stepNamed(plan.Procedure, "postgres.promote"); ok {
		t.Fatal("a promote with no system identifier could run on any host that answered")
	}
}

func TestAPlannedSwitchHoldsTheStandbyToNoLossAtAll(t *testing.T) {
	input := postgresPair()
	input.Kind = PlanPlannedSwitch
	plan := BuildFailoverPlan(input)
	_, step, ok := stepNamed(plan.Procedure, ServerStepStandbyPosition)
	if !ok {
		t.Fatalf("no position check: %s", procedureWords(plan.Procedure))
	}
	if step.Parameters["maxBehindSeconds"] != "0" {
		t.Fatalf("a planned switch loses nothing or stops: maxBehindSeconds is %q", step.Parameters["maxBehindSeconds"])
	}
	if !strings.Contains(plan.Procedure[0].Name, "loses nothing") {
		t.Fatalf("the approval does not say what this is: %s", plan.Procedure[0].Name)
	}
}

func TestAFailbackStopsTheSideTheGroupIsOnNow(t *testing.T) {
	input := postgresPair()
	input.Kind = PlanFailback
	// The group is on the recovery side now, so that is what is stopped, and
	// the original side is what comes back up.
	report := input.Reports[oldPrimary]
	report.Databases[0].Cluster.Role = "standby"
	report.Databases[0].Cluster.Standby = &ProtectionStandby{Upstream: ProtectionUpstream{Configured: true, Connected: true}}
	input.Reports[oldPrimary] = report
	input.Controllers[newPrimary] = ControllerStanding{Recorded: true, Proven: true, CredentialReadable: true}
	plan := BuildFailoverPlan(input)
	if len(plan.FenceRequired) != 1 || plan.FenceRequired[0] != newPrimary {
		t.Fatalf("a failback stops the side the group is on now: %v", plan.FenceRequired)
	}
	_, promote, ok := stepNamed(plan.Procedure, "postgres.promote")
	if !ok || promote.TargetID != oldPrimary {
		t.Fatalf("a failback promotes the original side: %+v", promote)
	}
	for _, step := range plan.Procedure {
		if FenceProvingStep(step) && step.TargetID != newPrimary {
			t.Fatalf("%q fences %s, and the side being stopped is %s", step.Name, step.TargetID, newPrimary)
		}
	}
}

func TestAnAddressIsAddedOnlyWhereExactlyOneIsDeclared(t *testing.T) {
	input := postgresPair()
	declaration := input.Actuators[newPrimary]
	declaration.Addresses = []string{"ledger-service", "reporting-service"}
	input.Actuators[newPrimary] = declaration
	plan := BuildFailoverPlan(input)
	if _, _, ok := stepNamed(plan.Procedure, "vip.add"); ok {
		t.Fatal("an address this product guessed at is an address two hosts could end up holding")
	}
	if _, ok := gapNamed(plan.Gaps, GapAddressAmbiguous); !ok {
		t.Fatalf("the plan does not say why it added no address: %+v", plan.Gaps)
	}
}

// A procedure with no address move gives up the only step that asks the network
// whether the host this run stopped is still serving, and the gap has to say so
// rather than read as a convenience nobody got round to.
//
// Measured: a controller that took the request to cut the power, discarded it
// and reported the power off defeated all three controller-facing legs of the
// fence; a stopped agent supplied the fourth; the fence read proven and the
// promote went ahead while the old primary was alive and answering. The probe
// refusing the address move is what kept clients off the second primary, and a
// group whose clients move by anything an agent cannot probe has nothing there.
func TestAPlanThatMovesNoAddressSaysWhatItGivesUp(t *testing.T) {
	for _, row := range []struct {
		name      string
		addresses []string
		code      string
	}{
		{"none declared", nil, GapAddressNotDeclared},
		{"more than one declared", []string{"ledger-service", "reporting-service"}, GapAddressAmbiguous},
	} {
		t.Run(row.name, func(t *testing.T) {
			input := postgresPair()
			declaration := input.Actuators[newPrimary]
			declaration.Addresses = row.addresses
			input.Actuators[newPrimary] = declaration
			plan := BuildFailoverPlan(input)
			gap, ok := gapNamed(plan.Gaps, row.code)
			if !ok {
				t.Fatalf("no %s gap: %+v", row.code, plan.Gaps)
			}
			for _, want := range []string{
				"asks the network whether the old host is still serving",
				"what a controller said",
			} {
				if !strings.Contains(gap.Problem, want) {
					t.Errorf("the gap does not say %q: %q", want, gap.Problem)
				}
			}
		})
	}
}

func TestAGroupWithNobodyWhoCouldDeclareIsBlocked(t *testing.T) {
	input := postgresPair()
	input.Declarers = 0
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapNoDeclarers)
	if !ok || gap.Severity != GapBlocking {
		t.Fatalf("nobody who could declare has to block: %+v", plan.Gaps)
	}
	if plan.Runnable {
		t.Fatal("a group nobody may declare for is not runnable")
	}
}

func TestThePlanSaysKloudViewMayBeOnTheSiteThatIsLost(t *testing.T) {
	input := postgresPair()
	input.KloudViewSiteID = "site-seoul"
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapKloudViewOnThisSite)
	if !ok {
		t.Fatalf("the plan has to say this: %+v", plan.Gaps)
	}
	if !strings.Contains(gap.Close, "by-hand") {
		t.Fatalf("it does not point at the paper copy: %s", gap.Close)
	}
	if len(plan.ByHand) < len(plan.Procedure) {
		t.Fatalf("the paper copy is shorter than the procedure: %d lines for %d steps", len(plan.ByHand), len(plan.Procedure))
	}
}

func TestWhatThePlanCannotKnowIsAlwaysSaid(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	if _, ok := gapNamed(plan.Gaps, GapCapacityUnknown); !ok {
		t.Fatalf("whether the recovery side can carry the load is never read, and the plan has to say so: %+v", plan.Gaps)
	}
}

func TestThePlanIsTheSameProcedureEveryTimeItIsGenerated(t *testing.T) {
	// A dry run and a run are compared by what they would do, so the generator
	// has to be a function of its input and nothing else.
	first := BuildFailoverPlan(postgresPair())
	second := BuildFailoverPlan(postgresPair())
	if StepsFingerprint(first.Procedure) != StepsFingerprint(second.Procedure) {
		t.Fatalf("two generations differ:\n%s\n%s", procedureWords(first.Procedure), procedureWords(second.Procedure))
	}
}

func procedureWords(steps []RunbookStep) string {
	parts := make([]string, 0, len(steps))
	for index, step := range steps {
		word := step.Operation
		if word == "" {
			word = RunStepKind(step)
		}
		parts = append(parts, strings.Join([]string{string(rune('0' + index%10)), word, step.TargetID}, ":"))
	}
	return strings.Join(parts, " | ")
}

func TestAFailbackRefusesToRewindAndSaysWhoRebuildsTheOldSide(t *testing.T) {
	input := postgresPair()
	input.Kind = PlanFailback
	// The group is on the recovery side and the old primary has not been
	// rebuilt: it still says it is a primary, with its own data on it.
	input.Controllers[newPrimary] = ControllerStanding{Recorded: true, Proven: true, CredentialReadable: true}
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapRebuildRequired)
	if !ok || gap.Severity != GapBlocking {
		t.Fatalf("a failback onto a server that is not a standby has to be refused: %+v", plan.Gaps)
	}
	if !strings.Contains(gap.Problem, "not a rewind") {
		t.Fatalf("the refusal does not say what a failback is: %s", gap.Problem)
	}
	for _, want := range []string{"pg_rewind", "base backup", "copy of its data directory", "what the failover cost"} {
		if !strings.Contains(gap.Close, want) {
			t.Fatalf("the refusal does not say %q, and a rebuild destroys the only record of what was lost: %s", want, gap.Close)
		}
	}
	if plan.Runnable {
		t.Fatal("a failback was offered against a server that would have to be destroyed to take it")
	}
}

func TestNoPlanUnfencesAnything(t *testing.T) {
	// Unfence only what this product fenced. No generated plan writes an
	// unfence at all: the only unfence this product ever sends is the undo of
	// a fence in the same run, which by construction is a hold this run put on.
	// A plan that unfenced by name could lift a hold somebody placed by hand.
	for _, kind := range PlanKinds() {
		input := postgresPair()
		input.Kind = kind
		if kind == PlanFailback {
			report := input.Reports[oldPrimary]
			report.Databases[0].Cluster.Role = "standby"
			report.Databases[0].Cluster.Standby = &ProtectionStandby{Upstream: ProtectionUpstream{Configured: true, Connected: true}}
			input.Reports[oldPrimary] = report
			input.Controllers[newPrimary] = ControllerStanding{Recorded: true, Proven: true, CredentialReadable: true}
		}
		for _, step := range BuildFailoverPlan(input).Procedure {
			if step.Operation == "service.unfence" || step.Operation == "vip.remove" {
				t.Fatalf("a %s plan lifts a hold by name with %q", kind, step.Name)
			}
		}
	}
}

func TestEveryPlanFitsInAProcedureSomebodyReads(t *testing.T) {
	// The limit exists so a person can read the whole thing. A generated plan
	// that did not fit would be refused when it was stored, which is a failure
	// nobody could act on at three in the morning.
	input := postgresPair()
	// Eight services across the two nodes, which is a large group.
	for order := 3; order <= 8; order++ {
		for _, node := range []string{oldPrimary, newPrimary} {
			service := "service-" + string(rune('a'+order)) + ".service"
			input.Members = append(input.Members, ProtectionMember{NodeID: node, Service: service, StartOrder: order})
			declaration := input.Actuators[node]
			declaration.Services = append(declaration.Services, ActuatorService{
				Unit: service, Verbs: []string{ActuatorVerbRestart, ActuatorVerbStart, ActuatorVerbFence}, Hold: "mask",
			})
			input.Actuators[node] = declaration
		}
	}
	plan := BuildFailoverPlan(input)
	if len(plan.Procedure) == 0 || len(plan.Procedure) > 60 {
		t.Fatalf("a group of %d services generated %d steps", len(input.Members), len(plan.Procedure))
	}
	names := map[string]bool{}
	for _, step := range plan.Procedure {
		if names[step.Name] {
			t.Fatalf("two steps are both called %q, and a branch names the step it goes to", step.Name)
		}
		names[step.Name] = true
	}
}

// twoNodePrimary is a group whose primary side is two servers: the database on
// one, the application on the other. Both could still be writing, so both have
// to be stopped before anything is promoted.
func twoNodePrimary() PlanInput {
	input := postgresPair()
	const secondOld = "node-r1n11"
	input.PrimarySideNodes = []string{oldPrimary, secondOld}
	input.NodeNames[secondOld] = "r1n11"
	input.Members = []ProtectionMember{
		{NodeID: oldPrimary, Service: "ledger-db.service", StartOrder: 1},
		{NodeID: secondOld, Service: "core-banking-api.service", StartOrder: 2},
		{NodeID: newPrimary, Service: "ledger-db.service", StartOrder: 1},
		{NodeID: newPrimary, Service: "core-banking-api.service", StartOrder: 2},
	}
	input.Actuators[secondOld] = ActuatorDeclaration{
		NodeID: secondOld, State: ActuatorDeclarationRead,
		Services: []ActuatorService{{Unit: "core-banking-api.service",
			Verbs: []string{ActuatorVerbRestart, ActuatorVerbStart, ActuatorVerbFence}, Hold: "mask"}},
		Clusters: []string{}, Addresses: []string{}, ObservedAt: planTime(),
	}
	input.Agents[secondOld] = AgentStanding{Known: true, Online: true, LastSeen: planTime(),
		HasActuator: true, HasRunbook: true}
	input.Controllers[secondOld] = ControllerStanding{Recorded: true, Proven: true, CredentialReadable: true}
	return input
}

func TestFencingOneServerDoesNotWalkPastTheOther(t *testing.T) {
	plan := BuildFailoverPlan(twoNodePrimary())
	if !plan.Runnable {
		t.Fatalf("not runnable: %+v", plan.Blocking())
	}
	promote, _, ok := stepNamed(plan.Procedure, "postgres.promote")
	if !ok {
		t.Fatalf("no promote: %s", procedureWords(plan.Procedure))
	}
	// Walk every path the engine could take and check that each one settles
	// both servers before it reaches the promote. A branch that jumped to the
	// position check as soon as the first server was held would leave the
	// second one writing, and the engine would refuse the promote at run time
	// -- which is safe, and is also a plan nobody could finish.
	reached := map[int]map[string]bool{0: {}}
	for index := 0; index < len(plan.Procedure); index++ {
		settled, seen := reached[index]
		if !seen {
			continue
		}
		step := plan.Procedure[index]
		next := map[string]bool{}
		for node := range settled {
			next[node] = true
		}
		if FenceProvingStep(step) && step.TargetID != "" {
			next[step.TargetID] = true
		}
		if index == promote {
			for _, node := range plan.FenceRequired {
				if !next[node] {
					t.Fatalf("a path reaches the promote with %s unsettled: %s", node, procedureWords(plan.Procedure))
				}
			}
		}
		for _, successor := range StepSuccessors(plan.Procedure, index) {
			held, already := reached[successor]
			if !already {
				reached[successor] = next
				continue
			}
			// Where two paths meet, only what both of them settled is settled.
			both := map[string]bool{}
			for node := range held {
				if next[node] {
					both[node] = true
				}
			}
			reached[successor] = both
		}
	}
	if _, ok := reached[promote]; !ok {
		t.Fatalf("no path reaches the promote at all: %s", procedureWords(plan.Procedure))
	}
}

func TestEachServersFenceBlockLeadsIntoTheNext(t *testing.T) {
	plan := BuildFailoverPlan(twoNodePrimary())
	branches := 0
	for _, step := range plan.Procedure {
		if step.Branch == nil {
			continue
		}
		branches++
		if step.Branch.OnTrue == "" {
			t.Fatalf("%q goes nowhere when it is true", step.Name)
		}
		if _, found := stepByName(plan.Procedure, step.Branch.OnTrue); !found {
			t.Fatalf("%q goes to %q, which is not a step in this plan", step.Name, step.Branch.OnTrue)
		}
	}
	if branches < 4 {
		t.Fatalf("two servers with an actuator and a controller each give four branches, not %d", branches)
	}
}

func stepByName(steps []RunbookStep, name string) (int, bool) {
	for index, step := range steps {
		if step.Name == name {
			return index, true
		}
	}
	return 0, false
}

func TestAGroupWhoseSharedBaseIsNotInPlaceIsRefused(t *testing.T) {
	input := postgresPair()
	input.DependsOn = []GroupDependency{{
		GroupID: "group-directory", GroupName: "Directory", Ready: false,
		Reason: "that group is failing over right now, under run-5",
	}}
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapDependencyNotReady)
	if !ok || gap.Severity != GapBlocking {
		t.Fatalf("a group whose shared base is half moved has to be refused: %+v", plan.Gaps)
	}
	if !strings.Contains(gap.Problem, "Directory") || !strings.Contains(gap.Problem, "run-5") {
		t.Fatalf("the refusal does not say which group or why: %s", gap.Problem)
	}
	if !strings.Contains(gap.Close, "first") {
		t.Fatalf("the refusal does not say what the order is: %s", gap.Close)
	}
	if plan.Runnable {
		t.Fatal("an application was offered a failover onto a directory that is half moved")
	}
}

func TestASharedBaseThatIsInPlaceBlocksNothing(t *testing.T) {
	input := postgresPair()
	input.DependsOn = []GroupDependency{{
		GroupID: "group-directory", GroupName: "Directory", Ready: true,
		Reason: "nothing is happening to that group",
	}}
	plan := BuildFailoverPlan(input)
	if _, ok := gapNamed(plan.Gaps, GapDependencyNotReady); ok {
		t.Fatalf("a base that is in place was reported as a gap: %+v", plan.Gaps)
	}
	if !plan.Runnable {
		t.Fatalf("not runnable: %+v", plan.Blocking())
	}
	if len(plan.DependsOn) != 1 || plan.DependsOn[0].GroupName != "Directory" {
		t.Fatalf("the plan does not show what it depends on: %+v", plan.DependsOn)
	}
}

// The recovery host that has said nothing is the only silence that quietly
// changes the procedure instead of only the warnings. It was found by running
// the product: an agent whose declaration report was refused left a plan that
// read runnable, warned about the other side's services, and had no address
// move in it at all.
func TestARecoveryHostThatHasSaidNothingIsSaidToCostTheAddressMove(t *testing.T) {
	input := postgresPair()
	delete(input.Actuators, newPrimary)
	plan := BuildFailoverPlan(input)
	if _, _, ok := stepNamed(plan.Procedure, "vip.add"); ok {
		t.Fatal("the plan moves an address onto a host that has not said it would")
	}
	gap, ok := gapNamed(plan.Gaps, GapActuatorUnreported)
	if !ok {
		t.Fatalf("the plan says nothing about the host that has said nothing: %+v", plan.Gaps)
	}
	if gap.Subject != newPrimary {
		t.Errorf("the gap is about %s, and the host that said nothing is %s", gap.Subject, newPrimary)
	}
	if !strings.Contains(gap.Problem, "address") {
		t.Errorf("the gap does not say the address move is missing: %q", gap.Problem)
	}
	// Still a plan. A group whose clients reach it by DNS has no address to
	// declare, and refusing to plan its failover would be the worse answer.
	if !plan.Runnable {
		t.Error("a plan that could still be run was refused")
	}
}

// And the host that did report keeps the step, so the gap above is about the
// silence and not about the address.
func TestAHostThatDeclaredItsAddressStillGetsTheMove(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	if _, _, ok := stepNamed(plan.Procedure, "vip.add"); !ok {
		t.Fatal("the plan does not move the declared address")
	}
	if _, ok := gapNamed(plan.Gaps, GapActuatorUnreported); ok {
		t.Error("the plan calls a host that reported unreported")
	}
}

// Measured on a real pair, with the old host alive: the recovery side's
// actuator probed for the address, found the old host answering for it, and
// refused. The refusal is right. Nothing having said so beforehand was not.
func TestAPlanSaysNothingTakesTheAddressOffTheOldHost(t *testing.T) {
	input := postgresPair()
	// Both hosts declare the one address, which is what a real pair looks
	// like: the address moves between them and each host's file names it.
	plan := BuildFailoverPlan(input)
	gap, ok := gapNamed(plan.Gaps, GapAddressHeldOnOldSide)
	if !ok {
		t.Fatalf("the plan does not say the old host still holds the address: %+v", plan.Gaps)
	}
	if gap.Subject != oldPrimary {
		t.Errorf("the gap is about %s, and the host that holds it is %s", gap.Subject, oldPrimary)
	}
	if !strings.Contains(gap.Problem, "asks a person") {
		t.Errorf("the gap does not say what happens: %q", gap.Problem)
	}
	// An unplanned failover may find the old host off, so it is a maybe.
	if strings.Contains(gap.Problem, "will be refused") {
		t.Errorf("an unplanned failover is told the move will certainly be refused: %q", gap.Problem)
	}
}

// For a planned switch, a failback or a drill it is not a maybe. The old host
// is alive through the whole procedure, so this happens every time -- which is
// what makes a failover drill need a person in the middle of it.
func TestAPlannedSwitchIsToldTheAddressMoveWillBeRefused(t *testing.T) {
	for _, kind := range []string{PlanPlannedSwitch, PlanFailover} {
		input := postgresPair()
		input.Kind = kind
		input.Drill = kind == PlanFailover
		plan := BuildFailoverPlan(input)
		gap, ok := gapNamed(plan.Gaps, GapAddressHeldOnOldSide)
		if !ok {
			t.Fatalf("%s: the plan does not say the old host holds the address: %+v", kind, plan.Gaps)
		}
		if !strings.Contains(gap.Problem, "will be refused") {
			t.Errorf("%s: the plan calls a certainty a maybe: %q", kind, gap.Problem)
		}
	}
}

// And a group whose hosts declare different addresses, or none, is not told
// about a collision that cannot happen.
func TestAHostThatDeclaresADifferentAddressIsNotWarnedAboutIt(t *testing.T) {
	input := postgresPair()
	declaration := input.Actuators[oldPrimary]
	declaration.Addresses = []string{"something-else"}
	input.Actuators[oldPrimary] = declaration
	plan := BuildFailoverPlan(input)
	if gap, ok := gapNamed(plan.Gaps, GapAddressHeldOnOldSide); ok {
		t.Fatalf("a host declaring another address is warned about this one: %q", gap.Problem)
	}
}

// A planned switch promises nothing lost. Where the evidence cannot show that,
// the plan says so before anybody declares -- because the step that enforces it
// runs after the fence, and nobody should learn mid-outage that the switch they
// started for a clean cutover is about to ask them to accept a loss.
func TestAPlannedSwitchThatCannotBeShownLosslessSaysSoBeforeItStarts(t *testing.T) {
	input := postgresPair()
	input.Kind = PlanPlannedSwitch
	input.Loss = ReadExpectedLoss(LossInput{
		Group: input.Group, Reports: input.Reports, RecoverySideNodes: []string{newPrimary}, Now: planTime(),
	})
	plan := BuildFailoverPlan(input)
	gap, found := gapNamed(plan.Gaps, GapNoLossUnprovable)
	if !found {
		t.Fatalf("a planned switch of an asynchronous pair says nothing about it: %+v", plan.Gaps)
	}
	if gap.Severity != GapWarning {
		t.Errorf("the gap is %s: it must not stop a switch somebody has decided to make", gap.Severity)
	}
	if gap.Standing {
		t.Error("the gap is standing: making replication synchronous closes it")
	}
	if !strings.Contains(gap.Close, "synchronous") {
		t.Errorf("the gap does not say what would close it: %q", gap.Close)
	}

	// The same group's failover carries no such gap. A failover is not a
	// promise that nothing is lost, and almost every pair in the field is
	// asynchronous: warning about it on every failover would be noise on the
	// page people read on the worst night of the year.
	input.Kind = PlanFailover
	if _, found := gapNamed(BuildFailoverPlan(input).Gaps, GapNoLossUnprovable); found {
		t.Error("a failover is warned that it might lose data, which is what a failover is")
	}
}

// With the primary saying it waited for this standby, the planned switch is
// clean and says nothing.
func TestAPlannedSwitchOfASynchronousPairCarriesNoLossWarning(t *testing.T) {
	input := postgresPair()
	input.Kind = PlanPlannedSwitch
	report := input.Reports[oldPrimary]
	report.Databases[0].Cluster.Primary = &ProtectionPrimary{
		CurrentLSN: "0/3000000",
		Standbys:   []ProtectionReplica{{ApplicationName: "standby-0", State: "streaming", SyncState: "sync"}},
	}
	input.Reports[oldPrimary] = report
	standby := input.Reports[newPrimary].Databases[0].Cluster.Standby
	pending := int64(0)
	standby.PendingReplayBytes = &pending
	input.Loss = ReadExpectedLoss(LossInput{
		Group: input.Group, Reports: input.Reports, RecoverySideNodes: []string{newPrimary}, Now: planTime(),
	})
	if _, found := gapNamed(BuildFailoverPlan(input).Gaps, GapNoLossUnprovable); found {
		t.Errorf("a synchronous pair is warned it may lose data: %+v", input.Loss.Sources)
	}
}

// A plan read before anybody has declared anything says neither DRILL nor
// REAL, because nobody has said either.
//
// It matters on the by-hand copy. Marking a drill changes neither the
// procedure nor its fingerprint, so a copy printed before declaring is still a
// valid copy of the procedure afterwards -- and it used to be headed REAL,
// which is how somebody could carry that sheet through a drill every screen
// was calling DRILL. The one word decided in one function exists to stop
// exactly that.
func TestAPlanWithNoDeclarationBehindItClaimsNeitherWord(t *testing.T) {
	for _, row := range []struct {
		name     string
		declared bool
		drill    bool
		want     string
	}{
		{"nobody has declared", false, false, PlanNotDeclaredWords},
		{"nobody has declared, drill flag meaningless", false, true, PlanNotDeclaredWords},
		{"a real declaration", true, false, "REAL"},
		{"a drill", true, true, "DRILL"},
	} {
		t.Run(row.name, func(t *testing.T) {
			input := postgresPair()
			input.Declared, input.Drill = row.declared, row.drill
			plan := BuildFailoverPlan(input)
			if plan.DrillWords != row.want {
				t.Errorf("the plan says %q, want %q", plan.DrillWords, row.want)
			}
			if len(plan.ByHand) == 0 {
				t.Fatal("the plan has no by-hand copy")
			}
			if !strings.Contains(plan.ByHand[0], row.want) {
				t.Errorf("the by-hand copy's first line is %q, want it to carry %q", plan.ByHand[0], row.want)
			}
			// An undeclared plan must not carry either of the two words that
			// mean somebody decided, anywhere in the sheet somebody follows.
			if !row.declared {
				for index, line := range plan.ByHand {
					if strings.Contains(line, "DRILL.") || strings.Contains(line, "REAL.") {
						t.Errorf("by-hand line %d claims a word nobody said: %q", index, line)
					}
				}
			}
		})
	}
}

// The reason no-loss-unprovable is a gap on the plan page and not a note on
// the step is that the step runs after the service is already down. Nothing
// held that ordering, so a reordering of the procedure would have left the
// gap's own closing sentence -- "this plan stops before the promote" -- as the
// only record of why it is there.
//
// This is the testable half of that claim. Whether a person reads the page
// before declaring is not something this layer can hold.
func TestThePositionCheckComesAfterTheServiceIsAlreadyDown(t *testing.T) {
	for _, kind := range []string{PlanPlannedSwitch, PlanFailover, PlanFailback} {
		t.Run(kind, func(t *testing.T) {
			input := postgresPair()
			input.Kind = kind
			plan := BuildFailoverPlan(input)
			position, _, found := stepNamed(plan.Procedure, ServerStepStandbyPosition)
			if !found {
				t.Skip("this kind's procedure reads no standby position")
			}
			fenced := -1
			for index, step := range plan.Procedure {
				if FenceProvingStep(step) || step.Operation == "service.fence" {
					fenced = index
				}
			}
			if fenced < 0 {
				t.Fatal("no step of this procedure stops the old side writing")
			}
			if position < fenced {
				t.Fatalf("the position is read at step %d, before the last fence at step %d: "+
					"whoever answers it would still have the service, and the gap that warns about "+
					"answering it mid-outage would no longer be needed", position, fenced)
			}
			// And the promote comes after the position, which is what makes an
			// unanswered position stop the switch rather than delay it.
			if promote, _, ok := stepNamed(plan.Procedure, "postgres.promote"); ok && promote < position {
				t.Errorf("the promote is step %d, before the position at step %d", promote, position)
			}
		})
	}
}

// TestEveryPlanSaysPlainlyThatNobodyIsTold holds the gap that says no message
// leaves the building. Its second half is the part that matters: it reads the
// generated procedure for a notify step, so the day somebody teaches the
// planner to emit one, this fails and the gap has to be revisited rather than
// left on the page as a lie.
func TestEveryPlanSaysPlainlyThatNobodyIsTold(t *testing.T) {
	for _, kind := range []string{PlanPlannedSwitch, PlanFailover, PlanFailback} {
		t.Run(kind, func(t *testing.T) {
			input := postgresPair()
			input.Kind = kind
			plan := BuildFailoverPlan(input)

			gap, found := gapNamed(plan.Gaps, GapNobodyTold)
			if !found {
				t.Fatalf("a plan of kind %s does not say that nobody is told", kind)
			}
			if gap.Severity != GapWarning {
				t.Errorf("severity is %q; telling people is not something to block a failover on", gap.Severity)
			}
			if !gap.Standing {
				t.Error("the gap is not standing, so readiness would sit at needs-work for ever " +
					"over something no setting closes")
			}
			if gap.Close == "" {
				t.Error("the gap tells nobody what to do instead")
			}

			for index, step := range plan.Procedure {
				if step.Operation == "notify" {
					t.Fatalf("step %d of this plan is a notify step, so the gap claiming nobody is "+
						"told is now wrong. Either the gap goes, or it is narrowed to say what that "+
						"step does and does not reach -- as of this test, the notify operation "+
						"checks its routes exist and sends to none of them", index)
				}
			}
		})
	}
}
