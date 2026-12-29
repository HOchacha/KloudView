package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The server half of docs/contracts/agent-server.json. The agent half is in
// apps/agent/internal/client/contract_test.go. Neither module can import the
// other, so the file is the only thing holding the two sides together.
type agentContract struct {
	ProtocolVersion           string   `json:"protocolVersion"`
	Capabilities              []string `json:"capabilities"`
	OperationCompletionFields []string `json:"operationCompletionFields"`
	OperationTypes            []string `json:"operationTypes"`
	LogCaptureSources         []string `json:"logCaptureSources"`
	LogCapturePriorities      []string `json:"logCapturePriorities"`
	TerminalMessages          []string `json:"terminalMessageTypes"`
	DatabasePrograms          []string `json:"serviceDatabasePrograms"`
	FactsTokenHeader          string   `json:"factsTokenHeader"`
	HeartbeatAnswerFields     []string `json:"heartbeatAnswerFields"`
}

// contractPath finds docs/contracts/agent-server.json by walking up from the
// working directory, which locates it under both the repository layout and the
// per-module Docker build context.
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

// Every capability the agent may advertise has to survive validation; a missing
// one fails the whole heartbeat.
func TestServerAcceptsEveryContractCapability(t *testing.T) {
	contract := loadContract(t)
	if len(contract.Capabilities) == 0 {
		t.Fatal("contract lists no capabilities")
	}
	// Each on its own, so a failure names the offending capability.
	for _, capability := range contract.Capabilities {
		if err := validateAgentMetadata("node-01", "0.2.4", contract.ProtocolVersion, []string{capability}, nil); err != nil {
			t.Errorf("capability %q rejected: %v", capability, err)
		}
	}
	// And all together, which is what a fully-featured agent actually sends.
	if err := validateAgentMetadata("node-01", "0.2.4", contract.ProtocolVersion, contract.Capabilities, nil); err != nil {
		t.Errorf("full capability set rejected: %v", err)
	}
}

// The allowlist must stay an allowlist.
func TestServerRejectsCapabilitiesOutsideTheContract(t *testing.T) {
	contract := loadContract(t)
	if err := validateAgentMetadata("node-01", "0.2.4", contract.ProtocolVersion, []string{"root-shell"}, nil); err == nil {
		t.Error("an unlisted capability was accepted")
	}
}

// A protocol bump on one side alone rejects every heartbeat from the other.
func TestServerProtocolVersionMatchesTheContract(t *testing.T) {
	if contract := loadContract(t); contract.ProtocolVersion != agentProtocolVersion {
		t.Fatalf("server speaks %q, contract says %q", agentProtocolVersion, contract.ProtocolVersion)
	}
}

// logCaptureSources is documented as mirroring the agent's list. A source the
// server accepts but the agent does not know is an operation that reaches a
// host and fails there; one the agent knows but the server refuses is a
// capture the console can never request.
func TestServerLogCaptureSourcesMatchTheContract(t *testing.T) {
	contract := loadContract(t)
	if len(contract.LogCaptureSources) != len(logCaptureSources) {
		t.Fatalf("server has %d sources, contract lists %d", len(logCaptureSources), len(contract.LogCaptureSources))
	}
	for _, source := range contract.LogCaptureSources {
		if !logCaptureSources[source] {
			t.Errorf("server does not accept log source %q", source)
		}
	}
}

// An operation the agent cannot execute is one the console should not offer:
// it would be claimed, fail on the host, and report back as an error.
func TestContractOperationTypesPassParameterValidation(t *testing.T) {
	contract := loadContract(t)
	if len(contract.OperationTypes) == 0 {
		t.Fatal("contract lists no operation types")
	}
	parameters := map[string]map[string]string{
		"service.status":  {"service": "containerd.service"},
		"service.restart": {"service": "containerd.service"},
		"logs.capture":    {"source": contract.LogCaptureSources[0]},
	}
	for _, operationType := range contract.OperationTypes {
		// Accepted for creation, or the console offers a button that 400s.
		if !supportedOperationTypes[operationType] {
			t.Errorf("operation %q is in the contract but not accepted for creation", operationType)
		}
		if err := validateOperationParameters(operationType, parameters[operationType]); err != nil {
			t.Errorf("operation %q rejected its own parameters: %v", operationType, err)
		}
	}
	if len(supportedOperationTypes) != len(contract.OperationTypes) {
		t.Errorf("server accepts %d operation types, contract lists %d",
			len(supportedOperationTypes), len(contract.OperationTypes))
	}
}

// The terminal WebSocket carries message types as bare strings on both sides of
// a module boundary neither can import across. A type the server sends that the
// agent does not know is silently dropped, and the operator sees a shell that
// ignores them -- so the names live in the contract and both sides check it.
func TestTerminalMessageTypesAreInTheContract(t *testing.T) {
	contract := loadContract(t)
	listed := map[string]bool{}
	for _, name := range contract.TerminalMessages {
		listed[name] = true
	}
	// Every type this side puts on the wire or reads off it.
	for _, name := range []string{"open", "input", "keys", "reply", "resize", "close", "output", "exit", "status", "error"} {
		if !listed[name] {
			t.Errorf("terminal message %q is not in docs/contracts/agent-server.json", name)
		}
	}
}

