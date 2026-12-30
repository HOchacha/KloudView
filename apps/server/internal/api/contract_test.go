package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The server half of docs/contracts/agent-server.json. The agent half is in
// apps/agent/internal/client/contract_test.go for the heartbeat and operation
// vocabularies, and in apps/agent/internal/inventory/services_test.go for the
// service ones. Neither module can import the other, so the file is the only
// thing holding the two sides together.
type agentContract struct {
	ProtocolVersion      string   `json:"protocolVersion"`
	Capabilities         []string `json:"capabilities"`
	OperationTypes       []string `json:"operationTypes"`
	LogCaptureSources    []string `json:"logCaptureSources"`
	LogCapturePriorities []string `json:"logCapturePriorities"`
	TerminalMessages     []string `json:"terminalMessageTypes"`
	// The closed vocabularies of a protection report. A value the agent sends
	// and the server refuses loses a whole report, which is a node with no
	// recovery evidence at all.
	ProtectionSchema            int               `json:"protectionSchema"`
	ProtectionDeclarationStates []string          `json:"protectionDeclarationStates"`
	ProtectionStates            []string          `json:"protectionStates"`
	ProtectionReasons           []string          `json:"protectionUnreadableReasons"`
	ProtectionRoles             []string          `json:"protectionRoles"`
	ProtectionEngines           []string          `json:"protectionEngines"`
	ProtectionBackupTools       []string          `json:"protectionBackupTools"`
	ProtectionFileStates        []string          `json:"protectionFileStates"`
	ProtectionLimits            map[string]int64  `json:"protectionLimits"`
	DatabasePrograms            []string          `json:"serviceDatabasePrograms"`
	OperationCompletionFields   []string          `json:"operationCompletionFields"`
	FactsTokenHeader            string            `json:"factsTokenHeader"`
	HeartbeatAnswerFields       []string          `json:"heartbeatAnswerFields"`
	ServiceResults              []string          `json:"serviceResults"`
	ServiceUnitFileStates       []string          `json:"serviceUnitFileStates"`
	ServiceStateProperties      []string          `json:"serviceStateProperties"`
	ServiceStateFields          map[string]string `json:"serviceStateFields"`
	DeclarationFields           []string          `json:"actuatorDeclarationFields"`
	DeclaredServiceFields       []string          `json:"actuatorDeclarationServiceFields"`
	ServiceLimits               struct {
		AllowedServices int `json:"allowedServices"`
	} `json:"serviceLimits"`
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
		"service.status":   {"service": "containerd.service"},
		"service.restart":  {"service": "containerd.service"},
		"service.start":    {"service": "containerd.service"},
		"service.fence":    {"service": "containerd.service"},
		"service.unfence":  {"service": "containerd.service"},
		"postgres.promote": {"cluster": "core-banking", "systemIdentifier": "7312345678901234567"},
		"vip.add":          {"vip": "core-banking"},
		"vip.remove":       {"vip": "core-banking"},
		"logs.capture":     {"source": contract.LogCaptureSources[0]},
		"drill.start":      {"drill": "ledger-restore", "systemIdentifier": "7312345678901234567", "group": "group-1"},
		"drill.status":     {"drill": "ledger-restore"},
		"drill.release":    {"drill": "ledger-restore"},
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

// A protection report is refused whole, so one value the agent may send and
// the server does not read costs a node its entire recovery evidence. Each
// vocabulary is checked in the position a report carries it, with a value the
// contract lists and one outside it.
func TestServerReadsEveryProtectionValueTheContractLists(t *testing.T) {
	contract := loadContract(t)
	if contract.ProtectionSchema != domain.ProtectionSchema {
		t.Fatalf("server reads schema %d, contract says %d", domain.ProtectionSchema, contract.ProtectionSchema)
	}
	for _, vocabulary := range protectionVocabularies(contract) {
		if len(vocabulary.listed) == 0 {
			t.Fatalf("the contract lists no %s", vocabulary.name)
		}
		// Each on its own, so a failure names the offending value.
		for _, value := range vocabulary.listed {
			if err := domain.CheckProtectionReport(vocabulary.report(value)); err != nil {
				t.Errorf("%s %q rejected: %v", vocabulary.name, value, err)
			}
		}
		if err := domain.CheckProtectionReport(vocabulary.report("shrugged")); err == nil {
			t.Errorf("an unlisted %s was accepted", vocabulary.name)
		}
		// And the lists themselves, so a value one side gains and the other
		// does not is caught here rather than on a node.
		if len(vocabulary.served) != len(vocabulary.listed) {
			t.Errorf("server reads %d values of %s, contract lists %d", len(vocabulary.served), vocabulary.name, len(vocabulary.listed))
		}
		for _, value := range vocabulary.listed {
			if !slices.Contains(vocabulary.served, value) {
				t.Errorf("contract lists %s %q, the server does not read it", vocabulary.name, value)
			}
		}
	}
}

// The caps are the same number on both sides: an agent that bounds its report
// at a larger one writes reports this server throws away whole.
func TestProtectionLimitsMatchTheContract(t *testing.T) {
	contract := loadContract(t)
	served := map[string]int64{
		"reportBytes": domain.MaxProtectionBytes, "databases": domain.MaxProtectionDatabases,
		"backups": domain.MaxProtectionBackups, "copies": domain.MaxProtectionCopies,
		"standbys": domain.MaxProtectionStandbys, "slots": domain.MaxProtectionSlots,
		"paths": domain.MaxProtectionPaths, "nameChars": domain.MaxProtectionName,
		"textChars": domain.MaxProtectionText, "historyChanges": domain.MaxProtectionHistory,
	}
	for name, limit := range served {
		listed, ok := contract.ProtectionLimits[name]
		if !ok {
			t.Errorf("the contract lists no limit %q", name)
			continue
		}
		if listed != limit {
			t.Errorf("server bounds %s at %d, contract says %d", name, limit, listed)
		}
	}
}

// protectionVocabulary is one closed set of values, the values the server reads,
// and a report that carries one of them where a report carries it.
type protectionVocabulary struct {
	name   string
	listed []string
	served []string
	report func(value string) domain.ProtectionReport
}

func protectionVocabularies(contract agentContract) []protectionVocabulary {
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	base := func() domain.ProtectionReport {
		return domain.ProtectionReport{
			Schema: domain.ProtectionSchema, ObservedAt: at,
			Declaration: domain.ProtectionDeclaration{Path: "/etc/kloudview/protection.json", State: "read", Sources: 1},
		}
	}
	observation := func(state, reason string) domain.ProtectionObservation {
		return domain.ProtectionObservation{Name: "main", Source: "/var/run/postgresql:5432", ObservedAt: at, State: state, Reason: reason}
	}
	primary := func() *domain.ProtectionCluster {
		return &domain.ProtectionCluster{
			Role: domain.ProtectionRolePrimary, SystemIdentifier: "7311", TimelineID: 1, Version: "16.2",
			ServerVersionNum: 160002, DatabaseName: "postgres", Primary: &domain.ProtectionPrimary{Archive: domain.ProtectionArchive{Mode: "on"}},
		}
	}
	return []protectionVocabulary{{
		name: "declaration state", listed: contract.ProtectionDeclarationStates, served: domain.ProtectionDeclarationStates,
		report: func(value string) domain.ProtectionReport {
			report := base()
			report.Declaration.State = value
			return report
		},
	}, {
		name: "observation state", listed: contract.ProtectionStates, served: domain.ProtectionStates,
		report: func(value string) domain.ProtectionReport {
			report := base()
			database := domain.ProtectionDatabase{ProtectionObservation: observation(value, "")}
			// A read database carries its cluster and an unreadable one a
			// reason; the check holds both, so the value under test is the
			// only thing that can refuse the report.
			switch value {
			case domain.ProtectionRead:
				database.Cluster = primary()
			default:
				database.Reason = "missing"
			}
			report.Databases = []domain.ProtectionDatabase{database}
			return report
		},
	}, {
		name: "unreadable reason", listed: contract.ProtectionReasons, served: domain.ProtectionUnreadableReasons,
		report: func(value string) domain.ProtectionReport {
			report := base()
			report.Databases = []domain.ProtectionDatabase{{ProtectionObservation: observation(domain.ProtectionUnreadable, value)}}
			return report
		},
	}, {
		name: "cluster role", listed: contract.ProtectionRoles, served: domain.ProtectionRoles,
		report: func(value string) domain.ProtectionReport {
			report := base()
			cluster := primary()
			cluster.Role = value
			if value == domain.ProtectionRoleStandby {
				cluster.Primary, cluster.Standby = nil, &domain.ProtectionStandby{}
			}
			report.Databases = []domain.ProtectionDatabase{{ProtectionObservation: observation(domain.ProtectionRead, ""), Cluster: cluster}}
			return report
		},
	}, {
		name: "database engine", listed: contract.ProtectionEngines, served: domain.ProtectionEngines,
		report: func(value string) domain.ProtectionReport {
			report := base()
			report.Databases = []domain.ProtectionDatabase{{
				ProtectionObservation: observation(domain.ProtectionRead, ""),
				Engine:                value, Cluster: primary(),
			}}
			return report
		},
	}, {
		name: "backup tool", listed: contract.ProtectionBackupTools, served: domain.ProtectionBackupTools,
		report: func(value string) domain.ProtectionReport {
			report := base()
			report.Backups = []domain.ProtectionBackup{{ProtectionObservation: observation(domain.ProtectionRead, ""), Tool: value}}
			return report
		},
	}, {
		name: "result file state", listed: contract.ProtectionFileStates, served: domain.ProtectionFileStates,
		report: func(value string) domain.ProtectionReport {
			report := base()
			report.Backups = []domain.ProtectionBackup{{
				ProtectionObservation: observation(domain.ProtectionRead, ""), Tool: "result-file",
				File: &domain.ProtectionFile{State: value, Version: 1},
			}}
			return report
		},
	}}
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

// The closed vocabularies for what systemd recorded about a unit. The agent
// drops a value outside them and the server reads one as nothing reported, so
// a word on one list and not the other is a fact that crosses the wire and
// then vanishes without an error anywhere.
func TestServiceVocabulariesMatchTheContract(t *testing.T) {
	contract := loadContract(t)
	for _, pair := range []struct {
		what     string
		mine     []string
		document []string
		valid    func(string) bool
	}{
		{"serviceResults", domain.ServiceRuntimeResults, contract.ServiceResults, domain.ValidServiceResult},
		{"serviceUnitFileStates", domain.ServiceUnitFileStates, contract.ServiceUnitFileStates, domain.ValidServiceUnitFileState},
	} {
		if len(pair.document) == 0 {
			t.Fatalf("the contract lists no %s", pair.what)
		}
		mine, document := slices.Sorted(slices.Values(pair.mine)), slices.Sorted(slices.Values(pair.document))
		if !reflect.DeepEqual(mine, document) {
			t.Errorf("%s: the server has %v, the contract has %v", pair.what, mine, document)
		}
		// The list and the gate that reads it are two things, and the gate is
		// what a report actually meets.
		for _, value := range pair.document {
			if !pair.valid(value) {
				t.Errorf("%s: the contract lists %q and the server refuses it", pair.what, value)
			}
		}
		if pair.valid("kloudview-not-a-systemd-word") {
			t.Errorf("%s: the gate accepted a word on neither list", pair.what)
		}
	}
}

// serviceStateFields is the mapping from the systemd property the agent reads
// to the service-row key it arrives as. Both sides check themselves against
// it, because a rename on one side alone raises no error: the server would
// read nothing where the key used to be, ServiceRuntime.Reported would stay
// false, and every service on the fleet would be diagnosed "unknown" with the
// evidence saying the facts were never collected. This drives the real reader
// rather than inspecting struct tags, so it fails for a key that is read into
// the wrong field as well as for one that is not read at all.
func TestServerReadsEveryServiceStateFieldTheContractNames(t *testing.T) {
	contract := loadContract(t)
	if len(contract.ServiceStateFields) == 0 {
		t.Fatal("the contract does not say which row key each systemd property arrives as")
	}
	// Every property that is read has to appear in the mapping, or a property
	// could be added to one list and silently never land anywhere.
	for _, property := range contract.ServiceStateProperties {
		if _, mapped := contract.ServiceStateFields[property]; !mapped {
			t.Errorf("serviceStateProperties lists %s and serviceStateFields does not say which key it arrives as", property)
		}
	}
	if len(contract.ServiceStateFields) != len(contract.ServiceStateProperties) {
		t.Errorf("the contract maps %d fields for %d properties",
			len(contract.ServiceStateFields), len(contract.ServiceStateProperties))
	}

	// One row carrying a readable value under every key the contract names,
	// built from the mapping itself so a renamed key changes what is sent.
	const activeAt, inactiveAt = "2026-12-29T11:39:33+09:00", "2026-12-29T11:39:36+09:00"
	values := map[string]any{
		"NRestarts":              7,
		"Result":                 "exit-code",
		"ActiveEnterTimestamp":   activeAt,
		"InactiveEnterTimestamp": inactiveAt,
		"UnitFileState":          "enabled",
	}
	row := map[string]any{}
	for property, key := range contract.ServiceStateFields {
		value, known := values[property]
		if !known {
			t.Fatalf("the contract names property %s, which this test has no value for; add one", property)
		}
		row[key] = value
	}
	runtime := readServiceRuntime(row)
	if !runtime.Reported {
		t.Fatalf("a row carrying every key the contract names read as nothing reported: %v", row)
	}
	// Each property on its own, so a failure names which key stopped landing.
	landed := func(property string, ok bool) {
		t.Helper()
		if !ok {
			t.Errorf("%s, sent as %q, did not reach the server's reading of the unit",
				property, contract.ServiceStateFields[property])
		}
	}
	landed("NRestarts", runtime.Restarts != nil && *runtime.Restarts == 7)
	landed("Result", runtime.Result == "exit-code")
	landed("UnitFileState", runtime.UnitFileState == "enabled")
	landed("ActiveEnterTimestamp", runtime.ActiveEnterAt != nil &&
		runtime.ActiveEnterAt.Equal(mustTime(t, activeAt)))
	landed("InactiveEnterTimestamp", runtime.InactiveEnterAt != nil &&
		runtime.InactiveEnterAt.Equal(mustTime(t, inactiveAt)))

	// The other half of the three-valued reading: a row from an agent older
	// than this contract carries none of the keys and must read as a unit
	// nobody described, not as one with a clean record.
	if older := readServiceRuntime(map[string]any{"name": "nginx.service"}); older.Reported {
		t.Error("a row carrying none of the keys reported itself as described")
	}
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("parse %q: %v", value, err)
	}
	return parsed
}

// The cap on the restart allow list a host may report. The agent cuts its own
// list at this number; the server bounds a report that ignored its cap. Set
// lower on the server than on the agent, the console would show an operator a
// list with the service they are looking at missing from it, and send them to
// widen a list that already holds it.
func TestAllowedServicesCapMatchesTheContract(t *testing.T) {
	contract := loadContract(t)
	if contract.ServiceLimits.AllowedServices == 0 {
		t.Fatal("the contract does not cap the allow list")
	}
	if allowedServicesLimit != contract.ServiceLimits.AllowedServices {
		t.Fatalf("the server holds %d allowed services, the contract caps them at %d",
			allowedServicesLimit, contract.ServiceLimits.AllowedServices)
	}
	// The cap as the reader applies it, not as the constant states it.
	over := make([]any, 0, allowedServicesLimit+5)
	for index := range allowedServicesLimit + 5 {
		over = append(over, fmt.Sprintf("kv-over-%03d.service", index))
	}
	names, reported := readAllowedServices(map[string]any{"allowedServices": over})
	if !reported {
		t.Fatal("a host that reported an allow list read as one that said nothing")
	}
	if len(names) != allowedServicesLimit {
		t.Errorf("a report of %d names was read as %d, want the cap of %d", len(over), len(names), allowedServicesLimit)
	}
}

// declarationFieldValue is one plausible value per field of a declaration
// report, by the contract's own name for it. A field the contract gains and
// this switch has not been taught fails the test rather than being skipped,
// because a field nobody wrote a value for is a field nobody checked.
func declarationFieldValue(t *testing.T, field string, service map[string]any) any {
	t.Helper()
	switch field {
	case "state":
		return domain.ActuatorDeclarationRead
	case "reason":
		return ""
	case "digest":
		return "0123456789abcdef"
	case "services":
		return []any{service}
	case "clusters":
		return []any{"ledger"}
	case "addresses":
		return []any{"ledger-vip"}
	case "drills":
		return []any{"nightly"}
	case "observedAt":
		return time.Now().UTC().Format(time.RFC3339Nano)
	default:
		t.Fatalf("the contract names declaration field %q and this test has no value for it", field)
		return nil
	}
}

// declaredServiceFieldValue is the same, for one declared unit.
func declaredServiceFieldValue(t *testing.T, field string) any {
	t.Helper()
	switch field {
	case "unit":
		return "ledger-db.service"
	case "verbs":
		return []any{domain.ActuatorVerbRestart, domain.ActuatorVerbStart, domain.ActuatorVerbFence}
	case "hold":
		return "mask"
	case "cannotHold":
		return true
	case "reason":
		return "no drop-in directory"
	case "remedy":
		return "create /etc/systemd/system.control"
	case "held":
		return true
	default:
		t.Fatalf("the contract names declared service field %q and this test has no value for it", field)
		return nil
	}
}

// The other half of the seam the agent's
// TestTheAgentDeclaresItselfWithExactlyTheContractsFields holds. The agent
// proves it sends these fields; this proves the server takes them, with the
// same reader the route uses, unknown fields refused and all.
//
// This is the test that was missing. The server's own tests hand-build a
// domain.ActuatorDeclaration and never decode the agent's JSON, so a field the
// agent gained and this type did not passed every test on both sides and
// turned every real report into a 400.
func TestTheServerTakesADeclarationOfExactlyTheContractsFields(t *testing.T) {
	contract := loadContract(t)
	if len(contract.DeclarationFields) == 0 {
		t.Fatal("the contract does not say what an agent sends in a declaration report")
	}
	if len(contract.DeclaredServiceFields) == 0 {
		t.Fatal("the contract does not say what one declared service carries")
	}

	service := map[string]any{}
	for _, field := range contract.DeclaredServiceFields {
		service[field] = declaredServiceFieldValue(t, field)
	}
	declaration := map[string]any{}
	for _, field := range contract.DeclarationFields {
		declaration[field] = declarationFieldValue(t, field, service)
	}
	body, err := json.Marshal(map[string]any{"nodeId": "node-01", "declaration": declaration})
	if err != nil {
		t.Fatal(err)
	}

	var request actuatorDeclarationRequest
	read := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-01/actuator-declaration",
		strings.NewReader(string(body)))
	if err := readJSONLimit(read, &request, maxActuatorDeclarationBytes); err != nil {
		t.Fatalf("the server refuses a report of exactly the contract's fields, so no agent can report at all: %v", err)
	}
	if err := domain.CheckActuatorDeclaration(request.Declaration); err != nil {
		t.Fatalf("the server refuses the contract's own report: %v", err)
	}
	if request.Declaration.ObservedAt.IsZero() {
		t.Error("observedAt did not survive the decode, so the route refuses the report as undated")
	}

	// And the fields reached fields of the type rather than being accepted and
	// dropped. A name the server takes and discards is a fact the plan is read
	// off and nobody set, which is the same outage one step later.
	if len(request.Declaration.Services) != 1 {
		t.Fatalf("the server decoded %d services, want 1", len(request.Declaration.Services))
	}
	unit, ok := request.Declaration.Service("ledger-db.service")
	if !ok {
		t.Fatal("the server dropped the declared unit")
	}
	for _, verb := range []string{domain.ActuatorVerbRestart, domain.ActuatorVerbStart, domain.ActuatorVerbFence} {
		if !unit.Allows(verb) {
			t.Errorf("the server dropped the %s verb, so the plan reads the host as refusing it", verb)
		}
	}
	if unit.Hold != "mask" || !unit.CannotHold || unit.Reason == "" || unit.Remedy == "" || !unit.Held {
		t.Errorf("the server dropped part of what the host said about %s: %+v", unit.Unit, unit)
	}
	if !request.Declaration.HasDrill("nightly") {
		t.Error("the server dropped the declared drills, so a drill.start it would send is unchecked")
	}
	if !request.Declaration.HasCluster("ledger") || !request.Declaration.HasAddress("ledger-vip") {
		t.Error("the server dropped the declared clusters or addresses")
	}
}
