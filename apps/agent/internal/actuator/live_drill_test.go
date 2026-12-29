package actuator

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A restore drill against real tools, on a real host, as root.
//
// Everything else in this package runs against a fake, which is what makes the
// rules testable without a machine. A fake cannot settle the questions this
// feature rests on: whether pgBackRest restores a cluster these settings
// actually start, whether the settings beat the production postgresql.conf the
// restore brings with it, whether the recovery pauses where the point can be
// read, and whether the clean-up really empties the directory. So this file
// exists, it is skipped unless somebody asks for it, and it is how a restore
// is proven before a bank is told its backups work.
//
// It needs a fixture: a source cluster, a pgBackRest repository with a backup
// of it, and a restic repository, all under one root-owned directory with
// world-readable tools. The fixture is not product code and is not in this
// repository; what it has to produce is written out in docs/actuator.md under
// "Proving a drill".
//
//	sudo env KV_DRILL_LIVE=/var/tmp/kv-drdrill-live PATH=$PATH \
//	  go test ./internal/actuator/ -run TestLiveDrill -count=1 -v -timeout 30m
//
// It creates transient units named kv-drdrill-live-*, restores into the
// fixture's own drill directory, and removes everything it wrote.

const liveDrillEnv = "KV_DRILL_LIVE"

// liveDrillAccount is the unprivileged account the restore and the restored
// cluster run as. It owns nothing else on the host.
const liveDrillAccount = "kv-drdrill-acct"

// liveDrillRoot is the fixture, or a skip.
func liveDrillRoot(t *testing.T) string {
	t.Helper()
	root := os.Getenv(liveDrillEnv)
	if root == "" {
		t.Skipf("set %s to a fixture root (see docs/actuator.md, \"Proving a drill\") and run as root", liveDrillEnv)
	}
	if os.Geteuid() != 0 {
		t.Skipf("%s is set and this is uid %d; a drill chowns directories and runs systemd-run --uid", liveDrillEnv, os.Geteuid())
	}
	if _, err := user.Lookup(liveDrillAccount); err != nil {
		t.Skipf("this host has no %s account: %v", liveDrillAccount, err)
	}
	for _, needed := range []string{"tools/bin/pgbackrest", "tools/bin/restic", "tools/bin/postgres", "repo", "restic", "drill"} {
		if _, err := os.Stat(filepath.Join(root, needed)); err != nil {
			t.Skipf("the fixture at %s has no %s: %v", root, needed, err)
		}
	}
	return root
}

// liveDrillHost is a hostOps wired to the fixture's tools. The three program
// paths and the unit prefix are the seams a real host fills from its own
// installed packages; everything else is the product.
func liveDrillHost(t *testing.T, root string) (*hostOps, string) {
	t.Helper()
	state := t.TempDir()
	host := newHostOps(&fenceStore{dir: filepath.Join(state, fenceName)}, time.Now)
	host.drills.store = &drillStore{dir: filepath.Join(state, drillName)}
	host.drills.pgBackRest = filepath.Join(root, "tools/bin/pgbackrest")
	host.drills.restic = filepath.Join(root, "tools/bin/restic")
	host.drills.unitPrefix = "kv-drdrill-live-"
	if host.drills.systemdRun == "" {
		t.Skip("this host has no systemd-run")
	}
	// The fixture's pgbackrest is an extracted package rather than an
	// installed one, so its libraries are not where the loader looks. A real
	// host's package puts them on the default path and needs none of this.
	// It goes through the runner's own env field, which is the seam the
	// product has for exactly this: every program a drill runs is started with
	// the environment this product chose and nothing else.
	host.drills.extraEnv = []string{"LD_LIBRARY_PATH=" + filepath.Join(root, "tools/lib")}
	if host.drills.env == "" {
		t.Skipf("this host has no env in %v", envCandidates)
	}
	t.Cleanup(func() {
		for _, stage := range []string{"restore", "info", "snapshots", "check", "list", "probe"} {
			_, _ = systemctlLive(t, "stop", "--", "kv-drdrill-live-"+t.Name()+"-"+stage+".service")
		}
		_, _ = systemctlLive(t, "reset-failed")
	})
	return host, state
}

// liveDrillDeclaration writes a declaration naming one drill, root-owned, and
// loads it the way the actuator does.
func liveDrillDeclaration(t *testing.T, state string, drill map[string]any) DeclaredDrill {
	t.Helper()
	document := map[string]any{"version": 1, "drills": []any{drill}}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "actions.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, 0, 0); err != nil {
		t.Fatal(err)
	}
	loader := Loader{}
	declared := loader.Load(path)
	if declared.Reason != "" {
		t.Fatalf("the declaration was refused: %s", declared.Reason)
	}
	name, _ := drill["name"].(string)
	loaded, err := declared.Drill(name)
	if err != nil {
		t.Fatalf("the declaration does not name %s: %v", name, err)
	}
	return loaded
}

