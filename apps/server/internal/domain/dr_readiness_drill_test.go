package domain

import (
	"strings"
	"testing"
	"time"
)

// What the readiness engine makes of a restore drill.
//
// This item is the only one that reads a copy that was actually read back.
// Every other item in this engine infers from what a backup tool said about
// its own files, so a drill that reports a pass without a usable restore
// would be the one thing here that could turn a group green while its data
// was unrecoverable. The tests below are written against that.

// drilled is a drill record that worked, against the fixture group.
func drilled(now time.Time) DrillRecord {
	finished := now.Add(-2 * time.Hour)
	point := finished.Add(-5 * time.Minute)
	return DrillRecord{
		ID: "drill-1", GroupID: readyGroupID, NodeID: readyBackup, NodeName: "node-backup",
		SiteID: readyBusan, SiteName: "Busan", OnRecoverySite: true,
		Drill: "ledger", Tool: "pgbackrest", Source: "ledger", Copy: "20261229-120000F",
		RequestedBy: "operator", ApprovedBy: "approver",
		StartedAt: finished.Add(-20 * time.Minute), FinishedAt: &finished,
		Status: DrillPassed, Stage: "done",
		Seconds: map[string]float64{"prepare": 1, "restore": 600, "recover": 120,
			"checks": 10, "cleanup": 5, "total": 736},
		DataBytes: 700 << 30, SystemIdentifier: "7312345678901234567",
		ServerVersion: "17.2", PointLSN: "0/3000158", PointAt: &point,
		Checks: []DrillCheck{
			{Check: "restore-succeeded", Target: "ledger", Passed: true, Detail: "pgbackrest said it succeeded"},
			{Check: "cluster-started", Target: "ledger", Passed: true, Detail: "the restored cluster answered"},
			{Check: "isolated-from-production", Target: "/var/lib/kv-drill", Passed: true, Detail: "every setting read back"},
			{Check: "system-identifier-matches", Target: "7312345678901234567", Passed: true, Detail: "the copy is of this cluster"},
			{Check: "recovery-finished", Target: "ledger", Passed: true, Detail: "the cluster came out of recovery"},
		},
		Cleanup: DrillCleanupRemoved, CleanupProof: "the drill directory was read back and holds nothing",
	}
}

// drilledReadiness is the healthy fixture with a drill that worked.
func drilledReadiness() ReadinessInput {
	in := healthyReadiness()
	in.Drills = []DrillRecord{drilled(in.Now)}
	return in
}

// A group with a drill that worked has nothing to say about its restore test,
// which is this engine's way of saying an item passed.
func TestAPassedDrillLeavesNothingToSayAboutTheRestoreTest(t *testing.T) {
	result := EvaluateReadiness(drilledReadiness())
	for _, event := range result.Events {
		for _, item := range event.Items {
			if item.Item != ItemRestoreTest {
				continue
			}
			for _, finding := range item.Findings {
				t.Errorf("a group with a drill that worked still reports %s on %s: %s",
					finding.Code, event.Event, finding.Reason)
			}
			if item.Verdict != ReadinessReady {
				t.Errorf("the restore test of a group with a drill that worked is %s on %s", item.Verdict, event.Event)
			}
		}
	}
}

// And a group with none says so, in words that do not claim a yearly
// obligation is involved.
func TestAGroupWithNoDrillSaysSo(t *testing.T) {
	result := EvaluateReadiness(healthyReadiness())
	finding := readinessFindingOf(t, result, EventDataDamage, "restore-test.not-recorded")
	if !strings.Contains(finding.Reason, "restore drill") {
		t.Errorf("the reason does not call it a restore drill: %s", finding.Reason)
	}
	// The next step may name the profile's own yearly exercise, and where it
	// does it has to say that a restore drill is not it.
	if strings.Contains(finding.NextStep, "제24조") || strings.Contains(finding.NextStep, "제23조제10항") {
		if !strings.Contains(finding.NextStep, "does not answer that") {
			t.Errorf("the next step cites a switchover obligation without saying a restore drill is not one: %s", finding.NextStep)
		}
	}
	// And the basis never rests this item on the switchover or
	// emergency-response drills, which a restore drill does not perform.
	for _, basis := range finding.Basis {
		for _, exercise := range []string{"제23조제10항", "제24조제1항", "제20조", "CP-4"} {
			if basis.Article == exercise {
				t.Errorf("the restore test rests on %s, which asks for a drill this product does not run", exercise)
			}
		}
	}
}

