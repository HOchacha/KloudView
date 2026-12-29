package actuator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What this host is actually asked to run for a restore, read off the seam the
// commands go through rather than off the table they are built from. A table
// and a command line that disagree are a drill that is documented one way and
// run another, and this is the one test that would catch it.

// argvDrill is a drill whose directory exists, because a restore reads the
// free space on it and reads the restored tree back afterwards.
func argvDrill(t *testing.T) DeclaredDrill {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"data", "sock", "log", "tblspc", "lock", "conf.d"} {
		if err := os.MkdirAll(filepath.Join(directory, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return DeclaredDrill{
		Name: "ledger", Tool: DrillToolPgBackRest, Directory: directory, Account: "root",
		Stanza: "ledger", ConfigPath: "/etc/pgbackrest/drill.conf",
		BinDir: "/usr/lib/postgresql/17/bin", Port: 55434,
		Database: "postgres", Role: "postgres", SystemIdentifier: "7312345678901234567",
		MaxBytes: 1 << 30, MaxSeconds: 1200,
		Limits: &DeclaredDrillLimits{CPUPercent: 50, IOWeight: 50, MemoryMaxBytes: 1 << 30},
	}
}

// argvInfo is what pgbackrest says the repository holds, which the restore
// reads before it restores anything.
const argvInfo = `[{"name":"ledger","backup":[{"label":"20261229-184310F","info":{"size":1024}}]}]`

func TestADrillAsksSystemdForAUnitThatHoldsTheRestoreInsideTheDrill(t *testing.T) {
	drill := argvDrill(t)
	host := newHostOps(&fenceStore{dir: filepath.Join(t.TempDir(), "fences")}, time.Now)
	host.drills.store = &drillStore{dir: filepath.Join(t.TempDir(), "drills")}
	host.drills.pgBackRest = "/usr/bin/pgbackrest"
	host.drills.systemdRun = "/usr/bin/systemd-run"
	var calls [][]string
	host.run = func(ctx context.Context, path string, args ...string) (string, error) {
		calls = append(calls, append([]string{path}, args...))
		if len(calls) == 1 {
			return argvInfo, nil
		}
		return "", nil
	}
	record := DrillRecord{Name: drill.Name}
	if err := host.restorePgBackRest(context.Background(), drill, &record); err != nil {
		t.Fatalf("the restore was not carried out: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("a restore ran %d commands and should have run two, the read and the restore: %v", len(calls), calls)
	}
	restore := strings.Join(calls[1], " ")
	t.Logf("the restore was run as:\n%s", restore)

	// The barrier. None of it depends on an argument of the restore.
	for _, want := range []string{
		"--property=ProtectSystem=strict",
		"--property=ReadWritePaths=" + drill.Directory,
		"--property=PrivateTmp=yes",
		"--property=PrivateDevices=yes",
		"--property=ProtectHome=yes",
		"--property=NoNewPrivileges=yes",
		"--property=CapabilityBoundingSet=",
		"--property=LimitCORE=0",
		"--pipe",
		"--wait",
	} {
		if !strings.Contains(restore, want) {
			t.Errorf("the restore unit is not asked for %s", want)
		}
	}
	if strings.Contains(restore, "--scope") {
		t.Error("the restore runs in a transient scope, which carries no filesystem protection at all")
	}

	// The environment, given whole rather than added to.
	if !strings.Contains(restore, "/env -i LC_ALL=C LANG=C PATH=/usr/bin:/bin /usr/bin/pgbackrest") {
		t.Error("the restore tool is not started from an environment this product chose")
	}

	// The options that decide where the restore writes, what it deletes, what
	// it starts and what recovery does.
	for _, want := range []string{
		"--pg1-path=" + filepath.Join(drill.Directory, "data"),
		"--tablespace-map-all=" + filepath.Join(drill.Directory, "tblspc"),
		"--link-all=n",
		"--delta=n",
		"--force=n",
		"--type=default",
		"--archive-mode=off",
		"--set=20261229-184310F",
		"--cmd=/usr/bin/pgbackrest",
		"--lock-path=" + filepath.Join(drill.Directory, "lock"),
		"--log-path=" + filepath.Join(drill.Directory, "log"),
		"--config=/etc/pgbackrest/drill.conf",
		"--config-include-path=" + filepath.Join(drill.Directory, "conf.d"),
		"--allow-root=n",
	} {
		if !strings.Contains(restore, want) {
			t.Errorf("the restore is not run with %s", want)
		}
	}

	// And the read that comes first does not carry the options about where a
	// restore goes, because it writes nothing there.
	read := strings.Join(calls[0], " ")
	for _, unwanted := range []string{"--pg1-path=", "--tablespace-map-all=", "--delta=", "--set=", "--cmd="} {
		if strings.Contains(read, unwanted) {
			t.Errorf("the read of what the repository holds carries %s, which belongs to the restore", unwanted)
		}
	}
	if !strings.Contains(read, "--output=json info") {
		t.Errorf("the read is not pgbackrest's own account of the repository: %s", read)
	}
}
