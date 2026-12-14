package api

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// evaluateVMStateRules checks the guests on an agent's hypervisor against the
// vm-state rules: a guest the host stopped (domain.ObserveVM's Fault) for the
// rule's duration raises an alert, and one its owner shut down does not. It
// runs where service rules do, on inventory and on heartbeat, so a duration
// runs out on time.
//
// The inventory says which guests exist; the state is read from the resource,
// which the VM metric path updates every tick, so a crash is seen within a
// tick rather than at the next five-minute inventory. A guest that is gone
// from the inventory resolves its alert: an undefined guest is not a stopped
// one. A hypervisor whose agent is offline is left alone, as for service rules.
func (s *Server) evaluateVMStateRules(agentID string, now time.Time) {
	rules := slices.DeleteFunc(s.store.ListAlertRules(), func(rule domain.AlertRule) bool {
		return !rule.Enabled || rule.Kind != domain.RuleKindVMState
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
	rows, ok := inventory.Data["vms"].([]any)
	if !ok {
		return
	}
	type guest struct{ id, name, state, reason string }
	guests := make([]guest, 0, len(rows))
	present := make(map[string]bool, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			continue
		}
		g := guest{id: stableID(string(domain.ResourceVM), inventory.NodeID+"-"+name), name: name}
		g.state, _ = row["state"].(string)
		g.reason, _ = row["stateReason"].(string)
		if resource, found := s.store.Resource(g.id); found && resource.Attributes["state"] != "" {
			g.state, g.reason = resource.Attributes["state"], resource.Attributes["stateReason"]
		}
		guests = append(guests, g)
		present[g.id] = true
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	for _, rule := range rules {
		for _, g := range guests {
			if !s.store.ResourceMatchesScope(g.id, rule.ScopePath, rule.Selector) || s.alertSilenced(g.id, now) {
				continue
			}
			summary := vmStateSummary(g.name, g.state, g.reason)
			s.observeCondition(rule, g.id, "", domain.ObserveVM(g.state, g.reason).Fault, summary, now)
		}
		s.forgetVanishedGuests(rule, agentID, present, now)
	}
}

// forgetVanishedGuests resolves a rule's conditions on guests this agent no
// longer reports. A guest whose resource is already pruned is treated as this
// agent's: it was undefined, wherever it ran.
//
// An empty list is libvirt failing to answer at least as often as a host with
// every guest undefined, and trusting it would resolve every alert on the host
// and fire them again at the next full list. So with no guests reported, only
// a guest whose resource is gone resolves.
func (s *Server) forgetVanishedGuests(rule domain.AlertRule, agentID string, present map[string]bool, now time.Time) {
	prefix := rule.ID + ":"
	for key := range s.breaches {
		resourceID, found := strings.CutPrefix(key, prefix)
		if !found || present[resourceID] {
			continue
		}
		if resource, exists := s.store.Resource(resourceID); exists && (resource.AgentID != agentID || len(present) == 0) {
			continue
		}
		s.observeCondition(rule, resourceID, "", false, "", now)
	}
}

// vmStateSummary is the alert's one line: "web-01 is shut off (crashed)".
func vmStateSummary(name, state, reason string) string {
	if reason == "" || reason == "unknown" {
		return fmt.Sprintf("%s is %s", name, state)
	}
	return fmt.Sprintf("%s is %s (%s)", name, state, reason)
}
