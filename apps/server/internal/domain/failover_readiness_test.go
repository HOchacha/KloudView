package domain

import (
	"strings"
	"testing"
	"time"
)

// Whether this group can be switched over, and whether it ever has been.
//
// Both used to be one line saying nobody had asked. These tests hold the two
// questions to the evidence they are answered from, and the first thing each
// of them checks is the direction of the answer: a question this engine cannot
// ask is unknown, never a pass.

// standingFailoverDrill is a switch that stands as a proof of everything: it
// finished, it got to the end, nothing was left unsettled, the service was
// confirmed afterwards, a position was read off the standby before the
// promote, the power was read back off, and it came home.
func standingFailoverDrill(declaredAt time.Time) FailoverDrillRecord {
	proven := declaredAt.Add(20 * time.Minute)
	home := declaredAt.Add(72 * time.Hour)
	behind := 4
	return FailoverDrillRecord{
		RunID: "run-switch", GroupID: "group-1", Drill: true, Kind: PlanFailover,
		DeclaredAt: declaredAt, ProvenAt: &proven,
		Status: RunSucceeded, Finished: true, Succeeded: true,
		DeclaredBy: "alice", ApprovedBy: "bob",
		ServiceProven: true, Proven: 1, Attested: 0, Unsettled: []string{},
		MeasuredLossSeconds: &behind,
		WayBack: &FailoverWayBack{RunID: "run-home", Kind: PlanFailback,
			Succeeded: true, FinishedAt: &home},
	}
}

// failoverReadinessOf judges the healthy fixture with one switchover history.
func failoverReadinessOf(records ...FailoverDrillRecord) GroupReadiness {
	in := healthyReadiness()
	in.FailoverDrills = records
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	return EvaluateReadiness(in)
}

// codesOf is every finding code in an answer, once each.
func codesOf(result GroupReadiness) map[string]ReadinessFinding {
	found := map[string]ReadinessFinding{}
	for _, finding := range readinessFindings(result) {
		found[finding.Code] = finding
	}
	return found
}

// ---------------------------------------------------------------------------
// Whether a switchover could run at all
// ---------------------------------------------------------------------------

// A reading nobody has taken is unknown. The readiness job takes the
// switchover reading on a slower round than the rest, so a group added since
// the last one has none -- and a group with no reading that read as a pass
// would be the worst version of this whole page.
func TestAGroupWithNoSwitchoverReadingIsUnknownAndNotReady(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = nil
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-path.not-read"]
	if !raised {
		t.Fatal("a group whose switchover plan nobody has read says nothing about it")
	}
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a reading nobody took is %s, want unknown", finding.Verdict)
	}
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		judged, _ := result.Event(event)
		item, ok := itemOf(judged, ItemFailoverPath)
		if !ok {
			t.Fatalf("%s is not judged on the switchover path at all", event)
		}
		if item.Verdict == ReadinessReady {
			t.Fatalf("%s reads ready on a switchover nobody has read", event)
		}
	}
}

// The blocking gaps the plan generator found are the answer, in its own words.
// Nothing here works out what a failover needs: a second implementation of
// that question would be a second answer to it, and a group would read ready
// here and refuse to start there.
func TestAGroupWhosePlanCannotRunMissesItsTarget(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: false, Gaps: []FailoverGap{
		{Code: GapNoRecoverySite, Severity: GapBlocking, Subject: "Core banking",
			Problem: "this group names no recovery site"},
		{Code: GapTrafficUnset, Severity: GapWarning, Subject: "Core banking",
			Problem: "nothing says how traffic reaches this group"},
	}}
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-path.cannot-run"]
	if !raised {
		t.Fatal("a group whose own plan cannot run reads as one that can")
	}
	if finding.Verdict != ReadinessMissesTarget {
		t.Fatalf("a switchover that cannot run is %s, want misses-target", finding.Verdict)
	}
	// The generator's own sentence, not a second one written here.
	if !strings.Contains(finding.Reason, "names no recovery site") {
		t.Fatalf("the finding does not carry the plan's own words: %s", finding.Reason)
	}
	// A blocking gap is the answer; the warnings are counted and not listed
	// beside it, because a reader told six things is told none of them.
	if _, alsoRaised := codesOf(result)["failover-path.gaps"]; alsoRaised {
		t.Fatal("a blocked plan also reported its warnings, so the blocking gap is one line among several")
	}
	if finding.Figures["warningGaps"] != 1 {
		t.Fatalf("the warnings were not counted: %v", finding.Figures)
	}
}

