package inventory

import (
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
