package api

import (
	"math"
	"net/http"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Per-domain samples, derived by the agent each tick from the raw counters
// libvirt reports and posted here, as container readings are. Inventory facts
// arrive on the five-minute cycle and carry no rate.

// vmMetricsRequest carries one reading per domain. The agent sends domain
// names; the resource ID is derived here the same way reconcileInventory
// derives it when it creates the resource.
type vmMetricsRequest struct {
	NodeID    string    `json:"nodeId"`
	Timestamp time.Time `json:"timestamp"`
	Items     []struct {
		Name             string  `json:"name"`
		State            string  `json:"state"`
		StateReason      string  `json:"stateReason"`
		VCPUs            int     `json:"vcpus"`
		CPUPercent       float64 `json:"cpuPercent"`
		MemoryBytes      uint64  `json:"memoryBytes"`
		MemoryLimitBytes uint64  `json:"memoryLimitBytes"`
		MemoryPercent    float64 `json:"memoryPercent"`
		HostMemoryBytes  uint64  `json:"hostMemoryBytes"`
		DiskReadBytes    uint64  `json:"diskReadBytes"`
		DiskWriteBytes   uint64  `json:"diskWriteBytes"`
		NetworkRxRate    float64 `json:"networkRxRate"`
		NetworkTxRate    float64 `json:"networkTxRate"`
	} `json:"items"`
}

func (s *Server) ingestVMMetrics(w http.ResponseWriter, r *http.Request) {
	var request vmMetricsRequest
	if err := readJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	agentID := r.PathValue("id")
	node, ok := s.store.Resource(request.NodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "resource_not_found", "node is not registered")
		return
	}
	if node.AgentID != agentID {
		writeError(w, http.StatusForbidden, "resource_ownership_mismatch", "node is managed by another agent")
		return
	}
	s.clocks.observe(agentID, request.Timestamp, time.Now().UTC())
	timestamp := request.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}
	accepted := 0
	for _, item := range request.Items {
		if item.Name == "" {
			continue
		}
		resourceID := stableID(string(domain.ResourceVM), request.NodeID+"-"+item.Name)
		resource, found := s.store.Resource(resourceID)
		// A domain the inventory has not reported yet has no resource to
		// attach a sample to; the next inventory creates it.
		if !found || resource.AgentID != agentID {
			continue
		}
		// CPU and memory are shares of what the guest was given. Disk stays an
		// attribute: libvirt counts bytes moved, which is not a share of
		// capacity, and the host's own disk total is not this guest's.
		sample := domain.MetricSample{
			ResourceID: resourceID,
			Timestamp:  timestamp,
			CPU:        clampPercent(item.CPUPercent),
			Memory:     clampPercent(item.MemoryPercent),
		}
		sample.NetworkRx, sample.NetworkTx = s.vmNetworkCounters(resourceID, timestamp, item.NetworkRxRate, item.NetworkTxRate)
		if err := validateMetricSample(sample, time.Now().UTC()); err != nil {
			continue
		}
		s.recordSample(sample)
		if resource.Attributes == nil {
			resource.Attributes = map[string]string{}
		}
		setAttribute(resource.Attributes, "memoryUsedBytes", item.MemoryBytes)
		setAttribute(resource.Attributes, "memoryBytes", item.MemoryLimitBytes)
		setAttribute(resource.Attributes, "hostMemoryBytes", item.HostMemoryBytes)
		setAttribute(resource.Attributes, "diskReadBytes", item.DiskReadBytes)
		setAttribute(resource.Attributes, "diskWriteBytes", item.DiskWriteBytes)
		setAttribute(resource.Attributes, "vcpus", uint64(max(item.VCPUs, 0)))
		// The state arrives every tick and inventory every five minutes, so
		// the grade follows the state here or a crashed guest would read
		// healthy for up to five minutes.
		if item.State != "" {
			resource.Attributes["state"] = item.State
			if item.StateReason != "" {
				resource.Attributes["stateReason"] = item.StateReason
			} else {
				delete(resource.Attributes, "stateReason")
			}
			resource.Health = domain.ObserveVM(item.State, item.StateReason).Health
		}
		s.store.UpsertResource(resource)
		accepted++
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": accepted})
}

// vmNetworkCounters turns the rates libvirt's agent reports into the
// cumulative counters every other resource's network is stored as.
//
// Each sample's counter is the previous one plus the rate times the time
// since, so the rate read back from two samples is the rate that was sent.
// Storing the rate in the counter field instead, as before, made the console
// and the fleet total read the change in rate as traffic: a guest pushing a
// steady 100 MB/s read as idle, and one slowing down read as nothing at all.
//
// The previous sample is the one just before this one in time, not the newest
// held: a sample an agent resends after an outage lands between two it
// already has, and counting on from the newest would put the whole outage's
// traffic into one interval.
func (s *Server) vmNetworkCounters(resourceID string, at time.Time, rxRate, txRate float64) (uint64, uint64) {
	previous, ok := s.store.MetricBefore(resourceID, at)
	if !ok {
		return 0, 0
	}
	seconds := at.Sub(previous.Timestamp).Seconds()
	return advanceCounter(previous.NetworkRx, rxRate, seconds), advanceCounter(previous.NetworkTx, txRate, seconds)
}

// maxVMNetworkRate is the most a guest is believed to move, in bytes/s:
// about 8 Tbit/s, beyond any NIC a guest is given. A reading above it is a
// broken or hostile agent, and is held at it so one sample cannot wrap the
// counter or put a guest at the top of every ranking.
const maxVMNetworkRate = 1e12

// advanceCounter adds rate x seconds to a counter, the rate first made sane:
// not a number or negative counts as nothing, too large as the ceiling. The
// counter saturates rather than wrapping.
func advanceCounter(counter uint64, rate, seconds float64) uint64 {
	if math.IsNaN(rate) || rate <= 0 {
		return counter
	}
	rate = min(rate, maxVMNetworkRate)
	delta := rate * seconds
	if delta >= float64(math.MaxUint64-counter) {
		return math.MaxUint64
	}
	return counter + uint64(delta)
}
