package domain

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
	// ItemFailoverPath is whether a switchover of this group could run at all,
	// and ItemFailoverTest whether one ever has. They are two items because
	// they are answered by two different kinds of evidence and have two
	// different answers: a group whose plan is clean today may never have been
	// switched over, and a group that was switched over in March may have had
	// its recovery site taken away since.
	ItemFailoverPath ReadinessItem = "failover-path"
	ItemFailoverTest ReadinessItem = "failover-test"
)

// EventItems is which items each event is judged on, in the order shown. It is
// not a cross product: a copy on the same server still undoes a deletion, so
// location is no part of judging data damage.
// The two failover items are no part of judging data damage, and that is the
// same reasoning as location's: a corrupted or deleted row replicates to the
// standby within the second, so switching over reaches the same damage at the
// other site. A copy restored from before the damage is the only recovery, and
// a switchover is not one.
var EventItems = map[RecoveryEvent][]ReadinessItem{
	EventServerFailure: {ItemCoverage, ItemFreshness, ItemIntegrity, ItemLocation, ItemRestoreTest,
		ItemFailoverPath, ItemFailoverTest},
	EventDataDamage: {ItemCoverage, ItemFreshness, ItemIntegrity, ItemRestoreTest},
	EventSiteDisaster: {ItemCoverage, ItemFreshness, ItemIntegrity, ItemLocation, ItemRestoreTest,
		ItemFailoverPath, ItemFailoverTest},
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
	EvidenceDrill       = "drill"
	EvidenceFailover    = "failover"
	EvidenceNone        = "none"
)

// ReadinessEvidenceKinds are every kind a piece of evidence carries.
var ReadinessEvidenceKinds = []string{
	EvidenceReport, EvidenceCopy, EvidenceReplica, EvidenceArchive,
	EvidenceDeclaration, EvidenceService, EvidenceGroup, EvidenceAgent, EvidenceDrill, EvidenceFailover,
	EvidenceNone,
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
	// Due is every obligation that falls due again and when, which on this
	// page is the yearly switchover drill. A group that is ready still has to
	// know when the next one is.
	Due []ReadinessDue `json:"due"`
	// Target is what the group had signed up to when it was judged, so a sheet
	// says what its verdict was held against. Nil on a verdict from before the
	// copy was kept.
	Target *RecoveryTarget `json:"target,omitempty"`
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
	// Drills are this group's restore drill records, newest or oldest first as
	// the store gave them. A group with none has had none recorded; a group
	// whose records could not be read is DrillsUnreadable instead, because
	// "none" and "could not be read" are different answers and only one of
	// them is the operator's to fix.
	Drills           []DrillRecord
	DrillsUnreadable bool
	// FailoverDrills are this group's recorded switches, drills and real
	// failovers alike, and FailoverDrillsUnreadable the same distinction the
	// restore drills make between "none" and "could not be read".
	FailoverDrills           []FailoverDrillRecord
	FailoverDrillsUnreadable bool
	// FailoverDrillsReadAt is when the records were last read. The read is
	// not on every round, and both the records and the verdict that they
	// could not be read are carried forward between reads, so a reader shown
	// "could not be read" needs to know whether that was a minute ago or an
	// hour ago before deciding whether somebody has already fixed it.
	FailoverDrillsReadAt time.Time
	// FailoverPath is the last reading of whether a switchover of this group
	// could run, or nil where none has been taken. See FailoverPathReading for
	// why it is a reading with a time on it rather than a fact.
	FailoverPath *FailoverPathReading
	// Previous is the group's last stored answer, or nil for a group nothing
	// has judged yet. The stability rule is the only thing that reads it, and
	// it reads nothing else, so this stays a function of its input: the same
	// evidence with the same previous answer is the same verdict every time.
	Previous *GroupReadiness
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

	// ReadinessArchiveIdleLimit is how long a primary with archiving on may
	// record no archived segment before this product stops reading archiving as
	// working, for a group that names no recovery point objective to measure
	// against instead.
	//
	// Unlike the year above, this figure is ours. Nothing in the references
	// quantifies it, and a day is a working guess at the point past which an
	// archiver that has produced nothing is more likely broken than idle. The
	// rule it feeds reads "unknown" and not "broken" precisely because the
	// figure carries no authority.
	ReadinessArchiveIdleLimit = 24 * time.Hour

	// ReadinessVerificationMaxAge is how long a copy may go unverified before
	// this product stops reading the last verification as evidence that the
	// source restores.
	//
	// The year is borrowed, not chosen. NIST SP 800-209 RA-SS-R8 is the only
	// reference this engine cites that quantifies anything at all -- every
	// figure in NIST SP 800-53 CP-4, CP-9(1) and CP-9(5), and in RA-SS-R6 and
	// RA-SS-R7, is an organization-defined assignment -- and it says to
	// validate at least once a year. It is the one number in this feature that
	// nobody here had to invent, so it is visibly taken from the document
	// rather than dressed up as this product's judgement.
	ReadinessVerificationMaxAge = 365 * 24 * time.Hour

	// ReadinessRecoveryPointMargin is how far back inside its objective a
	// member's recovery point must come before a missed objective is withdrawn.
	//
	// Derived, not chosen: it is one agent round interval, which is the shortest
	// time any figure in this engine can move at all. A recovery point that has
	// come back inside the objective by less than one round has not
	// demonstrably moved, it has jittered, and a verdict that moves on jitter
	// sends an alert an operator learns to ignore.
	//
	// It never exceeds half the objective, so that a tight objective can still
	// be met again: a group with a five minute objective would otherwise have to
	// reach a recovery point of three minutes to clear a margin fixed at two.
	// Nothing here delays bad news -- a missed objective is reported on the first
	// evaluation where the point is past it -- so the hold is one-directional.
	ReadinessRecoveryPointMargin = ProtectionRoundInterval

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
		Code: "evidence.source-errored", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "the tool listed this source's copies and reported an error about the repository itself alongside them",
		NextStep: "Read the error the tool reported. A repository that lists copies and reports a problem is reporting a problem: the list is not an answer to it.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R8"), productRule()},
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
		Code: "coverage.nothing-to-check", Item: ItemCoverage, Verdict: ReadinessUnknown,
		Summary:  "no member of this group names a data path, a configuration path or a database, so there was nothing to check for cover",
		NextStep: "Check that this group holds the members you meant it to, and that their services report their paths. An answer about cover means nothing until something is there to cover.",
		Basis:    []ReadinessBasis{productRule()},
	},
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
		Code: "coverage.replica-delayed-only", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemCoverage, Verdict: ReadinessNotRecoverable,
		Summary:  "the only cover for this member is a deliberately delayed replica, which holds a deletion off for the length of its delay and is not a point anybody can restore to",
		NextStep: "Add a backup source. The delay buys time to notice a deletion and stop the replica before it applies one; it does not let anyone choose a moment to go back to, and once the delay elapses the deletion is applied like anything else.",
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
		Code: "freshness.point-in-future", Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "the newest recovery point for this member is dated in the future, so nothing here says how old the newest real one is",
		NextStep: "Fix the clock on the node that wrote this copy, or on this server. A recovery point dated ahead of now is inside every objective by arithmetic and tells you nothing.",
		Basis:    []ReadinessBasis{productRule()},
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
		Code: "freshness.point-approximate", Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "the copy this recovery point was read from records only when it finished, and its tool does not promise the data is consistent at that moment, so the real point is earlier by however long the copy ran",
		NextStep: "Record when this copy started. A tool that copies files copies them as they were when it began, so the moment a recovery lands on is the start and not the finish, and nothing here says how long the run took.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.survival-unknown", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "a newer copy exists and nothing records where it is kept, so whether this event leaves it behind is not known and the recovery point shown is the older one that certainly survives",
		NextStep: "Record where this copy is kept, by site at least. A repository read from a server looks the same whether it is that server's own disk or a mount at another site, and the difference is the whole question this event asks.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R6"), nist53("CP-9(5)")},
	},
	{
		Code: "freshness.rpo-zero-asynchronous", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessMissesTarget,
		Summary:  "the group allows no data loss at all and its standby replicates asynchronously, which can never promise that however small the delay happens to be now",
		NextStep: "Make this standby synchronous, or set a recovery point the group can actually meet. An asynchronous standby loses whatever was in flight when the primary stopped, and nothing makes that nothing.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.result-file-stale", Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "a backup wrote its last result longer ago than the window the operator themselves declared for it, which is evidence it stopped running",
		NextStep: "Check whether this backup is still running. Its own declaration says how often it should write a result, and it has not written one inside that window.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.archive-stalled", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "WAL archiving is on and has recorded no archived segment for longer than this group allows, which is what a hung archiver and an unwritten database look like alike",
		NextStep: "Check that archive_command still completes, and compare against whether anything has been written to this database. Setting archive_timeout makes an idle primary archive anyway, which is what tells the two apart.",
		Basis:    []ReadinessBasis{productRule(), nist53("CP-9")},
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
		Code: "freshness.binary-log-off", Events: []RecoveryEvent{EventDataDamage},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "the binary log is off on a MySQL or MariaDB server this group protects, so there is no point in time to go back to between copies",
		NextStep: "Turn log_bin on and keep a copy of the log where the backups are kept. Without it a deletion costs everything written since the last copy, and replication cannot be set up from this server either.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "freshness.commit-not-durable", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "this server acknowledges commits it has not yet written to disk, so losing the host loses transactions the application was told had succeeded",
		NextStep: "Set sync_binlog=1 and innodb_flush_log_at_trx_commit=1. MariaDB ships sync_binlog=0, so this is the default rather than a choice somebody made, and it means an acknowledged commit can go with the machine.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "replica.semisync-fallen-back", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "semi-synchronous replication is switched on and the source is not waiting for any replica, so a guarantee somebody configured is not being kept and nothing said so",
		NextStep: "Read the source's error log for the line where it fell back. A source whose replicas stop answering inside the timeout reverts to asynchronous replication by itself, goes on accepting commits, and keeps reporting semi-synchronous replication as enabled for as long as it runs.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
	},
	{
		Code: "replica.membership-unread", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "this server is in a Group Replication group or a Galera cluster and its membership could not be read, so what replicates it is not known",
		NextStep: "Grant the monitoring account the reading its membership needs. A member of either is replicated whether or not it has a replica thread, and a reading that found no replica thread must not be taken for a server nobody replicates.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "replica.membership-degraded", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "this server is a member of a group or cluster and is not in the state that group calls fully joined, so it is neither replicating normally nor absent from the group",
		NextStep: "Read the member's own state on the node. A member that is recovering, donating or partitioned holds some of the data and serves none of it, and rejoining it is a different operation from failing over to it.",
		Basis:    []ReadinessBasis{productRule()},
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
		Code: "integrity.verification-stale", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "the newest copy of this source that was read back was read back longer ago than a copy should go unverified",
		NextStep: "Verify a copy of this source again and record the result. A copy that restored a year ago is not evidence that today's copy restores.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R8"), generalRule("제19조제4항"), financeRule("제13조제1항제7호")},
	},
	{
		Code: "integrity.no-copies", Item: ItemIntegrity, Verdict: ReadinessUnknown,
		Summary:  "this source was read and holds no copies at all, so there is nothing whose soundness could be checked",
		NextStep: "Find out why this repository is empty. Whether its copies would restore is a question with no answer here, and the freshness of this group says what the emptiness costs.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "integrity.size-unknown", Item: ItemIntegrity, Verdict: ReadinessUnknown,
		Summary:  "the newest usable copy of this source reports no size, so nothing says whether it holds as much as the copies before it",
		NextStep: "Check why the tool reports no size for this copy. A copy of unknown size cannot be compared against the ones before it, which is how a backup that silently stopped including something is caught.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "integrity.size-history-truncated", Item: ItemIntegrity, Verdict: ReadinessUnknown,
		Summary:  "this source holds more copies than the agent reported, so its full history was not seen and the newest copy cannot be compared against the ones before it",
		NextStep: "Reduce the retention this source reports, or read the repository directly, if you need the size comparison. This is a limit of what was read, not a finding about the repository.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "integrity.verification-failed", Item: ItemIntegrity, Verdict: ReadinessNotRecoverable,
		Summary:  "a copy of this source was read back, the read-back failed, and no copy of it has ever been read back successfully",
		NextStep: "Treat this repository as holding nothing you can restore until a read-back of it passes. A failed verification is the tool telling you the copy does not restore, which is worse news than never having tried.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R8"), nist53("CP-9(1)"), generalRule("제19조제4항"), financeRule("제13조제1항제7호")},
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
		Code: "copy.covers-elsewhere", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "a copy states what it would restore, and what it states does not include the data this source is declared to protect",
		NextStep: "Point this source at the data it is declared to protect, or correct what the group says it covers. The tool is restoring something else than the group believes.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R1")},
	},
	{
		Code: "copy.errored", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "the tool recorded an error against this copy, whatever it recorded as its result",
		NextStep: "Read this copy in the backup tool's own report, where the error was recorded, and take the copy again. Nothing here can tell you what the tool meant by it.",
		Basis:    []ReadinessBasis{nist209("RA-SS-R8"), productRule()},
	},
	{
		Code: "copy.result-unrecognised", Item: ItemIntegrity, Verdict: ReadinessUnknown,
		Summary:  "a copy's result is a word this product does not recognise, so it says neither that the copy worked nor that it failed",
		NextStep: "Write one of succeeded, success or ok for a copy that worked, or failed, failure, fail, error, aborted, cancelled, canceled, timeout or timed-out for one that did not. A backup tool's own word is yours to choose, and this product reads these.",
		Basis:    []ReadinessBasis{productRule()},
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
		Code: "copy.chain-broken", Item: ItemIntegrity, Verdict: ReadinessNeedsWork,
		Summary:  "an incremental copy that starts at a log sequence number no copy beside it ends at continues a chain that is not all there",
		NextStep: "Take a new full backup, and check what expired or deleted the copies in the middle. An incremental is applied to its base and to every incremental between, in order, so a chain with one copy gone restores nothing past the gap.",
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
		Code: "replica.catching-up", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessNeedsWork,
		Summary:  "the primary says this standby is not streaming yet, so it is not keeping up whatever its byte counts say",
		NextStep: "Wait for the standby to reach streaming, and read its own log if it does not. A standby still starting up or catching up can report nothing behind while holding none of the recent data.",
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
		Code: "replica.point-unknown", Events: []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Item: ItemFreshness, Verdict: ReadinessUnknown,
		Summary:  "nothing in the evidence places this standby's recovery point in time, so how much a failover would lose is not known",
		NextStep: "Read the primary's own replay lag for this standby: it is the one reading that turns a byte distance into a recovery point. A standby's own figures cannot show that it is receiving late, because it has applied everything it received either way.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R6")},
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
		Code: "location.member-site-unknown", Events: []RecoveryEvent{EventSiteDisaster},
		Item: ItemLocation, Verdict: ReadinessUnknown,
		Summary:  "nothing records which site this member is at, so nothing can say any copy of it is kept at another one",
		NextStep: "Record the site of this member's node, and the group's primary site. Until one of them is known, a copy that names its own site cannot be compared against anything.",
		Basis:    []ReadinessBasis{productRule(), nist53("CP-9(3)")},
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

	// --- the restore drill -------------------------------------------------
	//
	// The basis of every rule here was checked against the four documents, and
	// four citations this item used to carry were taken off it. 전자금융감독규정
	// 제23조제10항 asks for a drill that "재해복구센터로 실제 전환" -- actually
	// switches over to the recovery centre. 제24조제1항 asks for a 비상대응훈련
	// run against a 행동매뉴얼, a manual people follow. 행정안전부고시 제20조
	// defines its three drill forms as switching the live service over,
	// simulating it, or walking a scenario through with the people who would
	// do it. NIST SP 800-53 CP-4 tests "the plan" and "the readiness to
	// execute the plan". A restore drill does none of those, so citing them
	// here would tell a bank its yearly obligation was moving when it was not.
	//
	// What is cited instead is what actually asks for a copy to be read back:
	// CP-9(1), which stands on its own ("Test backup information … to verify
	// media reliability and information integrity"); CP-10(4), for restoring
	// within a time period; RA-SS-R5 ("Perform a periodic test restore … and
	// that it meets the required timeframe"); DP-SS-R3(b), which asks for "a
	// complete recovery of the dataset to a sandbox recovery environment";
	// 전자금융감독규정 제13조제1항제7호 ("주요 백업 전산자료에 대하여 정기적으로
	// 검증할 것"); and 행정안전부고시 제19조제4항, which asks for the result to
	// be confirmed and the confirmation kept. CP-9(2) is kept where a drill
	// restores "selected system functions", with the note that its own words
	// put it inside contingency plan testing.
	{
		// Unknown and not needs-work, and the reason is the rule this whole
		// engine is held to: taking evidence away must never improve an
		// answer. restore-test.setup-changed and
		// restore-test.point-not-measured are unknown, because neither can
		// say whether a recovery works; if the absence of a drill ranked
		// better than either of them, deleting the drill record of a group
		// whose setup had moved on would make that group look better than it
		// was. Nothing has read a copy of this group back, so nothing here
		// can answer the question: that is what unknown means.
		Code: "restore-test.not-recorded", Item: ItemRestoreTest, Verdict: ReadinessUnknown,
		Summary:  "nothing records a restore drill of this group, so no copy of it has been read back",
		NextStep: "Run a restore drill of this group and record it. A copy nobody has read back is not a copy anybody has.",
		Basis: []ReadinessBasis{
			productRule(), nist53("CP-9(1)"), nist209("RA-SS-R5"), nist209("DP-SS-R3"),
			generalRule("제19조제4항"), financeRule("제13조제1항제7호"),
		},
	},
	{
		Code: "restore-test.failed", Item: ItemRestoreTest, Verdict: ReadinessNotRecoverable,
		Summary: "a restore drill of this group was run and the copy did not come back",
		NextStep: "Read the drill's own reason and fix what it found before anything else: " +
			"every other item here infers from what a backup tool said about its own files, and this is the one that read a copy back.",
		Basis: []ReadinessBasis{
			productRule(), nist53("CP-9(1)"), nist53("CP-9(2)"), nist209("RA-SS-R5"),
			financeRule("제13조제1항제7호"),
		},
	},
	{
		Code: "restore-test.unreadable", Item: ItemRestoreTest, Verdict: ReadinessUnknown,
		Summary:  "this group's restore drill records did not read back, so what the last drill came to is not known",
		NextStep: "Check the server's own logs for what failed to read. A drill record that cannot be read is not a drill that failed, and it is not one that passed either.",
		Basis:    []ReadinessBasis{productRule(), generalRule("제19조제4항")},
	},
	{
		Code: "restore-test.left-data-behind", Item: ItemRestoreTest, Verdict: ReadinessNeedsWork,
		Summary: "a restore drill left what it restored on the host",
		NextStep: "Remove what the drill restored from that host and check the drill directory by hand. " +
			"A drill restores real customer data, and 전자금융감독규정 제13조제1항제8호 asks for test data to be deleted as soon as the test ends.",
		Basis: []ReadinessBasis{
			productRule(), financeRule("제13조제1항제8호"), nist209("DP-SS-R3"),
		},
	},
	{
		Code: "restore-test.stale", Item: ItemRestoreTest, Verdict: ReadinessNeedsWork,
		Summary:  "the last restore drill of this group that worked is older than a copy of it has to be read back",
		NextStep: "Run a restore drill of this group again. What the last one proved was about the setup it ran against, and setups move.",
		Basis: []ReadinessBasis{
			nist209("DP-SS-R3"), nist209("RA-SS-R5"), nist53("CP-9(1)"), financeRule("제13조제1항제7호"),
		},
	},
	{
		Code: "restore-test.setup-changed", Item: ItemRestoreTest, Verdict: ReadinessUnknown,
		Summary:  "the last restore drill that worked no longer describes what this group holds now",
		NextStep: "Run a restore drill against the setup as it is now. A drill is evidence about the version, the tool and the amount of data it ran against.",
		Basis: []ReadinessBasis{
			productRule(), nist209("RA-SS-R5"), nist209("RA-SS-R12"),
		},
	},
	{
		Code: "restore-test.primary-site-only", Item: ItemRestoreTest, Verdict: ReadinessNeedsWork,
		// Only where a site disaster is the event: a drill beside the primary
		// answers a server failure and data damage perfectly well, and it is
		// the day the primary site is gone that it says nothing about.
		Events:   []RecoveryEvent{EventSiteDisaster},
		Summary:  "no restore drill of this group has run at its recovery site, so nothing proves the copies can be read there",
		NextStep: "Run a restore drill on a host at the recovery site. A copy that restores beside the primary has not been shown to restore where it would have to.",
		Basis: []ReadinessBasis{
			productRule(), nist209("RA-SS-R5"), nist53("CP-9(1)"), financeRule("제23조제8항"),
		},
	},
	{
		Code: "restore-test.slower-than-the-target", Item: ItemRestoreTest, Verdict: ReadinessMissesTarget,
		// Data damage is the one event where a restore is always the recovery,
		// so the restore's own time is the floor under the whole recovery
		// rather than one branch of it.
		Events:   []RecoveryEvent{EventDataDamage},
		Summary:  "restoring this group took longer than its recovery time target, before anything else a recovery needs",
		NextStep: "Either shorten the restore -- more parallelism, a closer repository, a smaller chain -- or raise the target to one this restore can meet. The measured time is the restore alone.",
		Basis: []ReadinessBasis{
			nist209("RA-SS-R5"), nist53("CP-10(4)"), financeRule("제23조제9항"),
		},
	},
	{
		Code: "restore-test.point-not-measured", Item: ItemRestoreTest, Verdict: ReadinessUnknown,
		Summary:  "the restore drill reached a write-ahead log position the restored database could put no time against",
		NextStep: "Nothing is wrong on the host. Read this with the freshness item: the drill proves the copy restores, and the recovery point comes from the backup's own records rather than from the drill.",
		Basis:    []ReadinessBasis{productRule(), nist209("RA-SS-R5")},
	},
}

