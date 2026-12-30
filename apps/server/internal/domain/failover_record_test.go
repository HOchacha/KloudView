package domain

import (
	"strings"
	"testing"
	"time"
)

// The record. What an examiner reads a year later, and what a bank's own audit
// reads the next morning. These hold it to the clause that defines the
// measurement -- 행정안전부고시 제18조제4항, declaration to confirmed normal --
// and to the harder rule beside it: a record never reads as complete.

func recordRun(declaredAt time.Time) (RunbookRun, DisasterDeclaration) {
	declaration := declarationAt(declaredAt)
	approved := declaredAt.Add(4 * time.Minute)
	declaration.Status, declaration.ApprovedBy, declaration.ApprovedAt = DeclarationApproved, "bob", &approved
	declaration.ApprovalWhy = "I can see the same thing from the switch"
	declaration.Loss = ExpectedLoss{Known: true, RPOMinutes: planMinutes(5), WorstBehindSeconds: planMinutes(12),
		Summary: "about 12 seconds behind", Unknowns: []string{"what the old primary had and never sent"}}

	started := declaredAt.Add(5 * time.Minute)
	behind := 18
	at := func(offset time.Duration) *time.Time { moment := started.Add(offset); return &moment }
	run := RunbookRun{
		ID: "run-1", GroupID: "group-ledger", DeclarationID: declaration.ID, Drill: false,
		Status: RunSucceeded, CreatedAt: started, FenceRequired: []string{oldPrimary},
		TargetIDs: []string{oldPrimary, newPrimary},
		Procedure: []RunbookStep{
			{Name: "Approve this failover", Kind: RunStepApproval},
			{Name: "Hold ledger-db.service down on r1n10", TargetID: oldPrimary, Operation: "service.fence"},
			{Name: "Read how far behind the copy is", Kind: RunStepServer, Operation: ServerStepStandbyPosition},
			{Name: "Promote ledger on r2n10", TargetID: newPrimary, Operation: "postgres.promote"},
			{Name: "Prove the service answers from outside", Kind: RunStepServer, Operation: ServerStepServiceProve},
		},
		Steps: []RunbookRunStep{
			{Index: 0, Name: "Approve this failover", Kind: RunStepApproval, Status: RunStepSucceeded,
				StartedAt: at(0), FinishedAt: at(30 * time.Second)},
			{Index: 1, Name: "Hold ledger-db.service down on r1n10", Kind: RunStepAction, Operation: "service.fence",
				Status: RunStepSucceeded, StartedAt: at(30 * time.Second), FinishedAt: at(50 * time.Second),
				Evidence: "inactive; held; no processes; ports closed"},
			{Index: 2, Name: "Read how far behind the copy is", Kind: RunStepServer, Operation: ServerStepStandbyPosition,
				Status: RunStepSucceeded, StartedAt: at(50 * time.Second), FinishedAt: at(time.Minute),
				BehindSeconds: &behind, Evidence: "18 seconds behind"},
			{Index: 3, Name: "Promote ledger on r2n10", Kind: RunStepAction, Operation: "postgres.promote",
				Status: RunStepSucceeded, StartedAt: at(time.Minute), FinishedAt: at(90 * time.Second)},
			{Index: 4, Name: "Prove the service answers from outside", Kind: RunStepServer, Operation: ServerStepServiceProve,
				Status: RunStepSucceeded, StartedAt: at(90 * time.Second), FinishedAt: at(2 * time.Minute)},
		},
	}
	return run, declaration
}

func recordOf(run RunbookRun, declaration *DisasterDeclaration) FailoverRecord {
	return BuildFailoverRecord(RecordInput{
		Run: run, Declaration: declaration,
		Group: ProtectionGroup{ID: "group-ledger", Name: "Ledger", RTOMinutes: planMinutes(30), RPOMinutes: planMinutes(5)},
		Kind:  PlanFailover, NodeNames: map[string]string{oldPrimary: "r1n10", newPrimary: "r2n10"},
		Now: planTime().Add(time.Hour),
	})
}

