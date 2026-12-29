package domain

import "slices"

// A criteria profile is where a protection group's recovery targets come from.
// It is a table of what a published standard says, so the console can show an
// operator the article a number came from and a later phase can judge a group
// against the same table rather than against numbers typed from memory.
//
// Three things are kept apart here on purpose.
//
// A requirement is what a document obliges its readers to do, quoted with the
// article that obliges it. A suggestion is a figure a document proposes and
// leaves editable. And a target with no number is a target the document names
// without quantifying ("수 분"), which nothing here invents a number for: the
// operator is asked instead.
//
// Nothing in this file decides whether a group is ready. It says what the
// documents say, and ProtectionFindings says which of it a group does not
// meet.

// CriteriaSeverity is how a profile's figures bind the group that chose it.
type CriteriaSeverity string

const (
	// SeverityRequirement is a figure a document obliges. Missing it is
	// reported as the article it does not meet.
	SeverityRequirement CriteriaSeverity = "requirement"
	// SeveritySuggestion is a figure a document proposes. Missing it is
	// reported as a difference from the tier the group claims, never as a
	// breach.
	SeveritySuggestion CriteriaSeverity = "suggestion"
	// SeverityNone is a profile that proposes nothing, because the customer's
	// own policy is the standard.
	SeverityNone CriteriaSeverity = "none"
)

// CriteriaSource is where one figure or obligation is written down. Article is
// empty where the document says nothing on the point and the profile is saying
// so: a figure with no article is never presented as an obligation.
type CriteriaSource struct {
	Document string `json:"document"`
	Article  string `json:"article,omitempty"`
}

// CriteriaTarget is what a profile's tier says about one of RTO and RPO.
//
// Minutes is the figure a form fills in: the tightest number the source names,
// because every one of these documents asks its reader to recover as soon as
// they can. It is nil where the source names no number at all, and then the
// operator has to enter one. MinMinutes and MaxMinutes are the range the
// source gives, and Text is how the source itself writes it, so a console can
// show "3~12시간 內" beside the 180 minutes it filled in.
type CriteriaTarget struct {
	Minutes    *int           `json:"minutes,omitempty"`
	MinMinutes *int           `json:"minMinutes,omitempty"`
	MaxMinutes *int           `json:"maxMinutes,omitempty"`
	Text       string         `json:"text"`
	Source     CriteriaSource `json:"source"`
}

// CriteriaTier is one grade of a profile: the targets it proposes, and whether
// it is the grade a core business function takes.
type CriteriaTier struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// ForCoreBusiness marks the tier a core business function belongs in. A
	// group whose core marking and tier disagree is reported, because the
	// limit in 전자금융감독규정 제23조제9항 is about 핵심업무 and nothing else.
	ForCoreBusiness bool `json:"forCoreBusiness"`
	// Approach is the build the source pairs with this grade, from
	// 별표 10's 구축 방식 column. It is shown and never checked.
	Approach string         `json:"approach,omitempty"`
	RTO      CriteriaTarget `json:"rto"`
	RPO      CriteriaTarget `json:"rpo"`
}

// SeverityRequirement is an obligation of a profile that is not a number: a
// drill, a verification, a place to keep copies. Nothing here is checked in
// this phase; each is shown beside the group so an operator reads what the
// document asks of them.
type CriteriaRequirement struct {
	Code string `json:"code"`
	Text string `json:"text"`
	// Every is how often the obligation falls due, where it recurs.
	Every  string         `json:"every,omitempty"`
	Source CriteriaSource `json:"source"`
}

// CriteriaBackup is one row of a profile's backup policy table: what is copied,
// how, how often, and how long it is kept. KeepDays is the retention a form
// fills in, which is this product's reading of the source's words and not a
// figure the source gives in days; Keep is those words.
type CriteriaBackup struct {
	DataType string         `json:"dataType"`
	Method   string         `json:"method"`
	Every    string         `json:"every"`
	Keep     string         `json:"keep"`
	KeepDays int            `json:"keepDays"`
	Source   CriteriaSource `json:"source"`
}

