package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The server tells each agent what to collect for its rules through the
// heartbeat response: configVersion on every beat, and the document itself
// only while the agent's inventory reports another version. An agent that
// reports no configSchema, 0.1.0 and older, gets neither.

// reportedAgentConfig is what the agent's inventory says of its config:
// probes.configSchema, the newest document it reads (0 for an agent that
// takes none), the version it applied, and why it refused the last one.
type reportedAgentConfig struct {
	schema       int
	version, err string
}

func readReportedAgentConfig(data map[string]any) reportedAgentConfig {
	probes, _ := data["probes"].(map[string]any)
	reported := reportedAgentConfig{}
	switch schema := probes["configSchema"].(type) {
	case json.Number:
		n, _ := schema.Int64()
		reported.schema = int(n)
	case float64:
		reported.schema = int(schema)
	}
	reported.version, _ = probes["configVersion"].(string)
	reported.err, _ = probes["configError"].(string)
	return reported
}

// nodeAgentConfig is the document a node's agent is given in a schema,
// from the enabled rules that apply to the node, judged as rule evaluation
// judges them.
func (s *Server) nodeAgentConfig(nodeID string, schema int) domain.AgentConfig {
	rules := slices.DeleteFunc(s.store.ListAlertRules(), func(rule domain.AlertRule) bool {
		return !rule.Enabled || !s.store.ResourceMatchesScope(nodeID, rule.ScopePath, rule.Selector)
	})
	return domain.BuildAgentConfig(schema, rules)
}

// configResendAfter spaces out a document the agent refused: until a rule
// changes it, sending it again on every beat only gets it refused again.
const configResendAfter = time.Minute

type sentAgentConfig struct {
	version string
	at      time.Time
}

// agentConfigSent remembers, per agent, the last document sent and when.
type agentConfigSent struct {
	mu   sync.Mutex
	sent map[string]sentAgentConfig
}

// heartbeatConfig is what the heartbeat response carries for an agent: the
// current version, and the document while the agent has not applied it. A
// document the agent refused goes again at most once per configResendAfter.
func (s *Server) heartbeatConfig(agent domain.Agent, now time.Time) (string, *domain.AgentConfig) {
	inventory, _ := s.store.Inventory(agent.ID)
	reported := readReportedAgentConfig(inventory.Data)
	if reported.schema < 1 {
		return "", nil
	}
	config := s.nodeAgentConfig(agent.NodeID, reported.schema)
	if reported.version == config.Version {
		return config.Version, nil
	}
	s.configSent.mu.Lock()
	defer s.configSent.mu.Unlock()
	if s.configSent.sent == nil {
		s.configSent.sent = map[string]sentAgentConfig{}
	}
	last := s.configSent.sent[agent.ID]
	if reported.err != "" && last.version == config.Version && now.Sub(last.at) < configResendAfter {
		return config.Version, nil
	}
	s.configSent.sent[agent.ID] = sentAgentConfig{version: config.Version, at: now}
	return config.Version, &config
}

// Why a node lacks what its agent was to collect, as a watch row's reason.
const (
	reasonNotCollected   = "not-collected"
	reasonAgentUpdate    = "agent-update"
	reasonConfigPending  = "config-pending"
	reasonConfigRejected = "config-rejected"
)

// explainNotCollected refines a target the inventory lacks with what the
// agent says of its config: too old to take one in the schema the target
// needs, not yet on the current version, or refusing it. subject names the
// target in the summary.
func (s *Server) explainNotCollected(seen watchObservation, subject string, schema int, nodeID string, data map[string]any) watchObservation {
	reported := readReportedAgentConfig(data)
	switch {
	case reported.schema < schema:
		seen.Reason, seen.Summary = reasonAgentUpdate, subject+": the agent does not take this collection config; update it"
	case reported.version == s.nodeAgentConfig(nodeID, reported.schema).Version:
	case reported.err != "":
		seen.Reason, seen.Summary = reasonConfigRejected, subject+": the agent rejected its collection config: "+reported.err
	default:
		seen.Reason, seen.Summary = reasonConfigPending, subject+": waiting for the agent to apply its collection config"
	}
	return seen
}

