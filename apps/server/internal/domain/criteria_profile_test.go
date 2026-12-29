package domain

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Every figure in the built-in profiles is quoted from a published document.
// These tests are the check that each one still says what that document says,
// and that nothing was added to either.

func minutes(value int) *int { return &value }

// show writes an optional figure for a failure message, because a nil pointer
// and an address are both unreadable in one.
func show(value *int) string {
	if value == nil {
		return "unset"
	}
	return strconv.Itoa(*value)
}

// 전자금융감독규정 제23조제9항: 핵심업무의 복구목표시간은 3시간 이내로 하되,
// 「보험업법」에 의한 보험회사의 핵심업무의 경우에는 24시간 이내로 한다.
func TestTheFinanceProfileQuotesTheRecoveryTimeLimitsOfArticle23(t *testing.T) {
	profile, ok := LatestProfile(ProfileFinance)
	if !ok {
		t.Fatal("no finance profile")
	}
	if profile.Severity != SeverityRequirement {
		t.Fatalf("the finance profile is %q, want a requirement: it is a regulation", profile.Severity)
	}
	core, ok := profile.Tier("core")
	if !ok {
		t.Fatal("the finance profile has no core tier")
	}
	if core.RTO.MaxMinutes == nil || *core.RTO.MaxMinutes != 180 {
		t.Fatalf("a core function's recovery time limit is %s, want 180 minutes", show(core.RTO.MaxMinutes))
	}
	if core.RTO.Source.Article != "제23조제9항" {
		t.Fatalf("the limit cites %q, want 제23조제9항", core.RTO.Source.Article)
	}
	insurance, ok := profile.Tier("insurance-core")
	if !ok {
		t.Fatal("the finance profile has no insurance core tier")
	}
	if insurance.RTO.MaxMinutes == nil || *insurance.RTO.MaxMinutes != 1440 {
		t.Fatalf("an insurer's core function limit is %s, want 1440 minutes", show(insurance.RTO.MaxMinutes))
	}
	// Both are core tiers; "other business" is not.
	if !core.ForCoreBusiness || !insurance.ForCoreBusiness {
		t.Fatal("a core tier is not marked as one")
	}
	other, ok := profile.Tier("other")
	if !ok || other.ForCoreBusiness {
		t.Fatalf("the other-business tier is %+v (found %v)", other, ok)
	}
	// 제23조제9항 obliges a recovery target time for every business and gives a
	// number for none but the core ones.
	if other.RTO.MaxMinutes != nil || other.RTO.Minutes != nil {
		t.Fatalf("the other-business tier invents a figure: %+v", other.RTO)
	}
	if !profile.RTORequired {
		t.Fatal("제23조제9항 obliges a recovery target time, so one is required")
	}
}

// The regulation sets no recovery point anywhere. A profile claiming one would
// be inventing an obligation, so every finance tier says the document is
// silent and cites no article for it.
func TestTheFinanceProfileClaimsNoRecoveryPointFigure(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	for _, tier := range profile.Tiers {
		if tier.RPO.Minutes != nil || tier.RPO.MaxMinutes != nil || tier.RPO.MinMinutes != nil {
			t.Fatalf("tier %s carries a recovery point figure the regulation does not give: %+v", tier.Name, tier.RPO)
		}
		if tier.RPO.Source.Article != "" {
			t.Fatalf("tier %s cites %q for a recovery point the regulation never names", tier.Name, tier.RPO.Source.Article)
		}
	}
}

// 제23조제10항, 제24조제1항 and 제13조제1항: the obligations that are not numbers.
func TestTheFinanceProfileCarriesItsDrillsAndItsBackupObligations(t *testing.T) {
	profile, _ := LatestProfile(ProfileFinance)
	want := map[string]struct{ every, article string }{
		"failover-drill":      {"year", "제23조제10항"},
		"emergency-drill":     {"year", "제24조제1항"},
		"remote-backup":       {"", "제13조제1항제6호"},
		"backup-verification": {"", "제13조제1항제7호"},
		"recovery-centre":     {"", "제23조제8항"},
	}
	if len(profile.Requirements) != len(want) {
		t.Fatalf("the finance profile carries %d requirements, want %d", len(profile.Requirements), len(want))
	}
	for _, requirement := range profile.Requirements {
		expected, ok := want[requirement.Code]
		if !ok {
			t.Fatalf("unexpected requirement %q", requirement.Code)
		}
		if requirement.Every != expected.every || requirement.Source.Article != expected.article {
			t.Fatalf("requirement %s is every %q from %q, want every %q from %q",
				requirement.Code, requirement.Every, requirement.Source.Article, expected.every, expected.article)
		}
		if requirement.Text == "" {
			t.Fatalf("requirement %s has no text", requirement.Code)
		}
	}
	// The regulation is cited as the people who comply with it cite it.
	if !strings.Contains(profile.Document, "제2026-56호") {
		t.Fatalf("the finance document is %q, want the notice number in it", profile.Document)
	}
}

