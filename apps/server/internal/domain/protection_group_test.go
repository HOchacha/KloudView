package domain

import (
	"strings"
	"testing"
)

// findingCodes are the codes a group's findings carry, for a test to compare
// against what it expects.
func findingCodes(findings []CriteriaFinding) string {
	codes := make([]string, 0, len(findings))
	for _, finding := range findings {
		codes = append(codes, finding.Code)
	}
	return strings.Join(codes, ",")
}

func findingOf(t *testing.T, findings []CriteriaFinding, code string) CriteriaFinding {
	t.Helper()
	for _, finding := range findings {
		if finding.Code == code {
			return finding
		}
	}
	t.Fatalf("no %s finding among %s", code, findingCodes(findings))
	return CriteriaFinding{}
}

// financeGroup is a group a bank would write: a core function with both
// targets set and somewhere to recover to.
func financeGroup() ProtectionGroup {
	return ProtectionGroup{
		ID: "pg-1", Name: "Core banking", ProfileID: ProfileFinance, ProfileVersion: 1,
		Tier: "core", CoreBusinessFunction: true,
		PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
		RTOMinutes: minutes(120), RPOMinutes: minutes(5),
	}
}

// A group that meets everything its profile says is reported as meeting it,
// rather than as having nothing to say.
func TestAGroupInsideItsLimitsHasNothingAgainstIt(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	if findings := ProtectionFindings(financeGroup(), profile); len(findings) != 0 {
		t.Fatalf("a compliant group was flagged: %+v", findings)
	}
}

// The save is never blocked, so the answer has to name the article the group
// does not meet. This is the whole point of the model for a bank.
func TestALooserTargetNamesTheArticleItDoesNotMeet(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.RTOMinutes = minutes(4 * 60)

	finding := findingOf(t, ProtectionFindings(group, profile), FindingRTOOverLimit)
	if finding.Severity != SeverityRequirement {
		t.Fatalf("a regulation's limit is %q, want a requirement", finding.Severity)
	}
	if finding.Source.Article != "제23조제9항" || !strings.Contains(finding.Source.Document, "전자금융감독규정") {
		t.Fatalf("the finding cites %+v", finding.Source)
	}
	if finding.LimitMinutes == nil || *finding.LimitMinutes != 180 {
		t.Fatalf("the finding's limit is %v, want 180", finding.LimitMinutes)
	}
	if !strings.Contains(finding.Message, "4 hours") || !strings.Contains(finding.Message, "3 hours") {
		t.Fatalf("the message does not say what against what: %q", finding.Message)
	}
	// Exactly at the limit is inside it.
	group.RTOMinutes = minutes(180)
	if findings := ProtectionFindings(group, profile); len(findings) != 0 {
		t.Fatalf("a group exactly at the limit was flagged: %+v", findings)
	}
}

// 제23조제9항 gives insurers 24 hours for the same core function. The same
// target is a breach for a bank and compliant for an insurer, which is the
// only thing separating the two tiers.
func TestAnInsurerHasADayWhereOtherFinanceCompaniesHaveThreeHours(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.RTOMinutes = minutes(8 * 60)

	bank := ProtectionFindings(group, profile)
	if finding := findingOf(t, bank, FindingRTOOverLimit); *finding.LimitMinutes != 180 {
		t.Fatalf("a bank's limit is %d", *finding.LimitMinutes)
	}
	group.Tier = "insurance-core"
	if findings := ProtectionFindings(group, profile); len(findings) != 0 {
		t.Fatalf("an insurer's 8-hour core function was flagged: %+v", findings)
	}
	// And an insurer past 24 hours is flagged against the same article.
	group.RTOMinutes = minutes(36 * 60)
	if finding := findingOf(t, ProtectionFindings(group, profile), FindingRTOOverLimit); *finding.LimitMinutes != 1440 {
		t.Fatalf("an insurer's limit is %d, want 1440", *finding.LimitMinutes)
	}
}

// The regulation names no recovery point, so the group is asked for one and
// told that the silence is the document's, not an obligation it failed.
func TestAMissingRecoveryPointIsAskedForWithoutInventingAnArticle(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.RPOMinutes = nil

	finding := findingOf(t, ProtectionFindings(group, profile), FindingRPORequired)
	if finding.Severity != SeveritySuggestion {
		t.Fatalf("asking for a figure the document does not set is %q, want a suggestion", finding.Severity)
	}
	if finding.Source.Article != "" {
		t.Fatalf("the finding cites %q for a recovery point 전자금융감독규정 never names", finding.Source.Article)
	}
	if !strings.Contains(finding.Message, "your own") {
		t.Fatalf("the message does not say whose figure it has to be: %q", finding.Message)
	}
	// A recovery point of zero is an answer, not a missing one.
	group.RPOMinutes = minutes(0)
	if findings := ProtectionFindings(group, profile); len(findings) != 0 {
		t.Fatalf("continuous replication was read as no answer: %+v", findings)
	}
}

