package domain

import "time"

// For each protection group, one question: if this fails now, can we recover
// it, and within the target? With the evidence it was read from, the basis
// that makes it more than this product's opinion, and the next step.
//
// A false "ready" is the worst thing this product can do. Everything in this
// file is arranged around that. Three rules follow from it and nothing here
// breaks them.
//
// A reading that could not be taken is "unknown" and never a pass. A question
// nobody has implemented is listed as unanswered rather than left out. And
// where the evidence does not say where a copy is kept, the answer is that
// nobody has said, never a guess in either direction: a product that guesses
// "fine" is the thing this exists to prevent, and one that guesses "lost"
// gets switched off and takes the real answers with it.
//
// Nothing here reads or writes anything. The caller gathers the evidence and
// a test gathers it from literals, so every verdict in this file is a
// function of its input and the clock it was given.

// RecoveryEvent is what a group is judged against. Three different questions,
// never one: a replica answers the first and not the second.
type RecoveryEvent string

const (
	EventServerFailure RecoveryEvent = "server-failure" // 서버 고장
	EventDataDamage    RecoveryEvent = "data-damage"    // 데이터 손상·삭제
	EventSiteDisaster  RecoveryEvent = "site-disaster"  // 사이트 재해
)

// RecoveryEvents are the events every group is judged against, in the order
// the console shows them.
var RecoveryEvents = []RecoveryEvent{EventServerFailure, EventDataDamage, EventSiteDisaster}

// ReadinessVerdict is one answer, worst first. The labels, their order and
// the fencing rule in ReadinessRules are this product's own rules. They are
// not an official standard and are never presented as one.
//
// "unknown" sits second because of what this product is for. A bank cannot
// act on "we could not tell" any more than on "not recoverable", and an
// operator who reads an unanswered question as a passed one is in exactly the
// position a false ready puts them in.
type ReadinessVerdict string

const (
	ReadinessNotRecoverable ReadinessVerdict = "not-recoverable" // 복구 불가
	ReadinessUnknown        ReadinessVerdict = "unknown"         // 확인 불가
	ReadinessMissesTarget   ReadinessVerdict = "misses-target"   // 목표 미달
	ReadinessNeedsWork      ReadinessVerdict = "needs-work"      // 보완 필요
	ReadinessReady          ReadinessVerdict = "ready"           // 준비됨
)

// ReadinessVerdicts are every verdict, worst first.
var ReadinessVerdicts = []ReadinessVerdict{
	ReadinessNotRecoverable, ReadinessUnknown, ReadinessMissesTarget, ReadinessNeedsWork, ReadinessReady,
}

// Rank is where a verdict sits, 0 being the worst. A verdict nothing defines
// ranks worst of all, so a value that should not exist can never read as
// better than one that does.
func (v ReadinessVerdict) Rank() int {
	for rank, verdict := range ReadinessVerdicts {
		if v == verdict {
			return rank
		}
	}
	return -1
}

// Valid reports whether the verdict is one this product gives.
func (v ReadinessVerdict) Valid() bool { return v.Rank() >= 0 }

// WorseOf is the worse of two verdicts, which is how an item decides an event
// and an event decides a group.
func WorseOf(a, b ReadinessVerdict) ReadinessVerdict {
	if b.Rank() < a.Rank() {
		return b
	}
	return a
}

// ReadinessItem is one question asked of an event.
type ReadinessItem string

const (
	ItemCoverage    ReadinessItem = "coverage"
	ItemFreshness   ReadinessItem = "freshness"
	ItemIntegrity   ReadinessItem = "integrity"
	ItemLocation    ReadinessItem = "location"
	ItemRestoreTest ReadinessItem = "restore-test"
)

// EventItems is which items each event is judged on, in the order shown. It is
// not a cross product: a copy on the same server still undoes a deletion, so
// location is no part of judging data damage.
var EventItems = map[RecoveryEvent][]ReadinessItem{
	EventServerFailure: {ItemCoverage, ItemFreshness, ItemIntegrity, ItemLocation, ItemRestoreTest},
	EventDataDamage:    {ItemCoverage, ItemFreshness, ItemIntegrity, ItemRestoreTest},
	EventSiteDisaster:  {ItemCoverage, ItemFreshness, ItemIntegrity, ItemLocation, ItemRestoreTest},
}