// 행정안전부고시 별표 10: A1 RTO 실시간~1시간 內 / RPO 0, A2 3~12시간 / 수 분,
// A3 1~5일 / 수 분, A4 3주 內 / 1~7일. Each target is filled in with the
// tightest number its source names and carries the range as the annex writes it.
func TestTheGeneralProfileProposesTheTiersOfAnnex10(t *testing.T) {
	profile, ok := LatestProfile(ProfileGeneral)
	if !ok {
		t.Fatal("no general profile")
	}
	if profile.Severity != SeveritySuggestion {
		t.Fatalf("the general profile is %q, want a suggestion: the annex is a proposal", profile.Severity)
	}
	// The 고시 obliges a recovery system by grade but names no recovery centre
	// at a distance the way the finance regulation does.
	if profile.RecoverySiteSource.Article != "" {
		t.Fatalf("the general profile obliges a recovery site from %q, which 별표 10 does not", profile.RecoverySiteSource.Article)
	}
	cases := []struct {
		tier                    string
		rto, rtoMin, rtoMax     *int
		rpo, rpoMin, rpoMax     *int
		rtoText, rpoText, build string
	}{
		// A1's build carries 별표 10's own allowance: a console that showed
		// only Active-Active would read as an obligation the annex does not
		// make.
		{"a1", minutes(60), nil, minutes(60), minutes(0), nil, minutes(0), "실시간~1시간 內", "0(실시간)",
			"Active-Active (재해복구 목표를 충족하면 Active-Standby 가능)"},
		{"a2", minutes(180), minutes(180), minutes(720), nil, nil, nil, "3~12시간 內", "수 분", "Active-Standby"},
		{"a3", minutes(1440), minutes(1440), minutes(7200), nil, nil, nil, "1~5일 內", "수 분", "스토리지 DR"},
		{"a4", minutes(30240), nil, minutes(30240), minutes(1440), minutes(1440), minutes(10080), "3주 內", "1~7일", "원격지 소산"},
	}
	if len(profile.Tiers) != len(cases) {
		t.Fatalf("the general profile has %d tiers, want %d", len(profile.Tiers), len(cases))
	}
	for _, want := range cases {
		tier, ok := profile.Tier(want.tier)
		if !ok {
			t.Fatalf("no tier %s", want.tier)
		}
		same := func(label string, got, expected *int) {
			t.Helper()
			switch {
			case got == nil && expected == nil:
			case got == nil || expected == nil:
				t.Fatalf("%s %s = %v, want %v", want.tier, label, got, expected)
			case *got != *expected:
				t.Fatalf("%s %s = %d, want %d", want.tier, label, *got, *expected)
			}
		}
		same("rto", tier.RTO.Minutes, want.rto)
		same("rto min", tier.RTO.MinMinutes, want.rtoMin)
		same("rto max", tier.RTO.MaxMinutes, want.rtoMax)
		same("rpo", tier.RPO.Minutes, want.rpo)
		same("rpo min", tier.RPO.MinMinutes, want.rpoMin)
		same("rpo max", tier.RPO.MaxMinutes, want.rpoMax)
		if tier.RTO.Text != want.rtoText || tier.RPO.Text != want.rpoText {
			t.Fatalf("%s reads %q / %q, want %q / %q", want.tier, tier.RTO.Text, tier.RPO.Text, want.rtoText, want.rpoText)
		}
		if tier.Approach != want.build {
			t.Fatalf("%s builds %q, want %q", want.tier, tier.Approach, want.build)
		}
		if tier.RTO.Source.Article != "별표 10" || tier.RPO.Source.Article != "별표 10" {
			t.Fatalf("%s cites %q / %q, want 별표 10", want.tier, tier.RTO.Source.Article, tier.RPO.Source.Article)
		}
		// No grade of the annex is about a core business function; that idea
		// belongs to the finance regulation.
		if tier.ForCoreBusiness {
			t.Fatalf("%s is marked a core tier, which 별표 10 does not say", want.tier)
		}
	}
}

