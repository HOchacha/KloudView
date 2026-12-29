package api

import (
	"strconv"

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

// inventoryTime is when the node's inventory was recorded, and what is known
// about when the node started collecting it.
func (f runFacts) inventoryTime(inventory domain.AgentInventory) domain.FactTime {
	return domain.FactTime{
		At:             inventory.ObservedAt,
		CollectedAfter: f.server.facts.inventoryCollectedAfter(inventory.AgentID, inventory.ObservedAt),
	}
}

// ServiceState is the state the node last reported for a unit. A unit that is
// not in a list the node did report is absent, which is a fact; a node that
// reported no list at all answers nothing, which is not.
func (f runFacts) ServiceState(nodeID, unit string) (domain.ServiceState, domain.FactTime, bool) {
	inventory, ok := f.inventoryFor(nodeID)
	if !ok {
		return "", domain.FactTime{}, false
	}
	rows, ok := reportedRows(inventory.Data, "services")
	if !ok {
		return "", domain.FactTime{}, false
	}
	for _, row := range rows {
		if domain.ServiceUnitName(stringField(row, "name")) != unit {
			continue
		}
		state := observeServiceState(row)
		// A row the node would not grade is not an answer. Reading it as
		// inactive would let a verify step pass on a service nobody checked.
		if state == domain.ServiceStateUnknown {
			return "", domain.FactTime{}, false
		}
		return state, f.inventoryTime(inventory), true
	}
	return domain.ServiceAbsent, f.inventoryTime(inventory), true
}

// ServiceActiveSince is whether the node last reported the unit active, when
// its own clock says it entered active, and how far that clock was last
// measured from this server's.
//
// The state and the stamp are read together on purpose: a failed unit keeps the
// ActiveEnterTimestamp of its last successful start, measured on a real host, so
// the stamp on its own never means "active now" and a check that read it alone
// would pass on a service that had already died again.
//
// The offset comes with them because the span the engine measures crosses the
// two clocks, and a node whose clock has drifted backwards makes that span look
// longer than it was. It is the offset the product already measures from metric
// sample timestamps, so a node that sends samples carries one and nothing new
// has to be collected for the watch.
//
// ok is false when the node reported no state the engine may read. A unit the
// node reported without a timestamp answers with the state and a zero instant,
// which the engine reads as unknown rather than as a span of no length.
func (f runFacts) ServiceActiveSince(nodeID, unit string) (domain.NodeUptime, domain.FactTime, bool) {
	inventory, ok := f.inventoryFor(nodeID)
	if !ok {
		return domain.NodeUptime{}, domain.FactTime{}, false
	}
	rows, ok := reportedRows(inventory.Data, "services")
	if !ok {
		return domain.NodeUptime{}, domain.FactTime{}, false
	}
	uptime := domain.NodeUptime{}
	if resource, found := f.server.store.Resource(nodeID); found {
		if reading, measured := f.server.clocks.reading(resource.AgentID); measured {
			uptime.Offset, uptime.OffsetKnown = reading.offset, true
		}
	}
	for _, row := range rows {
		if domain.ServiceUnitName(stringField(row, "name")) != unit {
			continue
		}
		state := observeServiceState(row)
		if state == domain.ServiceStateUnknown {
			return domain.NodeUptime{}, domain.FactTime{}, false
		}
		uptime.Active = state == domain.ServiceActive
		if stamp := readNodeStamp(row, "activeEnterAt"); stamp != nil {
			uptime.Since = *stamp
		}
		return uptime, f.inventoryTime(inventory), true
	}
	// The node has a list and this unit is not in it, so it is not active. A
	// unit nobody has is not a unit that stayed up.
	return uptime, f.inventoryTime(inventory), true
}

// PortListening is whether the node last reported something listening on a
// port. A truncated list cannot say a port is closed, only that it was not in
// the part that fitted, so a port missing from a truncated list is no answer.
func (f runFacts) PortListening(nodeID string, port int) (bool, domain.FactTime, bool) {
	inventory, ok := f.inventoryFor(nodeID)
	if !ok {
		return false, domain.FactTime{}, false
	}
	listeners, truncated, ok := reportedListeners(inventory.Data)
	if !ok {
		return false, domain.FactTime{}, false
	}
	for _, listener := range listeners {
		if listener.port == port {
			return true, f.inventoryTime(inventory), true
		}
	}
	if truncated {
		return false, domain.FactTime{}, false
	}
	return false, f.inventoryTime(inventory), true
}

// MetricValue is the node's latest reading of a catalog name. A name the
// catalog does not hold is refused here rather than read as zero, and so is one
// the node's report did not carry: cpu, memory and disk have a field each and
// an absent field holds a reading of zero, which a procedure would act on.
func (f runFacts) MetricValue(nodeID, metric string) (float64, domain.FactTime, bool) {
	if _, ok := domain.LookupMetric(metric); !ok {
		return 0, domain.FactTime{}, false
	}
	sample, ok := f.server.store.LatestMetric(nodeID)
	if !ok {
		return 0, domain.FactTime{}, false
	}
	value, ok := sample.Value(metric)
	if !ok {
		return 0, domain.FactTime{}, false
	}
	proof, known, reported := f.server.facts.metricReading(nodeID, sample.Timestamp, metric)
	if !reported {
		return 0, domain.FactTime{}, false
	}
	if !known {
		// A sample the server did not take in itself, loaded from the history
		// at startup. The node's own stamp is the only time it has, which the
		// engine reads as far as it can and no further.
		return value, domain.FactTime{At: sample.Timestamp}, true
	}
	// The sample's own timestamp is the node's clock. The age of a reading is
	// measured from the moment it reached the server, which is the one clock
	// the engine may compare with its own.
	return value, domain.FactTime{At: proof.arrived, CollectedAfter: proof.after}, true
}

// AgentLastSeen is when the node's agent last reported. The engine compares it
// against the same window the rest of the product calls online. A heartbeat is
// the server's own observation, so it needs no token to prove when it happened.
func (f runFacts) AgentLastSeen(nodeID string) (domain.FactTime, bool) {
	resource, ok := f.server.store.Resource(nodeID)
	if !ok || resource.AgentID == "" {
		return domain.FactTime{}, false
	}
	agent, ok := f.server.store.Agent(resource.AgentID)
	if !ok || agent.LastSeenAt.IsZero() {
		return domain.FactTime{}, false
	}
	return domain.FactTime{At: agent.LastSeenAt, CollectedAfter: agent.LastSeenAt}, true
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
	case domain.FactServiceActiveFor:
		seconds := condition.ForSeconds
		if seconds <= 0 {
			seconds = domain.DefaultServiceWatchSeconds
		}
		return describeCheck(condition.Negate,
			domain.ServiceUnitName(condition.Unit)+" has been active for "+strconv.Itoa(seconds)+"s")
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