// The two failover items' rules live in failover_readiness.go, beside the code
// that fires them, and are joined to the table here. A variable's initialiser
// runs before every init in the package, so the table is whole before anything
// reads it.
func init() { ReadinessRules = append(ReadinessRules, failoverReadinessRules...) }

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
}

// What used to be here: `unchecked.failover-path`, "whether the failover itself
// works -- addresses, DNS, routing -- is not read yet". It is now two items
// that are read: ItemFailoverPath from the group's own plan generator, and
// ItemFailoverTest from what its recorded switches came to. See
// failover_readiness.go.

// EvaluateReadiness judges one group. It reads nothing and writes nothing: the
// caller gathers the evidence, and a test gathers it from literals. Now is the
// only clock.
func EvaluateReadiness(in ReadinessInput) GroupReadiness {
	eval := &readinessEval{in: in, written: map[string]bool{}, blocked: map[string]bool{}}
	eval.judge()
	return eval.assemble()
}

// readinessEval is one evaluation in progress. It exists so that each rule
// below reads as a rule: ask one question of the evidence, and where the answer
// is bad, add the row of ReadinessRules that says so. Nothing outside that
// table decides a verdict.
type readinessEval struct {
	in ReadinessInput
	// findings in the order they were found, and the keys already written, so
	// one fact reached from two directions is reported once.
	findings []ReadinessFinding
	written  map[string]bool
	// blocked is an (event, item) whose question could not be asked at all,
	// because the evidence it reads could not be read. Such an item never
	// reads ready. An item nothing judged that shows as a pass is the same lie
	// as a false ready, told one level down where it is harder to see.
	blocked map[string]bool
}

func (e *readinessEval) judge() {
	if !e.in.ProfileKnown {
		e.add("evidence.profile-unknown", e.groupSubject(),
			fmt.Sprintf("this group is pinned to version %d of the %s profile, which this server no longer defines, so nothing here is judged against its figures",
				e.in.Group.ProfileVersion, e.in.Group.ProfileID),
			nil, []ReadinessEvidence{{Kind: EvidenceGroup, Name: e.in.Group.Name}})
	}
	nodes := e.gateNodes()
	sources := e.readSources(nodes)
	members := e.readMembers(nodes)
	e.judgeCoverage(members, sources)
	e.judgeFreshness(members, sources)
	e.judgeIntegrity(members, sources)
	e.judgeLocation(members, sources)
	e.judgeRestoreTest()
	e.judgeFailoverPath()
	e.judgeFailoverDrill()
}

// add writes the finding a rule makes about one subject, for every event the
// rule fires on.
func (e *readinessEval) add(code, subject, reason string, figures map[string]int64, evidence []ReadinessEvidence) {
	e.addStep(code, subject, reason, "", figures, evidence)
}

// addStep is add with a next step of its own, for the one rule whose next step
// depends on the group's profile rather than on the rule alone.
func (e *readinessEval) addStep(code, subject, reason, nextStep string, figures map[string]int64, evidence []ReadinessEvidence) {
	rule, found := ReadinessRuleFor(code)
	if !found {
		// Unreachable: a domain test asserts every emitted code resolves. A
		// finding with no rule would carry no verdict, no basis and no next
		// step, so it is dropped rather than shown as an empty row.
		return
	}
	events := rule.Events
	if len(events) == 0 {
		events = RecoveryEvents
	}
	if nextStep == "" {
		nextStep = rule.NextStep
	}
	for _, event := range events {
		key := string(event) + "\x1f" + code + "\x1f" + subject
		if e.written[key] {
			continue
		}
		e.written[key] = true
		e.findings = append(e.findings, ReadinessFinding{
			Code: code, Event: event, Item: rule.Item, Verdict: rule.Verdict,
			Subject: subject, Reason: reason, Figures: copyFigures(figures),
			NextStep: nextStep, Basis: e.basisFor(rule.Basis), Evidence: evidence,
		})
	}
}

func copyFigures(figures map[string]int64) map[string]int64 {
	if len(figures) == 0 {
		return nil
	}
	copied := make(map[string]int64, len(figures))
	for name, value := range figures {
		copied[name] = value
	}
	return copied
}

// basisFor keeps the basis a group on this profile may be shown. The Korean
// finance articles bind banks and nobody else. It reads the group's profile id
// rather than the loaded profile, because a group pinned to a version this
// server no longer defines still chose a profile, and the articles that bind
// it do not depend on the version.
func (e *readinessEval) basisFor(basis []ReadinessBasis) []ReadinessBasis {
	kept := make([]ReadinessBasis, 0, len(basis))
	for _, one := range basis {
		if one.citableFor(e.in.Group.ProfileID) {
			kept = append(kept, one)
		}
	}
	return kept
}

// block marks items whose question could not be asked. It is called wherever
// the engine would otherwise have to guess, and it is why an unreadable node
// leaves every item about it unknown rather than leaving four of them ready.
func (e *readinessEval) block(items ...ReadinessItem) {
	for _, event := range RecoveryEvents {
		for _, item := range items {
			if slices.Contains(EventItems[event], item) {
				e.blocked[string(event)+"\x1f"+string(item)] = true
			}
		}
	}
}

func (e *readinessEval) groupSubject() string {
	if e.in.Group.Name != "" {
		return e.in.Group.Name
	}
	return e.in.Group.ID
}

// assemble gathers the findings into the three events, each over its own items,
// worst item deciding the event and worst event deciding the group.
func (e *readinessEval) assemble() GroupReadiness {
	target := TargetOf(e.in.Group, e.in.Now)
	result := GroupReadiness{
		Target:  &target,
		GroupID: e.in.Group.ID, GroupName: e.in.Group.Name, EvaluatedAt: e.in.Now,
		Verdict: ReadinessReady, Events: []EventReadiness{}, NotChecked: e.notChecked(),
		Due: e.failoverDue(),
	}
	for _, event := range RecoveryEvents {
		judged := EventReadiness{Event: event, Verdict: ReadinessReady, Items: []ItemReadiness{}}
		for _, item := range EventItems[event] {
			answer := ItemReadiness{Item: item, Verdict: ReadinessReady, Findings: []ReadinessFinding{}}
			if e.blocked[string(event)+"\x1f"+string(item)] {
				answer.Verdict = ReadinessUnknown
			}
			for _, finding := range e.findings {
				if finding.Event == event && finding.Item == item {
					answer.Findings = append(answer.Findings, finding)
					answer.Verdict = WorseOf(answer.Verdict, finding.Verdict)
				}
			}
			sort.SliceStable(answer.Findings, func(i, j int) bool {
				if answer.Findings[i].Code != answer.Findings[j].Code {
					return answer.Findings[i].Code < answer.Findings[j].Code
				}
				return answer.Findings[i].Subject < answer.Findings[j].Subject
			})
			judged.Verdict = WorseOf(judged.Verdict, answer.Verdict)
			judged.Items = append(judged.Items, answer)
		}
		result.Verdict = WorseOf(result.Verdict, judged.Verdict)
		result.Events = append(result.Events, judged)
	}
	return result
}

// notChecked is every question this product cannot answer yet, with the basis
// this group's profile may be shown.
func (e *readinessEval) notChecked() []ReadinessUnchecked {
	listed := make([]ReadinessUnchecked, 0, len(ReadinessUncheckedItems))
	for _, unchecked := range ReadinessUncheckedItems {
		unchecked.Basis = e.basisFor(unchecked.Basis)
		listed = append(listed, unchecked)
	}
	return listed
}

// ---------------------------------------------------------------------------
// Is this evidence at all?
// ---------------------------------------------------------------------------

// readinessNodeState is one node and whether its report may be judged from.
type readinessNodeState struct {
	node     ReadinessNode
	evidence ReadinessNodeEvidence
	readable bool
}

func (s readinessNodeState) subject() string { return s.node.displayName() }

func (n ReadinessNode) displayName() string {
	if n.Name != "" {
		return n.Name
	}
	return n.ID
}

// report is the readable report, or nil.
func (s readinessNodeState) report() *ProtectionReport {
	if !s.readable || s.evidence.Report == nil {
		return nil
	}
	return &s.evidence.Report.Report
}

// gateNodes decides, for every node this group touches, whether anything it
// says describes now. Each answer is exclusive: an offline node whose last
// report is also stale is one piece of news, and the first cause is the one
// somebody acts on.
func (e *readinessEval) gateNodes() map[string]readinessNodeState {
	states := map[string]readinessNodeState{}
	for _, id := range e.nodeIDs() {
		states[id] = e.gateNode(id)
	}
	return states
}

// nodeIDs is every node this group touches, members first and then sources, in
// the order they are written down. Nothing here iterates a map, so the same
// evidence is always judged in the same order.
func (e *readinessEval) nodeIDs() []string {
	ids := []string{}
	for _, member := range e.sortedMembers() {
		if !slices.Contains(ids, member.NodeID) {
			ids = append(ids, member.NodeID)
		}
	}
	for _, source := range e.in.Group.Sources {
		if source.NodeID != "" && !slices.Contains(ids, source.NodeID) {
			ids = append(ids, source.NodeID)
		}
	}
	return ids
}

// sortedMembers is the group's members in a fixed order: the order a recovery
// would start them in, then the node and the service, so two members that
// share a start order never swap between evaluations.
func (e *readinessEval) sortedMembers() []ProtectionMember {
	members := append([]ProtectionMember{}, e.in.Members...)
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].StartOrder != members[j].StartOrder {
			return members[i].StartOrder < members[j].StartOrder
		}
		if members[i].NodeID != members[j].NodeID {
			return members[i].NodeID < members[j].NodeID
		}
		return members[i].Service < members[j].Service
	})
	return members
}

func (e *readinessEval) gateNode(id string) readinessNodeState {
	node, known := e.in.Nodes[id]
	if !known {
		node = ReadinessNode{ID: id, Name: id}
	}
	state := readinessNodeState{node: node, evidence: e.in.Evidence[id]}
	subject := state.subject()
	report := state.evidence.Report
	agent := []ReadinessEvidence{{Kind: EvidenceAgent, NodeID: id, Name: node.displayName()}}
	if report != nil {
		agent[0].ObservedAt = timePointer(report.ObservedAt)
		agent[0].ReceivedAt = timePointer(report.ReceivedAt)
	}
	limit := int64(ReadinessEvidenceMaxAge / time.Minute)
	switch {
	case !state.evidence.Online:
		e.add("evidence.node-offline", subject,
			fmt.Sprintf("the agent on %s is offline, so nothing it last reported describes this node now", subject),
			nil, agent)
	case state.evidence.Status == readinessStatusNotReporting:
		e.add("evidence.agent-not-reporting", subject,
			fmt.Sprintf("the agent on %s does not read recovery evidence at all, so nothing has been read of what protects it", subject),
			nil, agent)
	case report == nil || state.evidence.Status == readinessStatusAwaiting:
		e.add("evidence.no-report", subject,
			fmt.Sprintf("the agent on %s reads recovery evidence and has sent none yet", subject),
			nil, agent)
	case report.ObservedAt.After(e.in.Now.Add(ReadinessClockSkewLimit)):
		e.add("evidence.clock-skew", subject,
			fmt.Sprintf("the newest reading of %s is dated %s, which is ahead of this server, so no time in it can be trusted",
				subject, report.ObservedAt.UTC().Format(time.RFC3339)),
			map[string]int64{"ageMinutes": int64(e.in.Now.Sub(report.ObservedAt) / time.Minute)}, agent)
	case e.in.Now.Sub(report.ObservedAt) > ReadinessEvidenceMaxAge:
		age := int64(e.in.Now.Sub(report.ObservedAt) / time.Minute)
		e.add("evidence.report-stale", subject,
			fmt.Sprintf("the newest reading of %s is %d minutes old, past the %d minutes a report may be and still describe now",
				subject, age, limit),
			map[string]int64{"ageMinutes": age, "limitMinutes": limit}, agent)
	default:
		state.readable = true
	}
	if !state.readable {
		// Nothing about this node's copies, replicas or where they are kept
		// can be read, so those questions are not answered for anybody.
		e.block(ItemFreshness, ItemIntegrity, ItemLocation)
		return state
	}
	declaration := report.Report.Declaration
	declared := []ReadinessEvidence{{
		Kind: EvidenceDeclaration, NodeID: id, Name: node.displayName(),
		Source: declaration.Path, ObservedAt: timePointer(report.ObservedAt), Detail: declaration.Reason,
	}}
	switch declaration.State {
	case "missing":
		e.add("evidence.declaration-missing", subject,
			fmt.Sprintf("%s declares nothing to read at %s, so nothing was read of what protects it", subject, declaration.Path),
			nil, declared)
	case "unsafe-permissions":
		e.add("evidence.declaration-unsafe", subject,
			fmt.Sprintf("the declaration on %s may be written by somebody other than root, so it was refused rather than read", subject),
			nil, declared)
	case "malformed", "too-large":
		e.add("evidence.declaration-malformed", subject,
			fmt.Sprintf("the declaration on %s could not be read as a whole, so none of it was read", subject),
			nil, declared)
	}
	return state
}

