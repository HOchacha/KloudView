package actuator

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The barrier on its own, with the arguments taken away.
//
// Everything else that keeps a restore inside the drill directory is an
// argument: the target path, the tablespace map, the options the command line
// pins down. The barrier is what holds when one of those is wrong, so the only
// way to know it holds is to take them away and look.
//
// This runs the restore exactly as the product ran it before any of the
// arguments existed -- stanza, log path, log levels, config, pg1-path, and
// nothing else -- with the configuration that production would have supplied,
// the one carrying delta=y. With delta the tool does not stop at a tablespace
// path that already has files in it; it writes over them. There is nothing in
// the arguments between that restore and a bank's live tablespace. The unit's
// own filesystem is the whole of what is in the way.
func TestLiveDrillBarrierAloneKeepsARestoreOutOfProduction(t *testing.T) {
	root := liveDrillRoot(t)
	liveSourceRunning(t, root)
	host, state := liveDrillHost(t, root)
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, filepath.Join(root, "drill")))

	// The directories a restore needs, made the way the drill makes them, and
	// removed the way it removes them. Nothing else of the drill runs.
	record := DrillRecord{Name: drill.Name}
	if err := host.drillPrepare(context.Background(), drill, &record); err != nil {
		t.Fatalf("the drill directory could not be prepared: %v", err)
	}
	t.Cleanup(func() {
		_, proof := host.stopDrillUnits(context.Background(), drill)
		removed, emptied := host.emptyDrillDirectory(drill)
		t.Logf("cleaned up: removed=%v %s; %s", removed, emptied, proof)
	})

	before := liveDigest(t, liveProductionPaths(root))

	// The arguments as they were before any of this round's work: no
	// tablespace map, no link-all, no delta, no lock path, no config include
	// path, no set, no cmd. The configuration supplies delta=y and link-all=y.
	old := []string{
		"--stanza=" + drill.Stanza,
		"--log-path=" + drill.LogDir(),
		"--log-level-console=detail",
		"--log-level-file=detail",
		"--config=" + filepath.Join(root, "pgbackrest-prod.conf"),
		"--pg1-path=" + drill.DataDir(),
		"restore",
	}
	out, err := host.sandboxed(context.Background(), drill, drillUnitTool, "restore", host.drills.pgBackRest, old...)
	t.Logf("the restore with the arguments removed came to: %v\n%s", err, out)
	if err == nil {
		liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")
		t.Fatal("a restore aimed at production's own tablespace paths succeeded; the barrier did not stop it")
	}

	// What the kernel said, out of the tool's own log, which is the thing to
	// read: "read-only file system" is the barrier, and a refusal for any
	// other reason would mean this test proved something else.
	fault := strings.ToLower(drillLogFault(drill) + " " + out + " " + err.Error())
	if !strings.Contains(fault, "read-only") && !strings.Contains(fault, "unable to open") && !strings.Contains(fault, "permission denied") {
		t.Errorf("the restore failed for a reason that is not the barrier, so nothing here proves the barrier: %s", fault)
	}

	// And the claim itself.
	liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")

	// The same unit cannot read production's data directory at all, which is
	// the other half of the barrier and the one a restore never needs.
	source := filepath.Join(root, "src")
	read, _ := host.sandboxed(context.Background(), drill, drillUnitTool, "probe", "/bin/sh", "-c",
		"ls "+source+" 2>&1; echo ---; (touch "+filepath.Join(root, "ts1", "kv-drdrill-escape")+" && echo WROTE) 2>&1")
	t.Logf("inside the unit:\n%s", read)
	if strings.Contains(read, "WROTE") {
		t.Error("a unit of a drill wrote into production's tablespace directory")
	}
	if strings.Contains(read, "PG_VERSION") {
		t.Errorf("a unit of a drill can read production's data directory %s", source)
	}
}
