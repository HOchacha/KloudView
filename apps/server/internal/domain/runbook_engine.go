package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The runbook engine carries out a written procedure one step at a time. It is
// modelled as an explicit state machine: every move the engine may make is a
// row of runTransitions, and a pair that is not a row is not a move. Nothing
// here reads the store or the network, so each transition, each condition and
// each failure policy is testable on its own.

// Step kinds. An empty kind is an action, so a runbook written before the
// engine keeps its meaning and its stored JSON.
const (
	RunStepAction   = "action"
	RunStepWait     = "wait"
	RunStepVerify   = "verify"
	RunStepApproval = "approval"
	RunStepBranch   = "branch"
	RunStepNotify   = "notify"
	// RunStepServer is declared so a procedure can name the step a later item
	// will add. The engine refuses to store one today rather than accept a
	// step it would skip.
	RunStepServer = "server"
)

// RunStepKind is the kind a step carries, with the empty value read as an
// action.
func RunStepKind(step RunbookStep) string {
	if strings.TrimSpace(step.Kind) == "" {
		return RunStepAction
	}
	return step.Kind
}

// What a step does when it fails. The default is handover: stop and hand over
// to a person. No policy carries on to the next step.
const (
	// OnFailureHandover stops at this step and leaves the run for a person.
	OnFailureHandover = "handover"
	// OnFailureStop ends the run now. Nobody is asked to carry on.
	OnFailureStop = "stop"
	// OnFailureUndo runs the step's declared undo action first.
	OnFailureUndo = "undo"
)

// RunStepFailurePolicy is the policy a step carries, with the empty value read
// as handover.
func RunStepFailurePolicy(step RunbookStep) string {
	if strings.TrimSpace(step.OnFailure) == "" {
		return OnFailureHandover
	}
	return step.OnFailure
}

// Facts a condition may rest on. The list is closed: a condition reads only
// what the product already observes, so a procedure cannot invent a check
// nobody collects.
const (
	FactServiceState    = "service_state"
	FactPortListening   = "port_listening"
	FactMetricThreshold = "metric_threshold"
	FactAgentOnline     = "agent_online"
	// FactServiceActiveFor is whether a unit has been continuously active for
	// at least ForSeconds, read from the activeEnterAt systemd reports. It is
	// how a procedure proves a service stayed up rather than started and died
	// again: a service that bounced has a newer activeEnterAt, so the
	// condition goes false and the wait runs out and hands over.
	//
	// It reads the active state as well as the stamp, because a failed unit
	// keeps the ActiveEnterTimestamp of its last successful start -- measured
	// on a real host -- so the stamp on its own never means "active now".
	FactServiceActiveFor = "service_active_for"
)

// Comparisons a metric condition may make.
const (
	CompareAbove  = "above"
	CompareBelow  = "below"
	CompareEquals = "equals"
)

// Run statuses. The first four are live; the last three are final. A run in
// needs_person is left only by stopping it.
const (
	RunAwaitingApproval = "awaiting_approval"
	RunRunning          = "running"
	RunWaiting          = "waiting"
	RunNeedsPerson      = "needs_person"
	RunSucceeded        = "succeeded"
	RunFailed           = "failed"
	RunStopped          = "stopped"
)

// Step statuses. dispatched is the one that matters on a restart: the agent
// holds the step and its result has not arrived.
const (
	RunStepPending    = "pending"
	RunStepRunning    = "running"
	RunStepDispatched = "dispatched"
	RunStepSucceeded  = "succeeded"
	RunStepFailed     = "failed"
	RunStepSkipped    = "skipped"
	RunStepUnknown    = "unknown"
	RunStepUndone     = "undone"
	RunStepStopped    = "stopped"
)

// RunEvent is something that happened to a run.
type RunEvent string

const (
	RunEventApproved        RunEvent = "approved"
	RunEventApprovalExpired RunEvent = "approval-expired"
	RunEventApprovalStale   RunEvent = "approval-stale"
	RunEventStepDispatched  RunEvent = "step-dispatched"
	RunEventStepSucceeded   RunEvent = "step-succeeded"
	RunEventStepUnknown     RunEvent = "step-unknown"
	RunEventFailedStop      RunEvent = "failed-stop"
	RunEventFailedHandover  RunEvent = "failed-handover"
	RunEventFailedUndo      RunEvent = "failed-undo"
	RunEventUndoSucceeded   RunEvent = "undo-succeeded"
	RunEventUndoFailed      RunEvent = "undo-failed"
	RunEventWaitStarted     RunEvent = "wait-started"
	RunEventConditionMet    RunEvent = "condition-met"
	RunEventApprovalGate    RunEvent = "approval-gate"
	RunEventRunTimeout      RunEvent = "run-timeout"
	// A person who looked at the host and said what they found. Done: the step
	// took effect and the procedure goes on from the next one. Redo: it did
	// not, and the step is sent again under a new key.
	RunEventObservedDone RunEvent = "observed-done"
	RunEventObservedRedo RunEvent = "observed-redo"
	RunEventFinished     RunEvent = "finished"
	RunEventStopped      RunEvent = "stopped"
)

// RunTransition is one row of the state machine.
type RunTransition struct {
	From  string   `json:"from"`
	Event RunEvent `json:"event"`
	To    string   `json:"to"`
}

type runMove struct {
	from  string
	event RunEvent
}

// runTransitions is every move the engine may make. A pair that is not here is
// refused and the run is left exactly as it was, so a late or duplicate
// message can never push a finished run back into motion.
var runTransitions = map[runMove]string{
	{RunAwaitingApproval, RunEventApproved}:        RunRunning,
	{RunAwaitingApproval, RunEventApprovalExpired}: RunFailed,
	{RunAwaitingApproval, RunEventApprovalStale}:   RunAwaitingApproval,
	{RunAwaitingApproval, RunEventRunTimeout}:      RunNeedsPerson,
	{RunAwaitingApproval, RunEventStopped}:         RunStopped,

	{RunRunning, RunEventStepDispatched}: RunRunning,
	{RunRunning, RunEventStepSucceeded}:  RunRunning,
	{RunRunning, RunEventWaitStarted}:    RunWaiting,
	{RunRunning, RunEventApprovalGate}:   RunAwaitingApproval,
	{RunRunning, RunEventFinished}:       RunSucceeded,
	{RunRunning, RunEventFailedStop}:     RunFailed,
	{RunRunning, RunEventFailedHandover}: RunNeedsPerson,
	{RunRunning, RunEventFailedUndo}:     RunRunning,
	{RunRunning, RunEventUndoSucceeded}:  RunFailed,
	{RunRunning, RunEventUndoFailed}:     RunNeedsPerson,
	{RunRunning, RunEventStepUnknown}:    RunNeedsPerson,
	{RunRunning, RunEventRunTimeout}:     RunNeedsPerson,
	{RunRunning, RunEventStopped}:        RunStopped,

	{RunWaiting, RunEventConditionMet}:   RunRunning,
	{RunWaiting, RunEventFailedStop}:     RunFailed,
	{RunWaiting, RunEventFailedHandover}: RunNeedsPerson,
	{RunWaiting, RunEventFailedUndo}:     RunRunning,
	{RunWaiting, RunEventRunTimeout}:     RunNeedsPerson,
	{RunWaiting, RunEventStopped}:        RunStopped,
	// A step resting on something outside this server -- two people walking to
	// a rack -- that runs out of time without an answer. Without this row the
	// run stayed in waiting for ever with its step unknown, which on a disaster
	// night reads as nothing having happened, and nobody was asked.
	{RunWaiting, RunEventStepUnknown}: RunNeedsPerson,

	// A run the engine handed over moves again only on what a person records
	// about the host. There is no path from needs_person to running that does
	// not carry an observation and the identity of whoever made it.
	{RunNeedsPerson, RunEventObservedDone}: RunRunning,
	{RunNeedsPerson, RunEventObservedRedo}: RunRunning,
	{RunNeedsPerson, RunEventStopped}:      RunStopped,
}