func TestTheRecoveryTimeIsMeasuredFromTheDeclarationToTheServiceBeingProven(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	if record.Timing.Seconds == nil {
		t.Fatalf("no figure: %s", record.Timing.Words)
	}
	// Declared at 0, the run started at 5 minutes, the service was proven two
	// minutes into the run: seven minutes from the declaration.
	if *record.Timing.Seconds != 7*60 {
		t.Fatalf("the recovery time reads %d seconds, and the clause measures declaration to confirmed normal",
			*record.Timing.Seconds)
	}
	if record.Timing.WithinRTO == nil || !*record.Timing.WithinRTO {
		t.Fatalf("seven minutes against a thirty minute objective: %+v", record.Timing)
	}
	if !strings.Contains(record.Timing.Words, FailoverRecordArticle) {
		t.Fatalf("the figure does not cite the clause it is measured by: %s", record.Timing.Words)
	}
	if record.Article != FailoverRecordArticle || !strings.Contains(record.ArticleText, "재해 선포한 시점부터") {
		t.Fatalf("the record does not carry the clause: %q / %q", record.Article, record.ArticleText)
	}
	// Quoted, not paraphrased, and not clipped. The whole weight of the
	// measurement is that this is what the article says, so the record carries
	// the article's own words -- including the parenthesis, which a reader
	// checking the record against the 고시 will be looking for.
	const clause = "재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 " +
		"재해복구시스템을 가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다."
	if record.ArticleText != clause {
		t.Fatalf("the clause is not quoted as it is written:\n got %q\nwant %q", record.ArticleText, clause)
	}
	if record.ArticleEnglish == "" {
		t.Fatal("the clause has to mean the same thing to a reader who does not read Korean")
	}
}

func TestTheRecoveryTimeDoesNotStartAtThePromote(t *testing.T) {
	// The mistake this clause exists to prevent: measuring from the moment the
	// engine started working, which hides every minute a recovery spent
	// waiting for the second person.
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	fromStart := int(record.Timing.ProvenAt.Sub(*record.Timing.StartedAt).Seconds())
	if *record.Timing.Seconds == fromStart {
		t.Fatalf("the recovery time was measured from the run and not the declaration: %d", fromStart)
	}
	if record.Timing.ApprovedAt == nil {
		t.Fatal("the record does not say when the second person approved, which is the gap the clause includes")
	}
}

func TestAServiceNeverProvenHasNoRecoveryTime(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	run.Steps[4].Status, run.Steps[4].FinishedAt = RunStepUnknown, nil
	run.Steps[4].Error = "the check timed out"
	run.Status = RunNeedsPerson
	record := recordOf(run, &declaration)
	if record.Timing.Seconds != nil {
		t.Fatalf("a recovery time was reported with no confirmed normal: %d", *record.Timing.Seconds)
	}
	if !strings.Contains(record.Timing.Words, "confirmed normal") {
		t.Fatalf("the record does not say which end is missing: %s", record.Timing.Words)
	}
	found := false
	for _, unknown := range record.Unknowns {
		if strings.Contains(unknown, "timed out") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a step that never said what happened is not in what cannot be known: %v", record.Unknowns)
	}
}

func TestAHeldFenceIsProvenAndAnAttestedOneNeverIs(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	if record.Proven != 1 || record.Attested != 0 {
		t.Fatalf("a held service is a measured hold: proven=%d attested=%d", record.Proven, record.Attested)
	}
	if len(record.Unsettled) != 0 {
		t.Fatalf("every server was settled and the record says %v", record.Unsettled)
	}

	// Now the same run where two people's word settled it instead.
	run.Procedure[1] = RunbookStep{Name: "Two people say r1n10 is off", TargetID: oldPrimary,
		Kind: RunStepServer, Operation: ServerStepFenceAttested}
	run.Steps[1].Name, run.Steps[1].Kind = "Two people say r1n10 is off", RunStepServer
	run.Steps[1].Operation = ServerStepFenceAttested
	attested := recordOf(run, &declaration)
	if attested.Attested != 1 || attested.Proven != 0 {
		t.Fatalf("two people's word is attested and never proven: proven=%d attested=%d", attested.Proven, attested.Attested)
	}
	if !strings.Contains(attested.Fences[0].Words, "never proven") {
		t.Fatalf("the record does not say what attested means: %s", attested.Fences[0].Words)
	}
	named := false
	for _, unknown := range attested.Unknowns {
		if strings.Contains(unknown, "attested rather than proven") {
			named = true
		}
	}
	if !named {
		t.Fatalf("an attested fence is not in what cannot be known: %v", attested.Unknowns)
	}
}

