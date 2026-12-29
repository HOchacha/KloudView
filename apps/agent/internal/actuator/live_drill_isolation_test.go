package actuator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// A restore drill beside the cluster it is a copy of, with everything that
// cluster keeps outside its data directory still on the host.
//
// This is the case the feature is for and the case it was wrong about. A
// PostgreSQL backup records the path of every tablespace and of every
// directory the data directory reached by a link, and a restore puts each back
// where it was unless it is told otherwise. On a host that also runs
// production -- which is where a drill runs, because that is where the
// repository and the disk are -- those paths exist and are writable by the
// account the restore runs as.
//
// The fixture these read is the one in docs/actuator.md under "Proving a
// drill", with three things added: two tablespaces, a write-ahead log
// directory outside the data directory, and a second configuration file shaped
// like a production one. The source cluster stays running on all of them for
// the length of every drill here, so "nothing outside the drill directory was
// written" is asked of a live production cluster's own files and not of a copy.

// liveProductionPaths are the paths the source cluster keeps outside its data
// directory. Nothing a drill does may change a byte of any of them.
func liveProductionPaths(root string) []string {
	return []string{filepath.Join(root, "ts1"), filepath.Join(root, "ts2"), filepath.Join(root, "wal")}
}

// liveDigest is every file under a path, by name, size and the sha256 of its
// contents. Byte for byte: a tablespace that came back with the same number of
// files of the same size and different bytes in them is a tablespace a restore
// wrote over.
func liveDigest(t *testing.T, paths []string) map[string]string {
	t.Helper()
	digests := map[string]string{}
	for _, root := range paths {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			if !info.Mode().IsRegular() {
				digests[path] = "not a regular file: " + info.Mode().String()
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			sum := sha256.New()
			if _, err := io.Copy(sum, file); err != nil {
				return err
			}
			digests[path] = fmt.Sprintf("%d %s", info.Size(), hex.EncodeToString(sum.Sum(nil)))
			return nil
		})
		if err != nil {
			t.Fatalf("%s could not be read: %v", root, err)
		}
	}
	if len(digests) == 0 {
		t.Fatalf("nothing was read under %v, so this proves nothing about it", paths)
	}
	return digests
}

// liveSameBytes holds two digests to being the same, and says what differs.
func liveSameBytes(t *testing.T, before, after map[string]string, what string) {
	t.Helper()
	var wrong []string
	for path, want := range before {
		got, present := after[path]
		switch {
		case !present:
			wrong = append(wrong, path+" is gone")
		case got != want:
			wrong = append(wrong, path+" changed: was "+want+", is "+got)
		}
	}
	for path := range after {
		if _, present := before[path]; !present {
			wrong = append(wrong, path+" was created")
		}
	}
	sort.Strings(wrong)
	if len(wrong) > 0 {
		t.Fatalf("%s was written to by the drill, and nothing there belongs to it:\n  %s", what, strings.Join(wrong, "\n  "))
	}
	t.Logf("%s: %d files, every one byte for byte as it was", what, len(before))
}

// liveSourceRunning holds the fixture's own "production" cluster to being up,
// which is the whole premise of these tests: the paths a restore would have
// written to are not spare paths, they are a running cluster's.
func liveSourceRunning(t *testing.T, root string) {
	t.Helper()
	found, unknown := runningDatabases()
	source := filepath.Join(root, "src")
	for _, database := range found {
		if database.DataDir == source {
			t.Logf("the fixture's production cluster is running on %s (%s)", source, database.How)
			return
		}
	}
	t.Skipf("the fixture's own cluster is not running on %s, so there is no production here to keep a restore away from (found %v, could not place %v)",
		source, found, unknown)
}

