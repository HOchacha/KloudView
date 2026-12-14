package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func pingRule(name, metric, probe, selector string) string {
	if selector == "" {
		selector = "{}"
	}
	return fmt.Sprintf(`{"name":%q,"kind":"metric","metric":%q,"operator":">","threshold":20,"duration":"3m","severity":"warning","enabled":true,"selector":%s,"probe":%s}`, name, metric, selector, probe)
}

// probes2 is an inventory's probes section from an agent that probes.
func probes2(version, ping string) string {
	return fmt.Sprintf(`"probes":{"configSchema":2,"configVersion":%q,"configError":"","ping":%s}`, version, ping)
}

// A ping reading needs a probe named as it is, the gateway only as gw, and
// a target that is one IPv4 address; no other rule takes a probe.
func TestAPingRuleNeedsAProbeOfItsName(t *testing.T) {
	f := newServiceFixture(t)
	for body, why := range map[string]string{
		pingRule("a", "ping_loss_core1", "null", ""):                                                                                 "no probe",
		pingRule("a", "ping_loss_core1", `{"name":"core2","address":"10.0.0.1"}`, ""):                                                "another name",
		pingRule("a", "ping_loss_core1", `{"name":"core1","address":"core1.example"}`, ""):                                           "a hostname",
		pingRule("a", "ping_loss_core1", `{"name":"core1","address":"10.0.0.0/24"}`, ""):                                             "a range",
		pingRule("a", "ping_loss_core1", `{"name":"core1","address":"224.0.0.1"}`, ""):                                               "multicast",
		pingRule("a", "ping_loss_core1", `{"name":"core1","address":"::1"}`, ""):                                                     "IPv6",
		pingRule("a", "ping_loss_gw", `{"name":"gw","address":"10.0.0.1"}`, ""):                                                      "gw by address",
		pingRule("a", "ping_loss_router", `{"name":"router","gateway":true}`, ""):                                                    "a gateway not named gw",
		pingRule("a", "cpu", `{"name":"cpu","address":"10.0.0.1"}`, ""):                                                              "a probe on cpu",
		`{"name":"a","kind":"mount","mounts":["/x"],"duration":"0s","severity":"warning","probe":{"name":"x","address":"10.0.0.1"}}`: "a probe on a mount rule",
	} {
		if got := f.call(http.MethodPost, "/api/v1/alert-rules", body); got.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", why, got.Code, got.Body.String())
		}
	}
	f.rule(pingRule("Gateway loss", "ping_loss_gw", `{"name":"gw","gateway":true}`, ""))
	f.rule(pingRule("Core loss", "ping_loss_core1", `{"name":"core1","address":"10.0.0.1"}`, ""))
	f.rule(pingRule("Core RTT", "ping_rtt_core1", `{"name":"core1","address":"10.0.0.1"}`, ""))
}

// One name is one target: a rule naming a known target with another
// address is refused, saying nothing of the rule or address that has it.
func TestAProbeNameKeepsOneAddressAndTheRefusalLeaksNothing(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(pingRule("Secret site uplink", "ping_loss_core1", `{"name":"core1","address":"10.9.8.7"}`, `{"site":"secret"}`))
	got := f.call(http.MethodPost, "/api/v1/alert-rules", pingRule("Mine", "ping_rtt_core1", `{"name":"core1","address":"10.0.0.1"}`, ""))
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "probe_conflict") {
		t.Fatalf("conflict = %d %s", got.Code, got.Body.String())
	}
	for _, leak := range []string{"10.9.8.7", "Secret", "secret", "alert-rule-"} {
		if strings.Contains(got.Body.String(), leak) {
			t.Fatalf("refusal %s reveals %q", got.Body.String(), leak)
		}
	}
}

// The fleet probes at most 32 addresses and a node at most 8 targets; the
// refusal names no other rule's address.
func TestProbeCapsHoldForTheFleetAndForANode(t *testing.T) {
	f := newServiceFixture(t)
	for i := range 32 {
		f.rule(pingRule(fmt.Sprintf("r%d", i), fmt.Sprintf("ping_loss_t%d", i), fmt.Sprintf(`{"name":"t%d","address":"10.1.0.%d"}`, i, i+1), fmt.Sprintf(`{"rack":"r%d"}`, i)))
	}
	got := f.call(http.MethodPost, "/api/v1/alert-rules", pingRule("one more", "ping_loss_extra", `{"name":"extra","address":"10.2.0.1"}`, `{"rack":"r0"}`))
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "collection_limit") || strings.Contains(got.Body.String(), "10.1.0.") {
		t.Fatalf("33rd address = %d %s", got.Code, got.Body.String())
	}
	// Reusing an address the fleet already probes adds none.
	f.rule(pingRule("same target", "ping_rtt_t0", `{"name":"t0","address":"10.1.0.1"}`, ""))

	n := newServiceFixture(t)
	for i := range 8 {
		n.rule(pingRule(fmt.Sprintf("r%d", i), fmt.Sprintf("ping_loss_t%d", i), fmt.Sprintf(`{"name":"t%d","address":"10.1.0.%d"}`, i, i+1), ""))
	}
	got = n.call(http.MethodPost, "/api/v1/alert-rules", pingRule("ninth", "ping_loss_t9", `{"name":"t9","address":"10.1.0.99"}`, ""))
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "more than 8 targets") {
		t.Fatalf("ninth target on a node = %d %s", got.Code, got.Body.String())
	}
}

