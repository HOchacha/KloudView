package domain

import (
	"strings"
	"testing"
	"time"
)

// A declaration is what turns a loss into something this product will act on,
// and it is the one place two people are required rather than preferred. These
// hold it to that: one person cannot be both, it runs out, it can be taken
// back until a host has been touched and never after, and evidence that moved
// between the approval and the start is a decision to make again.

func declarationAt(now time.Time) DisasterDeclaration {
	return DisasterDeclaration{
		ID: "decl-1", GroupID: "group-ledger", GroupName: "Ledger", Event: EventServerLost,
		Observed: "r1n10 stopped answering at 02:11 and its console shows nothing",
		Why:      "the ledger is the core banking function and it has been down for three minutes",
		Status:   DeclarationDeclared, DeclaredBy: "alice", DeclaredAt: now,
		ExpiresAt: now.Add(DeclarationApprovalValidity),
		Evidence: DeclarationEvidence{ObservedAt: now, Facts: []DeclarationFact{
			{Subject: oldPrimary, Name: FactAgentReporting, State: StateSilent},
			{Subject: newPrimary + "/ledger", Name: FactClusterRole, State: "standby"},
			{Subject: newPrimary + "/ledger", Name: FactUpstreamConnected, State: StateNo},
		}},
		FenceRequired: []string{oldPrimary}, TargetIDs: []string{oldPrimary, newPrimary},
	}
}

func TestTheDeclarerCannotAlsoApprove(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	refusal := declaration.MayApprove("alice", now)
	if refusal == "" {
		t.Fatal("one account did both, and a second person is the whole of what this step is")
	}
	if !strings.Contains(refusal, "alice") {
		t.Fatalf("the refusal does not name who declared it: %s", refusal)
	}
	// The same account under a different spelling is the same account.
	if declaration.MayApprove("  ALICE ", now) == "" {
		t.Fatal("a different spelling of the same name got round it")
	}
	if refusal := declaration.MayApprove("bob", now); refusal != "" {
		t.Fatalf("a second person was refused: %s", refusal)
	}
}

func TestADeclarationRunsOutBeforeAnybodyApproves(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	late := now.Add(DeclarationApprovalValidity).Add(time.Second)
	refusal := declaration.MayApprove("bob", late)
	if refusal == "" {
		t.Fatal("a declaration nobody approved in time still stood")
	}
	if !strings.Contains(refusal, "Declare it again") {
		t.Fatalf("the refusal does not say what to do instead: %s", refusal)
	}
}

func TestAnApprovedDeclarationRunsOutBeforeAnybodyStarts(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	approved := now.Add(time.Minute)
	declaration.Status, declaration.ApprovedBy, declaration.ApprovedAt = DeclarationApproved, "bob", &approved
	declaration.ExpiresAt = approved.Add(DeclarationStartValidity)
	if refusal := declaration.MayStart(approved.Add(time.Minute)); refusal != "" {
		t.Fatalf("an approved declaration could not be started: %s", refusal)
	}
	late := approved.Add(DeclarationStartValidity).Add(time.Second)
	refusal := declaration.MayStart(late)
	if refusal == "" {
		t.Fatal("a failover was started on evidence nobody had looked at for a quarter of an hour")
	}
	if !strings.Contains(refusal, "ran out") {
		t.Fatalf("the refusal does not say why: %s", refusal)
	}
}

func TestADeclarationAuthorisesOneRunAndNoMore(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	declaration.Status, declaration.RunID = DeclarationStarted, "run-77"
	refusal := declaration.MayStart(now)
	if refusal == "" || !strings.Contains(refusal, "run-77") {
		t.Fatalf("a second run was authorised by one declaration: %q", refusal)
	}
}

func TestAnUnapprovedDeclarationStartsNothing(t *testing.T) {
	now := planTime()
	refusal := declarationAt(now).MayStart(now)
	if refusal == "" || !strings.Contains(refusal, "two people") {
		t.Fatalf("a failover ran on one person's word: %q", refusal)
	}
}

