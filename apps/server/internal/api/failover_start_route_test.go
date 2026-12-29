package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Starting the failover a declaration authorises.
//
// A failover is started from a declaration two people have been through, never
// from a group on its own, and the run it creates has to carry what makes it
// this group's failover rather than a procedure that happens to fence things.

// ---- the grants ----

// It creates a run, so it needs the grant to create one on every node it would
// touch, and nothing less.
func TestStartingAFailoverNeedsTheGrantToCreateARun(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())

	refused := f.startAs(drReader, approved.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusForbidden {
		t.Fatalf("somebody who may only read the group started a failover: %d %s", refused.Code, refused.Body.String())
	}
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
	if f.stored(approved.ID).Status != domain.DeclarationApproved {
		t.Fatalf("a refused start spent the declaration: %s", f.stored(approved.ID).Status)
	}
}

// A procedure is not a way round a grant. The generated failover cuts a
// server's power, so whoever starts it holds the grant that guards one, and the
// refusal names which step and which grant.
func TestStartingAFailoverNeedsTheGrantForEveryServerStepIncludingThePowerFence(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())

	refused := f.startAs(drNoFence, approved.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusForbidden {
		t.Fatalf("somebody who may not cut a server's power started a failover that cuts one: %d %s",
			refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(),
		"access_denied", "Cut r1n10's power", powerFencingResource+":"+powerFencingFence, "not a way round a grant")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
	// The same account starts it once that grant is there, so what refused it
	// was the grant and not anything else about the account.
	f.role("role-dr-also-fence", []access.Permission{{Resource: powerFencingResource, Action: powerFencingFence}}, drNoFence)
	if got := f.startAs(drNoFence, approved.ID, domain.PlanFailover, ""); got.Code != http.StatusCreated {
		t.Fatalf("the same account with the fence grant = %d %s", got.Code, got.Body.String())
	}
}

// A failover acts on both sides of the group, so a scope that admits one of its
// two nodes is not a scope that may start it.
func TestAUserScopedToOneOfTheGroupsNodesCannotStartItsFailover(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())
	// The scope admits the old primary and not the standby, so what refuses the
	// start is the node it does not admit.
	if !f.server.subjectHoldsGrant(drHalfScope, "runbook-runs", "create", drPrimaryNode) {
		t.Fatal("this test needs a scope that admits the primary side")
	}
	if f.server.subjectHoldsGrant(drHalfScope, "runbook-runs", "create", drRecoveryNode) {
		t.Fatal("this test needs a scope that does not admit the recovery side")
	}

	refused := f.startAs(drHalfScope, approved.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusForbidden {
		t.Fatalf("a user scoped to one of two nodes started the group's failover: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "access_denied", "scope")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
}

// ---- what authorises it ----

// A failover takes one declaration and one approval, and they are two people.
// With no declaration there is nothing to start.
func TestAFailoverCannotBeStartedWithNoDeclaration(t *testing.T) {
	f := newDRFixture(t)
	refused := f.startAs(drApprover, "", domain.PlanFailover, "")
	if refused.Code != http.StatusNotFound {
		t.Fatalf("a failover with no declaration behind it = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "not_found", "two people have been through", "never from a group on its own")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
}

// A declaration authorises a failover of the group it was made for and of no
// other group.
func TestAFailoverCannotBeStartedFromAnotherGroupsDeclaration(t *testing.T) {
	f := newDRFixture(t)
	elsewhere := f.approved(f.declared())
	// The same record, moved to another group: what a console naming the wrong
	// id would send.
	other := f.stored(elsewhere.ID)
	other.ID, other.GroupID, other.GroupName = "decl-elsewhere", "pg-payments", "Payments"
	if err := f.declarations.CreateDeclaration(t.Context(), other); err != nil {
		t.Fatal(err)
	}

	refused := f.startAs(drApprover, other.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusNotFound {
		t.Fatalf("another group's declaration started this group's failover: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "not_found", "authorises a failover of this group")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
}

// A planned switch is not a disaster, and a declaration of one does not
// authorise a failover. The refusal names what was declared and what was asked
// for.
func TestAFailoverCannotBeStartedWhenItsKindIsNotWhatWasDeclared(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declareAs(drDeclarer, domain.EventPlannedSwitch, false))

	refused := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusConflict {
		t.Fatalf("a planned switch's declaration started a failover: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(),
		"wrong_kind", domain.EventPlannedSwitch, domain.PlanFailover, "declare the one you mean")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
	// And the switch the declaration does authorise is started.
	started := f.startAs(drApprover, approved.ID, domain.PlanPlannedSwitch, "")
	if started.Code != http.StatusCreated {
		t.Fatalf("the planned switch its own declaration authorises = %d %s", started.Code, started.Body.String())
	}
}

// Starting a failover that is not the procedure on your screen is the one
// mistake this route will not make for you.
func TestAFailoverCannotBeStartedOnAPlanThatHasChangedSinceItWasShown(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())
	shown := f.fingerprint()

	// The standby's host stops declaring the address, so the procedure no
	// longer holds the step that moves it.
	f.saveDeclaration(domain.ActuatorDeclaration{
		NodeID: drRecoveryNode, State: domain.ActuatorDeclarationRead, Digest: "cccccccccccccccc",
		Services:  []domain.ActuatorService{{Unit: drService, Verbs: []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart}}},
		Clusters:  []string{drCluster},
		Addresses: []string{},
	})
	if now := f.fingerprint(); now == shown {
		t.Fatal("the plan did not change, so this test proves nothing")
	}

	refused := f.startAs(drApprover, approved.ID, domain.PlanFailover, shown)
	if refused.Code != http.StatusConflict {
		t.Fatalf("a failover ran a procedure nobody was shown: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "plan_changed", "read it again")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
	// The procedure as it stands now is accepted.
	if got := f.startAs(drApprover, approved.ID, domain.PlanFailover, f.fingerprint()); got.Code != http.StatusCreated {
		t.Fatalf("starting on the plan as it stands = %d %s", got.Code, got.Body.String())
	}
}

// ---- the run it creates ----

// What makes this run a group's failover rather than a procedure that happens
// to fence things, read back off the record the engine will advance.
func TestAStartedFailoverCarriesItsGroupItsFenceItsDeclarationAndWhetherItIsADrill(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declareAs(drDeclarer, domain.EventServerLost, true)
	approved := f.approved(declared)

	got := f.startAs(drApprover, approved.ID, domain.PlanFailover, f.fingerprint())
	if got.Code != http.StatusCreated {
		t.Fatalf("starting the failover = %d %s", got.Code, got.Body.String())
	}
	run := decodeRunView(t, got.Body.Bytes())

	// Read it again from the record, because a run is advanced from the record
	// and not from the answer the start gave.
	reread := f.as(drApprover, http.MethodGet, "/api/v1/runbook-runs/"+run.ID, "")
	if reread.Code != http.StatusOK {
		t.Fatalf("reading the run back = %d %s", reread.Code, reread.Body.String())
	}
	for _, carried := range []struct {
		what string
		view runView
	}{{"the answer the start gave", run}, {"the run read back", decodeRunView(t, reread.Body.Bytes())}} {
		if carried.view.GroupID != f.group.ID {
			t.Errorf("%s names group %q, want %s", carried.what, carried.view.GroupID, f.group.ID)
		}
		if strings.Join(carried.view.FenceRequired, ",") != drPrimaryNode {
			t.Errorf("%s has to fence %v, want exactly the primary side (%s)",
				carried.what, carried.view.FenceRequired, drPrimaryNode)
		}
		if carried.view.DeclarationID != approved.ID {
			t.Errorf("%s names declaration %q, want %s", carried.what, carried.view.DeclarationID, approved.ID)
		}
		if !carried.view.Drill {
			t.Errorf("%s does not mark a drill's run as a drill", carried.what)
		}
	}

	// And the declaration is spent on this run.
	spent := f.stored(approved.ID)
	if spent.Status != domain.DeclarationStarted || spent.RunID != run.ID {
		t.Fatalf("the declaration reads %s with runId %q, want %s on %s",
			spent.Status, spent.RunID, domain.DeclarationStarted, run.ID)
	}
}

// One declaration authorises one run. A second start against the same one is
// refused, and the refusal names the run it already authorised.
func TestADeclarationAuthorisesOneRunAndASecondStartIsRefusedNamingTheFirst(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())

	first := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if first.Code != http.StatusCreated {
		t.Fatalf("starting the failover = %d %s", first.Code, first.Body.String())
	}
	runID := decodeRunView(t, first.Body.Bytes()).ID

	second := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if second.Code != http.StatusConflict {
		t.Fatalf("one declaration started a second run: %d %s", second.Code, second.Body.String())
	}
	saysAll(t, "the refusal", second.Body.String(), "cannot_start", runID, "one declaration authorises one run")
	if f.runCount() != 1 {
		t.Fatalf("%d runs were started from one declaration", f.runCount())
	}
}

// An approved declaration is good for a quarter of an hour, because the
// approver read the evidence when it was new. The refusal says what to do
// instead.
func TestAnApprovedDeclarationNobodyStartedInTimeCannotBeStarted(t *testing.T) {
	f := newDRFixture(t)
	approved := f.approved(f.declared())
	if left := approved.ExpiresAt.Sub(*approved.ApprovedAt).Round(time.Minute); left != domain.DeclarationStartValidity {
		t.Fatalf("an approved declaration waits %s to be started, want %s", left, domain.DeclarationStartValidity)
	}
	f.ranOut(approved.ID)

	refused := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if refused.Code != http.StatusConflict {
		t.Fatalf("a failover started on evidence nobody has looked at: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "cannot_start", domain.DeclarationExpired, "declare it again")
	if f.runCount() != 0 {
		t.Fatalf("a refused start left %d runs", f.runCount())
	}
}

// ---- drills ----

// A drill goes through all of it and is marked as one on every screen, every
// message and every record.
func TestADrillCarriesTheDrillWordOnItsBodyItsRecordAndItsRun(t *testing.T) {
	f := newDRFixture(t)
	f.theWholeOf(t, true, domain.DrillWords(true))
}

// And the real thing is marked as the real thing, in the same places, so that
// neither can be read as the other.
func TestARealDeclarationCarriesTheRealWordOnItsBodyItsRecordAndItsRun(t *testing.T) {
	f := newDRFixture(t)
	f.theWholeOf(t, false, domain.DrillWords(false))
}

// theWholeOf declares, approves and starts one, and holds its body, its audit
// records and its run to saying this word.
func (f *drFixture) theWholeOf(t *testing.T, drill bool, word string) {
	t.Helper()
	declared := f.declareAs(drDeclarer, domain.EventServerLost, drill)
	if declared.Drill != drill || declared.DrillWords != word {
		t.Fatalf("the declaration reads drill=%v %q, want %v %q", declared.Drill, declared.DrillWords, drill, word)
	}
	approved := f.approved(declared)
	if approved.DrillWords != word {
		t.Fatalf("the approved declaration reads %q", approved.DrillWords)
	}

	for _, event := range f.recordsOf(declared.ID) {
		if event.Metadata["drill"] != word {
			t.Errorf("the %s record's drill marking is %q, want %q", event.Result, event.Metadata["drill"], word)
		}
	}

	got := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if got.Code != http.StatusCreated {
		t.Fatalf("starting it = %d %s", got.Code, got.Body.String())
	}
	run := decodeRunView(t, got.Body.Bytes())
	if run.Drill != drill {
		t.Errorf("the run this %s declaration started reads drill=%v", word, run.Drill)
	}
	if !strings.Contains(run.Reason, word) {
		t.Errorf("the run's own reason does not say %q: %q", word, run.Reason)
	}
	for _, event := range f.recordsOf(declared.ID) {
		if event.Metadata["drill"] != word {
			t.Errorf("the %s record's drill marking is %q, want %q", event.Result, event.Metadata["drill"], word)
		}
	}
}

// The one thing a drill must never be is mistaken for the real thing, and the
// one thing a real one must never be is mistaken for a drill. No body and no
// record of one may carry the other's word.
func TestADrillAndARealDeclarationAreNeverReportedWithTheSameWord(t *testing.T) {
	for _, row := range []struct {
		what  string
		drill bool
	}{
		{"a drill", true}, {"the real thing", false},
	} {
		t.Run(row.what, func(t *testing.T) {
			f := newDRFixture(t)
			mine, theirs := domain.DrillWords(row.drill), domain.DrillWords(!row.drill)
			declared := f.declareAs(drDeclarer, domain.EventServerLost, row.drill)

			answers := map[string]string{
				"the declaration read back":            f.as(drApprover, http.MethodGet, "/api/v1/disaster-declarations/"+declared.ID, "").Body.String(),
				"the list of declarations":             f.as(drApprover, http.MethodGet, "/api/v1/disaster-declarations?groupId="+f.group.ID, "").Body.String(),
				"the plan this declaration authorises": f.as(drApprover, http.MethodGet, f.planPath(""), "").Body.String(),
			}
			approved := f.approved(declared)
			answers["the approval"] = f.as(drApprover, http.MethodGet, "/api/v1/disaster-declarations/"+approved.ID, "").Body.String()
			started := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
			if started.Code != http.StatusCreated {
				t.Fatalf("starting it = %d %s", started.Code, started.Body.String())
			}
			answers["the run it started"] = started.Body.String()
			for _, event := range f.recordsOf(declared.ID) {
				answers["the "+event.Result+" record"] = fmt.Sprintf("%+v", event)
			}

			for what, body := range answers {
				if !strings.Contains(body, mine) {
					t.Errorf("%s does not say %s: %s", what, mine, body)
				}
				if strings.Contains(body, theirs) {
					t.Errorf("%s calls %s %s: %s", what, row.what, theirs, body)
				}
			}
		})
	}
}

// recordsOf is every audit record of one declaration.
func (f *drFixture) recordsOf(declarationID string) []domain.AuditEvent {
	f.t.Helper()
	mine := []domain.AuditEvent{}
	for _, event := range f.auditOf(domain.AuditDisasterDeclaration) {
		if strings.HasSuffix(event.Target, declarationID) {
			mine = append(mine, event)
		}
	}
	if len(mine) == 0 {
		f.t.Fatalf("no audit record names %s", declarationID)
	}
	return mine
}