func timePointer(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

// ---------------------------------------------------------------------------
// The usability filter: which copies and replicas are evidence of a recovery.
// ---------------------------------------------------------------------------

// How a copy's result word is read. It is the one protection word the contract
// does not close, because the script tells an operator that "--result and
// --type are your tool's own words". So these two lists are a reading of an
// open vocabulary rather than the vocabulary itself, they live in
// docs/contracts/agent-server.json under protectionCopyResults, and a test
// holds these to that file: the script, the docs and whatever judges the
// evidence have already drifted apart once.
//
// Absent is not failure. pgBackRest reports a copy's trouble in its own error
// field and restic reports no per-copy result at all, so "" means the tool
// states nothing about this copy, which is the normal case for both of them.
// Reading absent as failure would call every group either of them protects
// unrecoverable.
//
// A word in neither list is not read as either. Never as success, because that
// direction is a false ready; and never as a failed copy, because the tool did
// not say that, and telling an operator their backup failed when it wrote
// "complete" sends them to look at a backup that worked.
var (
	// ProtectionCopySucceeded holds only words that can mean nothing but
	// success. "done" and "completed" are excluded on purpose: a run can
	// complete with errors, and this is the one list that can produce a false
	// ready.
	ProtectionCopySucceeded = []string{"", "succeeded", "success", "ok"}
	ProtectionCopyFailed    = []string{"failed", "failure", "fail", "error", "aborted", "cancelled", "canceled", "timeout", "timed-out"}
)

// The three readings of a copy's result.
const (
	copyResultSucceeded    = "succeeded"
	copyResultFailed       = "failed"
	copyResultUnrecognised = "unrecognised"
)

// errorWords carries the tool's own error into a sentence a person reads. It is
// sanitized and capped by the agent before it leaves the node, so it travels
// into the finding as the tool wrote it.
// latestFailureWords says which of the two channels said the newest copy went
// wrong, because the fix is in a different place for each.
func latestFailureWords(copied ProtectionCopy) string {
	if readCopyResult(copied.Result) == copyResultFailed {
		return fmt.Sprintf(": the tool recorded it as %q%s", copied.Result, errorWords(copied.Error))
	}
	return errorWords(copied.Error)
}

func errorWords(reported string) string {
	if reported == "" {
		return ""
	}
	return ", and the tool reported: " + reported
}

// readCopyResult reads the tool's own word for a copy, case ignored and spaces
// trimmed, as the contract says to compare it.
func readCopyResult(result string) string {
	word := strings.ToLower(strings.TrimSpace(result))
	switch {
	case slices.Contains(ProtectionCopySucceeded, word):
		return copyResultSucceeded
	case slices.Contains(ProtectionCopyFailed, word):
		return copyResultFailed
	default:
		return copyResultUnrecognised
	}
}

// readinessSource is one declared source and what its evidence says.
type readinessSource struct {
	source ProtectionSource
	nodeID string
	// nodeName is what to call the node in a subject a person reads.
	nodeName string
	// read is false where the evidence could not be read: the node was
	// unreadable, no report mentions the source, or the source itself was
	// unreadable. Nothing is concluded from a source that was not read.
	read bool
	// copies that are evidence of a recovery, newest last as reported.
	usable []ProtectionCopy
	// backup is the observation, where this source is a backup.
	backup *ProtectionBackup
	// replica is set where this source is replication and a standby or a
	// primary's view of one was read.
	replica *readinessReplica
}

// readinessReplica is a standby as the evidence describes it: whether it is a
// candidate for a recovery at all, and where in time its recovery point is,
// with "cannot tell" kept apart from "behind".
type readinessReplica struct {
	nodeID string
	siteID string
	// usable is a standby that is connected and streaming. A cut-off standby, or
	// one the primary says is still catching up, is not a recovery point
	// whatever its byte counts say.
	usable bool
	// at is the newest moment this standby could be recovered to, and atKnown
	// says whether anything placed it there. A standby demonstrably behind with
	// nothing in the evidence to say how far behind in time has no point, which
	// is a different answer from having none at all.
	at      time.Time
	atKnown bool
	// behindBytes is the worst byte distance any reading gives. It is reported
	// and never converted: nothing here knows how fast the primary writes.
	behindBytes int64
	bytesKnown  bool
	// behindTransactions is the worst distance in transactions any reading
	// gives, which is the unit MySQL and MariaDB measure in: nothing in
	// either engine says how many bytes lie between two global transaction
	// identifiers, and nothing here knows how large a transaction is.
	//
	// It is a field of its own rather than behindBytes with a unit beside it,
	// because a distance read in the wrong unit is exactly the mistake this
	// product cannot afford, and two fields make it unwritable.
	behindTransactions int64
	transactionsKnown  bool
	// syncState is what the primary calls this standby, which is the only thing
	// that can promise a recovery point of zero. It is empty where no primary
	// view was read, because a standby does not know.
	syncState string
	// delaySeconds is how far behind its source a replica was deliberately
	// told to stay. It is nought on every ordinary replica, and on a delayed
	// one it is the whole reason the replica exists: for that long, and no
	// longer, it stands between a deletion and the data.
	delaySeconds int64
}

// behind is whether any reading gave a distance at all, in either unit.
func (r *readinessReplica) behind() bool { return r.bytesKnown || r.transactionsKnown }

// positionUnknown is a standby that is a candidate for a recovery and that
// nothing places in time. It is what blocks the questions a replica answers, and
// what replica.point-unknown reports.
func (r *readinessReplica) positionUnknown() bool { return r != nil && r.usable && !r.atKnown }

// synchronous is a standby the primary says the commit waits for. "quorum" is
// synchronous too: it is the same promise made by a group rather than by one.
func (r *readinessReplica) synchronous() bool {
	switch strings.ToLower(strings.TrimSpace(r.syncState)) {
	case "sync", "quorum":
		return true
	}
	return false
}

// asynchronous is a standby the primary says the commit does not wait for,
// which is a different statement from not knowing what it is.
func (r *readinessReplica) asynchronous() bool {
	return strings.EqualFold(strings.TrimSpace(r.syncState), "async")
}

// place keeps the earliest moment any channel pins the recovery point at, which
// is the worst of what is known.
func (r *readinessReplica) place(at time.Time) {
	if !r.atKnown || at.Before(r.at) {
		r.at, r.atKnown = at, true
	}
}

func (s readinessSource) subject() string {
	return fmt.Sprintf("%s %s on %s", s.source.Kind, s.source.Name, s.nodeName)
}

// tool is the backup tool the node reported for this source, or the kind the
// group declared where no report named one. Which of a copy's two times is its
// recovery point turns on it.
func (s readinessSource) tool() string {
	if s.backup != nil && s.backup.Tool != "" {
		return s.backup.Tool
	}
	return string(s.source.Kind)
}

// readSources reads every declared source's evidence and runs the usability
// filter over it, so that every item below reads only what is left.
func (e *readinessEval) readSources(nodes map[string]readinessNodeState) []readinessSource {
	primaryID := e.primaryIdentifier(nodes)
	standbySeen := e.standbySourceNames(nodes)
	read := make([]readinessSource, 0, len(e.in.Group.Sources))
	for _, source := range e.in.Group.Sources {
		read = append(read, e.readSource(source, nodes, primaryID, standbySeen))
	}
	return read
}

// primaryIdentifier is the identity of a primary this group protects, per
// engine, which is what a standby's own reading is compared against.
//
// It is keyed by engine because a group may hold a PostgreSQL cluster and a
// MySQL one at once, and the two identifiers are not comparable: comparing a
// MySQL replica against a PostgreSQL primary's system identifier would report
// every replica in such a group as a copy of a different cluster.
func (e *readinessEval) primaryIdentifier(nodes map[string]readinessNodeState) map[string]string {
	byEngine := map[string]string{}
	for _, id := range e.nodeIDs() {
		report := nodes[id].report()
		if report == nil {
			continue
		}
		for index := range report.Databases {
			database := &report.Databases[index]
			if database.State != ProtectionRead || database.Cluster == nil ||
				database.Cluster.Role != ProtectionRolePrimary {
				continue
			}
			if _, seen := byEngine[database.engine()]; !seen {
				byEngine[database.engine()] = database.Cluster.SystemIdentifier
			}
		}
	}
	return byEngine
}

// clusterFollows is the identity of the cluster a readable database holds a
// copy of, in the terms the server holding the original reports for itself.
//
// The two engines answer this from opposite ends, and reading one the other's
// way is the difference between a working product and one that calls every
// replica a copy of the wrong cluster:
//
//   - A PostgreSQL standby is a physical copy of its primary and carries the
//     same system identifier. The standby's own identifier is the answer.
//   - A MySQL or MariaDB replica is its own server with its own UUID, which
//     differs from its source's by design. Its own identifier answers a
//     different question, and the answer here is the identity it reports for
//     the server it believes it is following.
func clusterFollows(database *ProtectionDatabase) string {
	cluster := database.Cluster
	if cluster == nil {
		return ""
	}
	if database.engine() == ProtectionEnginePostgreSQL {
		return cluster.SystemIdentifier
	}
	if cluster.Standby != nil && cluster.Standby.Applier != nil {
		return cluster.Standby.Applier.SourceIdentifier
	}
	return ""
}

// standbySourceNames are the replication sources a standby reports for itself.
// A replica that reports for itself is demonstrably there, whatever the
// primary happens to call it: application_name is set in primary_conninfo and
// is under no obligation to match the name the declaration gives the cluster.
func (e *readinessEval) standbySourceNames(nodes map[string]readinessNodeState) []string {
	names := []string{}
	for _, source := range e.in.Group.Sources {
		if !source.Kind.IsReplication() {
			continue
		}
		report := nodes[source.NodeID].report()
		if report == nil {
			continue
		}
		for _, database := range report.Databases {
			if database.Name == source.Name && database.State == ProtectionRead &&
				database.Cluster != nil && database.Cluster.Role == ProtectionRoleStandby {
				names = append(names, source.Name)
			}
		}
	}
	return names
}

func (e *readinessEval) readSource(source ProtectionSource, nodes map[string]readinessNodeState,
	primaryID map[string]string, standbySeen []string) readinessSource {
	state := nodes[source.NodeID]
	read := readinessSource{source: source, nodeID: source.NodeID, nodeName: state.subject()}
	if !source.Kind.ReportsEvidence() {
		// An "other" source is a statement about something outside this
		// product. No report is ever expected for it and its absence is not a
		// gap; coverage.source-other says this product cannot read it.
		return read
	}
	report := state.report()
	if report == nil {
		// The node itself could not be read. gateNode has already said so and
		// blocked the items that would read this source.
		return read
	}
	if source.Kind.IsReplication() {
		return e.readReplicationSource(read, state, report, primaryID, standbySeen)
	}
	return e.readBackupSource(read, state, report)
}

func (e *readinessEval) readBackupSource(read readinessSource, state readinessNodeState,
	report *ProtectionReport) readinessSource {
	var found *ProtectionBackup
	for index := range report.Backups {
		if report.Backups[index].Name == read.source.Name {
			found = &report.Backups[index]
			break
		}
	}
	observed := timePointer(report.ObservedAt)
	if found == nil {
		e.add("evidence.source-not-reported", read.subject(),
			fmt.Sprintf("%s declares the source %q and no report from %s mentions it",
				e.groupSubject(), read.source.Name, state.subject()),
			nil, []ReadinessEvidence{{
				Kind: EvidenceNone, NodeID: read.nodeID, Name: read.source.Name,
				ObservedAt: observed, Detail: "no observation of this name in the node's newest report",
			}})
		e.block(ItemFreshness, ItemIntegrity, ItemLocation)
		return read
	}
	read.backup = found
	evidence := []ReadinessEvidence{{
		Kind: EvidenceReport, NodeID: read.nodeID, Name: found.Name, Source: found.Source,
		ObservedAt: timePointer(found.ObservedAt),
		Detail:     strings.TrimSpace(found.Reason + " " + found.Detail + " " + found.ToolError),
	}}
	// A tool that answered with an error about the repository as a whole and
	// listed nothing is a repository nobody read, whatever the observation's
	// own state says. Calling it "no copies" would read as not recoverable,
	// which is a wrong reason on the screen.
	if found.State == ProtectionUnreadable || (found.ToolError != "" && len(found.Copies) == 0) {
		e.add("evidence.source-unreadable", read.subject(),
			fmt.Sprintf("%s on %s could not be read, so nothing is known of the copies it holds",
				read.source.Name, state.subject()),
			nil, evidence)
		e.block(ItemFreshness, ItemIntegrity, ItemLocation)
		return read
	}
	// A tool that answered with an error and still listed copies is reporting a
	// problem about the repository, and the copy list is not an answer to it.
	// This is copy.errored one level up: the error was being dropped on the
	// floor whenever the tool managed to list anything at all, which is the
	// common case -- pgBackRest reports a missing WAL segment beside a perfectly
	// good list of full backups.
	if found.ToolError != "" {
		e.add("evidence.source-errored", read.subject(),
			fmt.Sprintf("%s on %s listed its copies and reported an error about the repository: %s",
				read.source.Name, state.subject(), found.ToolError),
			nil, evidence)
	}
	read.read = true
	read.usable = e.usableCopies(read, found, report)
	// What the source's own result file says about its timing. The operator
	// declared the window this is measured against, so a file outside it is
	// their own expectation being missed, and it is a different claim from
	// "the last copy is older than the objective": it stands whether the
	// group's recovery point objective is loose, tight or unset, and nothing
	// below suppresses it.
	//
	// future-dated and undated are deliberately left to copy.future-dated and
	// copy.undated, which test the same two conditions on the copy itself: a
	// file is future-dated exactly when its finish time is after the agent's
	// clock, and undated exactly when it has none. Checked, not missed.
	if file := found.File; file != nil && file.State == "stale" {
		e.add("freshness.result-file-stale", read.subject(),
			fmt.Sprintf("%s on %s last wrote a result %s, outside the window its own declaration on the node allows, which is evidence that the backup stopped running",
				read.source.Name, state.subject(), resultFileAgeWords(file)),
			resultFileFigures(file),
			[]ReadinessEvidence{{
				Kind: EvidenceReport, NodeID: read.nodeID, Name: found.Name, Source: found.Source,
				ObservedAt: file.WrittenAt, ReceivedAt: timePointer(found.ObservedAt),
				Detail: "the node declares this source should write a result more often than this",
			}})
	}
	return read
}

func resultFileAgeWords(file *ProtectionFile) string {
	if file.AgeSeconds == nil {
		return "longer ago than its declared window"
	}
	return Duration(int(*file.AgeSeconds/60)) + " ago"
}

func resultFileFigures(file *ProtectionFile) map[string]int64 {
	figures := map[string]int64{}
	if file.AgeSeconds != nil {
		figures["ageMinutes"] = *file.AgeSeconds / 60
	}
	if file.MaxAgeSeconds > 0 {
		figures["limitMinutes"] = file.MaxAgeSeconds / 60
	}
	if len(figures) == 0 {
		return nil
	}
	return figures
}

// usableCopies runs the filter over one source's copies. Every exclusion writes
// its own finding naming why, which is what lets "the newest copy is corrupt"
// and "there is no copy" be the same question asked twice rather than two
// branches that have to agree.
func (e *readinessEval) usableCopies(read readinessSource, backup *ProtectionBackup,
	report *ProtectionReport) []ProtectionCopy {
	usable := []ProtectionCopy{}
	// The agent stamps each observation, and a copy cannot have finished after
	// the reading that found it. The observation's own time is preferred so
	// that a round which took minutes does not read as a wrong clock.
	observedAt := report.ObservedAt
	// Never past the point where the reading itself is a wrong clock. The
	// report's own stamp is gated by evidence.clock-skew; this per-observation
	// stamp was not, so a backup stamped ten days ahead raised the bound with
	// it and every copy dated inside those ten days passed as timely.
	skewLimit := e.in.Now.Add(ReadinessClockSkewLimit)
	if backup.ObservedAt.After(observedAt) && !backup.ObservedAt.After(skewLimit) {
		observedAt = backup.ObservedAt
	}
	if observedAt.After(skewLimit) {
		observedAt = skewLimit
	}
	for _, copied := range backup.Copies {
		subject := e.copySubject(read, copied)
		evidence := []ReadinessEvidence{{
			Kind: EvidenceCopy, NodeID: read.nodeID, Name: copied.ID,
			Source: copied.Repository, ObservedAt: copied.FinishedAt,
			ReceivedAt: timePointer(observedAt), Detail: copied.Error,
		}}
		keep := true
		if copied.FinishedAt == nil {
			e.add("copy.undated", subject,
				fmt.Sprintf("copy %s of %s carries no finish time, so it cannot be placed in time",
					copied.ID, read.source.Name), nil, evidence)
			keep = false
		}
		// What the tool said about this copy, read from two fields that can
		// disagree. The result word is the tool's verdict and the error is its
		// own error channel, and a copy carrying an error is not evidence of a
		// recovery whatever its result says: a result file that says succeeded
		// and carries an error string is contradictory evidence, and the only
		// safe reading of a contradiction is that the error wins.
		//
		// This is not a corner. pgBackRest sets no result on any copy and
		// reports a copy's trouble in its error field alone, so for the
		// flagship backup tool the error is the only thing that ever says a
		// copy went wrong.
		result := readCopyResult(copied.Result)
		switch {
		case result == copyResultFailed:
			// copy.failed and copy.errored are the same news -- the tool says
			// this copy went wrong -- so only the tool's own verdict is
			// reported, carrying the error text it came with.
			e.add("copy.failed", subject,
				fmt.Sprintf("the tool recorded copy %s of %s as %q%s",
					copied.ID, read.source.Name, copied.Result, errorWords(copied.Error)),
				nil, evidence)
			keep = false
		case copied.Error != "":
			e.add("copy.errored", subject,
				fmt.Sprintf("the tool recorded an error against copy %s of %s%s",
					copied.ID, read.source.Name, errorWords(copied.Error)),
				nil, evidence)
			keep = false
		}
		// Whether the result is a word this product reads is a different
		// question from whether the tool reported an error, and it asks the
		// operator for a different thing, so it is reported beside the error
		// rather than instead of it.
		if result == copyResultUnrecognised {
			e.add("copy.result-unrecognised", subject,
				fmt.Sprintf("the tool recorded copy %s of %s as %q, which is a word this product does not recognise, so it says neither that the copy worked nor that it failed",
					copied.ID, read.source.Name, copied.Result),
				nil, evidence)
			keep = false
		}
		if copied.SizeBytes != nil && *copied.SizeBytes == 0 {
			e.add("copy.size-zero", subject,
				fmt.Sprintf("copy %s of %s holds zero bytes", copied.ID, read.source.Name),
				map[string]int64{"sizeBytes": 0}, evidence)
			keep = false
		}
		// Both of a copy's times are read against the reading that found it,
		// because both of them are recovery points: a file copy restores to the
		// moment it started, so a start time dated after the reading is the same
		// wrong clock as a finish time dated after it.
		if dated := copyDatedAfter(copied, observedAt); dated != nil {
			e.add("copy.future-dated", subject,
				fmt.Sprintf("copy %s of %s is dated %s, after the reading that found it, so a clock is wrong",
					copied.ID, read.source.Name, dated.UTC().Format(time.RFC3339)), nil, evidence)
			keep = false
		}
		if e.baseMissing(backup, copied) {
			e.add("copy.base-missing", subject,
				fmt.Sprintf("copy %s of %s is a %s whose full base %s is not in the repository, so it restores nothing",
					copied.ID, read.source.Name, copied.Type, copyBaseLabel(copied.ID)), nil, evidence)
			keep = false
		}
		if from, broken := e.chainBroken(backup, copied); broken {
			e.add("copy.chain-broken", subject,
				fmt.Sprintf("copy %s of %s starts at log sequence number %d and no copy beside it ends there, so the chain it continues is incomplete and it restores nothing",
					copied.ID, read.source.Name, from),
				map[string]int64{"fromLsn": from}, evidence)
			keep = false
		}
		if keep {
			usable = append(usable, copied)
		}
	}
	return usable
}

// chainBroken reports whether an incremental physical copy continues a chain
// that is not all here, and the log sequence number it starts from.
//
// This is baseMissing's counterpart for XtraBackup and mariabackup, and it
// asks the question a different way because the evidence is different.
// pgBackRest names the full backup an increment was taken against in the
// increment's own label, so the check there is whether a copy with that label
// is present. XtraBackup names nothing: what it records is the log sequence
// number each copy spans, and an incremental's from_lsn is its base's to_lsn.
// So a chain is whole when every incremental starts where some other copy
// ends, and an orphan is an incremental that starts at a number no copy
// beside it reaches.
//
// Without this, a node holding an orphaned incremental reports the two
// figures that prove it is orphaned and is judged as though the base were
// there -- the evidence being better than the verdict built on it, which is
// the one failure this product exists to prevent.
//
// Two silences, both of which would otherwise be false alarms:
//
// It never fires on a truncated copy list, for the same reason baseMissing
// does not. The cap keeps the newest copies, so a base past the cap is a cap
// that bit rather than a repository that lost its base, and a site with a
// long retention would be told its chain is broken every round. A finding
// that cries wolf every round is how operators learn to ignore the product.
//
// It never fires where from_lsn is absent. Nil there means the metadata did
// not say, not that the copy starts from nowhere: an absent figure is a
// reading nobody took, and this product does not convict on one.
//
// Found and specified by the agent that wrote the reader, which reports
// fromLsn and toLsn for exactly this purpose; the check lives here because
// the engine is where a verdict is decided.
func (e *readinessEval) chainBroken(backup *ProtectionBackup, copied ProtectionCopy) (int64, bool) {
	if backup.Tool != "xtrabackup" || copied.XtraBackup == nil {
		return 0, false
	}
	from := copied.XtraBackup.FromLSN
	if from == nil {
		return 0, false
	}
	// Only an incremental continues a chain. A full copy starts from nought
	// and continues nothing, and reading one as an orphan would condemn the
	// first backup on every node. backup_type is the authority on which this
	// is, and the nought is checked as well rather than instead: a tool that
	// spelled the type differently would otherwise have every full copy of
	// its convicted on a figure that means "the beginning".
	if !strings.EqualFold(strings.TrimSpace(copied.Type), "incremental") {
		return 0, false
	}
	if *from == 0 {
		return 0, false
	}
	if backup.CopiesTruncated {
		return 0, false
	}
	for _, other := range backup.Copies {
		if other.ID == copied.ID || other.XtraBackup == nil || other.XtraBackup.ToLSN == nil {
			continue
		}
		if *other.XtraBackup.ToLSN == *from {
			return 0, false
		}
	}
	return *from, true
}

// baseMissing reports whether an incremental or differential copy's full base
// is absent from the copies reported beside it.
//
// It never fires on a truncated list: the cap keeps the newest copies, so a
// base that fell off the end is a cap that bit and not a repository that lost
// its base, and reporting one as the other would send somebody looking in the
// wrong place.
func (e *readinessEval) baseMissing(backup *ProtectionBackup, copied ProtectionCopy) bool {
	// pgBackRest only. The label-before-the-underscore convention is
	// pgBackRest's, restic reports every snapshot as type "snapshot", and a
	// result file's type is the operator's own word, so a script writing
	// "incr" would otherwise have pgBackRest's label parsing applied to an id
	// that means nothing of the kind.
	if backup.Tool != "pgbackrest" {
		return false
	}
	switch strings.ToLower(copied.Type) {
	case "incr", "diff", "incremental", "differential":
	default:
		return false
	}
	if backup.CopiesTruncated {
		return false
	}
	base := copyBaseLabel(copied.ID)
	if base == copied.ID {
		// An incremental that does not name the full backup it was taken
		// against: nothing here proves the base is there.
		return true
	}
	for _, other := range backup.Copies {
		if other.ID == base {
			return false
		}
	}
	return true
}

// copyDatedAfter is the time on a copy that is later than the reading that found
// it, or nil where neither is. The earlier of the two is reported where both
// are, because the first wrong figure is the one somebody looks at.
func copyDatedAfter(copied ProtectionCopy, observedAt time.Time) *time.Time {
	var dated *time.Time
	for _, at := range []*time.Time{copied.StartedAt, copied.FinishedAt} {
		if at == nil || !at.After(observedAt) {
			continue
		}
		if dated == nil || at.Before(*dated) {
			dated = at
		}
	}
	return dated
}

// copyRecoveryPoint is the moment a copy would restore a member to, which is not
// always the moment the copy finished.
//
// A tool that copies files copies them as they were when it started. restic
// walks a tree while the tree is being written to, and a result file carries
// whatever word a script chose, so data written after the copy began may be in
// it and may not, and the finish time is a recovery point newer than anything
// the copy can deliver. The start time is the point such a copy is certain of.
//
// pgBackRest is the exception and the reason is the tool's own promise rather
// than this product's opinion: a backup carries the write-ahead log needed to
// make the cluster consistent at its stop point, so a restore of it lands on the
// moment it finished.
//
// A copy that records only a finish time is placed at it and said to be
// approximate, because the real point is earlier by however long the run took
// and nothing in the evidence says how long that was.
func copyRecoveryPoint(tool string, copied ProtectionCopy) (at time.Time, approximate, ok bool) {
	if copyConsistentAtFinish(tool, copied) {
		if copied.FinishedAt != nil {
			return *copied.FinishedAt, false, true
		}
		if copied.StartedAt != nil {
			return *copied.StartedAt, false, true
		}
		return time.Time{}, false, false
	}
	if copied.StartedAt != nil {
		return *copied.StartedAt, false, true
	}
	if copied.FinishedAt != nil {
		return *copied.FinishedAt, true, true
	}
	return time.Time{}, false, false
}

// copyConsistentAtFinish is a copy that restores to the moment it finished,
// rather than one whose newest certain data is from when it began.
//
// It is a property of the copy and not only of the tool, which is what reading
// a second engine taught. pgBackRest promises it for every backup: the backup
// carries the write-ahead log needed to make the cluster consistent at its
// stop point.
//
// XtraBackup and mariabackup promise it only for a copy somebody has
// prepared. The tool copies data files while they change and writes the redo
// log alongside them, and applying that log is a separate command an operator
// runs afterwards. Until it has been run the copy is a directory of
// inconsistent files that will not start, and on disk it looks exactly like
// one that would. So an unprepared copy is read as copying files while they
// change -- which is what it did -- and a copy whose backup_type nobody has
// taught the agent is read the same way, because the safer reading of a word
// this product does not know is the one that promises less.
//
// Every other tool, and every tool this product does not know, is read as
// copying files while they change.
func copyConsistentAtFinish(tool string, copied ProtectionCopy) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "pgbackrest":
		return true
	case "xtrabackup":
		prepared := copied.XtraBackup != nil && copied.XtraBackup.Prepared != nil &&
			*copied.XtraBackup.Prepared
		return prepared
	}
	return false
}

// copyBaseLabel is the full backup an incremental was taken against, which
// pgBackRest writes into the label before the underscore.
func copyBaseLabel(id string) string {
	if cut := strings.Index(id, "_"); cut > 0 {
		return id[:cut]
	}
	return id
}

