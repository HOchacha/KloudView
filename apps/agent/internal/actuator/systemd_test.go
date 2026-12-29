package actuator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSystemd is enough of systemd to drive every branch of a fence: units
// with properties, verbs that change them, and the two ways a mask does not
// take -- a unit shadowed from /run, and a unit that keeps processes.
type fakeSystemd struct {
	mu    sync.Mutex
	units map[string]map[string]string
	calls []string
	fail  map[string]error
	// shadowed names a unit whose FragmentPath stays where it is after a mask,
	// which is what happens when a copy of the unit sits in /run/systemd/system.
	shadowed map[string]bool
	// keepsProcesses names a unit whose control group never empties.
	keepsProcesses map[string]bool
}

func newFakeSystemd() *fakeSystemd {
	return &fakeSystemd{
		units:          map[string]map[string]string{},
		fail:           map[string]error{},
		shadowed:       map[string]bool{},
		keepsProcesses: map[string]bool{},
	}
}

func (f *fakeSystemd) add(unit string, properties map[string]string) {
	base := map[string]string{
		"Id": unit, "LoadState": "loaded", "ActiveState": "active", "SubState": "running",
		"UnitFileState": "enabled", "FragmentPath": "/etc/systemd/system/" + unit,
		"MainPID": "4242", "ControlPID": "0", "ControlGroup": "/system.slice/" + unit,
		"NRestarts": "0", "Result": "success",
		"ActiveEnterTimestamp": "Mon 2026-12-29 10:00:00 UTC", "InvocationID": "aaaabbbbccccdddd",
	}
	for key, value := range properties {
		base[key] = value
	}
	f.units[unit] = base
}

func (f *fakeSystemd) run(_ context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args, " "))
	verb := args[0]
	unit := args[len(args)-1]
	if err := f.fail[verb+" "+unit]; err != nil {
		return "", err
	}
	properties, known := f.units[unit]
	switch verb {
	case "show":
		if !known {
			properties = map[string]string{"Id": unit, "LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}
		}
		var out strings.Builder
		for _, name := range unitProperties {
			fmt.Fprintf(&out, "%s=%s\n", name, properties[name])
		}
		return out.String(), nil
	case "restart", "start":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		if strings.HasPrefix(properties["UnitFileState"], "masked") {
			return "", fmt.Errorf("Unit %s is masked", unit)
		}
		properties["ActiveState"] = "active"
		properties["SubState"] = "running"
		properties["MainPID"] = "4343"
		properties["Result"] = "success"
		properties["ControlGroup"] = "/system.slice/" + unit
		return "", nil
	case "stop":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		properties["ActiveState"] = "inactive"
		properties["SubState"] = "dead"
		properties["MainPID"] = "0"
		if !f.keepsProcesses[unit] {
			properties["ControlGroup"] = ""
		}
		return "", nil
	case "mask":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		properties["UnitFileState"] = "masked"
		if !f.shadowed[unit] {
			properties["FragmentPath"] = "/dev/null"
		}
		return "", nil
	case "unmask":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		properties["UnitFileState"] = "disabled"
		properties["FragmentPath"] = "/etc/systemd/system/" + unit
		return "", nil
	}
	return "", fmt.Errorf("the fake does not know %q", verb)
}

func (f *fakeSystemd) called(verb, unit string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if strings.HasPrefix(call, verb+" ") && strings.HasSuffix(call, unit) {
			return true
		}
	}
	return false
}