func TestAServerNothingSettledIsTheFirstThingOnThePage(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	run.Steps[1].Status = RunStepUnknown
	record := recordOf(run, &declaration)
	if len(record.Unsettled) != 1 || record.Unsettled[0] != oldPrimary {
		t.Fatalf("the record does not name the server nothing settled: %v", record.Unsettled)
	}
	if !strings.Contains(record.Fences[0].Words, "could have been writing") {
		t.Fatalf("the record does not say what that means: %s", record.Fences[0].Words)
	}
	if !strings.Contains(record.Unknowns[0], "only one server could write") {
		t.Fatalf("the first thing that cannot be known is not the one that matters: %v", record.Unknowns)
	}
}

func TestTheLossReportedIsTheOneReadAtThePromote(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	// The declaration said 12 seconds; the position check read 18 just before
	// the promote. The record reports the second, because it is the figure
	// taken at the moment it mattered.
	if record.MeasuredLoss == nil || *record.MeasuredLoss != 18 {
		t.Fatalf("the measured loss reads %v and the position check read 18", record.MeasuredLoss)
	}
	if record.Loss.WorstBehindSeconds == nil || *record.Loss.WorstBehindSeconds != 12 {
		t.Fatalf("what the approver was shown is not on the record: %v", record.Loss.WorstBehindSeconds)
	}
	if record.WithinRPO == nil || !*record.WithinRPO {
		t.Fatalf("18 seconds against a five minute recovery point: %+v", record.WithinRPO)
	}
}

func TestAPositionCheckThatPlacedNoFigureIsNotNought(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	run.Steps[2].BehindSeconds = nil
	run.Steps[2].Evidence = "the standby is not connected to its primary"
	record := recordOf(run, &declaration)
	if record.MeasuredLoss != nil {
		t.Fatalf("a figure was reported where none was read: %d", *record.MeasuredLoss)
	}
	if record.WithinRPO != nil {
		t.Fatal("a recovery point nobody could place was reported as inside the objective")
	}
	if !strings.Contains(record.MeasuredLossWords, "not connected") {
		t.Fatalf("the record does not say why: %s", record.MeasuredLossWords)
	}
}

func TestARealFailoverIsNotReportedAsTheYearsDrill(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	profile, known := Profile(ProfileFinance, 1)
	if !known {
		t.Fatal("the finance profile is not in this build")
	}
	record := BuildFailoverRecord(RecordInput{
		Run: run, Declaration: &declaration,
		Group: ProtectionGroup{ID: "group-ledger", Name: "Ledger", RTOMinutes: planMinutes(30)},
		Kind:  PlanFailover, Profile: profile, ProfileKnown: known,
		Now: planTime().Add(time.Hour),
	})
	if len(record.Obligations) == 0 {
		t.Fatal("the finance profile has yearly obligations and none are cited")
	}
	for _, obligation := range record.Obligations {
		if obligation.Counts {
			t.Fatalf("a real disaster was reported as the year's exercise: %s (%s)", obligation.Code, obligation.Article)
		}
		if !strings.Contains(obligation.Reason, "chosen") {
			t.Fatalf("the record does not say why it does not count: %s", obligation.Reason)
		}
		if obligation.Article == "" || obligation.Document == "" {
			t.Fatalf("an obligation with no clause behind it: %+v", obligation)
		}
	}

	// A finished drill does count.
	run.Drill = true
	drill := BuildFailoverRecord(RecordInput{
		Run: run, Declaration: &declaration,
		Group: ProtectionGroup{ID: "group-ledger", Name: "Ledger", RTOMinutes: planMinutes(30)},
		Kind:  PlanFailover, Profile: profile, ProfileKnown: known, Now: planTime().Add(time.Hour),
	})
	counted := false
	for _, obligation := range drill.Obligations {
		counted = counted || obligation.Counts
	}
	if !counted {
		t.Fatalf("a drill that was declared, approved, carried out and proven counts towards nothing: %+v", drill.Obligations)
	}
	if drill.DrillWords != "DRILL" || record.DrillWords != "REAL" {
		t.Fatalf("a drill reads %q and the real thing reads %q", drill.DrillWords, record.DrillWords)
	}
}