// A gap about a node carries that node's id in its evidence, which is the one
// field the scope filter reads. The first version of this wrote one finding
// for every gap at once, about the group, with every node's name in its prose
// and no node id anywhere -- so a reader who may not see a node read its name.
// The scope test caught it; this one keeps it caught in the engine, where the
// guarantee the filter rests on actually lives.
func TestAGapAboutANodeCarriesThatNodesIDInItsEvidence(t *testing.T) {
	in := healthyReadiness()
	var nodeID string
	var nodeName string
	for id, node := range in.Nodes {
		nodeID, nodeName = id, node.Name
		break
	}
	if nodeID == "" {
		t.Fatal("the healthy fixture names no node")
	}
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Gaps: []FailoverGap{
		{Code: GapControllerUnproven, Severity: GapBlocking, Subject: nodeID,
			Problem: nodeName + " has no management controller recorded"},
	}}
	finding, raised := codesOf(EvaluateReadiness(in))["failover-path.cannot-run"]
	if !raised {
		t.Fatal("a blocking gap about a node said nothing")
	}
	if finding.Subject != nodeName {
		t.Fatalf("the finding is about %q, want the node's own name %q", finding.Subject, nodeName)
	}
	found := false
	for _, piece := range finding.Evidence {
		if piece.NodeID == nodeID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the finding names %s in its words and carries no node id, so the scope filter cannot hide it: %v",
			nodeName, finding.Evidence)
	}
}

// And the harder half of the same guarantee: a gap whose SUBJECT is not a node
// but whose sentence names one. The filter reads evidence and never prose, so
// the prose has to declare what it names.
func TestAGapWhoseWordsNameAnotherNodeCarriesThatNodeToo(t *testing.T) {
	in := healthyReadiness()
	var nodeID, nodeName string
	for id, node := range in.Nodes {
		nodeID, nodeName = id, node.Name
		break
	}
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Gaps: []FailoverGap{
		{Code: GapCannotFence, Severity: GapBlocking, Subject: in.Group.ID,
			Problem: "this plan would get round the rule against two writers on " + nodeName},
	}}
	finding, raised := codesOf(EvaluateReadiness(in))["failover-path.cannot-run"]
	if !raised {
		t.Fatal("a blocking gap about the group said nothing")
	}
	found := false
	for _, piece := range finding.Evidence {
		if piece.NodeID == nodeID {
			found = true
		}
	}
	if !found {
		t.Fatalf("a finding naming %s in its words carries no node id, so a reader outside that node's scope reads its name: %v",
			nodeName, finding.Evidence)
	}
}

// Two gaps about one node are one finding about that node, not one each: a
// finding is one fact about one thing, and the engine writes at most one per
// code and subject.
func TestGapsAboutOneNodeAreOneFinding(t *testing.T) {
	in := healthyReadiness()
	var nodeID string
	for id := range in.Nodes {
		nodeID = id
		break
	}
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Gaps: []FailoverGap{
		{Code: GapActuatorMissing, Severity: GapBlocking, Subject: nodeID, Problem: "no actuator"},
		{Code: GapControllerUnproven, Severity: GapBlocking, Subject: nodeID, Problem: "no controller"},
	}}
	result := EvaluateReadiness(in)
	count := 0
	for _, finding := range readinessFindings(result) {
		if finding.Code == "failover-path.cannot-run" && finding.Event == EventSiteDisaster {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("two gaps about one node made %d findings, want one", count)
	}
	finding := codesOf(result)["failover-path.cannot-run"]
	if finding.Figures["gaps"] != 2 {
		t.Fatalf("the finding counts %v gaps, want two", finding.Figures)
	}
	for _, want := range []string{"no actuator", "no controller"} {
		if !strings.Contains(finding.Reason, want) {
			t.Fatalf("the finding drops %q: %s", want, finding.Reason)
		}
	}
}

// Warnings alone are needs-work: the switchover would run, with somebody doing
// these by hand in the middle of it.
func TestAGroupWhosePlanHasWarningsNeedsWork(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{
		{Code: GapNoServiceCheck, Severity: GapWarning, Subject: "ledger-db.service",
			Problem: "nothing checks this service from outside its host"},
	}}
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-path.gaps"]
	if !raised {
		t.Fatal("a plan with something open reads as one with nothing open")
	}
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("an open gap is %s, want needs-work", finding.Verdict)
	}
}

// A plan that could not be built is not a group with no gaps.
func TestAPlanThatCouldNotBeBuiltIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Unreadable: "the group's hosts could not be read"}
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-path.unreadable"]
	if !raised {
		t.Fatal("a plan that could not be built reads as one with nothing wrong")
	}
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a plan nobody could build is %s, want unknown", finding.Verdict)
	}
}

// A switchover is no part of judging data damage, and that is not an
// oversight: a deleted row replicates to the standby within the second, so
// switching over reaches the same deletion at the other site.
func TestDataDamageIsNotJudgedOnTheSwitchover(t *testing.T) {
	result := failoverReadinessOf()
	judged, _ := result.Event(EventDataDamage)
	for _, item := range judged.Items {
		if item.Item == ItemFailoverPath || item.Item == ItemFailoverTest {
			t.Fatalf("data damage is judged on %s, which a switchover does not answer", item.Item)
		}
	}
}