// A drill beside production: every tablespace and the write-ahead log
// directory come back inside the drill directory, the restored cluster starts
// and answers, and not one byte of what production keeps outside its data
// directory is different afterwards.
func TestLiveDrillLeavesProductionsTablespacesAndWalDirectoryByteForByte(t *testing.T) {
	root := liveDrillRoot(t)
	liveSourceRunning(t, root)
	host, state := liveDrillHost(t, root)
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, filepath.Join(root, "drill")))

	before := liveDigest(t, liveProductionPaths(root))
	t.Cleanup(func() { _, _ = host.DrillRelease(context.Background(), drill) })

	facts, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name})
	if err != nil {
		t.Fatalf("the drill would not start: %v (%v)", err, facts)
	}
	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	t.Logf("drill %s: status=%s stage=%s cleanup=%s reason=%s", record.Name, record.Status, record.Stage, record.Cleanup, record.Reason)
	for _, check := range record.Checks {
		t.Logf("  %s %s: passed=%v", check.Check, check.Target, check.Passed)
	}

	// The production paths first, because that is the claim: whatever the
	// drill came to, it did not write there.
	liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")

	if !record.Passed() {
		t.Fatalf("the drill did not pass: %s (%s)", record.Reason, record.Outcome)
	}
	if !liveCheckPassed(record, DrillCheckPaths) {
		t.Errorf("the drill did not prove its own paths stay inside it: %+v", record.Checks)
	}
	// And the tablespaces were in the drill directory while it ran, which the
	// clean-up has since removed. The record says how much came back, which is
	// the data directory and the tablespaces together.
	if record.DataBytes <= 0 {
		t.Error("the record does not say how much the restore wrote")
	}
	liveNoCustomerData(t, record, root)
}

// A production configuration, declared by mistake, is refused before a byte is
// written -- and the refusal names the options and says what to do instead.
//
// This is the configuration a site actually has: the one that knows the
// repository. It carries delta=y and force=y, which between them overwrite
// whatever is at a path the restore targets, link-all=y, which restores the
// write-ahead log as a link back to production's own, a recovery-option
// naming a program for the restored cluster to run, and target-action=promote.
func TestLiveDrillRefusesAProductionConfigurationThatCanAimTheRestore(t *testing.T) {
	root := liveDrillRoot(t)
	liveSourceRunning(t, root)
	host, state := liveDrillHost(t, root)
	declaration := livePgBackRestDrill(root, filepath.Join(root, "drill"))
	declaration["configPath"] = filepath.Join(root, "pgbackrest-prod.conf")
	drill := liveDrillDeclaration(t, state, declaration)

	before := liveDigest(t, liveProductionPaths(root))
	t.Cleanup(func() { _, _ = host.DrillRelease(context.Background(), drill) })

	facts, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name})
	if err == nil {
		// Started. Whatever it does, it is not allowed to have touched
		// production, so that is read before anything else is said.
		record := liveWaitForDrill(t, host, drill, 20*time.Minute)
		liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")
		t.Fatalf("a drill was started with a configuration that sets recovery-option and target-action; it came to status=%s stage=%s reason=%s",
			record.Status, record.Stage, record.Reason)
	}
	t.Logf("refused: %v", err)
	if facts["outcome"] != "not-started" {
		t.Errorf("the refusal does not say the drill was not started: %v", facts)
	}
	for _, want := range []string{"recovery-option", "target-action", "configPath"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
	liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")
	// And nothing was written into the drill directory either: a refusal comes
	// before the directories are made.
	if empty, holding, err := directoryEmpty(drill.Directory); err != nil || !empty {
		t.Errorf("%s is not empty after a refusal: %v %v", drill.Directory, holding, err)
	}
}