// Every rule this item has, driven one at a time, with the verdict each
// carries.
func TestEveryRestoreTestRule(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		code    string
		event   RecoveryEvent
		verdict ReadinessVerdict
		input   func(*ReadinessInput)
		says    string
	}{
		{
			name: "a drill that failed", code: "restore-test.failed",
			event: EventDataDamage, verdict: ReadinessNotRecoverable,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.Status = DrillFailed
				record.Stage = "recover"
				record.Reason = "the restored cluster did not finish recovery"
				record.Checks[4].Passed = false
				in.Drills = []DrillRecord{record}
			},
			says: "did not finish recovery",
		},
		{
			name: "a drill whose checks did not all pass", code: "restore-test.failed",
			event: EventDataDamage, verdict: ReadinessNotRecoverable,
			input: func(in *ReadinessInput) {
				// Status says passed and a check says otherwise. The status is
				// not what decides it.
				record := drilled(in.Now)
				record.Checks[3].Passed = false
				record.Checks[3].Detail = "the restored cluster is a copy of a different database"
				in.Drills = []DrillRecord{record}
			},
			says: "failed",
		},
		{
			name: "a drill that left the data on the host", code: "restore-test.left-data-behind",
			event: EventDataDamage, verdict: ReadinessNeedsWork,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.Cleanup = DrillCleanupFailed
				record.CleanupProof = "/var/lib/kv-drill still holds [data]"
				// A passed drill as well, so this fires on its own rather than
				// behind restore-test.failed.
				in.Drills = []DrillRecord{drilled(in.Now.Add(-time.Hour)), record}
			},
			says: "still holds",
		},
		{
			name: "a drill older than a month", code: "restore-test.stale",
			event: EventDataDamage, verdict: ReadinessNeedsWork,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				finished := in.Now.Add(-40 * 24 * time.Hour)
				record.StartedAt, record.FinishedAt = finished.Add(-time.Hour), &finished
				in.Drills = []DrillRecord{record}
			},
			says: "40 days ago",
		},
		{
			name: "a drill of another major version", code: "restore-test.setup-changed",
			event: EventDataDamage, verdict: ReadinessUnknown,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.ServerVersion = "15.6"
				in.Drills = []DrillRecord{record}
			},
			says: "different major version",
		},
		{
			name: "a drill of a tool this group no longer uses", code: "restore-test.setup-changed",
			event: EventDataDamage, verdict: ReadinessUnknown,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.Tool = "xtrabackup"
				record.ServerVersion = ""
				in.Drills = []DrillRecord{record}
			},
			says: "made the way these are",
		},
		{
			name: "a drill of a fraction of today's data", code: "restore-test.setup-changed",
			event: EventDataDamage, verdict: ReadinessUnknown,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.DataBytes = 1 << 30
				record.ServerVersion = ""
				in.Drills = []DrillRecord{record}
			},
			says: "times as much",
		},
		{
			name: "every drill beside the primary", code: "restore-test.primary-site-only",
			event: EventSiteDisaster, verdict: ReadinessNeedsWork,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.OnRecoverySite = false
				record.SiteID, record.SiteName = readySeoul, "Seoul"
				in.Drills = []DrillRecord{record}
			},
			says: "beside the primary",
		},
		{
			name: "a restore slower than the target", code: "restore-test.slower-than-the-target",
			event: EventDataDamage, verdict: ReadinessMissesTarget,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				// The group's target is 180 minutes; this restore took four
				// hours before anything else a recovery needs.
				record.Seconds["restore"] = 14_400
				record.Seconds["recover"] = 300
				in.Drills = []DrillRecord{record}
			},
			says: "still to come",
		},
		{
			name: "a drill that read a position and no moment", code: "restore-test.point-not-measured",
			event: EventDataDamage, verdict: ReadinessUnknown,
			input: func(in *ReadinessInput) {
				record := drilled(in.Now)
				record.PointAt = nil
				in.Drills = []DrillRecord{record}
			},
			says: "0/3000158",
		},
		{
			name: "records that did not read back", code: "restore-test.unreadable",
			event: EventDataDamage, verdict: ReadinessUnknown,
			input: func(in *ReadinessInput) {
				in.Drills = nil
				in.DrillsUnreadable = true
			},
			says: "could not read",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			in := drilledReadiness()
			testCase.input(&in)
			result := EvaluateReadiness(in)
			finding := readinessFindingOf(t, result, testCase.event, testCase.code)
			if finding.Verdict != testCase.verdict {
				t.Errorf("%s is %s, expected %s", testCase.code, finding.Verdict, testCase.verdict)
			}
			if finding.Item != ItemRestoreTest {
				t.Errorf("%s judges %s rather than the restore test", testCase.code, finding.Item)
			}
			if !strings.Contains(finding.Reason, testCase.says) {
				t.Errorf("the reason does not say %q: %s", testCase.says, finding.Reason)
			}
			if finding.NextStep == "" {
				t.Errorf("%s says nothing about what to do", testCase.code)
			}
			if len(finding.Basis) == 0 {
				t.Errorf("%s rests on nothing", testCase.code)
			}
		})
	}
}