func TestADrillThatDidNotFinishCountsTowardsNothing(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	run.Drill, run.Status = true, RunNeedsPerson
	profile, known := Profile(ProfileFinance, 1)
	record := BuildFailoverRecord(RecordInput{
		Run: run, Declaration: &declaration, Group: ProtectionGroup{ID: "group-ledger", Name: "Ledger"},
		Kind: PlanFailover, Profile: profile, ProfileKnown: known, Now: planTime(),
	})
	for _, obligation := range record.Obligations {
		if obligation.Counts {
			t.Fatalf("a drill that stopped half way was reported as meeting %s", obligation.Article)
		}
	}
}

func TestARecordNeverReadsAsComplete(t *testing.T) {
	// Every record carries something it cannot say. A page that could read as
	// complete is a page somebody signs without looking.
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	if len(record.Unknowns) == 0 {
		t.Fatal("a record with nothing unknown has not been looked at closely enough")
	}
	last := strings.Join(record.Unknowns, " ")
	if !strings.Contains(last, "never sent") {
		t.Fatalf("the record does not say that what the old primary never sent is in no figure here: %v", record.Unknowns)
	}
}

func TestARecoveryWithOneNameOnItSaysSo(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	declaration.ApprovedBy = declaration.DeclaredBy
	record := recordOf(run, &declaration)
	if record.TwoPeople {
		t.Fatal("one account did both and the record says two people")
	}
	named := false
	for _, unknown := range record.Unknowns {
		if strings.Contains(unknown, "two different people") {
			named = true
		}
	}
	if !named {
		t.Fatalf("the record does not raise it: %v", record.Unknowns)
	}
}

func TestARunWithNoDeclarationBehindItCannotBeMeasured(t *testing.T) {
	declaredAt := planTime()
	run, _ := recordRun(declaredAt)
	run.DeclarationID = ""
	record := recordOf(run, nil)
	if record.Timing.Seconds != nil {
		t.Fatalf("a recovery time was measured with nothing to measure from: %d", *record.Timing.Seconds)
	}
	if !strings.Contains(record.Timing.Words, "nothing here declared one") {
		t.Fatalf("the record does not say why: %s", record.Timing.Words)
	}
	if record.TwoPeople {
		t.Fatal("a run with no declaration shows two people")
	}
}

func TestEveryStepSaysHowLongItTook(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	record := recordOf(run, &declaration)
	if len(record.Steps) != len(run.Steps) {
		t.Fatalf("%d steps recorded for %d", len(record.Steps), len(run.Steps))
	}
	for _, step := range record.Steps {
		if step.Seconds == nil {
			t.Fatalf("step %d (%s) does not say how long it took, and that is where the recovery time went",
				step.Index, step.Name)
		}
	}
	if !record.Steps[0].Person {
		t.Fatal("an approval is a step a person answered, and the minutes spent on it are what an examiner asks about")
	}
}

// recordInputWithProfile is recordOf's input with a criteria profile attached,
// which is what decides whether the group has a regulated ceiling at all.
func recordInputWithProfile(run RunbookRun, declaration *DisasterDeclaration, profileID, tier string) RecordInput {
	profile, ok := LatestProfile(profileID)
	if !ok {
		panic("no profile " + profileID)
	}
	return RecordInput{
		Run: run, Declaration: declaration,
		Group: ProtectionGroup{ID: "group-ledger", Name: "Ledger", ProfileID: profileID, Tier: tier,
			RTOMinutes: planMinutes(30), RPOMinutes: planMinutes(5)},
		Kind: PlanFailover, NodeNames: map[string]string{oldPrimary: "r1n10", newPrimary: "r2n10"},
		Profile: profile, ProfileKnown: true,
		Now: planTime().Add(time.Hour),
	}
}

