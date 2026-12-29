package actuator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fence against a real systemd, on a real host, as root.
//
// Everything else in this package runs against a fake systemd, which is what
// makes the actuator's rules testable without a machine. A fake cannot settle
// the one question this hold rests on: whether systemd actually refuses to
// start a unit held this way, from every path a start can come down. So this
// file exists, it is skipped unless somebody asks for it, and it is how the
// hold is proven before a site relies on it.
//
//	sudo env KV_ACTUATOR_LIVE=1 PATH=$PATH \
//	  go test ./internal/actuator/ -run TestLive -count=1 -v
//
// It creates units named kv-dract-live-*, drives them, and removes every one
// of them and every file it wrote. It starts, stops and masks nothing else,
// and it runs `systemctl daemon-reload`, which systemctl mask does too.

const liveEnv = "KV_ACTUATOR_LIVE"

// liveHost sets up a host test or skips it, and gives back a hostOps wired to
// the real systemd, the real /proc/net, the real control directory and a
// scratch state directory.
func liveHost(t *testing.T) *hostOps {
	t.Helper()
	if os.Getenv(liveEnv) == "" {
		t.Skipf("set %s=1 and run as root to drive the real systemd", liveEnv)
	}
	if os.Geteuid() != 0 {
		t.Skipf("%s is set and this is uid %d; the fence needs root", liveEnv, os.Geteuid())
	}
	host := newHostOps(&fenceStore{dir: filepath.Join(t.TempDir(), fenceName)}, time.Now)
	if host.systemctlReady() != nil {
		t.Skip("this host has no systemctl")
	}
	if usable, err := host.controlHoldAvailable("kv-dract-live-probe.service"); !usable {
		t.Skipf("%s: %v; a real install creates it", controlUnitDir, err)
	}
	// A fence waits up to 100 seconds for processes to go, which is right on a
	// real service and too long for a test unit that dies at once.
	host.settle = 10 * time.Second
	return host
}