// testHostOps is a hostOps over a fake systemd, a scratch /proc/net and a
// scratch cgroup tree.
func testHostOps(t *testing.T, systemd *fakeSystemd) (*hostOps, string) {
	t.Helper()
	root := t.TempDir()
	procNet := filepath.Join(root, "net")
	if err := os.MkdirAll(procNet, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// An empty table: nothing is listening unless a test says so.
	writeNetTable(t, procNet, "tcp", nil)
	host := &hostOps{
		systemctl:   "/usr/bin/systemctl",
		ip:          "/usr/sbin/ip",
		run:         systemd.run,
		cgroupRoots: []string{filepath.Join(root, "cgroup")},
		procNet:     procNet,
		fences:      &fenceStore{dir: filepath.Join(root, "fenced")},
		now:         time.Now,
		// No waiting in a unit test: each proof is read once, and the
		// giving-up branch is what the tests here exercise.
		settle:     0,
		promoteFor: 0,
		arp:        &fakeARP{},
	}
	return host, root
}

// writeNetTable writes a /proc/net/tcp in the kernel's own format, with one
// listening socket per port.
func writeNetTable(t *testing.T, dir, name string, ports []int) {
	t.Helper()
	var body strings.Builder
	body.WriteString("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n")
	for index, port := range ports {
		fmt.Fprintf(&body, "   %d: 00000000:%04X 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 0\n", index, port)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body.String()), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// writeCgroup puts processes in a unit's control group.
func writeCgroup(t *testing.T, root, controlGroup string, pids ...int) {
	t.Helper()
	dir := filepath.Join(root, "cgroup", controlGroup)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var body strings.Builder
	for _, pid := range pids {
		fmt.Fprintf(&body, "%d\n", pid)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(body.String()), 0o644); err != nil {
		t.Fatalf("write cgroup.procs: %v", err)
	}
}

func declaredUnit(unit string, ports ...int) DeclaredService {
	list := ports
	if list == nil {
		list = []int{}
	}
	return DeclaredService{Unit: unit, Restart: true, Start: true, Fence: true, Ports: &list}
}

// A restart reports what the unit says about itself, not only that systemctl
// exited zero.
func TestRestartReportsTheUnitAfterwards(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", map[string]string{"ActiveState": "failed", "MainPID": "0"})
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceRestart(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if facts["outcome"] != "restarted" || facts["activeState"] != "active" || facts["mainPid"] != "4343" {
		t.Fatalf("facts = %v", facts)
	}
}

// A restart that systemd accepted and that left the unit down is a failure,
// and the facts say what it is instead.
func TestRestartThatLeavesTheUnitDownFails(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	systemd.fail["restart kv-dract-target.service"] = fmt.Errorf("Job for kv-dract-target.service failed")
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceRestart(context.Background(), declaredUnit("kv-dract-target.service"))
	if err == nil {
		t.Fatal("a failed restart was reported as a success")
	}
	if facts["outcome"] != "not-restarted" {
		t.Fatalf("facts = %v", facts)
	}
}

// A unit this actuator is holding down is not started by accident. The
// refusal names the hold rather than letting systemd's "Unit is masked" read
// as a problem with the unit.
func TestStartRefusesAUnitThisActuatorIsHolding(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}
	_, err := host.ServiceStart(context.Background(), declaredUnit("kv-dract-target.service"))
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("start was not refused: %v", err)
	}
	if !strings.Contains(refusal.Reason, "held stopped") {
		t.Fatalf("reason = %s", refusal.Reason)
	}
}

// The whole of a fence: masked before it is stopped, and every proof read
// afterwards.
func TestFenceMasksBeforeItStopsAndProvesTheResult(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service", 19443))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" {
		t.Fatalf("facts = %v", facts)
	}
	for _, proof := range []string{"proofInactive", "proofHeld", "proofNoProcesses", "proofPortsClosed"} {
		if facts[proof] != "true" {
			t.Errorf("%s = %q", proof, facts[proof])
		}
	}
	// Mask first: between a stop and a mask a dependency, a timer or
	// Restart=always brings the service straight back.
	systemd.mu.Lock()
	order := append([]string(nil), systemd.calls...)
	systemd.mu.Unlock()
	maskAt, stopAt := -1, -1
	for index, call := range order {
		if strings.HasPrefix(call, "mask ") && maskAt < 0 {
			maskAt = index
		}
		if strings.HasPrefix(call, "stop ") && stopAt < 0 {
			stopAt = index
		}
	}
	if maskAt < 0 || stopAt < 0 || maskAt > stopAt {
		t.Fatalf("the order was %v", order)
	}
}

// A unit whose port something else still holds is not fenced, whatever
// systemctl said. The answer names the port.
func TestFenceIsNotFencedWhileThePortIsOpen(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, root := testHostOps(t, systemd)
	writeNetTable(t, filepath.Join(root, "net"), "tcp", []int{19443})
	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service", 19443))
	if err == nil {
		t.Fatal("a service whose port is still open was reported as fenced")
	}
	if facts["outcome"] != "not-fenced" || facts["portsOpen"] != "19443" || facts["proofPortsClosed"] != "false" {
		t.Fatalf("facts = %v", facts)
	}
	if !strings.Contains(err.Error(), "19443") {
		t.Errorf("the failure does not name the port: %v", err)
	}
}

// A unit with a copy in /run/systemd/system is masked without effect:
// systemd goes on loading the copy, so a dependency or a reboot can still
// start it. The proof is the fragment path, not the exit code of the mask.
func TestFenceIsNotFencedWhenTheMaskHasNoEffect(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", map[string]string{"FragmentPath": "/run/systemd/system/kv-dract-target.service"})
	systemd.shadowed["kv-dract-target.service"] = true
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err == nil {
		t.Fatal("a unit the mask did not reach was reported as fenced")
	}
	if facts["proofHeld"] != "false" || facts["outcome"] != "not-fenced" {
		t.Fatalf("facts = %v", facts)
	}
	if !strings.Contains(err.Error(), "/run/systemd/system") {
		t.Errorf("the failure does not name the file systemd loads: %v", err)
	}
}

// A unit whose processes outlive the stop is not fenced. The pids are in the
// answer, because they are what somebody has to go and look at.
func TestFenceIsNotFencedWhileProcessesRemain(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	systemd.keepsProcesses["kv-dract-target.service"] = true
	host, root := testHostOps(t, systemd)
	writeCgroup(t, root, "/system.slice/kv-dract-target.service", 9001, 9002)
	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err == nil {
		t.Fatal("a unit with processes left was reported as fenced")
	}
	if facts["proofNoProcesses"] != "false" || facts["processes"] != "9001,9002" {
		t.Fatalf("facts = %v", facts)
	}
}

// A fence of a unit that is not on the host is refused, not failed: nothing
// was touched and nothing was masked.
func TestFenceRefusesAUnitThatIsNotThere(t *testing.T) {
	systemd := newFakeSystemd()
	host, _ := testHostOps(t, systemd)
	_, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-ghost.service"))
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if systemd.called("mask", "kv-dract-ghost.service") {
		t.Error("a unit that is not there was masked")
	}
}

// An unfence puts back exactly what the fence changed.
func TestUnfenceReleasesWhatTheFencePutThere(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}
	facts, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if facts["outcome"] != "released" {
		t.Fatalf("facts = %v", facts)
	}
	if !systemd.called("unmask", "kv-dract-target.service") {
		t.Error("the unfence did not unmask the unit")
	}
	// It does not start the service. Letting a fenced service go and starting
	// it are two decisions.
	if systemd.units["kv-dract-target.service"]["ActiveState"] != "inactive" {
		t.Error("the unfence started the service")
	}
	// And the record is gone, so a second unfence has nothing to undo.
	if _, held := host.fences.get("kv-dract-target.service"); held {
		t.Error("the fence record outlived the unfence")
	}
}