func recordWithProfile(run RunbookRun, declaration *DisasterDeclaration, profileID, tier string) FailoverRecord {
	return BuildFailoverRecord(recordInputWithProfile(run, declaration, profileID, tier))
}

// The 고시 that defines how the time is measured does not bind a bank, and the
// record says so rather than quoting a public-sector clause at a financial
// institution as though it governed it.
func TestAFinanceGroupIsToldTheMeasurementClauseIsBorrowed(t *testing.T) {
	run, declaration := recordRun(planTime())
	record := recordWithProfile(run, &declaration, "finance", financeCoreTier())
	if !strings.Contains(record.ArticleNote, "중앙행정기관등") {
		t.Fatalf("the note does not say who that 고시 binds: %s", record.ArticleNote)
	}
	for _, want := range []string{"not as the rule that binds", "전자금융감독규정"} {
		if !strings.Contains(record.ArticleNote, want) {
			t.Fatalf("the note does not say %q: %s", want, record.ArticleNote)
		}
	}
	if record.Article != FailoverRecordArticle {
		t.Fatalf("the clause is still quoted, because it is the only definition: %q", record.Article)
	}
}

func TestAPublicSectorGroupIsToldThatClauseGovernsIt(t *testing.T) {
	run, declaration := recordRun(planTime())
	record := recordWithProfile(run, &declaration, "general", generalTier())
	if strings.Contains(record.ArticleNote, "quoted here as the definition") {
		t.Fatalf("a group the 고시 does bind was told the clause was borrowed: %s", record.ArticleNote)
	}
	if !strings.Contains(record.ArticleNote, "governs this group") {
		t.Fatalf("the note does not say the clause governs it: %s", record.ArticleNote)
	}
}

// A core business function at a bank has three hours, and that is a rule, not
// an objective somebody typed. A record that reported an operator's own looser
// figure as met, with nothing beside it, would help somebody fail an exam.
func TestAnObjectiveLooserThanTheRegulationIsReportedAsSuch(t *testing.T) {
	run, declaration := recordRun(planTime())
	input := recordInputWithProfile(run, &declaration, "finance", financeCoreTier())
	fiveHours := 300
	input.Group.RTOMinutes = &fiveHours
	record := BuildFailoverRecord(input)
	if record.Ceiling == nil {
		t.Fatal("a core business function at a bank has a ceiling and the record did not find it")
	}
	if record.Ceiling.Minutes != 180 {
		t.Fatalf("the ceiling is 3시간 이내, got %d minutes", record.Ceiling.Minutes)
	}
	if record.Ceiling.ObjectiveAllowed == nil || *record.Ceiling.ObjectiveAllowed {
		t.Fatalf("an objective of 300 minutes was reported as allowed under a 180 minute rule: %+v", record.Ceiling)
	}
	if !strings.Contains(record.Ceiling.Words, "longer than") {
		t.Fatalf("the record does not say the group's own objective breaks the rule: %s", record.Ceiling.Words)
	}
	if record.Ceiling.Met == nil || !*record.Ceiling.Met {
		t.Fatalf("the measured time was inside three hours and was not reported so: %+v", record.Ceiling)
	}
}

func TestARecoveryPastTheRegulationsCeilingSaysSo(t *testing.T) {
	declaredAt := planTime()
	run, declaration := recordRun(declaredAt)
	for index := range run.Steps {
		if run.Steps[index].Operation == ServerStepServiceProve {
			late := declaredAt.Add(4 * time.Hour)
			run.Steps[index].FinishedAt = &late
		}
	}
	record := recordWithProfile(run, &declaration, "finance", financeCoreTier())
	if record.Ceiling == nil || record.Ceiling.Met == nil || *record.Ceiling.Met {
		t.Fatalf("four hours was reported as inside three: %+v", record.Ceiling)
	}
	if !strings.Contains(record.Ceiling.Words, "OUTSIDE") {
		t.Fatalf("the record does not say it broke the rule: %s", record.Ceiling.Words)
	}
}