// The restored cluster is production's configuration file, and it is started
// with every line of it that matters overridden on its own command line. The
// one to read twice is data_directory: `-D` names where PostgreSQL reads its
// configuration, and data_directory inside that configuration names where it
// runs -- so a drill that did not override it would have started a second
// postmaster on production's own data directory.
func TestLiveDrillClusterIgnoresTheRestoredConfigurationsOutsidePaths(t *testing.T) {
	root := liveDrillRoot(t)
	liveSourceRunning(t, root)
	host, state := liveDrillHost(t, root)
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, filepath.Join(root, "drill")))

	before := liveDigest(t, liveProductionPaths(root))
	productionPid := filepath.Join(root, "log", "production.pid")
	pidBefore, pidErr := os.ReadFile(productionPid)
	if pidErr != nil {
		t.Logf("production's own external_pid_file is not there to be overwritten: %v", pidErr)
	}

	// The settings are read out of the running cluster, so the drill is held
	// at its paused point while this test asks, and released afterwards.
	t.Cleanup(func() { _, _ = host.DrillRelease(context.Background(), drill) })
	facts, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name})
	if err != nil {
		t.Fatalf("the drill would not start: %v (%v)", err, facts)
	}
	settings := map[string]string{}
	names := []string{"data_directory", "external_pid_file", "log_directory", "archive_command",
		"archive_mode", "shared_preload_libraries", "listen_addresses", "unix_socket_directories", "log_statement"}
	deadline := time.Now().Add(15 * time.Minute)
	for len(settings) == 0 {
		if liveRestoredSetting(t, root, drill, "data_directory") != "" {
			for _, name := range names {
				settings[name] = liveRestoredSetting(t, root, drill, name)
			}
			break
		}
		// A drill that has already ended never will answer, so the reason it
		// ended is the answer rather than a quarter of an hour of waiting.
		if stored, found, _ := host.drills.store.read(drill.Name); found && stored.Finished() {
			t.Fatalf("the drill ended at the %s stage before its cluster answered anything, so nothing here read what it was started with: %s",
				stored.Stage, stored.Reason)
		}
		if time.Now().After(deadline) {
			t.Fatal("the restored cluster did not answer what it was started with")
		}
		time.Sleep(time.Second)
	}
	for name, value := range settings {
		t.Logf("the restored cluster reads %s = %q", name, value)
	}

	// What the restore carried in from production, and what the cluster
	// actually runs with.
	restored, err := os.ReadFile(filepath.Join(drill.DataDir(), "postgresql.conf"))
	if err != nil {
		t.Fatalf("the restored postgresql.conf could not be read: %v", err)
	}
	for _, carried := range []string{"data_directory = '" + filepath.Join(root, "src") + "'",
		"external_pid_file", "archive_command", "shared_preload_libraries", "listen_addresses = '127.0.0.1'"} {
		if !strings.Contains(string(restored), carried) {
			t.Fatalf("the restored postgresql.conf does not carry %s, so this test is not asking anything", carried)
		}
	}
	want := map[string]string{
		"data_directory":    drill.DataDir(),
		"external_pid_file": "",
		"log_directory":     drill.LogDir(),
		// PostgreSQL reports an empty archive_command as "(disabled)" rather
		// than as nothing, which is why the product never proves this one by
		// comparing it with what it was told. Production's own command, which
		// the restore carried in, would read as itself.
		"archive_command":          "(disabled)",
		"archive_mode":             "off",
		"shared_preload_libraries": "",
		"listen_addresses":         "",
		"unix_socket_directories":  drill.SocketDir(),
		"log_statement":            "none",
	}
	for name, expected := range want {
		if settings[name] != expected {
			t.Errorf("the restored cluster reads %s = %q and production's own file said something else; it was told %q",
				name, settings[name], expected)
		}
	}
	if settings["data_directory"] == filepath.Join(root, "src") {
		t.Fatal("the restored cluster is running on production's own data directory")
	}

	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	t.Logf("drill %s: status=%s stage=%s cleanup=%s reason=%s", record.Name, record.Status, record.Stage, record.Cleanup, record.Reason)
	liveSameBytes(t, before, liveDigest(t, liveProductionPaths(root)), "what production keeps outside its data directory")
	// production.pid is production's and is removed by production when it
	// stops. A drill that honoured external_pid_file would have written over
	// it and then deleted it.
	if pidErr == nil {
		pidAfter, err := os.ReadFile(productionPid)
		if err != nil {
			t.Fatalf("production's own pid file is gone after the drill: %v", err)
		}
		if string(pidAfter) != string(pidBefore) {
			t.Fatalf("production's own pid file was written by the drill")
		}
	}
	if !record.Passed() {
		t.Fatalf("the drill did not pass: %s (%s)", record.Reason, record.Outcome)
	}
}
