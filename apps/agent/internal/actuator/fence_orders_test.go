package actuator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every order a fence, an unfence and a person's own mask can arrive in.
//
// A fence is asked for in an incident, which is where repeats, retries and a
// person working the same host by hand all happen at once. The hold has to
// survive all of it and the release has to keep working, so each order below
// is a test rather than a sentence in a document.
//
// These tests use no seam the fence did not already have: every one of them
// compiles and runs against the commit before this work, where it fails.

// Fencing twice must not lose the release. The second fence reads a unit this
// actuator already masked, and a fence that concluded from that a person had
// masked it would write MaskedByUs=false over its own record and leave the
// unit masked for good at the next unfence.
func TestASecondFenceKeepsTheHoldAndTheUnfenceStillReleasesIt(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-target.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("first fence: %v", err)
	}
	second, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("second fence: %v (%v)", err, second)
	}
	if second["outcome"] != "fenced" {
		t.Fatalf("the second fence did not report the unit held: %v", second)
	}
	// The record still says this actuator put the hold there, so the unfence
	// still has something to take away.
	records := HeldFences(root)
	if len(records) != 1 {
		t.Fatalf("held = %+v", records)
	}
	if !records[0].MaskedByUs {
		t.Fatalf("the second fence disowned its own hold: %+v", records[0])
	}

	if _, err := host.ServiceUnfence(context.Background(), unit); err != nil {
		t.Fatalf("unfence: %v", err)
	}
	if state := systemd.units["kv-dract-target.service"]["UnitFileState"]; strings.HasPrefix(state, "masked") {
		t.Fatalf("the unit is still %s after the unfence, so fencing twice lost the release", state)
	}
}

// The second fence says the unit was already held, because that is the one
// fact that tells a procedure its first fence had taken effect.
func TestASecondFenceSaysTheUnitWasAlreadyHeld(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, _ := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-target.service")

	first, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("first fence: %v", err)
	}
	if first["alreadyHeld"] == "true" {
		t.Fatalf("the first fence claimed the unit was already held: %v", first)
	}
	second, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("second fence: %v", err)
	}
	if second["alreadyHeld"] != "true" {
		t.Fatalf("the second fence does not say the unit was already held: %v", second)
	}
}

// What the unfence puts back is the state from before the FIRST fence. A
// second fence that overwrote it with the state its own first fence left
// behind would be recording its own work as the operator's.
func TestASecondFenceKeepsTheStateFromBeforeTheFirstFence(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", map[string]string{"UnitFileState": "enabled"})
	host, _ := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-target.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("first fence: %v", err)
	}
	// A person unmasks it by hand in between, which is the thing an operator
	// does when they do not know a recovery is under way.
	if _, err := systemd.run(context.Background(), "/usr/bin/systemctl", "unmask", "--", "kv-dract-target.service"); err != nil {
		t.Fatalf("hand unmask: %v", err)
	}
	facts, err := host.ServiceFence(context.Background(), unit)
	if err != nil {
		t.Fatalf("second fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
		t.Fatalf("the second fence did not put the hold back: %v", facts)
	}
	if facts["wasUnitFileState"] != "enabled" {
		t.Fatalf("the record now says the unit was %q before the fence; it was enabled", facts["wasUnitFileState"])
	}
}

// A unit that is held by a mask with nothing left to say where it came from is
// never answered "not fenced". The unit is down and cannot be started, and an
// operator told otherwise would bring a second primary up beside it.
func TestAnUnfenceNeverSaysNotFencedAboutAUnitThatIsHeld(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-target.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("fence: %v", err)
	}
	// The record is gone: a disk that was restored from a backup taken before
	// the fence, or a directory somebody cleared.
	if err := os.Remove(filepath.Join(root, fenceName, "kv-dract-target.service.json")); err != nil {
		t.Fatalf("remove the record: %v", err)
	}

	facts, _ := host.ServiceUnfence(context.Background(), unit)
	if facts["outcome"] == "not-fenced" {
		t.Fatalf("a unit that is masked and cannot be started was reported as not fenced: %v", facts)
	}
	// And the answer tells a person what to look at, because deciding whose
	// mask it is is now theirs to do.
	if !strings.Contains(strings.Join(valuesOf(facts), " "), "systemctl unmask") {
		t.Fatalf("the answer does not say how a person can release it: %v", facts)
	}
}

// A record that does not parse is not read as permission to unmask. The one
// thing an unfence must never do is take away a mask a person set, and a
// record nobody can read says nothing about who set it.
func TestAnUnreadableRecordIsNotTakenAsOurOwnMask(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, root := testHostOps(t, systemd)
	unit := declaredUnit("kv-dract-target.service")

	if _, err := host.ServiceFence(context.Background(), unit); err != nil {
		t.Fatalf("fence: %v", err)
	}
	record := filepath.Join(root, fenceName, "kv-dract-target.service.json")
	if err := os.WriteFile(record, []byte("{half a rec"), 0o600); err != nil {
		t.Fatalf("corrupt the record: %v", err)
	}

	facts, _ := host.ServiceUnfence(context.Background(), unit)
	if systemd.called("unmask", "kv-dract-target.service") {
		t.Fatalf("an unreadable record was taken as this actuator's own mask and the unit was unmasked: %v", facts)
	}
	if facts["outcome"] == "not-fenced" || facts["outcome"] == "released" {
		t.Fatalf("outcome = %q; the unit is held and nothing says by whom", facts["outcome"])
	}
}

// A template instance whose template lives in /etc/systemd/system masks the
// ordinary way: the mask is a symlink at the INSTANCE's path, and the
// template's path is not that path. Refusing it would turn every per-instance
// database and per-tenant service into a unit this product cannot fence.
func TestATemplateInstanceWhoseTemplateLivesInEtcIsFenced(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-tpl@one.service", map[string]string{
		"FragmentPath":  "/etc/systemd/system/kv-dract-tpl@.service",
		"UnitFileState": "static",
		"ControlGroup":  "/system.slice/system-kv\\x2ddract\\x2dtpl.slice/kv-dract-tpl@one.service",
	})
	host, _ := testHostOps(t, systemd)

	facts, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-tpl@one.service"))
	if err != nil {
		t.Fatalf("a template instance was not fenced: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" {
		t.Fatalf("facts = %v", facts)
	}
}

// A declaration that names an alias is refused before anything is touched. A
// hold put on an alias holds only that name: systemd keeps loading the unit
// under its real name, and a start by the real name still runs the service.
// Measured on a live host, systemd 255.
func TestFenceRefusesAnAliasAndNamesTheUnitToDeclare(t *testing.T) {
	systemd := newFakeSystemd()
	// What a live host answers for an alias: systemd reports the unit under its
	// real name whichever of its names you ask about.
	systemd.add("kv-dract-alias.service", map[string]string{"Id": "kv-dract-real.service"})
	host, _ := testHostOps(t, systemd)

	_, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-alias.service"))
	var refusal Refusal
	if !asRefusal(err, &refusal) {
		t.Fatalf("a fence of an alias was not refused: %v", err)
	}
	if !strings.Contains(refusal.Reason, "kv-dract-real.service") {
		t.Fatalf("the refusal does not name the unit to declare: %s", refusal.Reason)
	}
	if systemd.called("mask", "kv-dract-alias.service") || systemd.called("stop", "kv-dract-alias.service") {
		t.Fatalf("a refused fence still touched the host: %v", systemd.calls)
	}
}

func valuesOf(facts map[string]string) []string {
	values := make([]string, 0, len(facts))
	for _, value := range facts {
		values = append(values, value)
	}
	return values
}
