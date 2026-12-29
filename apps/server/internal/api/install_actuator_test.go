package api

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The actuator is the one installer option that lets anything on a host
// change at all, so these hold the installer to what it promises: the binary
// is root-owned and out of the agent's reach, the socket is the agent's group
// and nobody else's, the declaration starts empty, and a host that is told to
// drop the actuator loses it and is told what it let go of.

// runActuatorStep runs the installer's actuator functions against a scratch
// root with the want_actuator setting a test gives it. systemctl is never
// reached: the functions skip every real-host step when the root is not empty.
func runActuatorStep(t *testing.T, root, want string, before func(string)) string {
	t.Helper()
	for _, dir := range []string{"etc/kloudview", "etc/systemd/system", "var/lib/kloudview/bin", "usr/local/lib"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "var/lib/kloudview/bin/kloudview-agent"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write agent: %v", err)
	}
	if before != nil {
		before(root)
	}
	script := actuatorScript + "\nwant_actuator=" + want + "\nsettle_actuator \"$ROOT\"\nprintf '%s' \"$actuator_notes\"\n"
	command := exec.Command("sh", "-eu", "-c", script)
	command.Env = append(os.Environ(), "ROOT="+root)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("actuator step failed: %v\n%s", err, out)
	}
	return string(out)
}

func readUnder(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

func modeUnder(t *testing.T, root, name string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("stat %s: %v", name, err)
	}
	return info.Mode().Perm()
}

// With --actuator the helper is a copy of the verified binary, in a directory
// the agent account cannot write. That is the whole of what keeps the agent's
// self-update out of it: self-update writes /var/lib/kloudview/bin as the
// kloudview account, which can write neither this directory nor this file.
func TestActuatorIsARootOwnedCopyOutsideTheAgentsReach(t *testing.T) {
	root := t.TempDir()
	runActuatorStep(t, root, "1", nil)
	binary := "usr/local/lib/kloudview/kloudview-actuator"
	if readUnder(t, root, binary) != readUnder(t, root, "var/lib/kloudview/bin/kloudview-agent") {
		t.Fatal("the actuator is not a copy of the binary the installer verified")
	}
	if mode := modeUnder(t, root, binary); mode != 0o755 {
		t.Errorf("the actuator is mode 0%03o", mode)
	}
	if mode := modeUnder(t, root, "usr/local/lib/kloudview"); mode&0o022 != 0 {
		t.Errorf("the actuator's directory is mode 0%03o, writable by someone other than root", mode)
	}
	// Nothing under /var/lib/kloudview, which is the one tree the agent
	// account owns.
	if _, err := os.Stat(filepath.Join(root, "var/lib/kloudview/bin/kloudview-actuator")); err == nil {
		t.Error("the actuator was installed where the agent account can write it")
	}
	if mode := modeUnder(t, root, "var/lib/kloudview-actuator"); mode != 0o700 {
		t.Errorf("the actuator state directory is mode 0%03o", mode)
	}
}

// Nothing is allowed by default, and the installer says so rather than
// leaving an operator to find out from a refusal later.
func TestActuatorStartsAllowingNothing(t *testing.T) {
	root := t.TempDir()
	notes := runActuatorStep(t, root, "1", nil)
	declaration := strings.TrimSpace(readUnder(t, root, "etc/kloudview/actions.json"))
	if declaration != `{"version":1}` {
		t.Fatalf("the declaration starts as %q", declaration)
	}
	// 0600 root: the agent cannot read it either, so a compromised agent
	// learns nothing about what it might ask for.
	if mode := modeUnder(t, root, "etc/kloudview/actions.json"); mode != 0o600 {
		t.Errorf("the declaration is mode 0%03o", mode)
	}
	if !strings.Contains(notes, "allows nothing") || !strings.Contains(notes, "actions.json") {
		t.Errorf("the installer does not say the actuator allows nothing: %q", notes)
	}
	// A worked example beside it, which the actuator never reads.
	example := readUnder(t, root, "etc/kloudview/actions.json.example")
	for _, want := range []string{`"version": 1`, `"fence"`, `"ports"`, `"systemIdentifier"`, `"interface"`} {
		if !strings.Contains(example, want) {
			t.Errorf("the example does not show %s", want)
		}
	}
}