// A drill at the recovery site answers the site disaster, and a drill beside
// the primary answers the other two events but not that one. A rule that fired
// on every event would tell an operator to run a drill at the recovery site to
// recover from a single server dying.
func TestADrillBesideThePrimaryStillAnswersTheOtherTwoEvents(t *testing.T) {
	in := drilledReadiness()
	record := drilled(in.Now)
	record.OnRecoverySite = false
	in.Drills = []DrillRecord{record}
	result := EvaluateReadiness(in)

	if !readinessHas(result, EventSiteDisaster, "restore-test.primary-site-only") {
		t.Error("a drill that never ran at the recovery site is not reported against a site disaster")
	}
	for _, event := range []RecoveryEvent{EventServerFailure, EventDataDamage} {
		if readinessHas(result, event, "restore-test.primary-site-only") {
			t.Errorf("a drill beside the primary is held against %s, which it answers perfectly well", event)
		}
	}
}

// A group with no recovery site is not told its drills are all at the primary:
// it has nowhere else for one to run, and the location item already says so.
func TestAGroupWithNoRecoverySiteIsNotToldToDrillAtOne(t *testing.T) {
	in := drilledReadiness()
	in.Group.RecoverySiteID = ""
	record := drilled(in.Now)
	record.OnRecoverySite = false
	in.Drills = []DrillRecord{record}
	if readinessHas(EvaluateReadiness(in), EventSiteDisaster, "restore-test.primary-site-only") {
		t.Error("a group with nowhere to recover to is told to drill at its recovery site")
	}
}

// A drill still running is not evidence of anything yet, and must not read as
// a drill that worked.
func TestADrillStillRunningIsNotADrillThatWorked(t *testing.T) {
	in := drilledReadiness()
	record := drilled(in.Now)
	record.Status = DrillRunning
	record.FinishedAt = nil
	record.Cleanup = DrillCleanupPending
	in.Drills = []DrillRecord{record}
	if !readinessHas(EvaluateReadiness(in), EventDataDamage, "restore-test.not-recorded") {
		t.Error("a drill that has not finished is read as a drill that has")
	}
}

// The newest drill decides, and an older one that worked does not cover for a
// newer one that did not.
func TestTheNewestDrillDecides(t *testing.T) {
	in := drilledReadiness()
	worked := drilled(in.Now.Add(-10 * 24 * time.Hour))
	failed := drilled(in.Now)
	failed.ID = "drill-2"
	failed.Status = DrillFailed
	failed.Reason = "the restore of ledger failed"
	failed.Checks[0].Passed = false
	in.Drills = []DrillRecord{worked, failed}

	result := EvaluateReadiness(in)
	// The older one still counts as a drill that worked, so this is not
	// "nothing recorded" -- but the newer failure is what an operator is told.
	if readinessHas(result, EventDataDamage, "restore-test.not-recorded") {
		t.Error("a group with a drill that worked is told nothing is recorded")
	}
	if !readinessHas(result, EventDataDamage, "restore-test.failed") {
		t.Error("the newest drill failed and the group is not told")
	}
}