// ---------------------------------------------------------------------------
// Whether it has ever been switched over
// ---------------------------------------------------------------------------

// A group nothing has ever switched over is unknown, with the obligation its
// own profile names in the next step.
func TestAGroupNothingHasSwitchedOverIsUnknown(t *testing.T) {
	result := failoverReadinessOf()
	finding, raised := codesOf(result)["failover-drill.not-recorded"]
	if !raised {
		t.Fatal("a group nothing has switched over says nothing about it")
	}
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a switchover nobody has done is %s, want unknown", finding.Verdict)
	}
	// The healthy fixture is on the finance profile, which asks for one every
	// year, so the next step says so and cites the clause.
	if !strings.Contains(finding.NextStep, "제23조제10항") {
		t.Fatalf("the next step does not name what this group's profile asks: %s", finding.NextStep)
	}
}

// A switch that stands as a proof of everything raises nothing at all. Without
// this, every test above is only proving that something fires.
func TestASwitchThatProvedEverythingRaisesNothing(t *testing.T) {
	result := failoverReadinessOf(standingFailoverDrill(healthyReadiness().Now.Add(-30 * 24 * time.Hour)))
	for code := range codesOf(result) {
		if strings.HasPrefix(code, "failover-") {
			t.Fatalf("a switch that proved everything still raised %s", code)
		}
	}
}

// A real failover counts. 제23조제10항 asks for a 재해복구전환훈련, and a bank
// that really switched to its recovery centre in March because the primary
// centre lost power has done the thing the drill rehearses. Telling them to
// practise what they have just lived through would be reading the word 훈련
// and not the sentence.
func TestARealFailoverCountsAsTheSwitchoverDrill(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-30 * 24 * time.Hour))
	record.Drill = false
	result := failoverReadinessOf(record)
	if _, raised := codesOf(result)["failover-drill.not-recorded"]; raised {
		t.Fatal("a group that really was switched over reads as one nothing has switched over")
	}
}

// The strongest line this engine can write: a switch carried out with a server
// nothing ever stopped from writing.
func TestASwitchThatLeftAServerWritingIsNotRecoverable(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.Unsettled = []string{"node-01"}
	result := failoverReadinessOf(record)
	finding, raised := codesOf(result)["failover-drill.unsettled"]
	if !raised {
		t.Fatal("a switch that left a server writing reads as a clean one")
	}
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a switch with a server left writing is %s, want not-recoverable", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "node-01") {
		t.Fatalf("the finding does not name the server: %s", finding.Reason)
	}
	if result.Verdict != ReadinessNotRecoverable {
		t.Fatalf("the group reads %s, want not-recoverable", result.Verdict)
	}
}

// A switch that did not get to the end.
func TestASwitchThatFailedMissesTheTarget(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.Status, record.Succeeded = RunFailed, false
	result := failoverReadinessOf(record)
	finding, raised := codesOf(result)["failover-drill.failed"]
	if !raised {
		t.Fatal("a switch that failed reads as one that worked")
	}
	if finding.Verdict != ReadinessMissesTarget {
		t.Fatalf("a failed switch is %s, want misses-target", finding.Verdict)
	}
}

// A switch that finished and proved nothing about the service measured no
// recovery time: 행정안전부고시 제18조제4항 measures to the moment the core
// function is confirmed normal, and without that moment there is no figure.
func TestASwitchThatProvedNoServiceNeedsWork(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.ServiceProven, record.ProvenAt = false, nil
	result := failoverReadinessOf(record)
	finding, raised := codesOf(result)["failover-drill.service-not-proven"]
	if !raised {
		t.Fatal("a switch that confirmed nothing reads as one that confirmed the service")
	}
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a switch with no service proof is %s, want needs-work", finding.Verdict)
	}
	if _, measured := record.RecoverySeconds(); measured {
		t.Fatal("a switch with no service proof measured a recovery time, which it cannot have")
	}
}

// Too old. Both documents that ask for a real switch ask every year.
func TestASwitchOlderThanAYearIsStale(t *testing.T) {
	now := healthyReadiness().Now
	result := failoverReadinessOf(standingFailoverDrill(now.Add(-400 * 24 * time.Hour)))
	finding, raised := codesOf(result)["failover-drill.stale"]
	if !raised {
		t.Fatal("a switch from more than a year ago reads as current")
	}
	if finding.Figures["limitDays"] != ReadinessFailoverDrillCurrentDays {
		t.Fatalf("the finding does not carry the limit: %v", finding.Figures)
	}
}