// A rerun never widens or narrows what an operator wrote.
func TestAReruntKeepsTheDeclarationAnOperatorWrote(t *testing.T) {
	root := t.TempDir()
	mine := `{"version":1,"services":[{"unit":"nginx.service","restart":true}]}`
	runActuatorStep(t, root, "1", func(root string) {
		if err := os.WriteFile(filepath.Join(root, "etc/kloudview/actions.json"), []byte(mine), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	})
	if got := readUnder(t, root, "etc/kloudview/actions.json"); got != mine {
		t.Fatalf("the declaration became %q", got)
	}
}

// The socket is the agent's group and nobody else's, it is created by systemd
// rather than by the actuator, and it is not on the network.
func TestTheSocketServesTheAgentGroupAlone(t *testing.T) {
	root := t.TempDir()
	runActuatorStep(t, root, "1", nil)
	socket := readUnder(t, root, "etc/systemd/system/kloudview-actuator.socket")
	for _, want := range []string{
		"ListenStream=/run/kloudview-actuator.sock",
		"SocketUser=root",
		"SocketGroup=kloudview",
		"SocketMode=0660",
	} {
		if !strings.Contains(socket, want) {
			t.Errorf("the socket unit is missing %q", want)
		}
	}
	// Nothing that would put it on a network.
	for _, never := range []string{"ListenDatagram=", "BindToDevice=", "ListenStream=0.0.0.0", "ListenStream=["} {
		if strings.Contains(socket, never) {
			t.Errorf("the socket unit holds %q", never)
		}
	}
}

// The unit is narrowed as far as the actions allow. What is left open is that
// it is root and talks to systemd, which no setting can take away.
func TestTheActuatorUnitIsHardened(t *testing.T) {
	root := t.TempDir()
	runActuatorStep(t, root, "1", nil)
	service := readUnder(t, root, "etc/systemd/system/kloudview-actuator.service")
	for _, want := range []string{
		"NoNewPrivileges=true",
		"CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW",
		"ProtectSystem=strict",
		"ReadWritePaths=/var/lib/kloudview-actuator",
		// The one path under /etc it may write: where a hold goes for a unit
		// whose own file is at /etc/systemd/system/<unit>. The dash is so a
		// host whose directory was removed still runs every other action.
		"ReadWritePaths=-/etc/systemd/system.control",
		"ProtectHome=true",
		"ProtectKernelModules=true",
		"ProtectKernelTunables=true",
		"ProtectControlGroups=true",
		"RestrictNamespaces=true",
		"RestrictSUIDSGID=true",
		"LockPersonality=true",
		"MemoryDenyWriteExecute=true",
		"SystemCallArchitectures=native",
		"RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_PACKET AF_INET AF_INET6",
		"StartLimitIntervalSec=0",
		"--peer kloudview",
	} {
		if !strings.Contains(service, want) {
			t.Errorf("the actuator unit is missing %q", want)
		}
	}
	// It runs the root-owned copy and never the agent's own binary, which the
	// kloudview account can replace.
	if !strings.Contains(service, "ExecStart=/usr/local/lib/kloudview/kloudview-actuator actuator serve") {
		t.Error("the unit does not run the root-owned copy")
	}
	if strings.Contains(service, "/var/lib/kloudview/bin") {
		t.Error("the unit runs something out of the directory the agent account owns")
	}
	// The customer's own unit files stay read-only to it. The hold for a unit
	// in there is a symlink one directory higher in systemd's load path, which
	// is why this grant can be the narrow one.
	if strings.Contains(service, "ReadWritePaths=/etc/systemd/system\n") {
		t.Error("the unit may write the directory the customer's own unit files are in")
	}
}

// The directory the second kind of hold goes in exists after an install. The
// actuator's own unit leaves the rest of /etc read-only and cannot create it,
// and a failover is the wrong moment to find that out.
func TestTheInstallerMakesTheDirectoryTheSecondHoldNeeds(t *testing.T) {
	root := t.TempDir()
	runActuatorStep(t, root, "1", nil)
	info, err := os.Stat(filepath.Join(root, "etc/systemd/system.control"))
	if err != nil {
		t.Fatalf("the directory a hold needs was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("etc/systemd/system.control is not a directory")
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Errorf("mode 0%03o; systemd makes this one 0755", perm)
	}
}

// Off by default: an install that did not ask for it gets nothing.
func TestWithoutTheOptionNothingIsInstalled(t *testing.T) {
	root := t.TempDir()
	notes := runActuatorStep(t, root, "0", nil)
	for _, name := range []string{
		"usr/local/lib/kloudview/kloudview-actuator",
		"etc/systemd/system/kloudview-actuator.socket",
		"etc/systemd/system/kloudview-actuator.service",
		"etc/kloudview/actions.json",
	} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s was installed without --actuator", name)
		}
	}
	if notes != "" {
		t.Errorf("notes = %q", notes)
	}
}