// CriteriaProfile is one version of one profile. A group records the id and
// the version it was written with, and is read against that version for the
// rest of its life: a figure changing in a later version of a standard must
// never change what a group already signed up to without anyone saying so.
type CriteriaProfile struct {
	ID       string           `json:"id"`
	Version  int              `json:"version"`
	Name     string           `json:"name"`
	Document string           `json:"document"`
	Severity CriteriaSeverity `json:"severity"`
	// RTORequired is a profile whose document obliges its reader to set a
	// recovery target time at all, whatever the number.
	RTORequired bool `json:"rtoRequired"`
	// RecoverySiteSource is the article that obliges a recovery centre, where
	// the document has one. Empty for a profile that does not.
	RecoverySiteSource CriteriaSource `json:"recoverySiteSource,omitzero"`
	// TierSource is where the tiers themselves are written down, so a group
	// that named none can be told which article it is leaving unanswered.
	TierSource   CriteriaSource        `json:"tierSource,omitzero"`
	Tiers        []CriteriaTier        `json:"tiers"`
	Requirements []CriteriaRequirement `json:"requirements,omitempty"`
	Backups      []CriteriaBackup      `json:"backups,omitempty"`
}

// Tier is one of the profile's tiers by name.
func (p CriteriaProfile) Tier(name string) (CriteriaTier, bool) {
	for _, tier := range p.Tiers {
		if tier.Name == name {
			return tier, true
		}
	}
	return CriteriaTier{}, false
}

// Profile ids. A group names one of these and nothing else.
const (
	ProfileFinance = "finance"
	ProfileGeneral = "general"
	ProfileCustom  = "custom"
)

// Documents the built-in profiles quote, written as the people who have to
// comply with them cite them. They are shown as they are in both languages: a
// citation is not translated.
const (
	documentFinance = "전자금융감독규정 (금융위원회고시 제2026-56호, 시행 2026. 12. 17.)"
	documentGeneral = "행정기관 및 공공기관 정보시스템 안정성 고시 (행정안전부고시 제2026-23호, 시행 2026. 4. 13.)"
	documentCustom  = "The customer's own continuity policy"
)

// minutes of the durations the sources name, spelled out so the table below
// reads as the documents do.
const (
	oneHour         = 60
	threeHours      = 3 * 60
	twelveHours     = 12 * 60
	oneDay          = 24 * 60
	fiveDays        = 5 * 24 * 60
	sevenDays       = 7 * 24 * 60
	threeWeeks      = 21 * 24 * 60
	noMinutes   int = 0
)

func minutesOf(value int) *int { return &value }