func TestAGroupWhoseProfileIsNotKnownHasNoCeilingInvented(t *testing.T) {
	run, declaration := recordRun(planTime())
	record := recordOf(run, &declaration)
	if record.Ceiling != nil {
		t.Fatalf("a ceiling was invented for a group with no profile: %+v", record.Ceiling)
	}
	if !strings.Contains(record.ArticleNote, "not known here") {
		t.Fatalf("the note does not say which document governs it is unknown: %s", record.ArticleNote)
	}
}

// financeCoreTier and generalTier find a tier by what it is rather than by a
// name typed here, so a renamed tier fails loudly instead of quietly skipping.
func financeCoreTier() string {
	profile, _ := LatestProfile("finance")
	for _, tier := range profile.Tiers {
		if tier.RTO.MaxMinutes != nil && *tier.RTO.MaxMinutes == 180 {
			return tier.Name
		}
	}
	panic("the finance profile has no three-hour tier any more")
}

func generalTier() string {
	profile, _ := LatestProfile("general")
	for _, tier := range profile.Tiers {
		if tier.RTO.MaxMinutes != nil {
			return tier.Name
		}
	}
	panic("the general profile has no tier with a ceiling any more")
}

// A step that failed, handed the run to a person and succeeded when they sent
// it again is the one event an examiner asks about first, and the record
// dropped it: it read [succeeded] with one duration and said nothing else.
// Found by running a real failover whose address move was refused because the
// old host still answered for the address.
func TestAStepAPersonHadToSendAgainIsOnTheRecord(t *testing.T) {
	run, declaration := recordRun(planTime())
	run.Steps[3].Attempts, run.Steps[3].Reruns = 2, 1
	record := recordOf(run, &declaration)
	step := record.Steps[3]
	if step.Attempts != 2 || step.Reruns != 1 {
		t.Fatalf("the record says the promote was sent %d times, %d of them again: %+v", step.Attempts, step.Reruns, step)
	}
	if !step.Person {
		t.Error("a step somebody had to look at the host for does not count as one a person answered")
	}
	// And a step that took the first time carries neither, so a reader is never
	// told about a handover that did not happen.
	if first := record.Steps[1]; first.Reruns != 0 {
		t.Errorf("a step that took the first time reports %d reruns", first.Reruns)
	}
}

// A person's own words about a step they answered are in the record. The
// record is what an examiner reads, and the thing they ask about first is why
// a step was overridden -- which until now was kept only on the timeline,
// behind a route of its own, with a canned sentence in its place.
func TestWhatAPersonWroteAboutAStepIsOnTheRecord(t *testing.T) {
	run, declaration := recordRun(planTime())
	run.Steps[3].Status = RunStepUnknown
	run.Steps[3].Decision = "a person decided this execution should carry on past this step: sue"
	run.Steps[3].Observation = "this host's agent is gone, so nothing on it can hold the unit down and this step " +
		"can never settle. I am letting the procedure carry on to the power fence"
	run.Steps[3].ObservedBy = "sue"
	record := recordOf(run, &declaration)
	step := record.Steps[3]
	if step.Observation != run.Steps[3].Observation || step.ObservedBy != "sue" {
		t.Fatalf("the record does not carry what sue wrote: %q by %q", step.Observation, step.ObservedBy)
	}
	if !step.Person {
		t.Error("a step a person answered does not count as one")
	}
	// And a step nobody answered carries nothing, so a reader is never shown a
	// quotation from a conversation that did not happen.
	if first := record.Steps[1]; first.Observation != "" || first.ObservedBy != "" {
		t.Errorf("a step nobody answered quotes somebody: %q by %q", first.Observation, first.ObservedBy)
	}
}

