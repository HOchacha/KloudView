package inventory

import "testing"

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