func TestADeclarationIsEasyToWithdrawUntilAHostHasBeenTouched(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	if refusal := declaration.MayWithdraw(); refusal != "" {
		t.Fatalf("a declaration nobody has acted on could not be withdrawn: %s", refusal)
	}
	declaration.Status = DeclarationApproved
	if refusal := declaration.MayWithdraw(); refusal != "" {
		t.Fatalf("an approved declaration could not be withdrawn before any action: %s", refusal)
	}
	touched := now.Add(2 * time.Minute)
	declaration.Status, declaration.FirstActionAt = DeclarationStarted, &touched
	refusal := declaration.MayWithdraw()
	if refusal == "" {
		t.Fatal("a declaration whose fence has already run was withdrawn, which puts nothing back")
	}
	if !strings.Contains(refusal, "failback") {
		t.Fatalf("the refusal does not say what the way back actually is: %s", refusal)
	}
}

func TestEvidenceThatMovedBetweenTheApprovalAndTheStartIsNamed(t *testing.T) {
	now := planTime()
	approved := declarationAt(now).Evidence
	current := DeclarationEvidence{ObservedAt: now.Add(10 * time.Minute), Facts: []DeclarationFact{
		// The server everybody thought was gone is answering again, and the
		// standby everybody was about to promote has become a primary.
		{Subject: oldPrimary, Name: FactAgentReporting, State: StateReporting},
		{Subject: newPrimary + "/ledger", Name: FactClusterRole, State: "primary"},
		{Subject: newPrimary + "/ledger", Name: FactUpstreamConnected, State: StateNo},
	}}
	changes := EvidenceChanges(approved, current)
	if len(changes) != 2 {
		t.Fatalf("%d changes found, and two facts moved: %+v", len(changes), changes)
	}
	words := []string{}
	for _, change := range changes {
		words = append(words, change.Words())
	}
	joined := strings.Join(words, " / ")
	for _, want := range []string{"silent", StateReporting, "standby", "primary"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the change does not say %q: %s", want, joined)
		}
	}
	if approved.Fingerprint16() == current.Fingerprint16() {
		t.Fatal("two different readings have the same fingerprint, so nothing could tell them apart")
	}
}

func TestEvidenceThatDidNotMoveIsNotReportedAsAChange(t *testing.T) {
	now := planTime()
	approved := declarationAt(now).Evidence
	// The same words read ten minutes later, in a different order, with
	// different timestamps on them.
	current := DeclarationEvidence{ObservedAt: now.Add(10 * time.Minute), Facts: []DeclarationFact{
		{Subject: newPrimary + "/ledger", Name: FactUpstreamConnected, State: StateNo, Detail: "read again"},
		{Subject: oldPrimary, Name: FactAgentReporting, State: StateSilent, Detail: "last heard 14 minutes ago"},
		{Subject: newPrimary + "/ledger", Name: FactClusterRole, State: "standby", Detail: "read at 02:24"},
	}}
	if changes := EvidenceChanges(approved, current); len(changes) != 0 {
		t.Fatalf("nothing moved and %d changes were reported: %+v", len(changes), changes)
	}
	if approved.Fingerprint16() != current.Fingerprint16() {
		t.Fatal("the same facts in a different order have different fingerprints")
	}
}

func TestADeclarationWithNoAccountOfWhatWasSeenIsRefused(t *testing.T) {
	now := planTime()
	declaration := declarationAt(now)
	declaration.Observed = "   "
	err := CheckDeclaration(declaration)
	if err == nil || !strings.Contains(err.Error(), "button press") {
		t.Fatalf("a declaration with no account was stored: %v", err)
	}
	declaration = declarationAt(now)
	declaration.Why = ""
	if err := CheckDeclaration(declaration); err == nil {
		t.Fatal("a declaration with no reason was stored")
	}
	declaration = declarationAt(now)
	declaration.Event = "something-else"
	if err := CheckDeclaration(declaration); err == nil {
		t.Fatal("a declaration naming an event this product does not have was stored")
	}
}

