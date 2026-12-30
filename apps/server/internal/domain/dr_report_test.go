package domain

import (
	"testing"
	"time"
)

func financeRecord(run RunbookRun, declaration *DisasterDeclaration, group ProtectionGroup, kind string) FailoverRecord {
	group.ProfileID, group.ProfileVersion = ProfileFinance, 1
	profile, known := Profile(ProfileFinance, 1)
	return BuildFailoverRecord(RecordInput{
		Run: run, Declaration: declaration, Group: group, Kind: kind,
		Profile: profile, ProfileKnown: known, Now: planTime().Add(time.Hour),
	})
}

func partOf(t *testing.T, parts []RehearsedPart, code string) RehearsedPart {
	t.Helper()
	for _, part := range parts {
		if part.Code == code {
			return part
		}
	}
	t.Fatalf("no part %s in %+v", code, parts)
	return RehearsedPart{}
}

// The drill was held to thirty minutes. The group signs up to five hours the
// week after, and the drill's report still says thirty.
func TestARecordIsHeldToTheTargetTheGroupHadThen(t *testing.T) {
	run, declaration := recordRun(planTime())
	kept := TargetOf(ProtectionGroup{Name: "Ledger", ProfileID: ProfileFinance, ProfileVersion: 1, Tier: "core",
		RTOMinutes: planMinutes(30), RPOMinutes: planMinutes(5)}, planTime())
	now := ProtectionGroup{ID: "group-ledger", Name: "Renamed", Tier: "insurance-core", RTOMinutes: planMinutes(1), RPOMinutes: planMinutes(0)}

	run.Target = &kept
	record := financeRecord(run, &declaration, now, PlanFailover)
	if !record.Target.Frozen || *record.Timing.RTOMinutes != 30 || !*record.Timing.WithinRTO || !*record.WithinRPO {
		t.Fatalf("the record reads the group as it is now: %+v", record.Target)
	}
	if record.Ceiling.Text != "3시간 이내" || record.GroupName != "Ledger" {
		t.Fatalf("the ceiling and the name are today's: %q %q", record.Ceiling.Text, record.GroupName)
	}

	run.Target = nil
	old := financeRecord(run, &declaration, now, PlanFailover)
	if old.Target.Frozen || *old.Timing.RTOMinutes != 1 {
		t.Fatalf("a run that kept no target claims it did: %+v", old.Target)
	}
}

func TestTheLossIsHeldToThePublishedFigureWhereThereIsOne(t *testing.T) {
	run, declaration := recordRun(planTime())
	general, known := Profile(ProfileGeneral, 1)
	build := func(tier string) FailoverRecord {
		return BuildFailoverRecord(RecordInput{Run: run, Declaration: &declaration, Kind: PlanFailover,
			Group:   ProtectionGroup{ID: "g", ProfileID: ProfileGeneral, ProfileVersion: 1, Tier: tier},
			Profile: general, ProfileKnown: known, Now: planTime()})
	}
	// 별표 10 gives an A1 system a recovery point of nought, and this drill
	// measured eighteen seconds.
	if ceiling := build("a1").PointCeiling; ceiling == nil || ceiling.Met == nil || *ceiling.Met {
		t.Fatalf("eighteen seconds is inside a published nought: %+v", ceiling)
	}
	// It says "수 분" for A2 and gives no number to hold anything to.
	if ceiling := build("a2").PointCeiling; ceiling != nil {
		t.Fatalf("a figure was made up where the annex gives none: %+v", ceiling)
	}
}

