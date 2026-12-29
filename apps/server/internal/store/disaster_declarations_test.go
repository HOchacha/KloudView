package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// openDeclarations gives one test a database of its own and the declaration
// store on it. The tests here hold a whole table to one live row per group, so
// they cannot share a database.
func openDeclarations(t *testing.T) (context.Context, *PostgresDeclarations) {
	t.Helper()
	ctx := context.Background()
	database, err := OpenPostgres(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return ctx, database.Declarations()
}

func aDeclaration(id, group, by string, at time.Time) domain.DisasterDeclaration {
	return domain.DisasterDeclaration{
		ID: id, GroupID: group, GroupName: "Ledger", Event: domain.EventServerLost,
		Observed: "r1n10 stopped answering at 02:11", Why: "the ledger is the core banking function",
		Status: domain.DeclarationDeclared, DeclaredBy: by, DeclaredAt: at,
		ExpiresAt: at.Add(domain.DeclarationApprovalValidity), UpdatedAt: at,
		Evidence: domain.DeclarationEvidence{ObservedAt: at, Facts: []domain.DeclarationFact{
			{Subject: "node-r1n10", Name: domain.FactAgentReporting, State: "silent"},
		}},
		FenceRequired: []string{"node-r1n10"}, TargetIDs: []string{"node-r1n10", "node-r2n10"},
	}
}

func TestADeclarationIsReadBackAsItWasWritten(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(0)
	declaration := aDeclaration("decl-1", "group-ledger", "alice", now)
	if err := store.CreateDeclaration(ctx, declaration); err != nil {
		t.Fatal(err)
	}
	read, ok, err := store.Declaration(ctx, "decl-1")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if read.Observed != declaration.Observed || read.Why != declaration.Why {
		t.Fatalf("the declarer's own words did not survive: %+v", read)
	}
	if len(read.Evidence.Facts) != 1 || read.Evidence.Facts[0].State != "silent" {
		t.Fatalf("the evidence did not survive: %+v", read.Evidence)
	}
	if strings.Join(read.FenceRequired, ",") != "node-r1n10" {
		t.Fatalf("what has to be fenced did not survive: %v", read.FenceRequired)
	}
}

func TestTwoPeopleDeclaringAtOnceLeaveOneDeclaration(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(0)
	// Two operators, the same group, the same minute. This is the ordinary
	// case on a disaster night and not a contrived race.
	var wait sync.WaitGroup
	results := make([]error, 8)
	for index := range results {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			declarer := "alice"
			if index%2 == 1 {
				declarer = "bob"
			}
			results[index] = store.CreateDeclaration(ctx,
				aDeclaration("decl-"+string(rune('a'+index)), "group-ledger", declarer, now))
		}(index)
	}
	wait.Wait()
	accepted, refused := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrDeclarationExists):
			refused++
		default:
			t.Fatalf("a declaration failed for the wrong reason: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("%d declarations were accepted for one group, and one is the whole point", accepted)
	}
	if refused != len(results)-1 {
		t.Fatalf("%d were refused and %d should have been", refused, len(results)-1)
	}
	live, ok, err := store.LiveDeclaration(ctx, "group-ledger")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if live.Status != domain.DeclarationDeclared {
		t.Fatalf("the surviving declaration is %s", live.Status)
	}
}