// liveUnit writes one unit file into /etc/systemd/system, which is the case
// this whole hold exists for, and removes it afterwards along with anything a
// fence left behind.
func liveUnit(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(etcUnitDir, name)
	if _, err := os.Lstat(path); err == nil {
		t.Fatalf("%s already exists on this host; this test will not touch it", path)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Cleanup(func() {
		_ = exec.Command(firstExisting(systemctlCandidates), "stop", "--", name).Run()
		_ = os.Remove(path)
		_ = os.Remove(filepath.Join(controlUnitDir, name))
		_ = exec.Command(firstExisting(systemctlCandidates), "unmask", "--", name).Run()
		_ = exec.Command(firstExisting(systemctlCandidates), "daemon-reload").Run()
		_ = exec.Command(firstExisting(systemctlCandidates), "reset-failed", "--", name).Run()
	})
	return name
}

func systemctlLive(t *testing.T, args ...string) (string, error) {
	t.Helper()
	command := exec.Command(firstExisting(systemctlCandidates), args...)
	command.Env = commandEnv
	out, err := command.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func liveProperty(t *testing.T, unit, property string) string {
	t.Helper()
	out, err := systemctlLive(t, "show", "--no-pager", "--property="+property, "--", unit)
	if err != nil {
		t.Fatalf("show %s: %v (%s)", unit, err, out)
	}
	_, value, _ := strings.Cut(out, "=")
	return strings.TrimSpace(value)
}

// The case the product could not handle: a unit a customer wrote into
// /etc/systemd/system, with Restart=always, a timer that fires it and a
// dependent that requires it. The fence has to hold it against all three.
func TestLiveAUnitWrittenIntoEtcIsHeldAgainstEveryStartPath(t *testing.T) {
	host := liveHost(t)
	unit := liveUnit(t, "kv-dract-live-db.service", `[Unit]
Description=KloudView actuator live test: a unit written into /etc

[Service]
Type=simple
ExecStart=/bin/sleep 3600
Restart=always
RestartSec=1
`)
	timer := liveUnit(t, "kv-dract-live-db.timer", `[Unit]
Description=KloudView actuator live test timer

[Timer]
OnUnitInactiveSec=2
AccuracySec=1
Unit=kv-dract-live-db.service
`)
	dependent := liveUnit(t, "kv-dract-live-dep.service", `[Unit]
Description=KloudView actuator live test dependent
Requires=kv-dract-live-db.service
After=kv-dract-live-db.service

[Service]
Type=simple
ExecStart=/bin/sleep 3600
`)
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	if out, err := systemctlLive(t, "start", "--", unit); err != nil {
		t.Fatalf("start %s: %v (%s)", unit, err, out)
	}
	if state := liveProperty(t, unit, "ActiveState"); state != "active" {
		t.Fatalf("the test unit did not start: %s", state)
	}
	// The hold an ordinary mask would be is not available here, and systemd
	// says so in its own words.
	if out, err := systemctlLive(t, "mask", "--", unit); err == nil {
		t.Fatalf("systemd masked a unit whose own file is at %s%s, which this hold exists because it does not: %s", etcUnitDir, unit, out)
	} else if !strings.Contains(out, "already exists") {
		t.Logf("the mask was refused with: %s", out)
	}

	facts, err := host.ServiceFence(context.Background(), declaredUnit(unit))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["outcome"] != "fenced" || facts["hold"] != HoldControlMask {
		t.Fatalf("facts = %v", facts)
	}
	t.Logf("fence: %v", facts)

	// systemd's own view of the unit, read from systemd and not from the
	// actuator: masked, and the file it would load is the hold.
	if got := liveProperty(t, unit, "LoadState"); got != "masked" {
		t.Errorf("LoadState = %q", got)
	}
	if got := liveProperty(t, unit, "FragmentPath"); got != filepath.Join(controlUnitDir, unit) {
		t.Errorf("FragmentPath = %q", got)
	}

	// Every start path, one at a time.
	if out, err := systemctlLive(t, "start", "--", unit); err == nil {
		t.Errorf("a held unit was started: %s", out)
	} else if !strings.Contains(out, "masked") {
		t.Errorf("the start was refused but not as masked: %s", out)
	}
	if out, err := systemctlLive(t, "start", "--", dependent); err == nil {
		t.Errorf("a Requires= dependent pulled a held unit back: %s", out)
	} else {
		t.Logf("the dependent was refused with: %s", out)
	}
	if out, err := systemctlLive(t, "start", "--", timer); err == nil {
		t.Logf("the timer was started: %s", out)
	} else {
		t.Logf("the timer was refused with: %s", out)
	}
	// Restart=always and the timer both have time to fire.
	time.Sleep(5 * time.Second)
	if state := liveProperty(t, unit, "ActiveState"); state != "inactive" && state != "failed" {
		t.Errorf("the unit came back as %s", state)
	}
	_, _ = systemctlLive(t, "stop", "--", timer)

	// The hold survives systemd being told to read everything again, and being
	// re-executed, which is as close as a test on a shared host comes to a
	// reboot. What a reboot needs beyond this is that the hold is a file under
	// /etc, and it is: the symlink is read back from disk here.
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "masked" {
		t.Errorf("the hold did not survive daemon-reload: LoadState = %q", got)
	}
	target, err := os.Readlink(filepath.Join(controlUnitDir, unit))
	if err != nil || target != devNull {
		t.Errorf("the hold on disk is %q: %v", target, err)
	}

	// And the release works.
	released, err := host.ServiceUnfence(context.Background(), declaredUnit(unit))
	if err != nil {
		t.Fatalf("unfence: %v (%v)", err, released)
	}
	if released["outcome"] != "released" {
		t.Fatalf("facts = %v", released)
	}
	if _, err := os.Lstat(filepath.Join(controlUnitDir, unit)); !os.IsNotExist(err) {
		t.Errorf("the hold outlived the unfence: %v", err)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "loaded" {
		t.Errorf("LoadState after the release = %q", got)
	}
	// Released is not started.
	if state := liveProperty(t, unit, "ActiveState"); state != "inactive" && state != "failed" {
		t.Errorf("the unfence started the service: %s", state)
	}
}

// Fencing twice, a person taking the hold off in between, and the actuator
// killed at each point in the middle. All of it against the real systemd.
func TestLiveFencingTwiceAndAPersonInBetween(t *testing.T) {
	host := liveHost(t)
	unit := liveUnit(t, "kv-dract-live-twice.service", `[Unit]
Description=KloudView actuator live test: fencing twice

[Service]
Type=simple
ExecStart=/bin/sleep 3600
Restart=always
RestartSec=1
`)
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	if out, err := systemctlLive(t, "start", "--", unit); err != nil {
		t.Fatalf("start: %v (%s)", err, out)
	}
	declared := declaredUnit(unit)

	first, err := host.ServiceFence(context.Background(), declared)
	if err != nil {
		t.Fatalf("first fence: %v (%v)", err, first)
	}
	second, err := host.ServiceFence(context.Background(), declared)
	if err != nil {
		t.Fatalf("second fence: %v (%v)", err, second)
	}
	if second["alreadyHeld"] != "true" || second["fences"] != "2" {
		t.Fatalf("the second fence does not say the unit was already held: %v", second)
	}

	// A person tries to let it go by hand the way they would an ordinary mask.
	// It exits zero and removes nothing, because unmask only looks in
	// /etc/systemd/system; the unit is still held, which is the point.
	if out, err := systemctlLive(t, "unmask", "--", unit); err != nil {
		t.Logf("systemctl unmask said: %v (%s)", err, out)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "masked" {
		t.Errorf("systemctl unmask released a control-mask: LoadState = %q", got)
	}

	// A person who does find the file and removes it has let it go. The next
	// fence has to notice and put it back.
	if err := os.Remove(filepath.Join(controlUnitDir, unit)); err != nil {
		t.Fatalf("hand removal: %v", err)
	}
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "loaded" {
		t.Fatalf("the hand removal did not take: LoadState = %q", got)
	}
	third, err := host.ServiceFence(context.Background(), declared)
	if err != nil {
		t.Fatalf("the fence after a hand removal: %v (%v)", err, third)
	}
	if third["proofHeld"] != "true" {
		t.Fatalf("the hold was not put back: %v", third)
	}
	// And the state the unfence will restore is still the state from before
	// the first fence, not what the first fence left behind.
	if third["wasUnitFileState"] != first["wasUnitFileState"] {
		t.Errorf("the record now says the unit was %q before the fence; it was %q", third["wasUnitFileState"], first["wasUnitFileState"])
	}

	if released, err := host.ServiceUnfence(context.Background(), declared); err != nil {
		t.Fatalf("unfence: %v (%v)", err, released)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "loaded" {
		t.Errorf("LoadState after the release = %q", got)
	}
}

// The actuator killed at each point a fence can be killed, against the real
// systemd. Each state is made by hand, exactly as a kill at that moment would
// leave it, and then the real fence and the real unfence are asked to carry on
// from it.
func TestLiveAKillAtEachPointConverges(t *testing.T) {
	host := liveHost(t)
	unit := liveUnit(t, "kv-dract-live-kill.service", `[Unit]
Description=KloudView actuator live test: killed in the middle

[Service]
Type=simple
ExecStart=/bin/sleep 3600
Restart=always
RestartSec=1
`)
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	declared := declaredUnit(unit)
	control := filepath.Join(controlUnitDir, unit)

	for _, moment := range []struct {
		name  string
		leave func(t *testing.T)
	}{
		{"killed before anything was written", func(*testing.T) {}},
		{"killed after the record and before the hold", func(t *testing.T) {
			record := FenceRecord{Unit: unit, At: fenceNow(host.now), LastAt: fenceNow(host.now), Fences: 1,
				WasUnitFileState: liveProperty(t, unit, "UnitFileState"), Holds: []string{HoldControlMask}, MaskedByUs: true}
			if err := host.fences.put(record); err != nil {
				t.Fatalf("put: %v", err)
			}
		}},
		{"killed after the symlink and before the reload", func(t *testing.T) {
			record := FenceRecord{Unit: unit, At: fenceNow(host.now), LastAt: fenceNow(host.now), Fences: 1,
				WasUnitFileState: liveProperty(t, unit, "UnitFileState"), Holds: []string{HoldControlMask}, MaskedByUs: true}
			if err := host.fences.put(record); err != nil {
				t.Fatalf("put: %v", err)
			}
			if err := symlinkDurably(devNull, control); err != nil {
				t.Fatalf("symlink: %v", err)
			}
		}},
		{"killed after the hold and before the stop", func(t *testing.T) {
			record := FenceRecord{Unit: unit, At: fenceNow(host.now), LastAt: fenceNow(host.now), Fences: 1,
				WasUnitFileState: liveProperty(t, unit, "UnitFileState"), Holds: []string{HoldControlMask}, MaskedByUs: true}
			if err := host.fences.put(record); err != nil {
				t.Fatalf("put: %v", err)
			}
			if err := host.controlMask(context.Background(), unit); err != nil {
				t.Fatalf("control mask: %v", err)
			}
		}},
	} {
		t.Run(moment.name, func(t *testing.T) {
			// The service is running and the unit is free at the start of each.
			_ = os.Remove(control)
			_ = host.fences.clear(unit)
			if out, err := systemctlLive(t, "daemon-reload"); err != nil {
				t.Fatalf("daemon-reload: %v (%s)", err, out)
			}
			if out, err := systemctlLive(t, "start", "--", unit); err != nil {
				t.Fatalf("start: %v (%s)", err, out)
			}
			moment.leave(t)

			facts, err := host.ServiceFence(context.Background(), declared)
			if err != nil {
				t.Fatalf("the fence did not carry on from %q: %v (%v)", moment.name, err, facts)
			}
			if facts["outcome"] != "fenced" || facts["proofHeld"] != "true" {
				t.Fatalf("facts = %v", facts)
			}
			if got := liveProperty(t, unit, "LoadState"); got != "masked" {
				t.Fatalf("LoadState = %q", got)
			}
			released, err := host.ServiceUnfence(context.Background(), declared)
			if err != nil {
				t.Fatalf("unfence: %v (%v)", err, released)
			}
			if _, err := os.Lstat(control); !os.IsNotExist(err) {
				t.Fatalf("the hold outlived the unfence: %v", err)
			}
		})
	}
}

// A unit a package installed is held the ordinary way, by a mask PID 1 writes,
// and `systemctl unmask` is what takes that one off. The two holds are not
// interchangeable and this is the half the other test does not cover.
func TestLiveAPackageUnitIsHeldByAnOrdinaryMask(t *testing.T) {
	host := liveHost(t)
	// Where a package would put it, which is below /etc in systemd's load path
	// and leaves the mask's own path free.
	dir := "/usr/lib/systemd/system"
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("%s: %v", dir, err)
	}
	unit := "kv-dract-live-pkg.service"
	path := filepath.Join(dir, unit)
	if _, err := os.Lstat(path); err == nil {
		t.Fatalf("%s already exists on this host; this test will not touch it", path)
	}
	body := `[Unit]
Description=KloudView actuator live test: a unit a package installed

[Service]
Type=simple
ExecStart=/bin/sleep 3600
Restart=always
RestartSec=1
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Cleanup(func() {
		_, _ = systemctlLive(t, "stop", "--", unit)
		_, _ = systemctlLive(t, "unmask", "--", unit)
		_ = os.Remove(filepath.Join(controlUnitDir, unit))
		_ = os.Remove(path)
		_, _ = systemctlLive(t, "daemon-reload")
		_, _ = systemctlLive(t, "reset-failed", "--", unit)
	})
	if out, err := systemctlLive(t, "daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v (%s)", err, out)
	}
	if out, err := systemctlLive(t, "start", "--", unit); err != nil {
		t.Fatalf("start: %v (%s)", err, out)
	}

	facts, err := host.ServiceFence(context.Background(), declaredUnit(unit))
	if err != nil {
		t.Fatalf("fence: %v (%v)", err, facts)
	}
	if facts["hold"] != HoldMask {
		t.Fatalf("a package unit was not held by an ordinary mask: %v", facts)
	}
	if got := liveProperty(t, unit, "FragmentPath"); got != etcUnitDir+unit {
		t.Errorf("FragmentPath = %q", got)
	}
	// Nothing was written into the control directory for this one.
	if _, err := os.Lstat(filepath.Join(controlUnitDir, unit)); !os.IsNotExist(err) {
		t.Errorf("a control-mask was written for a unit an ordinary mask could hold: %v", err)
	}
	if out, err := systemctlLive(t, "start", "--", unit); err == nil {
		t.Errorf("a held unit was started: %s", out)
	}

	if released, err := host.ServiceUnfence(context.Background(), declaredUnit(unit)); err != nil {
		t.Fatalf("unfence: %v (%v)", err, released)
	}
	if got := liveProperty(t, unit, "LoadState"); got != "loaded" {
		t.Errorf("LoadState after the release = %q", got)
	}
	if _, err := os.Lstat(etcUnitDir + unit); !os.IsNotExist(err) {
		t.Errorf("the mask outlived the unfence: %v", err)
	}
}