// Taking a drill away, or making it older, or making it worse, never improves
// what this engine says. This is the whole item's version of the rule the
// property test holds every other item to.
func TestLessDrillEvidenceNeverImprovesTheAnswer(t *testing.T) {
	base := EvaluateReadiness(drilledReadiness())
	for _, worse := range []struct {
		name  string
		apply func(*ReadinessInput)
	}{
		{"take the drill away", func(in *ReadinessInput) { in.Drills = nil }},
		{"make the records unreadable", func(in *ReadinessInput) {
			in.Drills, in.DrillsUnreadable = nil, true
		}},
		{"age the drill past a month", func(in *ReadinessInput) {
			finished := in.Now.Add(-60 * 24 * time.Hour)
			in.Drills[0].StartedAt, in.Drills[0].FinishedAt = finished.Add(-time.Hour), &finished
		}},
		{"fail the drill", func(in *ReadinessInput) { in.Drills[0].Status = DrillFailed }},
		{"fail one of its checks", func(in *ReadinessInput) { in.Drills[0].Checks[2].Passed = false }},
		{"take its checks away", func(in *ReadinessInput) { in.Drills[0].Checks = nil }},
		{"leave the data on the host", func(in *ReadinessInput) { in.Drills[0].Cleanup = DrillCleanupFailed }},
		{"move it off the recovery site", func(in *ReadinessInput) { in.Drills[0].OnRecoverySite = false }},
		{"take the moment off the point", func(in *ReadinessInput) { in.Drills[0].PointAt = nil }},
		{"slow the restore down", func(in *ReadinessInput) { in.Drills[0].Seconds["restore"] = 40_000 }},
		{"change the major version it restored", func(in *ReadinessInput) { in.Drills[0].ServerVersion = "13.9" }},
		{"take its measured times away", func(in *ReadinessInput) { in.Drills[0].Seconds = nil }},
	} {
		t.Run(worse.name, func(t *testing.T) {
			in := drilledReadiness()
			worse.apply(&in)
			got := EvaluateReadiness(in)
			if got.Verdict.Rank() > base.Verdict.Rank() && got.Verdict != ReadinessUnknown {
				t.Errorf("%s improved the group from %s to %s", worse.name, base.Verdict, got.Verdict)
			}
			for _, event := range RecoveryEvents {
				wasEvent, _ := base.Event(event)
				isEvent, _ := got.Event(event)
				if isEvent.Verdict.Rank() > wasEvent.Verdict.Rank() && isEvent.Verdict != ReadinessUnknown {
					t.Errorf("%s improved %s from %s to %s", worse.name, event, wasEvent.Verdict, isEvent.Verdict)
				}
			}
		})
	}
}

// A restore drill is never read as having done the yearly switchover drill. The
// whole point of recording one is to say something true, and a bank told its
// obligation is met when it is not is worse off than one told nothing.
//
// This used to assert that `unchecked.failover-path` survived a passed restore
// drill, when the switchover question was one nobody asked. It is now asked,
// so the assertion is the stronger one: a group with a restore drill that
// worked still reads as a group nothing has ever switched over.
func TestADrillNeverMarksTheSwitchoverObligationDone(t *testing.T) {
	result := EvaluateReadiness(drilledReadiness())
	for _, finding := range readinessFindings(result) {
		if finding.Code == "failover-drill.not-recorded" {
			return
		}
	}
	t.Error("a group with a restore drill that worked no longer reads as one nothing has switched over, " +
		"so the drill answered a question it cannot answer")
}

// And the same from the other end: a passed switchover drill does not answer
// whether a copy of this group restores. The two prove different things about
// different events, and a product that let either stand in for the other would
// be telling a bank its backups are verified because its failover works.
func TestASwitchoverDrillNeverMarksTheRestoreDrillDone(t *testing.T) {
	in := healthyReadiness()
	in.FailoverDrills = []FailoverDrillRecord{standingFailoverDrill(in.Now.Add(-24 * time.Hour))}
	result := EvaluateReadiness(in)
	for _, finding := range readinessFindings(result) {
		if finding.Code == "restore-test.not-recorded" {
			return
		}
	}
	t.Error("a group that was switched over no longer reads as one nothing has read a copy of back")
}