// livePgBackRestDrill is the declaration the fixture's PostgreSQL side needs.
func livePgBackRestDrill(root, directory string) map[string]any {
	return map[string]any{
		"name": "ledger", "tool": "pgbackrest", "stanza": "ledger",
		"directory": directory, "account": liveDrillAccount,
		"configPath": filepath.Join(root, "pgbackrest.conf"),
		"binDir":     filepath.Join(root, "tools/bin"),
		"port":       55434, "role": "postgres", "database": "postgres",
		"systemIdentifier": liveSystemIdentifier(root),
		"maxBytes":         int64(256 << 20), "maxSeconds": 1200,
		"limits": map[string]any{"cpuPercent": 50, "ioWeight": 50, "memoryMaxBytes": int64(768 << 20)},
		"checks": []any{map[string]any{
			"schema": "public", "table": "ledger_entry", "notEmpty": true,
			"newestColumn": "booked_at", "newestWithinSeconds": 86400,
		}},
	}
}

// liveSystemIdentifier is what the fixture recorded about the cluster it took
// a copy of. The fixture writes it so the test does not have to read a
// cluster to find out what the declaration should say.
func liveSystemIdentifier(root string) string {
	raw, err := os.ReadFile(filepath.Join(root, "system-identifier"))
	if err != nil {
		return "0"
	}
	return strings.TrimSpace(string(raw))
}

// A restore of a real pgBackRest backup, started, proven isolated, read for
// the point it reached, checked, taken out of recovery and removed.
func TestLiveDrillRestoresAPostgresBackupAndRemovesIt(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, directory))

	began := time.Now()
	facts, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	})
	if err != nil {
		t.Fatalf("the drill would not start: %v (%v)", err, facts)
	}
	if facts["outcome"] != "started" {
		t.Fatalf("the drill answered %q rather than started", facts["outcome"])
	}
	// The answer comes back at once: that is the whole reason a drill is three
	// actions. Anything near the actuator's own request deadline would refuse
	// every other action on this host for the length of a restore.
	if answered := time.Since(began); answered > 10*time.Second {
		t.Errorf("drill.start took %s to answer, which a restore cannot be held inside", answered)
	}

	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	t.Logf("stages: %v", record.Seconds)
	t.Logf("point: lsn %s at %v, server %s, data %s", record.PointLSN, record.PointAt, record.ServerVersion, bytesText(record.DataBytes))
	t.Logf("disabled: %v", record.Disabled)
	for _, check := range record.Checks {
		t.Logf("check %s on %s: passed=%v -- %s", check.Check, check.Target, check.Passed, check.Detail)
	}
	if !record.Passed() {
		t.Fatalf("the drill did not pass: status %s at %s, %s", record.Status, record.Stage, record.Reason)
	}

	// Every check the kickoff asks for, named, because a drill that reports a
	// pass without one of these is the bug this whole feature exists against.
	for _, wanted := range []string{
		DrillCheckRestore, DrillCheckStarted, DrillCheckIsolated, DrillCheckAnswers,
		DrillCheckIdentity, DrillCheckRecovered, DrillCheckTable, DrillCheckNotEmpty, DrillCheckNewestRow,
	} {
		if !liveCheckPassed(record, wanted) {
			t.Errorf("the drill passed without proving %s", wanted)
		}
	}
	if record.SystemIdentifier != drill.SystemIdentifier {
		t.Errorf("the record says the copy is of %s and the declaration names %s", record.SystemIdentifier, drill.SystemIdentifier)
	}
	if record.PointLSN == "" {
		t.Error("the record does not say what point the restore reached")
	}
	if record.Copy == "" {
		t.Error("the record does not say which copy was restored")
	}
	if record.DataBytes <= 0 {
		t.Error("the record does not say how much data came back")
	}
	for _, stage := range []string{DrillStageRestore, DrillStageRecover, DrillStageChecks, DrillStageCleanup, "total"} {
		if record.Seconds[stage] <= 0 {
			t.Errorf("the record does not time the %s stage", stage)
		}
	}

	// And the record says core dumps were forbidden. The settings read back
	// from the cluster are appended to that rather than replacing it: an
	// overwrite here would drop the one line that says a crash handler cannot
	// take the restored data off this host.
	var forbidden bool
	for _, entry := range record.Disabled {
		if strings.HasPrefix(entry, "core dumps") {
			forbidden = true
			if strings.Contains(entry, "could not") {
				t.Errorf("this host would not take a core limit: %s", entry)
			}
		}
	}
	if !forbidden {
		t.Errorf("the record does not say whether core dumps were forbidden: %v", record.Disabled)
	}

	// Nothing of the customer's data is in the record. The record is what
	// travels to the server and onto an operator's screen.
	liveNoCustomerData(t, record, root)

	// And the directory is empty, read back rather than assumed.
	if record.Cleanup != DrillCleanupRemoved {
		t.Fatalf("the clean-up reports %s: %s", record.Cleanup, record.CleanupProof)
	}
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
	// The restored cluster is gone with it: no postgres is left running out of
	// the drill directory.
	for _, data := range runningDataDirectories() {
		if within(data, directory) || data == drill.DataDir() {
			t.Errorf("a database is still running out of %s", data)
		}
	}
	if state := liveUnitState(t, host.drillClusterUnit(drill)); state != "" && state != "inactive" && state != "dead" {
		t.Errorf("the restored cluster's unit is %s", state)
	}
	// And this host is no longer marked as running a drill, so the next one
	// can start.
	if running := host.drills.store.current(); running != "" {
		t.Errorf("this host is still marked as running the drill %s", running)
	}
}

