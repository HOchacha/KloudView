package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// The record of one failover.
//
// This is the page an examiner reads a year later and the page a bank's own
// audit reads the next morning. What it has to answer is fixed by the
// regulations the product cites elsewhere, and one clause decides the whole
// shape of it:
//
//	행정기관 및 공공기관 정보시스템 안정성 고시 제18조제4항
//	재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 재해복구시스템을
//	가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다.
//
// The recovery time is measured from the moment the disaster was DECLARED to
// the moment the core function was CONFIRMED NORMAL. Not from when the service
// went down, and not to when the database was promoted. That is why a
// declaration is a record with a timestamp of its own and why the last step of
// every generated plan asks the service, from outside every host, whether it
// answers: those two steps are the two ends of the measurement the regulation
// defines, and without both of them there is no figure to report.
//
// That 고시 binds 중앙행정기관등 -- government bodies, their affiliates, local
// authorities and public institutions (제2조제1호). A commercial bank is not one
// of them, so for a group following the finance profile the clause is QUOTED
// AS A DEFINITION AND NOT AS THE RULE THAT BINDS IT, and the record says so.
// It is quoted anyway, for both, because it is the only clause in either
// document that fixes where the measurement starts and stops, and a figure
// measured between two unstated points is not a figure.
//
// What binds a financial institution is 전자금융감독규정 제23조제9항, which fixes
// a ceiling without defining the endpoints: 핵심업무의 복구목표시간은 3시간 이내,
// and 24시간 for an insurer under 「보험업법」. That ceiling reaches the record
// through the group's own criteria profile, as Ceiling, and it is reported
// separately from the operator's own objective -- because an operator who wrote
// down five hours for a core business function has written down a number the
// regulation does not allow, and a record that said "within RTO" against it
// would be the product helping somebody fail an examination.
//
// 제23조제10항 and 제24조제1항 are the yearly obligations a drill is recorded
// against, cited from the profile rather than repeated here.

// FailoverRecordArticle is the clause that defines how the time is measured,
// quoted where the record reports it. A figure with no clause beside it is a
// number somebody has to go and look up.
const FailoverRecordArticle = "행정안전부고시 제18조제4항"

// FailoverRecordArticleText is the clause itself.
const FailoverRecordArticleText = "재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 재해복구시스템을 " +
	"가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다."

// FailoverRecordArticleEnglish is the same clause in English, because the
// record is read by people who do not read Korean and the measurement must mean
// the same thing to both.
const FailoverRecordArticleEnglish = "The recovery time objective of a recovery system runs from the moment the " +
	"disaster is declared to the moment the core function is confirmed normal after the recovery system has been " +
	"started."

// FailoverCeiling is the limit the group's own regulation puts on the recovery
// time, which is not the same thing as the objective its operator wrote down.
// The operator's figure is a promise; this is a rule, and where they disagree
// the record reports both and says which is which.
type FailoverCeiling struct {
	Minutes  int    `json:"minutes"`
	Text     string `json:"text"`
	Document string `json:"document"`
	Article  string `json:"article"`
	// Met is whether the measured time came inside the ceiling, absent where
	// there is no measured time to hold against it.
	Met *bool `json:"met"`
	// ObjectiveAllowed is whether the objective the operator wrote down is
	// itself inside the ceiling. False is a finding about the group's own
	// paperwork, not about this failover, and it is reported either way.
	ObjectiveAllowed *bool  `json:"objectiveAllowed"`
	Words            string `json:"words"`
}

// FenceAccount is how one server that could have been writing was settled.
type FenceAccount struct {
	NodeID string `json:"nodeId"`
	Name   string `json:"name"`
	// How is SettledProven, SettledAttested, SettledHeld, or empty where
	// nothing settled it. The three are kept apart here exactly as they are
	// kept apart everywhere else: a reader of this record must never have to
	// guess whether a server was measured off or vouched for.
	How string `json:"how"`
	// Words is the sentence a person reads, and Evidence what the step
	// recorded.
	Words    string `json:"words"`
	Evidence string `json:"evidence,omitempty"`
	// At is when it was settled.
	At *time.Time `json:"at,omitempty"`
	// Step is the name of the step that settled it, empty where nothing did.
	Step string `json:"step,omitempty"`
}

