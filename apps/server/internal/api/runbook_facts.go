package api

import (
	"strconv"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// runFacts answers a procedure's conditions from what the product already
// observes. It is the only way the engine learns anything about a node: a
// condition cannot ask for a reading nobody collects, and every answer carries
// the moment it was observed so the engine can refuse an old one.
//
// A node's services and its listening sockets come from the one inventory the
// agent last sent, which is held by agent id rather than by node id, so each
// read resolves the node's agent first.
type runFacts struct {
	server *Server
}

// inventoryFor is the node's latest inventory and when it was observed.
func (f runFacts) inventoryFor(nodeID string) (domain.AgentInventory, bool) {
	resource, ok := f.server.store.Resource(nodeID)
	if !ok || resource.AgentID == "" {
		return domain.AgentInventory{}, false
	}
	inventory, ok := f.server.store.Inventory(resource.AgentID)
	if !ok || inventory.Data == nil {
		return domain.AgentInventory{}, false
	}
	return inventory, true
}

// ServiceState is the state the node last reported for a unit. A unit that is
// not in a list the node did report is absent, which is a fact; a node that
// reported no list at all answers nothing, which is not.
func (f runFacts) ServiceState(nodeID, unit string) (domain.ServiceState, time.Time, bool) {
	inventory, ok := f.inventoryFor(nodeID)
	if !ok {
		return "", time.Time{}, false
	}
	rows, ok := reportedRows(inventory.Data, "services")
	if !ok {
		return "", time.Time{}, false
	}
	for _, row := range rows {
		if domain.ServiceUnitName(stringField(row, "name")) != unit {
			continue
		}
		state := observeServiceState(row)
		// A row the node would not grade is not an answer. Reading it as
		// inactive would let a verify step pass on a service nobody checked.
		if state == domain.ServiceStateUnknown {
			return "", time.Time{}, false
		}
		return state, inventory.ObservedAt, true
	}
	return domain.ServiceAbsent, inventory.ObservedAt, true
}

// PortListening is whether the node last reported something listening on a
// port. A truncated list cannot say a port is closed, only that it was not in
// the part that fitted, so a port missing from a truncated list is no answer.
func (f runFacts) PortListening(nodeID string, port int) (bool, time.Time, bool) {
	inventory, ok := f.inventoryFor(nodeID)
	if !ok {
		return false, time.Time{}, false
	}
	listeners, truncated, ok := reportedListeners(inventory.Data)
	if !ok {
		return false, time.Time{}, false
	}
	for _, listener := range listeners {
		if listener.port == port {
			return true, inventory.ObservedAt, true
		}
	}
	if truncated {
		return false, time.Time{}, false
	}
	return false, inventory.ObservedAt, true
}

// MetricValue is the node's latest reading of a catalog name. A name the
// catalog does not hold is refused here rather than read as zero.
func (f runFacts) MetricValue(nodeID, metric string) (float64, time.Time, bool) {
	if _, ok := domain.LookupMetric(metric); !ok {
		return 0, time.Time{}, false
	}
	sample, ok := f.server.store.LatestMetric(nodeID)
	if !ok {
		return 0, time.Time{}, false
	}
	value, ok := sample.Value(metric)
	if !ok {
		return 0, time.Time{}, false
	}
	return value, sample.Timestamp, true
}

// AgentLastSeen is when the node's agent last reported. The engine compares it
// against the same window the rest of the product calls online.
func (f runFacts) AgentLastSeen(nodeID string) (time.Time, bool) {
	resource, ok := f.server.store.Resource(nodeID)
	if !ok || resource.AgentID == "" {
		return time.Time{}, false
	}
	agent, ok := f.server.store.Agent(resource.AgentID)
	if !ok || agent.LastSeenAt.IsZero() {
		return time.Time{}, false
	}
	return agent.LastSeenAt, true
}

// conditionWords says what a condition would check, in the plain words the dry
// run and the step list both show. It names no reading, so it is safe to show
// to anyone who may read the procedure.
func conditionWords(condition *domain.RunCondition) string {
	if condition == nil {
		return "the previous step's result"
	}
	switch condition.Fact {
	case domain.FactServiceState:
		return describeCheck(condition.Negate, domain.ServiceUnitName(condition.Unit)+" is "+condition.Expect)
	case domain.FactPortListening:
		return describeCheck(condition.Negate, "port "+strconv.Itoa(condition.Port)+" is listening")
	case domain.FactMetricThreshold:
		return describeCheck(condition.Negate, condition.Metric+" is "+condition.Compare+" "+strconv.FormatFloat(condition.Threshold, 'f', -1, 64))
	case domain.FactAgentOnline:
		return describeCheck(condition.Negate, "the agent is reporting")
	default:
		return "nothing the engine reads"
	}
}

func describeCheck(negate bool, words string) string {
	if negate {
		return "not: " + words
	}
	return words
}
