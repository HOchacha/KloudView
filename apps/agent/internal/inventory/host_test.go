package inventory

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestParseFormattedContainers(t *testing.T) {
	items := parseFormattedContainers("abc123\tapi\tregistry/app:1\trunning\n", "podman")
	if len(items) != 1 || items[0].ID != "abc123" || items[0].Name != "api" || items[0].Image != "registry/app:1" || items[0].State != "running" || items[0].Runtime != "podman" {
		t.Fatalf("containers = %+v", items)
	}
	if items := parseFormattedContainers("invalid\n", "docker"); len(items) != 0 {
		t.Fatalf("invalid containers = %+v", items)
	}
}

func TestExecutableFromCmdlineDropsArguments(t *testing.T) {
	command := executableFromCmdline([]byte("/usr/bin/worker\x00--token\x00secret-value\x00"))
	if command != "/usr/bin/worker" {
		t.Fatalf("command = %q", command)
	}
}

// containerReads answers the runtimes a test names and records what was asked.
type containerReads struct {
	answers map[string]struct {
		output string
		result commandResult
	}
	asked []string
}

func (c *containerReads) read(report bool, name string, args ...string) (string, commandResult) {
	c.asked = append(c.asked, name)
	answer, known := c.answers[name]
	if !known {
		return "", commandMissing
	}
	return answer.output, answer.result
}

func answers(pairs map[string]commandResult, outputs map[string]string) *containerReads {
	reads := &containerReads{answers: map[string]struct {
		output string
		result commandResult
	}{}}
	for name, result := range pairs {
		reads.answers[name] = struct {
			output string
			result commandResult
		}{output: outputs[name], result: result}
	}
	return reads
}

// A runtime that is installed and will not answer -- a daemon that is down, a
// socket the agent is refused -- produces the same empty output as a host with
// no runtime at all. Only one of those is a host with no containers, so the
// refusal is reported and the other is not.
func TestARefusedContainerRuntimeIsReportedRatherThanReadAsNoContainers(t *testing.T) {
	reads := answers(
		map[string]commandResult{"docker": commandFailed, "podman": commandRan, "nerdctl": commandMissing},
		map[string]string{"podman": "abc123\tapi\tregistry/app:1\trunning\n"},
	)
	items, unreadable := containers(reads.read)
	if len(unreadable) != 1 || unreadable[0] != "docker" {
		t.Fatalf("unreadable runtimes = %v, want docker alone: podman answered and nerdctl is not installed", unreadable)
	}
	// What the runtime that did answer reported is still reported.
	if len(items) != 1 || items[0].Runtime != "podman" {
		t.Fatalf("containers = %+v", items)
	}
}

// A host with no container runtime installed is a host without one, not a host
// whose containers could not be read. Saying otherwise would put a warning on
// every node in the fleet that runs none.
func TestAHostWithNoContainerRuntimeReportsNothingUnreadable(t *testing.T) {
	items, unreadable := containers(answers(map[string]commandResult{}, nil).read)
	if len(unreadable) != 0 || len(items) != 0 {
		t.Fatalf("a host with no runtime = %+v unreadable %v", items, unreadable)
	}
}

// containerd is read through ctr only to catch what no higher-level runtime
// reported, and its socket is root-owned with no group to join, so an
// unprivileged agent is always refused there. That costs nothing where docker
// has already listed the same containers, and is worth reporting only where it
// leaves the agent with none at all.
func TestContainerdIsReportedOnlyWhenNothingElseAnswered(t *testing.T) {
	covered := answers(
		map[string]commandResult{"docker": commandRan, "ctr": commandFailed},
		map[string]string{"docker": "abc123\tapi\tregistry/app:1\trunning\n"},
	)
	if _, unreadable := containers(covered.read); len(unreadable) != 0 {
		t.Fatalf("a refused ctr beside a working docker = %v, want nothing", unreadable)
	}
	alone := answers(map[string]commandResult{"ctr": commandFailed}, nil)
	items, unreadable := containers(alone.read)
	if len(unreadable) != 1 || unreadable[0] != "containerd" || len(items) != 0 {
		t.Fatalf("a refused ctr and nothing else = %+v unreadable %v, want containerd", items, unreadable)
	}
}

// The three outcomes a collection command has, read from real commands: one
// that is not installed, one that is and fails, and one that answers. An empty
// output is all three until something tells them apart.
func TestACommandSaysWhetherItIsInstalledAndWhetherItRan(t *testing.T) {
	reportedFailuresMu.Lock()
	reportedFailures = map[string]bool{}
	reportedFailuresMu.Unlock()

	if _, result := runCommand(false, "kloudview-no-such-command"); result != commandMissing {
		t.Errorf("a command the host does not have = %v, want commandMissing", result)
	}
	if _, result := runCommand(false, "false"); result != commandFailed {
		t.Errorf("an installed command that fails = %v, want commandFailed", result)
	}
	output, result := runCommand(false, "echo", "hello")
	if result != commandRan || strings.TrimSpace(output) != "hello" {
		t.Errorf("a command that answers = %q %v", output, result)
	}
}