// 별표 10 says "수 분" for A2 and A3 and gives no number, so the operator is
// asked for one and the annex is quoted as the proposal it is.
func TestTheAnnexSaysMinutesWithoutANumberSoTheOperatorIsAsked(t *testing.T) {
	profile, _ := LatestProfile(ProfileGeneral)
	group := ProtectionGroup{
		ProfileID: ProfileGeneral, ProfileVersion: 1, Tier: "a2",
		PrimarySiteID: "site-seoul", RTOMinutes: minutes(300),
	}
	finding := findingOf(t, ProtectionFindings(group, profile), FindingRPORequired)
	if finding.Severity != SeveritySuggestion {
		t.Fatalf("the annex's proposal is %q, want a suggestion", finding.Severity)
	}
	if finding.Source.Article != "별표 10" || !strings.Contains(finding.Message, "수 분") {
		t.Fatalf("the finding does not quote the annex: %+v", finding)
	}
	// A2's recovery time band tops out at 12 hours, and looser than that is a
	// difference from the grade the group claims, never a breach.
	group.RTOMinutes, group.RPOMinutes = minutes(20*60), minutes(10)
	over := findingOf(t, ProtectionFindings(group, profile), FindingRTOOverLimit)
	if over.Severity != SeveritySuggestion {
		t.Fatalf("the public-sector annex flagged %q, want a suggestion", over.Severity)
	}
	if *over.LimitMinutes != 720 {
		t.Fatalf("A2's band tops out at %d, want 720", *over.LimitMinutes)
	}
}

// A1's recovery point is 0, so any figure above it differs from the grade.
func TestTheTopGradeAsksForContinuousReplication(t *testing.T) {
	profile, _ := LatestProfile(ProfileGeneral)
	group := ProtectionGroup{
		ProfileID: ProfileGeneral, ProfileVersion: 1, Tier: "a1",
		PrimarySiteID: "site-seoul", RTOMinutes: minutes(30), RPOMinutes: minutes(5),
	}
	finding := findingOf(t, ProtectionFindings(group, profile), FindingRPOOverLimit)
	if *finding.LimitMinutes != 0 || finding.Severity != SeveritySuggestion {
		t.Fatalf("A1's recovery point finding is %+v", finding)
	}
	group.RPOMinutes = minutes(0)
	if findings := ProtectionFindings(group, profile); len(findings) != 0 {
		t.Fatalf("an A1 group meeting the grade was flagged: %+v", findings)
	}
}

// 제23조제9항 obliges a recovery target time for every business, so a finance
// group with none is told which article wants it.
func TestAFinanceGroupWithNoRecoveryTimeIsToldWhichArticleWantsOne(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.Tier, group.CoreBusinessFunction = "other", false
	group.RTOMinutes = nil

	finding := findingOf(t, ProtectionFindings(group, profile), FindingRTORequired)
	if finding.Severity != SeverityRequirement || finding.Source.Article != "제23조제9항" {
		t.Fatalf("a missing recovery target time is %+v", finding)
	}
	// With a figure of its own, an ordinary business has no limit to breach.
	group.RTOMinutes = minutes(30 * 24 * 60)
	if codes := findingCodes(ProtectionFindings(group, profile)); codes != "" {
		t.Fatalf("an ordinary business with a long target was flagged %s", codes)
	}
}

// The limit in 제23조제9항 is about 핵심업무, so the marking and the tier have
// to agree before it can be applied at all.
func TestACoreMarkingAndACoreTierHaveToAgree(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.Tier = "other"

	finding := findingOf(t, ProtectionFindings(group, profile), FindingCoreTierMismatch)
	if finding.Severity != SeverityRequirement || finding.Source.Article != "제23조제9항" {
		t.Fatalf("a disagreeing core marking is %+v", finding)
	}
	if !strings.Contains(finding.Message, "Other business") {
		t.Fatalf("the message does not name the tier: %q", finding.Message)
	}
	// And the other way round: a core tier on a group nobody marked core.
	group.Tier, group.CoreBusinessFunction = "core", false
	if finding := findingOf(t, ProtectionFindings(group, profile), FindingCoreTierMismatch); finding.Code == "" {
		t.Fatal("a core tier on an unmarked group was not reported")
	}
}

