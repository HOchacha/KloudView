package api

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// reportedUnit is one row of the agent's systemctl list-units report.
type reportedUnit struct {
	load, active, sub string
}

// reportedUnits reads the service list from an inventory, keyed by unit name.
// An inventory without one says nothing about services: an older agent, or a
// host where systemctl could not be read. That is unknown, not every unit
// gone, so the second result is false.
func reportedUnits(data map[string]any) (map[string]reportedUnit, bool) {
	rows, _ := data["services"].([]any)
	units := make(map[string]reportedUnit, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			continue
		}
		load, _ := row["load"].(string)
		active, _ := row["active"].(string)
		sub, _ := row["sub"].(string)
		units[name] = reportedUnit{load: load, active: active, sub: sub}
	}
	return units, len(units) > 0
}

// serviceSummary says what a unit is doing, adding systemd's own words where
// they say more than the state: "inactive (activating/auto-restart)".
func serviceSummary(name string, unit reportedUnit, present bool) (domain.ServiceState, string) {
	state := domain.ServiceAbsent
	if present {
		state = domain.ObserveService(unit.load, unit.active)
	}
	detail := []string{}
	if state != domain.ServiceAbsent && unit.active != string(state) {
		detail = append(detail, unit.active)
	}
	if state != domain.ServiceAbsent && unit.sub != "" && unit.sub != unit.active {
		detail = append(detail, unit.sub)
	}
	if len(detail) == 0 {
		return state, fmt.Sprintf("%s is %s", name, state)
	}
	return state, fmt.Sprintf("%s is %s (%s)", name, state, strings.Join(detail, "/"))
}

// evaluateServiceRules checks the units service rules watch against the
// agent's latest inventory. It runs when an inventory arrives, which is when a
// state can change, and on every heartbeat, which is when a duration can run
// out: inventory comes every five minutes, so a 1m rule would otherwise wait
// for the next one. A node whose agent is offline is left alone; its own
// offline alert says more than a stale service list can.
func (s *Server) evaluateServiceRules(agentID string, now time.Time) {
	rules := slices.DeleteFunc(s.store.ListAlertRules(), func(rule domain.AlertRule) bool {
		return !rule.Enabled || !rule.IsService()
	})
	if len(rules) == 0 {
		return
	}
	agent, ok := s.store.Agent(agentID)
	if !ok || !agentOnline(agent, now) {
		return
	}
	inventory, ok := s.store.Inventory(agentID)
	if !ok {
		return
	}
	units, ok := reportedUnits(inventory.Data)
	if !ok {
		return
	}
	nodeID := inventory.NodeID
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if s.alertSilenced(nodeID, now) {
		return
	}
	for _, rule := range rules {
		if !s.store.ResourceMatchesScope(nodeID, rule.ScopePath, rule.Selector) {
			continue
		}
		for _, watched := range rule.Units {
			name := domain.ServiceUnitName(watched)
			unit, present := units[name]
			state, summary := serviceSummary(name, unit, present)
			s.observeCondition(rule, nodeID, name, state != domain.ServiceActive, summary, now)
		}
	}
}

// reportedServices are the units the caller's nodes listed in their latest
// inventory, without the .service suffix, so the rule form can offer
// cloudstack-management rather than make the operator spell it.
func (s *Server) reportedServices(r *http.Request) []string {
	names := map[string]bool{}
	for _, inventory := range s.store.Inventories() {
		if !s.authorizeResourceTarget(r, "resources", "read", inventory.NodeID) {
			continue
		}
		units, _ := reportedUnits(inventory.Data)
		for name, unit := range units {
			if unit.load != "not-found" {
				names[strings.TrimSuffix(name, ".service")] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}