func TestADrillSaysSoInOnePlaceEverythingReads(t *testing.T) {
	if DrillWords(true) != "DRILL" || DrillWords(false) != "REAL" {
		t.Fatalf("%q and %q are what every screen, message and record says", DrillWords(true), DrillWords(false))
	}
	if DrillWords(true) == DrillWords(false) {
		t.Fatal("a drill and the real thing read the same")
	}
}

// ---- the evidence ----

func TestSilenceIsNeverReadAsAServerBeingOff(t *testing.T) {
	now := planTime()
	input := EvidenceInput{
		Group: ProtectionGroup{ID: "group-ledger"}, PrimarySideNodes: []string{oldPrimary},
		AgentSeen: map[string]time.Time{oldPrimary: now.Add(-20 * time.Minute)}, Now: now,
	}
	evidence := ReadDeclarationEvidence(input)
	fact := factNamed(t, evidence, oldPrimary, FactAgentReporting)
	if fact.State != StateSilent {
		t.Fatalf("a node last heard twenty minutes ago reads %q", fact.State)
	}
	if strings.Contains(strings.ToLower(fact.Detail), "off") || strings.Contains(strings.ToLower(fact.Detail), "down") {
		t.Fatalf("silence was reported as the server being off: %s", fact.Detail)
	}
	if !strings.Contains(fact.Detail, "last heard") {
		t.Fatalf("the fact does not say when it was last heard: %s", fact.Detail)
	}
}

func TestANodeNobodyHasEverHeardFromIsNotReporting(t *testing.T) {
	now := planTime()
	evidence := ReadDeclarationEvidence(EvidenceInput{
		Group: ProtectionGroup{ID: "group-ledger"}, PrimarySideNodes: []string{oldPrimary},
		AgentSeen: map[string]time.Time{}, Now: now,
	})
	fact := factNamed(t, evidence, oldPrimary, FactAgentReporting)
	if fact.State != StateSilent || !strings.Contains(fact.Detail, "never") {
		t.Fatalf("a node never heard from reads %q / %q", fact.State, fact.Detail)
	}
}

func TestAStandbyThatBecameAPrimaryShowsUpInTheFacts(t *testing.T) {
	now := planTime()
	input := postgresPair()
	evidence := ReadDeclarationEvidence(EvidenceInput{
		Group: input.Group, Members: input.Members, RecoverySideNodes: []string{newPrimary},
		Reports: input.Reports, AgentSeen: map[string]time.Time{newPrimary: now}, Now: now,
	})
	if fact := factNamed(t, evidence, newPrimary+"/ledger", FactClusterRole); fact.State != "standby" {
		t.Fatalf("the cluster reads %q", fact.State)
	}
	report := input.Reports[newPrimary]
	report.Databases[0].Cluster.Role = "primary"
	report.Databases[0].Cluster.Standby = nil
	input.Reports[newPrimary] = report
	moved := ReadDeclarationEvidence(EvidenceInput{
		Group: input.Group, Members: input.Members, RecoverySideNodes: []string{newPrimary},
		Reports: input.Reports, AgentSeen: map[string]time.Time{newPrimary: now}, Now: now,
	})
	if fact := factNamed(t, moved, newPrimary+"/ledger", FactClusterRole); fact.State != "primary" {
		t.Fatalf("the cluster reads %q", fact.State)
	}
	if len(EvidenceChanges(evidence, moved)) == 0 {
		t.Fatal("a standby that became a primary between an approval and a start was not noticed, and the one " +
			"thing that must not happen next is a promote")
	}
}