func TestADrillCountsOnlyWhereItStands(t *testing.T) {
	codes := func(record FailoverRecord) map[string]string {
		found := map[string]string{}
		for _, obligation := range record.Obligations {
			found[obligation.Code] = obligation.ReasonCode
			if obligation.Counts != (obligation.ReasonCode == ObligationCounts) {
				t.Fatalf("%+v counts and gives another reason", obligation)
			}
		}
		return found
	}
	group := ProtectionGroup{ID: "group-ledger", Tier: "core"}
	run, declaration := recordRun(planTime())
	run.Drill = true
	good := codes(financeRecord(run, &declaration, group, PlanFailover))
	// 제24조제1항 lets the emergency drill include this one. That is not the
	// same as this one being it.
	if good["failover-drill"] != ObligationCounts || good["emergency-drill"] != ObligationMayInclude {
		t.Fatalf("a drill that stands: %v", good)
	}
	if home := codes(financeRecord(run, &declaration, group, PlanFailback)); home["failover-drill"] != ObligationWayHome {
		t.Fatalf("the way home counts as a switch to the recovery side: %v", home)
	}
	// Finished, and nothing ever confirmed the service.
	run.Steps[4].Status = RunStepUnknown
	if unproven := codes(financeRecord(run, &declaration, group, PlanFailover)); unproven["failover-drill"] != ObligationNotProven {
		t.Fatalf("a drill that proved nothing counts: %v", unproven)
	}
}

// Stopping a run does not call back what a host was already asked to do.
func TestAPromoteThatWasOutWhenTheRunStoppedIsNotOneThatNeverHappened(t *testing.T) {
	run, declaration := recordRun(planTime())
	run.Status = RunStopped
	run.Steps[3].Status, run.Steps[3].FinishedAt = RunStepStopped, nil
	run.Steps[4].Status, run.Steps[4].StartedAt, run.Steps[4].FinishedAt = RunStepStopped, nil, nil
	record := recordOf(run, &declaration)
	if !record.Timing.Unplaceable(TimingPromoted) || partOf(t, record.Parts, "promoted").State != PartUnknown {
		t.Fatalf("the promote reads as one that did not happen: %+v", record.Parts)
	}
	if record.Timing.Unplaceable(TimingProven) || partOf(t, record.Parts, "service-proven").State != PartNotRun {
		t.Fatalf("a step that was never sent reads as one nobody can speak for: %+v", record.Parts)
	}
	if partOf(t, record.Parts, "traffic-moved").State != PartNotIncluded {
		t.Fatalf("this run had no traffic step: %+v", record.Parts)
	}
}

func TestAttestedFencesAreNotReportedAsCarriedOut(t *testing.T) {
	run, declaration := recordRun(planTime())
	run.Procedure[1] = RunbookStep{Name: "Two people", Kind: RunStepServer, TargetID: oldPrimary, Operation: ServerStepFenceAttested}
	if part := partOf(t, recordOf(run, &declaration).Parts, "old-side-stopped"); part.State != PartAttested {
		t.Fatalf("two people's word reads %s", part.State)
	}
	run.Steps[1].Status = RunStepUnknown
	if part := partOf(t, recordOf(run, &declaration).Parts, "old-side-stopped"); part.State != PartUnknown {
		t.Fatalf("a fence nobody answered reads %s", part.State)
	}
}

// The way home is weeks later. It is not the switch the year is counted from.
func TestTheWayHomeDoesNotMoveTheDueDate(t *testing.T) {
	profile, _ := Profile(ProfileFinance, 1)
	out := planTime()
	switched, home := standingFailoverDrill(out), standingFailoverDrill(out.AddDate(0, 0, 21))
	home.RunID, home.Kind = "run-home", PlanFailback
	due := SwitchoverDue(profile, "core", []FailoverDrillRecord{switched, home}, out.AddDate(0, 6, 0))
	if due.DueAt == nil || !due.DueAt.Equal(out.AddDate(1, 0, 0)) || due.Overdue {
		t.Fatalf("due %v, want a year after the switch", due.DueAt)
	}
	if late := SwitchoverDue(profile, "core", []FailoverDrillRecord{switched}, out.AddDate(1, 0, 1)); !late.Overdue || *late.DaysLeft >= 0 {
		t.Fatalf("a day past the year is not overdue: %+v", late)
	}
}

// The record of a real failover says it is not the year's drill, so the date
// the next drill falls due must not move because of one.
func TestARealFailoverDoesNotMoveTheDueDate(t *testing.T) {
	profile, _ := Profile(ProfileFinance, 1)
	out := planTime()
	drill, real := standingFailoverDrill(out), standingFailoverDrill(out.AddDate(0, 5, 0))
	real.RunID, real.Drill = "run-real", false
	due := SwitchoverDue(profile, "core", []FailoverDrillRecord{drill, real}, out.AddDate(0, 6, 0))
	if due.DueAt == nil || !due.DueAt.Equal(out.AddDate(1, 0, 0)) {
		t.Fatalf("due %v, want a year after the drill", due.DueAt)
	}
}

