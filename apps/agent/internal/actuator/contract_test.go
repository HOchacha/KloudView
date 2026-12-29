package actuator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The actuator's half of docs/contracts/agent-server.json. An action the
// server will dispatch and this helper does not carry out is a step sent to a
// host and refused there, and a status the helper can answer with that the
// agent does not read is a recovery that stops on a word nobody wrote down.
type actuatorContract struct {
	ActuatorProtocolVersion   int      `json:"actuatorProtocolVersion"`
	ActuatorSocketPath        string   `json:"actuatorSocketPath"`
	ActuatorDeclarationPath   string   `json:"actuatorDeclarationPath"`
	ActuatorActions           []string `json:"actuatorActions"`
	ActuatorStatuses          []string `json:"actuatorStatuses"`
	ActuatorDeclarationStates []string `json:"actuatorDeclarationStates"`
	ActuatorServiceVerbs      []string `json:"actuatorServiceVerbs"`
	OperationTypes            []string `json:"operationTypes"`
}

// contractPath finds docs/contracts/agent-server.json by walking up. The
// Docker builds run these tests with only their own module copied in, so a
// fixed relative path resolves differently there than in the repository.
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
	t.Fatal("docs/contracts/agent-server.json not found; the agent and server contract is unverified")
	return ""
}

func loadActuatorContract(t *testing.T) actuatorContract {
	t.Helper()
	raw, err := os.ReadFile(contractPath(t))
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	var contract actuatorContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	return contract
}

func TestActuatorActionsMatchTheContract(t *testing.T) {
	contract := loadActuatorContract(t)
	if len(contract.ActuatorActions) == 0 {
		t.Fatal("the contract lists no actuator actions")
	}
	if !slices.Equal(contract.ActuatorActions, Actions()) {
		t.Fatalf("the contract lists %v and this build carries out %v", contract.ActuatorActions, Actions())
	}
	// And every one of them is an operation the server may dispatch, or it is
	// an action nothing can ever ask for.
	for _, action := range contract.ActuatorActions {
		if !slices.Contains(contract.OperationTypes, action) {
			t.Errorf("%q is an actuator action and not an operation type, so nothing could ever send it", action)
		}
	}
}

func TestActuatorStatusesMatchTheContract(t *testing.T) {
	contract := loadActuatorContract(t)
	if !slices.Equal(contract.ActuatorStatuses, Statuses()) {
		t.Fatalf("the contract lists %v and this build answers with %v", contract.ActuatorStatuses, Statuses())
	}
}

func TestActuatorDeclarationStatesMatchTheContract(t *testing.T) {
	contract := loadActuatorContract(t)
	if !slices.Equal(contract.ActuatorDeclarationStates, DeclarationStates()) {
		t.Fatalf("the contract lists %v and this build reports %v", contract.ActuatorDeclarationStates, DeclarationStates())
	}
}

func TestActuatorServiceVerbsMatchTheContract(t *testing.T) {
	contract := loadActuatorContract(t)
	if !slices.Equal(contract.ActuatorServiceVerbs, ServiceVerbs()) {
		t.Fatalf("the contract lists %v and this build grants %v", contract.ActuatorServiceVerbs, ServiceVerbs())
	}
}

// The paths are in the contract because an operator writing the declaration
// and an operator reading the documentation have to be told the same two
// paths, and because both are constants here on purpose.
func TestActuatorPathsMatchTheContract(t *testing.T) {
	contract := loadActuatorContract(t)
	if contract.ActuatorProtocolVersion != Protocol {
		t.Errorf("the contract says protocol %d and this build speaks %d", contract.ActuatorProtocolVersion, Protocol)
	}
	if contract.ActuatorSocketPath != SocketPath {
		t.Errorf("the contract says the socket is %s and this build listens on %s", contract.ActuatorSocketPath, SocketPath)
	}
	if contract.ActuatorDeclarationPath != DeclarationPath {
		t.Errorf("the contract says the declaration is %s and this build reads %s", contract.ActuatorDeclarationPath, DeclarationPath)
	}
}

// An undo that names an action the helper does not carry out is an undo the
// engine would dispatch and the host would refuse.
func TestEveryUndoIsItselfAnAction(t *testing.T) {
	for _, action := range Actions() {
		undo, ok := ActionUndo(action)
		if !ok {
			continue
		}
		if !ActionKnown(undo) {
			t.Errorf("%q is undone by %q, which is not an action", action, undo)
		}
	}
	// A promote has no undo. Demoting a cluster that has accepted writes is a
	// second decision with its own data loss, not an undo.
	if undo, ok := ActionUndo(ActionPostgresPromote); ok {
		t.Errorf("a promote claims to be undone by %q", undo)
	}
}