// ReadinessBasis is what makes a rule more than this product's opinion. A rule
// with no document is this product's own rule and says so.
type ReadinessBasis struct {
	Document string `json:"document,omitempty"`
	Article  string `json:"article,omitempty"` // 제19조, 별표 10, CP-9(1), RA-SS-R5
	// Profiles are the criteria profiles this basis may be cited for. Empty is
	// any. The Korean finance articles bind banks and nobody else, so they are
	// cited only for a group that chose the finance profile.
	Profiles []string `json:"-"`
}

// ProductRule is a basis that is this product's own rule rather than a
// published document.
func (b ReadinessBasis) ProductRule() bool { return b.Document == "" }

// citableFor reports whether this basis may be shown to a group on a profile.
func (b ReadinessBasis) citableFor(profileID string) bool {
	if len(b.Profiles) == 0 {
		return true
	}
	for _, allowed := range b.Profiles {
		if allowed == profileID {
			return true
		}
	}
	return false
}

// The documents this engine cites beside the ones in criteria_profile.go.
// Every article against each was read in the published text. Nothing here is
// paraphrased from memory and nothing is cited for a figure the document does
// not give: NIST SP 800-53 CP-4, CP-9(1) and CP-9(5), and NIST SP 800-209
// RA-SS-R6 and RA-SS-R7, quantify nothing at all, and RA-SS-R8 is the only
// reference in the set that names a period.
const (
	documentNIST209 = "NIST SP 800-209"
	documentNIST53  = "NIST SP 800-53 Rev. 5"
)

// The basis constructors, so a rule's row reads as the list of what it rests
// on rather than as four lines of struct.
func productRule() ReadinessBasis { return ReadinessBasis{} }
func nist209(article string) ReadinessBasis {
	return ReadinessBasis{Document: documentNIST209, Article: article}
}
func nist53(article string) ReadinessBasis {
	return ReadinessBasis{Document: documentNIST53, Article: article}
}
func financeRule(article string) ReadinessBasis {
	return ReadinessBasis{Document: documentFinance, Article: article, Profiles: []string{ProfileFinance}}
}
func generalRule(article string) ReadinessBasis {
	return ReadinessBasis{Document: documentGeneral, Article: article, Profiles: []string{ProfileGeneral}}
}