func TestADueDateNoDocumentAsksForSaysItIsOurOwn(t *testing.T) {
	general, _ := Profile(ProfileGeneral, 1)
	due := SwitchoverDue(general, "a3", nil, planTime())
	if due.Code != DueSwitchoverOwnRule || len(due.Basis) != 1 || !due.Basis[0].ProductRule() || due.DueAt != nil || !due.Overdue {
		t.Fatalf("a tabletop grade was cited a real switch: %+v", due)
	}
}

func restoreReportOf(change func(*DrillRecord)) RestoreDrillReport {
	drill := drilled(planTime())
	drill.Checks = append(drill.Checks, DrillCheck{Check: "restore-succeeded", Passed: true, Detail: "it did"})
	at := drill.StartedAt.Add(-2 * time.Minute)
	drill.PointAt = &at
	drill.Seconds = map[string]float64{"restore": 600, "recover": 0}
	change(&drill)
	group := ProtectionGroup{ID: "g", Name: "Ledger", ProfileID: ProfileFinance, ProfileVersion: 1, Tier: "core",
		RTOMinutes: planMinutes(5), RPOMinutes: planMinutes(5)}
	return BuildRestoreDrillReport(drill, group, []DrillRecord{drill}, planTime())
}

func TestARestoreDrillKeepsUntimedUnknownAndNoughtApart(t *testing.T) {
	good := restoreReportOf(func(*DrillRecord) {})
	if *good.RestoreSeconds != 600 || !good.RecoverTimed || !*good.OverRTO || *good.OverCeiling {
		t.Fatalf("ten minutes against five and three hours: %+v", good)
	}
	if *good.PointBehindSeconds != 120 || !*good.WithinRPO || good.WithinPointCeiling != nil {
		t.Fatalf("two minutes lost against five, and no published figure: %+v", good)
	}
	if exact := restoreReportOf(func(d *DrillRecord) { d.PointAt = &d.StartedAt }); exact.PointBehindSeconds == nil || *exact.PointBehindSeconds != 0 {
		t.Fatalf("a measured nought is missing: %+v", exact)
	}
	for why, change := range map[string]func(*DrillRecord){
		LossNoMoment:   func(d *DrillRecord) { d.PointAt = nil },
		LossClockAhead: func(d *DrillRecord) { at := d.StartedAt.Add(time.Hour); d.PointAt = &at },
		LossNotRestored: func(d *DrillRecord) {
			d.PointAt, d.Status, d.Stage, d.Checks = nil, DrillFailed, "restore", nil
		},
	} {
		report := restoreReportOf(change)
		if report.PointBehindSeconds != nil || report.LossUnmeasured != why || report.WithinRPO != nil {
			t.Fatalf("%s: %+v", why, report)
		}
	}
	if untimed := restoreReportOf(func(d *DrillRecord) { d.Seconds = nil }); untimed.RestoreSeconds != nil || untimed.OverRTO != nil {
		t.Fatalf("a restore nobody timed took no time: %+v", untimed)
	}
}

// The host times a stage up to the moment it gives up, too.
func TestTheTimeAFailedRestoreTookIsNotARecoveryTime(t *testing.T) {
	report := restoreReportOf(func(d *DrillRecord) {
		d.Status, d.Stage, d.Checks = DrillFailed, "restore", nil
		d.Seconds = map[string]float64{"restore": 3}
	})
	if report.RestoreSeconds != nil {
		t.Fatalf("a restore that failed after three seconds measured a recovery of %d", *report.RestoreSeconds)
	}
	if partOf(t, report.Parts, "copy-restored").State != PartFailed {
		t.Fatalf("%+v", report.Parts)
	}
	running := restoreReportOf(func(d *DrillRecord) {
		d.Status, d.Checks, d.FinishedAt, d.Cleanup = DrillRunning, nil, nil, DrillCleanupPending
	})
	for _, code := range []string{"copy-restored", "checks", "cleanup"} {
		if partOf(t, running.Parts, code).State != PartUnknown {
			t.Fatalf("a host that never reported back reads %+v", running.Parts)
		}
	}
}