// FailoverTiming is the measured time, against what was committed.
type FailoverTiming struct {
	// DeclaredAt is when the clock started, which the clause above makes the
	// declaration and nothing else.
	DeclaredAt *time.Time `json:"declaredAt,omitempty"`
	// ApprovedAt and StartedAt are on the record because an examiner asks how
	// long the second person took, and because the gap between the approval
	// and the start is the gap the evidence recheck exists for.
	ApprovedAt *time.Time `json:"approvedAt,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	// FirstFenceAt is when the first server was settled, PromotedAt when the
	// recovery side first accepted writes, and ProvenAt when the service was
	// confirmed to answer from outside every host.
	FirstFenceAt *time.Time `json:"firstFenceAt,omitempty"`
	PromotedAt   *time.Time `json:"promotedAt,omitempty"`
	ProvenAt     *time.Time `json:"provenAt,omitempty"`
	// Seconds is the measured recovery time: declaration to confirmed normal.
	// Nil where either end is missing, and a record with no figure says which
	// end it has not got rather than reporting a number from one.
	Seconds *int `json:"seconds,omitempty"`
	// RTOMinutes is what this group committed to, and WithinRTO whether the
	// measurement is inside it. Both nil where the group committed to nothing.
	RTOMinutes *int  `json:"rtoMinutes,omitempty"`
	WithinRTO  *bool `json:"withinRto,omitempty"`
	// CannotPlace names the moments above that this record cannot place
	// because the step that would have set one ended unknown. A nil moment
	// then means two different things -- it never happened, or nobody can say
	// -- and the difference is the whole of what the reader needs. It matters
	// most on the promote: a promote that was dispatched and may have taken
	// effect is the second-writer case, and a reader who takes "(never)" at
	// its word stops looking at the one host they must go and read.
	CannotPlace []string `json:"cannotPlace,omitempty"`
	// ProofNotAsked is a run whose procedure holds no step that asks the
	// service. ProvenAt is then absent because nobody asked, which is neither a
	// service that did not answer nor an answer that was lost.
	ProofNotAsked bool `json:"proofNotAsked,omitempty"`
	// Words is the sentence, with the clause it is measured by.
	Words string `json:"words"`
}

// FailoverRecord is the whole account of one failover.
type FailoverRecord struct {
	RunID     string `json:"runId"`
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	// Drill and DrillWords mark a practice. Every screen, message and export
	// reads DrillWords, so a drill cannot be mistaken for the real thing in a
	// record somebody opens a year later.
	Drill      bool   `json:"drill"`
	DrillWords string `json:"drillWords"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`

	// DeclarationID, DeclaredBy, ApprovedBy and their words are who decided
	// this. A recovery with one name on it is a recovery that went round the
	// rule, and the record says so rather than leaving the second name blank.
	DeclarationID string `json:"declarationId,omitempty"`
	DeclaredBy    string `json:"declaredBy,omitempty"`
	Observed      string `json:"observed,omitempty"`
	Why           string `json:"why,omitempty"`
	ApprovedBy    string `json:"approvedBy,omitempty"`
	ApprovalWhy   string `json:"approvalWhy,omitempty"`
	// StartedBy is who started the run the two of them authorised.
	StartedBy string `json:"startedBy,omitempty"`
	// TwoPeople is whether two different accounts decided this, which is the
	// single question an examiner asks first.
	TwoPeople bool `json:"twoPeople"`

	Timing FailoverTiming `json:"timing"`

	// Fences is every server that could have been writing, and how each was
	// settled. Proven and Attested are the counts, kept apart.
	Fences   []FenceAccount `json:"fences"`
	Proven   int            `json:"proven"`
	Attested int            `json:"attested"`
	// Unsettled is every server in FenceRequired that nothing settled. It
	// should be empty on a finished failover, and a record that shows one is
	// the most important thing on the page.
	Unsettled []string `json:"unsettled"`

	// Loss is what the declaration said would be lost, and Measured what the
	// position check read just before the promote. The second is the figure
	// that is reported against the recovery point objective, because it is the
	// one taken at the moment it mattered.
	Loss              ExpectedLoss `json:"loss"`
	MeasuredLoss      *int         `json:"measuredLossSeconds,omitempty"`
	MeasuredLossWords string       `json:"measuredLossWords"`
	RPOMinutes        *int         `json:"rpoMinutes,omitempty"`
	WithinRPO         *bool        `json:"withinRpo,omitempty"`

	// Steps is every step with its outcome and evidence, in order.
	Steps []FailoverRecordStep `json:"steps"`
	// Unknowns is everything this record cannot say, gathered in one list. It
	// is never empty: a recovery with nothing unknown has not been looked at
	// closely enough, and the one thing a record must not do is read as
	// complete when it is not.
	Unknowns []string `json:"unknowns"`
	// Obligations are the yearly obligations this run counts towards, cited
	// from the group's own criteria profile.
	Obligations []FailoverObligation `json:"obligations"`

	// Article, ArticleText and ArticleEnglish are the clause the recovery time
	// is measured by, carried on the record so an export needs nothing else.
	Article        string `json:"article"`
	ArticleText    string `json:"articleText"`
	ArticleEnglish string `json:"articleEnglish"`
	// ArticleNote says whether that clause governs this group or is quoted at
	// it as a definition. A record that cited a public-sector 고시 at a bank
	// without saying so is a record an examiner is right to question.
	ArticleNote string `json:"articleNote"`
	// Ceiling is the group's own regulation's limit on the recovery time,
	// absent where the profile names none.
	Ceiling *FailoverCeiling `json:"ceiling"`
	// PointCeiling is the same for how much data may be lost.
	PointCeiling *FailoverCeiling `json:"pointCeiling"`

	// Target is what the times and the loss above are held against, and
	// whether that is the group's target as it stood then or as it reads now.
	Target TargetAccount `json:"target"`
	// Parts is which parts of a recovery this run carried out, and NotRehearsed
	// what no run recorded here can show.
	Parts        []RehearsedPart `json:"parts"`
	NotRehearsed []string        `json:"notRehearsed"`
	// NextDue is when the next switch of this group falls due, counted up to
	// and including this one. Whoever holds the group's other runs fills it in.
	NextDue *ReadinessDue `json:"-"`
	// FinishedAt is when the run ended, absent on one that has not.
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	GeneratedAt time.Time  `json:"generatedAt"`
}

// FailoverRecordStep is one step as the record reports it.
type FailoverRecordStep struct {
	Index      int        `json:"index"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Operation  string     `json:"operation,omitempty"`
	TargetID   string     `json:"targetId,omitempty"`
	Status     string     `json:"status"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// Seconds is how long this step took, which is the figure somebody reads
	// when they want to know where the recovery time went.
	Seconds  *int   `json:"seconds,omitempty"`
	Evidence string `json:"evidence,omitempty"`
	Error    string `json:"error,omitempty"`
	Decision string `json:"decision,omitempty"`
	// Attempts is how many times this step was sent and Reruns how many of
	// those a person asked for after looking at the host.
	//
	// A step that failed, handed the run to a person, and succeeded when they
	// sent it again reads [succeeded] with one duration, and without these two
	// the record said nothing at all about the one moment somebody took
	// responsibility. That is the event an examiner asks about first, and it
	// was the only thing this account dropped.
	Attempts int `json:"attempts,omitempty"`
	Reruns   int `json:"reruns,omitempty"`
	// Observation is what the person who answered this step wrote, in their
	// own words, and ObservedBy who wrote it.
	//
	// Their words and not this product's summary of them. A choice of three
	// buttons cannot say why somebody made it, and the sentence this record
	// wrote in its place was measured to contradict the engine in the same
	// run: an operator wrote that a host's agent was gone so the hold could
	// never settle and the run should go on to the power fence, and the
	// record said they had found that the step took effect. An examiner
	// reading a switchover asks why a step was overridden, and the answer was
	// kept only on the timeline, behind another route.
	Observation string `json:"observation,omitempty"`
	ObservedBy  string `json:"observedBy,omitempty"`
	// AnsweredAt is when a person answered the handover on this step, and
	// WaitedSeconds how long the step sat waiting for them.
	//
	// Beside the step's own duration rather than inside it. Answering used to
	// overwrite the step's finish, so a step that gave up after 124 seconds
	// read as however long it took somebody to come to the screen -- in the
	// one account whose purpose is to say where the recovery time went, and
	// for exactly the figure an examiner asks about first.
	AnsweredAt    *time.Time `json:"answeredAt,omitempty"`
	WaitedSeconds *int       `json:"waitedSeconds,omitempty"`
	// Person is true where a person had to answer this step, because the
	// minutes a recovery spends waiting for a person are the minutes an
	// examiner asks about.
	Person bool `json:"person"`
	// Unanswered is true where this step was sent and nothing ever said what
	// it did, whatever status it was left in.
	Unanswered bool `json:"unanswered"`
}

// FailoverObligation is one yearly obligation this run counts towards.
type FailoverObligation struct {
	Code     string `json:"code"`
	Text     string `json:"text"`
	Document string `json:"document"`
	Article  string `json:"article"`
	// Counts is whether this run counts towards it. A drill counts towards a
	// drill obligation; a real failover is not a drill and says so, because a
	// company that reported its disaster as its yearly exercise would be
	// reporting something it did not choose to do.
	Counts bool `json:"counts"`
	// ReasonCode is one of the Obligation constants, and Reason its sentence.
	ReasonCode string `json:"reasonCode"`
	Reason     string `json:"reason"`
}

// Why a run does or does not count towards a yearly obligation. Which it is
// is this product's own reading and is said as one wherever it is shown.
const (
	ObligationCounts       = "counts"
	ObligationMayInclude   = "may-include"
	ObligationNotADrill    = "not-a-drill"
	ObligationNotFinished  = "not-finished"
	ObligationNotProven    = "not-proven"
	ObligationWayHome      = "way-home"
	ObligationAnotherDrill = "another-drill"
)

// RecordInput is everything the record is read from.
type RecordInput struct {
	Run         RunbookRun
	Declaration *DisasterDeclaration
	Group       ProtectionGroup
	Kind        string
	// NodeNames is what an operator calls each node.
	NodeNames map[string]string
	// Profile is the group's criteria profile, for the obligations it cites.
	Profile      CriteriaProfile
	ProfileKnown bool
	Now          time.Time
}

// BuildFailoverRecord is the whole account.
//
// The group is read as it stood when the run was created, where the run kept
// that: a target edited since is not the target this run was held to.
func BuildFailoverRecord(input RecordInput) FailoverRecord {
	run := input.Run
	var account TargetAccount
	account, input.Group = AccountForTarget(input.Group, run.Target, input.Now)
	if account.Frozen {
		input.Profile, input.ProfileKnown = Profile(input.Group.ProfileID, input.Group.ProfileVersion)
	}
	record := FailoverRecord{
		RunID: run.ID, GroupID: run.GroupID, GroupName: input.Group.Name,
		Drill: run.Drill, DrillWords: DrillWords(run.Drill), Kind: input.Kind, Status: run.Status,
		DeclarationID: run.DeclarationID, Fences: []FenceAccount{}, Unsettled: []string{},
		Steps: []FailoverRecordStep{}, Unknowns: []string{}, Obligations: []FailoverObligation{},
		RPOMinutes: input.Group.RPOMinutes,
		Article:    FailoverRecordArticle, ArticleText: FailoverRecordArticleText,
		ArticleEnglish: FailoverRecordArticleEnglish, GeneratedAt: input.Now,
		Target: account, NotRehearsed: append([]string{}, NotRehearsedByAnyDrill...), FinishedAt: run.FinishedAt,
		StartedBy: run.RequestedBy,
	}
	if record.GroupName == "" {
		record.GroupName = run.GroupID
	}
	if declaration := input.Declaration; declaration != nil {
		record.DeclaredBy, record.Observed, record.Why = declaration.DeclaredBy, declaration.Observed, declaration.Why
		record.ApprovedBy, record.ApprovalWhy = declaration.ApprovedBy, declaration.ApprovalWhy
		record.Loss = declaration.Loss
		record.TwoPeople = declaration.DeclaredBy != "" && declaration.ApprovedBy != "" &&
			declaration.DeclaredBy != declaration.ApprovedBy
		record.Timing.DeclaredAt = timeOrNil(declaration.DeclaredAt)
		record.Timing.ApprovedAt = declaration.ApprovedAt
	}
	record.Timing.StartedAt = timeOrNil(run.CreatedAt)
	record.Timing.RTOMinutes = input.Group.RTOMinutes
	record.ArticleNote = recordArticleNote(input)

	record.Steps = recordSteps(run)
	record.Fences, record.Proven, record.Attested, record.Unsettled = recordFences(run, input.NodeNames)
	record.Timing = recordTiming(record.Timing, run)
	record.MeasuredLoss, record.MeasuredLossWords = recordMeasuredLoss(run)
	if record.MeasuredLoss != nil && record.RPOMinutes != nil {
		within := *record.MeasuredLoss <= *record.RPOMinutes*60
		record.WithinRPO = &within
	}
	if tier, ok := input.Profile.Tier(input.Group.Tier); ok && input.ProfileKnown {
		record.Ceiling = recordCeiling(input.Profile, tier.RTO, record.Timing.Seconds, input.Group.RTOMinutes, "recovery time")
		record.PointCeiling = recordCeiling(input.Profile, tier.RPO, record.MeasuredLoss, input.Group.RPOMinutes, "data loss")
	}
	record.Parts = rehearsedParts(record, run)
	record.Obligations = recordObligations(input, FailoverDrillFrom(record).Stands())
	record.Unknowns = recordUnknowns(record, run)
	return record
}

// ReportedOff is how many servers rest on their controller's report that the
// power is off, as against a hold their own host proved.
func (r FailoverRecord) ReportedOff() int {
	count := 0
	for _, fence := range r.Fences {
		if fence.How == SettledProven {
			count++
		}
	}
	return count
}

// recordSteps is every step with its outcome, in order.
func recordSteps(run RunbookRun) []FailoverRecordStep {
	steps := make([]FailoverRecordStep, 0, len(run.Steps))
	for _, step := range run.Steps {
		account := FailoverRecordStep{
			Index: step.Index, Name: step.Name, Kind: step.Kind, Operation: step.Operation,
			Status: step.Status, StartedAt: step.StartedAt, FinishedAt: step.FinishedAt,
			Evidence: step.Evidence, Error: step.Error, Decision: step.Decision,
			Attempts: step.Attempts, Reruns: step.Reruns,
			Observation: step.Observation, ObservedBy: step.ObservedBy,
			// A person answered this step, or the step is one that cannot go
			// on without one. Decision is not the test: the engine writes its
			// own outcome there for every step that succeeds or fails, so
			// reading it as a person's mark made almost every step in every
			// record a step a person had to answer, and the figure this flag
			// exists to give -- the minutes a recovery spent waiting for
			// somebody -- would have been the whole recovery.
			Person: step.Kind == RunStepApproval || step.ObservedBy != "" ||
				step.Status == RunStepUnknown || step.Reruns > 0,
			Unanswered: stepUnanswered(step),
		}
		if step.Index < len(run.Procedure) {
			account.TargetID = run.Procedure[step.Index].TargetID
		}
		if step.StartedAt != nil && step.FinishedAt != nil {
			seconds := int(step.FinishedAt.Sub(*step.StartedAt).Round(time.Second).Seconds())
			account.Seconds = &seconds
		}
		account.AnsweredAt = step.AnsweredAt
		if step.AnsweredAt != nil && step.FinishedAt != nil && !step.AnsweredAt.Before(*step.FinishedAt) {
			waited := int(step.AnsweredAt.Sub(*step.FinishedAt).Round(time.Second).Seconds())
			account.WaitedSeconds = &waited
		}
		steps = append(steps, account)
	}
	return steps
}

// recordFences is how every server that could have been writing was settled,
// and which of them nothing settled.
func recordFences(run RunbookRun, names map[string]string) ([]FenceAccount, int, int, []string) {
	settled := map[string]FenceSettlement{}
	for _, settlement := range SettledFences(run) {
		// The first settlement of a node is the one that stands: a server held
		// down and then powered off was already settled by the hold, and the
		// record says what actually stopped it writing.
		if _, already := settled[settlement.NodeID]; !already {
			settled[settlement.NodeID] = settlement
		}
	}
	accounts := []FenceAccount{}
	proven, attested := 0, 0
	unsettled := []string{}
	required := append([]string{}, run.FenceRequired...)
	sort.Strings(required)
	for _, node := range required {
		name := node
		if known, ok := names[node]; ok && known != "" {
			name = known
		}
		settlement, found := settled[node]
		if !found {
			unsettled = append(unsettled, node)
			accounts = append(accounts, FenceAccount{NodeID: node, Name: name,
				Words: fmt.Sprintf("nothing in this run settled %s. It could have been writing this group's data "+
					"for the whole of it, and this is the first thing to read on this page", name)})
			continue
		}
		account := FenceAccount{NodeID: node, Name: name, How: settlement.How, Step: settlement.Step}
		for _, step := range run.Steps {
			if step.Name == settlement.Step {
				account.Evidence, account.At = step.Evidence, step.FinishedAt
				break
			}
		}
		switch settlement.How {
		case SettledProven:
			proven++
			account.Words = fmt.Sprintf("%s's management controller was asked to cut its power and then "+
				"reported it off twice. That is the controller's report: %s", name, NothingReadTheServer)
		case SettledAttested:
			attested++
			account.Words = fmt.Sprintf("two people each put their name to %s being off or cut off. This is "+
				"attested and never proven: nothing measured it, and if they were looking at the wrong rack "+
				"nothing here would know", name)
		case SettledHeld:
			proven++
			account.Words = fmt.Sprintf("%s's services were held down by its own actuator, and the hold was "+
				"proven on the host: the unit is inactive, the hold is in place, no process is left and the "+
				"ports are closed", name)
		default:
			account.Words = fmt.Sprintf("%s was settled as %s", name, settlement.How)
		}
		accounts = append(accounts, account)
	}
	return accounts, proven, attested, unsettled
}

// recordTiming measures the recovery, by the clause at the top of this file.
// The moments a record can fail to place, as they are named in CannotPlace.
const (
	TimingFirstFence = "firstFence"
	TimingPromoted   = "promoted"
	TimingProven     = "proven"
)

// Unplaceable reports whether this record cannot place one of its moments.
func (t FailoverTiming) Unplaceable(moment string) bool {
	for _, named := range t.CannotPlace {
		if named == moment {
			return true
		}
	}
	return false
}

func recordTiming(timing FailoverTiming, run RunbookRun) FailoverTiming {
	for _, step := range run.Steps {
		if step.Status != RunStepSucceeded || step.FinishedAt == nil {
			continue
		}
		declared := RunbookStep{}
		if step.Index < len(run.Procedure) {
			declared = run.Procedure[step.Index]
		}
		switch {
		case FenceProvingStep(declared) && timing.FirstFenceAt == nil:
			timing.FirstFenceAt = step.FinishedAt
		case step.Operation == "postgres.promote" && timing.PromotedAt == nil:
			timing.PromotedAt = step.FinishedAt
		case step.Operation == ServerStepServiceProve:
			// The last one, not the first: the clause says the moment the core
			// function was confirmed normal, and if it was asked twice the
			// confirmation is the one that stands.
			timing.ProvenAt = step.FinishedAt
		}
	}
	// Now the moments nothing could place. A step that was dispatched and
	// never answered leaves no finished time, exactly like a step that never
	// ran -- and the record used to print the same three words for both. This
	// pass runs second and only over moments still unset, so a step that
	// failed and was sent again successfully is placed by the success.
	for _, step := range run.Steps {
		if !stepUnanswered(step) {
			continue
		}
		declared := RunbookStep{}
		if step.Index < len(run.Procedure) {
			declared = run.Procedure[step.Index]
		}
		switch {
		case FenceProvingStep(declared) && timing.FirstFenceAt == nil:
			timing.CannotPlace = appendOnce(timing.CannotPlace, TimingFirstFence)
		case step.Operation == "postgres.promote" && timing.PromotedAt == nil:
			timing.CannotPlace = appendOnce(timing.CannotPlace, TimingPromoted)
		case step.Operation == ServerStepServiceProve && timing.ProvenAt == nil:
			timing.CannotPlace = appendOnce(timing.CannotPlace, TimingProven)
		}
	}
	timing.ProofNotAsked = !slices.ContainsFunc(run.Procedure, func(step RunbookStep) bool {
		return step.Operation == ServerStepServiceProve
	})
	switch {
	case timing.DeclaredAt == nil:
		timing.Words = "there is no declaration behind this run, so the recovery time cannot be measured: the " +
			"clause measures it from the moment a disaster was declared, and nothing here declared one"
	case timing.ProvenAt == nil && timing.Unplaceable(TimingProven):
		// Not "never confirmed": the step that would have confirmed it was
		// sent and never answered, so whether the service was proven is one of
		// the things this record cannot say. Claiming it was not confirmed is
		// the same mistake as printing (never) against an unknown promote, in
		// the sentence instead of the field.
		timing.Words = "the step that would have confirmed the service from outside its hosts was sent and " +
			"never answered, so the recovery time cannot be measured: the clause ends the measurement at the " +
			"moment the core function is confirmed normal, and whether that moment happened cannot be " +
			"established from this side. Read the host"
	case timing.ProofNotAsked:
		timing.Words = "this run had no step that asks the service whether it answers, because no service check was " +
			"written for the side the group came up on. So the recovery time has no end to measure to: the clause " +
			"ends the measurement at the moment the core function is confirmed normal, and nobody asked. Write a " +
			"service check for that side before the next run"
	case timing.ProvenAt == nil:
		timing.Words = "the service was never confirmed to answer from outside its hosts, so the recovery time " +
			"has no end to measure to. The clause ends the measurement at the moment the core function is " +
			"confirmed normal, and that moment has not happened"
	default:
		seconds := int(timing.ProvenAt.Sub(*timing.DeclaredAt).Round(time.Second).Seconds())
		timing.Seconds = &seconds
		timing.Words = fmt.Sprintf("%s from the declaration to the service being confirmed to answer (%s)",
			durationWords(seconds), FailoverRecordArticle)
		if timing.RTOMinutes != nil {
			within := seconds <= *timing.RTOMinutes*60
			timing.WithinRTO = &within
			if within {
				timing.Words += fmt.Sprintf(", inside this group's objective of %d minutes", *timing.RTOMinutes)
			} else {
				timing.Words += fmt.Sprintf(", OUTSIDE this group's objective of %d minutes", *timing.RTOMinutes)
			}
		}
	}
	return timing
}

// recordMeasuredLoss is what the position check read just before the promote,
// which is the figure reported against the recovery point objective because it
// is the one taken at the moment it mattered.
func recordMeasuredLoss(run RunbookRun) (*int, string) {
	for _, step := range run.Steps {
		if step.Operation != ServerStepStandbyPosition {
			continue
		}
		if step.BehindSeconds != nil {
			return step.BehindSeconds, fmt.Sprintf("the copy was %s behind at the moment it was promoted",
				durationWords(*step.BehindSeconds))
		}
		if step.Status != RunStepSucceeded {
			return nil, fmt.Sprintf("the position check did not settle (%s), so how far behind the copy was at "+
				"the moment of the promote was never read. %s", step.Status, step.Error)
		}
		return nil, "the position check ran and placed no figure: " + step.Evidence
	}
	return nil, "this run has no position check, so nothing read how far behind the copy was before it was promoted"
}

// recordCeiling is the limit the group's own regulation puts on one measured
// figure, the recovery time or the data lost, read from the profile's tier rather than from anything the operator
// typed. Absent where the profile names no figure, which is most of them:
// 전자금융감독규정 names one only for a core business function and for an
// insurer, and the general 고시 names one per tier.
func recordCeiling(profile CriteriaProfile, limit CriteriaTarget, measured, objective *int, figure string) *FailoverCeiling {
	if limit.MaxMinutes == nil {
		return nil
	}
	ceiling := &FailoverCeiling{
		Minutes: *limit.MaxMinutes, Text: limit.Text,
		Document: limit.Source.Document, Article: limit.Source.Article,
	}
	if ceiling.Document == "" {
		ceiling.Document = profile.Document
	}
	if measured != nil {
		met := *measured <= ceiling.Minutes*60
		ceiling.Met = &met
	}
	if objective != nil {
		allowed := *objective <= ceiling.Minutes
		ceiling.ObjectiveAllowed = &allowed
	}
	switch {
	case ceiling.Met == nil:
		ceiling.Words = fmt.Sprintf("%s %s allows %s. There is no measured %s to hold against it",
			ceiling.Document, ceiling.Article, ceiling.Text, figure)
	case *ceiling.Met:
		ceiling.Words = fmt.Sprintf("inside the %s that %s %s allows",
			ceiling.Text, ceiling.Document, ceiling.Article)
	default:
		ceiling.Words = fmt.Sprintf("OUTSIDE the %s that %s %s allows",
			ceiling.Text, ceiling.Document, ceiling.Article)
	}
	if ceiling.ObjectiveAllowed != nil && !*ceiling.ObjectiveAllowed {
		// The group's own paperwork is wrong, and this is the page somebody
		// reads it on. Saying it here is the difference between a record that
		// reports a failover and a record that helps somebody fail an
		// examination.
		ceiling.Words += fmt.Sprintf(". Separately: this group's own objective of %d minutes is itself longer than "+
			"%s allows, so meeting that objective would not have met the rule either",
			*objective, ceiling.Article)
	}
	return ceiling
}

// recordArticleNote says whether the clause the measurement is quoted from
// governs this group, or is quoted at it as a definition.
func recordArticleNote(input RecordInput) string {
	borrowed := "행정기관 및 공공기관 정보시스템 안정성 고시 binds 중앙행정기관등 (제2조제1호) and this group does not " +
		"follow it. 제18조제4항 is quoted here as the definition of how a recovery time is measured, which is the " +
		"only place either document fixes where the measurement starts and stops -- not as the rule that binds " +
		"this group. What binds it is below, as the ceiling."
	if !input.ProfileKnown {
		return borrowed + " Which document governs this group is not known here, because its criteria profile " +
			"could not be read"
	}
	if strings.Contains(input.Profile.Document, "행정기관 및 공공기관 정보시스템 안정성 고시") {
		return "행정기관 및 공공기관 정보시스템 안정성 고시 제18조제4항 governs this group, and the recovery time " +
			"above is measured as that clause defines it."
	}
	return borrowed + fmt.Sprintf(" This group follows %s.", input.Profile.Document)
}

// recordObligations is the yearly obligations this run may count towards, cited
// from the group's own profile.
//
// It counts one only where the run stands as a proof by the same test the
// readiness page uses, and only the one that asks for a real switch. A record
// that said a run "counts" while the readiness page said the group had none
// would be two answers an examiner could put side by side.
func recordObligations(input RecordInput, stands bool) []FailoverObligation {
	obligations := []FailoverObligation{}
	if !input.ProfileKnown {
		return obligations
	}
	asked, asks := FailoverDrillObligation(input.Profile, input.Group.Tier)
	for _, requirement := range input.Profile.Requirements {
		if requirement.Every != "year" {
			continue
		}
		obligation := FailoverObligation{
			Code: requirement.Code, Text: requirement.Text,
			Document: requirement.Source.Document, Article: requirement.Source.Article,
		}
		switch {
		case !input.Run.Drill:
			// A real disaster is not an exercise. A company that reported its
			// worst night as its yearly drill would be reporting something it
			// did not choose to do, at a moment it could not control, and an
			// examiner reading that would be right to ask why.
			obligation.ReasonCode = ObligationNotADrill
			obligation.Reason = "this was a real failover and not a drill. It is not reported as the year's " +
				"exercise: an exercise is something chosen and planned, and this was neither"
		case input.Kind == PlanFailback:
			obligation.ReasonCode = ObligationWayHome
			obligation.Reason = "this was the way home and not a switch to the recovery side, which is what the " +
				"yearly exercise asks for"
		case input.Run.Status != RunSucceeded:
			obligation.ReasonCode = ObligationNotFinished
			obligation.Reason = fmt.Sprintf("this drill ended %s rather than finishing, so it does not show the "+
				"recovery objective was met", input.Run.Status)
		case !stands:
			obligation.ReasonCode = ObligationNotProven
			obligation.Reason = "this drill got to its last step without everything it needed to prove: either a " +
				"server that could have been writing was never settled, or nothing confirmed the service answered"
		case asks && requirement.Code == asked.Code:
			obligation.Counts, obligation.ReasonCode = true, ObligationCounts
			obligation.Reason = "this drill was declared, approved, carried out and the " +
				"service was confirmed to answer, so it is a real cutover exercise"
		case input.Profile.ID == ProfileFinance:
			// 제24조제1항 lets the switchover drill be part of the emergency
			// drill ("포함하여 실시할 수 있다"). It does not make one the other,
			// and the result still has to be reported by the firm.
			obligation.ReasonCode = ObligationMayInclude
			obligation.Reason = "the emergency response drill may include this switch, and whether it did is not " +
				"recorded here. Neither is whether its result was reported to the authority, which is the firm's to do"
		default:
			obligation.ReasonCode = ObligationAnotherDrill
			obligation.Reason = "this group's grade is asked for a different kind of drill, which is not recorded " +
				"here, so this product does not say whether this one answers it"
		}
		obligations = append(obligations, obligation)
	}
	return obligations
}

// recordUnknowns is everything this record cannot say, in one list.
func recordUnknowns(record FailoverRecord, run RunbookRun) []string {
	unknowns := []string{}
	for _, node := range record.Unsettled {
		unknowns = append(unknowns, fmt.Sprintf("nothing settled %s, so this record cannot say that only one "+
			"server could write during this failover", node))
	}
	if record.Attested > 0 {
		unknowns = append(unknowns, fmt.Sprintf("%d of the servers were attested rather than proven: a person's "+
			"word that a server was off, which nothing measured", record.Attested))
	}
	if reported := record.ReportedOff(); reported > 0 {
		unknowns = append(unknowns, fmt.Sprintf("whether %d of the servers were really off: %s", reported, NothingReadTheServer))
	}
	for _, step := range record.Steps {
		if step.Unanswered {
			unknowns = append(unknowns, fmt.Sprintf("step %d, %s, never said what happened: %s",
				step.Index+1, step.Name, step.Error))
		}
	}
	if record.Timing.Seconds == nil {
		unknowns = append(unknowns, record.Timing.Words)
	}
	if record.MeasuredLoss == nil {
		unknowns = append(unknowns, record.MeasuredLossWords)
	}
	unknowns = append(unknowns, record.Loss.Unknowns...)
	if !record.TwoPeople {
		unknowns = append(unknowns, "this record does not show two different people behind this failover. Read "+
			"who declared it and who approved it before anything else on this page")
	}
	// Never empty. A page that could read as complete is a page somebody
	// signs without looking.
	unknowns = append(unknowns, "a recovery point read from a standby is what reached the standby. What the old "+
		"primary had and never sent is not in any figure here, and cannot be, until that server is read directly")
	if !run.Drill {
		unknowns = append(unknowns, "whether every customer reached the recovery side is not something this "+
			"product reads. The traffic step records what it was told and the service check records what "+
			"answered this server")
	}
	return unknowns
}

// durationWords is a number of seconds a person under pressure can read.
func durationWords(seconds int) string {
	switch {
	case seconds < 0:
		return "no time at all"
	case seconds < 60:
		return fmt.Sprintf("%d seconds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%d minutes %d seconds", seconds/60, seconds%60)
	default:
		return fmt.Sprintf("%d hours %d minutes", seconds/3600, (seconds%3600)/60)
	}
}

func timeOrNil(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	copied := at
	return &copied
}

// appendOnce adds a name to a list that is a set. The lists here are three
// entries at most, so a map would cost more to read than the loop does to run.
func appendOnce(list []string, name string) []string {
	for _, held := range list {
		if held == name {
			return list
		}
	}
	return append(list, name)
}
