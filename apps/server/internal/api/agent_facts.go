package api

import (
	"net/http"
	"sync"
	"time"
)

// What the server can prove about when a node's reports were collected.
//
// A recovery is judged on what the node says after the action, so the engine
// has to tell a reading taken after an action from one taken before it. Neither
// side's wall clock settles that. An inventory is stamped when it arrives, and
// arriving after an action is not the same as having been collected after one:
// a node can start collecting before the action finishes and send the result
// afterwards. The node's own clock cannot be used either, because it is the
// node's, and the whole product already treats a node clock as something to be
// measured rather than trusted.
//
// Causality settles it. The server mints a token from its own clock and sends
// it on every heartbeat. A node cannot echo a token it has not been given, so a
// report tagged with the token minted at T was collected after T, whatever
// either clock reads. The agent binds the token to a report when it collects
// it, not when it sends it, so a report held in the spool through an outage
// still says when it was taken.
//
// These proofs live in memory, beside the clock-skew readings, and a restart
// loses them: a reading then counts as unproven until the next tagged report,
// which is one agent tick away. That is the safe direction, because an unproven
// reading is never read as a fact about what an action did.

// factsTokenHeader carries the token a report was collected under. A header
// rather than a field, so the stored inventory document stays the node's own
// account of itself and a metric sample stays the five readings and their
// names.
const factsTokenHeader = "X-KloudView-Facts-Token"

// mintFactsToken is the token sent with a heartbeat: the server's clock, in the
// one format the rest of the product writes times in. The agent treats it as
// opaque and echoes it back.
func mintFactsToken(now time.Time) string {
	return now.UTC().Format(time.RFC3339Nano)
}

// collectedAfter reads the token a report carries. The answer is never later
// than the moment the report arrived, so a token from a confused agent can
// still only claim what the server itself has seen pass. Zero means nothing
// proves anything, which is the answer for a report with no token at all.
func collectedAfter(r *http.Request, arrived time.Time) time.Time {
	raw := r.Header.Get(factsTokenHeader)
	if raw == "" {
		return time.Time{}
	}
	minted, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	if minted.After(arrived) {
		return arrived
	}
	return minted.UTC()
}

// factProof is what is known about one report. of identifies the report, so the
// proof is never read against a later report that carried no token.
type factProof struct {
	of    time.Time
	after time.Time
}

// metricProof adds what a metric report did not carry, and when it arrived. A
// sample is stamped by the node's own clock, so the moment it arrived is the
// only time the server may measure its age against; the node's stamp is kept as
// what the node said about itself and nothing more.
//
// cpu, memory and disk have a field each and a field nobody sent holds Go's
// zero, which is a real reading: 0% cpu. Only the handler that read the body
// knows which it was, so it says so here.
type metricProof struct {
	factProof
	arrived time.Time
	absent  []string
}

// agentFacts is the server's memory of all of the above.
type agentFacts struct {
	mu sync.Mutex
	// inventory is by agent id, which is how an inventory is held.
	inventory map[string]factProof
	// metrics is by resource id, for the nodes that report samples. It grows
	// with the fleet and with nothing else.
	metrics map[string]metricProof
	// owed names the agents asked for a fresh inventory because an action has
	// just touched them. The five-minute inventory cadence is no use to a
	// recovery, so the next heartbeat tells them to collect now.
	owed map[string]time.Time
}

// observeInventory records what arrived from an agent.
func (f *agentFacts) observeInventory(agentID string, proof factProof) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inventory == nil {
		f.inventory = map[string]factProof{}
	}
	f.inventory[agentID] = proof
	// The ask is answered only by a reading collected after it was made. An
	// inventory that arrives in the meantime -- the one the agent collects as
	// it starts, or the one already on its way when the action finished --
	// describes the host before the action, so the node is still owed one.
	if asked, owed := f.owed[agentID]; owed && !proof.after.IsZero() && !proof.after.Before(asked) {
		delete(f.owed, agentID)
	}
}

// inventoryCollectedAfter is the instant this agent's inventory is known to
// have been collected after, or zero.
func (f *agentFacts) inventoryCollectedAfter(agentID string, observedAt time.Time) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	proof, ok := f.inventory[agentID]
	if !ok || !proof.of.Equal(observedAt) {
		return time.Time{}
	}
	return proof.after
}

// observeMetric records what arrived in one metric report.
func (f *agentFacts) observeMetric(resourceID string, proof metricProof) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.metrics == nil {
		f.metrics = map[string]metricProof{}
	}
	f.metrics[resourceID] = proof
}

// metricReading answers what is known about a resource's latest sample: when it
// arrived, what it is known to have been collected after, and whether the
// report carried the named reading at all.
//
// A sample the server has no note of is one it did not take in itself: one
// loaded from the history at startup. Its readings are read as they are, and
// the only time it carries is the node's own stamp, which is why the engine
// refuses a stamp from the future.
func (f *agentFacts) metricReading(resourceID string, timestamp time.Time, name string) (metricProof, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	proof, ok := f.metrics[resourceID]
	if !ok || !proof.of.Equal(timestamp) {
		return metricProof{}, false, true
	}
	for _, absent := range proof.absent {
		if absent == name {
			return proof, true, false
		}
	}
	return proof, true, true
}

// askForInventory marks an agent as owing a reading taken after the instant
// given, because an action has just finished on its node. A later ask does not
// move the instant back: the earliest unanswered one is what is owed.
func (f *agentFacts) askForInventory(agentID string, after time.Time) {
	if agentID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owed == nil {
		f.owed = map[string]time.Time{}
	}
	if held, owed := f.owed[agentID]; !owed || after.Before(held) {
		f.owed[agentID] = after
	}
}

// inventoryOwed reports whether the next heartbeat should tell this agent to
// collect now.
func (f *agentFacts) inventoryOwed(agentID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, owed := f.owed[agentID]
	return owed
}
