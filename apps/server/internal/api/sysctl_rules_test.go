package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const swappinessRule = `{"name":"Kernel tuning","kind":"sysctl","sysctls":[{"key":"vm.swappiness","expected":"10"},{"key":"net.ipv4.tcp_rmem","expected":"4096 131072 6291456"}],"duration":"0s","severity":"warning","enabled":true}`

// sysctls is an inventory's sysctls list holding these rows.
func sysctls(rows string) string { return `"sysctls":[` + rows + `]` }

// The kernel prints tcp_rmem with tabs and a newline; that is the value the
// rule expects, and a different swappiness is not.
func TestASysctlRuleFiresOnAMismatchAndResolvesOnAMatch(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(swappinessRule)
	rmem := `{"key":"net.ipv4.tcp_rmem","value":"4096\t131072\t6291456\n"}`

	f.inventory(sysctls(`{"key":"vm.swappiness","value":"60"},` + rmem))
	alerts := f.alerts()
	got := alerts["vm.swappiness"]
	if len(alerts) != 1 || got.Status != "firing" || got.Summary != "sysctl vm.swappiness is 60, expected 10" || got.ResourceID != f.agent.Agent.NodeID {
		t.Fatalf("alerts = %+v, want vm.swappiness firing alone", alerts)
	}

	f.inventory(sysctls(`{"key":"vm.swappiness","value":"010"},` + rmem))
	if got := f.alerts()["vm.swappiness"]; got.Status != "resolved" {
		t.Fatalf("after swappiness became 10: %+v, want resolved", got)
	}
}

// A key the kernel does not have fires: whatever the rule relies on, a
// module such as br_netfilter, is missing.
func TestASysctlTheKernelLacksFires(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Bridge filter","kind":"sysctl","sysctls":[{"key":"net.bridge.bridge-nf-call-iptables","expected":"1"}],"duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(sysctls(`{"key":"net.bridge.bridge-nf-call-iptables","error":"absent"}`))
	if got := f.alerts()["net.bridge.bridge-nf-call-iptables"]; got.Status != "firing" || got.Summary != "sysctl net.bridge.bridge-nf-call-iptables is not in this kernel, expected 1" {
		t.Fatalf("alerts = %+v, want the bridge key firing as absent", f.alerts())
	}
}