// The wait for a person is beside the step's own duration, never inside it.
func TestTheWaitForAPersonIsItsOwnFigureOnTheRecord(t *testing.T) {
	run, declaration := recordRun(planTime())
	started := planTime()
	finished := started.Add(124 * time.Second)
	answered := finished.Add(9 * time.Minute)
	run.Steps[3].Status = RunStepUnknown
	run.Steps[3].StartedAt, run.Steps[3].FinishedAt, run.Steps[3].AnsweredAt = &started, &finished, &answered
	step := recordOf(run, &declaration).Steps[3]
	if step.Seconds == nil || *step.Seconds != 124 {
		t.Fatalf("the step's own duration reads %v, want 124: the wait is not part of it", step.Seconds)
	}
	if step.WaitedSeconds == nil || *step.WaitedSeconds != 540 {
		t.Fatalf("the wait for a person reads %v, want 540", step.WaitedSeconds)
	}
	if step.AnsweredAt == nil || !step.AnsweredAt.Equal(answered) {
		t.Errorf("the record does not say when it was answered: %v", step.AnsweredAt)
	}
	// A step nobody answered carries no wait, so a reader is never shown a
	// person who was not there.
	if first := recordOf(run, &declaration).Steps[1]; first.WaitedSeconds != nil || first.AnsweredAt != nil {
		t.Errorf("a step nobody answered reports a wait: %v at %v", first.WaitedSeconds, first.AnsweredAt)
	}
}

// The engine writes its own outcome into every finished step's Decision --
// "the node reported it done", a failure policy, "the branch went another way".
// Reading that as a person's mark made almost every step in every record a step
// a person had to answer, which is the opposite of the figure the flag exists
// to give.
func TestAnOutcomeTheEngineWroteIsNotAStepAPersonAnswered(t *testing.T) {
	run, declaration := recordRun(planTime())
	for index := range run.Steps {
		run.Steps[index].Status = RunStepSucceeded
		run.Steps[index].Decision = "the node reported it done"
		run.Steps[index].Observation, run.Steps[index].ObservedBy = "", ""
		run.Steps[index].Reruns = 0
	}
	record := recordOf(run, &declaration)
	for _, step := range record.Steps {
		if step.Kind == RunStepApproval {
			// An approval is a person by its own nature, whatever it says.
			continue
		}
		if step.Person {
			t.Errorf("step %d counts as a step a person answered on the strength of %q",
				step.Index+1, step.Decision)
		}
	}
	// And the person's mark still counts where there is one.
	run.Steps[3].ObservedBy = "sue"
	if !recordOf(run, &declaration).Steps[3].Person {
		t.Error("a step sue answered does not count as one")
	}
}

// A moment whose step ended unknown is not a moment that never happened.
//
// The timing block is the part of this record a reader checks first, and
// "(never)" against the promote is a claim. Where the step that would have set
// it ended unknown, the only true answer is that nobody can say -- and this is
// exactly the case where the field matters most, because a promote that was
// dispatched and may have taken effect is the second-writer case, and a reader
// who concludes no promote happened stops looking.
func TestAMomentWhoseStepEndedUnknownIsNotAMomentThatNeverHappened(t *testing.T) {
	at := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	run := RunbookRun{
		Status: RunFailed,
		Procedure: []RunbookStep{
			{Name: "Promote", Operation: "postgres.promote"},
			{Name: "Prove", Operation: ServerStepServiceProve},
		},
		Steps: []RunbookRunStep{
			{Index: 0, Operation: "postgres.promote", Status: RunStepUnknown,
				Error: "the record of this step is gone and whether it ran cannot be established"},
			{Index: 1, Operation: ServerStepServiceProve, Status: RunStepPending},
		},
	}
	timing := recordTiming(FailoverTiming{DeclaredAt: &at}, run)

	if timing.PromotedAt != nil {
		t.Fatalf("an unknown promote was given a moment: %s", timing.PromotedAt)
	}
	if !timing.Unplaceable(TimingPromoted) {
		t.Error("the promote ended unknown and the record does not mark the moment unplaceable, " +
			"so it renders as (never) -- a claim that it did not happen, which nobody can make")
	}
	// The prove never ran at all, so its absence is an absence and not a gap
	// in the evidence. The two must not read the same.
	if timing.Unplaceable(TimingProven) {
		t.Error("a step that was never dispatched was marked unplaceable, which would say the evidence " +
			"is missing when what is true is that it never happened")
	}
}