// Not representative, one: every server settled on two people's word and none
// read back off. That is a settlement this product accepts and has to -- at
// three in the morning with a dead controller it is the only one left -- but a
// DRILL that only ever used it has rehearsed the paperwork and not the fence.
func TestASwitchSettledOnlyByAttestationNeedsWork(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.Proven, record.Attested = 0, 2
	result := failoverReadinessOf(record)
	if _, raised := codesOf(result)["failover-drill.only-attested"]; !raised {
		t.Fatal("a switch where nothing was read back off reads as one where the power was proven")
	}
}

// Not representative, two: nothing came back. A drill is a switch AND back,
// and the way home cannot be proven by the way out -- the old side has to be
// rebuilt as a standby from the side that took over first.
func TestASwitchNothingCameBackFromNeedsWork(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.WayBack = nil
	result := failoverReadinessOf(record)
	finding, raised := codesOf(result)["failover-drill.no-way-back"]
	if !raised {
		t.Fatal("a switch nothing came back from reads as a round trip")
	}
	// And it says the other half of why it matters: whatever was written at
	// the recovery site is still only there.
	if !strings.Contains(finding.Reason, "written on the recovery side") {
		t.Fatalf("the finding does not say what is still at the recovery site: %s", finding.Reason)
	}
}

// A way home that was attempted and failed is no better than none.
func TestAWayHomeThatFailedIsNoWayHome(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.WayBack = &FailoverWayBack{RunID: "run-home", Kind: PlanFailback, Succeeded: false}
	result := failoverReadinessOf(record)
	if _, raised := codesOf(result)["failover-drill.no-way-back"]; !raised {
		t.Fatal("a failback that did not work reads as a group that came home")
	}
}

// A failback is itself the way home, so nothing asks it for one.
func TestAFailbackIsNotAskedForAWayHome(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.Kind, record.WayBack = PlanFailback, nil
	result := failoverReadinessOf(record)
	if _, raised := codesOf(result)["failover-drill.no-way-back"]; raised {
		t.Fatal("the way home was asked for a way home")
	}
}

// A switch that read no position off the standby says nothing about loss.
func TestASwitchThatMeasuredNoLossIsUnknownOnIt(t *testing.T) {
	record := standingFailoverDrill(healthyReadiness().Now.Add(-24 * time.Hour))
	record.MeasuredLossSeconds = nil
	result := failoverReadinessOf(record)
	finding, raised := codesOf(result)["failover-drill.loss-not-measured"]
	if !raised {
		t.Fatal("a switch that measured no recovery point reads as one that did")
	}
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("an unmeasured recovery point is %s, want unknown", finding.Verdict)
	}
}

// The measured recovery time against what the group promised, measured as
// 행정안전부고시 제18조제4항 defines it and not between any other two moments.
func TestASwitchSlowerThanTheGroupsOwnTargetMissesIt(t *testing.T) {
	in := healthyReadiness()
	minutes := 5
	in.Group.RTOMinutes = &minutes
	record := standingFailoverDrill(in.Now.Add(-24 * time.Hour))
	in.FailoverDrills = []FailoverDrillRecord{record}
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-drill.slower-than-the-target"]
	if !raised {
		t.Fatal("a switch that took four times the group's own target reads as one inside it")
	}
	if finding.Figures["measuredSeconds"] != 20*60 {
		t.Fatalf("the measured time is %v, want the twenty minutes between the declaration and the service proof",
			finding.Figures)
	}
}

// Records that could not be read are not a group with no switches.
func TestSwitchoverRecordsThatCouldNotBeReadAreUnknown(t *testing.T) {
	in := healthyReadiness()
	in.FailoverDrillsUnreadable = true
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	result := EvaluateReadiness(in)
	if _, raised := codesOf(result)["failover-drill.unreadable"]; !raised {
		t.Fatal("records that could not be read say nothing")
	}
	if _, wrong := codesOf(result)["failover-drill.not-recorded"]; wrong {
		t.Fatal("records that could not be read were reported as no records at all")
	}
}

