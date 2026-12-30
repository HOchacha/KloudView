package api

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Declaring a disaster, over the routes.
//
// Everything here is about keeping two people two people, and about an approval
// being an approval of something somebody read. The store's own tests hold the
// table to one live declaration per group; these hold the routes to who may
// act, when, and what they have to say while doing it.

// ---- the grants, at each point ----

// Declaring is its own grant. Somebody who may approve a declaration may not
// make one, because the two being one grant would be one account carrying both
// halves of this step.
func TestDeclaringADisasterNeedsTheDeclareGrant(t *testing.T) {
	f := newDRFixture(t)
	refused := f.as(drApproveOnly, http.MethodPost, f.declarePath(),
		`{"event":"server-lost","observed":"r1n10 is dark","why":"the ledger is core banking"}`)
	if refused.Code != http.StatusForbidden {
		t.Fatalf("an account holding only approve-declaration declared one: %d %s", refused.Code, refused.Body.String())
	}
	if f.declarationCount() != 0 {
		t.Fatalf("a refused declaration was stored: %d are held", f.declarationCount())
	}
	// And the grant by itself is enough.
	if got := f.declareAs(drDeclareOnly, domain.EventServerLost, false); got.Status != domain.DeclarationDeclared {
		t.Fatalf("a declaration by somebody holding declare reads %s", got.Status)
	}
}

// Approving is a second grant, and holding the first is not holding it.
func TestApprovingADeclarationNeedsItsOwnGrantAndDeclaringIsNotEnough(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()

	refused := f.approveAs(drDeclareOnly, declared.ID, acknowledging(declared, "I agree"))
	if refused.Code != http.StatusForbidden {
		t.Fatalf("an account holding only declare approved one: %d %s", refused.Code, refused.Body.String())
	}
	if f.stored(declared.ID).Status != domain.DeclarationDeclared {
		t.Fatalf("a refused approval was written anyway: %s", f.stored(declared.ID).Status)
	}
	approved := f.approveAs(drApproveOnly, declared.ID, acknowledging(declared, "I read the evidence and agree"))
	if approved.Code != http.StatusOK {
		t.Fatalf("the approve-declaration grant did not let its holder approve: %d %s", approved.Code, approved.Body.String())
	}
}

// Reading a declaration needs only the grant to read the group, and somebody
// who holds that and nothing else may neither declare nor approve.
func TestReadingADeclarationNeedsOnlyTheGrantToReadTheGroup(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()

	read := f.as(drReader, http.MethodGet, "/api/v1/disaster-declarations/"+declared.ID, "")
	if read.Code != http.StatusOK {
		t.Fatalf("a reader could not read the declaration: %d %s", read.Code, read.Body.String())
	}
	if decodeDeclaration(t, read.Body.Bytes()).ID != declared.ID {
		t.Fatalf("the reader was given another declaration: %s", read.Body.String())
	}
	if listed := f.as(drReader, http.MethodGet, "/api/v1/disaster-declarations?groupId="+f.group.ID, ""); listed.Code != http.StatusOK {
		t.Fatalf("a reader could not list declarations: %d %s", listed.Code, listed.Body.String())
	}
	for _, act := range []struct{ what, path, body string }{
		{"declare", f.declarePath(), `{"event":"site-lost","observed":"the site is dark","why":"core banking"}`},
		{"approve", "/api/v1/disaster-declarations/" + declared.ID + "/approve", acknowledging(declared, "I agree")},
		{"withdraw", "/api/v1/disaster-declarations/" + declared.ID + "/withdraw", `{"why":"a mistake"}`},
	} {
		if got := f.as(drReader, http.MethodPost, act.path, act.body); got.Code != http.StatusForbidden {
			t.Fatalf("a reader could %s: %d %s", act.what, got.Code, got.Body.String())
		}
	}
}

// ---- two people ----