// 제23조제8항 obliges a recovery centre away from the main one, so a finance
// group with nowhere to go is told so, and is still saved.
func TestAFinanceGroupWithNoRecoverySiteIsToldAboutArticle23Clause8(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := financeGroup()
	group.RecoverySiteID = ""

	finding := findingOf(t, ProtectionFindings(group, profile), FindingRecoverySiteRequired)
	if finding.Severity != SeverityRequirement || finding.Source.Article != "제23조제8항" {
		t.Fatalf("a missing recovery site is %+v", finding)
	}
	// The public-sector annex obliges no such centre, so it reports nothing.
	general, _ := LatestProfile(ProfileGeneral)
	open := ProtectionGroup{
		ProfileID: ProfileGeneral, ProfileVersion: 1, Tier: "a4",
		PrimarySiteID: "site-seoul", RTOMinutes: minutes(60), RPOMinutes: minutes(1440),
	}
	if codes := findingCodes(ProtectionFindings(open, general)); codes != "" {
		t.Fatalf("a public-sector group with no recovery site was flagged %s", codes)
	}
}

// A group on a profile that has tiers and named none is read against nothing,
// and says so rather than passing by default.
func TestAGroupWithNoTierIsToldItsFiguresRestOnNothing(t *testing.T) {
	profile, _ := LatestProfile(ProfileGeneral)
	group := ProtectionGroup{ProfileID: ProfileGeneral, ProfileVersion: 1, RTOMinutes: minutes(60), RPOMinutes: minutes(5)}
	if codes := findingCodes(ProtectionFindings(group, profile)); codes != FindingTierRequired {
		t.Fatalf("a group with no tier is flagged %s, want %s alone", codes, FindingTierRequired)
	}
	finance, _ := LatestProfile(ProfileFinance)
	group = ProtectionGroup{ProfileID: ProfileFinance, ProfileVersion: 1}
	// On the regulation, no tier and no recovery time are two separate things
	// to answer, and both are named.
	if codes := findingCodes(ProtectionFindings(group, finance)); codes != FindingRTORequired+","+FindingTierRequired {
		t.Fatalf("a finance group with nothing filled in is flagged %s", codes)
	}
}

// Findings come back in a fixed order, so a console and a test read the same
// list twice running.
func TestFindingsAreOrderedByCode(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	group := ProtectionGroup{ProfileID: ProfileFinance, ProfileVersion: 1, Tier: "core", CoreBusinessFunction: false}
	codes := findingCodes(ProtectionFindings(group, profile))
	want := strings.Join([]string{FindingCoreTierMismatch, FindingRecoverySiteRequired, FindingRPORequired, FindingRTORequired}, ",")
	if codes != want {
		t.Fatalf("findings are %s, want %s", codes, want)
	}
}

// The API's own words for a duration, which the console does not reuse.
func TestADurationReadsAsAPersonWritesIt(t *testing.T) {
	for minutes, want := range map[int]string{
		0: "0 minutes", 1: "1 minute", 45: "45 minutes", 60: "1 hour", 180: "3 hours",
		1440: "1 day", 2880: "2 days", 30240: "21 days", 90: "90 minutes",
	} {
		if got := Duration(minutes); got != want {
			t.Fatalf("%d minutes reads as %q, want %q", minutes, got, want)
		}
	}
}

// A membership is keyed the way an operator's decision about the same service
// is, so the two are never looked up differently.
func TestAMembershipAndADecisionShareTheirKey(t *testing.T) {
	if ProtectionMemberKey("node-a", "postgresql.service") != ServiceDecisionKey("node-a", "postgresql.service") {
		t.Fatal("a membership and a decision about one service are keyed differently")
	}
}

// Only the kinds an agent report can carry expect evidence; what an operator
// keeps outside this product is recorded and never waited on.
func TestOnlyAReportedKindExpectsEvidence(t *testing.T) {
	for _, kind := range ProtectionSourceKinds {
		if !kind.Valid() {
			t.Fatalf("%s is listed and not valid", kind)
		}
		if kind.ReportsEvidence() != (kind != SourceOther) {
			t.Fatalf("%s expects evidence: %v", kind, kind.ReportsEvidence())
		}
	}
	if ProtectionSourceKind("rsync").Valid() {
		t.Fatal("an unknown source kind is valid")
	}
}
