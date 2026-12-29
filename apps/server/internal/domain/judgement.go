package domain

import "time"

// A judgement sheet (정기 판정표) is one inspection day judged: every node and
// hypervisor against every check item that applies to it, with the evidence the
// judgement was read from. One sheet per day, kept for good.

// Verdict is how one check item stood on one resource for one day.
type Verdict string

const (
	// VerdictAbnormal (이상): a rule's condition held for its duration while
	// nothing silenced it, or collection failed on this day and the one
	// before.
	VerdictAbnormal Verdict = "abnormal"
	// VerdictPending (판정 대기): something happened that a person has to
	// judge -- a breach wholly inside a silence window, or a first day of
	// failed collection.
	VerdictPending Verdict = "pending"
	// VerdictNoStatus (상태 없음): the check item's reading never arrived for
	// this resource, so there is nothing to judge. An older agent, or a
	// reading the host does not have.
	VerdictNoStatus Verdict = "no_status"
	// VerdictNormal (정상): the reading arrived and nothing met the condition.
	VerdictNormal Verdict = "normal"
)

// Verdicts are the four verdicts in the order a sheet shows them: what needs
// attention first.
var Verdicts = []Verdict{VerdictAbnormal, VerdictPending, VerdictNoStatus, VerdictNormal}

// Judgement reasons name the clause of the verdict rules a row was judged by,
// so a row explains itself without the reader rerunning the rules.
const (
	// ReasonOverThreshold: an over-interval no silence covered.
	ReasonOverThreshold = "over_threshold"
	// ReasonSilencedBreach: every over-interval fell inside a silence window.
	ReasonSilencedBreach = "silenced_breach"
	// ReasonCollectionFailedTwice: collection failed on this day and the day
	// before.
	ReasonCollectionFailedTwice = "collection_failed_two_days"
	// ReasonCollectionFailed: collection failed on this day only.
	ReasonCollectionFailed = "collection_failed"
	// ReasonNeverReported: the reading never arrived in the period.
	ReasonNeverReported = "never_reported"
	// ReasonWithinThreshold: data arrived and no condition was met.
	ReasonWithinThreshold = "within_threshold"
)

// CollectionCheck is the check item every node carries beside its rules: was
// the day collected at all (수집). It is not a rule id, and no rule may use it.
const CollectionCheck = "collection"

// JudgementRule is a check item's rule as it stood when the sheet was
// generated. A sheet is evidence of a past day, so a threshold edited next
// month must not rewrite what yesterday was judged against.
type JudgementRule struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Metric    string  `json:"metric"`
	Operator  string  `json:"operator"`
	Threshold float64 `json:"threshold"`
	Duration  string  `json:"duration"`
	Severity  string  `json:"severity"`
}

// JudgementInterval is a stretch of the sheet's period, to the minute in the
// sheet's zone, with its length.
type JudgementInterval struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Minutes float64 `json:"minutes"`
}

// JudgementRow is one resource judged against one check item, with everything
// the verdict was read from. A reader must be able to explain the verdict from
// the row alone.
type JudgementRow struct {
	ResourceID   string       `json:"resourceId"`
	Resource     string       `json:"resource"`
	ResourceType ResourceType `json:"resourceType"`
	// Check is the check item: a rule's id, or CollectionCheck.
	Check   string         `json:"check"`
	Metric  string         `json:"metric,omitempty"`
	Unit    string         `json:"unit,omitempty"`
	Rule    *JudgementRule `json:"rule,omitempty"`
	Verdict Verdict        `json:"verdict"`
	Reason  string         `json:"reason"`
	// Max and MaxAt are the reading's peak in the period. Max is null when the
	// reading never arrived.
	Max   *float64 `json:"max"`
	MaxAt string   `json:"maxAt"`
	// Over are the stretches the rule's condition held for at least the rule's
	// duration, and Silenced those of them a silence window covered whole.
	Over     []JudgementInterval `json:"over"`
	Silenced []JudgementInterval `json:"silenced"`
	// GapMinutes is how much of the period went uncollected, on every row,
	// whatever the verdict.
	GapMinutes float64 `json:"gapMinutes"`
	// CoveragePercent is how much of the period was collected.
	CoveragePercent float64 `json:"coveragePercent"`
	// CollectionFailed says the day fell under JudgementCoverageFloor, and
	// CollectionFailedBefore that the day before did too, as the sheet for
	// that day recorded. Without that sheet the chain cannot reach back and
	// the field stays false.
	CollectionFailed       bool `json:"collectionFailed"`
	CollectionFailedBefore bool `json:"collectionFailedBefore"`
}

// JudgementConfirmation is the person on duty saying they have read the sheet.
type JudgementConfirmation struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
}

// Sheet generation states.
const (
	SheetGenerated = "generated"
	SheetFailed    = "failed"
)

// JudgementSheet is one inspection day. Date is the date its period ends on in
// the sheet's zone: the period runs 09:00 the day before to 09:00 on it.
type JudgementSheet struct {
	Date        string    `json:"date"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	Timezone    string    `json:"timezone"`
	GeneratedAt time.Time `json:"generatedAt"`
	// Status is SheetGenerated or SheetFailed. A failed sheet carries the
	// reason and no rows: a day that could not be judged must be visible as
	// such rather than absent.
	Status        string                 `json:"status"`
	FailureReason string                 `json:"failureReason,omitempty"`
	Rows          []JudgementRow         `json:"rows"`
	Confirmation  *JudgementConfirmation `json:"confirmation,omitempty"`
}

// Confirmed says a sheet has been signed off, after which it never changes.
func (s JudgementSheet) Confirmed() bool {
	return s.Confirmation != nil
}

// VerdictCounts is how many rows hold each verdict.
func (s JudgementSheet) VerdictCounts() map[Verdict]int {
	counts := map[Verdict]int{}
	for _, verdict := range Verdicts {
		counts[verdict] = 0
	}
	for _, row := range s.Rows {
		counts[row.Verdict]++
	}
	return counts
}
