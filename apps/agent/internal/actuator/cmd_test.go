package actuator

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- what the check says before the first failover ----

// A unit declared for fencing that cannot be held is named by the check, with
// the reason and what to do. A mask is a symlink at /etc/systemd/system/<unit>
// and systemd will not put one over a unit file already there, so an operator
// has to find that out at install time rather than during a recovery.
func TestTheCheckNamesAUnitThatCannotBeHeld(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "actions.json")
	write := `{"version":1,"services":[{"unit":"kv-dract-pkg.service","restart":true,"fence":true,"ports":[]},{"unit":"kv-dract-hand.service","restart":true,"fence":true,"ports":[]}]}`
	if err := os.WriteFile(path, []byte(write), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := checkLoader
	checkLoader = rootOwned()
	t.Cleanup(func() { checkLoader = previous })

	var out, errs bytes.Buffer
	code := checkMain([]string{"--declaration", path, "--state", t.TempDir()}, &out, &errs)
	// systemd may not be reachable in a test, and a check that could not ask
	// is not a check that found a problem: both units then read as declared
	// and nothing is claimed about them.
	if code != 0 {
		t.Fatalf("check -> %d: %s%s", code, out.String(), errs.String())
	}
	text := out.String()
	for _, unit := range []string{"kv-dract-pkg.service", "kv-dract-hand.service"} {
		if !strings.Contains(text, unit) {
			t.Errorf("the check does not name %s: %s", unit, text)
		}
	}
	// Whatever systemd said, the check never says a unit cannot be held
	// without also saying why and what to do.
	if strings.Contains(text, "CANNOT BE HELD") {
		for _, want := range []string{"cannot be held down", "a fence of these units is refused"} {
			if !strings.Contains(text, want) {
				t.Errorf("the check says a unit cannot be held but not %q: %s", want, text)
			}
		}
	}
}

// Which of the two holds each declared unit would get, said at install time.
// The holds are not interchangeable -- one is taken off with `systemctl
// unmask` and the other is a file this helper removes -- so an operator
// planning a failover has to be able to read which is which off the check
// rather than infer it from a fence's answer during a recovery.
func TestTheCheckSaysHowEachDeclaredUnitWillBeHeld(t *testing.T) {
	systemd := newFakeSystemd()
	// A unit a package installed, which masks the ordinary way.
	systemd.add("kv-dract-pkg.service", nil)
	// A unit a customer wrote into /etc, where an ordinary mask cannot go.
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	// A name systemd answers about under another name.
	systemd.add("kv-dract-alias.service", map[string]string{"Id": "kv-dract-real.service"})
	host, _ := testHostOps(t, systemd)
	previousHost := checkHost
	checkHost = func(string) *hostOps { return host }
	t.Cleanup(func() { checkHost = previousHost })

	directory := t.TempDir()
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "actions.json")
	write := `{"version":1,"services":[` +
		`{"unit":"kv-dract-pkg.service","fence":true,"ports":[]},` +
		`{"unit":"kv-dract-hand.service","fence":true,"ports":[5432]},` +
		`{"unit":"kv-dract-alias.service","fence":true,"ports":[]}]}`
	if err := os.WriteFile(path, []byte(write), 0o600); err != nil {
		t.Fatal(err)
	}
	previousLoader := checkLoader
	checkLoader = rootOwned()
	t.Cleanup(func() { checkLoader = previousLoader })

	var out, errs bytes.Buffer
	if code := checkMain([]string{"--declaration", path, "--state", t.TempDir()}, &out, &errs); code != 0 {
		t.Fatalf("check -> %d: %s%s", code, out.String(), errs.String())
	}
	text := out.String()
	for _, line := range []string{
		"kv-dract-pkg.service [fence] ports=nothing hold=mask",
		"hold=control-mask",
		"/etc/systemd/system/kv-dract-hand.service is where an ordinary mask would go",
		"CANNOT BE HELD",
		"declare kv-dract-real.service instead",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("the check does not say %q:\n%s", line, text)
		}
	}
}

// The uninstaller lets go of every hold, whichever kind each one is. A host
// left with a unit masked and nobody told is the worst thing an uninstall can
// leave behind.
func TestReleaseLetsGoOfBothKindsOfHold(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-pkg.service", nil)
	systemd.add("kv-dract-hand.service", map[string]string{
		"FragmentPath": "/etc/systemd/system/kv-dract-hand.service",
	})
	host, root := testHostOps(t, systemd)
	for _, unit := range []string{"kv-dract-pkg.service", "kv-dract-hand.service"} {
		if _, err := host.ServiceFence(context.Background(), declaredUnit(unit)); err != nil {
			t.Fatalf("fence %s: %v", unit, err)
		}
	}

	var out, errs bytes.Buffer
	if code := releaseAll(host, host.fences, &out, &errs); code != 0 {
		t.Fatalf("release -> %d: %s%s", code, out.String(), errs.String())
	}
	text := out.String()
	for _, want := range []string{"kv-dract-pkg.service: the mask is gone", "kv-dract-hand.service: the control-mask is gone", "systemctl start"} {
		if !strings.Contains(text, want) {
			t.Errorf("the release does not say %q:\n%s", want, text)
		}
	}
	if !systemd.called("unmask", "kv-dract-pkg.service") {
		t.Error("the mask was not taken off")
	}
	if _, err := os.Lstat(filepath.Join(root, "system.control", "kv-dract-hand.service")); !os.IsNotExist(err) {
		t.Error("the control-mask was not taken off")
	}
	if len(HeldFences(root)) != 0 {
		t.Errorf("records outlived the release: %+v", HeldFences(root))
	}
}

// A hold whose record does not read back is left in place by the uninstaller
// and named, with the commands a person can use once they have decided whose
// mask it is. Guessing here is how a recovery overrules an operator.
func TestReleaseLeavesAHoldItCannotOwnAndSaysSo(t *testing.T) {
	systemd := newFakeSystemd()
	systemd.add("kv-dract-pkg.service", nil)
	host, root := testHostOps(t, systemd)
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-pkg.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, fenceName, "kv-dract-pkg.service.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errs bytes.Buffer
	if code := releaseAll(host, host.fences, &out, &errs); code == 0 {
		t.Fatalf("release reported success over a hold it did not take off: %s%s", out.String(), errs.String())
	}
	if systemd.called("unmask", "kv-dract-pkg.service") {
		t.Error("a hold of unknown origin was taken off anyway")
	}
	for _, want := range []string{"still held down", "systemctl unmask kv-dract-pkg.service", journalName} {
		if !strings.Contains(errs.String(), want) {
			t.Errorf("the warning does not say %q:\n%s", want, errs.String())
		}
	}
}