func TestAClusterNobodyCouldReadIsUnknownAndNotFine(t *testing.T) {
	now := planTime()
	input := postgresPair()
	report := input.Reports[newPrimary]
	report.Databases[0].State = "unreachable"
	report.Databases[0].Reason = "could not connect to the cluster"
	input.Reports[newPrimary] = report
	evidence := ReadDeclarationEvidence(EvidenceInput{
		Group: input.Group, RecoverySideNodes: []string{newPrimary}, Reports: input.Reports,
		AgentSeen: map[string]time.Time{newPrimary: now}, Now: now,
	})
	fact := factNamed(t, evidence, newPrimary+"/ledger", FactClusterRole)
	if fact.State != StateUnknown {
		t.Fatalf("a cluster nobody could read reads %q", fact.State)
	}
	if !strings.Contains(fact.Detail, "could not connect") {
		t.Fatalf("the fact does not say what went wrong: %s", fact.Detail)
	}
}

func TestARecoveryPointNobodyCouldPlaceIsNeverWithinTheObjective(t *testing.T) {
	now := planTime()
	for _, loss := range []ExpectedLoss{
		{Known: false, RPOMinutes: planMinutes(5), Summary: "nothing could be placed"},
		{Known: true, RPOMinutes: nil, WorstBehindSeconds: planMinutes(1), Summary: "no objective"},
		{Known: true, RPOMinutes: planMinutes(5), WorstBehindSeconds: nil, Summary: "no figure"},
	} {
		evidence := ReadDeclarationEvidence(EvidenceInput{
			Group: ProtectionGroup{ID: "group-ledger"}, Loss: loss, Now: now,
		})
		fact := factNamed(t, evidence, "group-ledger", FactWithinRPO)
		if fact.State != StateUnknown {
			t.Fatalf("a recovery point nobody could place reads %q for %+v", fact.State, loss)
		}
	}
	over := ReadDeclarationEvidence(EvidenceInput{
		Group: ProtectionGroup{ID: "group-ledger"}, Now: now,
		Loss: ExpectedLoss{Known: true, RPOMinutes: planMinutes(5), WorstBehindSeconds: planMinutes(900), OverRPO: true},
	})
	if fact := factNamed(t, over, "group-ledger", FactWithinRPO); fact.State != StateNo {
		t.Fatalf("a standby further behind than the objective reads %q", fact.State)
	}
}

func factNamed(t *testing.T, evidence DeclarationEvidence, subject, name string) DeclarationFact {
	t.Helper()
	for _, fact := range evidence.Facts {
		if fact.Subject == subject && fact.Name == name {
			return fact
		}
	}
	t.Fatalf("no %s fact about %s in %+v", name, subject, evidence.Facts)
	return DeclarationFact{}
}

// ---- what the second person is told before they approve ----

// A drill is a real switch. The two sentences a drill carries and a real
// declaration does not are the two that should make somebody stop: the
// interruption is real, and what is written at the recovery site has to be
// brought back by hand.
func TestADrillSaysPlainlyWhatApprovingItMeans(t *testing.T) {
	drill := DisasterDeclaration{
		GroupName: "Core banking", Drill: true,
		FenceRequired: []string{"node-01"},
		Loss:          ExpectedLoss{Known: true, Summary: "the recovery side last replayed a transaction written 4 seconds ago"},
	}
	lines := DeclarationConsequences(drill, 2)
	whole := strings.Join(lines, "\n")
	for _, want := range []string{
		"the interruption is real",
		"in front of whoever",
		"The service is interrupted",
		"node-01",
		"has to be brought back",
		"only at the recovery site",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("a drill's approver is never told %q:\n%s", want, whole)
		}
	}
	// And the two drill sentences bracket the rest: the first thing read is
	// that this is real, and the last is that the data has to come home.
	if !strings.Contains(lines[0], "This is a drill") {
		t.Errorf("the first thing an approver reads is %q", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], "brought back") {
		t.Errorf("the last thing an approver reads is %q", lines[len(lines)-1])
	}
}