// The list is read at the moment of the act and not when the group was written.
// Every grant in this product put together is not a name on this group's list.
func TestSomebodyNotOnTheGroupsListCannotDeclareHoweverManyGrantsTheyHold(t *testing.T) {
	f := newDRFixture(t)
	refused := f.as(drOutsider, http.MethodPost, f.declarePath(),
		`{"event":"server-lost","observed":"r1n10 is dark","why":"the ledger is core banking"}`)
	if refused.Code != http.StatusForbidden {
		t.Fatalf("somebody on no list declared a disaster: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "not_a_declarer", drOutsider, f.group.Name, "may declare a disaster")
	if f.declarationCount() != 0 {
		t.Fatalf("a refused declaration was stored: %d are held", f.declarationCount())
	}
}

// The declarer may not approve their own. That is the whole of what a second
// person is for.
func TestTheDeclarerCannotApproveTheirOwnDeclaration(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	if declared.MayApprove {
		t.Fatalf("the declaration tells its own declarer they may approve it: %+v", declared)
	}
	saysAll(t, "the declaration's own refusal", declared.ApproveRefusal, drDeclarer, "cannot also approve")

	refused := f.approveAs(drDeclarer, declared.ID, acknowledging(declared, "I still agree with myself"))
	if refused.Code != http.StatusConflict {
		t.Fatalf("the declarer approved their own declaration: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "cannot_approve", "second person")
	if f.stored(declared.ID).ApprovedBy != "" {
		t.Fatalf("the refused self-approval was written: %+v", f.stored(declared.ID))
	}
}

// The second person has to be somebody who could have declared it themselves.
// An approver from outside the group's list is a signature from somebody the
// group never agreed to.
func TestTheApproverMustBeSomebodyWhoCouldHaveDeclaredItThemselves(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()

	refused := f.approveAs(drOutsider, declared.ID, acknowledging(declared, "looks right to me"))
	if refused.Code != http.StatusForbidden {
		t.Fatalf("somebody on no list approved a declaration: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "not_a_declarer", "could have declared", f.group.Name)
	if f.stored(declared.ID).Status != domain.DeclarationDeclared {
		t.Fatalf("the refused approval was written anyway: %s", f.stored(declared.ID).Status)
	}
}

// A list is written months before the night it is used, and somebody on it may
// have left. The account, not the list, is what the check reads.
func TestADeclarerWhoseAccountWasDisabledSinceTheListWasWrittenIsRefused(t *testing.T) {
	f := newDRFixture(t)
	leaver, ok := f.memory.User("user-104")
	if !ok {
		t.Fatal("the fixture has no account to disable")
	}
	// Still on the group's list, and no longer working here.
	leaver.Status = "disabled"
	f.memory.PutUser(leaver)

	refused := f.as(drLeaver, http.MethodPost, f.declarePath(),
		`{"event":"server-lost","observed":"r1n10 is dark","why":"the ledger is core banking"}`)
	if refused.Code != http.StatusForbidden {
		t.Fatalf("a disabled account declared a disaster: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "not_a_declarer", "disabled")

	// And the same account cannot be the second person either.
	declared := f.declared()
	second := f.approveAs(drLeaver, declared.ID, acknowledging(declared, "I agree"))
	if second.Code != http.StatusForbidden {
		t.Fatalf("a disabled account approved a declaration: %d %s", second.Code, second.Body.String())
	}
	saysAll(t, "the refusal", second.Body.String(), "disabled")
}

// Two people declaring the same disaster in the same minute is the ordinary
// case. One declaration survives, and the second person is told whose it is and
// that approving it is what makes this two people.
func TestTwoPeopleDeclaringAtOnceLeaveOneDeclarationAndTheSecondIsToldToApproveIt(t *testing.T) {
	f := newDRFixture(t)
	body := `{"event":"site-lost","observed":"the whole of Seoul IDC is dark","why":"the ledger is core banking"}`

	var wait sync.WaitGroup
	answers := make([]*struct {
		code int
		body string
	}, 2)
	for index, who := range []string{drDeclarer, drApprover} {
		wait.Add(1)
		go func(index int, who string) {
			defer wait.Done()
			got := f.as(who, http.MethodPost, f.declarePath(), body)
			answers[index] = &struct {
				code int
				body string
			}{got.Code, got.Body.String()}
		}(index, who)
	}
	wait.Wait()

	created, conflicted := 0, ""
	for _, answer := range answers {
		switch answer.code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicted = answer.body
		default:
			t.Fatalf("a declaration answered %d: %s", answer.code, answer.body)
		}
	}
	if created != 1 || conflicted == "" {
		t.Fatalf("%d declarations were taken; one and one conflict is the whole point: %+v %+v", created, answers[0], answers[1])
	}
	if f.declarationCount() != 1 {
		t.Fatalf("%d declarations are held for one group", f.declarationCount())
	}
	live, found, err := f.declarations.LiveDeclaration(t.Context(), f.group.ID)
	if err != nil || !found {
		t.Fatalf("no live declaration survived: found=%v err=%v", found, err)
	}
	saysAll(t, "the second declarer's refusal", conflicted, "already_declared", live.DeclaredBy, "approve it rather than")
}

// ---- say what is lost ----

// An approval that does not name the loss is not an approval of it. The figure
// travels back so that a console which failed to render it cannot collect a
// signature for a loss nobody saw.
func TestAnApprovalThatDoesNotNameTheLossIsRefused(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	if !declared.Loss.Known || declared.Loss.WorstBehindSeconds == nil {
		t.Fatalf("this test needs a declaration whose loss is known: %+v", declared.Loss)
	}

	refused := f.approveAs(drApprover, declared.ID, `{"why":"I agree"}`)
	if refused.Code != http.StatusConflict {
		t.Fatalf("an approval naming no loss = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "loss_not_acknowledged", "say what loss you are approving", "-1")
	if f.stored(declared.ID).Status != domain.DeclarationDeclared {
		t.Fatalf("the refused approval was written anyway: %s", f.stored(declared.ID).Status)
	}
}

// A figure that is not the figure this declaration carries is a figure from
// another reading, and what was approved is then not what the record says.
func TestAnApprovalNamingALossThisDeclarationDoesNotSayIsRefused(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	behind := *declared.Loss.WorstBehindSeconds

	refused := f.approveAs(drApprover, declared.ID, `{"why":"I agree","acknowledgedLossSeconds":9}`)
	if refused.Code != http.StatusConflict {
		t.Fatalf("an approval of 9 seconds against %d = %d %s", behind, refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "loss_not_acknowledged", "9", "read it again")
	if !strings.Contains(refused.Body.String(), strconv.Itoa(behind)) {
		t.Fatalf("the refusal does not name what the declaration says is lost (%d): %s", behind, refused.Body.String())
	}
}

// Approving "it could not be known" against a declaration that does place a
// recovery point is approving the wrong thing.
func TestApprovingAnUnknownLossWhenTheLossIsKnownIsRefused(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()

	refused := f.approveAs(drApprover, declared.ID, `{"why":"I agree","acknowledgedLossSeconds":-1}`)
	if refused.Code != http.StatusConflict {
		t.Fatalf("approving an unknown against a known loss = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "loss_not_acknowledged", "does place a recovery point",
		strconv.Itoa(*declared.Loss.WorstBehindSeconds))
}

// And a figure against a loss that cannot be known is a figure nobody read: a
// standby cut off from its primary reports nothing waiting, which is the same
// reading as one that is byte-for-byte current.
func TestApprovingAFigureWhenTheLossCannotBeKnownIsRefused(t *testing.T) {
	f := newDRFixture(t)
	f.standbyCutOff()
	declared := f.declared()
	if declared.Loss.Known {
		t.Fatalf("this test needs a loss that cannot be known: %+v", declared.Loss)
	}

	refused := f.approveAs(drApprover, declared.ID, `{"why":"I agree","acknowledgedLossSeconds":120}`)
	if refused.Code != http.StatusConflict {
		t.Fatalf("approving 120 seconds against an unknowable loss = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "loss_not_acknowledged", "cannot be read", "-1")
}

// Approving what cannot be known, as what cannot be known, is an approval.
func TestApprovingTheUnknownIsAnApprovalWhenTheLossCannotBeKnown(t *testing.T) {
	f := newDRFixture(t)
	f.standbyCutOff()
	declared := f.declared()

	approved := f.approveAs(drApprover, declared.ID, `{"why":"nobody can read the position and we are going anyway","acknowledgedLossSeconds":-1}`)
	if approved.Code != http.StatusOK {
		t.Fatalf("approving an unknowable loss with -1 = %d %s", approved.Code, approved.Body.String())
	}
	body := decodeDeclaration(t, approved.Body.Bytes())
	if body.Status != domain.DeclarationApproved || body.ApprovedBy != drApprover {
		t.Fatalf("the approved declaration reads %+v", body)
	}
}

// An approval says why in the approver's own words. A second button press is
// not a second judgement.
func TestAnApprovalWithNoWordsIsRefused(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	refused := f.approveAs(drApprover, declared.ID, `{"why":"   ","acknowledgedLossSeconds":120}`)
	if refused.Code != http.StatusBadRequest {
		t.Fatalf("an approval with no words = %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "fields_required", "second judgement")
}

// ---- the windows ----

// A declaration made at two in the morning and approved at six is approved
// against evidence nobody has looked at. The refusal says what to do instead.
func TestADeclarationNobodyApprovedInTimeCannotBeApproved(t *testing.T) {
	f := newDRFixture(t)
	declared := f.declared()
	if declared.ExpiresAt.Sub(declared.DeclaredAt).Round(time.Minute) != domain.DeclarationApprovalValidity {
		t.Fatalf("a declaration waits %s for its second person, want %s",
			declared.ExpiresAt.Sub(declared.DeclaredAt), domain.DeclarationApprovalValidity)
	}
	f.ranOut(declared.ID)

	refused := f.approveAs(drApprover, declared.ID, acknowledging(declared, "I agree"))
	if refused.Code != http.StatusConflict {
		t.Fatalf("a declaration whose window closed was approved: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "cannot_approve", domain.DeclarationExpired, "declare it again")
	if f.stored(declared.ID).Status != domain.DeclarationExpired {
		t.Fatalf("the declaration reads %s", f.stored(declared.ID).Status)
	}
}

// ---- withdrawal ----

// A declaration somebody made by mistake at three in the morning costs them one
// request, whether or not a second person has already agreed with it.
func TestADeclarationIsWithdrawnWithOneRequestBeforeAnythingIsTouched(t *testing.T) {
	for _, row := range []struct {
		status string
		reach  func(*drFixture) declarationBody
	}{
		{domain.DeclarationDeclared, func(f *drFixture) declarationBody { return f.declared() }},
		{domain.DeclarationApproved, func(f *drFixture) declarationBody { return f.approved(f.declared()) }},
	} {
		t.Run("a declaration that is "+row.status, func(t *testing.T) {
			f := newDRFixture(t)
			declaration := row.reach(f)
			if declaration.Status != row.status || !declaration.MayWithdraw {
				t.Fatalf("the declaration reads %s, mayWithdraw=%v (%s)", declaration.Status, declaration.MayWithdraw, declaration.WithdrawRefusal)
			}

			got := f.as(drDeclarer, http.MethodPost, "/api/v1/disaster-declarations/"+declaration.ID+"/withdraw",
				`{"why":"r1n10 came back on its own"}`)
			if got.Code != http.StatusOK {
				t.Fatalf("withdrawing a %s declaration = %d %s", row.status, got.Code, got.Body.String())
			}
			body := decodeDeclaration(t, got.Body.Bytes())
			if body.Status != domain.DeclarationWithdrawn || body.WithdrawnBy != drDeclarer || body.WithdrawnWhy != "r1n10 came back on its own" {
				t.Fatalf("the withdrawn declaration reads %+v", body)
			}
			// And the group may be declared again, because nothing stands.
			if again := f.declareAs(drApprover, domain.EventServerLost, false); again.ID == declaration.ID {
				t.Fatalf("the second declaration is the first: %s", again.ID)
			}
		})
	}
}

// Once the first change has been made to a host there is nothing to withdraw:
// the change is on the host and the way back is a procedure of its own.
func TestAWithdrawalIsRefusedOnceAHostHasBeenTouchedAndNamesTheFailback(t *testing.T) {
	f := newDRFixture(t)
	declaration := f.approved(f.declared())
	touched := f.stored(declaration.ID)
	at := time.Now().UTC()
	touched.FirstActionAt = &at
	f.write(touched)

	refused := f.as(drDeclarer, http.MethodPost, "/api/v1/disaster-declarations/"+declaration.ID+"/withdraw",
		`{"why":"I have changed my mind"}`)
	if refused.Code != http.StatusConflict {
		t.Fatalf("a declaration that has already fenced a host was withdrawn: %d %s", refused.Code, refused.Body.String())
	}
	saysAll(t, "the refusal", refused.Body.String(), "cannot_withdraw", "nothing to withdraw", "failback", "not an undo")
	if f.stored(declaration.ID).Status != domain.DeclarationApproved {
		t.Fatalf("the refused withdrawal was written anyway: %s", f.stored(declaration.ID).Status)
	}
}

// ---- the way home ----

// Every kind of plan this product offers has to be reachable from something a
// person can declare. The start route accepts any kind PlanKinds names, and
// then refuses the ones no declaration event maps to -- with a message telling
// the reader to "declare the one you mean", which they cannot do. A kind that
// can be asked for and never authorised is a route that exists on paper only.
func TestEveryKindOfPlanIsAuthorisedBySomethingSomebodyCanDeclare(t *testing.T) {
	for _, kind := range domain.PlanKinds() {
		authorised := []string{}
		for _, event := range domain.DeclarationEvents() {
			if planKindFor(event) == kind {
				authorised = append(authorised, event)
			}
		}
		if len(authorised) == 0 {
			t.Errorf("no declaration event authorises a %q, so the start route accepts that kind and then "+
				"refuses it as wrong_kind for ever. The declarable events are %v",
				kind, domain.DeclarationEvents())
		}
	}
}

// A declaration is spent when the run it authorised has finished, and a spent
// declaration stands in nobody's way. Without this a group that has been
// failed over once can never be declared again for anything: the started
// declaration stays live for ever, so declaring is refused as already_declared,
// withdrawing is refused because a host has been touched, and starting again is
// refused because one declaration authorises one run. The way home is the first
// thing that hits it, but a second failover years later hits it just the same.
func TestADeclarationWhoseRunHasFinishedStopsStandingInTheWayOfTheNextOne(t *testing.T) {
	f := newDRFixture(t)
	first := f.approved(f.declared())
	started := f.startAs(drApprover, first.ID, domain.PlanFailover, f.fingerprint())
	if started.Code != http.StatusCreated {
		t.Fatalf("starting the first failover: %d %s", started.Code, started.Body.String())
	}
	if status := f.stored(first.ID).Status; status != domain.DeclarationStarted {
		t.Fatalf("after starting, the declaration reads %q", status)
	}

	// The run finishes, however it finished. This is what the night does: the
	// last step lands and the engine takes the run out of its live statuses.
	f.finishRun(f.runID(first.ID), domain.RunSucceeded)

	if status := f.stored(first.ID).Status; status != domain.DeclarationSpent {
		t.Errorf("the run it authorised has finished and the declaration still reads %q. "+
			"While it is live nothing else can be declared for this group", status)
	}

	// And the point of all of it: the next declaration is no longer refused
	// because of this one. It may well be refused for a reason of its own --
	// whether the way home is possible is the next test's business -- but
	// "somebody already declared this" must not be the answer once the run
	// that declaration authorised is over.
	second := f.as(drDeclarer, http.MethodPost, f.declarePath(),
		`{"event":"come-home","observed":"r1n10 is rebuilt and reports streaming from the Busan side",`+
			`"why":"the ledger belongs at the Seoul site and the way back is clear"}`)
	if strings.Contains(second.Body.String(), "already_declared") {
		t.Fatalf("the finished run's declaration still blocks the next one: %d %s",
			second.Code, second.Body.String())
	}
}

// The way home, declared and approved like anything else, authorises a failback
// and refuses to be spent on anything else. This is the whole of what the
// product promises an approver when it tells them, in the consequences they
// agree to, that data written at the recovery site has to be brought back and
// that the way home is a second run.
func TestComingHomeIsDeclaredAndAuthorisesAFailbackAndNothingElse(t *testing.T) {
	f := newDRFixture(t)
	f.wayHome()

	declared := f.declareAs(drDeclarer, domain.EventComeHome, false)
	approved := f.approved(declared)

	// The same declaration cannot be spent on a failover: the sides are the
	// other way round now, and a failover of this group would fence the host
	// that holds the rebuilt copy.
	wrong := f.startAs(drApprover, approved.ID, domain.PlanFailover, "")
	if wrong.Code != http.StatusConflict {
		t.Fatalf("a come-home declaration started a failover: %d %s", wrong.Code, wrong.Body.String())
	}
	saysAll(t, "the refusal", wrong.Body.String(), "wrong_kind", "come-home", "failback")

	started := f.startAs(drApprover, approved.ID, domain.PlanFailback,
		domain.StepsFingerprint(f.plan(drApprover, domain.PlanFailback).Procedure))
	if started.Code != http.StatusCreated {
		t.Fatalf("a declared and approved way home would not start: %d %s", started.Code, started.Body.String())
	}
	if status := f.stored(approved.ID).Status; status != domain.DeclarationStarted {
		t.Fatalf("after starting the failback the declaration reads %q", status)
	}
}

// A run waiting for a person is not over: somebody records what they saw on the
// host and it goes on, promote included. Its declaration has to stand until
// then, or a second one could be declared for a group that is halfway across.
func TestADeclarationStandsWhileItsRunWaitsForAPerson(t *testing.T) {
	f := newDRFixture(t)
	first := f.approved(f.declared())
	if started := f.startAs(drApprover, first.ID, domain.PlanFailover, f.fingerprint()); started.Code != http.StatusCreated {
		t.Fatalf("starting the failover: %d %s", started.Code, started.Body.String())
	}
	f.finishRun(f.runID(first.ID), domain.RunNeedsPerson)
	f.server.ResumeRunbookRuns(t.Context())

	if status := f.stored(first.ID).Status; status != domain.DeclarationStarted {
		t.Fatalf("the run is waiting for a person and its declaration reads %q", status)
	}
}

// The server can stop between a run finishing and its declaration being spent,
// and nothing advances a finished run again. Starting up has to finish the job.
func TestADeclarationLeftStartedByAFinishedRunIsSpentOnStartUp(t *testing.T) {
	f := newDRFixture(t)
	first := f.approved(f.declared())
	if started := f.startAs(drApprover, first.ID, domain.PlanFailover, f.fingerprint()); started.Code != http.StatusCreated {
		t.Fatalf("starting the failover: %d %s", started.Code, started.Body.String())
	}
	run, found, err := f.runs.Run(t.Context(), f.runID(first.ID))
	if err != nil || !found {
		t.Fatalf("reading the run: found=%v err=%v", found, err)
	}
	expected := run.UpdatedAt
	run.Status, run.UpdatedAt = domain.RunSucceeded, expected.Add(time.Millisecond)
	if err := f.runs.SaveRun(t.Context(), run, expected, nil, nil); err != nil {
		t.Fatal(err)
	}

	f.server.ResumeRunbookRuns(t.Context())
	if status := f.stored(first.ID).Status; status != domain.DeclarationSpent {
		t.Fatalf("the run finished before the restart and its declaration still reads %q", status)
	}
}