// 행정안전부고시 별표 11. "수 분" and "분기" are the annex's words; the days a
// form fills in are this product's reading of them, and are stated as such in
// docs/api.md.
func TestTheGeneralProfileCarriesTheBackupTableOfAnnex11(t *testing.T) {
	profile, _ := LatestProfile(ProfileGeneral)
	want := []CriteriaBackup{
		{DataType: "OS data", Method: "full", Every: "quarterly", Keep: "half a year", KeepDays: 180},
		{DataType: "Database data", Method: "full", Every: "weekly", Keep: "4 weeks", KeepDays: 28},
		{DataType: "Database data", Method: "incremental", Every: "daily", Keep: "4 weeks", KeepDays: 28},
		{DataType: "File data", Method: "full", Every: "weekly", Keep: "4 weeks", KeepDays: 28},
		{DataType: "File data", Method: "incremental", Every: "daily", Keep: "4 weeks", KeepDays: 28},
		{DataType: "Virtual machine image", Method: "image", Every: "weekly", Keep: "4 weeks", KeepDays: 28},
		{DataType: "Container image and settings", Method: "image", Every: "daily or on change", Keep: "4 weeks", KeepDays: 28},
		{DataType: "Cloud management server", Method: "full", Every: "daily", Keep: "4 weeks", KeepDays: 28},
	}
	if len(profile.Backups) != len(want) {
		t.Fatalf("the general profile carries %d backup rows, want %d", len(profile.Backups), len(want))
	}
	for i, expected := range want {
		got := profile.Backups[i]
		expected.Source = CriteriaSource{Document: profile.Document, Article: "별표 11"}
		if got != expected {
			t.Fatalf("backup row %d = %+v, want %+v", i, got, expected)
		}
	}
	// The finance regulation's backup obligations are sentences, not a table:
	// 제13조 names no period, so none is invented for it.
	finance, _ := LatestProfile(ProfileFinance)
	if len(finance.Backups) != 0 {
		t.Fatalf("the finance profile carries a backup table 제13조 does not give: %+v", finance.Backups)
	}
}

// A customer's own policy is theirs. The profile exists so a group can say it
// follows one, and this product grades none of it.
func TestTheCustomProfileProposesAndChecksNothing(t *testing.T) {
	profile, ok := LatestProfile(ProfileCustom)
	if !ok {
		t.Fatal("no custom profile")
	}
	if profile.Severity != SeverityNone || len(profile.Tiers) != 0 || len(profile.Requirements) != 0 {
		t.Fatalf("the custom profile proposes something: %+v", profile)
	}
	group := ProtectionGroup{ProfileID: ProfileCustom, ProfileVersion: 1, Tier: "gold"}
	if findings := ProtectionFindings(group, profile); len(findings) != 0 {
		t.Fatalf("a group on its own policy was graded: %+v", findings)
	}
}

// A group pins a version, and a version nothing defines is not silently read
// as the newest.
func TestAProfileIsFoundByItsVersion(t *testing.T) {
	if _, ok := Profile(ProfileFinance, 1); !ok {
		t.Fatal("finance version 1 is not defined")
	}
	if _, ok := Profile(ProfileFinance, 2); ok {
		t.Fatal("finance version 2 is defined but this test was not updated")
	}
	if _, ok := Profile("nonesuch", 1); ok {
		t.Fatal("an unknown profile was found")
	}
	if ids := ProfileIDs(); strings.Join(ids, ",") != "finance,general,custom" {
		t.Fatalf("the profiles offered are %v", ids)
	}
}

// Every profile is readable as JSON by a console that has to draw it, and
// every figure carries the document it came from.
func TestEveryProfileFigureNamesItsDocument(t *testing.T) {
	for _, profile := range CriteriaProfiles {
		if profile.Document == "" || profile.Name == "" {
			t.Fatalf("profile %s has no name or document: %+v", profile.ID, profile)
		}
		for _, tier := range profile.Tiers {
			if tier.RTO.Source.Document != profile.Document || tier.RPO.Source.Document != profile.Document {
				t.Fatalf("%s tier %s cites another document", profile.ID, tier.Name)
			}
			if tier.Label == "" || tier.RTO.Text == "" || tier.RPO.Text == "" {
				t.Fatalf("%s tier %s has an unlabelled figure: %+v", profile.ID, tier.Name, tier)
			}
		}
		for _, requirement := range profile.Requirements {
			if requirement.Source.Article == "" {
				t.Fatalf("%s requirement %s obliges without an article", profile.ID, requirement.Code)
			}
		}
		if _, err := json.Marshal(profile); err != nil {
			t.Fatalf("profile %s does not marshal: %v", profile.ID, err)
		}
	}
}