// A band reaches the node as a journalctl argument, so the server and the
// agent agree on the closed set of them the way they agree on the sources. A
// band one side accepts and the other refuses is an operation that fails on
// the node with nothing to explain it.
func TestLogCapturePrioritiesMatchTheContract(t *testing.T) {
	contract := loadContract(t)
	if len(contract.LogCapturePriorities) != len(logCapturePriorities) {
		t.Fatalf("contract lists %d severity bands, server accepts %d", len(contract.LogCapturePriorities), len(logCapturePriorities))
	}
	for _, band := range contract.LogCapturePriorities {
		if !logCapturePriorities[band] {
			t.Errorf("contract lists band %q but the server refuses it", band)
		}
	}
}

// The server refuses an unknown field and is deployed before agents, so a
// field the agent sends that the server does not know makes every completion a
// 400 and no procedure finishes a single step. The contract names the body so
// that neither side can add a field on its own.
func TestServerAcceptsEveryFieldAnAgentReportsAnOutcomeWith(t *testing.T) {
	contract := loadContract(t)
	if len(contract.OperationCompletionFields) == 0 {
		t.Fatal("the contract does not say what an agent sends when it reports an outcome")
	}
	var input struct {
		Status, Result, Error  string
		Repeat, OutcomeUnknown bool
	}
	known := map[string]bool{}
	for index := 0; index < reflect.TypeOf(input).NumField(); index++ {
		known[strings.ToLower(reflect.TypeOf(input).Field(index).Name)] = true
	}
	for _, field := range contract.OperationCompletionFields {
		if !known[strings.ToLower(field)] {
			t.Errorf("an agent sends %q and the completion handler would refuse it with 400", field)
		}
	}

	// And the whole body end to end, through the real route, because the
	// struct above is a copy and a copy can drift.
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode, AgentID: "agent-01"})
	memory.UpsertAgent(domain.Agent{ID: "agent-01", NodeID: "node-01", Status: "online", LastSeenAt: time.Now().UTC()})
	memory.PutOperation(domain.Operation{
		ID: "operation-1", Type: "service.status", Status: "running", TargetIDs: []string{"node-01"},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
	server := New(memory, "test-token", "")
	body := map[string]any{}
	for _, field := range contract.OperationCompletionFields {
		switch field {
		case "status":
			body[field] = "succeeded"
		case "repeat":
			body[field] = true
		case "outcomeUnknown":
			// False beside a status of succeeded: "it worked and nobody knows
			// whether it worked" is refused on purpose, and the field has to
			// be accepted on every completion, not only the unknown ones.
			body[field] = false
		default:
			body[field] = "whatever the node said"
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent-01/operations/operation-1", strings.NewReader(string(raw)))
	agentAuthorize(request)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("the body a current agent sends was refused: %d %s (body %s)", recorder.Code, recorder.Body.String(), raw)
	}
}

// The server half of the facts token. A header the server reads and the agent
// does not set, or the other way round, leaves every reading unproven: after an
// action a procedure then waits out its limit and hands the node to a person,
// on a fleet that is working perfectly.
func TestServerMintsTheFactsTokenTheContractNames(t *testing.T) {
	contract := loadContract(t)
	if contract.FactsTokenHeader == "" {
		t.Fatal("the contract does not name the header a report carries its token in")
	}
	if factsTokenHeader != contract.FactsTokenHeader {
		t.Fatalf("the server reads %q, the contract names %q", factsTokenHeader, contract.FactsTokenHeader)
	}

	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode, AgentID: "agent-01"})
	memory.UpsertAgent(domain.Agent{ID: "agent-01", NodeID: "node-01", Hostname: "node-01", Status: "online", LastSeenAt: time.Now().UTC()})
	server := New(memory, "test-token", "")
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-01/heartbeat",
		strings.NewReader(`{"nodeId":"node-01","hostname":"node-01","version":"0.1.0","protocolVersion":"1"}`))
	agentAuthorize(request)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("heartbeat -> %d %s", recorder.Code, recorder.Body.String())
	}
	var answer map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	// factsToken on every beat; collectInventory only when one is owed, so the
	// contract naming it is checked by the server knowing the name at all.
	if _, ok := answer["factsToken"]; !ok {
		t.Fatalf("the heartbeat answer carries no factsToken: %s", recorder.Body.String())
	}
	token, _ := answer["factsToken"].(string)
	if _, err := time.Parse(time.RFC3339Nano, token); err != nil {
		t.Errorf("the token %q is not a time the server can read back: %v", token, err)
	}
	server.facts.askForInventory("agent-01", time.Now().UTC())
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-01/heartbeat",
		strings.NewReader(`{"nodeId":"node-01","hostname":"node-01","version":"0.1.0","protocolVersion":"1"}`))
	agentAuthorize(request)
	server.Handler().ServeHTTP(recorder, request)
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	for _, field := range contract.HeartbeatAnswerFields {
		if _, ok := answer[field]; !ok {
			t.Errorf("the contract says a heartbeat answers with %q and this one does not: %s", field, recorder.Body.String())
		}
	}
}