// "Could not be read" is carried forward between reads, so it must say when it
// was read. A real reader lost time tonight to a finding that named no time:
// the records had become readable minutes after the read that failed, and
// nothing on the page could have told them so.
func TestRecordsThatCouldNotBeReadSayWhenTheyWereLastRead(t *testing.T) {
	in := healthyReadiness()
	in.FailoverDrillsUnreadable = true
	in.FailoverDrillsReadAt = in.Now.Add(-47 * time.Minute)
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	finding, found := codesOf(EvaluateReadiness(in))["failover-drill.unreadable"]
	if !found {
		t.Fatal("records that could not be read say nothing")
	}
	if !strings.Contains(finding.Reason, "47 minutes ago") {
		t.Errorf("the finding does not say how old the read is: %q", finding.Reason)
	}
	// With no time on the read, it claims no age rather than inventing one.
	in.FailoverDrillsReadAt = time.Time{}
	finding = codesOf(EvaluateReadiness(in))["failover-drill.unreadable"]
	if strings.Contains(finding.Reason, "last read") {
		t.Errorf("a read with no time on it claims an age: %q", finding.Reason)
	}
	// A read from the future is one of the two clocks being wrong, not an age.
	in.FailoverDrillsReadAt = in.Now.Add(3 * time.Minute)
	finding = codesOf(EvaluateReadiness(in))["failover-drill.unreadable"]
	if !strings.Contains(finding.Reason, "one of the two is wrong") {
		t.Errorf("a read dated later than now reads as an age: %q", finding.Reason)
	}
}

// And the same for a group this product believes has never been switched over,
// which is where the age matters most.
//
// Measured: eight seconds after a drill of a group had switched it over and
// been confirmed, this page still said nothing records that group ever having
// been switched over -- correctly, from a reading taken before the drill, and
// with nothing on the finding to say so. The records behind it are read on the
// slower round, so a switchover can be minutes old and not yet on this page.
func TestAGroupNeverSwitchedOverSaysWhenThatWasLastRead(t *testing.T) {
	in := healthyReadiness()
	in.FailoverDrills = nil
	in.FailoverDrillsReadAt = in.Now.Add(-52 * time.Minute)
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	finding, found := codesOf(EvaluateReadiness(in))["failover-drill.not-recorded"]
	if !found {
		t.Fatal("a group with no recorded switchover is not told so")
	}
	for _, want := range []string{"52 minutes ago", "not on this page yet"} {
		if !strings.Contains(finding.Reason, want) {
			t.Errorf("the finding does not say %q: %q", want, finding.Reason)
		}
	}
	// It still reads as never switched over, which is the answer: the age is
	// beside the answer and does not replace it.
	if !strings.Contains(finding.Reason, "ever having been switched over") {
		t.Errorf("the finding lost its own answer: %q", finding.Reason)
	}
}

// The newest switch decides, and an older one that worked does not cover for
// it: the older one is evidence about an older setup, and the switch somebody
// would be relying on today is the one that went wrong.
func TestTheNewestSwitchDecidesAndAnOlderGoodOneDoesNotCoverForIt(t *testing.T) {
	now := healthyReadiness().Now
	good := standingFailoverDrill(now.Add(-100 * 24 * time.Hour))
	bad := standingFailoverDrill(now.Add(-24 * time.Hour))
	bad.RunID, bad.Status, bad.Succeeded = "run-bad", RunFailed, false
	// Oldest first, to prove the order the store happened to give does not
	// decide which switch every rule reads.
	result := failoverReadinessOf(good, bad)
	if _, raised := codesOf(result)["failover-drill.failed"]; !raised {
		t.Fatal("an older switch that worked covered for the newest one that did not")
	}
}

// ---------------------------------------------------------------------------
// When the next one is due
// ---------------------------------------------------------------------------

// A group that is ready still has to know when the next switchover drill is.
func TestTheNextSwitchoverDrillIsDueAYearAfterTheLastThatStood(t *testing.T) {
	now := healthyReadiness().Now
	last := now.Add(-90 * 24 * time.Hour)
	result := failoverReadinessOf(standingFailoverDrill(last))
	if len(result.Due) != 1 {
		t.Fatalf("a finance group was told nothing about when its next switchover drill is due: %v", result.Due)
	}
	due := result.Due[0]
	if due.DueAt == nil || !due.DueAt.Equal(last.AddDate(1, 0, 0)) {
		t.Fatalf("the next drill is due %v, want a year after %v", due.DueAt, last)
	}
	if due.Overdue {
		t.Fatal("a drill from ninety days ago reads as overdue")
	}
	if due.DaysLeft == nil || *due.DaysLeft <= 0 {
		t.Fatalf("the days left is %v, want a positive number", due.DaysLeft)
	}
	if len(due.Basis) == 0 {
		t.Fatal("the obligation cites nothing, so a reader cannot check it")
	}
}

// A group that has never had one is overdue with no date, rather than overdue
// on a date somebody made up. There is nothing to count a year from, and an
// invented date is a date nobody agreed to.
func TestAGroupWithNoSwitchoverDrillIsOverdueWithNoDate(t *testing.T) {
	result := failoverReadinessOf()
	if len(result.Due) != 1 {
		t.Fatalf("the obligation was not reported at all: %v", result.Due)
	}
	due := result.Due[0]
	if !due.Overdue {
		t.Fatal("a group that has never been switched over is not overdue")
	}
	if due.DueAt != nil || due.LastAt != nil {
		t.Fatalf("a group with no switch was given dates: last %v, due %v", due.LastAt, due.DueAt)
	}
}

