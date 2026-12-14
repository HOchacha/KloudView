package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// configBeat is what a heartbeat response says of collection config.
type configBeat struct {
	ConfigVersion string              `json:"configVersion"`
	Config        *domain.AgentConfig `json:"config"`
	raw           map[string]json.RawMessage
}

func (f *serviceFixture) beatAs(agent enrollResponse, hostname string) configBeat {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/heartbeat",
		strings.NewReader(`{"nodeId":"`+agent.Agent.NodeID+`","hostname":"`+hostname+`","version":"0.2.0","protocolVersion":"1"}`))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("heartbeat = %d %s", recorder.Code, recorder.Body.String())
	}
	var beat configBeat
	if err := json.Unmarshal(recorder.Body.Bytes(), &beat); err != nil {
		f.t.Fatal(err)
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &beat.raw)
	return beat
}

func (f *serviceFixture) beat() configBeat { return f.beatAs(f.agent, "node-01") }

// probes is an inventory's probes section from an agent that reads schema 1
// and has applied version, refusing the last document with configError.
func probes(version, configError string) string {
	return fmt.Sprintf(`"probes":{"configSchema":1,"configVersion":%q,"configError":%q}`, version, configError)
}

// The document goes out while the agent reports another version, and only
// the version once it reports this one.
func TestTheConfigIsSentUntilTheAgentReportsItsVersion(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(swappinessRule)
	f.inventory(probes("", ""))

	beat := f.beat()
	if beat.Config == nil || beat.Config.Version != beat.ConfigVersion || strings.Join(beat.Config.Sysctl.Keys, ",") != "net.ipv4.tcp_rmem,vm.swappiness" {
		t.Fatalf("first beat = %s, want both keys under the current version", beat.raw["config"])
	}
	if again := f.beat(); again.Config == nil {
		t.Fatal("the agent has not reported the version, yet the config was not sent again")
	}

	f.inventory(probes(beat.ConfigVersion, "") + "," + sysctls(`{"key":"vm.swappiness","value":"10"}`))
	applied := f.beat()
	if applied.ConfigVersion != beat.ConfigVersion || applied.raw["config"] != nil {
		t.Fatalf("beat after the agent applied it = %+v, want the version alone", applied.raw)
	}

	f.rule(`{"name":"Forwarding","kind":"sysctl","sysctls":[{"key":"net.ipv4.ip_forward","expected":"0"}],"duration":"0s","severity":"warning","enabled":true}`)
	changed := f.beat()
	if changed.Config == nil || changed.ConfigVersion == beat.ConfigVersion || len(changed.Config.Sysctl.Keys) != 3 {
		t.Fatalf("beat after a new rule = %s, want a new version with three keys", changed.raw["config"])
	}
}

// An agent older than the channel states no schema: it is sent nothing, and
// its sysctl rules say it needs updating rather than that nothing came.
func TestAnAgentWithoutAConfigSchemaIsSentNoConfig(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(swappinessRule)
	f.inventory(`"processes":[]`)

	beat := f.beat()
	if beat.raw["config"] != nil || beat.raw["configVersion"] != nil {
		t.Fatalf("beat = %+v, want no config fields for a 0.1.0 agent", beat.raw)
	}
	rows := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "").Body.String()
	if strings.Count(rows, `"state":"unknown"`) != 2 || strings.Count(rows, `"reason":"agent-update"`) != 2 {
		t.Fatalf("watches = %s, want both keys unknown for an agent update", rows)
	}
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("raised %+v", got)
	}
}

