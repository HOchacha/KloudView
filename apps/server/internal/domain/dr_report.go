package domain

import (
	"math"
	"time"
)

// What the drill report and the readiness report add to the records they are
// read from.
//
// Neither report works anything out twice. A failover drill's report is the
// failover record, a restore drill's is the drill record its host sent, and a
// readiness report is the daily DR sheets of a period. What is here is what a
// document that is handed over needs on top: the target it was held against as
// that target stood then, which parts of a recovery were rehearsed and which
// were not, and when the next one falls due.
//
// Three answers are kept apart everywhere below. Something that was measured
// carries a number, zero included. Something that was not measured carries no
// number. And something nobody can say -- a step that was sent and never
// answered -- carries a state of its own, because a reader who takes "not
// known" for "did not happen" stops looking at the host they must go and read.

// RecoveryTarget is what a group had signed up to at one moment.
//
// It is copied onto a run, a restore drill and a verdict when each is written.
// Without the copy a report of last year's drill would be held against this
// year's figures, and would change the day somebody edited the group.
type RecoveryTarget struct {
	GroupName      string    `json:"groupName"`
	ProfileID      string    `json:"profileId"`
	ProfileVersion int       `json:"profileVersion"`
	Tier           string    `json:"tier,omitempty"`
	RTOMinutes     *int      `json:"rtoMinutes"`
	RPOMinutes     *int      `json:"rpoMinutes"`
	RecordedAt     time.Time `json:"recordedAt"`
}

// TargetOf is a group's target as it reads now.
func TargetOf(group ProtectionGroup, at time.Time) RecoveryTarget {
	return RecoveryTarget{
		GroupName: group.Name, ProfileID: group.ProfileID, ProfileVersion: group.ProfileVersion,
		Tier: group.Tier, RTOMinutes: group.RTOMinutes, RPOMinutes: group.RPOMinutes, RecordedAt: at,
	}
}

// On is the group with this target in place of the one it has now.
func (t RecoveryTarget) On(group ProtectionGroup) ProtectionGroup {
	group.Name, group.ProfileID, group.ProfileVersion = t.GroupName, t.ProfileID, t.ProfileVersion
	group.Tier, group.RTOMinutes, group.RPOMinutes = t.Tier, t.RTOMinutes, t.RPOMinutes
	return group
}