// NextRunStatus is the status a run moves to, and whether the move is one the
// engine may make at all.
func NextRunStatus(from string, event RunEvent) (string, bool) {
	to, ok := runTransitions[runMove{from, event}]
	return to, ok
}

// RunTransitions lists the state machine in a stable order, for the console,
// the documentation and the test that walks every row.
func RunTransitions() []RunTransition {
	rows := make([]RunTransition, 0, len(runTransitions))
	for move, to := range runTransitions {
		rows = append(rows, RunTransition{From: move.from, Event: move.event, To: to})
	}
	sort.Slice(rows, func(a, b int) bool {
		if rows[a].From != rows[b].From {
			return rows[a].From < rows[b].From
		}
		return rows[a].Event < rows[b].Event
	})
	return rows
}

// RunStatuses lists every status a run may hold.
func RunStatuses() []string {
	return []string{RunAwaitingApproval, RunRunning, RunWaiting, RunNeedsPerson, RunSucceeded, RunFailed, RunStopped}
}

// RunFinished reports whether nothing further will happen on its own. A run in
// needs_person is not finished: a person still has to stop it, and that is
// recorded.
func RunFinished(status string) bool {
	return status == RunSucceeded || status == RunFailed || status == RunStopped
}

// RunLive reports whether the engine still owns the run.
func RunLive(status string) bool {
	return status == RunAwaitingApproval || status == RunRunning || status == RunWaiting
}

// FailureEvent is the event a step's policy raises when the step fails.
func FailureEvent(policy string) RunEvent {
	switch policy {
	case OnFailureStop:
		return RunEventFailedStop
	case OnFailureUndo:
		return RunEventFailedUndo
	default:
		return RunEventFailedHandover
	}
}

// ---- conditions ----