func (e *readinessEval) copySubject(read readinessSource, copied ProtectionCopy) string {
	return fmt.Sprintf("%s copy %s on %s", read.source.Name, copied.ID, read.nodeName)
}

func (e *readinessEval) readReplicationSource(read readinessSource, state readinessNodeState,
	report *ProtectionReport, primaryID map[string]string, standbySeen []string) readinessSource {
	var found *ProtectionDatabase
	for index := range report.Databases {
		if report.Databases[index].Name == read.source.Name {
			found = &report.Databases[index]
			break
		}
	}
	observed := timePointer(report.ObservedAt)
	if found == nil {
		// Not for data damage. A replication source could never have answered
		// that question -- a replica holds the current state of the data and
		// the current state is what the damage is -- so hearing nothing about
		// one leaves the deletion question exactly as well answered as before.
		// Reporting it there told an operator the question was open when the
		// answer was in, which is the same softening as blocking freshness on
		// an unreadable standby position, one door along.
		for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
			e.addForEvent(event, "evidence.source-not-reported", read.subject(),
				fmt.Sprintf("%s declares the replication source %q and no report from %s mentions it",
					e.groupSubject(), read.source.Name, state.subject()),
				nil, []ReadinessEvidence{{
					Kind: EvidenceNone, NodeID: read.nodeID, Name: read.source.Name,
					ObservedAt: observed, Detail: "no cluster of this name in the node's newest report",
				}})
			e.blockFor(event, ItemFreshness)
			e.blockFor(event, ItemIntegrity)
			e.blockFor(event, ItemLocation)
		}
		return read
	}
	evidence := []ReadinessEvidence{{
		Kind: EvidenceReplica, NodeID: read.nodeID, Name: found.Name, Source: found.Source,
		ObservedAt: timePointer(found.ObservedAt),
		Detail:     strings.TrimSpace(found.Reason + " " + found.Detail),
	}}
	if found.State == ProtectionUnreadable || found.Cluster == nil {
		e.add("evidence.source-unreadable", read.subject(),
			fmt.Sprintf("the cluster %s on %s could not be read, so nothing is known of the replication that protects this group",
				read.source.Name, state.subject()),
			nil, evidence)
		e.block(ItemFreshness, ItemIntegrity, ItemLocation)
		return read
	}
	read.read = true
	e.judgeMembership(read, state, found, evidence)
	switch found.Cluster.Role {
	case ProtectionRoleStandby:
		read.replica = e.judgeStandby(read, state, found, primaryID, evidence)
	case ProtectionRolePrimary:
		read.replica = e.judgePrimarysView(read, state, found, standbySeen, evidence)
	}
	return read
}

// readinessPrimaryView is what a readable primary of one cluster says about one
// standby, and the moment it said it. The moment travels with the figures
// because the two nodes report at different times: a delay measured a minute ago
// places the recovery point a minute ago and not now.
type readinessPrimaryView struct {
	found      bool
	observedAt time.Time
	nodeID     string
	nodeName   string
	currentLSN string
	replica    ProtectionReplica
	// primaryGTID is the source's own transaction set, which is what a MySQL
	// or MariaDB replica's received set is measured against. It is the
	// counterpart of currentLSN and is counted in transactions, because
	// nothing in either engine says how many bytes lie between two
	// identifiers.
	primaryGTID *ProtectionGTID
	// semiSync is the source's promise about a commit it has acknowledged.
	// Unlike PostgreSQL, where each standby carries its own sync_state, these
	// engines make the promise source-wide, so it is read from the source and
	// not from the standby's row.
	semiSync *ProtectionSemiSync
}

// primaryViewOf is the primary's own view of one standby, found among the nodes
// this group touches.
//
// A primary is matched to the standby by the identity of the cluster the
// standby holds a copy of, because a group can hold more than one cluster and
// more than one engine. The standby inside it is matched three ways in turn:
//
//   - By the identity it reports for itself, where the primary named one.
//     This is the only match that holds for MySQL and MariaDB with more than
//     one replica, because neither engine has anything an operator can set to
//     the name this product knows a replica by.
//   - By the name the group gave the source, which is how PostgreSQL matches:
//     application_name is set in primary_conninfo.
//   - Failing both, by being the only standby the primary has. A primary with
//     exactly one standby is talking about this one whatever it calls it, and
//     a name is under no obligation to match the declaration.
func (e *readinessEval) primaryViewOf(sourceName string, database *ProtectionDatabase) readinessPrimaryView {
	engine, follows := database.engine(), clusterFollows(database)
	own := ""
	if database.Cluster != nil {
		own = database.Cluster.SystemIdentifier
	}
	for _, id := range e.nodeIDs() {
		state := e.nodeStateFor(id)
		report := state.report()
		if report == nil {
			continue
		}
		for index := range report.Databases {
			candidate := &report.Databases[index]
			cluster := candidate.Cluster
			if candidate.State != ProtectionRead || cluster == nil ||
				cluster.Role != ProtectionRolePrimary || cluster.Primary == nil {
				continue
			}
			// A primary of another engine is not this standby's source
			// however its identifiers happen to read.
			if candidate.engine() != engine {
				continue
			}
			if follows != "" && cluster.SystemIdentifier != "" &&
				cluster.SystemIdentifier != follows {
				continue
			}
			view := readinessPrimaryView{
				found: true, observedAt: candidate.ObservedAt, nodeID: id,
				nodeName: state.subject(), currentLSN: cluster.Primary.CurrentLSN,
				primaryGTID: cluster.Primary.GTID, semiSync: cluster.Primary.SemiSync,
			}
			standbys := cluster.Primary.Standbys
			if at, ok := matchStandby(standbys, own, sourceName); ok {
				view.replica = standbys[at]
				return view
			}
		}
	}
	return readinessPrimaryView{}
}

// matchStandby is which of a primary's standbys is the one being judged, by
// the three matches primaryViewOf describes, in that order.
func matchStandby(standbys []ProtectionReplica, identity, sourceName string) (int, bool) {
	if identity != "" {
		for index := range standbys {
			if standbys[index].Identifier == identity {
				return index, true
			}
		}
	}
	for index := range standbys {
		if standbys[index].ApplicationName == sourceName {
			return index, true
		}
	}
	if len(standbys) == 1 {
		return 0, true
	}
	return 0, false
}

// judgeStandby works out where in time a standby's recovery point is, from every
// reading that says anything about it.
//
// The distinction the whole function turns on is between a reading that **pins**
// the point and one that only **bounds** it. The primary's own measurement of the
// delay pins it: at that primary's observation, this standby had replayed the
// write-ahead log the primary flushed that long before. Everything the standby
// says about itself bounds it at best, because a standby has applied everything
// it received either way -- over a slow link it reports nothing waiting while
// holding none of the recent data, exactly as a cut-off one does, and an idle
// primary writes no transactions so the last replayed transaction climbs on a
// standby that is byte-for-byte current.
//
// So the primary is the authority on distance. Where it says this standby is
// behind and nothing measures that in time, the point is unknown, whatever the
// standby's own figures would otherwise have placed it at. Where no primary could
// be read, a connected standby with nothing waiting to be replayed is placed at
// the moment its receiver last heard from its primary -- which keeps an idle,
// caught-up standby current, and places a standby whose link has gone quiet back
// where it really is.
func (e *readinessEval) judgeStandby(read readinessSource, state readinessNodeState,
	database *ProtectionDatabase, primaryID map[string]string, evidence []ReadinessEvidence) *readinessReplica {
	cluster := database.Cluster
	replica := &readinessReplica{nodeID: read.nodeID, siteID: state.node.SiteID}
	standby := cluster.Standby
	if standby == nil {
		return replica
	}
	expected := primaryID[database.engine()]
	if follows := clusterFollows(database); expected != "" && follows != "" && follows != expected {
		e.add("replica.identity-mismatch", read.subject(),
			fmt.Sprintf("the standby %s on %s is a copy of the cluster %s and the primary this group protects reports %s, so it is a copy of a different cluster",
				read.source.Name, state.subject(), follows, expected),
			nil, evidence)
		return replica
	}
	if !standby.Upstream.Connected {
		e.add("replica.disconnected", read.subject(),
			fmt.Sprintf("the standby %s on %s has no running receiver, so it is cut off from its primary whatever its byte counts say",
				read.source.Name, state.subject()),
			nil, evidence)
		return replica
	}
	replica.usable = true
	if standby.Applier != nil {
		replica.delaySeconds = standby.Applier.DelaySeconds
	}
	// What the standby says about itself first, because it is what the primary's
	// figures have to be read against. The figure can be negative for a moment
	// after a standby starts, which is still nothing waiting.
	waiting := standby.PendingReplayBytes != nil && *standby.PendingReplayBytes > 0
	if waiting {
		replica.behindBytes, replica.bytesKnown = *standby.PendingReplayBytes, true
	}
	// The same statement in the unit MySQL and MariaDB can make it in. It is
	// read beside the byte figure and not instead, because a replica whose
	// read and applied positions are in different files of its source's
	// binary log has no byte figure at all and this is then the only reading
	// that says it is not caught up.
	if pending := applierPending(standby.Applier); pending > 0 {
		replica.behindTransactions, replica.transactionsKnown = pending, true
		waiting = true
	}
	view := e.primaryViewOf(read.source.Name, database)
	pinned, behindUnplaced := e.readPrimarysDistance(replica, view, standby, database.engine(), database.ObservedAt, waiting)
	switch {
	case standby.ReplayPaused:
		// A standby with replay paused is deliberately not applying what it
		// receives, so "everything received has been applied" is not true of it
		// however few bytes are waiting. Pause an idle primary's standby and it
		// reports zero pending for as long as the primary stays idle, which is
		// the same reading as a byte-for-byte current one.
		replica.at, replica.atKnown = time.Time{}, false
	case behindUnplaced:
		// The one node that can see the distance says there is one and nothing
		// measures it in time, which is only ever reported where no reading
		// pinned the point, so there is nothing to undo here. What this case
		// does is stop the standby's own figures from placing it: they would
		// place it nearer than it is.
	case pinned:
		// Nothing newer than the last message the receiver took can be here,
		// whatever the primary measured before it.
		if at := standby.Upstream.LastMessageReceiptAt; at != nil {
			replica.place(*at)
		}
	case waiting || standby.PendingReplayBytes == nil:
		// Something waiting to be replayed, or nothing said about it at all,
		// and nothing from a primary that measures either. That is neither
		// current nor behind by any amount, and the difference matters too much
		// to guess at.
	case standby.Upstream.LastMessageReceiptAt != nil:
		// Nothing waiting to be replayed, and the receiver is still being
		// spoken to. Whatever is on this standby arrived in a message, and the
		// last one arrived then, so that is the moment it is current as of.
		replica.place(*standby.Upstream.LastMessageReceiptAt)
	}
	if replica.positionUnknown() {
		e.add("replica.point-unknown", read.subject(),
			e.replicaPointWords(read, state, replica, standby, view),
			replica.pointFigures(), e.replicaPointEvidence(evidence, view))
	}
	return replica
}

// replicaPointEvidence carries the primary's node into the finding beside the
// standby's, where the primary was read. Every finding names the nodes its
// sentence does, which is what the API filters a reader's scope on.
func (e *readinessEval) replicaPointEvidence(evidence []ReadinessEvidence,
	view readinessPrimaryView) []ReadinessEvidence {
	if !view.found || view.nodeID == "" {
		return evidence
	}
	return append(append([]ReadinessEvidence{}, evidence...), ReadinessEvidence{
		Kind: EvidenceReplica, NodeID: view.nodeID, Name: view.replica.ApplicationName,
		ObservedAt: timePointer(view.observedAt),
		Detail:     "the primary's own view of this standby",
	})
}

// readPrimarysDistance reads the primary's view of one standby into the replica,
// and reports whether it placed the recovery point and whether it said the
// standby is behind without placing it.
func (e *readinessEval) readPrimarysDistance(replica *readinessReplica, view readinessPrimaryView,
	standby *ProtectionStandby, engine string, standbyObservedAt time.Time, waiting bool) (pinned, behindUnplaced bool) {
	if !view.found {
		return false, false
	}
	replica.syncState = view.replica.SyncState
	if replica.syncState == "" {
		replica.syncState = semiSyncState(view.semiSync, standby.Applier, engine)
	}
	// The delay in time, measured by the node that can measure it, placed at the
	// moment it was measured. It measures the same thing the standby's own
	// pending count does, so a small amount in flight beside a delay of
	// milliseconds is one healthy pair described twice and not a contradiction.
	if lag := view.replica.ReplayLagMS; lag != nil && *lag >= 0 {
		replica.place(view.observedAt.Add(-time.Duration(*lag) * time.Millisecond))
		pinned = true
	}
	if behind := view.replica.ReplayBehindBytes; behind != nil {
		switch {
		case *behind > 0:
			replica.behindBytes, replica.bytesKnown = max(replica.behindBytes, *behind), true
			behindUnplaced = behindUnplaced || !pinned
		case pinned:
		case waiting:
			// The primary says nothing is behind and the standby says gigabytes
			// are waiting to be replayed. One of the two readings is stale and
			// nothing here says which, so the worse of them stands: a standby
			// that reports something unapplied is not caught up, whatever the
			// other end says about it.
			behindUnplaced = true
		default:
			replica.place(view.observedAt)
			pinned = true
		}
	}
	// What the primary already held against what the standby says it received.
	// Only where the primary's reading is no newer than the standby's: the other
	// way round the standby had the time between the two readings to catch up,
	// and a gap read across that order is evidence of nothing.
	if !view.observedAt.After(standbyObservedAt) {
		if gap, ok := walBytesBetween(view.currentLSN, standby.ReceiveLSN); ok && gap > 0 {
			replica.behindBytes, replica.bytesKnown = max(replica.behindBytes, gap), true
			behindUnplaced = behindUnplaced || !pinned
		}
		// Read exactly as the byte distance above is read, because it is the
		// same statement in the other engine's unit. A gap of nought is not
		// "nothing was said": the source's own transaction set and what this
		// replica says it received are the same set, which is positive
		// evidence that the replica held everything the source had at the
		// moment the source was read. Leaving that unplaced would report
		// every healthy MySQL pair in the field as a replica nobody can place
		// in time.
		if gap, ok := transactionsBehind(view.primaryGTID, standby.Applier); ok {
			switch {
			case gap > 0:
				replica.behindTransactions = max(replica.behindTransactions, gap)
				replica.transactionsKnown = true
				behindUnplaced = behindUnplaced || !pinned
			case pinned:
			case waiting:
				// The source says the replica has everything and the replica
				// says it has transactions still to apply. One reading is
				// stale and nothing says which, so the worse stands.
				behindUnplaced = true
			default:
				replica.place(view.observedAt)
				pinned = true
			}
		}
	}
	return pinned, behindUnplaced
}

// applierPending is how many transactions a replica has received and not yet
// applied, by its own two readings of its own position. Nought where nothing
// said, which is the same as nothing waiting for the one question asked of
// it: whether this replica is holding anything it has not applied.
func applierPending(applier *ProtectionApplier) int64 {
	if applier == nil || applier.PendingTransactions == nil {
		return 0
	}
	return max(*applier.PendingTransactions, 0)
}

// semiSyncState renders MySQL and MariaDB semi-synchronous replication into
// the three answers judgeZeroRecoveryPoint already reads: a standby the
// commit waits for, one it does not, and nothing said either way.
//
// It takes both ends, because neither alone settles it. A source that is
// waiting for acknowledgements is not waiting for every replica: with
// rpl_semi_sync_source_wait_for_replica_count below the number of replicas,
// one replica is acknowledged before the commit and another is not, and
// nothing on the source says which. The replica's own
// Rpl_semi_sync_replica_status is what says this replica is one of them.
//
// So "sync" is returned only where both ends say so, "async" where either end
// denies it, and nothing where nobody said -- which leaves the ordinary
// comparison to answer, and the ordinary comparison misses an objective of
// zero rather than meeting it.
func semiSyncState(source *ProtectionSemiSync, applier *ProtectionApplier, engine string) string {
	if source == nil {
		return ""
	}
	if !source.promisesZeroLoss(engine) {
		return "async"
	}
	if applier == nil || applier.SemiSync == nil {
		return ""
	}
	if !*applier.SemiSync {
		return "async"
	}
	return "sync"
}

// transactionsBehind is how many transactions a source has that a replica has
// not received, and whether anything said.
//
// This is the only reading on MySQL or MariaDB that measures a replica against
// its source. Neither engine has a counterpart of pg_stat_replication's
// replay_lag: a source can say which replicas are connected and nothing at all
// about where any of them has got to. So the comparison is made from the two
// ends' own counts of their own transaction sets, which the agent counts
// before it clips either set for reporting.
//
// Subtracting two counts is sound only while the replica's received set is
// contained in the source's executed set, and three things hold that up:
//
//   - Received is what came from this connection, not the replica's own
//     gtid_executed, so transactions the replica ran itself are not in it.
//   - A replica following a different server is refused earlier, by the
//     identity gate in judgeStandby, so the two sets name the same history.
//   - Where the arithmetic comes out negative the sets are not comparable --
//     the source was reset, or purged below what the replica holds -- and the
//     answer is that nothing is known, never that nothing is behind.
//
// A clipped set is not a reason to refuse: Transactions counts the whole set
// and the clipping only shortens the text reported beside it.
func transactionsBehind(source *ProtectionGTID, applier *ProtectionApplier) (int64, bool) {
	if source == nil || source.Transactions == nil ||
		applier == nil || applier.Received == nil || applier.Received.Transactions == nil {
		return 0, false
	}
	gap := *source.Transactions - *applier.Received.Transactions
	if gap < 0 {
		return 0, false
	}
	return gap, true
}

// pointFigures are the numbers replica.point-unknown's sentence names, each
// under the name of the unit it is in.
func (r *readinessReplica) pointFigures() map[string]int64 {
	figures := map[string]int64{}
	if r.bytesKnown {
		figures["behindBytes"] = r.behindBytes
	}
	if r.transactionsKnown {
		figures["behindTransactions"] = r.behindTransactions
	}
	if len(figures) == 0 {
		return nil
	}
	return figures
}

// replicaPointWords says which of the two ways a standby goes unplaced this one
// went, because the operator's next move differs: one is a figure nobody
// collected, the other is a distance nobody measured in time.
func (e *readinessEval) replicaPointWords(read readinessSource, state readinessNodeState,
	replica *readinessReplica, standby *ProtectionStandby, view readinessPrimaryView) string {
	if standby != nil && standby.ReplayPaused {
		return fmt.Sprintf("replay is paused on the standby %s on %s, so nothing it has received is being applied and nothing places its recovery point in time",
			read.source.Name, state.subject())
	}
	if replica.bytesKnown {
		return fmt.Sprintf("the standby %s on %s is %d bytes behind its primary and nothing reports that distance in time, so nothing here says how much a failover would lose",
			read.source.Name, state.subject(), replica.behindBytes)
	}
	if replica.transactionsKnown {
		return fmt.Sprintf("the replica %s on %s is %d transactions behind its source and nothing reports that distance in time, so nothing here says how much a failover would lose",
			read.source.Name, state.subject(), replica.behindTransactions)
	}
	if !view.found {
		return fmt.Sprintf("the standby %s on %s reports no position this product can place in time, and no primary of this cluster could be read to ask",
			read.source.Name, state.subject())
	}
	return fmt.Sprintf("neither the standby %s on %s nor the primary on %s reports anything that places its recovery point in time",
		read.source.Name, state.subject(), view.nodeName)
}

// walBytesBetween is how far one write-ahead log position is ahead of another,
// as PostgreSQL writes them: two hexadecimal numbers either side of a slash, the
// first the log file and the second the offset in it. It reports false for
// anything it cannot read, because a position that will not parse is not a
// distance of zero.
func walBytesBetween(ahead, behind string) (int64, bool) {
	first, ok := walPosition(ahead)
	if !ok {
		return 0, false
	}
	second, ok := walPosition(behind)
	if !ok {
		return 0, false
	}
	if second > first {
		return 0, true
	}
	return int64(first - second), true
}

func walPosition(lsn string) (uint64, bool) {
	high, low, found := strings.Cut(strings.TrimSpace(lsn), "/")
	if !found {
		return 0, false
	}
	file, err := strconv.ParseUint(high, 16, 32)
	if err != nil {
		return 0, false
	}
	offset, err := strconv.ParseUint(low, 16, 32)
	if err != nil {
		return 0, false
	}
	return file<<32 | offset, true
}