// The agent reports the allow list it was configured with, so the console can
// say before anybody asks for a recovery whether this host will even permit
// the restart. It reports and never widens: the list goes on the wire sorted,
// de-duplicated and bounded, and nothing here or on the server can add to it.
func TestTheRestartAllowListIsReportedSortedDeduplicatedAndBounded(t *testing.T) {
	got, truncated := allowedServiceNames([]string{"redis.service", "nginx.service", "redis.service", " postgresql.service "})
	want := []string{"nginx.service", "postgresql.service", "redis.service"}
	if !slices.Equal(got, want) {
		t.Errorf("allowed services = %v, want %v", got, want)
	}
	if truncated {
		t.Error("three names reported as cut at a cap of 64")
	}

	// A name past the unit-name cap is dropped whole rather than cut: a cut
	// name is a different unit, and the server compares these by name.
	long := strings.Repeat("a", serviceNameLimit+1) + ".service"
	if got, _ := allowedServiceNames([]string{"nginx.service", long}); !slices.Equal(got, []string{"nginx.service"}) {
		t.Errorf("with an over-long name = %v, want nginx.service alone", got)
	}
	if got, _ := allowedServiceNames([]string{strings.Repeat("a", serviceNameLimit)}); len(got) != 1 {
		t.Errorf("a name exactly at the cap was dropped: %v", got)
	}

	// Past the cap the list stops. It is sorted first, so which names a node
	// reports is the same on every beat rather than whatever order the
	// environment happened to hold.
	many := make([]string, 0, allowedServiceLimit+10)
	for i := range allowedServiceLimit + 10 {
		many = append(many, fmt.Sprintf("unit-%03d.service", i))
	}
	capped, cut := allowedServiceNames(many)
	if len(capped) != allowedServiceLimit {
		t.Fatalf("%d names reported from %d, want %d", len(capped), len(many), allowedServiceLimit)
	}
	if capped[0] != "unit-000.service" || !slices.IsSorted(capped) {
		t.Errorf("the capped list is not the sorted head: %v", capped[:3])
	}
	// A dropped name reads to the console as a service this host will not
	// restart. Unreported, it would send an operator to widen a list that
	// already holds the service in front of them.
	if !cut {
		t.Errorf("%d names were dropped and nothing said so", len(many)-len(capped))
	}
	// Collect is what puts the answer on the wire, so the flag is read back
	// off a host Collect built. Asserting it on a Host assembled here would
	// pass with the wiring removed, which is how this test was first written
	// and how a mutation caught it.
	row := hostRow(t, Collect(many))
	if row["allowedServicesTruncated"] != true {
		t.Errorf("allowedServicesTruncated = %v, want true", row["allowedServicesTruncated"])
	}
	if list, ok := row["allowedServices"].([]any); !ok || len(list) != allowedServiceLimit {
		t.Errorf("allowedServices length = %v, want %d", row["allowedServices"], allowedServiceLimit)
	}
	row = hostRow(t, Collect([]string{"nginx.service"}))
	if _, present := row["allowedServicesTruncated"]; present {
		t.Error("a list that fits reported itself as cut")
	}
}

// Nil is "this agent did not say", which is an older agent, and [] is "it said
// nothing is allowed". The server decides differently on each -- unknown is
// not no -- so the key carries no omitempty and the distinction survives the
// wire.
func TestAnAgentThatDoesNotSayItsAllowListSendsNullRatherThanNothing(t *testing.T) {
	// An agent too old to report one: the field is never set.
	row := hostRow(t, Host{Hostname: "node-01"})
	value, present := row["allowedServices"]
	if !present || value != nil {
		t.Errorf("allowedServices = %v (present %v), want a null", value, present)
	}

	// This agent always knows its own list, so a host with nothing allowed
	// says so with an empty list rather than with silence.
	empty, _ := allowedServiceNames(nil)
	row = hostRow(t, Host{Hostname: "node-01", AllowedServices: empty})
	list, ok := row["allowedServices"].([]any)
	if !ok || len(list) != 0 {
		t.Errorf("allowedServices = %v, want an empty list", row["allowedServices"])
	}

	one, _ := allowedServiceNames([]string{"nginx.service"})
	row = hostRow(t, Host{Hostname: "node-01", AllowedServices: one})
	if list, ok := row["allowedServices"].([]any); !ok || len(list) != 1 || list[0] != "nginx.service" {
		t.Errorf("allowedServices = %v, want nginx.service", row["allowedServices"])
	}
}

// hostRow is one host as it goes on the wire.
func hostRow(t *testing.T, host Host) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// The allow list has to reach the inventory from the one place that knows it,
// so this drives the real collection: the field being on the struct proves
// nothing about the path that fills it, and a node that does allow a restart
// reporting itself as a node that did not say is the one failure here that
// would be read as an older agent and quietly tolerated.
func TestCollectReportsTheAllowListItWasGiven(t *testing.T) {
	host := Collect([]string{"redis.service", "nginx.service", "nginx.service"})
	if !slices.Equal(host.AllowedServices, []string{"nginx.service", "redis.service"}) {
		t.Errorf("collected allowedServices = %s", showList(host.AllowedServices))
	}
	// Configured with nothing is still an answer, and it is not silence.
	switch host := Collect(nil); {
	case host.AllowedServices == nil:
		t.Error("a host with nothing allowed said nothing at all, which the server reads as an agent too old to say")
	case len(host.AllowedServices) != 0:
		t.Errorf("with nothing allowed = %s, want an empty list", showList(host.AllowedServices))
	}
}

// showList tells a list the agent did not report from one it reported empty,
// which %v spells the same way.
func showList(list []string) string {
	if list == nil {
		return "not reported"
	}
	return fmt.Sprintf("%v", list)
}
