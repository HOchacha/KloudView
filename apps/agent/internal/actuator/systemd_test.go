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
// take -- a unit shadowed from a directory higher in the load path, and a unit
// that keeps processes.
//
// It models one more thing, because the fence depends on it: the unit load
// path. A symlink to /dev/null at controlDir/<unit> is a mask systemd loads in
// preference to the unit's own file, which is what makes it the hold for a
// unit an ordinary mask cannot reach. That directory is a real directory in
// the test's scratch space and the real symlink code is what writes into it,
// so these tests run the code the host runs.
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
	// before is called with each verb before the fake carries it out, so a
	// test can see when the host was first touched.
	before func(verb string)
	// controlDir is the scratch stand-in for /etc/systemd/system.control, the
	// first directory in systemd's unit load path. reloaded is whether a
	// daemon-reload has been asked for since it last changed: systemd reads
	// that directory when it is told to, and a symlink nobody told it about
	// holds nothing.
	controlDir string
	reloaded   bool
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
		"UnitFileState": "enabled", "FragmentPath": "/usr/lib/systemd/system/" + unit,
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
	if f.before != nil {
		f.before(verb)
	}
	if verb == "daemon-reload" {
		f.reloaded = true
		return "", f.fail["daemon-reload"]
	}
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
		for name, value := range f.loadPath(unit, properties) {
			fmt.Fprintf(&out, "%s=%s\n", name, value)
		}
		return out.String(), nil
	case "restart", "start":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		if f.loadPath(unit, properties)["LoadState"] == "masked" {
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
		// systemd's own refusal, measured on a live host: a mask is a symlink
		// at /etc/systemd/system/<unit> and it will not be put over a file
		// already at that exact path. The unit's own file being elsewhere
		// under /etc is not in the way -- a template's file is at
		// /etc/systemd/system/<template>@.service and its instances mask
		// normally, which the same host settled.
		if properties["FragmentPath"] == etcUnitDir+unit {
			return "", fmt.Errorf("Failed to mask unit: File %s already exists", properties["FragmentPath"])
		}
		properties["UnitFileState"] = "masked"
		// What a live host reports: FragmentPath becomes the symlink's own
		// path, never /dev/null, and LoadState is what says the mask is in
		// force. A unit in /run/systemd/system does not shadow the mask,
		// because /etc outranks /run; a unit in /etc is the case above.
		properties["wasFragmentPath"] = properties["FragmentPath"]
		properties["FragmentPath"] = "/etc/systemd/system/" + unit
		if !f.shadowed[unit] {
			properties["LoadState"] = "masked"
		}
		return "", nil
	case "unmask":
		if !known {
			return "", fmt.Errorf("Unit %s not found", unit)
		}
		properties["UnitFileState"] = "disabled"
		properties["LoadState"] = "loaded"
		if was := properties["wasFragmentPath"]; was != "" {
			properties["FragmentPath"] = was
		} else {
			properties["FragmentPath"] = "/usr/lib/systemd/system/" + unit
		}
		return "", nil
	}
	return "", fmt.Errorf("the fake does not know %q", verb)
}

