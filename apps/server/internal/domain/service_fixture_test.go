package domain

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The diagnosis fixtures are real output, captured on a host running systemd
// 255 with `systemctl show` and `systemctl list-units --type=service --all`
// against six units left in the states a recovery has to tell apart. Nothing
// here is invented: testdata/systemctl-show.txt and
// testdata/systemctl-list-units.txt are the files the capture wrote, and the
// readers below turn them into the same shapes the agent sends and the API
// builds, so a rule that only works on output somebody imagined fails here.

// systemdTimestamp is how systemd prints ActiveEnterTimestamp and its
// siblings. It prints nothing after the "=" when the unit has never been in
// that state, which is why an unparseable value is absent and never a zero.
const systemdTimestamp = "Mon 2006-01-02 15:04:05 MST"

// fixtureNow is a moment just after the capture, so the crash loop's last
// state change falls inside CrashLoopWindow and the others' do not matter.
var fixtureNow = time.Date(2026, 12, 29, 11, 40, 30, 0, time.UTC)

// showRecords reads `systemctl show` output into one property map per unit,
// keyed by the unit's Id.
func showRecords(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/systemctl-show.txt")
	if err != nil {
		t.Fatalf("the captured systemctl output is missing: %v", err)
	}
	records := map[string]map[string]string{}
	for _, block := range strings.Split(string(raw), "\n\n") {
		record := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
			key, value, found := strings.Cut(line, "=")
			if found {
				record[key] = value
			}
		}
		if id := record["Id"]; id != "" {
			records[id] = record
		}
	}
	if len(records) == 0 {
		t.Fatal("no units were read from the captured systemctl show output")
	}
	return records
}

// listedUnits reads `systemctl list-units --type=service --all`, which is the
// list the agent reports and therefore the only list this product sees. A unit
// that is not in it is absent as far as the node is concerned.
func listedUnits(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("testdata/systemctl-list-units.txt")
	if err != nil {
		t.Fatalf("the captured systemctl list-units output is missing: %v", err)
	}
	listed := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		if name, _, found := strings.Cut(strings.TrimSpace(line), " "); found {
			listed[name] = true
		}
	}
	return listed
}

// fixtureService turns one captured record into the service row and runtime
// the agent sends and readServices builds, so a test reads the host's real
// answer rather than one somebody typed.
func fixtureService(t *testing.T, record map[string]string) NodeService {
	t.Helper()
	service := NodeService{
		Name:        record["Id"],
		Kind:        ServiceUnit,
		State:       ObserveService(record["LoadState"], record["ActiveState"]),
		Sub:         record["SubState"],
		DependsOn:   fixtureRequires(record["Requires"]),
		NeedsMounts: strings.Fields(record["RequiresMountsFor"]),
		Runtime: ServiceRuntime{
			Reported:        true,
			Result:          record["Result"],
			UnitFileState:   record["UnitFileState"],
			ActiveEnterAt:   fixtureStamp(record["ActiveEnterTimestamp"]),
			InactiveEnterAt: fixtureStamp(record["InactiveEnterTimestamp"]),
		},
	}
	if raw, ok := record["NRestarts"]; ok && raw != "" {
		restarts := 0
		for _, digit := range raw {
			restarts = restarts*10 + int(digit-'0')
		}
		service.Runtime.Restarts = &restarts
	}
	return service
}

// fixtureRequires drops what the agent drops from Requires=: a .slice is a
// resource group and -.mount is the root filesystem, and neither tells a
// recovery plan anything.
func fixtureRequires(value string) []string {
	units := []string{}
	for _, unit := range strings.Fields(value) {
		if unit == "-.mount" || strings.HasSuffix(unit, ".slice") {
			continue
		}
		units = append(units, unit)
	}
	return units
}

func fixtureStamp(value string) *time.Time {
	parsed, err := time.Parse(systemdTimestamp, strings.TrimSpace(value))
	if err != nil {
		return nil
	}
	stamp := parsed.UTC()
	return &stamp
}

// fixtureGraph is every captured unit the node's list carries, which is what a
// dependency is resolved against.
func fixtureGraph(t *testing.T) ServiceGraph {
	t.Helper()
	records, listed := showRecords(t), listedUnits(t)
	graph := ServiceGraph{Services: map[string]NodeService{}, ServicesKnown: true, Mounts: map[string]bool{}, MountsKnown: true}
	for id, record := range records {
		if listed[id] {
			graph.Services[id] = fixtureService(t, record)
		}
	}
	return graph
}