// A restore the declaration expects a different cluster from is a failed
// drill and not a passed one, and no declared check is counted against it.
func TestLiveDrillRefusesACopyOfAnotherCluster(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	declaration := livePgBackRestDrill(root, directory)
	declaration["systemIdentifier"] = "7000000000000000001"
	drill := liveDrillDeclaration(t, state, declaration)

	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	if record.Passed() {
		t.Fatal("a copy of a different cluster passed a drill")
	}
	if !liveCheckFailed(record, DrillCheckIdentity) {
		t.Errorf("the record does not say the identifier did not match: %v", record.Checks)
	}
	for _, counted := range []string{DrillCheckTable, DrillCheckNotEmpty, DrillCheckNewestRow} {
		if liveCheckPassed(record, counted) {
			t.Errorf("%s was counted against a cluster that is not the one this drill is for", counted)
		}
	}
	if record.Cleanup != DrillCleanupRemoved {
		t.Errorf("a failed drill left data behind: %s", record.CleanupProof)
	}
}

// A drill into a directory that is not empty does not start, and nothing in
// the directory is touched.
func TestLiveDrillWillNotRestoreIntoADirectoryThatHoldsSomething(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, directory))

	planted := filepath.Join(directory, "something-of-somebody-elses")
	if err := os.WriteFile(planted, []byte("not the drill's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(planted) })

	_, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	})
	if err == nil {
		t.Fatal("a drill restored into a directory that was holding something")
	}
	if !strings.Contains(err.Error(), "not empty") {
		t.Errorf("the refusal does not say the directory is not empty: %v", err)
	}
	if _, err := os.Stat(planted); err != nil {
		t.Errorf("the refused drill removed %s anyway: %v", planted, err)
	}
	if running := host.drills.store.current(); running != "" {
		t.Errorf("a refused drill marked this host as running %s", running)
	}
}

// A restore killed part way through leaves a directory full of customer data,
// a database still running out of it, and a claim with no process behind it.
// The next start of the actuator removes all three: this is the clean-up a
// host restart needs.
//
// The situation is planted rather than produced by killing this test, because
// a cancelled drill cleans up after itself -- that is a different guarantee,
// and the one this test is not about. What is planted is exactly the state a
// killed process leaves on the disk: a real restore's data, a real cluster
// running out of it, a claim naming the drill, and a record that still says
// running.
func TestLiveDrillCleansUpAfterAKilledProcess(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, directory))
	ctx := context.Background()

	record := DrillRecord{Name: drill.Name, Tool: drill.Tool, Source: drill.Stanza,
		Account: drill.Account, StartedAt: time.Now(), Stage: DrillStageRestore,
		Status: DrillRunning, Cleanup: DrillCleanupPending, Seconds: map[string]float64{}}
	if err := host.drillPrepare(ctx, drill, &record); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if err := host.drillRestore(ctx, drill, &record); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if err := host.startDrillCluster(ctx, drill); err != nil {
		t.Fatalf("start the restored cluster: %v", err)
	}
	if _, err := host.openDrillCluster(ctx, drill, &record); err != nil {
		t.Fatalf("the restored cluster did not open: %v", err)
	}
	wrote := directoryBytes(drill.DataDir())
	if wrote == 0 {
		t.Fatal("nothing was restored, so there is no leftover to clean up")
	}
	if err := host.drills.store.save(record); err != nil {
		t.Fatal(err)
	}
	if err := host.drills.store.claim(drill.Name); err != nil {
		t.Fatal(err)
	}
	t.Logf("a killed drill left %s and a running cluster behind", bytesText(wrote))

	// A new actuator over the same state directory, as a restart gives.
	actuator := &Actuator{host: host, declarationPath: filepath.Join(state, "actions.json"), now: time.Now}
	actuator.SweepDrills(ctx)

	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
	for _, data := range runningDataDirectories() {
		if data == drill.DataDir() || within(data, directory) {
			t.Errorf("a database is still running out of %s", data)
		}
	}
	if running := host.drills.store.current(); running != "" {
		t.Errorf("this host is still marked as running %s", running)
	}
	swept, found, _ := host.drills.store.read(drill.Name)
	if !found {
		t.Fatal("the swept drill left no record")
	}
	if swept.Passed() {
		t.Error("a drill nobody finished is recorded as passed")
	}
	if swept.Cleanup != DrillCleanupRemoved {
		t.Errorf("the sweep reports %s: %s", swept.Cleanup, swept.CleanupProof)
	}
	t.Logf("the sweep proved: %s", swept.CleanupProof)
	// And the directory is root's alone again, which is what it has to be
	// before the next drill is allowed to start.
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("%s is mode %o after the sweep, expected 700", directory, mode)
	}
}

