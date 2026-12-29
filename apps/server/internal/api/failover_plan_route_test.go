package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Reading the plan.
//
// The dry run is this route. It answers every question that can be answered
// without touching a host, and the one thing it must never do is change
// anything -- an operator reading what a failover would do, on a night when
// they have not decided to run one, must be able to read it as often as they
// like.

// The plan is a read, so the grant to read the group is the whole of what it
// needs and the whole of what it accepts.
func TestReadingAFailoverPlanNeedsTheGrantToReadTheGroup(t *testing.T) {
	f := newDRFixture(t)
	if plan := f.plan(drReader, ""); plan.GroupID != f.group.ID {
		t.Fatalf("a reader was given %+v", plan.FailoverPlan)
	}
	refused := f.as("nobody", http.MethodGet, f.planPath(""), "")
	if refused.Code != http.StatusForbidden {
		t.Fatalf("an account with no grant read the plan: %d %s", refused.Code, refused.Body.String())
	}
	missing := f.as(drReader, http.MethodGet, "/api/v1/protection-groups/pg-nothing/failover-plan", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a plan for a group that does not exist = %d %s", missing.Code, missing.Body.String())
	}
}

// Reading it changes nothing: no run, no declaration, and not one line of the
// audit log beyond what the request itself is.
func TestReadingAFailoverPlanChangesNothing(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	before := len(f.memory.Audit())

	for _, kind := range []string{"", domain.PlanFailover, domain.PlanPlannedSwitch, domain.PlanFailback} {
		plan := f.plan(drApprover, kind)
		// The page that shows the plan shows what authorises it.
		if plan.Declaration == nil || plan.Declaration.ID != declared.ID {
			t.Fatalf("the %q plan does not carry the live declaration: %+v", kind, plan.Declaration)
		}
	}
	if runs := f.runCount(); runs != 0 {
		t.Fatalf("reading the plan started %d runs", runs)
	}
	if held := f.declarationCount(); held != 1 {
		t.Fatalf("reading the plan left %d declarations, want the one that was declared", held)
	}
	if f.stored(declared.ID).Status != domain.DeclarationDeclared {
		t.Fatalf("reading the plan moved the declaration to %s", f.stored(declared.ID).Status)
	}
	if after := len(f.memory.Audit()); after != before {
		t.Fatalf("reading the plan wrote %d audit records; a read is not a change", after-before)
	}
}

// A group whose old primary cannot be stopped from writing has no failover, and
// saying so is more use than a plan whose first step cannot run.
func TestAGroupThatCannotBeFencedIsGivenNoPlanAndToldWhy(t *testing.T) {
	f := newDRFixture(t)
	// The three ways, all gone: the host will not hold its service down, no
	// management controller is recorded, and nobody holds the grant to record
	// at a rack that a server is off.
	f.holdDownAllowed(drPrimaryNode, false)
	if err := f.memory.DeletePowerController(drPrimaryNode); err != nil {
		t.Fatal(err)
	}

	plan := f.plan(drApprover, "")
	if plan.Fenceable {
		t.Fatalf("a group with no way to fence its old primary has a plan: %+v", plan.Procedure)
	}
	saysAll(t, "the reason there is no plan", plan.NotFenceable,
		"r1n10", "could still be writing", "no actuator entry", "no management controller", domain.PowerFencingAttestGrant)
	if len(plan.Procedure) != 0 || len(plan.Steps) != 0 {
		t.Fatalf("a group that cannot be fenced was given %d steps: %+v", len(plan.Procedure), plan.Steps)
	}
	if plan.Runnable {
		t.Fatal("a group that cannot be fenced reads as runnable")
	}
	// And the paper copy says the same thing rather than numbering steps
	// nobody may take.
	if len(plan.ByHand) == 0 || !containsSaying(plan.ByHand, "THERE IS NO PLAN FOR THIS GROUP") {
		t.Fatalf("the by-hand copy does not say there is no plan: %+v", plan.ByHand)
	}
}