// 행정안전부고시 제20조제1항 asks for a real switch of an A1 or an A2 system and
// not of an A3 or an A4: 제2호 asks A3 for a tabletop with a simulation every
// three years, 제3호 asks A4 for a tabletop including a restore of the
// remotely vaulted data. This product records neither, so it does not cite
// either clause at a group it does not ask this of.
func TestTheYearlySwitchoverIsAskedOfTheGradesTheNoticeAsksIt(t *testing.T) {
	general, known := Profile(ProfileGeneral, 1)
	if !known {
		t.Fatal("the general profile is not defined")
	}
	for _, tier := range []string{"a1", "a2"} {
		if _, asked := FailoverDrillObligation(general, tier); !asked {
			t.Errorf("%s is not asked for a yearly real switch, and 제20조제1항제1호 asks it", strings.ToUpper(tier))
		}
	}
	for _, tier := range []string{"a3", "a4"} {
		if _, asked := FailoverDrillObligation(general, tier); asked {
			t.Errorf("%s is asked for a yearly real switch, and 제20조제1항 asks it of a tabletop instead",
				strings.ToUpper(tier))
		}
	}
	finance, known := Profile(ProfileFinance, 1)
	if !known {
		t.Fatal("the finance profile is not defined")
	}
	requirement, asked := FailoverDrillObligation(finance, "")
	if !asked {
		t.Fatal("a finance group is not asked for a yearly real switch, and 제23조제10항 asks every one of them")
	}
	if requirement.Source.Article != "제23조제10항" {
		t.Fatalf("the finance obligation cites %q, want 제23조제10항", requirement.Source.Article)
	}
}

// A group whose profile asks for nothing is still told its switchover has
// never been proven -- as this product's own rule, with no clause cited at it.
func TestAGroupOnNoSwitchoverObligationIsStillToldItHasNeverSwitchedOver(t *testing.T) {
	in := healthyReadiness()
	custom, known := Profile(ProfileCustom, 1)
	if !known {
		t.Fatal("the customer profile is not defined")
	}
	in.Group.ProfileID, in.Group.ProfileVersion = ProfileCustom, 1
	in.Profile = custom
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
	result := EvaluateReadiness(in)
	finding, raised := codesOf(result)["failover-drill.not-recorded"]
	if !raised {
		t.Fatal("a group on the customer's own policy is told nothing about its switchover")
	}
	for _, basis := range finding.Basis {
		if !basis.ProductRule() {
			t.Errorf("the finding cites %s %s at a group neither document binds", basis.Document, basis.Article)
		}
	}
	if len(result.Due) != 0 {
		t.Fatalf("a group no document asks this of was given a due date: %v", result.Due)
	}
}

// ---------------------------------------------------------------------------
// The way home, paired from the records themselves
// ---------------------------------------------------------------------------

// Nothing stores a link between a switch and the run that brought the group
// home, and nothing should: the way home runs days or weeks later, after a DBA
// has rebuilt the old side by hand. So it is paired from the records.
func TestTheWayHomeIsPairedWithTheSwitchItCameBackFrom(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	out := standingFailoverDrill(now.Add(-30 * 24 * time.Hour))
	out.RunID, out.WayBack = "run-out", nil
	home := standingFailoverDrill(now.Add(-20 * 24 * time.Hour))
	home.RunID, home.Kind, home.WayBack = "run-home", PlanFailback, nil
	earlier := standingFailoverDrill(now.Add(-300 * 24 * time.Hour))
	earlier.RunID, earlier.WayBack = "run-earlier", nil

	linked := LinkFailoverWayBack([]FailoverDrillRecord{home, earlier, out})
	byID := map[string]FailoverDrillRecord{}
	for _, record := range linked {
		byID[record.RunID] = record
	}
	if byID["run-out"].WayBack == nil || byID["run-out"].WayBack.RunID != "run-home" {
		t.Fatalf("the switch was not paired with the run that brought it home: %v", byID["run-out"].WayBack)
	}
	// The earlier switch's way home is the same failback, because it is the
	// next one after it that finished. That is the honest reading: nothing
	// records which of two switches a failback was the way home from, and the
	// group was at the recovery site for the whole of both.
	if byID["run-earlier"].WayBack == nil {
		t.Fatal("an earlier switch was left with no way home, and a failback ran after it")
	}
	if byID["run-home"].WayBack != nil {
		t.Fatal("the way home was given a way home of its own")
	}
}

// itemOf is one item of an event's answer.
func itemOf(event EventReadiness, want ReadinessItem) (ItemReadiness, bool) {
	for _, item := range event.Items {
		if item.Item == want {
			return item, true
		}
	}
	return ItemReadiness{}, false
}