// A restic restore proves two narrower things: the repository verifies, and a
// declared sample came back as the repository says it was.
func TestLiveDrillRestoresFilesAndComparesTheSample(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	sample := filepath.Join(root, "files/srv/ledger/config/ledger.yaml")
	drill := liveDrillDeclaration(t, state, map[string]any{
		"name": "ledger-files", "tool": "restic", "directory": directory, "account": liveDrillAccount,
		"repositoryFile": filepath.Join(root, "restic-repository"),
		"passwordFile":   filepath.Join(root, "restic-password"),
		"sample":         []any{sample},
		"maxBytes":       int64(256 << 20), "maxSeconds": 900,
		"limits": map[string]any{"cpuPercent": 50, "ioWeight": 50, "memoryMaxBytes": int64(512 << 20)},
	})

	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 15*time.Minute)
	for _, check := range record.Checks {
		t.Logf("check %s on %s: passed=%v -- %s", check.Check, check.Target, check.Passed, check.Detail)
	}
	if !record.Passed() {
		t.Fatalf("the file drill did not pass: %s at %s, %s", record.Status, record.Stage, record.Reason)
	}
	for _, wanted := range []string{DrillCheckRestore, DrillCheckRepository, DrillCheckSample} {
		if !liveCheckPassed(record, wanted) {
			t.Errorf("the file drill passed without proving %s", wanted)
		}
	}
	// A file restore does not claim any of the database checks.
	for _, absent := range []string{DrillCheckStarted, DrillCheckRecovered, DrillCheckIdentity} {
		if liveCheckPassed(record, absent) {
			t.Errorf("a file restore claimed %s, which a pile of files cannot answer", absent)
		}
	}
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
}

// A sample the snapshot does not hold fails the drill rather than passing it
// quietly.
func TestLiveDrillFailsOnASampleTheSnapshotDoesNotHold(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	drill := liveDrillDeclaration(t, state, map[string]any{
		"name": "ledger-files", "tool": "restic", "directory": directory, "account": liveDrillAccount,
		"repositoryFile": filepath.Join(root, "restic-repository"),
		"passwordFile":   filepath.Join(root, "restic-password"),
		"sample":         []any{filepath.Join(root, "files/srv/ledger/config/not-in-the-snapshot.yaml")},
		"maxBytes":       int64(256 << 20), "maxSeconds": 900,
		"limits": map[string]any{"cpuPercent": 50, "ioWeight": 50, "memoryMaxBytes": int64(512 << 20)},
	})

	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 15*time.Minute)
	if record.Passed() {
		t.Fatal("a drill passed on a sample the repository does not hold")
	}
	if !liveCheckFailed(record, DrillCheckSample) {
		t.Errorf("the record does not say which sample is missing: %v", record.Checks)
	}
	if record.Cleanup != DrillCleanupRemoved {
		t.Errorf("a failed file drill left data behind: %s", record.CleanupProof)
	}
}

// A wrong key is a failed drill with a reason, not a crash and not a pass.
func TestLiveDrillFailsOnAWrongKey(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	// Somewhere the drill account can actually read, so this test fails on
	// the key being wrong rather than on the file being unreadable.
	wrong := filepath.Join(root, "wrong-password")
	if err := os.WriteFile(wrong, []byte("not the repository's password\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(wrong) })
	drill := liveDrillDeclaration(t, state, map[string]any{
		"name": "ledger-files", "tool": "restic", "directory": directory, "account": liveDrillAccount,
		"repositoryFile": filepath.Join(root, "restic-repository"),
		"passwordFile":   wrong,
		"sample":         []any{filepath.Join(root, "files/srv/ledger/config/ledger.yaml")},
		"maxBytes":       int64(256 << 20), "maxSeconds": 900,
		"limits": map[string]any{"cpuPercent": 50, "ioWeight": 50, "memoryMaxBytes": int64(512 << 20)},
	})

	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{Drill: drill.Name}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 15*time.Minute)
	if record.Passed() {
		t.Fatal("a drill passed against a repository it could not open")
	}
	if record.Reason == "" {
		t.Error("a drill that could not open the repository says nothing about why")
	}
	// The reason says what the tool said and not what this host was told to
	// run: the repository path, the password file and the configuration are
	// the declaration's, and the record goes to the server.
	for _, secret := range []string{wrong, filepath.Join(root, "restic-repository"), "--password-file"} {
		if strings.Contains(record.Reason, secret) {
			t.Errorf("the reason carries %q out of the declaration: %s", secret, record.Reason)
		}
	}
	t.Logf("wrong key: %s at %s -- %s", record.Status, record.Stage, record.Reason)
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
}

// liveWaitForDrill polls the record the way a procedure's drill.status step
// does, and gives back what the drill came to.
func liveWaitForDrill(t *testing.T, host *hostOps, drill DeclaredDrill, within time.Duration) DrillRecord {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		record, found, err := host.drills.store.read(drill.Name)
		if err != nil {
			t.Fatalf("the record does not read back: %v", err)
		}
		if found && record.Finished() {
			return record
		}
		if time.Now().After(deadline) {
			t.Fatalf("the drill was still %s at the %s stage after %s", record.Status, record.Stage, within)
		}
		time.Sleep(time.Second)
	}
}

