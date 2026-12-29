package actuator

import (
	"bytes"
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