// A unit a person had already masked keeps that mask. A recovery that
// quietly unmasked it would be overruling somebody.
func TestAUnitAPersonMaskedKeepsItsMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", map[string]string{
		"UnitFileState": "masked", "FragmentPath": "/dev/null",
		"ActiveState": "inactive", "SubState": "dead", "MainPID": "0", "ControlGroup": "",
	})
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["maskedByActuator"] != "false" || facts["wasUnitFileState"] != "masked" {
		t.Fatalf("facts = %v", facts)
	}
	if systemd.called("mask", "kv-dract-target.service") {
		t.Error("a unit that was already masked was masked again")
	}
	if _, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if systemd.called("unmask", "kv-dract-target.service") {
		t.Error("the unfence unmasked a unit a person had masked")
	}
	if systemd.units["kv-dract-target.service"]["UnitFileState"] != "masked" {
		t.Error("the unit lost the mask a person set")
	}
}

// An unfence of a unit nobody fenced says so and changes nothing, so a
// procedure whose undo runs twice is safe.
func TestUnfenceOfAUnitNobodyFencedChangesNothing(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	facts, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if facts["outcome"] != "not-fenced" {
		t.Fatalf("facts = %v", facts)
	}
	if systemd.called("unmask", "kv-dract-target.service") {
		t.Error("a unit nobody fenced was unmasked")
	}
}

// A fence killed in the middle leaves a record, so the unfence that follows
// still knows there is a mask to remove.
func TestAKilledFenceStillLeavesSomethingToUnfence(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	// The stop never happens: this is a fence killed between the mask and the
	// stop, which is the window the record exists for.
	systemd.fail["stop kv-dract-target.service"] = fmt.Errorf("killed")
	host, root := testHostOps(t, systemd)
	_, _ = host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	records := HeldFences(root)
	if len(records) != 1 || records[0].Unit != "kv-dract-target.service" || !records[0].MaskedByUs {
		t.Fatalf("held = %+v", records)
	}
	if _, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if len(HeldFences(root)) != 0 {
		t.Error("the hold outlived the unfence")
	}
}

// Ports are read from the kernel's own table. A port in the declaration with
// nothing listening is closed; one with a listener is not.
func TestListeningPortsReadsTheKernelTable(t *testing.T) {
	systemd := newFakeSystemd()
	host, root := testHostOps(t, systemd)
	writeNetTable(t, filepath.Join(root, "net"), "tcp", []int{80, 19443})
	writeNetTable(t, filepath.Join(root, "net"), "udp", []int{53})
	open, err := host.listeningPorts([]int{19443, 5432, 53})
	if err != nil {
		t.Fatalf("ports: %v", err)
	}
	if joinInts(open) != "53,19443" {
		t.Fatalf("open = %v", open)
	}
}

func asRefusal(err error, into *Refusal) bool {
	refusal, ok := err.(Refusal)
	if ok {
		*into = refusal
	}
	return ok
}