func liveWaitFor(t *testing.T, within time.Duration, ready func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s", within, what)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func liveCheckPassed(record DrillRecord, name string) bool {
	for _, check := range record.Checks {
		if check.Check == name && check.Passed {
			return true
		}
	}
	return false
}

func liveCheckFailed(record DrillRecord, name string) bool {
	for _, check := range record.Checks {
		if check.Check == name && !check.Passed {
			return true
		}
	}
	return false
}

// liveNoCustomerData holds the record to carrying nothing out of the data it
// restored. A drill reads a bank's ledger; the record travels to the server
// and onto a screen, so what it may carry is facts about the restore and
// nothing out of a row.
func liveNoCustomerData(t *testing.T, record DrillRecord, root string) {
	t.Helper()
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	// The fixture writes two rows' worth of values it knows the drill read, so
	// this looks for exactly the values a careless check would have copied out.
	for _, forbidden := range liveSecretsOf(root) {
		if forbidden != "" && strings.Contains(text, forbidden) {
			t.Errorf("the drill record carries something out of the restored data: %q", forbidden)
		}
	}
	// And no password file's contents, whatever else happens.
	if raw, err := os.ReadFile(filepath.Join(root, "restic-password")); err == nil {
		if secret := strings.TrimSpace(string(raw)); secret != "" && strings.Contains(text, secret) {
			t.Error("the drill record carries the repository password")
		}
	}
}

// liveSecretsOf reads the values the fixture recorded as the ones that must
// never leave the drill.
func liveSecretsOf(root string) []string {
	raw, err := os.ReadFile(filepath.Join(root, "secrets"))
	if err != nil {
		return nil
	}
	var secrets []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			secrets = append(secrets, line)
		}
	}
	return secrets
}

func liveUnitState(t *testing.T, unit string) string {
	t.Helper()
	out, _ := systemctlLive(t, "show", "--no-pager", "--property=ActiveState", "--", unit)
	_, value, _ := strings.Cut(out, "=")
	return strings.TrimSpace(value)
}

// liveCgroupOf reads back what a scope was actually held to, which is the only
// thing that says the declared limits reached the kernel.
func liveCgroupOf(t *testing.T, unit, file string) string {
	t.Helper()
	out, err := systemctlLive(t, "show", "--no-pager", "--property=ControlGroup", "--", unit)
	if err != nil {
		return ""
	}
	_, path, _ := strings.Cut(out, "=")
	raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimSpace(path), file))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// The declared share of the host reaches the kernel. A limit a drill asks for
// and does not get is a drill that can starve production on the same machine.
func TestLiveDrillHoldsItselfToTheDeclaredShareOfTheHost(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, filepath.Join(root, "drill")))

	account, err := user.Lookup(liveDrillAccount)
	if err != nil {
		t.Fatal(err)
	}
	unit := host.drillUnitName(drill, "probe")
	// Read from the unit's own cgroup, which /proc/self/cgroup names. The
	// root of the hierarchy carries no limits and would read as if none had
	// been asked for.
	read, err := host.sandboxed(context.Background(), drill, drillUnitTool, "probe", "/bin/sh", "-c",
		`g=/sys/fs/cgroup$(sed -n 's/^0:://p' /proc/self/cgroup); `+
			`cat "$g/cpu.max" "$g/memory.max" "$g/io.weight" 2>&1; id -u`)
	if err != nil {
		t.Fatalf("the unit would not run: %v (%s)", err, read)
	}
	t.Logf("inside the unit %s:\n%s", unit, read)
	// systemd 255 reports CPUQuota as a period pair, and the product asks for
	// a percentage of one cpu.
	wantQuota := strconv.Itoa(drill.Limits.CPUPercent*1000) + " 100000"
	if !strings.Contains(read, wantQuota) {
		t.Errorf("cpu.max inside the unit is not %q:\n%s", wantQuota, read)
	}
	if !strings.Contains(read, strconv.FormatInt(drill.Limits.MemoryMaxBytes, 10)) {
		t.Errorf("memory.max inside the unit is not %d:\n%s", drill.Limits.MemoryMaxBytes, read)
	}
	if !strings.Contains(read, "default "+strconv.Itoa(drill.Limits.IOWeight)) {
		t.Errorf("io.weight inside the unit is not %d:\n%s", drill.Limits.IOWeight, read)
	}
	if !strings.Contains(read, account.Uid) {
		t.Errorf("the unit did not run as %s (uid %s):\n%s", liveDrillAccount, account.Uid, read)
	}
	if strings.Contains(read, "\n0\n") {
		t.Error("the unit ran as root")
	}
}

