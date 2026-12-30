package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Whether this group can actually be switched over, and whether it ever has
// been.
//
// These are the two questions the readiness page used to answer with a line
// saying nobody had asked them. `unchecked.failover-path` said "whether the
// failover itself works -- addresses, DNS, routing -- is not read yet", and it
// sat on every group beside a restore drill that proved a copy comes back and
// proved nothing at all about a switchover. Both questions are now asked, from
// two different kinds of evidence:
//
//   - The plan. Generating a group's failover plan already works out
//     everything that stands in the way of one: a recovery site nobody
//     recorded, a host whose actuator declares no promote, a standby that is
//     behind or not connected, an address no host will answer for, traffic
//     settings nobody filled in, a service nothing checks from outside. Those
//     gaps are the failover path, read from the records rather than guessed
//     at, and the engine reads them here.
//
//   - The switch itself. A drill is a real switch and back, declared as a
//     drill, approved by a second person, and held to every proof a real one
//     is held to. What it came to is the strongest evidence on this page
//     about a site disaster, for the same reason a restore drill is the
//     strongest about data damage: everything else on the page is an
//     inference from what some tool said about its own files, and this is the
//     one case where the thing was actually done.
//
// 전자금융감독규정 제23조제10항 asks a financial institution running a recovery
// centre for 매년 1회 이상 재해복구센터로 실제 전환하는 재해복구전환훈련 -- at
// least once a year, a drill that really switches over to the recovery centre.
// 행정안전부고시 제20조제1항제1호 asks the same of an A1 or A2 system: 연 1회
// 이상 실전환 훈련. Those are the two documents that ask for a real switch, and
// a group on neither of them still gets the finding, as this product's own
// rule: a switchover nobody has ever done is a switchover nobody knows about,
// whatever paperwork applies.
//
// What is deliberately NOT here: 행정안전부고시 제20조제1항제2호 and 제3호 ask an
// A3 or A4 system for a 도상훈련 -- a tabletop -- and for A3 a 모의훈련 every
// three years. This product does not record tabletops and does not pretend a
// switchover drill is one, so for those grades the obligation is reported from
// the profile and no rule here claims to answer it.