// KloudView does not promote a MySQL or MariaDB replica, because the actuator
// has no such action. The plan says so as a blocking gap and hands the promote
// to a DBA rather than pretending.
func TestAMySQLGroupIsToldThisProductWillNotPromoteItsReplica(t *testing.T) {
	f := newDRFixture(t)
	f.sourceKind(domain.SourceMySQLReplication)

	plan := f.plan(drApprover, "")
	gap, found := gapNamed(plan, domain.GapEngineHasNoPromotion)
	if !found {
		t.Fatalf("a MySQL group's plan names no promotion gap: %+v", plan.Gaps)
	}
	if gap.Severity != domain.GapBlocking {
		t.Fatalf("the promotion gap is a %s", gap.Severity)
	}
	if gap.Subject != drRecoveryNode+"/"+drCluster {
		t.Fatalf("the gap is about %q", gap.Subject)
	}
	saysAll(t, "the gap", gap.Problem+" "+gap.Close, "cannot promote", "by hand", "PostgreSQL")
	if plan.Runnable {
		t.Fatal("a group whose replica this product cannot promote reads as runnable")
	}
}

// The three procedures over one group, each offered by name, and nothing else.
func TestEachKindOfProcedureIsOfferedAndAnythingElseIsRefusedNamingTheThree(t *testing.T) {
	f := newDRFixture(t)
	for _, kind := range domain.PlanKinds() {
		if plan := f.plan(drApprover, kind); plan.Kind != kind {
			t.Fatalf("asking for a %s answered a %s", kind, plan.Kind)
		}
	}
	// No kind at all is the disaster, which is what a console asking nothing
	// means on a night somebody opened this page.
	if plan := f.plan(drApprover, ""); plan.Kind != domain.PlanFailover {
		t.Fatalf("a plan asked for with no kind is a %s", plan.Kind)
	}
	refused := f.as(drApprover, http.MethodGet, f.planPath("rollback"), "")
	if refused.Code != http.StatusBadRequest {
		t.Fatalf("a kind this product does not carry out = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "invalid_kind",
		domain.PlanFailover, domain.PlanPlannedSwitch, domain.PlanFailback)
}

// containsSaying reports whether any of these lines holds this text.
func containsSaying(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

// The plan answers whether THIS reader may start it, so the console never
// offers a button the server would refuse.
//
// Somebody holding runbook-runs:create and not power-fencing:fence could press
// start and be refused, which is the opposite of one clear next step on the
// page somebody reads at three in the morning.
func TestThePlanSaysWhetherThisReaderMayStartIt(t *testing.T) {
	f := newDRFixture(t)
	f.approved(f.declared())

	// The account that can actually do it.
	ready := f.plan(drApprover, "")
	if !ready.MayStart {
		t.Fatalf("the account that may start it was told it may not: %s", ready.StartRefusal)
	}
	if ready.StartRefusal != "" {
		t.Fatalf("a reader who may start it was given a reason not to: %s", ready.StartRefusal)
	}

	// An account with the run grant and not the fence grant. The procedure
	// carries a power fence, so the server would refuse the start.
	withoutFence := f.plan(drNoFence, "")
	if withoutFence.MayStart {
		t.Fatal("a reader without the fence grant was offered the start, and the server would refuse it")
	}
	if !strings.Contains(withoutFence.StartRefusal, powerFencingResource) {
		t.Fatalf("the reason does not name the grant that is missing: %s", withoutFence.StartRefusal)
	}

	// A reader who may only read.
	readOnly := f.plan(drReader, "")
	if readOnly.MayStart {
		t.Fatal("a reader who may only read was offered the start")
	}
	if readOnly.StartRefusal == "" {
		t.Fatal("a reader who may not start it was given no reason")
	}
}

// And the plan carries the fingerprint the start demands back, because nothing
// outside this server can work it out.
func TestThePlanCarriesTheFingerprintTheStartDemands(t *testing.T) {
	f := newDRFixture(t)
	plan := f.plan(drApprover, "")
	if plan.PlanFingerprint == "" {
		t.Fatal("the plan carries no fingerprint, so a console can only send nothing and the start's own check " +
			"that it is running the procedure somebody read is skipped")
	}
	if plan.PlanFingerprint != domain.StepsFingerprint(plan.Procedure) {
		t.Fatalf("the fingerprint is not of this procedure: %s", plan.PlanFingerprint)
	}
	// Reading it twice gives the same answer, or a console would be told the
	// plan had changed every time it looked.
	if again := f.plan(drApprover, ""); again.PlanFingerprint != plan.PlanFingerprint {
		t.Fatalf("two reads of one plan gave two fingerprints: %s and %s", plan.PlanFingerprint,
			again.PlanFingerprint)
	}
}