// liveRestoredSetting reads one setting out of the restored cluster, which is
// how the isolation proof is checked against the cluster rather than against
// the product's own record of it.
func liveRestoredSetting(t *testing.T, root string, drill DeclaredDrill, name string) string {
	t.Helper()
	command := exec.Command(filepath.Join(root, "tools/bin/pgq"),
		fmt.Sprintf("host=%s port=%d user=%s dbname=%s", drill.SocketDir(), drill.Port, drill.Role, drill.Database),
		"SELECT current_setting("+quoteLiteral(name)+", true)")
	command.Env = append(commandEnv, "LD_LIBRARY_PATH="+filepath.Join(root, "tools/lib"))
	out, err := command.CombinedOutput()
	if err != nil {
		return ""
	}
	// The runner prints a row as [value]; an empty setting comes back as [].
	// A caller asking what a setting reads wants the value and not the row.
	return strings.Trim(strings.TrimSpace(string(out)), "[]")
}

// liveRepositoryCopy copies the fixture's pgBackRest repository, and writes a
// configuration naming the copy, so a test can break a repository without
// breaking the one every other test here reads. It gives back the path of the
// configuration to declare.
func liveRepositoryCopy(t *testing.T, root, name string) string {
	t.Helper()
	repository := filepath.Join(root, name)
	config := filepath.Join(root, name+".conf")
	t.Cleanup(func() {
		_, _ = sudoLive(t, "rm", "-rf", repository, config)
	})
	if out, err := sudoLive(t, "cp", "-a", filepath.Join(root, "repo"), repository); err != nil {
		t.Fatalf("the repository would not copy: %v (%s)", err, out)
	}
	original, err := os.ReadFile(filepath.Join(root, "pgbackrest.conf"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(string(original),
		"repo1-path="+filepath.Join(root, "repo"), "repo1-path="+repository)
	if body == string(original) {
		t.Fatal("the fixture's configuration does not name the repository where this test expects it")
	}
	written := filepath.Join(t.TempDir(), "pgbackrest.conf")
	if err := os.WriteFile(written, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// The drill account has to be able to read it, and the actuator reads the
	// declaration's path as root, so it goes where the fixture's own files are.
	if out, err := sudoLive(t, "cp", written, config); err != nil {
		t.Fatalf("the configuration would not be written: %v (%s)", err, out)
	}
	if out, err := sudoLive(t, "chmod", "644", config); err != nil {
		t.Fatalf("%v (%s)", err, out)
	}
	return config
}

// sudoLive runs one command as root. Only paths this test created are ever
// passed to it.
func sudoLive(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("sudo", append([]string{"-n", "--"}, args...)...).CombinedOutput()
	return string(out), err
}

// A repository whose own files have been altered since the backup was taken.
// This is the case a bank's backups are most likely to be in without anybody
// knowing: the tool wrote them, the tool lists them, and nothing has read them
// back. pgBackRest keeps a checksum of every file it stored, so a restore is
// where the alteration is found -- which is the whole argument for this
// feature.
func TestLiveDrillFailsOnARepositoryThatHasBeenAltered(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	config := liveRepositoryCopy(t, root, "repo-altered")

	// One file inside the stored copy of the cluster, overwritten with
	// something the same length. The manifest's checksum no longer matches it.
	// The largest stored file under the cluster's own data: a table or an
	// index, whichever this cluster's rows ended up in.
	listing, err := sudoLive(t, "bash", "-c",
		"find "+filepath.Join(root, "repo-altered", "backup/ledger")+
			" -path '*pg_data/base/*' -type f -printf '%s %p\n' | sort -rn | head -1 | cut -d' ' -f2-")
	if err != nil {
		t.Fatalf("the repository would not be read: %v (%s)", err, listing)
	}
	target := strings.TrimSpace(listing)
	if target == "" {
		t.Skip("this repository stores no file this test knows how to alter")
	}
	if out, err := sudoLive(t, "bash", "-c",
		"dd if=/dev/urandom of="+target+" bs=1k count=4 conv=notrunc status=none"); err != nil {
		t.Fatalf("the file would not be altered: %v (%s)", err, out)
	}
	t.Logf("altered %s", target)

	declaration := livePgBackRestDrill(root, directory)
	declaration["configPath"] = config
	drill := liveDrillDeclaration(t, state, declaration)
	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	t.Logf("altered repository: %s at %s -- %s", record.Status, record.Stage, record.Reason)
	if record.Passed() {
		t.Fatal("a drill passed against a repository whose stored files have been altered")
	}
	// The reason names the fault. pgBackRest answers this with an exit status
	// and nothing at all on the console, so the fault comes out of the log it
	// wrote inside the drill directory -- which the clean-up then removes, so
	// it is read while it is still there or not at all. What it says is the
	// tool's own words and not this product's guess at them: a file altered in
	// place fails where pgBackRest decompresses it, before any checksum is
	// compared, and a record that said "invalid checksum" would be inventing a
	// diagnosis.
	fault, found := strings.CutPrefix(
		record.Reason[strings.Index(record.Reason, "its log says:")+len("its log says:"):], " ")
	if !found || !strings.HasPrefix(fault, "ERROR:") || len(fault) < len("ERROR: ")+20 {
		t.Errorf("the reason does not carry what the tool's log said: %s", record.Reason)
	}
	// And it carries no path out of the declaration. The log names files
	// inside the repository and the record goes to the server.
	for _, path := range []string{root, config, filepath.Join(root, "repo-altered")} {
		if strings.Contains(record.Reason, path) {
			t.Errorf("the reason carries %q out of the declaration: %s", path, record.Reason)
		}
	}
	// It failed where it should have: in the restore, not in a check that ran
	// against half a cluster.
	if liveCheckPassed(record, DrillCheckRestore) {
		t.Error("the record says the restore succeeded")
	}
	if record.Cleanup != DrillCleanupRemoved {
		t.Fatalf("a failed drill left data behind: %s", record.CleanupProof)
	}
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
}

// An archive missing a segment the backup needs. The files come back, the
// cluster starts, and it can never reach a consistent point -- so this is a
// drill that must not report a usable restore, and the one case where the
// difference between "the tool succeeded" and "the data came back" is the
// whole answer.
func TestLiveDrillFailsWhenTheArchiveIsMissingASegment(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	// A drill that cannot reach its point waits recoverWait for it. Here it is
	// cut to something a test can sit through; on a host it is half an hour,
	// because a real cluster replaying a day of log is not a failure.
	host.drills.recoverWait = 90 * time.Second
	// A cluster that cannot reach a consistent point never accepts a
	// connection either -- hot standby only opens once recovery is consistent
	// -- so this drill ends at the start stage, after startWait. On a host
	// that is ten minutes, because a real cluster replaying a day of log takes
	// time to open; here it is cut to something a test can sit through.
	host.drills.startWait = 2 * time.Minute
	directory := filepath.Join(root, "drill")
	config := liveRepositoryCopy(t, root, "repo-nowal")

	segments := filepath.Join(root, "repo-nowal", "archive/ledger/17-1/0000000100000000")
	if out, err := sudoLive(t, "bash", "-c", "rm -rf "+segments+"/*"); err != nil {
		t.Fatalf("the archive would not be emptied: %v (%s)", err, out)
	}

	declaration := livePgBackRestDrill(root, directory)
	declaration["configPath"] = config
	drill := liveDrillDeclaration(t, state, declaration)
	if _, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	}); err != nil {
		t.Fatalf("the drill would not start: %v", err)
	}
	record := liveWaitForDrill(t, host, drill, 20*time.Minute)
	t.Logf("missing segment: %s at %s -- %s", record.Status, record.Stage, record.Reason)
	for _, check := range record.Checks {
		t.Logf("check %s: passed=%v -- %s", check.Check, check.Passed, check.Detail)
	}
	if record.Passed() {
		t.Fatal("a drill passed on a copy whose log is missing the segments it needs")
	}
	// The point is the thing that must not be claimed: nothing may say this
	// copy was restored to a moment in time.
	if record.PointLSN != "" || record.PointAt != nil {
		t.Errorf("the record claims a point (%s at %v) a cluster that never reached consistency cannot have", record.PointLSN, record.PointAt)
	}
	if liveCheckPassed(record, DrillCheckRecovered) {
		t.Error("the record says the recovery finished")
	}
	// The restore itself worked: the files came back and the fault is in what
	// they need to become a database. That distinction is the whole argument
	// for reading a copy back rather than trusting what the tool said of it.
	if !liveCheckPassed(record, DrillCheckRestore) {
		t.Errorf("the record does not say the files came back: %s", record.Reason)
	}
	if record.Cleanup != DrillCleanupRemoved {
		t.Fatalf("a failed drill left data behind: %s", record.CleanupProof)
	}
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s still holds %v (%v)", directory, holding, err)
	}
}

