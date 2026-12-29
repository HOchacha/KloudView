package api

import (
	"log/slog"
	"sync"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A node whose clock is off has its samples refused, when the clock runs
// ahead, or drawn at the wrong time, when it runs behind, and nothing on the
// node says why. The server measures each agent's clock against its own from
// the samples it receives and shows the agent as skewed past the tolerance
// the validation already holds samples to.
//
// A sample's time minus the moment it arrived is the clock's offset, less the
// delay in between. A sample the agent kept through an outage and resends
// arrives long after it was taken and would read as a clock far behind. The
// agent sends each tick's live requests before any kept one, so the largest
// offset seen within a window is a live sample's: that is the one kept, and a
// smaller one replaces it only once it has aged out of the window.

// clockWindow is how long the largest offset stands. It spans several agent
// ticks, so each window holds a live sample.
const clockWindow = time.Minute

type clockReading struct {
	offset     time.Duration
	observedAt time.Time
}

func (reading clockReading) skewed() bool {
	return reading.offset > domain.ClockSkewTolerance || reading.offset < -domain.ClockSkewTolerance
}

type agentClocks struct {
	mu       sync.Mutex
	readings map[string]clockReading
}

// observe takes a sample's time from agentID that arrived at received. A
// sample without a time is stamped by the server and says nothing about the
// node's clock.
func (clocks *agentClocks) observe(agentID string, sampled, received time.Time) {
	if sampled.IsZero() {
		return
	}
	next := clockReading{offset: sampled.Sub(received), observedAt: received}
	clocks.mu.Lock()
	defer clocks.mu.Unlock()
	previous, known := clocks.readings[agentID]
	if known && next.offset < previous.offset && received.Sub(previous.observedAt) < clockWindow {
		return
	}
	if clocks.readings == nil {
		clocks.readings = map[string]clockReading{}
	}
	clocks.readings[agentID] = next
	switch {
	case next.skewed() && !previous.skewed():
		slog.Warn("node clock is off from the server's; its samples are refused or misplaced", "agent", agentID, "offset", next.offset.Round(time.Second), "tolerance", domain.ClockSkewTolerance)
	case !next.skewed() && previous.skewed():
		slog.Info("node clock is back within tolerance of the server's", "agent", agentID, "offset", next.offset.Round(time.Second))
	}
}

func (clocks *agentClocks) reading(agentID string) (clockReading, bool) {
	clocks.mu.Lock()
	defer clocks.mu.Unlock()
	reading, ok := clocks.readings[agentID]
	return reading, ok
}

// agentView is an agent as the API lists it: what the store keeps, and the
// clock offset last measured, positive when the node runs ahead.
type agentView struct {
	domain.Agent
	ClockOffsetSeconds *float64 `json:"clockOffsetSeconds,omitempty"`
	ClockSkewed        bool     `json:"clockSkewed,omitempty"`
}

func (s *Server) agentView(agent domain.Agent) agentView {
	view := agentView{Agent: agent}
	if reading, ok := s.clocks.reading(agent.ID); ok {
		seconds := reading.offset.Round(time.Second).Seconds()
		view.ClockOffsetSeconds, view.ClockSkewed = &seconds, reading.skewed()
	}
	return view
}