// loadPath is what systemd would answer about a unit once the load path is
// taken into account: a symlink to /dev/null in the control directory is
// loaded in preference to the unit's own file, and then LoadState says masked
// and FragmentPath is that symlink. Nothing is masked by a symlink systemd has
// not been told to read, so a reload has to have happened since.
func (f *fakeSystemd) loadPath(unit string, properties map[string]string) map[string]string {
	answer := map[string]string{}
	for _, name := range unitProperties {
		answer[name] = properties[name]
	}
	if f.controlDir == "" || !f.reloaded {
		return answer
	}
	path := filepath.Join(f.controlDir, unit)
	if target, err := os.Readlink(path); err != nil || target != devNull {
		return answer
	}
	answer["LoadState"] = "masked"
	answer["UnitFileState"] = "masked"
	answer["FragmentPath"] = path
	return answer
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
	// The stand-in for /etc/systemd/system.control. A real directory, because
	// the hold that goes in it is a real symlink written by the real code.
	controlDir := filepath.Join(root, "system.control")
	if err := os.MkdirAll(controlDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	systemd.controlDir = controlDir
	host := &hostOps{
		systemctl:   "/usr/bin/systemctl",
		ip:          "/usr/sbin/ip",
		run:         systemd.run,
		cgroupRoots: []string{filepath.Join(root, "cgroup")},
		procNet:     procNet,
		controlDir:  controlDir,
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

// A mask systemd accepted but is not acting on holds nothing. The proof is
// LoadState, which is systemd's own answer to "what would I load for this
// unit", and not the exit code of the mask or the unit file state the mask
// wrote. A fence that trusted either would report a bank's database held
// down while a timer could still start it.
//
// So the fence does not stop there: it goes on to the hold that outranks
// everything in the load path, and only a unit that neither hold reaches is
// reported as not fenced.
func TestAMaskSystemdIsNotActingOnIsEscalatedToAControlMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	systemd.shadowed["kv-dract-target.service"] = true
	host, root := testHostOps(t, systemd)

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
		t.Fatalf("facts = %v", facts)
	}
	// Both holds are on, and the record names both, because an unfence that
	// took off only the second would leave the first.
	records := HeldFences(root)
	if len(records) != 1 || len(records[0].Holds) != 2 {
		t.Fatalf("held = %+v", records)
	}
	if records[0].Holds[0] != HoldMask || records[0].Holds[1] != HoldControlMask {
		t.Fatalf("holds = %v", records[0].Holds)
	}
	if _, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if !systemd.called("unmask", "kv-dract-target.service") {
		t.Error("the unfence left the mask behind")
	}
	if _, err := os.Lstat(filepath.Join(root, "system.control", "kv-dract-target.service")); !os.IsNotExist(err) {
		t.Error("the unfence left the control-mask behind")
	}
}

// A unit that neither hold reaches is reported as not fenced, with the hold
// still in place and the facts saying what systemd answers.
func TestFenceIsNotFencedWhenNoHoldTakes(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	systemd.shadowed["kv-dract-target.service"] = true
	host, root := testHostOps(t, systemd)
	// Nothing systemd reads above /etc/systemd/system either: the control
	// directory is not there, which is a host whose installer never made it.
	if err := os.RemoveAll(filepath.Join(root, "system.control")); err != nil {
		t.Fatal(err)
	}

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err == nil {
		t.Fatalf("a mask systemd is not acting on was reported as a fence: %v", facts)
	}
	if !strings.Contains(err.Error(), "holds nothing") {
		t.Errorf("the failure does not say what systemd reports: %v", err)
	}
	// And it was not stopped. A service stopped with nothing holding it comes
	// back seconds later while the procedure believes it is down.
	if systemd.called("stop", "kv-dract-target.service") {
		t.Error("a unit that could not be held was stopped anyway")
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
		"UnitFileState": "masked", "LoadState": "masked",
		"FragmentPath": "/etc/systemd/system/kv-dract-target.service",
		"ActiveState":  "inactive", "SubState": "dead", "MainPID": "0", "ControlGroup": "",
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

// ---- the unit whose own file sits where a mask would go ----
//
// Found on a live host, not in a fake: an ordinary mask is a symlink at
// /etc/systemd/system/<unit>, and systemd refuses to put it over a unit file
// already at that path. That is every unit an operator wrote by hand and every
// unit a product installs there, databases included, so the fence has to have
// a second way to hold one.
//
// The second way is a symlink to /dev/null at
// /etc/systemd/system.control/<unit>. That directory is the first entry in
// systemd's unit load path, above /etc/systemd/system, so the mask is what
// systemd loads and LoadState reads masked exactly as it does for an ordinary
// mask. Measured on a live host and verified in systemd's documentation and
// source for 239, 249, 252 and 255.

// Such a unit is held, by a file under /etc that a reboot keeps, and the facts
// name the hold and the file it is.
func TestAUnitWhoseOwnFileIsWhereAMaskWouldGoIsHeldByAControlMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	control := filepath.Join(root, "system.control", "kv-dract-hand.service")

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-hand.service", 19443))
	if err != nil {
		t.Fatalf("a unit written by hand into /etc was not held: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
		t.Fatalf("facts = %v", facts)
	}
	if facts["hold"] != HoldControlMask || facts["holdPath"] != control {
		t.Fatalf("the answer does not name the hold: %v", facts)
	}
	// No ordinary mask was attempted: systemd would refuse it and the refusal
	// would read in the journal as a problem with the unit.
	if systemd.called("mask", "kv-dract-hand.service") {
		t.Errorf("an ordinary mask was tried on a unit whose own file is in the way: %v", systemd.calls)
	}
	// The hold is a symlink to /dev/null on disk, which is what survives a
	// reboot and a daemon-reload, and systemd was told to read it.
	target, err := os.Readlink(control)
	if err != nil || target != devNull {
		t.Fatalf("the hold is not a symlink to %s: %v %v", devNull, target, err)
	}
	if !systemd.reloaded {
		t.Error("systemd was never told to read the hold, so it holds nothing yet")
	}
	// The customer's own unit file is untouched.
	if systemd.units["kv-dract-hand.service"]["FragmentPath"] != "/etc/systemd/system/kv-dract-hand.service" {
		t.Error("the fence changed the file the customer wrote")
	}
}

// And the unfence takes that hold off, exactly and only that.
func TestUnfenceRemovesTheControlMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	control := filepath.Join(root, "system.control", "kv-dract-hand.service")
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-hand.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}

	facts, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-hand.service"))
	if err != nil {
		t.Fatalf("unfence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "released" {
		t.Fatalf("facts = %v", facts)
	}
	if _, err := os.Lstat(control); !os.IsNotExist(err) {
		t.Fatalf("%s outlived the unfence: %v", control, err)
	}
	// It does not unmask: there was no mask of that kind to take off, and
	// `systemctl unmask` on such a unit exits zero having done nothing, which
	// would read in the journal as a release that worked.
	if systemd.called("unmask", "kv-dract-hand.service") {
		t.Error("the unfence ran an unmask that could not have released this hold")
	}
	if _, held := host.fences.get("kv-dract-hand.service"); held {
		t.Error("the record outlived the unfence")
	}
}

// A unit that can be held neither way is refused before anything is written
// and anything is touched. Stopping a service with nothing holding it is worse
// than refusing: a timer or Restart= brings it back seconds later while the
// procedure carries on believing it is down.
func TestAUnitNeitherHoldCanReachIsRefused(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	// The one directory systemd reads above /etc/systemd/system is not there.
	if err := os.RemoveAll(filepath.Join(root, "system.control")); err != nil {
		t.Fatal(err)
	}

	_, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-hand.service", 19443))
	var refusal Refusal
	if !asRefusal(err, &refusal) {
		t.Fatalf("a unit that cannot be held was not refused: %v", err)
	}
	// The operator is told which file is in the way and what to do about it.
	for _, want := range []string{"/etc/systemd/system/kv-dract-hand.service", "--actuator"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the reason does not say %q: %v", want, err)
		}
	}
	// Nothing was touched: not the unit, not the record.
	if systemd.called("mask", "kv-dract-hand.service") || systemd.called("stop", "kv-dract-hand.service") {
		t.Errorf("a refused fence still touched the unit: %v", systemd.calls)
	}
	if systemd.units["kv-dract-hand.service"]["ActiveState"] != "active" {
		t.Error("the service was stopped by a fence that refused")
	}
	if _, held := host.fences.get("kv-dract-hand.service"); held {
		t.Error("a refused fence left a record behind, so an unfence has work it should not have")
	}
}

// A unit a package installed is fenced, and the hold is a file under /etc
// that a reboot keeps.
func TestAPackageUnitIsFencedWithAHoldARebootKeeps(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service", 19443))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
		t.Errorf("facts = %v", facts)
	}
	// The hold is a mask under /etc, which is on disk and outlives a reboot.
	// /run would not, and /etc is the only place systemd will take one.
	if !strings.HasPrefix(facts["fragmentPath"], "/etc/systemd/system/") {
		t.Errorf("the hold is at %q, which a reboot would clear", facts["fragmentPath"])
	}
}

// An unfence says what the service is doing, read rather than assumed. A
// fence that never managed to stop it leaves it running, and "the service is
// still stopped" is the one sentence an operator must not be handed then.
func TestAnUnfenceSaysWhatTheServiceIsActuallyDoing(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	// A fence whose stop does nothing: the record is written, the mask goes
	// on, and the unit stays up.
	systemd.fail["stop kv-dract-target.service"] = fmt.Errorf("Job for kv-dract-target.service failed")
	_, _ = host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service", 19443))

	facts, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service", 19443))
	if err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if strings.Contains(facts["note2"], "still stopped") {
		t.Errorf("the unfence said the service is stopped while it is %s: %q", facts["activeState"], facts["note2"])
	}
	if !strings.Contains(facts["note2"], facts["activeState"]) {
		t.Errorf("the unfence does not say what the service is doing: %q (it is %s)", facts["note2"], facts["activeState"])
	}
}
