package inventory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// systemctl marks failed and not-found units with a leading glyph. Parsing it
// as the unit name shifts every column and loses the name of exactly the units
// an operator is looking for.
func TestParseServiceLineHandlesTheStatusGlyph(t *testing.T) {
	cases := []struct {
		line string
		want Service
	}{
		{"apparmor.service loaded active exited Load AppArmor profiles",
			Service{Name: "apparmor.service", Load: "loaded", Active: "active", Sub: "exited", Kind: ServiceKindUnit}},
		{"● auditd.service not-found inactive dead auditd.service",
			Service{Name: "auditd.service", Load: "not-found", Active: "inactive", Sub: "dead", Kind: ServiceKindUnit}},
		{"● nginx.service loaded failed failed A high performance web server",
			Service{Name: "nginx.service", Load: "loaded", Active: "failed", Sub: "failed", Kind: ServiceKindUnit}},
	}
	for _, test := range cases {
		got, ok := parseServiceLine(test.line)
		if !ok || !reflect.DeepEqual(got, test.want) {
			t.Errorf("parse(%q) = %+v (ok=%v), want %+v", test.line, got, ok, test.want)
		}
	}
	if _, ok := parseServiceLine("   "); ok {
		t.Error("a blank line produced a service")
	}
	if _, ok := parseServiceLine("only.service loaded"); ok {
		t.Error("a short line produced a service")
	}
}

// serviceContract is the half of docs/contracts/agent-server.json that names
// what a service report may say.
type serviceContract struct {
	Kinds             []string `json:"serviceKinds"`
	DataSignals       []string `json:"serviceDataSignals"`
	ConfigSignals     []string `json:"serviceConfigSignals"`
	UnreadableReasons []string `json:"serviceUnreadableReasons"`
}

// loadServiceContract walks up for the contract the way the client package's
// contract test does: the Docker builds run these tests with only their own
// module copied in, so a fixed relative path resolves differently there.
func loadServiceContract(t *testing.T) serviceContract {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if raw, err := os.ReadFile(candidate); err == nil {
			var contract serviceContract
			if err := json.Unmarshal(raw, &contract); err != nil {
				t.Fatalf("parse contract: %v", err)
			}
			return contract
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Never skip: an unfindable contract means the two sides are unchecked.
	t.Fatal("docs/contracts/agent-server.json not found; the service vocabulary is unverified")
	return serviceContract{}
}

// Every kind, signal and reason this agent can put on a service is one the
// contract names, and every one the contract names is one this agent can
// produce. A string outside the contract is a field the server was never
// tested to accept, and a string the contract names and nothing emits hides a
// missed rollout.
func TestServiceVocabularyMatchesTheContract(t *testing.T) {
	contract := loadServiceContract(t)
	kinds := make([]string, 0, len(serviceKinds))
	for _, kind := range serviceKinds {
		kinds = append(kinds, string(kind))
	}
	reasons := make([]string, 0, len(unreadableReasons))
	for _, reason := range unreadableReasons {
		reasons = append(reasons, string(reason))
	}
	signals := func(list []PathSignal) []string {
		out := make([]string, 0, len(list))
		for _, signal := range list {
			out = append(out, string(signal))
		}
		return out
	}
	for _, pair := range []struct {
		what           string
		mine, document []string
	}{
		{"serviceKinds", kinds, contract.Kinds},
		{"serviceDataSignals", signals(dataSignals), contract.DataSignals},
		{"serviceConfigSignals", signals(configSignals), contract.ConfigSignals},
		{"serviceUnreadableReasons", reasons, contract.UnreadableReasons},
	} {
		mine, document := slices.Sorted(slices.Values(pair.mine)), slices.Sorted(slices.Values(pair.document))
		if !reflect.DeepEqual(mine, document) {
			t.Errorf("%s: the agent has %v, the contract has %v", pair.what, mine, document)
		}
	}
}

// A service an older agent reported carries the four columns and nothing else,
// and the server's service rules read exactly those. Renaming or re-meaning
// one of them breaks every rule silently.
func TestAServiceWithoutDiscoveryKeepsTheOriginalShape(t *testing.T) {
	encoded, err := json.Marshal(Service{Name: "nginx.service", Load: "loaded", Active: "active", Sub: "running"})
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"name": "nginx.service", "load": "loaded", "active": "active", "sub": "running"} {
		if row[key] != want {
			t.Errorf("%q = %v, want %v", key, row[key], want)
		}
	}
	// Nil is "the agent did not look", and it has to survive the round trip as
	// null rather than be dropped: the server tells it from an empty list.
	for _, key := range []string{"dataPaths", "configPaths"} {
		value, present := row[key]
		if !present || value != nil {
			t.Errorf("%q = %v (present %v), want a null", key, value, present)
		}
	}
}