// fixtureFacts is one captured unit as the API boundary would hand it to the
// rules: the node's own report, read a few seconds ago, by an agent that has
// just been heard from.
func fixtureFacts(t *testing.T, unit string) ServiceFacts {
	t.Helper()
	records, listed := showRecords(t), listedUnits(t)
	record, ok := records[unit]
	if !ok {
		t.Fatalf("%s is not in the captured systemctl output", unit)
	}
	facts := ServiceFacts{
		Now:         fixtureNow,
		NodeID:      "node-01",
		Known:       true,
		InventoryAt: fixtureNow.Add(-5 * time.Second),
		AgentSeenAt: fixtureNow.Add(-2 * time.Second),
	}
	if !listed[unit] {
		// systemd released the unit, so the node's list does not carry it and
		// the product cannot see it at all. That is the state finding 6 is
		// about, and it is what the API boundary builds for such a service.
		facts.Service = NodeService{Name: unit, Kind: ServiceUnit, State: ServiceAbsent}
		return facts
	}
	facts.Service = fixtureService(t, record)
	facts.Dependencies, _ = ResolveDependencies(facts.Service, fixtureGraph(t))
	return facts
}

// The capture has to hold the states the rules are written for, or the tests
// below are checking nothing. This is the one test that fails when somebody
// recaptures the fixtures into a different shape.
func TestTheCapturedSystemdOutputHoldsEveryStateTheRulesRead(t *testing.T) {
	records, listed := showRecords(t), listedUnits(t)
	cases := []struct {
		unit, active, sub, result string
		inList                    bool
	}{
		{"kv-drsvc-ok.service", "inactive", "dead", "success", true},
		{"kv-drsvc-flap.service", "failed", "failed", "exit-code", true},
		{"kv-drsvc-loop.service", "activating", "auto-restart", "exit-code", true},
		{"kv-drsvc-base.service", "failed", "failed", "exit-code", true},
		{"kv-drsvc-dep.service", "inactive", "dead", "success", true},
		// Not enabled and nothing references it, so systemd released it once it
		// was cleanly stopped and the node's list no longer carries it.
		{"kv-drsvc-static.service", "inactive", "dead", "success", false},
		{"ssh.service", "active", "running", "success", true},
	}
	for _, want := range cases {
		record, ok := records[want.unit]
		if !ok {
			t.Errorf("%s is not in the capture", want.unit)
			continue
		}
		if record["ActiveState"] != want.active || record["SubState"] != want.sub || record["Result"] != want.result {
			t.Errorf("%s is %s/%s/%s in the capture, expected %s/%s/%s", want.unit,
				record["ActiveState"], record["SubState"], record["Result"], want.active, want.sub, want.result)
		}
		if listed[want.unit] != want.inList {
			t.Errorf("%s in the unit list is %t, expected %t", want.unit, listed[want.unit], want.inList)
		}
	}
}

// A deliberately stopped service and one refused a start because a required
// unit failed are the same four properties. This is measured, not reasoned,
// and it is the sharpest limit of what the product can know about a service on
// its own: only the dependency's state tells the two apart.
func TestAStoppedServiceAndADependencyBlockedOneAreIdenticalProperties(t *testing.T) {
	records := showRecords(t)
	stopped, blocked := records["kv-drsvc-ok.service"], records["kv-drsvc-dep.service"]
	for _, property := range []string{"LoadState", "ActiveState", "SubState", "Result", "NRestarts"} {
		if stopped[property] != blocked[property] {
			t.Fatalf("the capture no longer shows the two as identical: %s is %q stopped and %q blocked",
				property, stopped[property], blocked[property])
		}
	}
	// The one property that does differ says nothing: dep has no
	// inactiveEnterAt because it never ran, not because it is still running.
	if stopped["InactiveEnterTimestamp"] == "" {
		t.Error("the stopped unit lost its inactiveEnterAt, so the fixture no longer shows the difference that is not a discriminator")
	}
	if blocked["InactiveEnterTimestamp"] != "" {
		t.Error("the blocked unit gained an inactiveEnterAt")
	}
}