// ---- less evidence never improves the answer ----

// The same property the restore-test rules are held to, over the switchover's
// own evidence: take each piece off a switch that proved everything and the
// verdict never gets better.
//
// It is a test of its own rather than part of the pairwise harness, and for the
// reason that harness's own comment gives: these mutations take a piece off a
// record the healthy fixture does not have, so inside it they would be adding
// evidence and removing it in one move. The first attempt did exactly that and
// the property test caught it, which is the second time on this page that the
// property found a real inversion rather than confirming one.
func TestTakingAPieceOffASwitchNeverImprovesAVerdict(t *testing.T) {
	base := healthyReadiness()
	base.FailoverPath = &FailoverPathReading{TakenAt: base.Now, Runnable: true, Gaps: []FailoverGap{}}
	base.FailoverDrills = []FailoverDrillRecord{standingFailoverDrill(base.Now.Add(-30 * 24 * time.Hour))}
	full := EvaluateReadiness(base)

	worse := []struct {
		name   string
		change func(record *FailoverDrillRecord)
	}{
		{"the service proof", func(r *FailoverDrillRecord) { r.ServiceProven, r.ProvenAt = false, nil }},
		{"the way home", func(r *FailoverDrillRecord) { r.WayBack = nil }},
		{"the way home's success", func(r *FailoverDrillRecord) { r.WayBack.Succeeded = false }},
		{"the measured position", func(r *FailoverDrillRecord) { r.MeasuredLossSeconds = nil }},
		{"the proven fence", func(r *FailoverDrillRecord) { r.Proven, r.Attested = 0, 2 }},
		{"the ending", func(r *FailoverDrillRecord) { r.Status, r.Succeeded = RunFailed, false }},
		{"the settlement of a server", func(r *FailoverDrillRecord) { r.Unsettled = []string{"node-01"} }},
		{"its age", func(r *FailoverDrillRecord) {
			r.DeclaredAt = r.DeclaredAt.Add(-400 * 24 * time.Hour)
			proven := r.DeclaredAt.Add(20 * time.Minute)
			r.ProvenAt = &proven
		}},
	}
	for _, mutation := range worse {
		t.Run(mutation.name, func(t *testing.T) {
			in := healthyReadiness()
			in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
			record := standingFailoverDrill(in.Now.Add(-30 * 24 * time.Hour))
			mutation.change(&record)
			in.FailoverDrills = []FailoverDrillRecord{record}
			got := EvaluateReadiness(in)
			if got.Verdict.Rank() > full.Verdict.Rank() {
				t.Errorf("taking %s away improved the group from %s to %s",
					mutation.name, full.Verdict, got.Verdict)
			}
			for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
				was, _ := full.Event(event)
				is, _ := got.Event(event)
				if is.Verdict.Rank() > was.Verdict.Rank() {
					t.Errorf("taking %s away improved %s from %s to %s",
						mutation.name, event, was.Verdict, is.Verdict)
				}
			}
		})
	}
}

// And the same over the plan reading: a plan with a gap is never better than
// one with none, and no reading at all is never better than either.
func TestAWorsePlanNeverImprovesAVerdict(t *testing.T) {
	clean := healthyReadiness()
	clean.FailoverPath = &FailoverPathReading{TakenAt: clean.Now, Runnable: true, Gaps: []FailoverGap{}}
	best := EvaluateReadiness(clean)

	for _, worse := range []struct {
		name    string
		reading *FailoverPathReading
	}{
		{"a warning", &FailoverPathReading{TakenAt: clean.Now, Runnable: true, Gaps: []FailoverGap{
			{Code: GapNoServiceCheck, Severity: GapWarning, Subject: clean.Group.ID, Problem: "nothing checks it"}}}},
		{"a blocking gap", &FailoverPathReading{TakenAt: clean.Now, Gaps: []FailoverGap{
			{Code: GapNoRecoverySite, Severity: GapBlocking, Subject: clean.Group.ID, Problem: "no recovery site"}}}},
		{"a plan that could not be built", &FailoverPathReading{TakenAt: clean.Now, Unreadable: "the hosts did not read"}},
		{"no reading at all", nil},
	} {
		t.Run(worse.name, func(t *testing.T) {
			in := healthyReadiness()
			in.FailoverPath = worse.reading
			got := EvaluateReadiness(in)
			if got.Verdict.Rank() > best.Verdict.Rank() {
				t.Errorf("%s improved the group from %s to %s", worse.name, best.Verdict, got.Verdict)
			}
		})
	}
}