// A real declaration says none of that, because none of it is true of one: the
// disaster interrupted the service, and nothing has to be brought back from
// anywhere.
func TestARealDeclarationIsNotToldItIsADrill(t *testing.T) {
	real := DisasterDeclaration{GroupName: "Core banking", FenceRequired: []string{"node-01"}}
	whole := strings.Join(DeclarationConsequences(real, 2), "\n")
	for _, never := range []string{"drill", "brought back", "recovery site"} {
		if strings.Contains(strings.ToLower(whole), never) {
			t.Errorf("a real declaration's approver is told %q:\n%s", never, whole)
		}
	}
	if !strings.Contains(whole, "The service is interrupted") {
		t.Errorf("a real declaration's approver is not told the service is interrupted:\n%s", whole)
	}
}

// Both languages, line for line. A reader in Korean is told the same things in
// the same order, or they are approving something else.
func TestTheConsequencesAreTheSameListInBothLanguages(t *testing.T) {
	for _, drill := range []bool{true, false} {
		declaration := DisasterDeclaration{
			GroupName: "Core banking", Drill: drill, FenceRequired: []string{"node-01", "node-02"},
			// The real sentence, as a live server built it, because a short
			// stand-in is short enough to slip through a check for English
			// prose and would have let this test keep passing.
			Loss: ExpectedLoss{Known: true, Summary: "the recovery side has replayed everything its primary " +
				"sent it, so nothing that was committed and sent is missing there. What the primary had " +
				"written and not yet sent is not readable from here"},
		}
		english := DeclarationConsequences(declaration, 3)
		korean := DeclarationConsequencesKorean(declaration, 3)
		if len(english) != len(korean) {
			t.Fatalf("drill=%v: %d sentences in English and %d in Korean", drill, len(english), len(korean))
		}
		for index, line := range korean {
			if strings.TrimSpace(line) == "" {
				t.Errorf("drill=%v: Korean sentence %d is empty, beside %q", drill, index, english[index])
			}
			// Same length and not empty was the whole of this test, and a
			// Korean sentence more than half English passed both: the loss
			// line put the English summary inside a Korean frame, so the one
			// clause that says what will actually be lost arrived in the
			// wrong language on the screen somebody approves a failover from.
			if latin := latinRun(line); latin != "" {
				t.Errorf("drill=%v: Korean sentence %d carries English: %q in %q", drill, index, latin, line)
			}
		}
	}
}

// latinRun is the longest run of Latin letters and spaces in a line, where it
// is long enough to be a sentence rather than a host name or a product name.
func latinRun(line string) string {
	longest, current := "", ""
	for _, r := range line + "\n" {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ' ' || r == ',' {
			current += string(r)
			continue
		}
		if len(strings.TrimSpace(current)) > len(strings.TrimSpace(longest)) {
			longest = current
		}
		current = ""
	}
	// A node name, "KloudView", "PostgreSQL" and the like are shorter than
	// this; a clause of English prose is not.
	if len(strings.TrimSpace(longest)) < 25 {
		return ""
	}
	return strings.TrimSpace(longest)
}

// A spent declaration refuses a start in words that say what to do. Every other
// refusal on this path does; this one answered "this declaration is spent" from
// the default arm, because until a finished run began spending its declaration
// nobody could ever read it.
func TestASpentDeclarationSaysWhatToDoInsteadOfNamingItsStatus(t *testing.T) {
	spent := DisasterDeclaration{Status: DeclarationSpent, RunID: "run-7"}
	refusal := spent.MayStart(time.Now().UTC())
	if refusal == "" {
		t.Fatal("a spent declaration started a run")
	}
	for _, want := range []string{"run-7", "has finished", "fresh declaration", "two people", EventComeHome} {
		if !strings.Contains(refusal, want) {
			t.Errorf("the refusal does not carry %q: %q", want, refusal)
		}
	}
	if refusal == "this declaration is "+DeclarationSpent {
		t.Error("the refusal is the bare status from the default arm")
	}
}