func TestAWithdrawnDeclarationLetsTheNextOneThrough(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(0)
	first := aDeclaration("decl-1", "group-ledger", "alice", now)
	if err := store.CreateDeclaration(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDeclaration(ctx, aDeclaration("decl-2", "group-ledger", "bob", now)); !errors.Is(err, ErrDeclarationExists) {
		t.Fatalf("a second live declaration was accepted: %v", err)
	}
	withdrawn := now.Add(time.Minute)
	first.Status, first.WithdrawnBy, first.WithdrawnAt, first.UpdatedAt = domain.DeclarationWithdrawn, "alice", &withdrawn, withdrawn
	if err := store.SaveDeclaration(ctx, first, now); err != nil {
		t.Fatal(err)
	}
	// Somebody made a mistake at three in the morning, took it back, and has
	// to be able to declare again.
	if err := store.CreateDeclaration(ctx, aDeclaration("decl-2", "group-ledger", "bob", withdrawn)); err != nil {
		t.Fatalf("a declaration after a withdrawal was refused: %v", err)
	}
}

func TestASaveIsHeldToTheVersionItRead(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(0)
	declaration := aDeclaration("decl-1", "group-ledger", "alice", now)
	if err := store.CreateDeclaration(ctx, declaration); err != nil {
		t.Fatal(err)
	}
	approved := now.Add(time.Minute)
	first := declaration
	first.Status, first.ApprovedBy, first.ApprovedAt, first.UpdatedAt = domain.DeclarationApproved, "bob", &approved, approved
	if err := store.SaveDeclaration(ctx, first, now); err != nil {
		t.Fatal(err)
	}
	// A second console that read the declaration before bob approved it must
	// not be able to overwrite what bob did.
	second := declaration
	second.Status, second.WithdrawnBy, second.UpdatedAt = domain.DeclarationWithdrawn, "carol", approved
	if err := store.SaveDeclaration(ctx, second, now); !errors.Is(err, ErrDeclarationChanged) {
		t.Fatalf("a stale write went through: %v", err)
	}
	read, _, err := store.Declaration(ctx, "decl-1")
	if err != nil {
		t.Fatal(err)
	}
	if read.Status != domain.DeclarationApproved || read.ApprovedBy != "bob" {
		t.Fatalf("the record reads %s by %q", read.Status, read.ApprovedBy)
	}
}

func TestADeclarationNobodyApprovedInTimeIsAged(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(-time.Hour)
	if err := store.CreateDeclaration(ctx, aDeclaration("decl-1", "group-ledger", "alice", now)); err != nil {
		t.Fatal(err)
	}
	later := aMoment(0)
	expired, err := store.ExpireDeclarations(ctx, later)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0] != "decl-1" {
		t.Fatalf("aged %v", expired)
	}
	read, _, err := store.Declaration(ctx, "decl-1")
	if err != nil {
		t.Fatal(err)
	}
	if read.Status != domain.DeclarationExpired {
		t.Fatalf("the document still reads %s, so a reader of the payload and a reader of the column disagree", read.Status)
	}
	if _, ok, _ := store.LiveDeclaration(ctx, "group-ledger"); ok {
		t.Fatal("an expired declaration still counts as live")
	}
	// And the group may be declared again, because the index no longer holds.
	if err := store.CreateDeclaration(ctx, aDeclaration("decl-2", "group-ledger", "bob", later)); err != nil {
		t.Fatalf("a declaration after an expiry was refused: %v", err)
	}
}

func TestAFailoverThatIsRunningIsNotAgedOutFromUnderItself(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(-time.Hour)
	declaration := aDeclaration("decl-1", "group-ledger", "alice", now)
	declaration.Status, declaration.RunID, declaration.UpdatedAt = domain.DeclarationStarted, "run-9", now
	if err := store.CreateDeclaration(ctx, declaration); err != nil {
		t.Fatal(err)
	}
	expired, err := store.ExpireDeclarations(ctx, aMoment(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 0 {
		t.Fatalf("a failover already fencing a server had its authorisation taken away half way through: %v", expired)
	}
	read, ok, err := store.DeclarationForRun(ctx, "run-9")
	if err != nil || !ok {
		t.Fatalf("a run could not be traced back to what authorised it: ok=%v err=%v", ok, err)
	}
	if read.ID != "decl-1" {
		t.Fatalf("run-9 traces back to %s", read.ID)
	}
}

func TestTheLiveDeclarationStatusesAgreeWithTheDomain(t *testing.T) {
	// The partial index is domain.DisasterDeclaration.Live written as SQL. If
	// the two ever disagree, a status the domain calls live stops being held
	// to one per group, which is the one thing this table is for.
	every := []string{
		domain.DeclarationDeclared, domain.DeclarationApproved, domain.DeclarationStarted,
		domain.DeclarationWithdrawn, domain.DeclarationExpired, domain.DeclarationSpent,
	}
	for _, status := range every {
		inSQL := strings.Contains(declarationLiveStatuses, "'"+status+"'")
		inDomain := domain.DisasterDeclaration{Status: status}.Live()
		if inSQL != inDomain {
			t.Fatalf("%s is live in the domain (%v) and in SQL (%v)", status, inDomain, inSQL)
		}
	}
}

func TestADeclarationListIsNewestFirstAndPerGroup(t *testing.T) {
	ctx, store := openDeclarations(t)
	now := aMoment(-time.Hour)
	first := aDeclaration("decl-1", "group-ledger", "alice", now)
	first.Status = domain.DeclarationWithdrawn
	second := aDeclaration("decl-2", "group-ledger", "bob", now.Add(10*time.Minute))
	other := aDeclaration("decl-3", "group-core", "alice", now.Add(20*time.Minute))
	for _, declaration := range []domain.DisasterDeclaration{first, second, other} {
		if err := store.CreateDeclaration(ctx, declaration); err != nil {
			t.Fatal(err)
		}
	}
	ledger, err := store.ListDeclarations(ctx, "group-ledger", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != 2 || ledger[0].ID != "decl-2" {
		t.Fatalf("one group's declarations read %+v", ledger)
	}
	all, err := store.ListDeclarations(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != "decl-3" {
		t.Fatalf("every group's declarations read %d, newest %s", len(all), all[0].ID)
	}
}