// FailoverWayBack is the way home from one switch: the failback or planned
// switch that took the group back afterwards.
//
// A drill is a switch AND back. The way out can be proven by the drill itself;
// the way home cannot, because the old side has to be rebuilt as a standby
// from the side that took over before anything can switch back to it, and that
// is work a DBA does by hand. So the way home is a second run, and a drill
// whose second run never happened has rehearsed half of what it set out to.
type FailoverWayBack struct {
	RunID      string     `json:"runId"`
	Kind       string     `json:"kind"`
	Succeeded  bool       `json:"succeeded"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// FailoverDrillRecord is one recorded switch of one group, as readiness reads
// it. The caller derives it from the run and the declaration that authorised
// the run; nothing here reads a store.
//
// A real failover is in this list too, and counts. 제23조제10항 asks for a
// 재해복구전환훈련, and a bank that really switched to its recovery centre in
// March because the primary centre lost power has done the thing the drill
// rehearses. Telling an operator to practise what they have just lived through
// would be this product reading the word 훈련 and not the sentence.
type FailoverDrillRecord struct {
	RunID   string `json:"runId"`
	GroupID string `json:"groupId"`
	// Drill is whether this was declared as a practice. Both kinds are judged
	// the same; the word is carried so every sentence about it says which it
	// was.
	Drill bool `json:"drill"`
	// Kind is PlanFailover, PlanPlannedSwitch or PlanFailback.
	Kind string `json:"kind"`

	// DeclaredAt is where the recovery time starts: 행정안전부고시 제18조제4항
	// measures from 재해 선포한 시점. ProvenAt is where it stops: the moment
	// the core function was confirmed normal, which is the moment this run's
	// service proof finished. Nil where no step ever proved it, and a drill
	// with no ProvenAt yields no recovery time at all rather than a figure
	// measured to some other moment.
	DeclaredAt time.Time  `json:"declaredAt"`
	ProvenAt   *time.Time `json:"provenAt,omitempty"`

	// Status is the run's own, Finished whether it is over either way, and
	// Succeeded whether it got to the end. A run still going is none of the
	// three and is not judged.
	Status    string `json:"status"`
	Finished  bool   `json:"finished"`
	Succeeded bool   `json:"succeeded"`

	DeclaredBy string `json:"declaredBy,omitempty"`
	ApprovedBy string `json:"approvedBy,omitempty"`

	// ServiceProven is whether a step asked the service, from outside every
	// host, whether it answered, and got an answer. Without it there is no
	// second endpoint for the measurement and no proof the switch achieved
	// anything.
	ServiceProven bool `json:"serviceProven"`
	// Proven and Attested are how the servers that could still have been
	// writing were settled, counted apart exactly as they are everywhere else.
	// Unsettled is every server in the run's own fence list that nothing
	// settled at all.
	Proven    int      `json:"proven"`
	Attested  int      `json:"attested"`
	Unsettled []string `json:"unsettled"`

	// MeasuredLossSeconds is what the standby was behind by when its position
	// was read, just before the promote. Nil where nothing read it, and that
	// is a drill that gives no recovery point.
	MeasuredLossSeconds *int `json:"measuredLossSeconds,omitempty"`

	// WayBack is the run that took this group home afterwards, where one
	// finished. Nil on a switch nothing came back from.
	WayBack *FailoverWayBack `json:"wayBack,omitempty"`
}

// Age is how long ago this switch was declared.
func (r FailoverDrillRecord) Age(now time.Time) time.Duration { return now.Sub(r.DeclaredAt) }

// Words is what this switch is called on a screen: the drill marking and the
// kind, in the one place that decides it.
func (r FailoverDrillRecord) Words() string {
	kind := r.Kind
	if kind == "" {
		kind = PlanFailover
	}
	return DrillWords(r.Drill) + " " + kind
}

// RecoverySeconds is the recovery time this switch measured, as
// 행정안전부고시 제18조제4항 defines it: from the declaration to the moment the
// core function was confirmed normal. Absent where either end is missing,
// never substituted from another moment.
func (r FailoverDrillRecord) RecoverySeconds() (int, bool) {
	if r.ProvenAt == nil || r.DeclaredAt.IsZero() || !r.ProvenAt.After(r.DeclaredAt) {
		return 0, false
	}
	return int(r.ProvenAt.Sub(r.DeclaredAt).Seconds()), true
}

// Stands reports whether this switch stands as a proof that this group can be
// switched over: it finished, it got to the end, nothing was left unsettled,
// and the service was proven afterwards.
//
// It is deliberately not "it succeeded". A run can reach its last step with
// nothing having confirmed the service answered, and that is a switch with no
// evidence that anything was recovered.
func (r FailoverDrillRecord) Stands() bool {
	return r.Finished && r.Succeeded && len(r.Unsettled) == 0 && r.ServiceProven
}

// NewestFailoverDrill is the newest finished switch of a group, and whether
// there is one.
func NewestFailoverDrill(records []FailoverDrillRecord) (FailoverDrillRecord, bool) {
	return newestFailover(records, func(r FailoverDrillRecord) bool { return r.Finished })
}

// NewestStandingFailoverDrill is the newest switch that stands as a proof.
func NewestStandingFailoverDrill(records []FailoverDrillRecord) (FailoverDrillRecord, bool) {
	return newestFailover(records, FailoverDrillRecord.Stands)
}

// newestFailover is the newest record matching a test, by the moment it was
// declared. The store's order is not trusted: a list that arrived oldest first
// would otherwise make the first drill ever run the one every rule reads.
func newestFailover(records []FailoverDrillRecord, want func(FailoverDrillRecord) bool) (FailoverDrillRecord, bool) {
	var newest FailoverDrillRecord
	found := false
	for _, record := range records {
		if !want(record) {
			continue
		}
		if !found || record.DeclaredAt.After(newest.DeclaredAt) {
			newest, found = record, true
		}
	}
	return newest, found
}

// ---------------------------------------------------------------------------
// The yearly obligation
// ---------------------------------------------------------------------------

// ReadinessFailoverDrillCurrentDays is how recently a group has to have been
// switched over for real for that to still say anything about it.
//
// 365 days, and the figure is quoted rather than chosen. Both documents that
// ask for a real switch ask for it 연 1회 이상 -- at least once a year:
// 전자금융감독규정 제23조제10항 and 행정안전부고시 제20조제1항제1호. A group on
// neither is held to the same figure as this product's own rule, because the
// alternative is to hold it to nothing.
const ReadinessFailoverDrillCurrentDays = 365

// ReadinessDue is an obligation that falls due again, and when.
//
// It is on the verdict rather than inside a finding because a group that is
// ready still has to know when the next drill is. Everything else on this page
// is a judgement about now; this is the one thing on it about a date in the
// future, and an operator who has to work out "a year after the last one"
// themselves is an operator who works it out wrong once.
type ReadinessDue struct {
	Code  string `json:"code"`
	Every string `json:"every"`
	// Text is the obligation in the words of the profile that asks for it.
	Text string `json:"text"`
	// LastAt is the last one that stood as a proof, DueAt when the next one
	// falls due, and both are absent where nothing has ever been done: there
	// is no date to count a year from, and the obligation is simply open.
	LastAt  *time.Time `json:"lastAt,omitempty"`
	DueAt   *time.Time `json:"dueAt,omitempty"`
	Overdue bool       `json:"overdue"`
	// DaysLeft is how long there is, negative where it is past. Absent with
	// DueAt.
	DaysLeft *int             `json:"daysLeft,omitempty"`
	Basis    []ReadinessBasis `json:"basis"`
}

// FailoverDrillObligation is what this group's own profile asks about
// switching over for real, and whether it asks at all.
//
// Finance asks it of every group on the profile: 제23조제10항 binds a 금융회사
// operating a 제8항 recovery centre, and a group on this profile is one.
//
// 행정안전부고시 asks it by grade, and only of A1 and A2 (제20조제1항제1호: 연
// 1회 이상 실전환 훈련). 제2호 asks an A3 system for a tabletop with a
// simulation every three years and 제3호 asks A4 for a tabletop including a
// restore of the remotely vaulted data. This product records neither, so for
// those grades it returns nothing rather than citing a clause at a group it
// does not ask this of.
func FailoverDrillObligation(profile CriteriaProfile, tier string) (CriteriaRequirement, bool) {
	switch profile.ID {
	case ProfileFinance:
		return profileRequirement(profile, "failover-drill")
	case ProfileGeneral:
		switch strings.ToLower(tier) {
		case "a1", "a2":
			return profileRequirement(profile, "recovery-drill")
		}
	}
	return CriteriaRequirement{}, false
}

// profileRequirement is one of a profile's requirements by code.
func profileRequirement(profile CriteriaProfile, code string) (CriteriaRequirement, bool) {
	for _, requirement := range profile.Requirements {
		if requirement.Code == code {
			return requirement, true
		}
	}
	return CriteriaRequirement{}, false
}

// ---------------------------------------------------------------------------
// The rules
// ---------------------------------------------------------------------------

// judgeFailoverPath reads whether a switchover of this group could run at all,
// from the gaps its own plan generator found.
//
// Nothing here works anything out. The plan generator is the one place that
// knows what a failover of a group needs, and a second implementation of that
// question in the readiness engine would be a second answer to it: a group
// would read ready here and refuse to start there, or the reverse, and nobody
// could say which was right.
func (e *readinessEval) judgeFailoverPath() {
	reading := e.in.FailoverPath
	if reading == nil {
		e.add("failover-path.not-read", e.groupSubject(),
			fmt.Sprintf("this server has not yet worked out whether a switchover of %s could run, so whether the way to the recovery site works is not known here",
				e.groupSubject()),
			nil, []ReadinessEvidence{{Kind: EvidenceNone, Name: e.groupSubject(),
				Detail: "no switchover plan has been read for this group"}})
		return
	}
	if reading.Unreadable != "" {
		e.add("failover-path.unreadable", e.groupSubject(),
			fmt.Sprintf("the switchover plan of %s could not be built, so what stands in the way of one is not known here: %s",
				e.groupSubject(), reading.Unreadable),
			nil, []ReadinessEvidence{{Kind: EvidenceGroup, Name: e.groupSubject(), Detail: reading.Unreadable}})
		return
	}
	blocking, warnings, _ := reading.split()
	if len(blocking) > 0 {
		// Only the blocking gaps, and the warnings as a count beside them. A
		// reader told six things is told none of them, and the blocking ones
		// are what stops a switchover from starting at all.
		e.addGapFindings("failover-path.cannot-run", blocking, len(warnings))
		return
	}
	// No finding at all where only the standing gaps are left, which is what a
	// healthy group's real plan looks like: this item reads ready, and what
	// this product never reads is said on the plan page and answered by
	// whether the group has actually been switched over.
	e.addGapFindings("failover-path.gaps", warnings, 0)
}

// addGapFindings writes one finding per subject the gaps are about.
//
// Per subject, not one finding for the lot, and that is not a presentation
// choice. A finding about a node carries that node's id in its evidence, which
// is the one field the scope filter reads: a reader who may not see node-02 has
// the whole finding taken out and counted, rather than reading node-02's name
// in a sentence about the group. A single joined finding would be about the
// group and would carry every node's name in its prose, which is exactly the
// leak the filter exists to prevent -- and is the bug the first version of this
// had, caught by the scope test rather than by review.
func (e *readinessEval) addGapFindings(code string, gaps []FailoverGap, otherWarnings int) {
	order := []string{}
	bySubject := map[string][]FailoverGap{}
	for _, gap := range gaps {
		if _, seen := bySubject[gap.Subject]; !seen {
			order = append(order, gap.Subject)
		}
		bySubject[gap.Subject] = append(bySubject[gap.Subject], gap)
	}
	// How old the plan reading is, in every one of these findings.
	//
	// This engine does not build a plan per group on every round -- that is
	// too much work for a sweep over a fleet -- so it reads one at its own
	// cadence and judges every round from what it last read. A gap somebody
	// has just closed therefore stands on this page until the next reading.
	// Measured in the field: a management controller was checked and proven,
	// the plan page agreed within two minutes, and this page went on saying
	// nobody had ever checked it -- correctly, from an older reading, and with
	// nothing on the finding to say so. A reader cannot tell a stale finding
	// from a live one unless it says when it was read.
	age, ageWords := e.failoverReadingAge()
	for _, subject := range order {
		own := bySubject[subject]
		figures := map[string]int64{"gaps": int64(len(own))}
		if otherWarnings > 0 {
			figures["warningGaps"] = int64(otherWarnings)
		}
		if age != nil {
			figures["planReadMinutesAgo"] = *age
		}
		e.add(code, e.gapSubjectWords(subject), gapSentence(own)+ageWords, figures, e.gapEvidence(own))
	}
}

// gapSubjectWords is what to call a gap's subject on a readiness page. A gap
// about a node names it by its id, because the plan page shows ids beside
// names; this page shows names, as every other finding on it does.
func (e *readinessEval) gapSubjectWords(subject string) string {
	node, rest, found := strings.Cut(subject, "/")
	named, isNode := e.in.Nodes[node]
	if !isNode || named.Name == "" {
		return subject
	}
	if found {
		return rest + " on " + named.Name
	}
	return named.Name
}

// gapNodeID is the node a gap's subject is about, where it is about one. The
// subject is a node id, a node id and a service, a node id and a source name,
// or something that is not a node at all.
func (e *readinessEval) gapNodeID(subject string) string {
	node, _, _ := strings.Cut(subject, "/")
	if _, isNode := e.in.Nodes[node]; isNode {
		return node
	}
	return ""
}

// gapEvidence names each gap as evidence, with the node it is about.
//
// It also attaches any OTHER node of this group that the gap's own sentence
// names. The scope filter reads evidence node ids and never prose, by design --
// so the prose has to declare what it names, or a sentence written by the plan
// generator about one node could travel inside a finding about another.
func (e *readinessEval) gapEvidence(gaps []FailoverGap) []ReadinessEvidence {
	evidence := make([]ReadinessEvidence, 0, len(gaps))
	for _, gap := range gaps {
		piece := ReadinessEvidence{Kind: EvidenceGroup, Name: gap.Subject, Detail: gap.Problem}
		own := e.gapNodeID(gap.Subject)
		piece.NodeID = own
		if piece.Name == "" {
			piece.Name = gap.Code
		}
		evidence = append(evidence, piece)
		for id, node := range e.in.Nodes {
			if id == own {
				continue
			}
			if !strings.Contains(gap.Problem, id) && (node.Name == "" || !strings.Contains(gap.Problem, node.Name)) {
				continue
			}
			evidence = append(evidence, ReadinessEvidence{
				Kind: EvidenceGroup, NodeID: id, Name: node.Name,
				Detail: "this gap's own words name this node",
			})
		}
	}
	sort.SliceStable(evidence, func(i, j int) bool { return evidence[i].NodeID < evidence[j].NodeID })
	return evidence
}

// gapSentence is the gaps in one line, each as its own problem in the
// generator's own words. The generator writes one sentence per gap aimed at
// the person who can close it, and rewriting them here would be a second set
// of words for one fact.
func gapSentence(gaps []FailoverGap) string {
	parts := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		parts = append(parts, gap.Problem)
	}
	return strings.Join(parts, "; ")
}

// judgeFailoverDrill reads what this group's recorded switches came to.
//
// The order is the order a reader needs it in: whether the records can be read
// at all, whether there are any, whether the last one went wrong, and only then
// what the last one that stood actually proved. A group whose last switch left
// a server unsettled is told that before anything else on the page.
func (e *readinessEval) judgeFailoverDrill() {
	if e.in.FailoverDrillsUnreadable {
		e.add("failover-drill.unreadable", e.groupSubject(),
			fmt.Sprintf("this product holds switchover records for %s that it could not read, so what the last switch came to is not known here%s",
				e.groupSubject(), e.failoverDrillsReadAge(
					"this stands here until the next read whether or not a read would succeed now")),
			nil, []ReadinessEvidence{{Kind: EvidenceFailover, Name: e.groupSubject(),
				Detail: "the switchover records of this group did not read back"}})
		return
	}
	records := e.in.FailoverDrills
	newest, anyFinished := NewestFailoverDrill(records)
	stood, anyStood := NewestStandingFailoverDrill(records)

	if !anyFinished {
		// The age matters most here of all the rules on this page. Measured:
		// this said that nothing records a group ever having been switched
		// over eight seconds after a drill of that group had switched it over
		// and been confirmed, because the records behind it are read on the
		// slower round and this one carries the last read forward. Without
		// the age, the sentence reads as a fact about the group rather than
		// as the answer from a reading that may be up to an hour old.
		e.addStep("failover-drill.not-recorded", e.groupSubject(),
			fmt.Sprintf("nothing records %s ever having been switched over to its recovery side, so what would happen if it had to be is not known here%s",
				e.groupSubject(), e.failoverDrillsReadAge(
					"a switchover recorded since then is not on this page yet")),
			e.failoverDrillNextStep(), nil,
			[]ReadinessEvidence{{Kind: EvidenceNone, Name: e.groupSubject(),
				Detail: "no switchover of this group has been recorded"}})
		return
	}

	// A switch that left a server nothing settled is the single most important
	// line this engine can write. Everything else on this page is about
	// whether a recovery would work; this is a record of one that may have had
	// two servers writing one set of data, and no later drill covers for it.
	if len(newest.Unsettled) > 0 {
		e.add("failover-drill.unsettled", e.groupSubject(),
			fmt.Sprintf("the last %s of %s was carried out with %s never stopped from writing, so this product cannot say whether two servers wrote to this group's data at the same time",
				newest.Words(), e.groupSubject(), englishList(newest.Unsettled)),
			map[string]int64{"unsettled": int64(len(newest.Unsettled))},
			e.failoverEvidence(newest, "this switch left a server that could still have been writing"))
	}

	if !newest.Succeeded {
		e.add("failover-drill.failed", e.groupSubject(),
			fmt.Sprintf("the last %s of %s did not get to the end: it finished %s", newest.Words(),
				e.groupSubject(), orWord(newest.Status, "in a state nothing recorded")),
			map[string]int64{"ageDays": int64(newest.Age(e.in.Now).Hours() / 24)},
			e.failoverEvidence(newest, "this switch did not finish"))
		if !anyStood {
			// Every rule below reads the newest switch that stood, and there
			// is none.
			return
		}
	}

	// A switch that finished and proved nothing about the service is a switch
	// with no second endpoint: 행정안전부고시 제18조제4항 measures to the moment
	// the core function is confirmed normal, and without that moment there is
	// no recovery time and no evidence anything was recovered.
	if newest.Succeeded && !newest.ServiceProven {
		e.add("failover-drill.service-not-proven", e.groupSubject(),
			fmt.Sprintf("the last %s of %s finished without anything confirming the service answered afterwards, so it measured no recovery time and proved no recovery",
				newest.Words(), e.groupSubject()),
			nil, e.failoverEvidence(newest, "nothing confirmed the service after this switch"))
		if !anyStood {
			return
		}
	}

	days := int64(stood.Age(e.in.Now).Hours() / 24)
	if days > ReadinessFailoverDrillCurrentDays {
		e.add("failover-drill.stale", e.groupSubject(),
			fmt.Sprintf("the last %s of %s that stood as a proof was %d days ago, past the %d days this product counts as current, and both documents that ask for one ask every year",
				stood.Words(), e.groupSubject(), days, ReadinessFailoverDrillCurrentDays),
			map[string]int64{"ageDays": days, "limitDays": ReadinessFailoverDrillCurrentDays},
			e.failoverEvidence(stood, "the newest switch that stood as a proof"))
	}

	// Two people's word that a server is off is a settlement this product
	// accepts, and has to: at three in the morning with a dead controller it
	// is the only one left. A DRILL that only ever used it has rehearsed the
	// paperwork and not the fence, and the next real one will be the first
	// time anybody tries to cut the power.
	if stood.Attested > 0 && stood.Proven == 0 {
		e.add("failover-drill.only-attested", e.groupSubject(),
			fmt.Sprintf("in the last %s of %s every server that could have been writing was settled on two people's word and none was read back off, so cutting the power has not been rehearsed",
				stood.Words(), e.groupSubject()),
			map[string]int64{"attested": int64(stood.Attested), "proven": int64(stood.Proven)},
			e.failoverEvidence(stood, "every server in this switch was settled by attestation"))
	}

	// A drill is a switch and back. The way home cannot be proven by the way
	// out: the old side has to be rebuilt as a standby from the side that took
	// over, and only then can anything switch back to it.
	if stood.Kind != PlanFailback && (stood.WayBack == nil || !stood.WayBack.Succeeded) {
		e.add("failover-drill.no-way-back", e.groupSubject(),
			fmt.Sprintf("%s was switched over and nothing records it ever coming back, so whether the way home works is still unproven and whatever was written on the recovery side is still there",
				e.groupSubject()),
			nil, e.failoverEvidence(stood, "nothing came back from this switch"))
	}

	if stood.MeasuredLossSeconds == nil {
		e.add("failover-drill.loss-not-measured", e.groupSubject(),
			fmt.Sprintf("the last %s of %s read no position off the standby before promoting it, so it says nothing about how much data a real switch would lose",
				stood.Words(), e.groupSubject()),
			nil, e.failoverEvidence(stood, "no recovery point was measured in this switch"))
	}

	// And the measured recovery time against what the group promised. The
	// ceiling its own regulation sets is reported by the failover record
	// rather than here: this page is about whether a recovery would work, and
	// the record is the page an examiner reads.
	if seconds, measured := stood.RecoverySeconds(); measured && e.in.Group.RTOMinutes != nil {
		target := int64(*e.in.Group.RTOMinutes) * 60
		if target > 0 && int64(seconds) > target {
			e.add("failover-drill.slower-than-the-target", e.groupSubject(),
				fmt.Sprintf("switching %s over took %s from the declaration to the service being confirmed normal, past the %d minutes this group set as its recovery time",
					e.groupSubject(), readinessDuration(int64(seconds)), *e.in.Group.RTOMinutes),
				map[string]int64{"measuredSeconds": int64(seconds), "targetSeconds": target},
				e.failoverEvidence(stood, "the newest switch that stood as a proof"))
		}
	}
}

// failoverEvidence names one switch as evidence.
func (e *readinessEval) failoverEvidence(record FailoverDrillRecord, detail string) []ReadinessEvidence {
	return []ReadinessEvidence{{
		Kind: EvidenceFailover, Name: record.RunID,
		Detail: fmt.Sprintf("%s declared %s: %s", record.Words(),
			record.DeclaredAt.UTC().Format(time.RFC3339), detail),
	}}
}

// failoverDrillNextStep names what this group's own profile asks for, where it
// asks for anything. The wording is careful in the same way the restore
// drill's is: a product that cited a clause at a group the clause does not
// bind would be inventing an obligation.
func (e *readinessEval) failoverDrillNextStep() string {
	if requirement, asked := FailoverDrillObligation(e.in.Profile, e.in.Group.Tier); asked {
		return fmt.Sprintf("Declare a drill of this group, have a second person approve it, switch it over for real and bring it back. %s asks of this group: %s",
			requirement.Source.Article, requirement.Text)
	}
	rule, _ := ReadinessRuleFor("failover-drill.not-recorded")
	return rule.NextStep
}

// failoverDue is when this group's next real switch falls due, where its
// profile asks for one at all.
func (e *readinessEval) failoverDue() []ReadinessDue {
	requirement, asked := FailoverDrillObligation(e.in.Profile, e.in.Group.Tier)
	if !asked {
		return []ReadinessDue{}
	}
	due := ReadinessDue{
		Code: requirement.Code, Every: requirement.Every, Text: requirement.Text,
		Basis: e.basisFor([]ReadinessBasis{{
			Document: requirement.Source.Document, Article: requirement.Source.Article,
		}}),
	}
	if stood, found := NewestStandingFailoverDrill(e.in.FailoverDrills); found {
		last := stood.DeclaredAt
		next := last.AddDate(1, 0, 0)
		left := int(next.Sub(e.in.Now).Hours() / 24)
		due.LastAt, due.DueAt, due.DaysLeft = &last, &next, &left
		due.Overdue = e.in.Now.After(next)
		return []ReadinessDue{due}
	}
	// Nothing has ever stood, so there is no date to count a year from. The
	// obligation is open rather than overdue on some invented day: a product
	// that made one up would be telling an examiner a date nobody agreed to.
	due.Overdue = true
	return []ReadinessDue{due}
}

// failoverReadinessRules are the rules of both items, kept beside the code that
// fires them rather than in the middle of the main table.
var failoverReadinessRules = []ReadinessRule{
	// --- can a switchover run at all? -------------------------------------
	{
		Code: "failover-path.not-read", Item: ItemFailoverPath, Verdict: ReadinessUnknown,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "this server has not yet worked out whether a switchover of this group could run",
		NextStep: "Wait for the next pass. This server reads every group's switchover plan on its own slower round, and a group added since the last one is read on the next.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-path.unreadable", Item: ItemFailoverPath, Verdict: ReadinessUnknown,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "this group's switchover plan could not be built, so what stands in the way of one is not known",
		NextStep: "Open this group's failover plan and read what it says. A plan that cannot be built is a group this product cannot answer for.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-path.cannot-run", Item: ItemFailoverPath, Verdict: ReadinessMissesTarget,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "a switchover of this group cannot run: its own plan has something blocking in it",
		NextStep: "Open this group's failover plan and close what it lists as blocking. Until then the recovery time this group promised rests on a switchover that would refuse to start.",
		Basis: []ReadinessBasis{productRule(), financeRule("제23조제8항"),
			generalRule("제20조")},
	},
	{
		Code: "failover-path.gaps", Item: ItemFailoverPath, Verdict: ReadinessNeedsWork,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "a switchover of this group could run, with things its own plan says are still open",
		NextStep: "Open this group's failover plan and close what it lists. Each one is a step somebody would be doing by hand in the middle of a recovery.",
		Basis:    []ReadinessBasis{productRule()},
	},

	// --- has it ever actually been switched over? -------------------------
	{
		Code: "failover-drill.unreadable", Item: ItemFailoverTest, Verdict: ReadinessUnknown,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "this group's switchover records did not read back",
		NextStep: "Check this server's own logs for what failed to read. A record that cannot be read is neither a switch that worked nor one that did not.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-drill.not-recorded", Item: ItemFailoverTest, Verdict: ReadinessUnknown,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "nothing records this group ever having been switched over to its recovery side",
		NextStep: "Declare a drill of this group, have a second person approve it, switch it over for real and bring it back. " +
			"A recovery site nobody has ever served from is a recovery site nobody knows about.",
		Basis: []ReadinessBasis{productRule(), financeRule("제23조제10항"), generalRule("제20조제1항")},
	},
	{
		Code: "failover-drill.unsettled", Item: ItemFailoverTest, Verdict: ReadinessNotRecoverable,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "this group's last switch was carried out with a server never stopped from writing",
		NextStep: "Read that switch's own record and find out what that server was doing. Until somebody says, this product cannot rule out that two servers wrote to one set of data, " +
			"and nothing it can read afterwards would tell it apart from a clean switch.",
		Basis: []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-drill.failed", Item: ItemFailoverTest, Verdict: ReadinessMissesTarget,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "this group's last switch did not get to the end",
		NextStep: "Read the switch's own record, step by step, and fix what stopped it. This is the only check on this page where somebody actually tried to recover this group; " +
			"every other one reads what a tool said about its own files.",
		Basis: []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-drill.service-not-proven", Item: ItemFailoverTest, Verdict: ReadinessNeedsWork,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "this group's last switch finished without anything confirming the service answered afterwards",
		NextStep: "Record a service check for this group's members, reachable from outside every host, and switch over again. " +
			"행정안전부고시 제18조제4항 measures the recovery time to the moment the core function is confirmed normal, and without that moment there is no figure to report.",
		Basis: []ReadinessBasis{productRule(), generalRule("제18조제4항")},
	},
	{
		Code: "failover-drill.stale", Item: ItemFailoverTest, Verdict: ReadinessNeedsWork,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "this group's last switch that stood as a proof is more than a year old",
		NextStep: "Declare another drill of this group and switch it over. Both documents that ask for a real switch ask for one every year.",
		Basis:    []ReadinessBasis{productRule(), financeRule("제23조제10항"), generalRule("제20조제1항")},
	},
	{
		Code: "failover-drill.only-attested", Item: ItemFailoverTest, Verdict: ReadinessNeedsWork,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "every server in this group's last switch was settled on two people's word and none was read back off",
		NextStep: "Record a power controller for the hosts that would be stopped, and use it in the next drill. Two people's word is a settlement this product accepts and the only one left when a controller is dead; " +
			"a drill that only ever used it has rehearsed the paperwork and not the fence.",
		Basis: []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-drill.no-way-back", Item: ItemFailoverTest, Verdict: ReadinessNeedsWork,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "this group was switched over and nothing records it coming back",
		NextStep: "Rebuild the old side as a standby from the side that took over, then run this group's failback and let it finish. " +
			"Until it does, whatever was written at the recovery site is only there, and the way home is the half of a drill nobody has done.",
		Basis: []ReadinessBasis{productRule(), financeRule("제23조제10항")},
	},
	{
		Code: "failover-drill.loss-not-measured", Item: ItemFailoverTest, Verdict: ReadinessUnknown,
		Events:   []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary:  "this group's last switch read no position off the standby before promoting it",
		NextStep: "Nothing is wrong on the hosts. Read this beside the freshness check: a switch that did not read the standby's position says nothing about what a real one would lose.",
		Basis:    []ReadinessBasis{productRule()},
	},
	{
		Code: "failover-drill.slower-than-the-target", Item: ItemFailoverTest, Verdict: ReadinessMissesTarget,
		Events:  []RecoveryEvent{EventServerFailure, EventSiteDisaster},
		Summary: "switching this group over took longer than the recovery time it set, measured from the declaration to the service being confirmed normal",
		NextStep: "Read the switch's own record for where the time went -- the minutes spent waiting for a person are usually most of it -- or raise the target to one this group can meet. " +
			"The figure is measured as 행정안전부고시 제18조제4항 defines it.",
		Basis: []ReadinessBasis{productRule(), generalRule("제18조제4항"), financeRule("제23조제9항")},
	},
}

// ---------------------------------------------------------------------------
// What the server reads for it
// ---------------------------------------------------------------------------

// FailoverPathReading is one reading of whether a group's switchover could
// run: the gaps its own plan generator found, and when they were read.
//
// It is a reading with a time on it rather than a fact, because building a
// group's plan reads the hosts' actuator declarations, their controllers, the
// group's traffic settings and every service check in the fleet. That is too
// much to pay on every readiness round, so the server takes it on a slower one
// and the engine reads the last one taken. A reading nobody has taken is
// unknown, never a pass.
type FailoverPathReading struct {
	TakenAt time.Time     `json:"takenAt"`
	Gaps    []FailoverGap `json:"gaps"`
	// Runnable is the plan's own answer, carried so a reader of this reading
	// does not have to work it out from the gaps a second time.
	Runnable bool `json:"runnable"`
	// Unreadable says why the plan could not be built at all, where it could
	// not. A reading that failed is not a group with no gaps.
	Unreadable string `json:"unreadable,omitempty"`
}

// split is the reading's gaps as blocking and warning, in the plan's order.
func (r FailoverPathReading) split() (blocking, warnings, standing []FailoverGap) {
	for _, gap := range r.Gaps {
		switch {
		case gap.Severity == GapBlocking:
			blocking = append(blocking, gap)
		case gap.Standing:
			// On every plan of its kind for ever, and not something anybody can
			// close. It belongs on the plan page, where it is, and not in a
			// verdict: counted here, every group in the fleet would read
			// needs-work for good and be told to go and close two things that
			// cannot be closed.
			standing = append(standing, gap)
		default:
			warnings = append(warnings, gap)
		}
	}
	return blocking, warnings, standing
}

// ReadFailoverPath is one group's reading, taken from its plan.
func ReadFailoverPath(plan FailoverPlan, now time.Time) FailoverPathReading {
	gaps := make([]FailoverGap, len(plan.Gaps))
	copy(gaps, plan.Gaps)
	sort.SliceStable(gaps, func(i, j int) bool {
		if gaps[i].Severity != gaps[j].Severity {
			return gaps[i].Severity == GapBlocking
		}
		return gaps[i].Code < gaps[j].Code
	})
	return FailoverPathReading{TakenAt: now, Gaps: gaps, Runnable: plan.Runnable}
}

// FailoverDrillFrom is one failover record as readiness reads it.
//
// The record is the source rather than the run, because the record is already
// the one place that works out where the clock started and stopped, how each
// server that could have been writing was settled, and what the standby was
// behind by. Two answers to any of those would be two answers an examiner
// could put side by side.
func FailoverDrillFrom(record FailoverRecord) FailoverDrillRecord {
	drill := FailoverDrillRecord{
		RunID: record.RunID, GroupID: record.GroupID, Drill: record.Drill, Kind: record.Kind,
		Status: record.Status, Finished: RunFinished(record.Status),
		Succeeded:  record.Status == RunSucceeded,
		DeclaredBy: record.DeclaredBy, ApprovedBy: record.ApprovedBy,
		// The service proof is the second end of the measurement, so a record
		// that has one has had the service confirmed and a record that has not
		// has not. Nothing else sets it, and nothing else may.
		ServiceProven:       record.Timing.ProvenAt != nil,
		Proven:              record.Proven,
		Attested:            record.Attested,
		Unsettled:           append([]string{}, record.Unsettled...),
		MeasuredLossSeconds: record.MeasuredLoss,
		ProvenAt:            record.Timing.ProvenAt,
	}
	if record.Timing.DeclaredAt != nil {
		drill.DeclaredAt = *record.Timing.DeclaredAt
	}
	return drill
}

// LinkFailoverWayBack fills in each switch's way home: the failback or planned
// switch that took the group back after it.
//
// A switch's way home is the next run of the group that went the other way and
// finished. Nothing stores a link between the two, and nothing should: the way
// home is run days or weeks later, after a DBA has rebuilt the old side as a
// standby by hand, and a link written at the time would have to be written by
// whoever remembered to.
func LinkFailoverWayBack(records []FailoverDrillRecord) []FailoverDrillRecord {
	ordered := append([]FailoverDrillRecord{}, records...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].DeclaredAt.Before(ordered[j].DeclaredAt) })
	for index := range ordered {
		if ordered[index].Kind == PlanFailback {
			continue
		}
		for _, later := range ordered[index+1:] {
			if later.Kind != PlanFailback || !later.Finished {
				continue
			}
			finished := later.ProvenAt
			ordered[index].WayBack = &FailoverWayBack{
				RunID: later.RunID, Kind: later.Kind, Succeeded: later.Stands(), FinishedAt: finished,
			}
			break
		}
	}
	return ordered
}

// failoverReadingAge is how old the plan reading these findings came from is,
// as a figure in whole minutes and as the clause that goes on the end of each
// one. Both are empty where the reading carries no time, which is a reading
// written by an older build.
func (e *readinessEval) failoverReadingAge() (*int64, string) {
	if e.in.FailoverPath == nil || e.in.FailoverPath.TakenAt.IsZero() {
		return nil, ""
	}
	taken := e.in.FailoverPath.TakenAt
	if taken.After(e.in.Now) {
		return nil, ". This was read from a switchover plan dated later than now by this server's own clock, so one " +
			"of the two is wrong"
	}
	minutes := int64(e.in.Now.Sub(taken).Minutes())
	return &minutes, fmt.Sprintf(". This was read from a switchover plan worked out %s, and a plan is not worked out "+
		"on every round: anything closed since then stands here until the next one", agoWordsReadiness(minutes))
}

// agoWordsReadiness says how long ago in the words this page uses elsewhere.
// failoverDrillsReadAge says when the switchover records were last read, for
// the one finding whose meaning depends on it. "Could not be read" is carried
// forward between reads, so without this a reader cannot tell a fault that is
// happening now from one somebody fixed an hour ago, and has no way to know
// that looking again costs nothing until the next read comes round.
func (e *readinessEval) failoverDrillsReadAge(consequence string) string {
	taken := e.in.FailoverDrillsReadAt
	if taken.IsZero() {
		return ""
	}
	if taken.After(e.in.Now) {
		return ". This read is dated later than now by this server's own clock, so one of the two is wrong"
	}
	minutes := int64(e.in.Now.Sub(taken).Minutes())
	return fmt.Sprintf(". The records were last read %s, and they are not read on every round, so %s",
		agoWordsReadiness(minutes), consequence)
}

func agoWordsReadiness(minutes int64) string {
	switch {
	case minutes <= 0:
		return "just now"
	case minutes == 1:
		return "a minute ago"
	case minutes < 60:
		return fmt.Sprintf("%d minutes ago", minutes)
	case minutes < 120:
		return "over an hour ago"
	default:
		return fmt.Sprintf("%d hours ago", minutes/60)
	}
}