// A rerun without the option takes it off, lets go of whatever it was holding
// down, and says which units those were and that they are still stopped.
func TestARerunWithoutTheOptionRemovesItAndSaysWhatItLetGo(t *testing.T) {
	root := t.TempDir()
	runActuatorStep(t, root, "1", nil)
	// A helper that reports a unit it released, standing in for the real
	// binary's `actuator release`.
	held := "#!/bin/sh\n[ \"$1\" = actuator ] && [ \"$2\" = release ] && " +
		"echo 'kv-dract-target.service: the hold is gone and the service is still stopped (released). Start it with: systemctl start kv-dract-target.service'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(root, "usr/local/lib/kloudview/kloudview-actuator"), []byte(held), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	notes := runActuatorStep(t, root, "0", nil)
	for _, name := range []string{
		"usr/local/lib/kloudview/kloudview-actuator",
		"etc/systemd/system/kloudview-actuator.socket",
		"etc/systemd/system/kloudview-actuator.service",
	} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s survived --no-actuator", name)
		}
	}
	if !strings.Contains(notes, "kv-dract-target.service") || !strings.Contains(notes, "still stopped") {
		t.Errorf("the removal did not say what it let go of: %q", notes)
	}
	if !strings.Contains(notes, "journal and record are kept") {
		t.Errorf("the removal did not say what it kept: %q", notes)
	}
	// The journal and the record stay: they are this host's account of what it
	// was told to do, and an uninstall is not a reason to destroy it.
	if _, err := os.Stat(filepath.Join(root, "var/lib/kloudview-actuator")); err != nil {
		t.Errorf("the actuator's own record was destroyed by the uninstall: %v", err)
	}
}

// The whole script still parses, and says what the option does where an
// operator reading `curl ... | less` would find it.
func TestTheInstallerDocumentsWhatTheActuatorAdds(t *testing.T) {
	script := installScriptBody(t)
	for _, want := range []string{
		"--actuator",
		"--no-actuator",
		"WHAT THIS ADDS",
		"/etc/kloudview/actions.json",
		`settle_actuator ""`,
		`echo "actuator: $([ "$want_actuator" = 1 ] && echo on || echo off)"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the installer is missing %q", want)
		}
	}
}

// ---- taking the agent off a host ----

// Uninstalling the agent removes the actuator too, and lets go of anything it
// was holding down first. A host uninstalled with a service still fenced
// would be left with that service masked, no actuator to release it, and
// nothing on the host saying why it will not start. That is the one way this
// product can leave a bank worse off than it found it.
func TestTheActuatorMakesItsOwnDeclarationDirectory(t *testing.T) {
	// The option can be turned on long after the agent was installed, on a
	// host whose /etc/kloudview was never made, and the actuator refuses a
	// declaration whose directory anyone else can write. A live run found
	// this: the write failed with "Directory nonexistent" and the install
	// carried on without a declaration.
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var/lib/kloudview/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "var/lib/kloudview/bin/kloudview-agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runActuatorStep(t, root, "1", nil)
	if got := modeUnder(t, root, "etc/kloudview"); got&0o022 != 0 {
		t.Errorf("the declaration's directory is mode %#o, writable by someone other than root", got)
	}
	if readUnder(t, root, "etc/kloudview/actions.json") == "" {
		t.Error("no declaration was written")
	}
}

func TestUninstallingTheAgentTakesTheActuatorWithIt(t *testing.T) {
	script := uninstallScriptTemplate
	for _, want := range []string{
		"actuator release",
		"kloudview-actuator.socket",
		"kloudview-actuator.service",
		"/usr/local/lib/kloudview/kloudview-actuator",
		"/var/lib/kloudview-actuator",
		"/run/kloudview-actuator.sock",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the uninstaller does not deal with %s", want)
		}
	}
	// The release comes before anything is removed: releasing a hold needs the
	// binary that is about to be deleted.
	release := strings.Index(script, "actuator release")
	removal := strings.Index(script, "rm -f /usr/local/lib/kloudview/kloudview-actuator")
	if release < 0 || removal < 0 || release > removal {
		t.Errorf("the hold is let go at %d and the binary removed at %d, in that order", release, removal)
	}
	// And the agent's own unit is stopped after the actuator, not before: the
	// actuator is what the release talks to.
	agent := strings.Index(script, "systemctl disable --now kloudview-agent")
	if agent > 0 && agent < release {
		t.Error("the agent is taken down before the actuator has let go of anything")
	}
	// Every unit let go of is named, because letting a hold go does not start
	// a service and somebody has to decide that.
	if !strings.Contains(script, "has let them go") {
		t.Error("the uninstaller does not say which services it let go of")
	}
}

// A host that never had the actuator is still reported as clean, and a host
// that has only the actuator is not reported as clean.
func TestTheUninstallerNoticesAnActuatorWithNothingElse(t *testing.T) {
	if !strings.Contains(uninstallScriptTemplate, "[ -f /usr/local/lib/kloudview/kloudview-actuator ] && found=1") {
		t.Error("a host carrying only the actuator would be reported as having no agent")
	}
}