// The readiness tests above hand-build their readings, and a hand-built one
// with no gaps is not what a real plan looks like: every plan carries at least
// capacity-unknown, which nobody can close. So this one goes through the real
// plan builder, and it is the test that would have caught the item reading
// needs-work for every group in the fleet, for ever, with a next step telling
// them to close something that cannot be closed.
func TestAHealthyGroupsRealPlanLeavesTheSwitchoverPathReady(t *testing.T) {
	plan := BuildFailoverPlan(postgresPair())
	if !plan.Runnable {
		t.Fatalf("the healthy pair's plan is not runnable: %+v", plan.Gaps)
	}
	standing := 0
	for _, gap := range plan.Gaps {
		if gap.Severity == GapBlocking {
			t.Fatalf("the healthy pair's plan has a blocking gap: %+v", gap)
		}
		if gap.Standing {
			standing++
		}
	}
	if standing == 0 {
		t.Fatal("no gap on a real plan is marked standing, so this test proves nothing")
	}

	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: plan.Runnable, Gaps: plan.Gaps}
	result := EvaluateReadiness(in)
	for _, finding := range readinessFindings(result) {
		if finding.Item == ItemFailoverPath {
			t.Errorf("a healthy group's own plan raises %s: %s", finding.Code, finding.Reason)
		}
	}
	for _, event := range result.Events {
		for _, item := range event.Items {
			if item.Item == ItemFailoverPath && item.Verdict != ReadinessReady {
				t.Errorf("%s/%s = %s, want ready", event.Event, item.Item, item.Verdict)
			}
		}
	}
}

// And a standing gap does not hide a real one: the two are reported apart.
func TestAStandingGapDoesNotHideAGapSomebodyCouldClose(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{
		{Code: GapCapacityUnknown, Severity: GapWarning, Subject: in.Group.ID, Standing: true,
			Problem: "whether the recovery side can carry the load is not something this product reads"},
		{Code: GapNoServiceCheck, Severity: GapWarning, Subject: in.Group.ID,
			Problem: "nothing checks this service from outside its host"},
	}}
	finding, raised := codesOf(EvaluateReadiness(in))["failover-path.gaps"]
	if !raised {
		t.Fatal("a gap somebody could close was not reported")
	}
	if finding.Figures["gaps"] != 1 {
		t.Errorf("the finding counts %d gaps, and one of the two is nobody's to close", finding.Figures["gaps"])
	}
}

// A gap on this page came from a plan worked out on this engine's own cadence,
// not on this round, and a reader cannot tell a stale finding from a live one
// unless it says so. Measured in the field: a controller was checked and
// proven, the plan page agreed within two minutes, and this page went on saying
// nobody had ever checked it.
func TestAPathFindingSaysHowOldThePlanItReadIs(t *testing.T) {
	base := healthyReadiness()
	for _, row := range []struct {
		name   string
		taken  time.Time
		says   string
		agoKey bool
	}{
		{"read an hour ago", base.Now.Add(-62 * time.Minute), "over an hour ago", true},
		{"read minutes ago", base.Now.Add(-7 * time.Minute), "7 minutes ago", true},
		{"read on this round", base.Now, "just now", true},
		{"dated after now", base.Now.Add(5 * time.Minute), "one of the two is wrong", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			in := healthyReadiness()
			in.FailoverPath = &FailoverPathReading{TakenAt: row.taken, Runnable: true, Gaps: []FailoverGap{
				{Code: GapNoServiceCheck, Severity: GapWarning, Subject: "ledger-db.service",
					Problem: "nothing checks this service from outside its host"},
			}}
			finding, raised := codesOf(EvaluateReadiness(in))["failover-path.gaps"]
			if !raised {
				t.Fatal("no gap finding")
			}
			if !strings.Contains(finding.Reason, row.says) {
				t.Errorf("the finding does not say when its plan was read (%q): %q", row.says, finding.Reason)
			}
			_, hasFigure := finding.Figures["planReadMinutesAgo"]
			if hasFigure != row.agoKey {
				t.Errorf("planReadMinutesAgo present = %v, want %v", hasFigure, row.agoKey)
			}
		})
	}
}

// A reading written by an older build carries no time, and a finding from it
// says nothing about its age rather than claiming it was read now.
func TestAPlanReadingWithNoTimeOnItClaimsNoAge(t *testing.T) {
	in := healthyReadiness()
	in.FailoverPath = &FailoverPathReading{Runnable: true, Gaps: []FailoverGap{
		{Code: GapNoServiceCheck, Severity: GapWarning, Subject: "ledger-db.service",
			Problem: "nothing checks this service from outside its host"},
	}}
	finding, raised := codesOf(EvaluateReadiness(in))["failover-path.gaps"]
	if !raised {
		t.Fatal("no gap finding")
	}
	if strings.Contains(finding.Reason, "worked out") || strings.Contains(finding.Reason, "just now") {
		t.Errorf("a reading with no time on it claims an age: %q", finding.Reason)
	}
}
