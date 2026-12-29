package domain

import (
	"strings"
	"testing"
	"time"
)

// service_active_for is how a procedure proves a service stayed up rather than
// started and died again. Everything below reads it the way a step does.

// upSince answers the engine with one unit's active state and the instant the
// node's own clock says it entered active.
type upSince struct {
	active bool
	since  time.Time
	at     FactTime
	ok     bool
}

func (u upSince) ServiceState(string, string) (ServiceState, FactTime, bool) {
	state := ServiceInactive
	if u.active {
		state = ServiceActive
	}
	return state, u.at, u.ok
}
func (u upSince) PortListening(string, int) (bool, FactTime, bool)     { return false, FactTime{}, false }
func (u upSince) MetricValue(string, string) (float64, FactTime, bool) { return 0, FactTime{}, false }
func (u upSince) AgentLastSeen(string) (FactTime, bool)                { return u.at, u.ok }
func (u upSince) ServiceActiveSince(string, string) (bool, time.Time, FactTime, bool) {
	return u.active, u.since, u.at, u.ok
}

func activeFor(now time.Time, facts upSince, forSeconds int) ConditionResult {
	return EvaluateCondition(
		RunCondition{Fact: FactServiceActiveFor, Unit: "nginx", ForSeconds: forSeconds},
		ConditionReading{Target: "node-01", Now: now, Facts: facts},
	)
}

func TestAServiceThatHasBeenUpLongEnoughHoldsTheWatch(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	result := activeFor(now, upSince{
		active: true, since: now.Add(-90 * time.Second), ok: true,
		at: FactTime{At: now.Add(-5 * time.Second), CollectedAfter: now.Add(-5 * time.Second)},
	}, 60)
	if result.Outcome != ConditionTrue {
		t.Fatalf("a service up for 85s does not hold a 60s watch: %s %s", result.Outcome, result.Evidence)
	}
	// The span is measured against a time the node's own clock gave, and the
	// words have to say so: nobody reading the record should think the server
	// timed it.
	if !strings.Contains(strings.ToLower(result.Evidence), "node") {
		t.Errorf("the evidence does not say whose clock measured the span: %q", result.Evidence)
	}
}

// A service that bounced has a newer activeEnterAt, so the condition goes
// false, the wait runs out and the run hands over. This is the whole point.
func TestAServiceThatStartedAndDiedAgainDoesNotHoldTheWatch(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	result := activeFor(now, upSince{
		active: true, since: now.Add(-4 * time.Second), ok: true,
		at: FactTime{At: now.Add(-time.Second), CollectedAfter: now.Add(-time.Second)},
	}, 60)
	if result.Outcome != ConditionFalse {
		t.Fatalf("a service up for 3s held a 60s watch: %s %s", result.Outcome, result.Evidence)
	}
	if !strings.Contains(result.Evidence, "60") {
		t.Errorf("the evidence does not say how long the step wants: %q", result.Evidence)
	}
}

// Finding 5: a failed unit keeps the ActiveEnterTimestamp of its last
// successful start, so the stamp alone never means "active now".
func TestAFailedUnitWithAnOldActiveStampDoesNotHoldTheWatch(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	result := activeFor(now, upSince{
		active: false, since: now.Add(-2 * time.Hour), ok: true,
		at: FactTime{At: now.Add(-5 * time.Second), CollectedAfter: now.Add(-5 * time.Second)},
	}, 60)
	if result.Outcome != ConditionFalse {
		t.Fatalf("a unit that is not active held the watch on an old stamp: %s %s", result.Outcome, result.Evidence)
	}
	if !strings.Contains(strings.ToLower(result.Evidence), "not active") {
		t.Errorf("the evidence does not say what it is instead: %q", result.Evidence)
	}
}

// A unit the node reported no timestamp for is unknown, never true: a span
// nobody measured is not a span that held.
func TestNoTimestampIsUnknownAndNeverTrue(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	result := activeFor(now, upSince{active: true, ok: false}, 60)
	if result.Outcome != ConditionUnknown {
		t.Fatalf("a watch with nothing to measure is %s", result.Outcome)
	}
}

// The fact goes through the same gate as every other: a reading collected
// before the action says nothing about what the action did.
func TestTheWatchRefusesAReadingTakenBeforeTheAction(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	action := now.Add(-10 * time.Second)
	result := EvaluateCondition(
		RunCondition{Fact: FactServiceActiveFor, Unit: "nginx", ForSeconds: 60},
		ConditionReading{
			Target: "node-01", Now: now, FreshAfter: map[string]time.Time{"node-01": action},
			Facts: upSince{active: true, since: now.Add(-time.Hour), ok: true,
				at: FactTime{At: now.Add(-time.Second), CollectedAfter: action.Add(-time.Second)}},
		},
	)
	if result.Outcome != ConditionUnknown || !result.Pending {
		t.Fatalf("a reading from before the action was read as proof: %s %s", result.Outcome, result.Evidence)
	}
}

func TestAWatchWithNoLengthTakesTheDefault(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	short := activeFor(now, upSince{active: true, since: now.Add(-30 * time.Second), ok: true,
		at: FactTime{At: now, CollectedAfter: now}}, 0)
	if short.Outcome != ConditionFalse {
		t.Fatalf("30s held a watch with no length, so the default of %ds was not taken: %s", DefaultServiceWatchSeconds, short.Evidence)
	}
	long := activeFor(now, upSince{active: true, since: now.Add(-2 * time.Minute), ok: true,
		at: FactTime{At: now, CollectedAfter: now}}, 0)
	if long.Outcome != ConditionTrue {
		t.Fatalf("two minutes did not hold a watch with no length: %s", long.Evidence)
	}
}