// A key the agent did not send, from an agent older than sysctl rules or one
// never asked for it, or could not read, is unknown: it neither raises an
// alert nor resolves one already firing.
func TestASysctlNotCollectedIsUnknownAndNeitherFiresNorResolves(t *testing.T) {
	for name, inventory := range map[string]string{
		"an agent without the list": `"processes":[]`,
		"a key not in the list":     sysctls(`{"key":"net.ipv4.tcp_rmem","value":"4096 131072 6291456"}`),
		"a key it could not read":   sysctls(`{"key":"vm.swappiness","error":"unreadable"},{"key":"net.ipv4.tcp_rmem","value":"4096 131072 6291456"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(swappinessRule)
			f.inventory(inventory)
			if got := f.alerts(); len(got) != 0 {
				t.Fatalf("raised %+v", got)
			}

			f.inventory(sysctls(`{"key":"vm.swappiness","value":"60"}`))
			f.inventory(inventory)
			if got := f.alerts()["vm.swappiness"]; got.Status != "firing" {
				t.Fatalf("a firing alert was resolved by %s: %+v", name, got)
			}
			for _, row := range f.sysctlWatches() {
				if row.Target == "vm.swappiness" && (row.State != "unknown" || row.Expected != "10" || row.Actual != "") {
					t.Fatalf("watch row %+v, want vm.swappiness unknown expecting 10", row)
				}
			}
		})
	}
}

// An inventory that arrived before the rule and is now past twice the
// collection cadence says nothing of now.
func TestASysctlRuleWaitsForAFreshInventory(t *testing.T) {
	f := newServiceFixture(t)
	seen := time.Now().UTC()
	f.inventory(sysctls(`{"key":"vm.swappiness","value":"60"}`))
	inventory, _ := f.memory.Inventory(f.agent.Agent.ID)
	inventory.ObservedAt = seen.Add(-11 * time.Minute)
	f.memory.PutInventory(inventory)
	f.rule(swappinessRule)

	f.heartbeatAt(seen)
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("judged on an 11-minute-old inventory: %+v", got)
	}
	for _, row := range f.sysctlWatches() {
		if row.State != "unknown" {
			t.Fatalf("watch row %+v on a stale inventory, want unknown", row)
		}
	}
}

type sysctlWatch struct {
	Kind, Target, State, Expected, Actual string
	Healthy                               bool
}

func (f *serviceFixture) sysctlWatches() []sysctlWatch {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "")
	var body struct{ Items []sysctlWatch }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("watches = %d %s", got.Code, got.Body.String())
	}
	return body.Items
}

// The node's watch list shows each key with the value expected and the one
// the kernel holds, written one way.
func TestANodesWatchesShowEachSysctlsExpectedAndActualValue(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(swappinessRule)
	f.inventory(sysctls(`{"key":"vm.swappiness","value":"60\n"},{"key":"net.ipv4.tcp_rmem","value":"4096\t131072\t6291456\n"}`))
	want := []sysctlWatch{
		{Kind: "sysctl", Target: "vm.swappiness", State: "mismatch", Expected: "10", Actual: "60"},
		{Kind: "sysctl", Target: "net.ipv4.tcp_rmem", State: "match", Expected: "4096 131072 6291456", Actual: "4096 131072 6291456", Healthy: true},
	}
	got := f.sysctlWatches()
	if len(got) != len(want) {
		t.Fatalf("watches = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSysctlRulesAreValidated(t *testing.T) {
	rule := func(targets ...domain.SysctlTarget) domain.AlertRule {
		return domain.AlertRule{Name: "r", Kind: domain.RuleKindSysctl, Duration: "1m", Severity: "warning", Sysctls: targets}
	}
	key := func(key string) domain.AlertRule { return rule(domain.SysctlTarget{Key: key, Expected: "1"}) }
	for name, r := range map[string]domain.AlertRule{
		"swappiness":          key("vm.swappiness"),
		"a per-interface key": key("net.ipv4.conf.eth0.rp_filter"),
		"a hyphenated key":    key("net.bridge.bridge-nf-call-iptables"),
		"several words":       rule(domain.SysctlTarget{Key: "net.ipv4.tcp_rmem", Expected: "4096\t131072 6291456"}),
	} {
		if err := validateAlertRule(r); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	mixed := key("vm.swappiness")
	mixed.Mounts = []string{"/data"}
	for name, r := range map[string]domain.AlertRule{
		"no key":                   rule(),
		"a wildcard":               key("net.ipv4.conf.*.rp_filter"),
		"a path":                   key("vm/swappiness"),
		"a climb out of /proc/sys": key("vm...swappiness"),
		"one word":                 key("swappiness"),
		"upper case":               key("VM.swappiness"),
		"kernel.random":            key("kernel.random.boot_id"),
		"kernel.random itself":     key("kernel.random"),
		"a secret":                 key("net.ipv4.tcp_fastopen_secret"),
		"a key ending in _key":     key("net.ipv4.tcp_fastopen_key"),
		"no expected value":        rule(domain.SysctlTarget{Key: "vm.swappiness", Expected: " \t"}),
		"a control character":      rule(domain.SysctlTarget{Key: "vm.swappiness", Expected: "1\x00"}),
		"a long expected value":    rule(domain.SysctlTarget{Key: "vm.swappiness", Expected: string(make([]byte, 300))}),
		"a key twice":              rule(domain.SysctlTarget{Key: "vm.swappiness", Expected: "1"}, domain.SysctlTarget{Key: "vm.swappiness", Expected: "2"}),
		"another kind's target":    mixed,
	} {
		if err := validateAlertRule(r); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSysctlValuesCompareWordByWordAndIntegersByValue(t *testing.T) {
	for _, c := range []struct {
		expected, actual string
		want             bool
	}{
		{"10", "10\n", true},
		{"10", "010", true},
		{"0", "-0", true},
		{"-1", "-1", true},
		{"18446744073709551615", "18446744073709551615", true},
		{"4096 131072 6291456", "4096\t131072\t6291456\n", true},
		{"1", "0", false},
		{"-1", "1", false},
		{"4096 131072", "4096 131072 6291456", false},
		{"cubic", "cubic", true},
		{"cubic", "bbr", false},
		{"1.0", "1", false},
	} {
		if got := domain.SysctlMatches(c.expected, c.actual); got != c.want {
			t.Errorf("%q against %q: %v, want %v", c.expected, c.actual, got, c.want)
		}
	}
}