// pingSchema is the first config schema that carries ping targets.
const pingSchema = 2

// reportedPing is what the inventory says of the agent's probing: its
// state, ok, denied or idle, why it is denied, and each reading that cannot
// arrive with the reason.
type reportedPing struct {
	state, reason string
	unavailable   map[string]string
}

func readReportedPing(data map[string]any) reportedPing {
	probes, _ := data["probes"].(map[string]any)
	ping, _ := probes["ping"].(map[string]any)
	out := reportedPing{unavailable: map[string]string{}}
	out.state, _ = ping["state"].(string)
	out.reason, _ = ping["reason"].(string)
	rows, _ := reportedRows(probes, "unavailable")
	for _, row := range rows {
		reading, _ := row["reading"].(string)
		reason, _ := row["reason"].(string)
		out.unavailable[reading] = reason
	}
	return out
}

// pingWatch is a ping rule's row on a node when its reading cannot arrive:
// unknown while the agent has not taken the target, unreadable when the
// kernel refuses it ICMP or the target cannot be resolved. A rule whose
// readings can arrive has no row, as other metric rules have none.
func (s *Server) pingWatch(rule domain.AlertRule, nodeID string, data map[string]any) (watchObservation, bool) {
	seen := watchObservation{Target: rule.Probe.Name, State: watchUnknown, Reason: reasonNotCollected}
	if seen = s.explainNotCollected(seen, rule.Metric, pingSchema, nodeID, data); seen.Reason != reasonNotCollected {
		return seen, true
	}
	ping := readReportedPing(data)
	if ping.state == "denied" {
		return watchObservation{Target: rule.Probe.Name, State: "unreadable", Summary: rule.Metric + " has no reading: " + ping.reason}, true
	}
	if reason, found := ping.unavailable[rule.Metric]; found {
		return watchObservation{Target: rule.Probe.Name, State: "unreadable", Summary: rule.Metric + " has no reading: " + reason}, true
	}
	return watchObservation{}, false
}

// withRule is the rule set after a write of rule: it replaces the rule with
// its ID, or joins the set.
func withRule(rules []domain.AlertRule, rule domain.AlertRule) []domain.AlertRule {
	out := slices.DeleteFunc(slices.Clone(rules), func(stored domain.AlertRule) bool { return stored.ID == rule.ID })
	return append(out, rule)
}

// checkCollectionLimits refuses a rule set that would give some node more
// than its agent takes, give one probe name two targets, or probe more
// addresses than the fleet allows. Only a rule that asks the agent for something can
// push a node over, so other writes skip the check. The error names nothing
// from another rule.
func (s *Server) checkCollectionLimits(rules []domain.AlertRule, written domain.AlertRule) error {
	if written.Probe != nil {
		if err := domain.CheckProbes(rules, written); err != nil {
			return fmt.Errorf("%w; nothing was saved", err)
		}
	}
	if len(written.Sysctls) == 0 && written.Probe == nil || !written.Enabled {
		return nil
	}
	for _, resource := range s.store.ListLiveResources() {
		if resource.Type != domain.ResourceNode {
			continue
		}
		applies := slices.DeleteFunc(slices.Clone(rules), func(rule domain.AlertRule) bool {
			return !rule.Enabled || !s.store.ResourceMatchesScope(resource.ID, rule.ScopePath, rule.Selector)
		})
		if err := domain.CheckAgentConfig(domain.BuildAgentConfig(domain.AgentConfigSchema, applies)); err != nil {
			return fmt.Errorf("%w; nothing was saved", err)
		}
	}
	return nil
}

// writeCollectionError answers a write checkCollectionLimits refused.
func writeCollectionError(w http.ResponseWriter, err error) {
	code := "collection_limit"
	if errors.Is(err, domain.ErrProbeConflict) {
		code = "probe_conflict"
	}
	writeError(w, http.StatusBadRequest, code, err.Error())
}