// A node is sent only what the rules that apply to it ask: a rule scoped to
// another node's labels gives it nothing.
func TestANodeIsSentOnlyTheKeysOfRulesThatApplyToIt(t *testing.T) {
	f := newServiceFixture(t)
	other := f.enrol("node-02")
	for agent, site := range map[string]string{f.agent.Agent.NodeID: "a", other.Agent.NodeID: "b"} {
		resource, _ := f.memory.Resource(agent)
		resource.Tags = map[string]string{"site": site}
		f.memory.UpsertResource(resource)
	}
	f.rule(`{"name":"Site A","kind":"sysctl","sysctls":[{"key":"vm.swappiness","expected":"10"}],"selector":{"site":"a"},"duration":"0s","severity":"warning","enabled":true}`)
	f.rule(`{"name":"Site B","kind":"sysctl","sysctls":[{"key":"net.ipv4.ip_forward","expected":"1"}],"selector":{"site":"b"},"duration":"0s","severity":"warning","enabled":true}`)
	f.inventory(probes("", ""))
	f.inventoryAs(other, probes("", ""))

	if got := f.beat().Config.Sysctl.Keys; strings.Join(got, ",") != "vm.swappiness" {
		t.Fatalf("node A was sent %v", got)
	}
	if got := f.beatAs(other, "node-02").Config.Sysctl.Keys; strings.Join(got, ",") != "net.ipv4.ip_forward" {
		t.Fatalf("node B was sent %v", got)
	}
}

// A refused document is sent again at most once a minute for the same
// version, and at once when a rule changes it.
func TestARefusedConfigIsResentAtMostOnceAMinute(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(swappinessRule)
	f.inventory(probes("", ""))
	first := f.beat()
	f.inventory(probes("", "config names a kernel parameter this agent does not read"))

	if again := f.beat(); again.raw["config"] != nil || again.ConfigVersion != first.ConfigVersion {
		t.Fatalf("beat right after a refusal = %+v, want the version alone", again.raw)
	}
	agent, _ := f.memory.Agent(f.agent.Agent.ID)
	if _, config := f.server.heartbeatConfig(agent, time.Now().Add(61*time.Second)); config == nil {
		t.Fatal("a minute after the refusal, the config was not sent again")
	}
	rows := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "").Body.String()
	if !strings.Contains(rows, `"reason":"config-rejected"`) || !strings.Contains(rows, "does not read") {
		t.Fatalf("watches = %s, want the refusal shown", rows)
	}

	f.rule(`{"name":"Forwarding","kind":"sysctl","sysctls":[{"key":"net.ipv4.ip_forward","expected":"0"}],"duration":"0s","severity":"warning","enabled":true}`)
	if changed := f.beat(); changed.Config == nil {
		t.Fatal("a rule changed the config, yet it waited out the refusal")
	}
}

// A rule that would ask a node for more than 128 kernel parameters is
// refused, saying so without naming another rule's keys.
func TestARuleThatWouldAskANodeForTooManyKeysIsRefused(t *testing.T) {
	f := newServiceFixture(t)
	rule := func(prefix string) string {
		targets := []string{}
		for i := range 32 {
			targets = append(targets, fmt.Sprintf(`{"key":"net.%s.k%d","expected":"1"}`, prefix, i))
		}
		return `{"name":"` + prefix + `","kind":"sysctl","sysctls":[` + strings.Join(targets, ",") + `],"duration":"0s","severity":"warning","enabled":true}`
	}
	for _, prefix := range []string{"hidden", "b", "c", "d"} {
		f.rule(rule(prefix))
	}
	got := f.call(http.MethodPost, "/api/v1/alert-rules", rule("e"))
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "collection_limit") || strings.Contains(got.Body.String(), "hidden") {
		t.Fatalf("fifth rule = %d %s, want a collection_limit refusal naming no other key", got.Code, got.Body.String())
	}
	disabled := strings.Replace(rule("e"), `"enabled":true`, `"enabled":false`, 1)
	if got := f.call(http.MethodPost, "/api/v1/alert-rules", disabled); got.Code != http.StatusCreated {
		t.Fatalf("a disabled rule asks nothing, yet = %d %s", got.Code, got.Body.String())
	}
}

func (f *serviceFixture) enrol(hostname string) enrollResponse {
	f.t.Helper()
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll",
		strings.NewReader(`{"token":"test-token","hostname":"`+hostname+`","version":"0.2.0","protocolVersion":"1"}`)))
	var response enrollResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || recorder.Code != http.StatusCreated {
		f.t.Fatalf("enrol = %d %s", recorder.Code, recorder.Body.String())
	}
	return response
}

func (f *serviceFixture) inventoryAs(agent enrollResponse, fields string) {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/inventory", strings.NewReader(`{"hostname":"x",`+fields+`}`))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
}
