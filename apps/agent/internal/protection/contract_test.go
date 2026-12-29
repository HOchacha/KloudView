package protection

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// This package's half of docs/contracts/agent-server.json.
//
// The caps were already checked on the server side. The timing is checked here
// because only this package knows it: a round reads its sources one after
// another and stamps ObservedAt when it starts, so the two numbers below decide
// how old a healthy node's newest report can be. Whatever judges this evidence
// derives its staleness limit from the same file, and if these drift from it a
// node whose sources are all timing out is reported as a node nobody read.
type protectionContract struct {
	Timing struct {
		RoundIntervalSeconds     int `json:"roundIntervalSeconds"`
		SourceReadTimeoutSeconds int `json:"sourceReadTimeoutSeconds"`
	} `json:"protectionTiming"`
	Limits map[string]int64 `json:"protectionLimits"`
}

// contractFile finds docs/contracts/agent-server.json by walking up from the
// working directory, as the other contract tests in this repository do.
func contractFile(t *testing.T) string {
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

func loadProtectionContract(t *testing.T) protectionContract {
	t.Helper()
	raw, err := os.ReadFile(contractFile(t))
	if err != nil {
		t.Fatalf("read the contract: %v", err)
	}
	var contract protectionContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse the contract: %v", err)
	}
	return contract
}

func TestRoundTimingMatchesTheContract(t *testing.T) {
	contract := loadProtectionContract(t)
	if got, want := Interval, time.Duration(contract.Timing.RoundIntervalSeconds)*time.Second; got != want {
		t.Errorf("round interval is %s and the contract says %s", got, want)
	}
	if got, want := ReadTimeout, time.Duration(contract.Timing.SourceReadTimeoutSeconds)*time.Second; got != want {
		t.Errorf("source read timeout is %s and the contract says %s", got, want)
	}
}

// A round reads serially, so the worst case is every declared source timing
// out in turn. The contract's own comment names this arithmetic, and a reader
// of the evidence relies on it to tell a stale report from a slow one.
func TestTheWorstRoundIsBoundedByTheDeclaredCaps(t *testing.T) {
	contract := loadProtectionContract(t)
	sources := contract.Limits["databases"] + contract.Limits["backups"]
	worst := time.Duration(sources) * ReadTimeout
	if want := 12 * time.Minute; worst != want {
		t.Errorf("the worst round over %d sources is %s, and the contract's comment says %s", sources, worst, want)
	}
}