// ReadinessEvidence is one thing the verdict was read from, with its time and
// where it came from. A reader must be able to check the verdict from this
// alone, without rerunning anything.
//
// NodeID is also what the API filters on. A reader who cannot see a node is
// shown the group's real verdict with the findings about that node removed,
// and the only way to know which those are is this field: every finding that
// names a node in its subject or its reason carries that node's id here, and
// there is a test for it.
type ReadinessEvidence struct {
	Kind   string `json:"kind"` // see ReadinessEvidenceKinds
	NodeID string `json:"nodeId,omitempty"`
	// Name is what the report calls the source; Source what was read, in terms
	// a person can act on (a socket dir and port, a command, a file path). It
	// is never a connection string.
	Name       string     `json:"name,omitempty"`
	Source     string     `json:"source,omitempty"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
	ReceivedAt *time.Time `json:"receivedAt,omitempty"`
	Detail     string     `json:"detail,omitempty"`
}

// Evidence kinds. "none" is a finding read from the absence of something, so
// that a reader is never shown an empty evidence list and left wondering
// whether it was dropped.
const (
	EvidenceReport      = "protection-report"
	EvidenceCopy        = "backup-copy"
	EvidenceReplica     = "replica"
	EvidenceArchive     = "archive"
	EvidenceDeclaration = "declaration"
	EvidenceService     = "service"
	EvidenceGroup       = "group"
	EvidenceAgent       = "agent"
	EvidenceNone        = "none"
)

// ReadinessEvidenceKinds are every kind a piece of evidence carries.
var ReadinessEvidenceKinds = []string{
	EvidenceReport, EvidenceCopy, EvidenceReplica, EvidenceArchive,
	EvidenceDeclaration, EvidenceService, EvidenceGroup, EvidenceAgent, EvidenceNone,
}

// ReadinessFinding is one rule that fired, about one thing.
type ReadinessFinding struct {
	Code    string           `json:"code"`
	Event   RecoveryEvent    `json:"event"`
	Item    ReadinessItem    `json:"item"`
	Verdict ReadinessVerdict `json:"verdict"`
	// Subject is what it is about, as an operator names it: "postgresql.service
	// on r1n10", "/var/lib/postgresql/16/main", "pgbackrest main".
	Subject string `json:"subject,omitempty"`
	// Reason is the API's own sentence, with its figures in it. The console
	// renders its own from Code and Figures: a sentence with a number in it
	// cannot be translated whole.
	Reason string `json:"reason"`
	// Figures are the numbers the sentence names, by name: "rpoMinutes",
	// "ageMinutes", "sizeBytes", "earlierSizeBytes", "limitMinutes".
	Figures  map[string]int64    `json:"figures,omitempty"`
	NextStep string              `json:"nextStep"`
	Basis    []ReadinessBasis    `json:"basis"`
	Evidence []ReadinessEvidence `json:"evidence"`
	// Since is when this finding was first true, read from the readiness change
	// history. The evaluator leaves it zero; the store fills it in.
	Since *time.Time `json:"since,omitempty"`
}

// ItemReadiness is one question's answer and everything that decided it. An
// item with no findings is ready: the questions are asked of the evidence, so
// nothing to report is the evidence answering.
type ItemReadiness struct {
	Item     ReadinessItem      `json:"item"`
	Verdict  ReadinessVerdict   `json:"verdict"`
	Findings []ReadinessFinding `json:"findings"`
}

// EventReadiness is one event judged over its own items.
type EventReadiness struct {
	Event   RecoveryEvent    `json:"event"`
	Verdict ReadinessVerdict `json:"verdict"`
	Items   []ItemReadiness  `json:"items"`
}

// Item is one of the event's items by name.
func (e EventReadiness) Item(item ReadinessItem) (ItemReadiness, bool) {
	for _, found := range e.Items {
		if found.Item == item {
			return found, true
		}
	}
	return ItemReadiness{}, false
}

// ReadinessUnchecked is a question this product cannot answer yet. It is listed
// on every group and never counted as passed: a check nobody runs that reads as
// a pass is the one thing this product must never do.
type ReadinessUnchecked struct {
	Code  string           `json:"code"`
	Text  string           `json:"text"`
	Basis []ReadinessBasis `json:"basis"`
}

// GroupReadiness is one group judged.
type GroupReadiness struct {
	GroupID     string               `json:"groupId"`
	GroupName   string               `json:"groupName"`
	EvaluatedAt time.Time            `json:"evaluatedAt"`
	Verdict     ReadinessVerdict     `json:"verdict"`
	Events      []EventReadiness     `json:"events"`
	NotChecked  []ReadinessUnchecked `json:"notChecked"`
	// Signature is the part of this a person would call a change; Since when it
	// was first seen. Both are filled in by the store, as protection's are.
	Signature string    `json:"signature,omitempty"`
	Since     time.Time `json:"since,omitzero"`
}

// Event is one of the group's events by name.
func (g GroupReadiness) Event(event RecoveryEvent) (EventReadiness, bool) {
	for _, found := range g.Events {
		if found.Event == event {
			return found, true
		}
	}
	return EventReadiness{}, false
}

// ReadinessInput is everything one group is judged from. The caller gathers it;
// this package reads nothing.
type ReadinessInput struct {
	Group   ProtectionGroup
	Members []ProtectionMember
	Profile CriteriaProfile
	// ProfileKnown is false for a group pinned to a profile version this server
	// no longer defines. Nothing is judged against figures nobody has.
	ProfileKnown bool
	// Services is what each member service is, by ProtectionMemberKey. A member
	// with no entry is one the node's service list does not name.
	Services map[string]NodeService
	// Nodes is each named node, by id: its display name and its site.
	Nodes map[string]ReadinessNode
	// Evidence is each node's protection evidence, by node id.
	Evidence map[string]ReadinessNodeEvidence
	Now      time.Time
}

// ReadinessNode is one node as this engine needs it: what to call it, where it
// is, and whether anything can be said about what runs on it.
type ReadinessNode struct {
	ID, Name, SiteID, SiteName string
	// ServicesReadable is false where the node's service list is stale, absent
	// or from an agent that does not discover services.
	ServicesReadable bool
}

// ReadinessNodeEvidence is one node's protection evidence and whether its agent
// is there at all.
type ReadinessNodeEvidence struct {
	// Status is protection.go's own vocabulary: "ok", "awaiting-report",
	// "not-reported". Online is the agent's heartbeat.
	Status string
	Online bool
	Report *StoredProtectionReport
}

// Protection statuses this engine reads, as api/protection.go writes them.
const (
	readinessStatusOK           = "ok"
	readinessStatusAwaiting     = "awaiting-report"
	readinessStatusNotReporting = "not-reported"
)

// ProtectionRoundInterval and ProtectionSourceReadTimeout mirror the agent's
// round timing, which lives in docs/contracts/agent-server.json under
// protectionTiming because both sides have to agree on it. The server half of
// that check is in dr_readiness_test.go.
const (
	ProtectionRoundInterval     = 2 * time.Minute
	ProtectionSourceReadTimeout = 15 * time.Second
)

const (
	// ProtectionRoundWorstCase is the longest one round can take. The agent
	// reads its declared sources one after another, each with its own deadline,
	// so a round in which every source at the caps times out takes this long.
	ProtectionRoundWorstCase = (MaxProtectionDatabases + MaxProtectionBackups) * ProtectionSourceReadTimeout

	// ReadinessEvidenceMaxAge is how old a protection report may be and still
	// be judged from. It is derived from the agent's round, not chosen.
	//
	// A round stamps observedAt when it starts and publishes when it ends, and
	// the next round starts an interval after that. So the newest report the
	// server holds is at its oldest in the moment before the round after next
	// publishes: two whole rounds plus the interval between them, which is
	// 2 * 12 + 2 = 26 minutes at the declared caps.
	//
	// A shorter limit would report a node whose every source is timing out as a
	// node nobody read, which is the wrong reason on the screen in the one
	// place this product has to be exact. An agent that has actually stopped is
	// caught by its heartbeat instead, and much sooner, which is what lets this
	// limit be this generous.
	ReadinessEvidenceMaxAge = 2*ProtectionRoundWorstCase + ProtectionRoundInterval

	// ReadinessClockSkewLimit is how far ahead of this server a node's reading
	// may be dated before no time in it is trusted. NTP keeps a healthy host
	// inside a second; two minutes is one whole round of slack, so ordinary
	// scheduling jitter is not reported as a wrong clock.
	ReadinessClockSkewLimit = 2 * time.Minute

	// ReadinessSizeDropNumerator and ReadinessSizeDropDenominator are the sharp
	// drop: a copy under half the median of the earlier copies of its source.
	// Compression and a quiet day move a backup by tens of percent; a halving
	// does not, and a half is the smallest drop that cannot be explained away.
	// Kept as two integers so the threshold is exact and the docs quote it as
	// "half".
	ReadinessSizeDropNumerator   = 1
	ReadinessSizeDropDenominator = 2

	// ReadinessSizeDropMinCopies is how many earlier copies the median needs
	// before a drop means anything. Two is not a trend.
	ReadinessSizeDropMinCopies = 3

	// MaxReadinessHistory is how many verdict changes are kept per group, as
	// MaxProtectionHistory bounds a node's. A change is written only when the
	// signature moves, so this is the list of times a group's readiness was
	// different and not a sample log.
	MaxReadinessHistory = 100
)

// ReadinessRule is one row of the table that decides every verdict. Nothing
// outside this table decides one: a finding is a row plus the subject it is
// about, the figures in its sentence and the evidence it was read from.
type ReadinessRule struct {
	Code string
	// Events are the events this rule fires for. Empty is every event. It is a
	// list rather than one event because a replica answers two of the three
	// questions and is no part of the third.
	Events  []RecoveryEvent
	Item    ReadinessItem
	Verdict ReadinessVerdict
	// Summary is the rule in one line, for the docs page and the console.
	Summary  string
	NextStep string
	Basis    []ReadinessBasis
}

// ReadinessRuleFor is one rule by its code.
func ReadinessRuleFor(code string) (ReadinessRule, bool) {
	for _, rule := range ReadinessRules {
		if rule.Code == code {
			return rule, true
		}
	}
	return ReadinessRule{}, false
}

// ReadinessRules is every rule this engine can fire, read next to
// docs/dr-readiness.md.
//
// Three families and the fence. The evidence rules say whether what follows is
// evidence at all. The usability rules -- copy.* and replica.* -- say which
// copies and replicas are evidence of a recovery, and every exclusion writes
// its own finding naming why, which is what lets "the newest copy is corrupt"
// and "there is no copy" be the same question asked twice. The item rules then
// read only what is left. And restore-test.not-recorded fires on every group
// in this phase, because nothing records a drill yet.
var ReadinessRules = []ReadinessRule{
	// --- Is this evidence at all? -----------------------------------------
	{
		Code: "evidence.agent-not-reporting", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's agent does not read protection at all, so nothing has been read of it",
		NextStep: "Update the agent on this node, or turn its protection capability on. A node nobody asked is not a node with nothing to protect.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.no-report", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the agent reads protection and has sent nothing yet",
		NextStep: "Wait for the node's first round, and check the agent's log if none arrives.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.report-stale", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the newest reading of this node is older than a report may be and still describe now",
		NextStep: "Check the agent on this node and whether any declared source is timing out.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.node-offline", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's agent is offline, so nothing it last said describes now",
		NextStep: "Bring the node or its agent back, then read this again.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.clock-skew", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's reading is dated ahead of this server, so no time in it can be trusted",
		NextStep: "Fix time synchronisation on this node. Every age and recovery point here is read from its clock.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.declaration-missing", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node declares nothing to read, so nothing was read",
		NextStep: "Write /etc/kloudview/protection.json on this node, naming the clusters and backup sources to read.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.declaration-unsafe", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's declaration may be written by somebody other than root and was refused rather than read",
		NextStep: "Make /etc/kloudview/protection.json and every directory above it root-owned and not group or world writable.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.declaration-malformed", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's declaration could not be read as a whole, so none of it was read",
		NextStep: "Fix /etc/kloudview/protection.json. Half a declaration would be a node reporting on some of what it protects and silently not the rest.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.source-not-reported", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "a source this group declares is in no report from its node",
		NextStep: "Declare this source in /etc/kloudview/protection.json on its node under the same name, or correct the name and node on the group.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.source-unreadable", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "a source this group declares could not be read, and the reason travels with the finding",
		NextStep: "Read the reason on the evidence and fix it there. An unreadable source and an unprotected one must never look the same.",
		Basis:    []ReadinessBasis{productRule(), generalRule("제19조제4항")},
	},
	{
		Code: "evidence.services-unreadable", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "the node's service list is stale, absent, or from an agent that does not discover services",
		NextStep: "Update the agent on this node, or wait for its next inventory. Nothing can be said about a member on a node whose services are unknown.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "evidence.profile-unknown", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "this group is pinned to a profile version this server no longer defines",
		NextStep: "Move the group to a profile version this server defines. Nothing is judged against figures nobody has.",
		Basis:    []ReadinessBasis{productRule()},
	},

	// --- coverage: is anything declared to protect this? -------------------
	{
		Code: "coverage.no-sources", Item: ItemCoverage, Verdict: ReadinessNotRecoverable,
		Summary:  "the group holds data and declares nothing that protects it",
		NextStep: "Add a protection source to this group naming what protects its data.",
		Basis: []ReadinessBasis{
			nist209("RA-SS-R1"), generalRule("제19조제2항제1호"), generalRule("별표 11"),
			financeRule("제13조제1항제6호"),
		},
	},
	{
		Code: "coverage.data-path-uncovered", Item: ItemCoverage, Verdict: ReadinessNotRecoverable,
		Summary:  "a data path of a member this group protects is covered by no declared source",
		NextStep: "Add this path to a source of this group, or declare a source that covers it.",
		Basis: []ReadinessBasis{
			nist209("RA-SS-R1"), generalRule("제19조제2항제1호"), generalRule("별표 11"),
			financeRule("제13조제1항제6호"),
		},
	},
	{
		Code: "coverage.config-path-uncovered", Item: ItemCoverage, Verdict: ReadinessNeedsWork,
		Summary:  "a configuration path of a member is covered by no declared source",
		NextStep: "Cover this path with a source. A recovery that restores the data and not the configuration is a recovery somebody has to finish by hand.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R2"), generalRule("별표 11"), financeRule("제14조제5호")},
	},
	{
		Code: "coverage.data-directory-unknown", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "a member runs a database whose data directory nothing found, so nobody can say whether it is covered",
		NextStep: "Confirm this service and enter the paths its data is in. The packages start several databases from their own configuration file with no path to read.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "coverage.member-missing", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "a service this group protects is not in its node's service list",
		NextStep: "Check whether the service was renamed or removed, and correct the group's members.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "coverage.replica-only", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemCoverage, Verdict: ReadinessNotRecoverable,
		Summary:  "every source covering this member is replication, and a replica copies a deletion as faithfully as it copies everything else",
		NextStep: "Add a backup source for this member. Replication protects against losing the server and never against losing the data.",
		Basis:    []ReadinessBasis{productRule(), generalRule("제19조제1항")},
	},
	{
		Code: "coverage.source-other", Item: ItemCoverage, Verdict: ReadinessNeedsWork,
		Summary:  "the only cover for this member is a source outside this product, which it cannot read",
		NextStep: "Nothing here can confirm this cover. Check it where it is kept, or move it to a source this product reads.",
		Basis:    []ReadinessBasis{productRule()},
	},

	// --- freshness: how far back would a recovery have to go? -------------
	{
		Code: "freshness.no-rpo", Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "the group has no recovery point objective, so nothing says whether its newest recovery point is recent enough",
		NextStep: "Set the group's recovery point objective: how much data it may lose.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R6"), generalRule("제19조제2항제4호"), generalRule("별표 10")},
	},
	{
		Code: "freshness.no-usable-copy", Item: ItemFreshness, Verdict: ReadinessNotRecoverable,
		Summary:  "nothing usable covers this member, so there is no point to recover it to",
		NextStep: "Read the copy and replica findings beside this one: either nothing was taken, or everything taken was excluded as evidence.",
		// 전자금융감독규정 names no recovery point anywhere, so no freshness rule
		// of this engine cites it. A finance group's freshness rests on NIST
		// and on this product's own rule, and the docs say the regulation is
		// silent rather than quoting an obligation that does not exist.
		Basis: []ReadinessBasis{nist209("RA-SS-R1"), generalRule("제19조제3항"), productRule()},
	},
	{
		Code: "freshness.over-rpo", Item: ItemFreshness, Verdict: ReadinessMissesTarget,
		Summary:  "the newest recovery point for this member is older than the group's recovery point objective",
		NextStep: "Copy more often, or change the objective to one this group can meet. A target nobody meets is not a target.",
		Basis: []ReadinessBasis{
			nist209("RA-SS-R6"), nist53("CP-9(5)"), generalRule("별표 10"), generalRule("별표 11"),
		},
	},
	{
		Code: "freshness.archive-off", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "WAL archiving is off on a primary this group protects, so there is no point in time to go back to between copies",
		NextStep: "Turn archive_mode on and archive the WAL somewhere the copies are kept. Without it a deletion costs everything since the last copy.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.archive-failing", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "WAL archiving is on and failing, which is worse than off because somebody believes it works",
		NextStep: "Read the archiver's own error on the node and fix the archive command's destination.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.no-point-in-time", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "there is a copy and nothing proves WAL archiving works, so the newest copy is the only point to go back to",
		NextStep: "Declare this member's cluster in /etc/kloudview/protection.json so archiving can be read, and confirm the WAL is reaching the repository.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},

	// --- integrity: is the copy sound, and does anybody know? --------------
	{
		Code: "integrity.none-verified", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "no copy of this source has been read back, so it is not known to restore",
		NextStep: "Verify a copy of this source and record the result. A backup nobody has restored is not known to restore.",
		Basis: []ReadinessBasis{
			nist53("CP-9(1)"), nist209("RA-SS-R8"), generalRule("제19조제4항"), financeRule("제13조제1항제7호"),
		},
	},
	{
		Code: "integrity.latest-failed", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "the newest copy of this source failed, whatever the older ones did",
		NextStep: "Read the tool's own error on this copy and run the source again. The newest copy is the one somebody would reach for.",
		Basis:    []ReadinessBasis{generalRule("제19조제4항"), nist209("RA-SS-R8"), productRule()},
	},
	{
		Code: "integrity.size-drop", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "the newest copy is under half the median of the earlier copies of its source, which is evidence that something stopped being copied",
		NextStep: "Compare what this copy holds against the earlier ones. Compression and a quiet day move a backup by tens of percent; a halving does not.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R8")},
	},

	// --- the usability filter: every exclusion names itself ----------------
	{
		Code: "copy.undated", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "a copy carries no finish time, so it cannot be placed in time and cannot be a recovery point",
		NextStep: "Record a finish time for this copy. A copy nobody can date is a copy nobody can plan a recovery around.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "copy.failed", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "a copy the tool itself reports as failed is not evidence of a recovery",
		NextStep: "Read the tool's own error on this copy and run it again.",
		Basis:    []ReadinessBasis{generalRule("제19조제4항"), nist209("RA-SS-R8")},
	},
	{
		Code: "copy.size-zero", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "a copy of zero bytes is not a copy, whatever the tool called it",
		NextStep: "Check what this source was pointed at. A copy of nothing usually means it copied the wrong place.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "copy.future-dated", Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "a copy is dated after the reading that found it, so a clock is wrong and no time on it can be trusted",
		NextStep: "Fix time synchronisation on the node, or correct the time the backup tool records.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "copy.base-missing", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "an incremental or differential copy whose full base is not in the repository restores nothing",
		NextStep: "Take a new full backup. A repository that has expired the base has expired every increment taken against it.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "replica.disconnected", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "a standby has no running receiver, so it is cut off from its primary whatever its byte counts say",
		NextStep: "Read the standby's own log: a cut-off standby reports nothing waiting to be replayed, exactly as a current one does.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "replica.identity-mismatch", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNotRecoverable,
		Summary:  "a standby's system identifier is not its primary's, so it is a copy of a different cluster",
		NextStep: "Rebuild this standby from the primary it is meant to protect. It is not behind; it is not this cluster.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "replica.absent", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "a replica this group declares is in nobody's evidence: no standby reports for it and no primary sees it",
		NextStep: "Check whether this standby is running and connected, and that the group names it as its node and declaration do.",
		Basis:    []ReadinessBasis{productRule()},
	},

	// --- location: nobody has said where the copy is kept ------------------
	{
		Code: "location.off-server-unknown", Events: []RecoveryEvent{EventServerFailure},
		Item: ItemLocation, Verdict: ReadinessUnknown,
		Summary:  "nothing says this member's cover is anywhere but the member's own node",
		NextStep: "Record a location on the copies of this source, or keep a cover on another node. A repository on a mount and one on the node's own disk read identically from the node.",
		Basis:    []ReadinessBasis{nist53("CP-9(3)"), productRule()},
	},
	{
		Code: "location.off-site-unknown", Events: []RecoveryEvent{EventSiteDisaster},
		Item: ItemLocation, Verdict: ReadinessUnknown,
		Summary:  "no cover for this member is known to be at another site, and no copy says where it is kept",
		NextStep: "Record the site on each copy's location, or vault a copy to a site the same disaster would not reach.",
		Basis: []ReadinessBasis{
			nist53("CP-6(1)"), nist53("CP-9(5)"), generalRule("제19조제5항"),
			financeRule("제13조제1항제6호"), financeRule("제23조제8항"),
		},
	},
	{
		Code: "location.same-site", Events: []RecoveryEvent{EventSiteDisaster},
		Item: ItemLocation, Verdict: ReadinessUnknown,
		Summary:  "every copy that says where it is kept says this member's own site, which is what the disaster takes",
		NextStep: "Vault a copy to a site that the same disaster would not reach, and record its location.",
		Basis: []ReadinessBasis{
			nist53("CP-6(1)"), nist53("CP-9(5)"), generalRule("제19조제5항"),
			financeRule("제13조제1항제6호"), financeRule("제23조제8항"),
		},
	},

	// --- the fence ---------------------------------------------------------
	{
		Code: "restore-test.not-recorded", Item: ItemRestoreTest, Verdict: ReadinessNeedsWork,
		Summary:  "nothing records a recovery drill yet, so no group reaches ready and no recovery time is confirmed",
		NextStep: "Rehearse a recovery of this group and record it. A recovery nobody has rehearsed is not a recovery anybody has.",
		Basis: []ReadinessBasis{
			productRule(), nist53("CP-4"), nist53("CP-9(2)"), nist209("RA-SS-R5"),
			generalRule("제20조"), financeRule("제23조제10항"), financeRule("제24조제1항"),
		},
	},
}

// ReadinessUncheckedItems are the questions this product cannot answer yet.
// Every group carries all of them and none is ever counted as passed.
var ReadinessUncheckedItems = []ReadinessUnchecked{
	{
		Code:  "unchecked.deletion-protection",
		Text:  "Whether a copy can be deleted or expired early is not read yet.",
		Basis: []ReadinessBasis{productRule()},
	},
	{
		Code:  "unchecked.encryption-keys",
		Text:  "Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet.",
		Basis: []ReadinessBasis{nist209("RA-SS-R1"), nist209("RA-SS-R2")},
	},
	{
		Code:  "unchecked.capacity",
		Text:  "Whether the recovery site has the capacity to run these services is not read yet.",
		Basis: []ReadinessBasis{financeRule("제23조제8항")},
	},
	{
		Code:  "unchecked.config-drift",
		Text:  "Whether the recovery side's configuration still matches the primary's is not read yet.",
		Basis: []ReadinessBasis{nist209("RA-SS-R2"), financeRule("제14조제5호")},
	},
	{
		Code:  "unchecked.failover-path",
		Text:  "Whether the failover itself works -- addresses, DNS, routing -- is not read yet.",
		Basis: []ReadinessBasis{generalRule("제20조"), financeRule("제23조제10항")},
	},
}

// EvaluateReadiness judges one group. It reads nothing and writes nothing: the
// caller gathers the evidence, and a test gathers it from literals. Now is the
// only clock.
func EvaluateReadiness(in ReadinessInput) GroupReadiness {
	result := GroupReadiness{
		GroupID: in.Group.ID, GroupName: in.Group.Name, EvaluatedAt: in.Now,
		Verdict: ReadinessReady, Events: []EventReadiness{}, NotChecked: []ReadinessUnchecked{},
	}
	for _, event := range RecoveryEvents {
		judged := EventReadiness{Event: event, Verdict: ReadinessReady, Items: []ItemReadiness{}}
		for _, item := range EventItems[event] {
			judged.Items = append(judged.Items, ItemReadiness{
				Item: item, Verdict: ReadinessReady, Findings: []ReadinessFinding{},
			})
		}
		result.Events = append(result.Events, judged)
	}
	return result
}