// RunCondition is a check against a fact the product already holds. A fact
// that is missing, or older than MaxAgeSeconds, is unknown and never true: an
// execution that read silence as success would carry on past a dead node.
type RunCondition struct {
	Fact string `json:"fact"`
	// TargetID narrows the check to one node. Empty reads the run's target.
	TargetID string `json:"targetId,omitempty"`
	// Unit is the systemd unit a service_state condition is about.
	Unit string `json:"unit,omitempty"`
	// Port is the listening port a port_listening condition is about.
	Port int `json:"port,omitempty"`
	// Metric is a catalog reading name for metric_threshold.
	Metric    string  `json:"metric,omitempty"`
	Compare   string  `json:"compare,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	// Expect is the service state a service_state condition holds for.
	Expect string `json:"expect,omitempty"`
	// ForSeconds is how long a service_active_for condition wants the unit to
	// have been up. Zero reads as DefaultServiceWatchSeconds.
	ForSeconds int `json:"forSeconds,omitempty"`
	// Negate reads the condition the other way round, so one fact covers both
	// "the port is listening" and "the port is free". An unknown fact stays
	// unknown: negating it would turn a fact nobody has into a fact.
	Negate bool `json:"negate,omitempty"`
	// MaxAgeSeconds is how old an observation may be. Zero takes the engine's
	// default.
	MaxAgeSeconds int `json:"maxAgeSeconds,omitempty"`
}

// ConditionOutcome is three-valued on purpose.
const (
	ConditionTrue    = "true"
	ConditionFalse   = "false"
	ConditionUnknown = "unknown"
)

// ConditionResult is what a condition read, in a form the timeline keeps.
type ConditionResult struct {
	Outcome string `json:"outcome"`
	// Evidence says what was read and how old it was, in plain words, so the
	// record answers "why did it decide that" without the reader guessing.
	Evidence   string    `json:"evidence"`
	ObservedAt time.Time `json:"observedAt,omitempty"`
	AgeSeconds int       `json:"ageSeconds,omitempty"`
	// Pending marks the one unknown that is worth waiting for: an action has
	// touched this node and the first reading taken since has not arrived. The
	// reading is coming, so the step waits for it rather than deciding without
	// it. Every other unknown is a question nobody is going to answer.
	Pending bool `json:"pending,omitempty"`
}

// FactTime is what the server knows about when a fact was taken. Both instants
// are read from the server's own clock and from nothing else.
type FactTime struct {
	// At is when the server recorded the reading.
	At time.Time
	// CollectedAfter is an instant the reading is known to have been collected
	// after. It is zero when nothing proves one, which is the answer for every
	// report that carries no token and for every agent built before the
	// contract that carries it. Zero satisfies no barrier.
	CollectedAfter time.Time
}

// FactReader hands the engine the observations it is allowed to read. Each
// answer carries what is known about when it was taken, because the engine
// refuses to treat an old reading as a current one, and refuses to read a
// reading from before an action as an account of what the action did.
type FactReader interface {
	ServiceState(targetID, unit string) (ServiceState, FactTime, bool)
	PortListening(targetID string, port int) (bool, FactTime, bool)
	MetricValue(targetID, metric string) (float64, FactTime, bool)
	AgentLastSeen(targetID string) (FactTime, bool)
	// ServiceActiveSince is when the node last reported the unit entering
	// active, on the node's own clock, and whether it is active now. ok is
	// false when the node reported no state the engine may read, or reported
	// no timestamp.
	ServiceActiveSince(targetID, unit string) (uptime NodeUptime, at FactTime, ok bool)
}

// ConditionReading is everything one condition is read against.
type ConditionReading struct {
	// Target is the run's node, used when the condition names none.
	Target string
	// Now is the server's clock.
	Now time.Time
	// FreshAfter is, per node, the instant an action last finished there. A
	// reading collected before it describes the state the action was meant to
	// change, so it says nothing about whether the action worked. Empty until
	// an action has touched a node, and it only ever moves forward.
	FreshAfter map[string]time.Time
	Facts      FactReader
}

// ConditionNode is the node a condition is about.
func ConditionNode(condition RunCondition, target string) string {
	if node := strings.TrimSpace(condition.TargetID); node != "" {
		return node
	}
	return target
}

// FactFutureTolerance is how far ahead of the server's clock an observation may
// be stamped and still be read. A node's clock and the server's drift by
// fractions of a second and a report takes milliseconds to arrive, so anything
// further ahead is a reading nobody can place in time: it is unknown, not true
// and not false. It is deliberately far smaller than the five minutes a metric
// report is accepted within, because a recovery is judged on the last few
// seconds and a clock minutes ahead would make a stale reading look current for
// as long as it is ahead.
const FactFutureTolerance = 5 * time.Second

// How old an observation may be when a condition does not say. Each default is
// the one the product already holds that fact to, rather than a number this
// engine invented: a condition that called a reading stale while the fleet view
// called the same reading current would make the two screens disagree.
const (
	// A node's services and its listening sockets come from its inventory,
	// which an agent sends about every five minutes, and which the alerting
	// rules treat as stale past ten.
	DefaultInventoryMaxAge = 10 * time.Minute
	// A reading comes in on the agent's tick, about every ten seconds, so two
	// minutes is twelve cycles of silence.
	DefaultMetricMaxAge = 2 * time.Minute
	// Online is what the rest of the product means by online.
	DefaultAgentMaxAge = 30 * time.Second
)

// ConditionMaxAge is how old an observation may be for one condition: what the
// step asks for, or the default for the fact it reads.
func ConditionMaxAge(condition RunCondition) time.Duration {
	if condition.MaxAgeSeconds > 0 {
		return time.Duration(condition.MaxAgeSeconds) * time.Second
	}
	switch condition.Fact {
	case FactAgentOnline:
		return DefaultAgentMaxAge
	case FactMetricThreshold:
		return DefaultMetricMaxAge
	default:
		return DefaultInventoryMaxAge
	}
}

// EvaluateCondition reads one condition against the facts the product holds.
func EvaluateCondition(condition RunCondition, reading ConditionReading) ConditionResult {
	node := ConditionNode(condition, reading.Target)
	after := reading.FreshAfter[node]
	maxAge := ConditionMaxAge(condition)
	switch condition.Fact {
	case FactServiceState:
		unit := ServiceUnitName(condition.Unit)
		state, observed, ok := reading.Facts.ServiceState(node, unit)
		if !ok {
			return unobserved(after, fmt.Sprintf("no state has been reported for %s on %s", unit, node))
		}
		if result, refused := reading.refuse(observed, after, maxAge, fmt.Sprintf("%s on %s", unit, node)); refused {
			return result
		}
		return decide(condition, string(state) == condition.Expect,
			fmt.Sprintf("%s on %s is %s, expected %s", unit, node, state, condition.Expect), observed, reading.Now)
	case FactServiceActiveFor:
		return reading.activeFor(condition, node, after, maxAge)
	case FactPortListening:
		listening, observed, ok := reading.Facts.PortListening(node, condition.Port)
		if !ok {
			return unobserved(after, fmt.Sprintf("no listening socket has been reported for port %d on %s", condition.Port, node))
		}
		if result, refused := reading.refuse(observed, after, maxAge, fmt.Sprintf("port %d on %s", condition.Port, node)); refused {
			return result
		}
		state := "not listening"
		if listening {
			state = "listening"
		}
		return decide(condition, listening, fmt.Sprintf("port %d on %s is %s", condition.Port, node, state), observed, reading.Now)
	case FactMetricThreshold:
		value, observed, ok := reading.Facts.MetricValue(node, condition.Metric)
		if !ok {
			return unobserved(after, fmt.Sprintf("no reading of %s has been reported for %s", condition.Metric, node))
		}
		if result, refused := reading.refuse(observed, after, maxAge, fmt.Sprintf("%s on %s", condition.Metric, node)); refused {
			return result
		}
		met := false
		switch condition.Compare {
		case CompareAbove:
			met = value > condition.Threshold
		case CompareBelow:
			met = value < condition.Threshold
		case CompareEquals:
			met = value == condition.Threshold
		default:
			return ConditionResult{Outcome: ConditionUnknown, Evidence: fmt.Sprintf("%s is not a comparison the engine makes", condition.Compare)}
		}
		return decide(condition, met,
			fmt.Sprintf("%s on %s is %s, %s %s", condition.Metric, node, trimFloat(value), condition.Compare, trimFloat(condition.Threshold)), observed, reading.Now)
	case FactAgentOnline:
		seen, ok := reading.Facts.AgentLastSeen(node)
		if !ok {
			return unobserved(after, fmt.Sprintf("no agent has reported for %s", node))
		}
		// A heartbeat is the server's own observation of the node, so the one
		// question left is whether it arrived after the action.
		if result, refused := reading.refuse(seen, after, 0, fmt.Sprintf("the agent on %s", node)); refused {
			return result
		}
		online := !seen.At.Add(maxAge).Before(reading.Now)
		return decide(condition, online,
			fmt.Sprintf("the agent on %s last reported %s ago", node, ageWords(reading.Now.Sub(seen.At))), seen, reading.Now)
	default:
		return ConditionResult{Outcome: ConditionUnknown, Evidence: fmt.Sprintf("%s is not a fact the engine reads", condition.Fact)}
	}
}

// NodeUptime is what a node last said about a unit's active state, and how far
// the node's own clock sits from this server's.
//
// Offset is the node's clock minus the server's, positive when the node runs
// ahead, and OffsetKnown is false where nothing has measured it. It travels
// with the reading because a span measured across two clocks is only as good as
// what is known about the gap between them, and the step reading it has to be
// able to say so.
type NodeUptime struct {
	Active      bool
	Since       time.Time
	Offset      time.Duration
	OffsetKnown bool
}

// activeFor reads whether a unit has been continuously up for long enough.
//
// The span runs from the moment the node's own clock says the unit entered
// active to the moment the node's report reached this server. That is the one
// place in the engine where two clocks meet, and it is here because the report
// carries no collection instant of the node's own: an inventory is stamped on
// arrival.
//
// Writing offset for the node's clock minus the server's, the node reports the
// start as trueStart+offset, so the raw span comes out as trueSpan-offset. A
// node running BEHIND the server therefore makes the span look LONGER than it
// was. A node ninety seconds behind would clear a sixty-second watch on the
// first reading after a restart, certifying a recovery of a service that had
// been up for no time at all -- the exact failure this check exists to catch,
// arriving through a clock instead of through a second crash. A node whose NTP
// has drifted backwards is the common case, so that is the direction that had
// to be closed.
//
// So the span has the absolute offset taken off it, whichever way the offset
// points. A node running ahead already under-reports the span and subtracting
// again only makes the watch wait a little longer, which the step's grace above
// the watch absorbs. The asymmetry decides it: the cost of waiting longer is an
// operator waiting, and the cost of passing early is this product certifying a
// recovery that did not happen.
//
// Where no offset has been measured the span rests on the node's clock alone,
// and the evidence says so rather than implying it was checked. Refusing there
// would mean a node that sends no metric samples could never finish a watch.
func (r ConditionReading) activeFor(condition RunCondition, node string, after time.Time, maxAge time.Duration) ConditionResult {
	unit := ServiceUnitName(condition.Unit)
	want := condition.ForSeconds
	if want <= 0 {
		want = DefaultServiceWatchSeconds
	}
	uptime, observed, ok := r.Facts.ServiceActiveSince(node, unit)
	if !ok {
		return unobserved(after, fmt.Sprintf("no time has been reported for when %s on %s last came up", unit, node))
	}
	if result, refused := r.refuse(observed, after, maxAge, fmt.Sprintf("%s on %s", unit, node)); refused {
		return result
	}
	if !uptime.Active {
		// A failed unit keeps the ActiveEnterTimestamp of its last successful
		// start, so the stamp alone proves nothing. This is the branch that
		// catches a service that came up and died again. A unit that never
		// started has no stamp at all, which the branch below covers.
		return decide(condition, false,
			fmt.Sprintf("%s on %s is not active, so it has not stayed up for %ds whatever its last start time says", unit, node, want),
			observed, r.Now)
	}
	if uptime.Since.IsZero() {
		return unobserved(after, fmt.Sprintf("%s on %s is active and systemd reports no time for when it came up", unit, node))
	}
	held := observed.At.Sub(uptime.Since)
	clocks := fmt.Sprintf("the span is from the node's own clock saying it came up at %s to this server receiving "+
		"that report at %s", uptime.Since.UTC().Format(time.RFC3339), observed.At.UTC().Format(time.RFC3339))
	if uptime.OffsetKnown {
		drift := uptime.Offset
		if drift < 0 {
			drift = -drift
		}
		held -= drift
		clocks += fmt.Sprintf(", less the %s this node's clock was last measured to be out by", ageWords(drift))
	} else {
		clocks += ", and no offset has been measured for this node's clock, so the span rests on that clock alone"
	}
	words := fmt.Sprintf("%s on %s has been active for %s, against the %ds this step wants; %s",
		unit, node, ageWords(held), want, clocks)
	return decide(condition, held >= time.Duration(want)*time.Second, words, observed, r.Now)
}

func missing(evidence string) ConditionResult {
	return ConditionResult{Outcome: ConditionUnknown, Evidence: evidence}
}

// unobserved answers a fact nobody has reported. Once an action has touched the
// node, the first reading taken since is on its way, so the step waits for it;
// before that, nobody is going to say anything and the step decides now.
func unobserved(after time.Time, evidence string) ConditionResult {
	if after.IsZero() {
		return missing(evidence)
	}
	return ConditionResult{Outcome: ConditionUnknown, Pending: true,
		Evidence: evidence + "; waiting for the first reading taken after the step before it"}
}

// refuse is the gate every observation goes through before it is read as a fact
// at all. It answers unknown rather than false throughout: nobody has said the
// check fails, only that nobody has said anything the engine may read.
//
// A maxAge of zero means the condition judges the age itself.
func (r ConditionReading) refuse(observed FactTime, after time.Time, maxAge time.Duration, subject string) (ConditionResult, bool) {
	if observed.At.IsZero() {
		return missing(fmt.Sprintf("the reading of %s carries no observation time", subject)), true
	}
	// A reading stamped ahead of the server's clock cannot be placed in time,
	// and read as current it would stay current for as long as it is ahead.
	if observed.At.After(r.Now.Add(FactFutureTolerance)) {
		return ConditionResult{
			Outcome:    ConditionUnknown,
			Evidence:   fmt.Sprintf("the reading of %s is dated %s in the future, past the %s the engine allows", subject, ageWords(observed.At.Sub(r.Now)), ageWords(FactFutureTolerance)),
			ObservedAt: observed.At,
		}, true
	}
	// Collected before the action, however recently it arrived. The state it
	// describes is the state the action was meant to change.
	if !after.IsZero() && observed.CollectedAfter.Before(after) {
		return ConditionResult{
			Outcome: ConditionUnknown, Pending: true,
			Evidence:   fmt.Sprintf("the reading of %s was collected before the step before it finished; waiting for one taken after it", subject),
			ObservedAt: observed.At,
			AgeSeconds: int(r.Now.Sub(observed.At).Seconds()),
		}, true
	}
	if maxAge > 0 {
		if age := r.Now.Sub(observed.At); age > maxAge {
			return ConditionResult{
				Outcome:    ConditionUnknown,
				Evidence:   fmt.Sprintf("the reading of %s is %s old, past the %s this step allows", subject, ageWords(age), ageWords(maxAge)),
				ObservedAt: observed.At,
				AgeSeconds: int(age.Seconds()),
			}, true
		}
	}
	return ConditionResult{}, false
}

func decide(condition RunCondition, met bool, evidence string, observed FactTime, now time.Time) ConditionResult {
	if condition.Negate {
		met = !met
	}
	outcome := ConditionFalse
	if met {
		outcome = ConditionTrue
	}
	result := ConditionResult{Outcome: outcome, Evidence: evidence, ObservedAt: observed.At}
	if !observed.At.IsZero() {
		result.AgeSeconds = int(now.Sub(observed.At).Seconds())
	}
	return result
}

func trimFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func ageWords(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

// ---- actions ----

// RunbookActionParameters is the complete set of parameter keys each typed
// action takes. A key that is not listed is refused when the runbook is
// stored, so a procedure cannot carry a command, a script or any other free
// text to a host under a name nobody reads. It mirrors the agent's own allow
// list: the agent checks again and does not take the server's word.
var RunbookActionParameters = map[string][]string{
	"inventory.refresh": {},
	"service.status":    {"service"},
	"service.restart":   {"service"},
	"service.start":     {"service"},
	"service.fence":     {"service"},
	"service.unfence":   {"service"},
	"postgres.promote":  {"cluster", "systemIdentifier", "minReceiveLsn"},
	"vip.add":           {"vip"},
	"vip.remove":        {"vip"},
	"logs.capture":      {"source", "since", "until", "priority", "lines"},
	// group is the protection group this drill is evidence about. It never
	// reaches the host: the actuator takes a drill name and an expected
	// system identifier and nothing else. The agent reads it off the step to
	// know which group to file the record under, and the server refuses a
	// group the node is not part of.
	"drill.start":   {"drill", "systemIdentifier", "group"},
	"drill.status":  {"drill", "group"},
	"drill.release": {"drill", "group"},
}

// ActuatorActions are the actions a node carries out through its privileged
// helper rather than by itself. The agent runs unprivileged, so every one of
// these is refused on the host without the helper; a procedure naming one is
// refused before it starts on a node whose agent does not report the
// capability, which is the only honest answer -- the alternative is a
// procedure that fails its first action on every run.
//
// service.restart is here too, because on a correctly installed host that is
// how it is carried out. It is the one with a fall-back: a host installed
// before the helper existed, where the agent was given root, goes on calling
// systemctl itself, so a procedure that only restarts is not refused for want
// of a helper.
var actuatorActions = map[string]bool{
	"service.restart":  true,
	"service.start":    true,
	"service.fence":    true,
	"service.unfence":  true,
	"postgres.promote": true,
	"vip.add":          true,
	"vip.remove":       true,
	"drill.start":      true,
	"drill.status":     true,
	"drill.release":    true,
}

// ActuatorActions lists them in a stable order.
func ActuatorActions() []string {
	names := make([]string, 0, len(actuatorActions))
	for name := range actuatorActions {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// ActuatorAction reports whether an action needs the privileged helper.
func ActuatorAction(action string) bool { return actuatorActions[action] }

// ActuatorActionNeedsHelper reports whether a node without the helper can
// carry the action out at all. Only service.restart can, and only on a host
// whose agent was given root.
func ActuatorActionNeedsHelper(action string) bool {
	return actuatorActions[action] && action != "service.restart"
}

// serviceUnitActions are the actions whose "service" parameter names a unit,
// so a procedure that names one is held to the node's own allow list before
// the run starts rather than failing on the host.
var serviceUnitActions = map[string]bool{
	"service.restart": true,
	"service.start":   true,
	"service.fence":   true,
	"service.unfence": true,
}

// ServiceUnitAction reports whether this action acts on the unit in its
// "service" parameter.
func ServiceUnitAction(action string) bool { return serviceUnitActions[action] }

// actuatorUndo pairs the actions that undo each other, for a procedure that
// says what to do when a step fails. A promote has no entry on purpose:
// demoting a cluster that has accepted writes is a second decision with its
// own data loss, not an undo. A restart and a start have none either, because
// there is no earlier state to put back.
//
// A drill has one. Starting a drill is undone by releasing it, which stops
// the restored cluster and removes what it restored; that is a real undo,
// because a drill restores into a directory nothing else uses.
var actuatorUndo = map[string]string{
	"drill.start":     "drill.release",
	"service.fence":   "service.unfence",
	"service.unfence": "service.fence",
	"vip.add":         "vip.remove",
	"vip.remove":      "vip.add",
}

// ActuatorUndo is the action that undoes this one, and false when there is no
// safe one.
func ActuatorUndo(action string) (string, bool) {
	undo, ok := actuatorUndo[action]
	return undo, ok
}

// HighRiskActions are the actions a runbook may hold only at high risk. They
// are every action that changes something: a procedure that stops a bank's
// database must not be stored as a low-risk one, because risk is what the
// console shows an approver before they read a step.
func HighRiskActions() []string { return ActuatorActions() }

// drillActions are the actions that run a restore drill. A procedure that
// names drill.start is held to carrying an approval step before it, because a
// drill writes a copy of real customer data onto a host and nothing else in
// this product does. High risk alone does not do it: the engine never reads
// risk, so a high-risk procedure with no approval step runs with no approval.
var drillActions = map[string]bool{
	"drill.start":   true,
	"drill.status":  true,
	"drill.release": true,
}

// DrillAction reports whether an action is part of running a restore drill.
func DrillAction(action string) bool { return drillActions[action] }

// DrillStartAction is the action that begins a drill, which is the one an
// approval has to come before.
const DrillStartAction = "drill.start"

// RunbookActions lists the actions a procedure may name, in a stable order.
func RunbookActions() []string {
	names := make([]string, 0, len(RunbookActionParameters))
	for name := range RunbookActionParameters {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// RunbookActionAllowed reports whether an action is one the engine runs.
func RunbookActionAllowed(action string) bool {
	_, ok := RunbookActionParameters[action]
	return ok
}

// CheckActionParameters refuses any parameter key the action does not take.
func CheckActionParameters(action string, parameters map[string]string) error {
	allowed, ok := RunbookActionParameters[action]
	if !ok {
		return fmt.Errorf("%s is not an action the engine runs", action)
	}
	keys := make([]string, 0, len(parameters))
	for key := range parameters {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if !slices.Contains(allowed, key) {
			return fmt.Errorf("%s does not take a %s parameter", action, key)
		}
	}
	return nil
}

// RunbookCapability is the agent capability a node must report before the
// engine will send it a step. An agent that does not report it cannot honour
// an idempotency key, so a step it was already given could be run twice.
const RunbookCapability = "runbook"

// RunbookSafeCapability is what an agent reports when it records a step before
// it touches the host, answers a redelivered unfinished step with "nobody
// knows" rather than running it again, and tags what it collects so the server
// can tell a reading taken after an action from one taken before it.
//
// It is a second name rather than a wider reading of the first because an agent
// built before this contract reports the first and does none of it. A run on
// such a node is refused before it starts, which is the only honest answer: the
// alternative is a procedure that hands over half way through every time.
const RunbookSafeCapability = "runbook_safe"

// ActuatorCapability is what an agent reports when its host has the
// privileged helper installed and listening. Without it the agent can read a
// service's state and change nothing: it runs as an unprivileged account with
// NoNewPrivileges=true, and systemd refuses it every systemctl verb but a
// read. A procedure naming an action that needs the helper is refused on a
// node that does not report this, before the run starts.
const ActuatorCapability = "actuator"

// ActuatorCheckCommand is what an operator runs on a host to read what its
// declaration allows. Named here because a gap on a screen and the
// documentation have to say the same thing, and a test holds them to it.
const ActuatorCheckCommand = "/usr/local/lib/kloudview/kloudview-actuator actuator check"

// ActuatorInstallInstruction is what an operator has to do about a node
// without the helper. It is here rather than in the message that uses it
// because the installer option and the documentation have to say the same
// thing, and a test holds them to it.
const ActuatorInstallInstruction = "reinstall the agent with --actuator (docs/actuator.md)"

// ---- the procedure and the run ----

// RunbookStepUndo is the declared undo of a step, once the step's policy ran
// it. It is a second typed action on the same step, with its own idempotency
// key, so rolling a step back can no more be run twice than the step could.
type RunbookStepUndo struct {
	Operation      string `json:"operation"`
	IdempotencyKey string `json:"idempotencyKey"`
	OperationID    string `json:"operationId,omitempty"`
	Status         string `json:"status"`
	Evidence       string `json:"evidence,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Step phases. A completion arriving from an agent says which of a step's two
// actions it is the result of.
const (
	RunPhaseAction = "action"
	RunPhaseUndo   = "undo"
)

// RunbookRunStep is one step of one run: what it is, where it got to, and the
// evidence it left.
type RunbookRunStep struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	// Operation is the typed action an action or undo step carries.
	Operation string `json:"operation,omitempty"`
	// OnFailure is what this step does if it fails, carried on every step so
	// a screen never has to infer it. The engine's default is handover.
	OnFailure string `json:"onFailure"`
	Status    string `json:"status"`
	// IdempotencyKey is stable across restarts and retries. The agent refuses
	// a repeat of a finished key and answers with the result it recorded.
	IdempotencyKey string `json:"idempotencyKey"`
	OperationID    string `json:"operationId,omitempty"`
	Evidence       string `json:"evidence,omitempty"`
	Error          string `json:"error,omitempty"`
	// BehindSeconds is how far behind the recovery side's copy was, where this
	// step read it. Only the standby position check sets it. It is a field of
	// its own rather than a number inside the evidence sentence because the
	// record reports it against the group's recovery point objective, and a
	// figure parsed back out of a sentence is a figure that gets parsed wrong
	// one day. Nil is "this step placed no figure", which on a disaster day is
	// the ordinary answer and never means nought.
	BehindSeconds *int `json:"behindSeconds,omitempty"`
	// Decision is what the engine did next and why, in plain words.
	Decision string `json:"decision,omitempty"`
	// Observation is what the person who answered a handover on this step
	// actually wrote, and ObservedBy who wrote it.
	//
	// On the step and not only on the timeline, because the failover record is
	// built from the steps, and the record is what a regulator reads. Without
	// this it carried a fixed phrase per choice and nothing a person said:
	// measured in the field, an operator wrote that a host's agent was gone so
	// the hold could never settle and the run should go on to the power fence,
	// and the record said "a person found that this step took effect" while
	// the engine's very next line branched on it not having taken effect.
	Observation string `json:"observation,omitempty"`
	ObservedBy  string `json:"observedBy,omitempty"`
	// AnsweredAt is when a person answered the handover on this step, which is
	// not when the step finished. Keeping one field for both made a step's own
	// duration absorb however long somebody took to answer it.
	AnsweredAt *time.Time `json:"answeredAt,omitempty"`
	// Reruns is how many times a person has looked at the host and sent this
	// step again. It is part of the step's key, so a rerun really does reach
	// the host rather than being answered from the agent's ledger.
	Reruns int `json:"reruns,omitempty"`
	// WaitingForNewReading says this check is waiting for the first reading
	// the node takes after the step before it, rather than for anything the
	// node is doing. The console says so, because the wait is time the
	// operator is spending.
	WaitingForNewReading bool       `json:"waitingForNewReading,omitempty"`
	Attempts             int        `json:"attempts"`
	StartedAt            *time.Time `json:"startedAt,omitempty"`
	FinishedAt           *time.Time `json:"finishedAt,omitempty"`
	// DeadlineAt is when this step runs out of time.
	DeadlineAt *time.Time `json:"deadlineAt,omitempty"`
	ApprovalID string     `json:"approvalId,omitempty"`
	// Undo is this step's rollback, present once its policy ran one.
	Undo *RunbookStepUndo `json:"undo,omitempty"`
}