// SameFigures reports whether two targets commit a group to the same thing.
func (t RecoveryTarget) SameFigures(other RecoveryTarget) bool {
	same := func(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return t.ProfileID == other.ProfileID && t.ProfileVersion == other.ProfileVersion && t.Tier == other.Tier &&
		same(t.RTOMinutes, other.RTOMinutes) && same(t.RPOMinutes, other.RPOMinutes)
}

// TargetAccount is the target a report was held against: the group's own
// figures, and what the published document it follows says about them.
type TargetAccount struct {
	RecoveryTarget
	// Frozen is whether these are the figures as they stood when the record was
	// written. False is a record from before the copy was kept: the figures are
	// the group's current ones, and the report says so.
	Frozen       bool   `json:"frozen"`
	ProfileKnown bool   `json:"profileKnown"`
	ProfileName  string `json:"profileName,omitempty"`
	Document     string `json:"document,omitempty"`
	// Severity says whether the document obliges its figures or proposes them.
	Severity CriteriaSeverity `json:"severity,omitempty"`
	// RTO and RPO are what the document says for this group's tier. Both are
	// absent where the group names no tier the profile has, which is not the
	// same as a tier the document names no figure for.
	RTO *CriteriaTarget `json:"rto,omitempty"`
	RPO *CriteriaTarget `json:"rpo,omitempty"`
}

// AccountForTarget is the target a record is held against, and the group with
// that target on it. A record that kept no copy is held against the group as it
// reads now.
func AccountForTarget(group ProtectionGroup, kept *RecoveryTarget, now time.Time) (TargetAccount, ProtectionGroup) {
	account := TargetAccount{RecoveryTarget: TargetOf(group, now)}
	if kept != nil {
		account.RecoveryTarget, account.Frozen = *kept, true
		group = kept.On(group)
	}
	profile, known := Profile(group.ProfileID, group.ProfileVersion)
	if !known {
		return account, group
	}
	account.ProfileKnown, account.ProfileName = true, profile.Name
	account.Document, account.Severity = profile.Document, profile.Severity
	if tier, ok := profile.Tier(group.Tier); ok {
		account.RTO, account.RPO = &tier.RTO, &tier.RPO
	}
	return account, group
}

// The states one part of a rehearsal can be in.
const (
	// PartDone is carried out, and a record says so.
	PartDone = "done"
	// PartAttested is settled on people's word, with at least one server that
	// nothing measured.
	PartAttested = "attested"
	// PartFailed was tried and did not work.
	PartFailed = "failed"
	// PartUnknown was sent and never answered. It is never "did not happen".
	PartUnknown = "unknown"
	// PartNotRun was in the procedure and was not carried out.
	PartNotRun = "not-run"
	// PartNotIncluded was never part of this drill.
	PartNotIncluded = "not-included"
)

// RehearsedPart is one part of a recovery, and whether this drill rehearsed it.
type RehearsedPart struct {
	Code  string     `json:"code"`
	State string     `json:"state"`
	At    *time.Time `json:"at,omitempty"`
}

// NotRehearsedByAnyDrill is what no drill recorded here can show, whatever its
// result. The list is this product's own.
var NotRehearsedByAnyDrill = []string{"people", "customers", "authority-report"}

// stepUnanswered reports whether a step was sent and nothing ever said what it
// did. A run stopped while a step was out leaves it like this too: stopping a
// run does not call back what a host has already been asked to do.
func stepUnanswered(step RunbookRunStep) bool {
	switch step.Status {
	case RunStepUnknown, RunStepRunning, RunStepDispatched:
		return true
	case RunStepStopped:
		return step.StartedAt != nil
	}
	return false
}

// rehearsedSteps is one part read off every step that carries it out. The worst
// answer stands, and an unanswered step is worse than a failed one: a failure
// is at least known.
func rehearsedSteps(run RunbookRun, code, operation string) RehearsedPart {
	part := RehearsedPart{Code: code, State: PartNotIncluded}
	rank := map[string]int{PartNotIncluded: 0, PartDone: 1, PartNotRun: 2, PartFailed: 3, PartUnknown: 4}
	for _, step := range run.Steps {
		if step.Operation != operation {
			continue
		}
		state := PartNotRun
		switch {
		case stepUnanswered(step):
			state = PartUnknown
		case step.Status == RunStepSucceeded:
			state = PartDone
		case step.Status == RunStepFailed:
			state = PartFailed
		}
		if rank[state] > rank[part.State] {
			part.State = state
		}
		if state == PartDone {
			part.At = step.FinishedAt
		}
	}
	if part.State != PartDone {
		part.At = nil
	}
	return part
}

// rehearsedParts is what one switch rehearsed, in the order a recovery goes.
// The way home is a run of its own and is added by whoever holds the others.
func rehearsedParts(record FailoverRecord, run RunbookRun) []RehearsedPart {
	people := RehearsedPart{Code: "two-people", State: PartNotRun}
	if record.TwoPeople {
		people.State, people.At = PartDone, record.Timing.ApprovedAt
	}
	fence := RehearsedPart{Code: "old-side-stopped", State: PartNotIncluded}
	switch {
	case len(record.Fences) == 0:
	case len(record.Unsettled) > 0:
		fence.State = PartNotRun
		for _, step := range run.Steps {
			if step.Index < len(run.Procedure) && FenceProvingStep(run.Procedure[step.Index]) && stepUnanswered(step) {
				fence.State = PartUnknown
			}
		}
	case record.Attested > 0:
		fence.State = PartAttested
	default:
		fence.State, fence.At = PartDone, record.Timing.FirstFenceAt
	}
	return []RehearsedPart{
		people, fence,
		rehearsedSteps(run, "position-read", ServerStepStandbyPosition),
		rehearsedSteps(run, "promoted", "postgres.promote"),
		rehearsedSteps(run, "traffic-moved", ServerStepTrafficSwitch),
		rehearsedSteps(run, "service-proven", ServerStepServiceProve),
	}
}

// WayBackPart is whether the group came home from one switch, by the runs known
// so far. A switch that is itself the way home has none.
func WayBackPart(switched FailoverDrillRecord) RehearsedPart {
	part := RehearsedPart{Code: "way-back", State: PartNotRun}
	switch {
	case switched.Kind == PlanFailback:
		part.State = PartNotIncluded
	case switched.WayBack == nil:
	case switched.WayBack.Succeeded:
		part.State, part.At = PartDone, switched.WayBack.FinishedAt
	default:
		part.State = PartFailed
	}
	return part
}

// The codes a due date carries where no document asks for the drill of this
// group, so the date is this product's own.
const (
	DueSwitchoverOwnRule = "own-rule.switchover-drill"
	DueRestoreDrill      = "restore-drill"
)

// SwitchoverDue is when a group's next real switch falls due, counted from the
// newest one that stood as a proof among the records given, as of one moment.
//
// A failback is not counted. What both documents ask for is a switch to the
// recovery centre -- "재해복구센터로 실제 전환하는" -- and the way home is the
// other direction. Counting it moved the due date later by however long the
// rebuild took.
//
// Nor is a real failover. The rule asks for a drill ("재해복구전환훈련"), and the
// record of a real one already says it is not reported as the year's exercise.
// It still counts as evidence that the group can switch, which is the verdict's
// question and not this one.
func SwitchoverDue(profile CriteriaProfile, tier string, records []FailoverDrillRecord, asOf time.Time) ReadinessDue {
	due := ReadinessDue{Code: DueSwitchoverOwnRule, Every: "year", Overdue: true,
		Text:  "Switch this group over for real at least once a year. No document this group follows asks it of this group.",
		Basis: []ReadinessBasis{productRule()}}
	if requirement, asked := FailoverDrillObligation(profile, tier); asked {
		due.Code, due.Every, due.Text = requirement.Code, requirement.Every, requirement.Text
		due.Basis = []ReadinessBasis{{Document: requirement.Source.Document, Article: requirement.Source.Article}}
	}
	out := make([]FailoverDrillRecord, 0, len(records))
	for _, record := range records {
		if record.Drill && record.Kind != PlanFailback && !record.DeclaredAt.IsZero() {
			out = append(out, record)
		}
	}
	// With nothing that stood there is no date to count a year from. The
	// obligation is open rather than overdue on some invented day.
	if stood, found := NewestStandingFailoverDrill(out); found {
		due.from(stood.DeclaredAt, stood.DeclaredAt.AddDate(1, 0, 0), asOf)
	}
	return due
}

// RestoreDrillDue is when a group's next restore drill falls due, counted from
// the newest one that worked, as of one moment.
func RestoreDrillDue(records []DrillRecord, asOf time.Time) ReadinessDue {
	due := ReadinessDue{Code: DueRestoreDrill, Every: "month", Overdue: true,
		Text:  "Restore a backup of this group and check it, at least monthly.",
		Basis: []ReadinessBasis{{Document: documentNIST209, Article: "DP-SS-R3(b)"}, productRule()}}
	if passed, found := NewestPassedDrill(records); found {
		at := drillAt(passed)
		due.from(at, at.AddDate(0, 0, ReadinessDrillCurrentDays), asOf)
	}
	return due
}

func (d *ReadinessDue) from(last, next, asOf time.Time) {
	left := int(math.Floor(next.Sub(asOf).Hours() / 24))
	d.LastAt, d.DueAt, d.DaysLeft, d.Overdue = &last, &next, &left, asOf.After(next)
}

// RestoreDrillReport is one restore drill as it is handed over.
type RestoreDrillReport struct {
	Drill  DrillRecord     `json:"drill"`
	Passed bool            `json:"passed"`
	Target TargetAccount   `json:"target"`
	Parts  []RehearsedPart `json:"parts"`
	Never  []string        `json:"notRehearsed"`

	// RestoreSeconds is the restore and the database recovery after it, which
	// is all this drill measured of a recovery. Absent where the restore was
	// never timed, and RecoverTimed says whether the second half is in it: a
	// stage nobody timed is not a stage that took no time.
	RestoreSeconds *int  `json:"restoreSeconds,omitempty"`
	RecoverTimed   bool  `json:"recoverTimed"`
	OverRTO        *bool `json:"overRto,omitempty"`
	OverCeiling    *bool `json:"overCeiling,omitempty"`

	// PointBehindSeconds is how far before the start of this drill the moment
	// the restored copy reached was: what would have been lost had this copy
	// been the only thing left when the drill began. LossUnmeasured says why
	// there is no figure.
	PointBehindSeconds *int   `json:"pointBehindSeconds,omitempty"`
	LossUnmeasured     string `json:"lossUnmeasured,omitempty"`
	WithinRPO          *bool  `json:"withinRpo,omitempty"`
	WithinPointCeiling *bool  `json:"withinPointCeiling,omitempty"`

	NextDue     ReadinessDue `json:"-"`
	GeneratedAt time.Time    `json:"generatedAt,omitzero"`
}

// Why a restore drill gives no recovery point.
const (
	LossNoMoment    = "no-moment"
	LossClockAhead  = "clock-ahead"
	LossNotRestored = "not-restored"
)

// BuildRestoreDrillReport is the report of one drill. upTo is every drill of
// the group up to and including this one, for the date the next falls due.
func BuildRestoreDrillReport(drill DrillRecord, group ProtectionGroup, upTo []DrillRecord, now time.Time) RestoreDrillReport {
	account, group := AccountForTarget(group, drill.Target, now)
	report := RestoreDrillReport{
		Drill: drill, Passed: drill.Passed(), Target: account, Parts: restoreParts(drill),
		Never:   append([]string{"switchover", "traffic"}, NotRehearsedByAnyDrill...),
		NextDue: RestoreDrillDue(upTo, now), GeneratedAt: now,
	}
	// A stage that failed is timed too, up to the moment it gave up, and that
	// is not how long a recovery takes.
	_, timed := drill.Seconds["restore"]
	_, report.RecoverTimed = drill.Seconds["recover"]
	cameBack := restoreState(drill) == PartDone && !(drill.Status == DrillFailed && drill.Stage == "recover")
	if timed && cameBack {
		seconds := int(math.Round(drill.MeasuredSeconds()))
		report.RestoreSeconds = &seconds
		report.OverRTO = over(seconds, group.RTOMinutes)
		if account.RTO != nil {
			report.OverCeiling = over(seconds, account.RTO.MaxMinutes)
		}
	}
	switch {
	case drill.PointAt == nil && restoreState(drill) != PartDone:
		report.LossUnmeasured = LossNotRestored
	case drill.PointAt == nil:
		report.LossUnmeasured = LossNoMoment
	case drill.PointAt.After(drill.StartedAt):
		// The database's clock and the host's disagree, so the distance
		// between the two is not a length of time anybody lost.
		report.LossUnmeasured = LossClockAhead
	default:
		behind := int(math.Round(drill.StartedAt.Sub(*drill.PointAt).Seconds()))
		report.PointBehindSeconds = &behind
		report.WithinRPO = not(over(behind, group.RPOMinutes))
		if account.RPO != nil {
			report.WithinPointCeiling = not(over(behind, account.RPO.MaxMinutes))
		}
	}
	return report
}

func over(seconds int, limitMinutes *int) *bool {
	if limitMinutes == nil {
		return nil
	}
	past := seconds > *limitMinutes*60
	return &past
}

func not(value *bool) *bool {
	if value == nil {
		return nil
	}
	flipped := !*value
	return &flipped
}

// restoreState is whether the copy itself came back. The host files its own
// check for it, and a drill with neither the check nor an end is one nobody
// can speak for.
func restoreState(drill DrillRecord) string {
	for _, check := range drill.Checks {
		if check.Check == "restore-succeeded" {
			if check.Passed {
				return PartDone
			}
			return PartFailed
		}
	}
	switch {
	case drill.Status == DrillRunning:
		return PartUnknown
	case drill.Status == DrillRefused, drill.Stage == "prepare":
		return PartNotRun
	case drill.Passed():
		return PartDone
	case drill.Stage == "restore":
		return PartFailed
	}
	return PartUnknown
}

func restoreParts(drill DrillRecord) []RehearsedPart {
	checks := RehearsedPart{Code: "checks", State: PartNotRun}
	if len(drill.Checks) > 0 {
		checks.State = PartDone
		if len(drill.FailedChecks()) > 0 {
			checks.State = PartFailed
		}
	} else if drill.Status == DrillRunning {
		checks.State = PartUnknown
	}
	cleanup := RehearsedPart{Code: "cleanup", State: PartUnknown}
	switch {
	case drill.Cleanup == DrillCleanupRemoved:
		cleanup.State = PartDone
	case drill.Cleanup == DrillCleanupFailed:
		cleanup.State = PartFailed
	case drill.Status == DrillRefused:
		cleanup.State = PartNotRun
	}
	recoverySite := RehearsedPart{Code: "at-recovery-site", State: PartNotIncluded}
	if drill.OnRecoverySite {
		recoverySite.State = PartDone
	}
	return []RehearsedPart{{Code: "copy-restored", State: restoreState(drill)}, checks, recoverySite, cleanup}
}