// judgePrimarysView reads a replica as its primary sees it. A standby in
// pg_stat_replication is connected by definition; what the primary cannot say
// is which node it is on, so a replica read this way places nothing.
func (e *readinessEval) judgePrimarysView(read readinessSource, state readinessNodeState,
	database *ProtectionDatabase, standbySeen []string, evidence []ReadinessEvidence) *readinessReplica {
	cluster := database.Cluster
	replica := &readinessReplica{}
	var seen *ProtectionReplica
	for index := range cluster.Primary.Standbys {
		if cluster.Primary.Standbys[index].ApplicationName == read.source.Name {
			seen = &cluster.Primary.Standbys[index]
			break
		}
	}
	if seen == nil {
		if slices.Contains(standbySeen, read.source.Name) {
			// The standby reports for itself, so it is demonstrably there and
			// the primary simply calls it something else.
			return replica
		}
		if healthy, read := cluster.Membership.healthy(); read && healthy {
			// A Group Replication or Galera member has no replica threads and
			// no standby list, and is replicated all the same. Reporting such
			// a node as a server nobody replicates would be the worst reading
			// this product could give of it: every member of a healthy
			// three-node group would read as unprotected. What the membership
			// does not say is where any member stands relative to this one, so
			// nothing places a recovery point here and the point-unknown rule
			// below says so.
			replica.usable = true
			return replica
		}
		e.add("replica.absent", read.subject(),
			fmt.Sprintf("%s declares the replica %q and no standby reports for it while the primary on %s sees no such standby",
				e.groupSubject(), read.source.Name, state.subject()),
			nil, evidence)
		return replica
	}
	// Being in pg_stat_replication is being connected, and it is not being
	// caught up. A standby in startup or catchup can report nothing behind
	// while holding none of the recent data, which is the byte count lying in
	// exactly the way a cut-off standby's does.
	if seen.State != "" && seen.State != "streaming" {
		e.add("replica.catching-up", read.subject(),
			fmt.Sprintf("the primary on %s reports the standby %s in state %q rather than streaming, so it is not keeping up whatever its byte counts say",
				state.subject(), read.source.Name, seen.State),
			nil, evidence)
		return replica
	}
	replica.usable = true
	replica.syncState = seen.SyncState
	// Read the same way round as on the standby's own node: the delay in time
	// places the point, a byte distance says there is one and places nothing.
	if lag := seen.ReplayLagMS; lag != nil && *lag >= 0 {
		replica.place(database.ObservedAt.Add(-time.Duration(*lag) * time.Millisecond))
	}
	if behind := seen.ReplayBehindBytes; behind != nil {
		if *behind <= 0 && !replica.atKnown {
			replica.place(database.ObservedAt)
		}
		if *behind > 0 {
			replica.behindBytes, replica.bytesKnown = *behind, true
		}
	}
	if replica.positionUnknown() {
		e.add("replica.point-unknown", read.subject(),
			e.replicaPointWords(read, state, replica, nil, readinessPrimaryView{found: true, nodeName: state.subject()}),
			replica.pointFigures(), evidence)
	}
	return replica
}

// ---------------------------------------------------------------------------
// The members, and what covers them.
// ---------------------------------------------------------------------------

// readinessMember is one member service and what can be said about it.
type readinessMember struct {
	member  ProtectionMember
	node    ReadinessNode
	service NodeService
	// judgeable is false where nothing can be said about the service at all,
	// so nothing is concluded about what covers it either.
	judgeable   bool
	stateful    StatefulCandidate
	dataPaths   []string
	configPaths []string
}

func (m readinessMember) subject() string {
	return m.member.Service + " on " + m.node.displayName()
}

func (m readinessMember) evidence() []ReadinessEvidence {
	return []ReadinessEvidence{{
		Kind: EvidenceService, NodeID: m.member.NodeID, Name: m.member.Service,
		ObservedAt: m.service.LastSeenAt, Detail: m.service.StatefulReason,
	}}
}

func (e *readinessEval) readMembers(nodes map[string]readinessNodeState) []readinessMember {
	members := []readinessMember{}
	for _, member := range e.sortedMembers() {
		state := nodes[member.NodeID]
		read := readinessMember{member: member, node: state.node}
		if !state.node.ServicesReadable {
			e.add("evidence.services-unreadable", read.subject(),
				fmt.Sprintf("the service list of %s is stale, absent, or from an agent that does not report what each service runs from, so nothing can be said about %s",
					state.subject(), member.Service),
				nil, []ReadinessEvidence{{
					Kind: EvidenceService, NodeID: member.NodeID, Name: member.Service,
					Detail: "the node's newest inventory does not describe its services",
				}})
			e.block(ItemFreshness, ItemIntegrity, ItemLocation)
			members = append(members, read)
			continue
		}
		service, listed := e.in.Services[ProtectionMemberKey(member.NodeID, member.Service)]
		if !listed || service.Missing {
			e.add("coverage.member-missing", read.subject(),
				fmt.Sprintf("%s is a member of %s and is not in the service list of %s",
					member.Service, e.groupSubject(), state.subject()),
				nil, []ReadinessEvidence{{
					Kind: EvidenceService, NodeID: member.NodeID, Name: member.Service,
					ObservedAt: service.LastSeenAt, Detail: "not in the node's newest service list",
				}})
			e.block(ItemFreshness, ItemIntegrity, ItemLocation)
			members = append(members, read)
			continue
		}
		read.service = service
		read.judgeable = true
		read.stateful = memberStateful(service)
		read.dataPaths = memberDataPaths(service)
		read.configPaths = pathsOf(service.ConfigPaths)
		members = append(members, read)
	}
	return members
}

// memberStateful is whether this service holds data a recovery would have to
// bring with it. An operator's correction wins over what was derived, because
// they are the one who can see what the signals could not.
func memberStateful(service NodeService) StatefulCandidate {
	if service.OperatorStateful.Valid() {
		return service.OperatorStateful
	}
	return service.StatefulCandidate
}