// A node is sent only its own rules' targets, and an agent that reads
// schema 1 is sent no ping at all and its ping rules say it needs updating.
func TestPingTargetsReachOnlyTheirNodesAndAgentsThatProbe(t *testing.T) {
	f := newServiceFixture(t)
	other := f.enrol("node-02")
	for node, site := range map[string]string{f.agent.Agent.NodeID: "a", other.Agent.NodeID: "b"} {
		resource, _ := f.memory.Resource(node)
		resource.Tags = map[string]string{"site": site}
		f.memory.UpsertResource(resource)
	}
	f.rule(pingRule("A uplink", "ping_loss_upa", `{"name":"upa","address":"10.0.0.1"}`, `{"site":"a"}`))
	f.rule(pingRule("B uplink", "ping_loss_upb", `{"name":"upb","address":"10.0.0.2"}`, `{"site":"b"}`))
	f.inventory(probes2("", `{"state":"idle"}`))
	f.inventoryAs(other, probes("", ""))

	beat := f.beat()
	if beat.Config.Ping == nil || len(beat.Config.Ping.Targets) != 1 || beat.Config.Ping.Targets[0].Name != "upa" || beat.Config.Ping.IntervalSeconds != 60 {
		t.Fatalf("node A was sent %s", beat.raw["config"])
	}
	if strings.Contains(string(beat.raw["config"]), "10.0.0.2") {
		t.Fatalf("node A was sent node B's target: %s", beat.raw["config"])
	}
	old := f.beatAs(other, "node-02")
	if old.Config == nil || old.Config.Schema != 1 || strings.Contains(string(old.raw["config"]), "ping") {
		t.Fatalf("a schema 1 agent was sent %s", old.raw["config"])
	}
	rows := f.call(http.MethodGet, "/api/v1/resources/"+other.Agent.NodeID+"/watches", "").Body.String()
	if !strings.Contains(rows, `"metric":"ping_loss_upb"`) || !strings.Contains(rows, `"reason":"agent-update"`) {
		t.Fatalf("watches on the schema 1 node = %s", rows)
	}
}

// When the kernel refuses the agent ICMP, the node's ping rules read as
// unreadable with the agent's reason, and nothing fires.
func TestADeniedNodeShowsItsPingRulesUnreadable(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(pingRule("Gateway loss", "ping_loss_gw", `{"name":"gw","gateway":true}`, ""))
	f.inventory(probes2("", `{"state":"idle"}`))
	version := f.beat().ConfigVersion
	f.inventory(probes2(version, `{"state":"denied","reason":"net.ipv4.ping_group_range is \"1 0\"; agent gid 998 is outside it"}`))

	var body struct {
		Items []struct{ Metric, State, Summary string }
	}
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "").Body.Bytes(), &body)
	if len(body.Items) != 1 || body.Items[0].State != "unreadable" || body.Items[0].Summary != `ping_loss_gw has no reading: net.ipv4.ping_group_range is "1 0"; agent gid 998 is outside it` {
		t.Fatalf("watches = %+v", body.Items)
	}

	f.inventory(probes2(version, `{"state":"ok"}`))
	if rows := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "").Body.String(); strings.Contains(rows, "ping_loss_gw") {
		t.Fatalf("a probing node still lists the rule: %s", rows)
	}
}

// The rule-change history records a probe's target like any other field.
func TestARulesProbeIsInItsChangeHistory(t *testing.T) {
	f := newServiceFixture(t)
	created := f.call(http.MethodPost, "/api/v1/alert-rules", pingRule("Core loss", "ping_loss_core1", `{"name":"core1","address":"10.0.0.1"}`, ""))
	var rule struct{ ID string }
	_ = json.Unmarshal(created.Body.Bytes(), &rule)
	if got := f.call(http.MethodPut, "/api/v1/alert-rules/"+rule.ID, pingRule("Core loss", "ping_loss_core1", `{"name":"core1","address":"10.0.0.9"}`, "")); got.Code != http.StatusOK {
		t.Fatalf("update = %d %s", got.Code, got.Body.String())
	}
	history := f.call(http.MethodGet, "/api/v1/alert-rules/"+rule.ID+"/history", "").Body.String()
	if !strings.Contains(history, `"field":"probe"`) || !strings.Contains(history, "10.0.0.1") || !strings.Contains(history, "10.0.0.9") {
		t.Fatalf("history = %s, want the probe's address before and after", history)
	}
}
