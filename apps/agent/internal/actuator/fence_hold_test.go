package actuator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The second way to hold a unit down, and what it is for.
//
// These tests need the seam the control directory is, so they do not compile
// against the commit before this work, where there was no second hold: such a
// unit was refused outright and the product could not fence a database a
// customer had written a unit for.

// A person's mask that systemd is not acting on does not hold the unit. The
// fence puts a hold of its own on top rather than trusting theirs, and the
// unfence takes off only its own, so the person's symlink is where they left
// it afterwards.
func TestAPersonsMaskThatHoldsNothingIsBackedByOurOwnHold(t *testing.T) {
	systemd := newFakeSystemd()
	// Masked, and shadowed by something higher in the load path, so systemd
	// still loads the unit: UnitFileState says masked and LoadState does not.
	systemd.add("kv-dract-target.service", map[string]string{"UnitFileState": "masked"})
	systemd.shadowed["kv-dract-target.service"] = true
	host, root := testHostOps(t, systemd)

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service"))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["hold"] != HoldControlMask {
		t.Fatalf("facts = %v", facts)
	}
	// No ordinary mask was tried: systemd would refuse to put a second symlink
	// at a path that already holds the person's.
	if systemd.called("mask", "kv-dract-target.service") {
		t.Errorf("a unit a person had masked was masked again: %v", systemd.calls)
	}
	if _, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if systemd.called("unmask", "kv-dract-target.service") {
		t.Error("the unfence took off the mask the person set")
	}
	if systemd.units["kv-dract-target.service"]["UnitFileState"] != "masked" {
		t.Error("the unit lost the mask a person set")
	}
	if _, err := os.Lstat(filepath.Join(root, "system.control", "kv-dract-target.service")); !os.IsNotExist(err) {
		t.Error("the unfence left its own hold behind")
	}
}

// Fencing a unit held by a control-mask twice keeps the one hold, says the
// unit was already held, and still releases in one unfence.
func TestASecondFenceOfAControlMaskedUnitKeepsTheOneHold(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-hand.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("first fence: %v", err)
	}
	facts, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("second fence: %v (%v)", err, facts)
	}
	if facts["alreadyHeld"] != "true" || facts["outcome"] != "fenced" || facts["fences"] != "2" {
		t.Fatalf("facts = %v", facts)
	}
	records := HeldFences(root)
	if len(records) != 1 || len(records[0].Holds) != 1 || records[0].Holds[0] != HoldControlMask {
		t.Fatalf("held = %+v", records)
	}
	if _, err := host.ServiceUnfence(context.Background(), unit); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "system.control", "kv-dract-hand.service")); !os.IsNotExist(err) {
		t.Error("the hold outlived the unfence")
	}
}

// A person who takes the hold off by hand in the middle of a recovery has not
// ended it. The next fence finds the unit startable again and puts the hold
// back, which is the whole reason a fence reads systemd rather than its own
// record to decide whether the unit is held.
func TestASecondFencePutsBackAControlMaskSomebodyRemoved(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-hand.service")
	control := filepath.Join(root, "system.control", "kv-dract-hand.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("first fence: %v", err)
	}
	if err := os.Remove(control); err != nil {
		t.Fatalf("hand removal: %v", err)
	}

	facts, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("second fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
		t.Fatalf("facts = %v", facts)
	}
	if target, err := os.Readlink(control); err != nil || target != devNull {
		t.Fatalf("the hold was not put back: %v %v", target, err)
	}
}