// And the sentence that explains why there is no recovery figure must not claim
// the service was never confirmed when the step that would have confirmed it
// ended unknown. This is the same fault as the field above, in the prose.
func TestNoRecoveryFigureSaysWhetherTheEndIsMissingOrUnknown(t *testing.T) {
	at := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	run := RunbookRun{
		Status:    RunFailed,
		Procedure: []RunbookStep{{Name: "Prove", Operation: ServerStepServiceProve}},
		Steps: []RunbookRunStep{{Index: 0, Operation: ServerStepServiceProve, Status: RunStepUnknown,
			Error: "the procedure stopped waiting for this step; whether it ran is unknown"}},
	}
	timing := recordTiming(FailoverTiming{DeclaredAt: &at}, run)

	if timing.Seconds != nil {
		t.Fatal("a recovery time was measured to an end nobody established")
	}
	if strings.Contains(timing.Words, "has not happened") ||
		strings.Contains(timing.Words, "never confirmed") {
		t.Errorf("the words claim the service was not confirmed when the step that would have confirmed "+
			"it ended unknown: %q", timing.Words)
	}
	if !strings.Contains(timing.Words, "cannot") {
		t.Errorf("the words do not say the end cannot be established: %q", timing.Words)
	}
}

// A controller was measured to ignore a cut and report the power off, and the
// record said the power was cut, read back off, and measured. The server had
// acknowledged 352 more writes.
func TestAPowerFenceIsRecordedAsTheControllersReport(t *testing.T) {
	run, declaration := recordRun(planTime())
	run.Procedure[1].Kind, run.Procedure[1].Operation = RunStepServer, ServerStepPowerFence
	run.Steps[1].Kind, run.Steps[1].Operation = RunStepServer, ServerStepPowerFence
	record := recordOf(run, &declaration)
	if record.Proven != 1 || record.ReportedOff() != 1 {
		t.Fatalf("what the fence allows changed: %d proven, %d reported", record.Proven, record.ReportedOff())
	}
	words := record.Fences[0].Words
	if !strings.Contains(words, "reported it off twice") || !strings.Contains(words, NothingReadTheServer) {
		t.Fatalf("the record claims more than the controller's report: %s", words)
	}
	if strings.Contains(words, "measured") {
		t.Fatalf("nothing measured the server: %s", words)
	}
	if unknowns := strings.Join(record.Unknowns, "\n"); !strings.Contains(unknowns, "really off") {
		t.Fatalf("what the record cannot say leaves it out: %s", unknowns)
	}
	// A hold the host itself proved is not a controller's report.
	run, declaration = recordRun(planTime())
	if held := recordOf(run, &declaration); held.ReportedOff() != 0 {
		t.Fatalf("a hold proven on the host reads as a controller's report: %+v", held.Fences)
	}
}

// No service check on the side a run came up on means no step asks, and that is
// neither a service that did not answer nor an answer nobody heard.
func TestARunThatNeverAskedTheServiceSaysNobodyAsked(t *testing.T) {
	run, declaration := recordRun(planTime())
	if recordOf(run, &declaration).Timing.ProofNotAsked {
		t.Fatal("a run that asked the service reads as one that did not")
	}
	run.Procedure, run.Steps = run.Procedure[:4], run.Steps[:4]
	record := recordOf(run, &declaration)
	if !record.Timing.ProofNotAsked || !strings.Contains(record.Timing.Words, "no service check was written") {
		t.Fatalf("the record does not say why there is no moment: %+v", record.Timing)
	}
}

// A way home is never the year's switch, and that is the reason it gives
// whatever else it did or did not prove.
func TestAWayHomeIsNotCountedAndSaysThatIsWhy(t *testing.T) {
	for what, change := range map[string]func(*RunbookRun){
		"it proved the service": func(*RunbookRun) {},
		"nobody asked":          func(run *RunbookRun) { run.Procedure, run.Steps = run.Procedure[:4], run.Steps[:4] },
	} {
		run, declaration := recordRun(planTime())
		run.Drill = true
		change(&run)
		input := recordInputWithProfile(run, &declaration, ProfileFinance, financeCoreTier())
		input.Kind = PlanFailback
		record := BuildFailoverRecord(input)
		if len(record.Obligations) == 0 {
			t.Fatal("the profile names no yearly drill")
		}
		for _, obligation := range record.Obligations {
			if obligation.Counts || obligation.ReasonCode != ObligationWayHome {
				t.Errorf("%s: %s counts=%v because %s", what, obligation.Code, obligation.Counts, obligation.ReasonCode)
			}
		}
	}
}
