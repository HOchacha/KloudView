package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/actuator"
	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
	"github.com/kloudview/kloudview/apps/agent/internal/metrics"
)

// The agent half of docs/contracts/agent-server.json. The server half is in
// apps/server/internal/api/contract_test.go. Neither module can import the
// other, so the file is the only thing holding the two sides together.
type agentContract struct {
	ProtocolVersion   string   `json:"protocolVersion"`
	Capabilities      []string `json:"capabilities"`
	CompletionFields  []string `json:"operationCompletionFields"`
	TerminalMessages  []string `json:"terminalMessageTypes"`
	FactsTokenHeader  string   `json:"factsTokenHeader"`
	DeclarationFields []string `json:"actuatorDeclarationFields"`
	DeclaredService   []string `json:"actuatorDeclarationServiceFields"`
}

// contractPath finds docs/contracts/agent-server.json by walking up from the
// working directory. The Docker builds run these tests with only their own
// module copied in, so a fixed relative path resolves differently there than it
// does in the repository; both layouts put the file on the way up.
func contractPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Never skip: an unfindable contract means the two sides are unchecked.
	t.Fatal("docs/contracts/agent-server.json not found; the agent and server contract is unverified")
	return ""
}

func loadContract(t *testing.T) agentContract {
	t.Helper()
	path := contractPath(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	var contract agentContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	return contract
}

// configuration is one setting of every flag capabilities() reads.
type configuration struct {
	terminal, logs, runbook, actuator bool
}

func (f configuration) client() *Client {
	return New("http://localhost", "token", "0.0.0", f.terminal, f.logs, Trust{}).
		WithRunbookLedger(f.runbook).WithActuator(f.actuator)
}

// everyConfiguration is every combination of those flags, so a capability no
// configuration can emit fails the build.
func everyConfiguration() []configuration {
	var all []configuration
	for _, terminal := range []bool{false, true} {
		for _, logs := range []bool{false, true} {
			for _, runbook := range []bool{false, true} {
				for _, actuator := range []bool{false, true} {
					all = append(all, configuration{terminal: terminal, logs: logs, runbook: runbook, actuator: actuator})
				}
			}
		}
	}
	return all
}

// Whatever this agent can put on the wire has to be something the contract
// declares -- and therefore something the server was tested to accept. A
// capability added here and nowhere else fails every heartbeat.
func TestEveryAdvertisedCapabilityIsInTheContract(t *testing.T) {
	contract := loadContract(t)
	for _, flags := range everyConfiguration() {
		for _, capability := range flags.client().capabilities() {
			if !slices.Contains(contract.Capabilities, capability) {
				t.Errorf("%+v advertises %q, which the contract does not list", flags, capability)
			}
		}
	}
}

// The reverse direction: a capability declared and then never wired up is a
// server accepting something no agent sends, which hides a missed rollout.
func TestEveryContractCapabilityIsReachable(t *testing.T) {
	contract := loadContract(t)
	reachable := map[string]bool{}
	for _, flags := range everyConfiguration() {
		for _, capability := range flags.client().capabilities() {
			reachable[capability] = true
		}
	}
	for _, capability := range contract.Capabilities {
		if !reachable[capability] {
			t.Errorf("contract lists %q, but no configuration of this agent advertises it", capability)
		}
	}
}

// A protocol bump on one side alone rejects every heartbeat from the other.
func TestAgentProtocolVersionMatchesTheContract(t *testing.T) {
	if contract := loadContract(t); contract.ProtocolVersion != protocolVersion {
		t.Fatalf("agent speaks %q, contract says %q", protocolVersion, contract.ProtocolVersion)
	}
}

// The terminal WebSocket carries message types as bare strings across a module
// boundary neither side can import. A type the server sends that the executor
// does not know is silently dropped -- the operator sees a shell that ignores
// their keys -- so the names live in the contract and both sides check it.
func TestTerminalMessageTypesAreInTheContract(t *testing.T) {
	contract := loadContract(t)
	// Every type the agent reads off the wire or puts on it.
	for _, name := range []string{"open", "input", "keys", "reply", "resize", "close", "output", "exit", "error"} {
		if !slices.Contains(contract.TerminalMessages, name) {
			t.Errorf("terminal message %q is not in docs/contracts/agent-server.json", name)
		}
	}
}

// The other half of the completion-body contract. The server refuses a field
// it does not know, so the agent must send exactly the fields the contract
// names: one extra makes every completion a 400 and no procedure gets past its
// first step.
func TestTheAgentReportsAnOutcomeWithExactlyTheContractsFields(t *testing.T) {
	contract := loadContract(t)
	if len(contract.CompletionFields) == 0 {
		t.Fatal("the contract does not say what an agent sends when it reports an outcome")
	}

	var sent map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/operations/") {
			_ = json.NewDecoder(r.Body).Decode(&sent)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := New(server.URL, "test-token", "0.1.0", false, false, Trust{})
	if err := client.CompleteOperation("agent-01", "operation-1", "succeeded", "it is active", "", true, false); err != nil {
		t.Fatal(err)
	}
	if sent == nil {
		t.Fatal("the agent sent no body")
	}
	for _, field := range contract.CompletionFields {
		if _, ok := sent[field]; !ok {
			t.Errorf("the agent does not send %q, which the contract names", field)
		}
	}
	for field := range sent {
		if !slices.Contains(contract.CompletionFields, field) {
			t.Errorf("the agent sends %q, which is not in the contract, so the server refuses the whole completion", field)
		}
	}
}

// The token that says when a reading was collected travels in a header both
// sides name and neither can import from the other. A header the agent sets
// and the server does not read leaves every reading unproven, which reads as a
// node that never reports after an action: the procedure waits out its limit
// and hands over, on a fleet that is working.
func TestTheAgentTagsItsReportsWithTheContractsHeader(t *testing.T) {
	contract := loadContract(t)
	if contract.FactsTokenHeader == "" {
		t.Fatal("the contract does not name the header a report carries its token in")
	}
	if FactsTokenHeader != contract.FactsTokenHeader {
		t.Fatalf("the agent sends %q, the contract names %q", FactsTokenHeader, contract.FactsTokenHeader)
	}

	seen := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get(contract.FactsTokenHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := New(server.URL, "test-token", "0.1.0", false, false, Trust{})

	if err := client.Inventory("agent-01", inventory.Host{Hostname: "node-01"}, "2026-12-20T09:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if got := seen["/api/v1/agents/agent-01/inventory"]; got != "2026-12-20T09:00:00Z" {
		t.Errorf("the inventory carried %q", got)
	}
	// And a metric report carries the token it was collected under rather than
	// whatever the agent holds when the spool gets round to sending it.
	held := MetricRequest("node-01", time.Now(), metrics.Sample{CPU: 5}, "2026-12-20T08:59:50Z")
	if err := client.Send("agent-01", held); err != nil {
		t.Fatal(err)
	}
	if got := seen["/api/v1/agents/agent-01/metrics"]; got != "2026-12-20T08:59:50Z" {
		t.Errorf("the metric report carried %q", got)
	}
	// A report with no token says nothing rather than claiming the present.
	if err := client.Send("agent-01", MetricRequest("node-01", time.Now(), metrics.Sample{}, "")); err != nil {
		t.Fatal(err)
	}
	if got := seen["/api/v1/agents/agent-01/metrics"]; got != "" {
		t.Errorf("an untagged report carried %q", got)
	}
}

// The declaration body is the one report where a field added on this side
// alone is not a field the server ignores: the server reads it with unknown
// fields refused, so one extra key makes every report of every agent a 400 and
// leaves the host's declaration permanently unreported. That silence does not
// read as silence on the plan page -- it reads as a warning about the host's
// services, while the address move the plan would have generated is simply not
// there. This is how `drills` got as far as a release.
func TestTheAgentDeclaresItselfWithExactlyTheContractsFields(t *testing.T) {
	contract := loadContract(t)
	if len(contract.DeclarationFields) == 0 {
		t.Fatal("the contract does not say what an agent sends in a declaration report")
	}
	if len(contract.DeclaredService) == 0 {
		t.Fatal("the contract does not say what one declared service carries")
	}

	var sent map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/actuator-declaration") {
			var body struct {
				Declaration map[string]any `json:"declaration"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sent = body.Declaration
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	// Every optional field filled, because a field is omitted when it is empty
	// and an omitted field proves nothing about whether the two sides agree.
	declared := actuator.Summary{
		State: "read", Reason: "read", Digest: "0123456789abcdef",
		Services: []actuator.SummaryService{{
			Unit: "ledger-db.service", Verbs: []string{"restart", "start", "fence"},
			Hold: "mask", CannotHold: true, Reason: "no drop-in directory",
			Remedy: "create /etc/systemd/system.control", Held: true,
		}},
		Clusters: []string{"ledger"}, Addresses: []string{"ledger-vip"}, Drills: []string{"nightly"},
	}
	client := New(server.URL, "test-token", "0.1.0", false, false, Trust{})
	if err := client.ActuatorDeclaration("agent-01", "node-01", declared, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if sent == nil {
		t.Fatal("the agent sent no declaration body")
	}
	for _, field := range contract.DeclarationFields {
		if _, ok := sent[field]; !ok {
			t.Errorf("the agent does not send %q, which the contract names", field)
		}
	}
	for field := range sent {
		if !slices.Contains(contract.DeclarationFields, field) {
			t.Errorf("the agent sends %q, which is not in the contract, so the server refuses the whole report",
				field)
		}
	}

	services, _ := sent["services"].([]any)
	if len(services) != 1 {
		t.Fatalf("the agent sent %d services, want 1", len(services))
	}
	service, _ := services[0].(map[string]any)
	for _, field := range contract.DeclaredService {
		if _, ok := service[field]; !ok {
			t.Errorf("a declared service does not carry %q, which the contract names", field)
		}
	}
	for field := range service {
		if !slices.Contains(contract.DeclaredService, field) {
			t.Errorf("a declared service carries %q, which is not in the contract", field)
		}
	}
}