// A drill whose own size limit is more than the drill filesystem has free is
// refused before a single byte is written. A restore that fills a disk is the
// way a drill takes a host down, and on a host that runs production too it is
// the way a drill takes a bank down.
func TestLiveDrillRefusesWhenTheDirectoryHasTooLittleSpace(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	directory := filepath.Join(root, "drill")
	free, err := freeBytes(directory)
	if err != nil {
		t.Fatal(err)
	}
	declaration := livePgBackRestDrill(root, directory)
	declaration["maxBytes"] = int64(free) + int64(64<<20)
	drill := liveDrillDeclaration(t, state, declaration)

	facts, err := host.DrillStart(context.Background(), drill, DrillParameters{
		Drill: drill.Name, SystemIdentifier: drill.SystemIdentifier,
	})
	if err == nil {
		t.Fatalf("a drill that does not fit started anyway: %v", facts)
	}
	t.Logf("too little space: %v", err)
	if !strings.Contains(err.Error(), "free") {
		t.Errorf("the refusal does not say what is short: %v", err)
	}
	// Refused means nothing happened: no claim, no record, nothing written.
	if running := host.drills.store.current(); running != "" {
		t.Errorf("a refused drill claimed this host: %s", running)
	}
	empty, holding, err := directoryEmpty(directory)
	if err != nil || !empty {
		t.Fatalf("%s holds %v after a refusal (%v)", directory, holding, err)
	}
}