// CriteriaProfiles is every version of every built-in profile, newest version
// last. Validation, the API, the console form and docs/api.md all read this
// table, so a figure lives in exactly one place.
//
// Every number here was taken from the text of the document it cites and
// nothing was added. Where a document names no number, the target carries none
// and the operator is asked for one.
var CriteriaProfiles = []CriteriaProfile{
	{
		ID:          ProfileFinance,
		Version:     1,
		Name:        "Finance (전자금융감독규정)",
		Document:    documentFinance,
		Severity:    SeverityRequirement,
		RTORequired: true,
		// 제23조제8항: the listed companies build and run a recovery centre a
		// distance away from the main centre. The article names no distance.
		RecoverySiteSource: CriteriaSource{Document: documentFinance, Article: "제23조제8항"},
		TierSource:         CriteriaSource{Document: documentFinance, Article: "제23조제9항"},
		Tiers: []CriteriaTier{
			{
				Name: "core", Label: "Core business function", ForCoreBusiness: true,
				// 제23조제9항: 핵심업무의 복구목표시간은 3시간 이내로 하되.
				RTO: CriteriaTarget{
					Minutes: minutesOf(threeHours), MaxMinutes: minutesOf(threeHours), Text: "3시간 이내",
					Source: CriteriaSource{Document: documentFinance, Article: "제23조제9항"},
				},
				// The regulation sets no recovery point anywhere, so this
				// carries no number and no article: it is the profile saying
				// the document is silent, not the document asking for a figure.
				RPO: CriteriaTarget{Text: "정한 바 없음", Source: CriteriaSource{Document: documentFinance}},
			},
			{
				Name: "insurance-core", Label: "Core business function of an insurance company", ForCoreBusiness: true,
				// 제23조제9항: 「보험업법」에 의한 보험회사의 핵심업무의 경우에는 24시간 이내로 한다.
				RTO: CriteriaTarget{
					Minutes: minutesOf(oneDay), MaxMinutes: minutesOf(oneDay), Text: "24시간 이내",
					Source: CriteriaSource{Document: documentFinance, Article: "제23조제9항"},
				},
				RPO: CriteriaTarget{Text: "정한 바 없음", Source: CriteriaSource{Document: documentFinance}},
			},
			{
				Name: "other", Label: "Other business",
				// 제23조제9항 also says a recovery target time is set for every
				// business, and gives a number for none but the core ones.
				RTO: CriteriaTarget{
					Text:   "업무별 복구목표시간",
					Source: CriteriaSource{Document: documentFinance, Article: "제23조제9항"},
				},
				RPO: CriteriaTarget{Text: "정한 바 없음", Source: CriteriaSource{Document: documentFinance}},
			},
		},
		Requirements: []CriteriaRequirement{
			{
				Code: "failover-drill", Every: "year",
				Text:   "Switch over to the recovery centre for real at least once a year.",
				Source: CriteriaSource{Document: documentFinance, Article: "제23조제10항"},
			},
			{
				Code: "emergency-drill", Every: "year",
				Text:   "Run an emergency response drill once a year and report the result to the Financial Services Commission.",
				Source: CriteriaSource{Document: documentFinance, Article: "제24조제1항"},
			},
			{
				Code:   "remote-backup",
				Text:   "Back up important data regularly by its importance, keep it at a remote safe place, and record what was backed up.",
				Source: CriteriaSource{Document: documentFinance, Article: "제13조제1항제6호"},
			},
			{
				Code:   "backup-verification",
				Text:   "Verify the main backed-up data regularly.",
				Source: CriteriaSource{Document: documentFinance, Article: "제13조제1항제7호"},
			},
			{
				Code:   "recovery-centre",
				Text:   "Run a recovery centre of adequate size and staffing, a distance away from the main centre.",
				Source: CriteriaSource{Document: documentFinance, Article: "제23조제8항"},
			},
		},
	},
	{
		ID:      ProfileGeneral,
		Version: 1,
		// The general recommended values, taken from 행정안전부고시. Private
		// companies choose this profile too, so it is not named for the public
		// sector. The version stays 1: a name is not a figure, and pinning
		// exists to protect the figures a group signed up to.
		Name:       "General recommended values (행정안전부고시)",
		Document:   documentGeneral,
		Severity:   SeveritySuggestion,
		TierSource: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
		Tiers: []CriteriaTier{
			{
				// 별표 10 allows Active-Standby here where it still meets the
				// grade, and a console showing only Active-Active would read
				// as an obligation the annex does not make.
				Name: "a1", Label: "A1", Approach: "Active-Active (재해복구 목표를 충족하면 Active-Standby 가능)",
				RTO: CriteriaTarget{
					Minutes: minutesOf(oneHour), MaxMinutes: minutesOf(oneHour), Text: "실시간~1시간 內",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
				RPO: CriteriaTarget{
					Minutes: minutesOf(noMinutes), MaxMinutes: minutesOf(noMinutes), Text: "0(실시간)",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
			},
			{
				Name: "a2", Label: "A2", Approach: "Active-Standby",
				RTO: CriteriaTarget{
					Minutes: minutesOf(threeHours), MinMinutes: minutesOf(threeHours), MaxMinutes: minutesOf(twelveHours), Text: "3~12시간 內",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
				// 수 분: the annex names minutes without saying how many.
				RPO: CriteriaTarget{Text: "수 분", Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"}},
			},
			{
				Name: "a3", Label: "A3", Approach: "스토리지 DR",
				RTO: CriteriaTarget{
					Minutes: minutesOf(oneDay), MinMinutes: minutesOf(oneDay), MaxMinutes: minutesOf(fiveDays), Text: "1~5일 內",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
				RPO: CriteriaTarget{Text: "수 분", Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"}},
			},
			{
				Name: "a4", Label: "A4", Approach: "원격지 소산",
				RTO: CriteriaTarget{
					Minutes: minutesOf(threeWeeks), MaxMinutes: minutesOf(threeWeeks), Text: "3주 內",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
				RPO: CriteriaTarget{
					Minutes: minutesOf(oneDay), MinMinutes: minutesOf(oneDay), MaxMinutes: minutesOf(sevenDays), Text: "1~7일",
					Source: CriteriaSource{Document: documentGeneral, Article: "별표 10"},
				},
			},
		},
		// What the 고시 obliges beyond the figures. These are shown and never
		// checked here, and the readiness engine cites the same articles as
		// the basis for what it does check, so a group on this profile reads
		// an article rather than only this product's own rule.
		Requirements: []CriteriaRequirement{
			{
				Code:   "backup-policy",
				Text:   "Set a backup policy to 별표 11: what is backed up, how, how often, how long it is kept, and the recovery point objective.",
				Source: CriteriaSource{Document: documentGeneral, Article: "제19조제1항·제2항"},
			},
			{
				Code:   "backup-verification",
				Text:   "Confirm each backup actually succeeded, and keep the record of that confirmation for a period.",
				Source: CriteriaSource{Document: documentGeneral, Article: "제19조제4항"},
			},
			{
				Code:   "remote-vaulting",
				Text:   "Periodically vault backup data to a remote store the same disaster would not reach, online or offline.",
				Source: CriteriaSource{Document: documentGeneral, Article: "제19조제5항"},
			},
			{
				Code: "recovery-drill", Every: "year",
				Text:   "Drill every year, by the system's grade: a real cutover for A1 and A2, a tabletop for A3 with a simulation at least every three years, and for A4 a tabletop that includes restoring the remotely vaulted data.",
				Source: CriteriaSource{Document: documentGeneral, Article: "제20조"},
			},
			{
				Code:   "backup-window",
				Text:   "Keep a backup run inside the window the annex allows: 12 hours on a weekday and 60 hours at a weekend.",
				Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"},
			},
		},
		Backups: []CriteriaBackup{
			{DataType: "OS data", Method: "full", Every: "quarterly", Keep: "half a year", KeepDays: 180, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "Database data", Method: "full", Every: "weekly", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "Database data", Method: "incremental", Every: "daily", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "File data", Method: "full", Every: "weekly", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "File data", Method: "incremental", Every: "daily", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "Virtual machine image", Method: "image", Every: "weekly", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "Container image and settings", Method: "image", Every: "daily or on change", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
			{DataType: "Cloud management server", Method: "full", Every: "daily", Keep: "4 weeks", KeepDays: 28, Source: CriteriaSource{Document: documentGeneral, Article: "별표 11"}},
		},
	},
	{
		ID:       ProfileCustom,
		Version:  1,
		Name:     "Customer policy",
		Document: documentCustom,
		Severity: SeverityNone,
		// No tiers: the customer names their own, and nothing is proposed or
		// checked against a document they did not choose.
	},
}

// Profile is one version of one built-in profile. A group that names a version
// nothing defines is readable but unjudgeable, and says so rather than being
// read against whatever the newest version happens to say.
func Profile(id string, version int) (CriteriaProfile, bool) {
	for _, profile := range CriteriaProfiles {
		if profile.ID == id && profile.Version == version {
			return profile, true
		}
	}
	return CriteriaProfile{}, false
}

// LatestProfile is the newest version of one profile.
func LatestProfile(id string) (CriteriaProfile, bool) {
	latest, found := CriteriaProfile{}, false
	for _, profile := range CriteriaProfiles {
		if profile.ID == id && (!found || profile.Version > latest.Version) {
			latest, found = profile, true
		}
	}
	return latest, found
}

// ProfileIDs are the profiles a group may name, in the order the console
// offers them.
func ProfileIDs() []string {
	ids := []string{}
	for _, profile := range CriteriaProfiles {
		if !slices.Contains(ids, profile.ID) {
			ids = append(ids, profile.ID)
		}
	}
	return ids
}