// UndoIdempotencyKey names a step's undo. It is derived from the same three
// persisted parts as the step's own key, with the index pushed below zero, so
// the two can never collide and both survive a restart unchanged.
func UndoIdempotencyKey(runID string, stepIndex, runbookVersion int) string {
	return StepIdempotencyKey(runID, -(stepIndex + 1), runbookVersion, 0)
}

// RunbookRun is one carrying-out of one version of one procedure.
type RunbookRun struct {
	ID          string `json:"id"`
	RunbookID   string `json:"runbookId"`
	RunbookName string `json:"runbookName"`
	// RunbookVersion and StepsFingerprint are what was shown when the run was
	// asked for. An approval binds to both: a version that only counts writes
	// cannot catch a procedure edited back to a shape it already had.
	RunbookVersion   int    `json:"runbookVersion"`
	StepsFingerprint string `json:"stepsFingerprint"`
	// Steps is the procedure as it stood, copied into the run. A run outlives
	// the runbook it ran, and must say what it actually did.
	Procedure []RunbookStep `json:"procedure"`
	TargetIDs []string      `json:"targetIds"`
	// GroupID is the protection group this run is a failover, failback or
	// planned switch of, empty for a run that is about one service on one
	// node. The group's steps -- the evidence recheck, the standby's position,
	// the traffic switch and the service proof -- read it, and a run carrying
	// one of those and naming no group is refused before it starts.
	GroupID string `json:"groupId,omitempty"`
	// FenceRequired is every node that could still be writing the group's
	// data, pinned when the run was asked for. Nothing in this run may promote
	// a cluster, add a service address or move traffic until each of them has
	// been fenced by proof or attested by two people. It is on the run rather
	// than worked out as the run goes, because the group's membership can
	// change between the declaration and the last step.
	FenceRequired []string `json:"fenceRequired,omitempty"`
	// DeclarationID is the declaration that authorised this run. A failover
	// has one; nothing else does.
	DeclarationID string `json:"declarationId,omitempty"`
	// Drill marks a run of a practice declaration. Every screen, message and
	// record says so, and it is on the run itself so that no reader has to
	// resolve the declaration to find out.
	Drill bool `json:"drill,omitempty"`
	// Kind is which of the three this is: PlanFailover, PlanPlannedSwitch or
	// PlanFailback. Empty on a run that is not a group's at all.
	//
	// It is stored rather than read back off the procedure's name, which is
	// what this used to do. A name is a thing a person types and a copy of a
	// procedure keeps, so "Failback of the ledger, second attempt" read as a
	// failover and the record said so; and readiness, which has to know
	// whether the way back was ever taken, cannot be asked to tell a failback
	// from a failover by its title.
	Kind string `json:"kind,omitempty"`
	// Target is what the group had signed up to when this run was created, so
	// that a report of it read next year holds it to those figures. Nil on a
	// run that is not a group's, and on one from before the copy was kept.
	Target             *RecoveryTarget  `json:"target,omitempty"`
	TargetsFingerprint string           `json:"targetsFingerprint"`
	Status             string           `json:"status"`
	Cursor             int              `json:"cursor"`
	Steps              []RunbookRunStep `json:"steps"`
	// FactsAfter is, per node, the instant an action of this run last finished
	// there, on the server's clock. A condition about that node is read only
	// from a reading collected after it: a recovery is judged on what the node
	// says once the action is done, never on what it said before. It only ever
	// moves forward, and is persisted with the run so a restart keeps it.
	FactsAfter map[string]time.Time `json:"factsAfter,omitempty"`
	// Subject is the service a recovery run is about and what was wrong with
	// it when the run was asked for. A run outlives the reading it was started
	// from, and a record that cannot say what was wrong is not a record. Nil
	// on a run that is not about one service.
	Subject     *RunSubject `json:"subject,omitempty"`
	RequestedBy string      `json:"requestedBy"`
	Reason      string      `json:"reason"`
	// CustomerDataBasis is what the person asking recorded about why this
	// procedure may restore a copy of real customer data onto a host, where
	// the group it is about follows a profile that speaks about customer
	// information in a test. It is kept verbatim and never read: see
	// dr_drill_customer_data.go for why this product does not decide the
	// question it asks.
	CustomerDataBasis string `json:"customerDataBasis,omitempty"`
	// StoppedBy and StopReason record who pressed stop, and what was left
	// behind, which is what the screen shows afterwards.
	StoppedBy  string     `json:"stoppedBy,omitempty"`
	StopReason string     `json:"stopReason,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// DeadlineAt is when the whole run runs out of time.
	DeadlineAt *time.Time `json:"deadlineAt,omitempty"`
}

// RunSubject is what a recovery run is about. Everything in it is read once,
// when the run is asked for, and never again: the record has to say what was
// decided on, not what is true now.
type RunSubject struct {
	NodeID  string `json:"nodeId"`
	Service string `json:"service"`
	// Diagnosis is the verdict and its evidence as they stood when the run was
	// asked for.
	Diagnosis ServiceDiagnosisResult `json:"diagnosis"`
	// AllowList is what the host said about restarting this service.
	AllowList ServiceAllowance `json:"allowList"`
	// Database is the extra care a database needs, present only for a service
	// known to run one.
	Database *DatabaseCaution `json:"database,omitempty"`
	// WatchSeconds is the watch the procedure was built with.
	WatchSeconds int `json:"watchSeconds"`
}

// AllowedServicesSetting is the agent's own environment variable, named in
// every refusal and on every screen so the answer to "how do I allow this" is
// never a search. The server only ever reads it.
const AllowedServicesSetting = "KLOUDVIEW_ALLOWED_SERVICES"

// ServiceAllowance is whether this host's agent will restart this service. The
// server reads it and never changes it: there is no path in this product that
// writes an agent's allow list, which is what makes the list a limit rather
// than a setting.
type ServiceAllowance struct {
	// Known is false when the agent did not report its allow list at all,
	// which is an older agent. Unknown is not "no": a run is not refused for
	// it, the proposal says the answer is unknown, and the restart fails on
	// the agent's own check if it turns out not to be allowed.
	Known   bool     `json:"known"`
	Allowed bool     `json:"allowed"`
	Setting string   `json:"setting"`
	Current []string `json:"current"`
	// Change is the exact line to put in the agent's environment file to allow
	// it, with the names that are already there kept. Empty when it is
	// already allowed, or when nobody said what is allowed.
	Change string `json:"change,omitempty"`
}

// DatabaseCaution is what is known, and what is not, about a service that runs
// a database. Restarting a standby, a server in recovery, or one member of a
// protection group can make a failure worse, and this product cannot read any
// of those three today: Unknowns says so in so many words, rather than leaving
// an operator to read silence as safety.
type DatabaseCaution struct {
	Program              string   `json:"program"`
	DataPaths            []string `json:"dataPaths"`
	DataDirectoryUnknown bool     `json:"dataDirectoryUnknown"`
	// SiteRole is the role of the site this node is in: primary, recovery, or
	// empty when the node is in no site. A node in a recovery site is where
	// services are meant to come back, which is a reason to look harder before
	// restarting one.
	SiteRole string `json:"siteRole"`
	// Confirmed is whether an operator has confirmed this service.
	Confirmed bool `json:"confirmed"`
	// Unknowns is what the product does not read, in plain words.
	Unknowns []string `json:"unknowns"`
}

// DatabaseUnknowns is the closed list of what this product cannot read about a
// database, each in the words an operator reads. It is a function rather than a
// variable so no caller can edit the list it was given.
func DatabaseUnknowns() []string {
	return []string{
		"standby: whether this server is a replica of another one is not read, and restarting a replica can leave it behind",
		"in-recovery: whether this server is replaying its log is not read, and restarting a server mid-recovery can lengthen the outage",
		"protection-group: whether this server is one member of a cluster or protection group is not read, and restarting one member can fail the group over",
	}
}

// RunbookApproval is one person's decision on one run, bound to the exact
// version of the procedure and the exact targets that were shown.
type RunbookApproval struct {
	ID        string `json:"id"`
	RunID     string `json:"runId"`
	StepIndex int    `json:"stepIndex"`
	// What was on the screen when the approval was asked for.
	RunbookVersion     int    `json:"runbookVersion"`
	StepsFingerprint   string `json:"stepsFingerprint"`
	TargetsFingerprint string `json:"targetsFingerprint"`
	RequestedBy        string `json:"requestedBy"`
	ApprovedBy         string `json:"approvedBy,omitempty"`
	// Reason is why the approver approved, which the record keeps beside who.
	Reason    string     `json:"reason,omitempty"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

// Approval statuses.
const (
	ApprovalPending = "pending"
	ApprovalGranted = "granted"
	ApprovalExpired = "expired"
	// ApprovalStale marks an approval whose procedure or targets changed under
	// it. It is never granted; a fresh one is asked for.
	ApprovalStale = "stale"
)

// RunbookTimelineEvent is one line of a run's record. The sequence is the
// order the server wrote it in, so a reader can tell two events apart that
// share a timestamp.
type RunbookTimelineEvent struct {
	RunID     string `json:"runId"`
	Sequence  int    `json:"sequence"`
	At        time.Time
	Event     string `json:"event"`
	StepIndex int    `json:"stepIndex"`
	Actor     string `json:"actor,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
}

// MarshalJSON writes At in RFC3339 with its own key, so the record reads the
// same in JSON as in the CSV beside it.
func (e RunbookTimelineEvent) MarshalJSON() ([]byte, error) {
	type alias RunbookTimelineEvent
	return json.Marshal(struct {
		At string `json:"at"`
		alias
	}{At: e.At.UTC().Format(time.RFC3339), alias: alias(e)})
}

// ---- fingerprints and keys ----

// StepsFingerprint is what the procedure looked like. It covers the steps
// only: a renamed runbook is the same procedure, and an approval that went
// stale over a description would ask a person again for nothing.
func StepsFingerprint(steps []RunbookStep) string {
	body, _ := json.Marshal(steps)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:8])
}

// TargetsFingerprint is the exact set of targets that were shown, in a fixed
// order so the same set always reads the same.
func TargetsFingerprint(targetIDs []string) string {
	sorted := slices.Clone(targetIDs)
	slices.Sort(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// StepIdempotencyKey names one step of one run for all time. The run id, the
// step index and the procedure version are all persisted, so the key is the
// same after a restart and the same on a retry: that is what lets the agent
// refuse a repeat and answer with the result it already has.
//
// A rerun is the one thing that earns a new key. A person who has looked at
// the host and says the step did not take effect is asking for the action to
// really happen, and the agent answers a key it has already seen from its
// ledger instead of acting. The attempt count goes into the key, so each rerun
// is a key of its own and every one of them is still fixed by the run, the
// step and the version: the key is the same after a restart, which is what
// stops a restart from being a rerun.
//
// Attempt 0 is the key as it was before reruns existed, byte for byte, so a
// run that started before this change keeps the keys its agent already holds.
func StepIdempotencyKey(runID string, stepIndex, runbookVersion, attempt int) string {
	seed := fmt.Sprintf("%s/%d/%d", runID, stepIndex, runbookVersion)
	if attempt > 0 {
		seed = fmt.Sprintf("%s/rerun-%d", seed, attempt)
	}
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:16])
}

// RunLifetimeCap is the longest a run may be given, counted from when it
// started, whatever anybody extends it by. Past its time limit a procedure is
// no longer the thing that will fix the incident, and a person who keeps
// extending it is holding a node hostage to a plan that is not working; the
// cap is where that stops being their decision. Four hours is twice the
// longest incident the run limit itself allows for.
const RunLifetimeCap = 4 * time.Hour

// ApprovalMatches reports whether an approval still speaks for the run in
// front of it, and why not when it does not. An approval binds to the version
// and the targets that were shown; if either changed, a person is asked again.
func ApprovalMatches(approval RunbookApproval, run RunbookRun) error {
	if approval.RunID != run.ID {
		return fmt.Errorf("the approval is for another execution")
	}
	if approval.RunbookVersion != run.RunbookVersion {
		return fmt.Errorf("the procedure is now version %d; the approval was given for version %d", run.RunbookVersion, approval.RunbookVersion)
	}
	if approval.StepsFingerprint != run.StepsFingerprint {
		return fmt.Errorf("the procedure changed since it was approved")
	}
	if approval.TargetsFingerprint != run.TargetsFingerprint {
		return fmt.Errorf("the targets changed since they were approved")
	}
	return nil
}

// ApprovalUsable reports whether an approval may still be acted on.
func ApprovalUsable(approval RunbookApproval, now time.Time) error {
	if approval.Status != ApprovalPending {
		return fmt.Errorf("the approval is already %s", approval.Status)
	}
	if !now.Before(approval.ExpiresAt) {
		return fmt.Errorf("the approval expired at %s", approval.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return nil
}

// ---- step sequencing ----

// StepIndexByName finds a step by the name a branch points at.
func StepIndexByName(steps []RunbookStep, name string) (int, bool) {
	for index, step := range steps {
		if step.Name == name {
			return index, true
		}
	}
	return 0, false
}

// NextStep is the step the run moves to after the one at from, and whether the
// procedure is finished. A branch may only point forward, so a procedure
// always ends.
func NextStep(steps []RunbookStep, from int, outcome string) (int, bool) {
	if from < 0 || from >= len(steps) {
		return 0, true
	}
	step := steps[from]
	if RunStepKind(step) == RunStepBranch && step.Branch != nil {
		if target := branchTarget(*step.Branch, outcome); target != "" {
			if index, ok := StepIndexByName(steps, target); ok && index > from {
				return index, false
			}
		}
	}
	if from+1 >= len(steps) {
		return 0, true
	}
	return from + 1, false
}

func branchTarget(branch RunbookBranch, outcome string) string {
	switch outcome {
	case ConditionTrue:
		return branch.OnTrue
	case ConditionFalse:
		return branch.OnFalse
	default:
		return branch.OnUnknown
	}
}

// SkippedBetween lists the steps a forward branch jumps over, so the record
// says they did not run rather than leaving them looking pending for ever.
func SkippedBetween(from, to int) []int {
	skipped := []int{}
	for index := from + 1; index < to; index++ {
		skipped = append(skipped, index)
	}
	return skipped
}

// ---- limits ----

// RunLimits are the bounds the engine holds an execution to. A refusal names
// the one it hit.
type RunLimits struct {
	// RunsPerTarget is how many executions may touch one node at once. Two
	// procedures on one node write over each other's work, so this is one and
	// is not configurable.
	RunsPerTarget int
	// ActionsPerTargetPerHour caps repeats of the same action on the same
	// node. More than a few restarts an hour is a crash loop, not a recovery,
	// and the operator should be looking rather than the engine trying again.
	ActionsPerTargetPerHour int
	// ParallelRuns bounds the engine's own load on one database, and what one
	// operator can follow at once.
	ParallelRuns int
	// StepTimeout is how long one step may take. The longest agent action has
	// a thirty second timeout on the host; this covers a slow host and the
	// time the agent takes to claim the work.
	StepTimeout time.Duration
	// RunTimeout is how long a whole execution may take. A procedure that has
	// not finished in an hour needs a person, not more waiting.
	RunTimeout time.Duration
	// ApprovalValidity is how long an approval speaks for. Long enough to
	// find a second approver, short enough that the fleet that was shown is
	// still the fleet.
	ApprovalValidity time.Duration
}

// DefaultRunLimits are the defaults every bound takes when nothing overrides
// it.
func DefaultRunLimits() RunLimits {
	return RunLimits{
		RunsPerTarget:           1,
		ActionsPerTargetPerHour: 4,
		ParallelRuns:            8,
		StepTimeout:             300 * time.Second,
		RunTimeout:              3600 * time.Second,
		ApprovalValidity:        900 * time.Second,
	}
}

// Limit names, used in refusals and in the dry run so an operator reads the
// same word on the screen as in the message.
const (
	LimitRunsPerTarget    = "runs_per_target"
	LimitActionsPerHour   = "actions_per_target_per_hour"
	LimitParallelRuns     = "parallel_runs"
	LimitStepTimeout      = "step_timeout"
	LimitRunTimeout       = "run_timeout"
	LimitApprovalValidity = "approval_validity"
	// LimitUnfencedWrite is a procedure that could let the recovery side write
	// without a fence being certain before it. See failover_safety.go.
	LimitUnfencedWrite = "unfenced_write"
	// LimitUnapprovedChange is a procedure that could fence, promote, move an
	// address or move traffic with nobody having approved it.
	LimitUnapprovedChange = "unapproved_change"
	// LimitStepTarget is a step naming a node this run does not carry.
	LimitStepTarget = "step_target"
	// LimitGroupStep is a step that reads a protection group in a run that
	// names none.
	LimitGroupStep = "group_step"
	// LimitLivePrimaryStop is a step that would stop a protection group's live
	// primary from a run that is not that group's own. See stop_ownership.go.
	LimitLivePrimaryStop = "live_primary_stop"
)

// StepDeadline is when a step runs out of time: its own limit where it names
// one, the engine's otherwise, and never past the end of the run.
func StepDeadline(step RunbookStep, started time.Time, limits RunLimits, runDeadline *time.Time) time.Time {
	window := limits.StepTimeout
	if step.TimeoutSeconds > 0 {
		window = time.Duration(step.TimeoutSeconds) * time.Second
	}
	deadline := started.Add(window)
	if runDeadline != nil && runDeadline.Before(deadline) {
		return *runDeadline
	}
	return deadline
}