// A fence killed after the symlink and before systemd was told to read it
// leaves a unit that is not held. The next fence converges: it finds the
// symlink already there, asks for the reload, and proves the hold.
func TestAFenceKilledBeforeTheReloadConvergesOnTheNextOne(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-hand.service")
	// The reload never happens, which is a process killed between the symlink
	// and the request to read it.
	systemd.fail["daemon-reload"] = os.ErrClosed

	if _, err := host.ServiceFence(context.Background(), unit); err == nil {
		t.Fatal("a fence whose reload failed was reported as a success")
	}
	if systemd.called("stop", "kv-dract-hand.service") {
		t.Error("a unit that was not yet held was stopped")
	}
	if target, err := os.Readlink(filepath.Join(root, "system.control", "kv-dract-hand.service")); err != nil || target != devNull {
		t.Fatalf("the symlink was not left where the next fence would find it: %v %v", target, err)
	}

	delete(systemd.fail, "daemon-reload")
	facts, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("the fence after it did not converge: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" {
		t.Fatalf("facts = %v", facts)
	}
}

// A hold put on by an earlier build of this helper, which recorded one boolean
// where this one records which holds it put on, is still released by this one.
// A host fenced before an update has to be releasable after it.
func TestAHoldRecordedByAnEarlierBuildIsStillReleased(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", map[string]string{
		"UnitFileState": "masked", "LoadState": "masked",
		"FragmentPath": "/etc/systemd/system/kv-dract-target.service",
		"ActiveState":  "inactive", "SubState": "dead", "MainPID": "0", "ControlGroup": "",
	})
	host, root := testHostOps(t, systemd)
	// Exactly what the earlier build wrote: no holds, no count, maskedByUs.
	old := `{"unit":"kv-dract-target.service","at":"2026-12-01T00:00:00Z","wasUnitFileState":"enabled","wasMasked":false,"maskedByUs":true}`
	if err := os.MkdirAll(filepath.Join(root, fenceName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, fenceName, "kv-dract-target.service.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	record, held := host.fences.get("kv-dract-target.service")
	if !held || !record.hasHold(HoldMask) {
		t.Fatalf("an earlier build's record did not read as a mask: %+v", record)
	}
	if _, err := host.ServiceUnfence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if !systemd.called("unmask", "kv-dract-target.service") {
		t.Error("an earlier build's hold was not taken off")
	}
}

// An unfence with no record still takes off a control-mask it finds. That
// symlink is written by this helper and by nothing else on a host, so it is
// this actuator's whatever happened to the record, and leaving it would leave
// a unit held that nobody can release without reading the source.
func TestAnUnfenceWithNoRecordStillReleasesThisHelpersOwnControlMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-hand.service")
	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("fence: %v", err)
	}
	if err := os.Remove(filepath.Join(root, fenceName, "kv-dract-hand.service.json")); err != nil {
		t.Fatalf("remove the record: %v", err)
	}

	facts, err := host.ServiceUnfence(context.Background(), unit)
	if err != nil {
		t.Fatalf("unfence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "released" {
		t.Fatalf("facts = %v", facts)
	}
	if _, err := os.Lstat(filepath.Join(root, "system.control", "kv-dract-hand.service")); !os.IsNotExist(err) {
		t.Error("the hold outlived an unfence that could prove it was ours")
	}
}

// Nothing that is not this helper's own hold is ever replaced. The control
// directory is systemd's, and a file somebody put at the path a hold would
// take was put there deliberately. The fence refuses before it writes
// anything, so the host is exactly as it was found.
func TestAFenceWillNotReplaceSomethingElseAtTheHoldsPath(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	taken := filepath.Join(root, "system.control", "kv-dract-hand.service")
	if err := os.WriteFile(taken, []byte("# somebody's own file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-hand.service"))
	var refusal Refusal
	if !asRefusal(err, &refusal) {
		t.Fatalf("a fence over somebody else's file was not refused: %v", err)
	}
	if !strings.Contains(refusal.Reason, taken) {
		t.Errorf("the refusal does not name the file: %s", refusal.Reason)
	}
	raw, readErr := os.ReadFile(taken)
	if readErr != nil || string(raw) != "# somebody's own file\n" {
		t.Errorf("the file was replaced: %q %v", raw, readErr)
	}
	if systemd.called("stop", "kv-dract-hand.service") {
		t.Error("a refused fence stopped the service")
	}
	if _, held := host.fences.get("kv-dract-hand.service"); held {
		t.Error("a refused fence left a record behind")
	}
}

// What a reboot keeps. Nothing in a test can reboot a host, so what is
// asserted is the property a reboot turns on: the hold is a file on disk,
// under /etc, in a directory systemd reads before any other, and it is still
// there and still pointing at /dev/null after the actuator's own state is
// thrown away. A hold in /run would not survive, and /run is the only other
// place systemd takes a mask.
func TestTheHoldIsAFileARebootKeeps(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-hand.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}

	// The real path this stands in for is under /etc, which is on disk.
	if !strings.HasPrefix(controlUnitDir, "/etc/") {
		t.Fatalf("the hold's directory is %s, which a reboot would clear", controlUnitDir)
	}
	// Everything systemd needs is the symlink. Throw away the running state --
	// which is what a reboot does to /run and to this process -- and read it
	// back from the filesystem alone.
	control := filepath.Join(root, "system.control", "kv-dract-hand.service")
	target, err := os.Readlink(control)
	if err != nil || target != devNull {
		t.Fatalf("the hold is not a symlink to %s on disk: %v %v", target, err, control)
	}
	// And the record of it, which is what makes the release exact, is also a
	// file rather than something this process remembers.
	raw, err := os.ReadFile(filepath.Join(root, fenceName, "kv-dract-hand.service.json"))
	if err != nil {
		t.Fatalf("the record is not on disk: %v", err)
	}
	var record FenceRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("the record does not read back: %v", err)
	}
	if !record.hasHold(HoldControlMask) {
		t.Fatalf("the record does not say what holds the unit: %+v", record)
	}
}