// A restored cluster that holds its production primary_conninfo and is put in
// standby mode: exactly what a copy taken from a standby comes back as. It
// must never reach the primary, because a drill that opened a replication
// connection to a bank's live database would be this product doing the damage
// it exists to prevent.
//
// The stages are driven one at a time here rather than through drill.start,
// because the state being tested -- standby.signal in the restored directory
// -- is one only a copy of a standby carries, and the fixture's copy is of a
// primary. What is planted is the file; everything that reads it is the
// product.
func TestLiveDrillNeverLetsARestoredClusterReachItsPrimary(t *testing.T) {
	root := liveDrillRoot(t)
	host, state := liveDrillHost(t, root)
	host.drills.recoverWait = 60 * time.Second
	directory := filepath.Join(root, "drill")
	drill := liveDrillDeclaration(t, state, livePgBackRestDrill(root, directory))

	// A listener standing in for the primary. Nothing may ever connect to it.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	reached := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			reached <- conn.RemoteAddr().String()
			_ = conn.Close()
		}
	}()
	primary := listener.Addr().(*net.TCPAddr)

	record := DrillRecord{Name: drill.Name, Tool: drill.Tool, Source: drill.Stanza,
		Account: drill.Account, StartedAt: time.Now().UTC(), Status: DrillRunning}
	ctx := context.Background()
	defer host.cleanUpDrill(ctx, drill, &record)
	if err := host.drillPrepare(ctx, drill, &record); err != nil {
		t.Fatalf("the drill would not prepare: %v", err)
	}
	if err := host.drillRestore(ctx, drill, &record); err != nil {
		t.Fatalf("the restore did not work: %v", err)
	}
	// What a copy of a standby carries: the signal file that puts the cluster
	// in standby mode, and a connection string pointing at the primary.
	//
	// The connection string is **appended** to postgresql.auto.conf and the
	// file is not replaced. pgBackRest writes the restore_command the cluster
	// fetches its log with into that same file, so replacing it leaves a
	// cluster that can never reach a consistent point -- which is a different
	// test, and one that proves nothing about reaching a primary.
	auto := filepath.Join(drill.DataDir(), "postgresql.auto.conf")
	before, err := sudoLive(t, "cat", auto)
	if err != nil {
		t.Fatalf("the restore wrote no %s: %v (%s)", auto, err, before)
	}
	staged := filepath.Join(t.TempDir(), "postgresql.auto.conf")
	if err := os.WriteFile(staged, []byte(before+fmt.Sprintf(
		"primary_conninfo = 'host=127.0.0.1 port=%d user=replicator application_name=drill-must-not-connect'\n"+
			"primary_slot_name = 'drill_must_not_use_this'\n", primary.Port)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, written := range []struct{ path, from string }{
		{filepath.Join(drill.DataDir(), "standby.signal"), filepath.Join(t.TempDir(), "standby.signal")},
		{auto, staged},
	} {
		if written.from != staged {
			if err := os.WriteFile(written.from, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := sudoLive(t, "install", "-o", liveDrillAccount, "-m", "600", written.from, written.path); err != nil {
			t.Fatalf("%s would not be planted: %v (%s)", written.path, err, out)
		}
	}
	t.Logf("the restore's own %s said: %s", filepath.Base(auto), strings.TrimSpace(before))

	// The recovery is allowed to fail: a standby that is told to stop at a
	// point and has no primary and no further log may sit in recovery until
	// the wait runs out. What matters is only what it did while it ran.
	recovered := host.drillRecover(ctx, drill, &record)
	t.Logf("recovery of a planted standby: %v", recovered)
	// And it has to have been the real thing, not a cluster that failed to
	// parse what was planted: a test that proves nothing connected because
	// nothing ever started proves nothing at all.
	if version := liveRestoredSetting(t, root, drill, "server_version"); version == "" {
		t.Fatalf("the restored cluster never opened, so this test would prove nothing: %v", recovered)
	} else {
		t.Logf("the planted standby opened and reports server_version %s", version)
	}
	for _, check := range record.Checks {
		t.Logf("check %s: passed=%v -- %s", check.Check, check.Passed, check.Detail)
	}

	select {
	case from := <-reached:
		t.Fatalf("the restored cluster opened a connection to its primary from %s", from)
	default:
	}
	// And it says so of itself: the connection string it was started with is
	// empty, whatever its own files hold.
	if setting := liveRestoredSetting(t, root, drill, "primary_conninfo"); setting != "" {
		t.Errorf("the restored cluster's primary_conninfo reads %q", setting)
	}
	if setting := liveRestoredSetting(t, root, drill, "primary_slot_name"); setting != "" {
		t.Errorf("the restored cluster's primary_slot_name reads %q", setting)
	}
	// A drill that could not be proven isolated is a failed drill, never a
	// checked one.
	if recovered == nil && !liveCheckPassed(record, DrillCheckIsolated) {
		t.Error("the recovery finished without proving the cluster was isolated")
	}
	host.cleanUpDrill(ctx, drill, &record)
	if record.Cleanup != DrillCleanupRemoved {
		t.Fatalf("the clean-up reports %s: %s", record.Cleanup, record.CleanupProof)
	}
	select {
	case from := <-reached:
		t.Fatalf("the restored cluster reached its primary from %s before it was removed", from)
	default:
	}
}