// memberDataPaths is the discovered paths and the operator's together. Their
// list corrects the discovered one rather than replacing it, so a path either
// of them names is a path a recovery has to bring.
func memberDataPaths(service NodeService) []string {
	paths := pathsOf(service.DataPaths)
	for _, path := range service.OperatorDataPaths {
		if path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func pathsOf(paths []ServicePath) []string {
	found := []string{}
	for _, path := range paths {
		if path.Path != "" && !slices.Contains(found, path.Path) {
			found = append(found, path.Path)
		}
	}
	return found
}

// dataCoveringSources are the sources declared to protect this member's data:
// one whose paths hold one of its data paths, or one that names the database it
// runs.
//
// Configuration is deliberately no part of it. A copy of /etc/postgresql is not
// a point anybody could recover a ledger to, so counting it would give a member
// whose data nothing copies a recovery point, a location and a freshness
// verdict read from a copy of its settings. Which is a false ready by the back
// door, and the most plausible one in this engine: the two source lists differ
// by one path and every answer below reads the wrong one happily.
func (e *readinessEval) dataCoveringSources(member readinessMember, sources []readinessSource) []readinessSource {
	covering := []readinessSource{}
	for _, source := range sources {
		if e.sourceCoversData(source.source, member) {
			covering = append(covering, source)
		}
	}
	return covering
}

// usableForMember is the copies of a source that are evidence of recovering
// this member in particular.
//
// A copy states what it would restore. Where it states nothing the declaration
// stands, exactly as an absent result word stands: pgBackRest sets no covers on
// any copy, so an empty set is the normal case and must change nothing. Where it
// states a set that does not reach the member's data, the tool is contradicting
// the declaration, and the tool is the one that did the copying.
//
// It is filtered here rather than judged as a second coverage verdict, so the
// existing rules compose: a source whose every copy restores somewhere else
// yields this member no recovery point, and freshness.no-usable-copy reaches
// not-recoverable on its own. Coverage keeps reading declarations and
// usability keeps reading evidence.
func (e *readinessEval) usableForMember(source readinessSource, member readinessMember) []ProtectionCopy {
	if len(member.dataPaths) == 0 {
		return source.usable
	}
	kept := []ProtectionCopy{}
	for _, copied := range source.usable {
		if len(copied.Covers.Paths) == 0 && copied.Covers.Database == "" {
			kept = append(kept, copied)
			continue
		}
		if copyCoversMember(copied, member) {
			kept = append(kept, copied)
			continue
		}
		e.add("copy.covers-elsewhere", e.copySubject(source, copied),
			fmt.Sprintf("copy %s of %s states that it restores %s, which does not include %s, the data %s is declared to protect",
				copied.ID, source.source.Name, coversWords(copied.Covers),
				strings.Join(member.dataPaths, ", "), source.source.Name),
			nil, append([]ReadinessEvidence{{
				Kind: EvidenceCopy, NodeID: source.nodeID, Name: copied.ID,
				Source: copied.Repository, ObservedAt: copied.FinishedAt,
				Detail: "this copy states it restores " + coversWords(copied.Covers),
			}}, member.evidence()...))
	}
	return kept
}

// copyCoversMember is whether what a copy states it restores reaches this
// member's data. A copy covering a directory covers what is in it, as a
// declared path does.
func copyCoversMember(copied ProtectionCopy, member readinessMember) bool {
	for _, path := range member.dataPaths {
		for _, covered := range copied.Covers.Paths {
			if covered == "" {
				continue
			}
			if path == covered || strings.HasPrefix(path, strings.TrimSuffix(covered, "/")+"/") {
				return true
			}
		}
	}
	// A copy that names a database and no path is read as the declaration is:
	// this product cannot tell which database a service runs, only which
	// program, so a stated database is not evidence against the declaration.
	return copied.Covers.Database != "" && member.service.Database != ""
}

func coversWords(covers ProtectionCovers) string {
	switch {
	case len(covers.Paths) > 0 && covers.Database != "":
		return strings.Join(covers.Paths, ", ") + " and the database " + covers.Database
	case len(covers.Paths) > 0:
		return strings.Join(covers.Paths, ", ")
	case covers.Database != "":
		return "the database " + covers.Database
	}
	return "nothing in particular"
}

func (e *readinessEval) sourceCoversData(source ProtectionSource, member readinessMember) bool {
	for _, path := range member.dataPaths {
		if sourceCoversPath(source, path) {
			return true
		}
	}
	return sourceCoversDatabase(source, member.service)
}

// sourceCoversPath is a path a source names, or a path under one. A source that
// covers a directory covers what is in it.
func sourceCoversPath(source ProtectionSource, path string) bool {
	for _, covered := range source.Paths {
		if covered == "" {
			continue
		}
		if path == covered || strings.HasPrefix(path, strings.TrimSuffix(covered, "/")+"/") {
			return true
		}
	}
	return false
}

// sourceCoversDatabase is a source that names a database rather than paths.
//
// This product cannot check that the database a source names is the one a
// member runs: a source's database is a database name an operator wrote, and
// all a node reports of a service is which database program it runs. So the
// match is by engine, which is as far as the evidence goes: a pgBackRest stanza
// and a PostgreSQL standby protect PostgreSQL and nothing else, while restic, a
// result file and a tool outside this product protect whatever they were
// pointed at.
//
// So a source that names a database the member does not run reads as covered
// here, and nothing anywhere closes that gap. The copies' own covers narrow it
// by path only (see usableForMember): a copy that states it restores paths
// elsewhere stops being evidence for this member, but a copy that states a
// database name is read as the declaration is, for the same reason this
// function is. Whether the ledger a stanza backs up is the ledger this service
// runs is not a question the evidence can answer, and docs/dr-readiness.md says
// so rather than leaving a reader to assume it was checked.
func sourceCoversDatabase(source ProtectionSource, service NodeService) bool {
	if source.Database == "" || service.Database == "" {
		return false
	}
	programs, engineKnown := sourceDatabasePrograms[source.Kind]
	if !engineKnown {
		return true
	}
	for _, program := range programs {
		if service.Database == program {
			return true
		}
	}
	return false
}

// sourceDatabasePrograms is which database programs each engine-specific kind
// can be protecting, by the name the agent's inventory reports for a running
// service.
//
// A kind absent from this table protects anything, which is what restic, a
// result file and "other" do. A kind present protects only these, so declaring
// pgBackRest over a MySQL service is read as not covering it rather than as
// covering it by default -- a cover that does not exist reading as one is the
// failure this product is built to prevent, and it costs nothing to be exact
// where the engine is known.
//
// The names are the ones the agent's databaseProcesses map reports, so a new
// engine is a row here and a row there.
var sourceDatabasePrograms = map[ProtectionSourceKind][]string{
	SourcePgBackRest:            {"postgres", "postmaster"},
	SourcePostgreSQLReplication: {"postgres", "postmaster"},
	SourceXtraBackup:            {"mysqld", "mariadbd"},
	SourceMySQLReplication:      {"mysqld", "mariadbd"},
}

// ---------------------------------------------------------------------------
// coverage
// ---------------------------------------------------------------------------

func (e *readinessEval) judgeCoverage(members []readinessMember, sources []readinessSource) {
	stateful := false
	for _, member := range members {
		if member.judgeable && member.stateful != StatefulNo {
			stateful = true
		}
	}
	if len(e.in.Group.Sources) == 0 {
		if stateful {
			// One finding about the group rather than one per path: a group
			// that declares nothing is the same news however many paths it has.
			e.add("coverage.no-sources", e.groupSubject(),
				fmt.Sprintf("%s holds data and declares nothing that protects it", e.groupSubject()),
				nil, []ReadinessEvidence{{Kind: EvidenceGroup, Name: e.in.Group.Name,
					Detail: "the group declares no protection source"}})
		}
		return
	}
	checked := 0
	for _, member := range members {
		if !member.judgeable {
			continue
		}
		if e.judgeMemberCoverage(member, sources) {
			checked++
		}
	}
	// A pass obtained by having nothing to check is the one thing this product
	// must never do. A group with no judgeable member, or one whose only member
	// declares no data path, no configuration path and no database, raised
	// nothing above and read "ready" for it. The event verdict came out right
	// anyway today, by way of freshness -- which is exactly the kind of accident
	// that survives until a refactor leans on it.
	if checked == 0 {
		e.add("coverage.nothing-to-check", e.groupSubject(),
			fmt.Sprintf("nothing in %s could be checked for cover: no member of it names a data path, a configuration path or a database",
				e.groupSubject()),
			nil, []ReadinessEvidence{{Kind: EvidenceGroup, Name: e.in.Group.Name,
				Detail: "no member of this group names anything that could be covered"}})
	}
}

// judgeMemberCoverage reports whether it found anything to ask about at all.
// A member naming no path and raising no question about where its data lives
// was examined in name only, and judgeCoverage says so rather than letting the
// item read as passed.
func (e *readinessEval) judgeMemberCoverage(member readinessMember, sources []readinessSource) bool {
	checked := len(member.dataPaths) + len(member.configPaths)
	if member.stateful == StatefulUnknown || member.service.DatabaseDataUnknown {
		// Not knowing where the data lives is itself an answer about cover, so
		// this counts as having asked.
		checked++
		e.add("coverage.data-directory-unknown", member.subject(),
			e.dataDirectoryReason(member), nil, member.evidence())
	}
	if member.stateful == StatefulYes {
		for _, path := range member.dataPaths {
			if e.pathCovered(path, sources) {
				continue
			}
			e.add("coverage.data-path-uncovered", e.pathSubject(path, member),
				fmt.Sprintf("%s is data of %s and no source of %s covers it",
					path, member.subject(), e.groupSubject()),
				nil, member.evidence())
		}
	}
	for _, path := range member.configPaths {
		if e.pathCovered(path, sources) {
			continue
		}
		e.add("coverage.config-path-uncovered", e.pathSubject(path, member),
			fmt.Sprintf("%s is configuration of %s and no source of %s covers it",
				path, member.subject(), e.groupSubject()),
			nil, member.evidence())
	}
	// Whether a replica is the only cover, and whether the only cover is kept
	// outside this product, are both questions about the data.
	covering := e.dataCoveringSources(member, sources)
	if len(covering) == 0 {
		return checked > 0
	}
	replicationOnly, otherOnly := true, true
	for _, source := range covering {
		if !source.source.Kind.IsReplication() {
			replicationOnly = false
		}
		if source.source.Kind != SourceOther {
			otherOnly = false
		}
	}
	if replicationOnly {
		// A deliberately delayed replica is the one replica that is not simply
		// a faster copy of a deletion, so it gets its own sentence. The
		// verdict is the same, and deliberately: the delay buys time to notice
		// a deletion and stop the replica, and nothing in the evidence proves
		// anybody would notice inside it. Saying "recoverable with work"
		// because a delay exists would be a verdict better than the truth,
		// which is the one thing this product must never give. What changes is
		// what an operator is told, because an operator who built a delayed
		// replica for exactly this reason deserves to hear what it does and
		// does not buy them.
		if delay := longestDelay(covering); delay > 0 {
			e.add("coverage.replica-delayed-only", member.subject(),
				fmt.Sprintf("the only cover of %s for %s is a replica deliberately held %s behind its source, which holds a deletion off for that long and is not a point anybody can restore to",
					e.groupSubject(), member.subject(), Duration(int(delay/60))),
				map[string]int64{"delaySeconds": delay}, member.evidence())
		} else {
			e.add("coverage.replica-only", member.subject(),
				fmt.Sprintf("every source of %s covering %s is replication, and a replica copies a deletion as faithfully as it copies everything else",
					e.groupSubject(), member.subject()),
				nil, member.evidence())
		}
	}
	if otherOnly {
		e.add("coverage.source-other", member.subject(),
			fmt.Sprintf("the only cover for %s is kept outside this product, which cannot read it",
				member.subject()),
			nil, member.evidence())
	}
	return checked > 0
}

func (e *readinessEval) dataDirectoryReason(member readinessMember) string {
	if member.service.DatabaseDataUnknown {
		return fmt.Sprintf("%s runs %s and nothing found the directory its data is in, so nobody can say whether it is covered",
			member.subject(), member.service.Database)
	}
	return fmt.Sprintf("nothing could be read of whether %s holds data, so nobody can say whether it is covered",
		member.subject())
}

func (e *readinessEval) pathSubject(path string, member readinessMember) string {
	return path + " of " + member.subject()
}

func (e *readinessEval) pathCovered(path string, sources []readinessSource) bool {
	for _, source := range sources {
		if sourceCoversPath(source.source, path) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// freshness
// ---------------------------------------------------------------------------

func (e *readinessEval) judgeFreshness(members []readinessMember, sources []readinessSource) {
	if e.in.Group.RPOMinutes == nil {
		e.add("freshness.no-rpo", e.groupSubject(),
			fmt.Sprintf("%s has no recovery point objective, so nothing says whether its newest recovery point is recent enough",
				e.groupSubject()),
			nil, []ReadinessEvidence{{Kind: EvidenceGroup, Name: e.in.Group.Name,
				Detail: "the group names no recovery point objective"}})
	}
	for _, member := range members {
		if !member.judgeable || member.stateful == StatefulNo {
			continue
		}
		covering := e.dataCoveringSources(member, sources)
		for _, event := range RecoveryEvents {
			e.judgeMemberFreshness(member, covering, event)
		}
		e.judgeArchiving(member, covering)
	}
}

// judgeMemberFreshness asks, of one event, how far back a recovery of this
// member would have to go.
func (e *readinessEval) judgeMemberFreshness(member readinessMember, covering []readinessSource, event RecoveryEvent) {
	point, uncertain := e.recoveryPoint(member, covering, event)
	evidence, found := point.evidence, point.found
	// Something that might survive, and that would place the point later than
	// anything known to survive. The verdict stands on what is certain and this
	// says, in its own sentence, what would change it.
	if uncertain.found && (!found || uncertain.at.After(point.at)) {
		e.addForEvent(event, "freshness.survival-unknown", member.subject(),
			fmt.Sprintf("%s is covered by %s, dated %s, and nothing records where it is kept, so whether %s leaves it behind is not known",
				member.subject(), uncertain.subject, Duration(int(e.in.Now.Sub(uncertain.at)/time.Minute))+" ago",
				readinessEventWords(event)),
			map[string]int64{"ageMinutes": int64(e.in.Now.Sub(uncertain.at) / time.Minute)},
			append(append([]ReadinessEvidence{}, uncertain.evidence...), member.evidence()...))
	}
	if found && point.approximate {
		e.addForEvent(event, "freshness.point-approximate", point.subject,
			fmt.Sprintf("the newest recovery point for %s against %s was read from the finish time of %s, which its tool does not promise the data is consistent at, so the real point is earlier by however long the copy ran",
				member.subject(), readinessEventWords(event), point.subject),
			nil, append(append([]ReadinessEvidence{}, evidence...), member.evidence()...))
	}
	if !found {
		if uncertain.found || e.coverIncomplete(covering, event) {
			// Something declared to cover this could not be read. "No usable
			// copy" would read as not recoverable, and the honest answer is
			// that nobody knows: the evidence rules have already said which
			// source could not be read.
			e.blockFor(event, ItemFreshness)
			return
		}
		e.addForEvent(event, "freshness.no-usable-copy", member.subject(),
			fmt.Sprintf("nothing usable covers %s against %s, so there is no point to recover it to",
				member.subject(), readinessEventWords(event)),
			nil, e.noRecoveryPointEvidence(member, covering))
		return
	}
	if e.in.Group.RPOMinutes == nil {
		return
	}
	limit := time.Duration(*e.in.Group.RPOMinutes) * time.Minute
	if limit == 0 && e.judgeZeroRecoveryPoint(member, covering, event) {
		return
	}
	// Exactly, not in whole minutes: truncating let a recovery point up to 59
	// seconds past the objective read as inside it, and the objective is a
	// number this product is sold on.
	//
	// A point in the future is past no objective by arithmetic and is not a
	// recovery point at all. The copy filter should have excluded it, and this
	// is the second lock on the same door rather than the first.
	elapsed := e.in.Now.Sub(point.at)
	if elapsed >= 0 && !e.pastObjective(member, event, elapsed, limit) {
		return
	}
	age := int64(elapsed / time.Minute)
	if elapsed < 0 {
		e.addForEvent(event, "freshness.point-in-future", member.subject(),
			fmt.Sprintf("the newest recovery point for %s against %s is dated %s from now, so nothing says how old the newest real one is",
				member.subject(), readinessEventWords(event), Duration(int(-age))),
			nil, append(evidence, member.evidence()...))
		return
	}
	// The copy or replica the recovery point was read from leads, because it is
	// what a reader checks the verdict against. The member follows so that
	// every node this finding names is in its evidence, which is what the API
	// filters a reader's scope on.
	e.addForEvent(event, "freshness.over-rpo", member.subject(),
		fmt.Sprintf("the newest recovery point for %s against %s is %s old, past the %s this group allows",
			member.subject(), readinessEventWords(event), Duration(int(age)), Duration(int(limit/time.Minute))),
		map[string]int64{"ageMinutes": age, "rpoMinutes": int64(limit / time.Minute)},
		append(evidence, member.evidence()...))
}

// judgeZeroRecoveryPoint answers an objective of zero, which is the one figure
// no arithmetic can meet: a copy is always in the past and a replica always has
// something in flight. Only synchronous replication promises no loss at all,
// because only there does the primary wait for the standby before telling the
// client the commit happened.
//
// It reports whether it answered. A standby the primary calls synchronous meets
// the objective, one it calls asynchronous raises the rule that says why it
// never can, and a standby whose kind nobody reported falls through to the
// ordinary comparison, which misses zero by whatever the point is old. Only the
// events a replica answers reach this at all: a replica is no recovery point for
// data damage, so an objective of zero against a deletion is a figure the copies
// miss and the ordinary comparison says so.
func (e *readinessEval) judgeZeroRecoveryPoint(member readinessMember,
	covering []readinessSource, event RecoveryEvent) bool {
	if event == EventDataDamage {
		return false
	}
	asynchronous := []readinessSource{}
	for _, source := range covering {
		replica := source.replica
		if replica == nil || !replica.usable {
			continue
		}
		if replica.synchronous() && replica.atKnown &&
			e.replicaSurvives(event, member, replica) == survivalYes {
			return true
		}
		if replica.asynchronous() {
			asynchronous = append(asynchronous, source)
		}
	}
	if len(asynchronous) == 0 {
		return false
	}
	for _, source := range asynchronous {
		e.addForEvent(event, "freshness.rpo-zero-asynchronous", member.subject(),
			fmt.Sprintf("%s allows no data loss at all and the standby %s is asynchronous, so a failover loses whatever the primary had not yet sent, which nothing here can make nothing",
				e.groupSubject(), source.source.Name),
			map[string]int64{"rpoMinutes": 0},
			append([]ReadinessEvidence{{
				Kind: EvidenceReplica, NodeID: source.nodeID, Name: source.source.Name,
				ObservedAt: timePointer(source.replica.at),
				Detail:     "the primary reports this standby as asynchronous",
			}}, member.evidence()...))
	}
	return true
}

// pastObjective is whether a recovery point this old is reported as missing the
// objective, which is the stability rule in one place.
//
// Bad news is never delayed: a point past the objective is reported on the first
// evaluation where it is. Good news waits for proof: a missed objective already
// on the group is withdrawn only once the point has come back inside the
// objective by more than ReadinessRecoveryPointMargin, because a point that has
// crossed back by less than one agent round has jittered rather than moved, and
// a verdict that moves on jitter sends an alert nobody keeps reading.
//
// Nothing is hidden by it. The margin is bounded by half the objective, the
// finding keeps its own figures, and a group with no previous answer reads the
// evidence in front of it.
func (e *readinessEval) pastObjective(member readinessMember, event RecoveryEvent,
	elapsed, limit time.Duration) bool {
	if elapsed > limit {
		return true
	}
	if !e.wasPastObjective(event, member.subject()) {
		return false
	}
	margin := ReadinessRecoveryPointMargin
	if half := limit / 2; half < margin {
		margin = half
	}
	return elapsed > limit-margin
}

// wasPastObjective is whether the group's last stored answer already said this
// member missed the objective for this event.
func (e *readinessEval) wasPastObjective(event RecoveryEvent, subject string) bool {
	if e.in.Previous == nil {
		return false
	}
	for _, judged := range e.in.Previous.Events {
		if judged.Event != event {
			continue
		}
		for _, item := range judged.Items {
			for _, finding := range item.Findings {
				if finding.Code == "freshness.over-rpo" && finding.Subject == subject {
					return true
				}
			}
		}
	}
	return false
}

// readinessPoint is the newest moment one member could be recovered to for one
// event: what it was read from, and whether the reading places it exactly.
type readinessPoint struct {
	at    time.Time
	found bool
	// approximate marks a point read from a copy's finish time alone, where the
	// tool promises nothing about that moment, so the real point is earlier.
	approximate bool
	// subject is the copy or replica the point was read from, for the finding
	// that says the point is approximate.
	subject  string
	evidence []ReadinessEvidence
}

// take keeps the later of two readings, so the point is the newest one anything
// offers.
func (p *readinessPoint) take(other readinessPoint) {
	if !other.found {
		return
	}
	if !p.found || other.at.After(p.at) {
		*p = other
	}
}

// readinessSurvival is whether one copy or one standby is still there after the
// event being judged.
//
// Three answers and never two, because "nobody has said where this is kept" is
// not "it is somewhere else" and it is not "it is gone". Read as the first, this
// product tells a bank its site disaster plan is fine on the strength of a
// backup that burns with the building. Read as the second, it tells a bank with
// a perfectly good backup that it cannot be recovered at all, and a product that
// cries wolf gets switched off.
type readinessSurvival int

const (
	survivalNo readinessSurvival = iota
	survivalUnknown
	survivalYes
)

// memberSite is the site this member sits at: its own node's, or the group's
// primary site where the node's is not recorded.
func (e *readinessEval) memberSite(member readinessMember) string {
	if member.node.SiteID != "" {
		return member.node.SiteID
	}
	return e.in.Group.PrimarySiteID
}

// copySurvives is whether one copy outlasts the event, for one member.
func (e *readinessEval) copySurvives(event RecoveryEvent, member readinessMember,
	source readinessSource, copied ProtectionCopy) readinessSurvival {
	switch event {
	case EventDataDamage:
		// The event takes the data and leaves the hardware, so where a copy is
		// kept is no part of the question: a copy on the member's own disk
		// undoes a deletion exactly as well as one at the other side of the
		// country.
		return survivalYes
	case EventServerFailure:
		if source.nodeID != "" && source.nodeID != member.member.NodeID {
			return survivalYes
		}
		if site := e.memberSite(member); site != "" &&
			copied.Location.Site != "" && copied.Location.Site != site {
			return survivalYes
		}
		// Never no. A repository on a mount and one on the node's own disk read
		// identically from that node, so the honest answer is that nobody has
		// said where this copy is -- not that it is in the wrong place.
		return survivalUnknown
	case EventSiteDisaster:
		site := e.memberSite(member)
		if site == "" || copied.Location.Site == "" {
			return survivalUnknown
		}
		if copied.Location.Site == site {
			return survivalNo
		}
		return survivalYes
	}
	return survivalUnknown
}

// copySurvivesFor is whether one copy outlasts the event for every member its
// source covers, which is the only reading that does not hide a member: a copy
// at Seoul survives a Busan disaster and not a Seoul one, and a question asked
// of a whole repository has to take the worse of the two.
//
// A source covering no member has nothing to lose, so its copies survive.
func (e *readinessEval) copySurvivesFor(event RecoveryEvent, covered []readinessMember,
	source readinessSource, copied ProtectionCopy) readinessSurvival {
	answer := survivalYes
	for _, member := range covered {
		if got := e.copySurvives(event, member, source, copied); got < answer {
			answer = got
		}
	}
	return answer
}

// replicaSurvives is whether one standby outlasts the event, for one member.
func (e *readinessEval) replicaSurvives(event RecoveryEvent, member readinessMember,
	replica *readinessReplica) readinessSurvival {
	switch event {
	case EventDataDamage:
		// A replica copies a deletion as faithfully as it copies everything
		// else, so it is no answer to this question whatever its position.
		return survivalNo
	case EventServerFailure:
		switch {
		case replica.nodeID == "":
			// Read from the primary's own view, which reports a connection and
			// not a node, so which server this standby is on is not known.
			return survivalUnknown
		case replica.nodeID == member.member.NodeID:
			return survivalNo
		default:
			return survivalYes
		}
	case EventSiteDisaster:
		site := e.memberSite(member)
		switch {
		case site == "" || replica.siteID == "":
			return survivalUnknown
		case replica.siteID == site:
			return survivalNo
		default:
			return survivalYes
		}
	}
	return survivalUnknown
}

// recoveryPoint is the newest point this member could be recovered to for one
// event, as two answers: the newest point among the copies and replicas the
// event certainly leaves behind, and the newest among those nobody has placed.
//
// They are kept apart rather than merged because merging them is the fault this
// engine was shipped with. An hour-old copy on the server that just failed, read
// together with a ten-day-old copy at the other site, read as an hour-old
// recovery point for every event, and a bank's site disaster plan looked met by
// a backup the disaster destroys. The verdict is made on the certain point; the
// uncertain one is reported in its own words beside it.
func (e *readinessEval) recoveryPoint(member readinessMember, covering []readinessSource,
	event RecoveryEvent) (certain, uncertain readinessPoint) {
	certain = readinessPoint{evidence: []ReadinessEvidence{}}
	uncertain = readinessPoint{evidence: []ReadinessEvidence{}}
	place := func(survival readinessSurvival, candidate readinessPoint) {
		switch survival {
		case survivalYes:
			certain.take(candidate)
		case survivalUnknown:
			uncertain.take(candidate)
		}
	}
	for _, source := range covering {
		for _, copied := range e.usableForMember(source, member) {
			at, approximate, ok := copyRecoveryPoint(source.tool(), copied)
			if !ok {
				continue
			}
			place(e.copySurvives(event, member, source, copied), readinessPoint{
				at: at, found: true, approximate: approximate,
				subject: e.copySubject(source, copied),
				evidence: []ReadinessEvidence{{
					Kind: EvidenceCopy, NodeID: source.nodeID, Name: copied.ID,
					Source: copied.Repository, ObservedAt: timePointer(at),
					Detail: copyPointWords(source.tool(), copied),
				}},
			})
		}
		if source.replica == nil || !source.replica.usable || !source.replica.atKnown {
			continue
		}
		place(e.replicaSurvives(event, member, source.replica), readinessPoint{
			at: source.replica.at, found: true, subject: source.subject(),
			evidence: []ReadinessEvidence{{
				Kind: EvidenceReplica, NodeID: source.nodeID, Name: source.source.Name,
				ObservedAt: timePointer(source.replica.at),
				Detail:     replicaPlacedWords(source.replica),
			}},
		})
	}
	return certain, uncertain
}

// copyPointWords says which of a copy's two times the recovery point was read
// from, so a reader checking the verdict knows which number to look at.
func copyPointWords(tool string, copied ProtectionCopy) string {
	if copyConsistentAtFinish(tool, copied) {
		return "this copy's recovery point is when it finished: " + tool +
			" carries the write-ahead log that makes the cluster consistent at that moment"
	}
	if copied.StartedAt != nil {
		return "this copy's recovery point is when it started: data written after that may not be in it"
	}
	return "this copy records only when it finished, so its recovery point is approximate"
}

// coverIncomplete reports whether anything that could have answered this event's
// question could not be read. A source whose evidence is missing is a question,
// never a gap.
//
// It takes the event because a replica is not an answer to every question. A
// standby whose position nobody could read is a real unknown for losing the
// server, and for data damage it is nothing at all: recoveryPoint will not look
// at a replica for that event, because the current state of the data is what
// the damage is. Softening "no usable copy" to "could not tell" on the strength
// of a figure about a replica told a bank with no usable ledger backup that the
// question was open when the answer was in.
func (e *readinessEval) coverIncomplete(covering []readinessSource, event RecoveryEvent) bool {
	for _, source := range covering {
		if !source.source.Kind.ReportsEvidence() {
			continue
		}
		// A replication source holds no copies, only a position, so for data
		// damage it could never have answered this question whether it was read
		// or not. One skip covers both ways it can fail to answer -- an
		// unreadable position and an observation that never arrived -- because
		// a replica is only ever parsed from a source of this kind. Scoping the
		// position check by event as well read as if it were doing work of its
		// own, and it was not.
		if event == EventDataDamage && source.source.Kind.IsReplication() {
			continue
		}
		if !source.read {
			return true
		}
		if source.replica.positionUnknown() {
			return true
		}
	}
	return false
}

// noRecoveryPointEvidence names the member first and then every source that was
// declared to cover it. The member comes first because the finding is about the
// member, and because the API filters a reader's scope on the node ids here:
// a finding that named a node in its subject and carried no evidence from it
// would reach a reader who may not see that node.
func (e *readinessEval) noRecoveryPointEvidence(member readinessMember, covering []readinessSource) []ReadinessEvidence {
	evidence := []ReadinessEvidence{{
		Kind: EvidenceService, NodeID: member.member.NodeID, Name: member.member.Service,
		ObservedAt: member.service.LastSeenAt,
		Detail:     "nothing covering this member is evidence of a recovery",
	}}
	for _, source := range covering {
		evidence = append(evidence, ReadinessEvidence{
			Kind: EvidenceNone, NodeID: source.nodeID, Name: source.source.Name,
			Detail: "no copy or replica of this source is evidence of a recovery",
		})
	}
	return evidence
}

// judgeArchiving asks whether there is any point to go back to between copies,
// which only data damage asks: losing the server loses nothing the copy does
// not hold.
func (e *readinessEval) judgeArchiving(member readinessMember, covering []readinessSource) {
	if member.service.Database == "" {
		return
	}
	primary, nodeID, nodeName, known := e.archiveOf(member, covering)
	if known && primary.engine() != ProtectionEnginePostgreSQL {
		e.judgeBinaryLog(member, primary, nodeID, nodeName)
		return
	}
	if known {
		archive := primary.Cluster.Primary.Archive
		evidence := []ReadinessEvidence{{
			Kind: EvidenceArchive, NodeID: nodeID, Name: nodeName,
			ObservedAt: archive.LastArchivedAt,
			Detail:     fmt.Sprintf("archive_mode %s, %d archived, %d failed", archive.Mode, archive.ArchivedCount, archive.FailedCount),
		}}
		switch {
		case archive.Mode != "on" && archive.Mode != "always":
			e.add("freshness.archive-off", member.subject(),
				fmt.Sprintf("WAL archiving is %s on the primary protecting %s, so there is no point in time to go back to between copies",
					archiveModeWords(archive.Mode), member.subject()),
				nil, evidence)
		case archiveFailing(archive):
			e.add("freshness.archive-failing", member.subject(),
				fmt.Sprintf("WAL archiving on the primary protecting %s has failed %d times and has not succeeded since",
					member.subject(), archive.FailedCount),
				nil, evidence)
		case archive.ArchivedCount == 0 && archive.LastArchivedWAL == "":
			e.add("freshness.no-point-in-time", member.subject(),
				fmt.Sprintf("WAL archiving is on for %s and has archived nothing, so the newest copy is the only point to go back to",
					member.subject()),
				nil, evidence)
		case e.archiveIdle(archive):
			e.add("freshness.archive-stalled", member.subject(),
				fmt.Sprintf("WAL archiving is on for %s and has recorded no archived segment for %s, and this product cannot tell a hung archiver from a database nobody has written to",
					member.subject(), Duration(int(e.in.Now.Sub(*archive.LastArchivedAt)/time.Minute))),
				map[string]int64{"idleMinutes": int64(e.in.Now.Sub(*archive.LastArchivedAt) / time.Minute)},
				evidence)
		}
		return
	}
	// No readable cluster says anything about archiving. Where there is a copy,
	// that copy is the only point to go back to and nothing proves otherwise.
	// Where a source was declared and could not be read, the evidence rules
	// have already said so and nothing is concluded here.
	if e.coverIncomplete(covering, EventDataDamage) || !e.anyUsableCopy(member, covering) {
		return
	}
	e.add("freshness.no-point-in-time", member.subject(),
		fmt.Sprintf("%s runs a database and nothing read proves its WAL is being archived, so the newest copy is the only point to go back to",
			member.subject()),
		nil, []ReadinessEvidence{{
			Kind: EvidenceNone, NodeID: member.member.NodeID, Name: member.member.Service,
			Detail: "no cluster covering this member was read, so its archiving is unknown",
		}})
}

// judgeBinaryLog is judgeArchiving for MySQL and MariaDB: whether there is any
// point between copies to go back to, and whether a commit this server has
// already acknowledged would survive the host.
//
// The questions are the same as PostgreSQL's and the readings are not. There
// is no archiver to ask, because neither engine ships one: the binary log is
// written to the server's own disk and whether a copy of it is kept anywhere
// else is a question nothing the agent reads can answer. So what is said here
// is what the evidence shows -- how far back this server alone could replay to
// -- and the question of whether that log survives the disaster is left to the
// location rules and the backup evidence, where it belongs.
func (e *readinessEval) judgeBinaryLog(member readinessMember, primary *ProtectionDatabase,
	nodeID, nodeName string) {
	log := primary.Cluster.Primary.BinaryLog
	if log == nil {
		// The engine was read and this reading was not, which is a gap in the
		// evidence rather than a log that is off. Saying "off" here would be
		// the one mistake that matters: it would report a server with a
		// working log as one with none.
		e.add("freshness.no-point-in-time", member.subject(),
			fmt.Sprintf("the server protecting %s is %s and nothing read says whether its binary log is on, so the newest copy is the only point this product can prove",
				member.subject(), primary.engine()),
			nil, []ReadinessEvidence{{
				Kind: EvidenceNone, NodeID: nodeID, Name: nodeName,
				Detail: "the binary log was not among the readings this report carries",
			}})
		return
	}
	evidence := []ReadinessEvidence{{
		Kind: EvidenceArchive, NodeID: nodeID, Name: nodeName,
		ObservedAt: timePointer(primary.ObservedAt),
		Detail: fmt.Sprintf("log_bin %s, %d files, format %s",
			onOffWords(log.Enabled), log.Files, strings.ToLower(log.Format)),
	}}
	switch {
	case !log.Enabled:
		e.add("freshness.binary-log-off", member.subject(),
			fmt.Sprintf("the binary log is off on the %s server protecting %s, so there is no point in time to go back to between copies",
				primary.engine(), member.subject()),
			nil, evidence)
	case log.Files == 0:
		e.add("freshness.no-point-in-time", member.subject(),
			fmt.Sprintf("the binary log is on for %s and the server holds no files of it, so the newest copy is the only point to go back to",
				member.subject()),
			nil, evidence)
	}
	// What the server promises about a commit it has already acknowledged.
	// This is read whatever the log says, because it is a different question
	// from whether a point between copies is reachable, and because MariaDB
	// ships sync_binlog=0: on that engine it is the default rather than a
	// choice anybody made.
	if durable, read := log.durable(); read && !durable {
		e.add("freshness.commit-not-durable", member.subject(),
			fmt.Sprintf("the %s server protecting %s runs with sync_binlog=%d and innodb_flush_log_at_trx_commit=%d, so losing the host loses commits the application was told had succeeded",
				primary.engine(), member.subject(), *log.SyncBinlog, *log.InnodbFlushLogAtTrxCommit),
			map[string]int64{
				"syncBinlog":                *log.SyncBinlog,
				"innodbFlushLogAtTrxCommit": *log.InnodbFlushLogAtTrxCommit,
			}, evidence)
	}
	// A no-loss guarantee that has stopped being kept, which the server says
	// nothing about on its own.
	semi := primary.Cluster.Primary.SemiSync
	if semi != nil && semi.Enabled && !semi.Status {
		e.add("replica.semisync-fallen-back", member.subject(),
			fmt.Sprintf("semi-synchronous replication is switched on for the %s server protecting %s and it is not waiting for any replica, so commits are being acknowledged before any copy holds them",
				primary.engine(), member.subject()),
			nil, evidence)
	}
}

// onOffWords is a setting in the words the server itself uses for it.
func onOffWords(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// archiveOf is the archiver of the primary holding this member's data.
//
// The member's own node comes first, then the nodes of the sources covering it,
// and only then the group at large -- because the primary whose WAL matters is
// often a node the group holds and declares no source on: the source is the
// standby or the repository beside it. That last fallback is why the group is
// read at all, and it only applies where the group runs exactly one primary.
// Where two nodes each run one, there is no saying from here which holds this
// member's data, and taking whichever came first in node order let a healthy
// archiver on one node silence a finding about the other.
func (e *readinessEval) archiveOf(member readinessMember,
	covering []readinessSource) (*ProtectionDatabase, string, string, bool) {
	if database, name, found := e.primaryArchiveOn(member.member.NodeID); found {
		return database, member.member.NodeID, name, true
	}
	for _, source := range covering {
		if source.nodeID == "" {
			continue
		}
		if database, name, found := e.primaryArchiveOn(source.nodeID); found {
			return database, source.nodeID, name, true
		}
	}
	var primary *ProtectionDatabase
	nodeID, nodeName, count := "", "", 0
	for _, id := range e.nodeIDs() {
		if found, name, ok := e.primaryArchiveOn(id); ok {
			primary, nodeID, nodeName, count = found, id, name, count+1
		}
	}
	if count != 1 {
		return nil, "", "", false
	}
	return primary, nodeID, nodeName, true
}

// primaryArchiveOn is the primary reading on one node, whole rather than only
// its archiver, because which reading says whether a point between copies is
// reachable depends on the engine: pg_stat_archiver for PostgreSQL, the
// binary log for MySQL and MariaDB. The search that finds the primary is the
// same either way and is not worth writing twice.
func (e *readinessEval) primaryArchiveOn(nodeID string) (*ProtectionDatabase, string, bool) {
	if nodeID == "" {
		return nil, "", false
	}
	state := e.nodeStateFor(nodeID)
	report := state.report()
	if report == nil {
		return nil, "", false
	}
	for index := range report.Databases {
		database := &report.Databases[index]
		if database.State == ProtectionRead && database.Cluster != nil &&
			database.Cluster.Role == ProtectionRolePrimary && database.Cluster.Primary != nil {
			return database, state.subject(), true
		}
	}
	return nil, "", false
}

func (e *readinessEval) anyUsableCopy(member readinessMember, covering []readinessSource) bool {
	for _, source := range covering {
		if len(e.usableForMember(source, member)) > 0 {
			return true
		}
	}
	return false
}

// archiveIdle is archiving that has succeeded before and has recorded nothing
// since, for longer than the group's own recovery point objective allows.
//
// This one is genuinely ambiguous and the rule says so rather than picking a
// side. An archive_command that hangs or writes nowhere increments neither
// counter, so the last archived time is the only evidence it left -- but a
// database nobody has written to archives nothing either, and with
// archive_timeout unset it will not archive a partial segment to prove it is
// alive. That is the same trap LastTransactionReplayAt sets for a standby, and
// the answer is the same: report the figure, say which two things it cannot
// tell apart, and never read it as working.
//
// The window is the group's recovery point objective where it names one, which
// is not a figure invented here: archiving that has produced nothing for longer
// than the objective cannot deliver a point inside the objective. Where the
// group names none, the fallback constant is ours and says so.
func (e *readinessEval) archiveIdle(archive ProtectionArchive) bool {
	if archive.LastArchivedAt == nil || archive.ArchivedCount == 0 {
		return false
	}
	window := ReadinessArchiveIdleLimit
	if e.in.Group.RPOMinutes != nil {
		window = time.Duration(*e.in.Group.RPOMinutes) * time.Minute
	}
	return e.in.Now.Sub(*archive.LastArchivedAt) > window
}

// archiveFailing is archiving that is on and has not succeeded since its last
// failure, which is worse than archiving that is off because somebody believes
// it works. A failure with no time, or a failure and no success at all, counts:
// nothing there proves it recovered.
func archiveFailing(archive ProtectionArchive) bool {
	if archive.FailedCount == 0 {
		return false
	}
	if archive.LastFailedAt == nil || archive.LastArchivedAt == nil {
		return true
	}
	return !archive.LastFailedAt.Before(*archive.LastArchivedAt)
}

func archiveModeWords(mode string) string {
	if mode == "" {
		return "not reported"
	}
	return mode
}

func readinessEventWords(event RecoveryEvent) string {
	switch event {
	case EventServerFailure:
		return "losing the server"
	case EventDataDamage:
		return "data being damaged or deleted"
	case EventSiteDisaster:
		return "losing the site"
	}
	return string(event)
}

// addForEvent writes a finding for one event only, where the rule fires on
// every event but this answer is about one of them.
func (e *readinessEval) addForEvent(event RecoveryEvent, code, subject, reason string,
	figures map[string]int64, evidence []ReadinessEvidence) {
	rule, found := ReadinessRuleFor(code)
	if !found {
		return
	}
	// A rule fires on the events its row names and no others, whichever way it
	// is written. Several rules are about one event in a group of three and
	// reach this function from a loop over all three, so the row is the guard
	// rather than the caller: add() honours it already, and a rule that said
	// one thing in the table and another on a screen would make the table a
	// decoration. A domain test holds every emitted finding to this.
	if len(rule.Events) > 0 && !slices.Contains(rule.Events, event) {
		return
	}
	key := string(event) + "\x1f" + code + "\x1f" + subject
	if e.written[key] {
		return
	}
	e.written[key] = true
	e.findings = append(e.findings, ReadinessFinding{
		Code: code, Event: event, Item: rule.Item, Verdict: rule.Verdict,
		Subject: subject, Reason: reason, Figures: copyFigures(figures),
		NextStep: rule.NextStep, Basis: e.basisFor(rule.Basis), Evidence: evidence,
	})
}

func (e *readinessEval) blockFor(event RecoveryEvent, item ReadinessItem) {
	if slices.Contains(EventItems[event], item) {
		e.blocked[string(event)+"\x1f"+string(item)] = true
	}
}

// ---------------------------------------------------------------------------
// integrity
// ---------------------------------------------------------------------------

func (e *readinessEval) judgeIntegrity(members []readinessMember, sources []readinessSource) {
	for _, source := range sources {
		if !source.read {
			continue
		}
		// Replication produces no copies by nature, so it is a freshness
		// question and never an integrity one.
		if source.backup == nil || source.source.Kind.IsReplication() {
			continue
		}
		// A repository that was read and holds nothing is a different thing
		// from one that produces nothing. Skipping both together let an empty
		// pgBackRest repository read "ready" for integrity, which is a pass
		// obtained by having nothing to check: the question of whether these
		// copies restore has no answer, and no answer is not a good one.
		if len(source.backup.Copies) == 0 {
			e.add("integrity.no-copies", source.subject(),
				fmt.Sprintf("%s was read and holds no copies at all, so there is nothing whose soundness could be checked",
					source.source.Name),
				nil, []ReadinessEvidence{{
					Kind: EvidenceReport, NodeID: source.nodeID, Name: source.backup.Name,
					Source: source.backup.Source, ObservedAt: timePointer(source.backup.ObservedAt),
					Detail: "the tool listed no copies in this repository",
				}})
			continue
		}
		covered := e.membersCoveredBy(source, members)
		for _, event := range RecoveryEvents {
			if e.judgeSurvivingIntegrity(source, covered, event) || len(covered) == 0 {
				continue
			}
			// This repository is somebody's cover and the event leaves none of
			// its copies behind, so the question has no answer for that event.
			// Reading it as ready would be a pass obtained by having nothing to
			// check -- the same fault integrity.no-copies exists to prevent, one
			// event along. Freshness says what it costs in its own words; this
			// says only that the question went unanswered. A repository that
			// covers no member is answerable for nothing and blocks nothing.
			e.blockFor(event, ItemIntegrity)
		}
		e.judgeSourceRecency(source)
	}
}

// membersCoveredBy is the members whose data this source covers. Where a copy of
// it is kept matters only to them: a repository covering nothing is answerable
// for nothing.
func (e *readinessEval) membersCoveredBy(source readinessSource, members []readinessMember) []readinessMember {
	covered := []readinessMember{}
	for _, member := range members {
		if e.sourceCoversData(source.source, member) {
			covered = append(covered, member)
		}
	}
	return covered
}

// judgeSurvivingIntegrity asks whether the copies of this source that the event
// leaves behind are known to restore.
//
// It is asked once per event, because the answer differs by event and a single
// answer hid the one that matters. A repository whose copy at the other site has
// never been read back, and whose copy at this site has, is verified for losing
// the server and not verified for losing the site -- and the copy at the other
// site is the one a bank would actually be reaching for. A rule that read the
// whole repository at once reported it as verified and said nothing.
//
// Where any copy certainly survives, only those count. Where none does, the ones
// nobody has placed count instead, so a repository whose location nobody records
// is still examined exactly as before: freshness says in its own words that the
// place is unknown, and this question is about soundness rather than place.
// It reports whether it had anything to judge.
func (e *readinessEval) judgeSurvivingIntegrity(source readinessSource,
	covered []readinessMember, event RecoveryEvent) bool {
	kept := e.survivingCopies(source, covered, event, source.backup.Copies)
	if len(kept) == 0 {
		// Nothing of this source outlasts the event. Freshness says what that
		// costs in its own words, and a statement about the soundness of no
		// copies would be a statement about nothing.
		return false
	}
	keptUsable := e.survivingCopies(source, covered, event, source.usable)
	evidence := []ReadinessEvidence{{
		Kind: EvidenceReport, NodeID: source.nodeID, Name: source.backup.Name,
		Source: source.backup.Source, ObservedAt: timePointer(source.backup.ObservedAt),
		Detail: survivingCopyWords(event, len(kept), len(source.backup.Copies)),
	}}
	// Never verified and verified too long ago are different news with
	// different next steps, so they are never the same finding.
	// Asymmetrically, and on purpose.
	//
	// A pass counts only for a copy the filter kept: a verification on a copy
	// that was thrown out is evidence about a copy nobody can restore from,
	// and it was reading as evidence that the repository restores.
	//
	// A failure counts whichever list the copy ended up in. Bad news does not
	// stop being true because the copy also turned out to be unusable for some
	// other reason -- reading failures from the kept list only meant that
	// zeroing a copy's size deleted the record that its read-back had failed,
	// turning not-recoverable into needs-work on strictly less evidence. This
	// is the same asymmetry integrity.latest-failed already runs on.
	verified, failed, newestPass := false, false, time.Time{}
	for _, copied := range keptUsable {
		if copied.Verification != nil && copied.Verification.Result == "passed" {
			verified = true
			if at := copied.Verification.At; at != nil && at.After(newestPass) {
				newestPass = *at
			}
		}
	}
	for _, copied := range kept {
		if copied.Verification != nil && copied.Verification.Result == "failed" {
			failed = true
		}
	}
	switch {
	case failed && !verified:
		// A copy that was read back and failed is affirmative evidence of a bad
		// copy, which is not the same news as never having looked, and must not
		// share its sentence. A failure beside a pass is left to the copy rules:
		// what this case is about is a repository whose only read-back failed.
		e.addForEvent(event, "integrity.verification-failed", source.subject(),
			fmt.Sprintf("a copy of %s that %s leaves behind was read back and the read-back failed, and no copy it leaves behind has ever been read back successfully",
				source.source.Name, readinessEventWords(event)),
			nil, evidence)
	case !verified:
		e.addForEvent(event, "integrity.none-verified", source.subject(),
			fmt.Sprintf("no copy of %s that %s leaves behind carries a verification that passed, so what would be recovered from is not known to restore",
				source.source.Name, readinessEventWords(event)),
			nil, evidence)
	case newestPass.IsZero():
		// Something passed and nothing says when. A verification with no date
		// cannot be shown to be inside any period, so it is not read as one
		// that is.
		e.addForEvent(event, "integrity.verification-stale", source.subject(),
			fmt.Sprintf("a copy of %s was read back and nothing records when, so nothing shows it was inside the year a copy may go unverified",
				source.source.Name),
			nil, evidence)
	case e.in.Now.Sub(newestPass) > ReadinessVerificationMaxAge:
		days := int64(e.in.Now.Sub(newestPass) / (24 * time.Hour))
		e.addForEvent(event, "integrity.verification-stale", source.subject(),
			fmt.Sprintf("the newest copy of %s that %s leaves behind and that was read back was read back %d days ago, over the year a copy may go unverified",
				source.source.Name, readinessEventWords(event), days),
			map[string]int64{"ageDays": days, "limitDays": int64(ReadinessVerificationMaxAge / (24 * time.Hour))},
			evidence)
	}
	return true
}

// survivingCopies is the copies of a source the event leaves behind, out of the
// list given.
//
// Where any copy certainly survives, only those are returned: a repository whose
// surviving copy has never been read back is not vouched for by the one the
// disaster takes. Where none certainly survives, the copies nobody has placed
// are returned instead, so that recording no location never silently stops a
// repository being examined.
func (e *readinessEval) survivingCopies(source readinessSource, covered []readinessMember,
	event RecoveryEvent, copies []ProtectionCopy) []ProtectionCopy {
	definite, unplaced := []ProtectionCopy{}, []ProtectionCopy{}
	for _, copied := range copies {
		switch e.copySurvivesFor(event, covered, source, copied) {
		case survivalYes:
			definite = append(definite, copied)
		case survivalUnknown:
			unplaced = append(unplaced, copied)
		}
	}
	if len(definite) > 0 {
		return definite
	}
	return unplaced
}

// survivingCopyWords says how much of a repository the event leaves behind, so a
// reader checking an integrity verdict knows which copies it was read from.
func survivingCopyWords(event RecoveryEvent, kept, held int) string {
	if kept == held {
		return fmt.Sprintf("all %d copies in this repository outlast %s", held, readinessEventWords(event))
	}
	return fmt.Sprintf("%d of the %d copies in this repository outlast %s",
		kept, held, readinessEventWords(event))
}

// judgeSourceRecency asks the questions about a repository that no event
// changes the answer to: whether its newest copy went wrong, and whether it
// suddenly got smaller. Both are about the repository as a whole and read the
// same whichever event is being judged, so neither is asked per event.
func (e *readinessEval) judgeSourceRecency(source readinessSource) {
	copies := source.backup.Copies
	// A word the tool meant as a failure, or an error on its own error
	// channel. pgBackRest never writes a result word at all, so keying this on
	// the word alone left "the newest copy of this source went wrong" silently
	// unavailable for the flagship tool of the database this product is built
	// around, which is the sentence an operator scanning a list actually
	// reads.
	//
	// A word this product does not recognise is still not a failure here. It
	// is reported as exactly what it is by copy.result-unrecognised, and
	// saying "the newest copy went wrong" of a tool that wrote "complete"
	// would be a false sentence with a next step that sends somebody to look
	// at a backup that worked.
	newest, found := newestCopy(copies)
	if found && (readCopyResult(newest.Result) == copyResultFailed || newest.Error != "") {
		e.add("integrity.latest-failed", source.subject(),
			fmt.Sprintf("the newest copy of %s, %s, went wrong%s, whatever the older ones did",
				source.source.Name, newest.ID, latestFailureWords(newest)),
			nil, []ReadinessEvidence{{
				Kind: EvidenceCopy, NodeID: source.nodeID, Name: newest.ID,
				Source: newest.Repository, ObservedAt: newest.FinishedAt, Detail: newest.Error,
			}})
	}
	e.judgeSizeDrop(source)
}

// judgeSizeDrop asks whether the newest usable copy is under half the median of
// the earlier copies of its source, which is evidence that something stopped
// being copied.
func (e *readinessEval) judgeSizeDrop(source readinessSource) {
	// A truncated list is not a short one. Where the agent cut the copies off,
	// the earlier copies this needs may be the ones it dropped, so "not enough
	// history to judge" would be a statement about our own reading rather than
	// about the repository.
	//
	// It is reported the same way however the comparison was prevented. Keying
	// it to one of the three ways meant that a truncated list with a dated,
	// sized copy said so while a truncated list with no usable copy stayed
	// silent -- the same un-runnable check, reported two ways, and the
	// difference turned on something it does not depend on.
	ran := false
	defer func() {
		if source.backup.CopiesTruncated && !ran {
			e.add("integrity.size-history-truncated", source.subject(),
				fmt.Sprintf("%s holds more copies than the agent reported, so this product has not seen its full history and cannot compare the newest copy against the ones before it",
					source.source.Name),
				nil, []ReadinessEvidence{{
					Kind: EvidenceReport, NodeID: source.nodeID, Name: source.backup.Name,
					Source: source.backup.Source, ObservedAt: timePointer(source.backup.ObservedAt),
					Detail: "the copy list was truncated",
				}})
		}
	}()

	newest, found := newestUsableCopy(source.usable)
	if !found {
		return
	}
	if newest.SizeBytes == nil {
		// The one copy whose size would answer the question does not report
		// one, so the question goes unanswered rather than unasked.
		e.add("integrity.size-unknown", e.copySubject(source, newest),
			fmt.Sprintf("copy %s of %s reports no size, so nothing says whether it holds as much as the copies before it",
				newest.ID, source.source.Name),
			nil, []ReadinessEvidence{{
				Kind: EvidenceCopy, NodeID: source.nodeID, Name: newest.ID,
				Source: newest.Repository, ObservedAt: newest.FinishedAt,
			}})
		return
	}
	earlier := []int64{}
	for _, copied := range source.backup.Copies {
		if copied.ID == newest.ID || copied.SizeBytes == nil || *copied.SizeBytes == 0 {
			continue
		}
		if copied.FinishedAt != nil && newest.FinishedAt != nil && copied.FinishedAt.After(*newest.FinishedAt) {
			continue
		}
		earlier = append(earlier, *copied.SizeBytes)
	}
	if len(earlier) < ReadinessSizeDropMinCopies {
		return
	}
	ran = true
	middle := medianOf(earlier)
	if *newest.SizeBytes*ReadinessSizeDropDenominator >= middle*ReadinessSizeDropNumerator {
		return
	}
	e.add("integrity.size-drop", e.copySubject(source, newest),
		fmt.Sprintf("copy %s of %s holds %d bytes, under half the %d bytes the %d earlier copies run to",
			newest.ID, source.source.Name, *newest.SizeBytes, middle, len(earlier)),
		map[string]int64{"sizeBytes": *newest.SizeBytes, "earlierSizeBytes": middle},
		[]ReadinessEvidence{{
			Kind: EvidenceCopy, NodeID: source.nodeID, Name: newest.ID,
			Source: newest.Repository, ObservedAt: newest.FinishedAt,
		}})
}

func medianOf(values []int64) int64 {
	sorted := append([]int64{}, values...)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

func newestCopy(copies []ProtectionCopy) (ProtectionCopy, bool) {
	newest, found := ProtectionCopy{}, false
	for _, copied := range copies {
		if copied.FinishedAt == nil {
			continue
		}
		if !found || copied.FinishedAt.After(*newest.FinishedAt) {
			newest, found = copied, true
		}
	}
	return newest, found
}

func newestUsableCopy(usable []ProtectionCopy) (ProtectionCopy, bool) { return newestCopy(usable) }

// ---------------------------------------------------------------------------
// location
// ---------------------------------------------------------------------------

// judgeLocation asks where this member's cover is kept.
//
// This product never says a copy is in the wrong place. It says nobody has told
// it where the copy is. A pgBackRest repository on an NFS mount and one on the
// node's own disk read identically from the node, so "not recoverable" would be
// a guess, and a guess in this column is exactly the false confidence the
// product exists to prevent.
func (e *readinessEval) judgeLocation(members []readinessMember, sources []readinessSource) {
	for _, member := range members {
		if !member.judgeable || member.stateful == StatefulNo {
			continue
		}
		covering := e.dataCoveringSources(member, sources)
		// Location is judged once for both events that ask it, and a standby
		// on another node is one of the things that places a member's data
		// elsewhere. So the replica counts here, as it does for losing the
		// server, and an unreadable standby position blocks the item.
		if e.coverIncomplete(covering, EventServerFailure) {
			e.block(ItemLocation)
			continue
		}
		e.judgeOffServer(member, covering)
		e.judgeOffSite(member, covering)
	}
}

// coverSurvival is the best survival among everything that covers this member:
// survivalYes where at least one copy or standby certainly outlasts the event.
//
// Location asks the same question freshness does and must answer it the same
// way, so both read it from the one pair of survival rules. Where they drifted
// apart a group read as off site on the strength of a copy the disaster takes.
func (e *readinessEval) coverSurvival(member readinessMember, covering []readinessSource,
	event RecoveryEvent) readinessSurvival {
	best := survivalNo
	for _, source := range covering {
		// Being declared on another node is not being kept there: a source that
		// was never read, or that holds nothing usable for this member, places
		// no copy anywhere.
		for _, copied := range e.usableForMember(source, member) {
			if got := e.copySurvives(event, member, source, copied); got > best {
				best = got
			}
		}
		if source.replica != nil && source.replica.usable && source.replica.atKnown {
			if got := e.replicaSurvives(event, member, source.replica); got > best {
				best = got
			}
		}
	}
	return best
}

func (e *readinessEval) judgeOffServer(member readinessMember, covering []readinessSource) {
	if e.coverSurvival(member, covering, EventServerFailure) == survivalYes {
		return
	}
	e.add("location.off-server-unknown", member.subject(),
		fmt.Sprintf("nothing says any cover for %s is anywhere but %s itself: no copy records a location away from it and no cover is read from another node",
			member.subject(), member.node.displayName()),
		nil, e.locationEvidence(member, covering))
}

func (e *readinessEval) judgeOffSite(member readinessMember, covering []readinessSource) {
	ownSite := member.node.SiteID
	if ownSite == "" {
		// The group's primary site is a different fact from this member's own
		// node's site, and it is the closest thing to it on the record.
		ownSite = e.in.Group.PrimarySiteID
	}
	if ownSite == "" {
		// Nothing says where the member is, so nothing can say a copy is
		// somewhere else. This used to pass the item: the loop below returned
		// on the first located copy without writing anything, which turned a
		// missing fact into a guess of "fine" -- the one direction this file
		// says it never guesses in.
		e.add("location.member-site-unknown", member.subject(),
			fmt.Sprintf("nothing records which site %s is at, so nothing can say any copy of it is kept at another one",
				member.subject()),
			nil, append(member.evidence(), e.locationEvidence(member, covering)...))
		return
	}
	if e.coverSurvival(member, covering, EventSiteDisaster) == survivalYes {
		return
	}
	// Nothing survives it for certain. Whether every copy that says where it is
	// says this site, or no copy says anything at all, is the difference between
	// a fact to act on and a record to fill in, so the two never share a
	// sentence.
	placed := false
	for _, source := range covering {
		for _, copied := range e.usableForMember(source, member) {
			if copied.Location.Site != "" {
				placed = true
			}
		}
	}
	if placed {
		e.add("location.same-site", member.subject(),
			fmt.Sprintf("every copy covering %s that says where it is kept says %s, which is the site the disaster takes",
				member.subject(), ownSite),
			nil, e.locationEvidence(member, covering))
		return
	}
	e.add("location.off-site-unknown", member.subject(),
		fmt.Sprintf("no cover for %s is known to be at another site, and no copy says where it is kept",
			member.subject()),
		nil, e.locationEvidence(member, covering))
}

func (e *readinessEval) locationEvidence(member readinessMember, covering []readinessSource) []ReadinessEvidence {
	evidence := []ReadinessEvidence{}
	for _, source := range covering {
		for _, copied := range e.usableForMember(source, member) {
			evidence = append(evidence, ReadinessEvidence{
				Kind: EvidenceCopy, NodeID: source.nodeID, Name: copied.ID,
				Source: copied.Repository, ObservedAt: copied.FinishedAt,
				Detail: locationWords(copied.Location),
			})
		}
	}
	if len(evidence) == 0 {
		evidence = append(evidence, ReadinessEvidence{
			Kind: EvidenceNone, NodeID: member.member.NodeID, Name: member.member.Service,
			Detail: "no copy covering this member records where it is kept",
		})
	}
	return evidence
}

func locationWords(location ProtectionLocation) string {
	switch {
	case location.Site == "" && location.Medium == "":
		return "this copy records no location"
	case location.Site == "":
		return "medium " + location.Medium + ", no site recorded"
	case location.Medium == "":
		return "site " + location.Site
	}
	return "site " + location.Site + ", medium " + location.Medium
}

// ---------------------------------------------------------------------------
// The fence
// ---------------------------------------------------------------------------

// judgeRestoreTest reads this group's restore drills.
//
// A drill is one host restoring one backup into a dedicated directory,
// starting the database from it, asking it whether the data came back,
// measuring how long that took and removing it again. Nothing else in this
// product answers "can this group actually be recovered" with anything but an
// inference from what a backup tool said about its own files.
//
// It is not the recovery drill a financial regulator asks for, and the rules
// below never say it is. 전자금융감독규정 제23조제10항 asks for an exercise of
// the contingency plan; this measures a restore. Both are cited where the
// obligation to verify a copy is restorable is the part a drill answers, and
// nowhere does a passed drill mark a yearly exercise as done.
func (e *readinessEval) judgeRestoreTest() {
	if e.in.DrillsUnreadable {
		e.add("restore-test.unreadable", e.groupSubject(),
			fmt.Sprintf("this product holds restore drill records for %s that it could not read, so what the last drill came to is not known here", e.groupSubject()),
			nil, []ReadinessEvidence{{Kind: EvidenceDrill, Name: e.groupSubject(),
				Detail: "the drill records of this group did not read back"}})
		return
	}
	drills := e.in.Drills
	newest, anyFinished := NewestFinishedDrill(drills)
	passed, anyPassed := NewestPassedDrill(drills)

	if !anyFinished {
		e.addStep("restore-test.not-recorded", e.groupSubject(),
			fmt.Sprintf("nothing records a restore drill of %s, so this product cannot confirm that a backup of it can be restored or how long that takes",
				e.groupSubject()),
			e.drillNextStep(), nil,
			[]ReadinessEvidence{{Kind: EvidenceNone, Name: e.groupSubject(),
				Detail: "no drill has been recorded for this group"}})
		return
	}

	// A drill that failed is the strongest thing this engine can read. Every
	// other item infers from what a tool said about its own files; this is the
	// one case where a copy was read back and did not come back.
	//
	// The newest drill decides, and an older one that worked does not cover
	// for it: the older drill is evidence about an older copy, and the copy
	// somebody would restore today is the one that did not come back.
	if !newest.Passed() {
		e.add("restore-test.failed", e.groupSubject(),
			fmt.Sprintf("the last restore drill of %s failed at the %s stage: %s", e.groupSubject(),
				orWord(newest.Stage, "unrecorded"), orWord(newest.Reason, "no reason was recorded")),
			map[string]int64{"ageDays": int64(newest.Age(e.in.Now).Hours() / 24)},
			e.drillEvidence(newest, "this drill failed"))
		if !anyPassed {
			// Nothing else can be said: every rule below reads the newest
			// drill that worked, and there is none.
			return
		}
	}

	// A drill that worked and left the data on the host is not one anybody
	// should be told passed, and the agent records it as failed; a newer
	// unfinished or failed drill after a passed one is still worth saying.
	if newest.Cleanup == DrillCleanupFailed {
		e.add("restore-test.left-data-behind", e.drillSubject(newest),
			fmt.Sprintf("a restore drill of %s left what it restored on %s: %s", e.groupSubject(),
				orWord(newest.NodeName, newest.NodeID), orWord(newest.CleanupProof, "the host did not say what is left")),
			nil, e.drillEvidence(newest, "this drill's clean-up did not prove the data was removed"))
	}

	age := passed.Age(e.in.Now)
	days := int64(age.Hours() / 24)
	if days > ReadinessDrillCurrentDays {
		e.add("restore-test.stale", e.groupSubject(),
			fmt.Sprintf("the last restore drill of %s that worked was %d days ago, past the %d days this product counts as current, so what it proved is about a setup that may have moved on",
				e.groupSubject(), days, ReadinessDrillCurrentDays),
			map[string]int64{"ageDays": days, "limitDays": ReadinessDrillCurrentDays},
			e.drillEvidence(passed, "the newest drill that worked"))
	}

	// What the drill restored against what this group holds now. A drill is
	// evidence about the setup it ran against, and a setup that has moved on
	// since makes it evidence about something else.
	if reason, moved := e.drillSetupMoved(passed); moved {
		e.add("restore-test.setup-changed", e.groupSubject(), reason, nil,
			e.drillEvidence(passed, "the newest drill that worked"))
	}

	if e.in.Group.RecoverySiteID != "" && !e.anyDrillOnTheRecoverySite(drills) {
		e.add("restore-test.primary-site-only", e.groupSubject(),
			fmt.Sprintf("every restore drill of %s that worked ran beside the primary, so nothing proves the recovery site can read these copies or how long it takes there",
				e.groupSubject()),
			nil, e.drillEvidence(passed, "the newest drill that worked, and it did not run at the recovery site"))
	}

	// The measured restore against the recovery time the operator set. Only on
	// data damage: that is the one event where a restore is always the
	// recovery, and where the restore's own time is therefore the floor under
	// the whole recovery rather than one branch of it.
	if e.in.Group.RTOMinutes != nil {
		target := int64(*e.in.Group.RTOMinutes) * 60
		measured := int64(passed.MeasuredSeconds())
		if target > 0 && measured > target {
			e.add("restore-test.slower-than-the-target", e.groupSubject(),
				fmt.Sprintf("restoring %s took %s in the last drill that worked, past the %d minutes this group set as its recovery time, and that is the restore alone: deciding, approving, switching over and checking the service are all still to come",
					e.groupSubject(), readinessDuration(measured), *e.in.Group.RTOMinutes),
				map[string]int64{"measuredSeconds": measured, "targetSeconds": target,
					"dataBytes": passed.DataBytes},
				e.drillEvidence(passed, "the newest drill that worked"))
		}
	}

	// And what the drill could not measure. A drill that read a position and
	// no moment proves the copy restores and says nothing about how much data
	// a recovery from it would lose.
	if !passed.PointMeasured() {
		e.add("restore-test.point-not-measured", e.groupSubject(),
			fmt.Sprintf("the last restore drill of %s restored to write-ahead log position %s and the restored database reported no commit time there, so this product cannot say what moment a recovery from that copy would reach",
				e.groupSubject(), orWord(passed.PointLSN, "an unrecorded position")),
			nil, e.drillEvidence(passed, "the newest drill that worked"))
	}
}

// ReadinessDrillCurrentDays is how recently a restore drill has to have worked
// for what it proved to still be about this group.
//
// Thirty-one days, and the figure is quoted rather than chosen. NIST SP
// 800-209 DP-SS-R3(b) is the only one of the four documents that gives a
// number for this at all: "Periodically test backups (at least monthly for
// critical data) to verify their integrity and their ability to be restored."
// Every group this product is for holds critical data, so monthly it is, and
// thirty-one days is monthly without a finding that fires on the long months.
//
// What the other documents say, for the reader who expects a yearly figure
// here: 전자금융감독규정 제13조제1항제7호 and 행정안전부고시 제19조제4항 both
// ask for verification "정기적으로" and give no interval. The yearly figures in
// 전자금융감독규정 제23조제10항, 제24조제1항 and 행정안전부고시 제20조 are for the
// switchover and emergency-response drills, which a restore drill is not.
const ReadinessDrillCurrentDays = 31

// drillNextStep names the drill this group's own profile asks for, where its
// profile asks for one. The wording is careful: the profile's own requirement
// is an exercise of a contingency plan, and a restore drill is a step towards
// being able to pass one rather than the thing itself.
func (e *readinessEval) drillNextStep() string {
	for _, code := range []string{"failover-drill", "emergency-drill", "recovery-drill"} {
		for _, requirement := range e.in.Profile.Requirements {
			if requirement.Code != code || requirement.Source.Article == "" {
				continue
			}
			return fmt.Sprintf("Run a restore drill of this group and record it. %s separately asks of this group: %s -- a restore drill does not answer that, and recording one does not mark it done.",
				requirement.Source.Article, requirement.Text)
		}
	}
	rule, _ := ReadinessRuleFor("restore-test.not-recorded")
	return rule.NextStep
}

// readinessDuration is a number of seconds in words an operator reads.
func readinessDuration(seconds int64) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%d seconds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%d minutes", (seconds+30)/60)
	default:
		return fmt.Sprintf("%.1f hours", float64(seconds)/3600)
	}
}

// readinessBytes is a size in words, in the units a storage figure is read in.
func readinessBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, exponent := float64(bytes)/unit, 0
	for value >= unit && exponent < 4 {
		value /= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %sB", value, []string{"Ki", "Mi", "Gi", "Ti", "Pi"}[exponent])
}

// drillSubject names the host a drill ran on, for the findings that are about
// that host rather than about the group.
func (e *readinessEval) drillSubject(record DrillRecord) string {
	if record.NodeName != "" {
		return record.NodeName
	}
	if record.NodeID != "" {
		return record.NodeID
	}
	return e.groupSubject()
}

// drillEvidence is one drill as a piece of evidence. It carries the node id so
// a reader whose scope covers only some nodes is shown only what they may see,
// and it says what the drill was rather than what it found: the findings say
// that.
func (e *readinessEval) drillEvidence(record DrillRecord, detail string) []ReadinessEvidence {
	where := "on " + e.drillSubject(record)
	if record.SiteName != "" {
		where += " at " + record.SiteName
	}
	return []ReadinessEvidence{{
		Kind: EvidenceDrill, Name: record.Drill, NodeID: record.NodeID,
		Detail: fmt.Sprintf("%s: %s restored %s from %s %s", detail, record.Tool,
			orWord(record.Copy, "a copy"), orWord(record.Source, "its repository"), where),
	}}
}

// anyDrillOnTheRecoverySite is whether any drill that worked ran on a host at
// the group's recovery site.
func (e *readinessEval) anyDrillOnTheRecoverySite(drills []DrillRecord) bool {
	for _, record := range drills {
		if record.Passed() && record.OnRecoverySite {
			return true
		}
	}
	return false
}

// drillSetupMoved is whether what this group holds now is no longer what the
// drill restored, and in what way. Only things this engine can actually read
// are compared: the database major version the copy came up under, the tool
// the copies are taken with, and how much bigger the newest copy is than the
// one the drill restored. Anything else a change could be -- a different
// repository, a re-keyed one, a schema nobody drilled -- is not readable from
// here and is not claimed.
func (e *readinessEval) drillSetupMoved(record DrillRecord) (string, bool) {
	versions, tools, newestCopyBytes := e.groupSetupNow()
	if major := record.MajorVersion(); major != "" && len(versions) > 0 && !slices.Contains(versions, major) {
		return fmt.Sprintf("the last restore drill of %s came up under PostgreSQL %s and this group now runs %s, so what that drill proved was about a different major version",
			e.groupSubject(), major, strings.Join(versions, ", ")), true
	}
	if record.Tool != "" && len(tools) > 0 && !slices.Contains(tools, record.Tool) {
		return fmt.Sprintf("the last restore drill of %s restored with %s and this group's copies are now taken with %s, so nothing has read back a copy made the way these are",
			e.groupSubject(), record.Tool, strings.Join(tools, ", ")), true
	}
	// Four times is this product's own figure, and the reason is the clock
	// rather than the bytes: a restore that was measured against a quarter of
	// today's data says nothing useful about how long today's would take.
	if record.DataBytes > 0 && newestCopyBytes > record.DataBytes*readinessDrillGrowthFactor {
		return fmt.Sprintf("the last restore drill of %s restored %s and this group's newest copy is %s, more than %d times as much, so the time that drill measured is not the time a recovery would take now",
			e.groupSubject(), readinessBytes(record.DataBytes), readinessBytes(newestCopyBytes), readinessDrillGrowthFactor), true
	}
	return "", false
}

// readinessDrillGrowthFactor is how much bigger this group's data may get
// before a drill's measured time stops meaning anything.
const readinessDrillGrowthFactor = 4

// groupSetupNow is what this group's own evidence says it is made of today:
// the database major versions, the backup tools, and the size of the biggest
// copy anything reported.
func (e *readinessEval) groupSetupNow() (versions, tools []string, newestCopyBytes int64) {
	for _, id := range e.nodeIDs() {
		report := e.in.Evidence[id].Report
		if report == nil {
			continue
		}
		for _, database := range report.Report.Databases {
			// Only PostgreSQL: a drill restores a PostgreSQL cluster, and
			// comparing its major version with a MySQL server's would be
			// comparing two different numbers that happen to look alike.
			if database.Cluster == nil || (database.Engine != "" && database.Engine != ProtectionEnginePostgreSQL) {
				continue
			}
			major, _, found := strings.Cut(database.Cluster.Version, ".")
			if !found {
				major = database.Cluster.Version
			}
			if major = strings.TrimSpace(major); major != "" && !slices.Contains(versions, major) {
				versions = append(versions, major)
			}
		}
		for _, backup := range report.Report.Backups {
			if backup.Tool != "" && !slices.Contains(tools, backup.Tool) {
				tools = append(tools, backup.Tool)
			}
			for _, copy := range backup.Copies {
				if copy.SizeBytes != nil && *copy.SizeBytes > newestCopyBytes {
					newestCopyBytes = *copy.SizeBytes
				}
			}
		}
	}
	slices.Sort(versions)
	slices.Sort(tools)
	return versions, tools, newestCopyBytes
}

func orWord(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// nodeStateFor re-gates one node without writing its findings again, for the
// few questions that read a node the group does not declare a source on.
func (e *readinessEval) nodeStateFor(id string) readinessNodeState {
	node, known := e.in.Nodes[id]
	if !known {
		node = ReadinessNode{ID: id, Name: id}
	}
	state := readinessNodeState{node: node, evidence: e.in.Evidence[id]}
	report := state.evidence.Report
	state.readable = state.evidence.Online && state.evidence.Status == readinessStatusOK &&
		report != nil &&
		!report.ObservedAt.After(e.in.Now.Add(ReadinessClockSkewLimit)) &&
		e.in.Now.Sub(report.ObservedAt) <= ReadinessEvidenceMaxAge
	return state
}

// replicaPlacedWords says what placed a standby's recovery point, so a reader
// checking the verdict knows which reading to look at.
func replicaPlacedWords(replica *readinessReplica) string {
	if replica.bytesKnown {
		return fmt.Sprintf("a streaming standby, %d bytes behind its primary at the moment this was measured",
			replica.behindBytes)
	}
	if replica.transactionsKnown {
		return fmt.Sprintf("a connected replica, %d transactions behind its source at the moment this was measured",
			replica.behindTransactions)
	}
	return "a streaming standby with a running receiver and nothing waiting to be replayed"
}

// longestDelay is the longest deliberate delay among a member's replicas, and
// nought where none of them is delayed.
//
// The longest rather than the shortest, because the question it answers is how
// long the group has to notice a deletion before every copy of the data has
// applied it, and that is decided by the replica that applies last.
func longestDelay(covering []readinessSource) int64 {
	longest := int64(0)
	for _, source := range covering {
		if source.replica == nil || !source.replica.usable {
			continue
		}
		if source.replica.delaySeconds <= 0 {
			// An ordinary replica among delayed ones applies a deletion at
			// once, so the group has no time at all and the plain sentence is
			// the true one.
			return 0
		}
		longest = max(longest, source.replica.delaySeconds)
	}
	return longest
}

// judgeMembership reads Group Replication and Galera membership, which is the
// one reading that can say a server is replicated when nothing else does.
//
// A member of either has no replica thread and no standby list: it is
// replicated by the group, and every reading this product makes of a replica
// comes back empty on it. So the readings are reported for what they are, and
// where the membership itself could not be read that is said rather than taken
// for a server nobody replicates.
func (e *readinessEval) judgeMembership(read readinessSource, state readinessNodeState,
	database *ProtectionDatabase, evidence []ReadinessEvidence) {
	membership := database.Cluster.Membership
	if membership == nil {
		return
	}
	if !membership.Readable {
		e.add("replica.membership-unread", read.subject(),
			fmt.Sprintf("the server %s on %s is in %s and its membership could not be read: %s",
				read.source.Name, state.subject(),
				membershipWords(membership.Technology), membership.Reason),
			nil, evidence)
		return
	}
	if healthy, known := membership.healthy(); known && !healthy {
		e.add("replica.membership-degraded", read.subject(),
			fmt.Sprintf("the server %s on %s is in %s and reports its own state as %s, which is neither fully joined nor out of the group",
				read.source.Name, state.subject(),
				membershipWords(membership.Technology), membership.State),
			nil, evidence)
	}
}

// membershipWords names a replication technology as an operator would.
func membershipWords(technology string) string {
	switch technology {
	case ProtectionGroupReplication:
		return "a Group Replication group"
	case ProtectionGalera:
		return "a Galera cluster"
	default:
		return "a replication group"
	}
}
