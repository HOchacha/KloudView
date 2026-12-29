package actuator

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What keeps a restore drill inside its own directory, asked of each of the
// four things that could take it outside: the paths the tool puts things at,
// the tool's own configuration and environment, the barrier the units carry,
// and what this host can see of the databases already running on it.

func isolationDrill(directory string) DeclaredDrill {
	return DeclaredDrill{
		Name: "ledger", Tool: DrillToolPgBackRest, Directory: directory, Account: "kv-drill",
		Stanza: "ledger", BinDir: "/usr/lib/postgresql/17/bin", Port: 55434,
		Database: "postgres", Role: "postgres", SystemIdentifier: "7312345678901234567",
		MaxBytes: 1 << 30, MaxSeconds: 1200,
		Limits: &DeclaredDrillLimits{CPUPercent: 50, IOWeight: 50, MemoryMaxBytes: 1 << 30},
	}
}

// Every option of the restore that could write outside the drill directory,
// delete something, start a program or change recovery is either on the
// command line or refuses a configuration that sets it. Nothing is listed and
// then forgotten about, which is what this reads the table for.
func TestEveryRestoreOptionThatCanReachOutsideIsSetOrRefused(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	options := drillPgBackRestOptions(drill, "/usr/bin/pgbackrest", "20261229-184310F")
	args := drillRestoreArguments(drill, "/usr/bin/pgbackrest", "20261229-184310F")
	for _, option := range options {
		if option.Does == "" {
			t.Errorf("the option %s is in the table and says nothing about what it does", option.Name)
		}
		switch option.Handling {
		case drillOptionSet:
			if !slices.Contains(args, "--"+option.Name+"="+option.Value) {
				t.Errorf("the option %s is handled by setting it and is not on the restore command line: %v", option.Name, args)
			}
		case drillOptionRefused, drillOptionRemote:
			if slices.Contains(args, "--"+option.Name+"="+option.Value) {
				t.Errorf("the option %s is not handled by setting it and is on the command line anyway", option.Name)
			}
		default:
			t.Errorf("the option %s is handled in a way nothing here knows: %q", option.Name, option.Handling)
		}
	}
}

// The values, named one by one. A table that listed every option and set
// delta=y would pass the test above.
func TestTheRestoreCommandLineAimsEverythingAtTheDrillDirectory(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	drill.ConfigPath = "/etc/pgbackrest/drill.conf"
	args := drillRestoreArguments(drill, "/usr/bin/pgbackrest", "20261229-184310F")
	for _, want := range []string{
		"--pg1-path=/var/lib/kloudview/drill/data",
		"--tablespace-map-all=/var/lib/kloudview/drill/tblspc",
		"--link-all=n",
		"--delta=n",
		"--force=n",
		"--type=default",
		"--archive-mode=off",
		"--set=20261229-184310F",
		"--cmd=/usr/bin/pgbackrest",
		"--lock-path=/var/lib/kloudview/drill/lock",
		"--log-path=/var/lib/kloudview/drill/log",
		"--config=/etc/pgbackrest/drill.conf",
		"--config-path=/var/lib/kloudview/drill",
		"--config-include-path=/var/lib/kloudview/drill/conf.d",
		"--allow-root=n",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("the restore is not run with %s:\n%v", want, args)
		}
	}
	// With nothing declared the tool would read /etc/pgbackrest/pgbackrest.conf,
	// which is production's. A drill reads the file the declaration names and
	// no other.
	bare := isolationDrill("/var/lib/kloudview/drill")
	if !slices.Contains(drillRestoreArguments(bare, "/usr/bin/pgbackrest", "x"), "--config="+os.DevNull) {
		t.Error("a drill that declares no configuration file is not told to read none")
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pgbackrest.conf")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A configuration naming an option the command line cannot safely override
// refuses the drill, and the refusal says which option, where, and what it
// would have done.
func TestAConfigurationThatCanSendTheRestoreOutsideRefusesTheDrill(t *testing.T) {
	for _, bad := range []struct{ option, line string }{
		{"tablespace-map", "tablespace-map=1=/var/lib/postgresql/17/ts1"},
		{"link-map", "link-map=pg_wal=/var/lib/postgresql/17/wal"},
		{"recovery-option", "recovery-option=restore_command=/usr/local/bin/fetch %f %p"},
		{"target-action", "target-action=promote"},
		{"target", "target=2026-12-29 00:00:00"},
		{"target-timeline", "target-timeline=latest"},
		{"db-include", "db-include=ledger"},
		{"db-exclude", "db-exclude=ledger"},
		{"cmd-ssh", "cmd-ssh=/usr/local/bin/ssh"},
		{"pg-version-force", "pg-version-force=13"},
		{"repo-s3-process-cmd", "repo1-s3-process-cmd=/usr/local/bin/creds"},
	} {
		t.Run(bad.option, func(t *testing.T) {
			drill := isolationDrill("/var/lib/kloudview/drill")
			drill.ConfigPath = writeConfig(t, "[global]\nrepo1-path=/srv/backup\n"+bad.line+"\n")
			reason := refuseDrillConfiguration(drill)
			if reason == "" {
				t.Fatalf("a configuration setting %s was accepted", bad.option)
			}
			if !strings.Contains(reason, bad.option) {
				t.Errorf("the refusal does not name %s: %s", bad.option, reason)
			}
			if !strings.Contains(reason, "configPath") {
				t.Errorf("the refusal does not say what to do about it: %s", reason)
			}
		})
	}
}

// And a production configuration that sets only what the command line does
// override is accepted. A refusal that caught every real configuration would
// leave a bank with no drill at all, so the line is drawn at the options that
// survive beside ours.
func TestAProductionConfigurationTheCommandLineOverridesIsAccepted(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	drill.ConfigPath = writeConfig(t, strings.Join([]string{
		"[global]", "repo1-path=/srv/backup", "repo1-retention-full=2",
		"delta=y", "force=y", "link-all=y", "archive-mode=preserve",
		"process-max=4", "log-path=/var/log/pgbackrest", "lock-path=/tmp/pgbackrest",
		"compress-type=lz4", "start-fast=y",
		"# tablespace-map=1=/srv/ts1", "[ledger]", "pg1-path=/var/lib/postgresql/17/main",
		"pg1-port=5432", "pg1-socket-path=/var/run/postgresql",
	}, "\n")+"\n")
	if reason := refuseDrillConfiguration(drill); reason != "" {
		t.Fatalf("an ordinary production configuration was refused: %s", reason)
	}
	// Each of those is beaten on the command line, which is the reason it is
	// accepted rather than refused.
	args := drillRestoreArguments(drill, "/usr/bin/pgbackrest", "x")
	for _, want := range []string{"--delta=n", "--force=n", "--link-all=n", "--archive-mode=off",
		"--pg1-path=/var/lib/kloudview/drill/data", "--log-path=/var/lib/kloudview/drill/log",
		"--lock-path=/var/lib/kloudview/drill/lock"} {
		if !slices.Contains(args, want) {
			t.Errorf("the configuration sets the opposite of %s and the command line does not carry it: %v", want, args)
		}
	}
}

// A configuration file a second account can write is one that can aim this
// restore, whatever it says today.
func TestAConfigurationSomebodyElseCanWriteRefusesTheDrill(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	drill.ConfigPath = writeConfig(t, "[global]\nrepo1-path=/srv/backup\n")
	if err := os.Chmod(drill.ConfigPath, 0o666); err != nil {
		t.Fatal(err)
	}
	reason := refuseDrillConfiguration(drill)
	if !strings.Contains(reason, "0666") || !strings.Contains(reason, "aim this restore") {
		t.Fatalf("a world-writable configuration was not refused for being one: %q", reason)
	}
}

// restic is given no configuration file because it reads none, so what is
// nailed down is its environment: every program a drill runs starts from
// nothing and is given the variables this product chose.
func TestEveryProgramADrillRunsStartsFromAnEnvironmentThisProductChose(t *testing.T) {
	host := newHostOps(&fenceStore{dir: t.TempDir()}, time.Now)
	host.drills.env = "/usr/bin/env"
	host.drills.extraEnv = []string{"LD_LIBRARY_PATH=/opt/tools/lib"}
	program := host.drillProgram("/usr/bin/restic", "restore", "latest")
	want := []string{"--", "/usr/bin/env", "-i", "LC_ALL=C", "LANG=C", "PATH=/usr/bin:/bin",
		"LD_LIBRARY_PATH=/opt/tools/lib", "/usr/bin/restic", "restore", "latest"}
	if strings.Join(program, " ") != strings.Join(want, " ") {
		t.Fatalf("a drill's program is not run with an environment of this product's own:\n got %v\nwant %v", program, want)
	}
	// RESTIC_PASSWORD_COMMAND is a program restic runs, and PGBACKREST_DELTA is
	// delta=y. Neither is in the list, which is the point of starting from
	// nothing rather than from whatever the service manager holds.
	for _, variable := range []string{"RESTIC_PASSWORD_COMMAND", "RESTIC_REPOSITORY", "PGBACKREST_DELTA", "HOME"} {
		for _, entry := range program {
			if strings.HasPrefix(entry, variable+"=") {
				t.Errorf("a drill's environment carries %s", variable)
			}
		}
	}
}

// A drill that cannot give its tools an environment of this product's own does
// not run with the one it inherited.
func TestADrillWithNoEnvProgramIsRefused(t *testing.T) {
	host := newHostOps(&fenceStore{dir: t.TempDir()}, time.Now)
	host.drills.systemdRun = "/usr/bin/systemd-run"
	host.drills.env = ""
	_, err := host.drillLaunch(isolationDrill("/var/lib/kloudview/drill"), drillUnitTool, "restore")
	if err == nil || !strings.Contains(err.Error(), "env") {
		t.Fatalf("a host with no env ran a drill anyway: %v", err)
	}
}

// The barrier, which is the one protection that holds when an argument is
// wrong. Read as what a unit is asked for, because that is what an operator
// checks against systemctl show.
func TestTheBarrierHoldsTheRestoreInsideTheDrillDirectory(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	properties := drillSandbox(drill, drillUnitTool, []string{"/var/lib/postgresql/17/main", "/srv/mysql"})
	for _, want := range []string{
		"--property=ProtectSystem=strict",
		"--property=ReadWritePaths=/var/lib/kloudview/drill",
		"--property=InaccessiblePaths=-/var/lib/postgresql/17/main",
		"--property=InaccessiblePaths=-/srv/mysql",
		"--property=PrivateTmp=yes",
		"--property=PrivateDevices=yes",
		"--property=ProtectHome=yes",
		"--property=NoNewPrivileges=yes",
		"--property=CapabilityBoundingSet=",
		"--property=LimitCORE=0",
	} {
		if !slices.Contains(properties, want) {
			t.Errorf("a restore unit is not held to %s:\n%v", want, properties)
		}
	}
	// Nothing in the barrier names a path the drill chose other than its own
	// directory, which is what "does not depend on the arguments" means.
	for _, property := range properties {
		if strings.HasPrefix(property, "--property=ReadWritePaths=") &&
			property != "--property=ReadWritePaths="+drill.Directory {
			t.Errorf("a restore unit may write somewhere other than the drill directory: %s", property)
		}
	}
	// A data directory inside the drill directory would make the drill's own
	// tree unreadable rather than production safe.
	inside := drillSandbox(drill, drillUnitTool, []string{filepath.Join(drill.Directory, "data")})
	for _, property := range inside {
		if strings.HasPrefix(property, "--property=InaccessiblePaths=") {
			t.Errorf("the drill's own directory was made inaccessible to itself: %s", property)
		}
	}
}

// The restored cluster gets the same barrier and one thing more: no network at
// all.
func TestTheRestoredClusterHasNoNetworkAndLogsIntoTheDrillDirectory(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	cluster := drillSandbox(drill, drillUnitCluster, nil)
	for _, want := range []string{
		"--property=PrivateNetwork=yes",
		"--property=RestrictAddressFamilies=AF_UNIX",
		"--property=StandardOutput=append:/var/lib/kloudview/drill/log/cluster.log",
		"--property=StandardError=append:/var/lib/kloudview/drill/log/cluster.log",
	} {
		if !slices.Contains(cluster, want) {
			t.Errorf("the restored cluster is not held to %s:\n%v", want, cluster)
		}
	}
	// A restore tool may reach a repository on another host, so it keeps the
	// families that reach one. A cluster has no such reason.
	tool := drillSandbox(drill, drillUnitTool, nil)
	if slices.Contains(tool, "--property=PrivateNetwork=yes") {
		t.Error("a restore tool was given no network, so a repository on another host could not be read")
	}
}

// Links. A backup records the path of every directory the data directory
// reached by one, and a restore that put them back there is a cluster writing
// into production the moment it opens.
func TestAClusterIsNotStartedOutOfARestoreWhoseLinksLeaveTheDrill(t *testing.T) {
	directory := t.TempDir()
	drill := isolationDrill(directory)
	for _, dir := range drill.DrillDirectories() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tablespaces := filepath.Join(drill.DataDir(), "pg_tblspc")
	if err := os.MkdirAll(tablespaces, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/var/lib/postgresql/17/ts1", filepath.Join(tablespaces, "16384")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/var/lib/postgresql/17/wal", filepath.Join(drill.DataDir(), "pg_wal")); err != nil {
		t.Fatal(err)
	}
	host := newHostOps(&fenceStore{dir: t.TempDir()}, time.Now)
	record := DrillRecord{Name: drill.Name}
	err := host.proveDrillPathsInside(drill, &record)
	if err == nil {
		t.Fatal("a restore whose tablespace and write-ahead log point into production was accepted")
	}
	for _, want := range []string{"pg_tblspc/16384", "pg_wal", "/var/lib/postgresql/17/ts1", "/var/lib/postgresql/17/wal"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
	if !liveCheckFailed(record, DrillCheckPaths) {
		t.Errorf("the record does not carry a failed %s check: %+v", DrillCheckPaths, record.Checks)
	}
}

// And the restore a drill actually produces passes it: a tablespace mapped
// into the drill's own directory is a relative link out of pg_tblspc, and a
// relative link is resolved against the directory it is in.
func TestLinksThatStayInsideTheDrillArePassed(t *testing.T) {
	directory := t.TempDir()
	drill := isolationDrill(directory)
	for _, dir := range drill.DrillDirectories() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tablespaces := filepath.Join(drill.DataDir(), "pg_tblspc")
	if err := os.MkdirAll(filepath.Join(drill.TablespaceDir(), "16384"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tablespaces, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../tblspc/16384", filepath.Join(tablespaces, "16384")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(drill.TablespaceDir(), "16385"), filepath.Join(tablespaces, "16385")); err != nil {
		t.Fatal(err)
	}
	host := newHostOps(&fenceStore{dir: t.TempDir()}, time.Now)
	record := DrillRecord{Name: drill.Name}
	if err := host.proveDrillPathsInside(drill, &record); err != nil {
		t.Fatalf("a restore whose links all stay inside the drill was refused: %v", err)
	}
	if !liveCheckPassed(record, DrillCheckPaths) {
		t.Fatalf("the record does not carry a passed %s check: %+v", DrillCheckPaths, record.Checks)
	}
}

// A running database's data directory is read from the process itself, four
// ways, because a drill beside a cluster it could not see is a drill that can
// fill production's disk. The relative one is the case this is here for.
func TestADatabaseDataDirectoryIsReadFromTheProcessItself(t *testing.T) {
	root := t.TempDir()
	previous := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = previous })
	data := filepath.Join(root, "clusters")
	if err := os.MkdirAll(filepath.Join(data, "relative"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "relative", "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plant := func(pid int, argv []string, cwd string, environ []string) {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(strings.Join(argv, "\x00")+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(strings.Join(environ, "\x00")+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cwd != "" {
			if err := os.Symlink(cwd, filepath.Join(dir, "cwd")); err != nil {
				t.Fatal(err)
			}
		}
	}
	plant(11, []string{"/usr/lib/postgresql/17/bin/postgres", "-D", "/srv/absolute"}, data, nil)
	plant(12, []string{"/usr/lib/postgresql/17/bin/postgres", "-D", "relative"}, data, nil)
	plant(13, []string{"/usr/lib/postgresql/17/bin/postgres"}, data, []string{"PGDATA=/srv/from-environ"})
	plant(14, []string{"/usr/lib/postgresql/17/bin/postgres"}, filepath.Join(data, "relative"), nil)
	plant(15, []string{"/usr/sbin/mysqld", "--datadir=/srv/mysql"}, data, nil)
	plant(16, []string{"/usr/lib/postgresql/17/bin/postgres"}, data, nil)
	plant(17, []string{"/usr/bin/vim", "-D", "/srv/not-a-database"}, data, nil)
	// The case this is all here for, as it is on a real host: a cluster
	// started with a relative -D, which by the time /proc can be read has
	// changed into that directory, so the relative name resolved against the
	// working directory names nothing and the working directory is the answer.
	plant(18, []string{"/usr/lib/postgresql/17/bin/postgres", "-D", "relative"}, filepath.Join(data, "relative"), nil)

	found, unknown := runningDatabases()
	want := map[int]string{
		11: "/srv/absolute",
		12: filepath.Join(data, "relative"),
		13: "/srv/from-environ",
		14: filepath.Join(data, "relative"),
		15: "/srv/mysql",
		18: filepath.Join(data, "relative"),
	}
	seen := map[int]bool{}
	for _, database := range found {
		expected, listed := want[database.PID]
		if seen[database.PID] {
			t.Errorf("pid %d was read twice", database.PID)
		}
		seen[database.PID] = true
		if !listed {
			t.Errorf("pid %d was read as a database with data at %s and should not have been", database.PID, database.DataDir)
			continue
		}
		if database.DataDir != expected {
			t.Errorf("pid %d: the data directory reads %s and is %s", database.PID, database.DataDir, expected)
		}
		if database.How == "" {
			t.Errorf("pid %d: nothing says how its data directory was found", database.PID)
		}
	}
	for pid, path := range want {
		if seen[pid] {
			continue
		}
		t.Errorf("pid %d writes to %s and was not read at all", pid, path)
	}
	// The one whose data directory nothing here can settle is named rather
	// than left out, because that is what refuses a drill beside it.
	if len(unknown) != 1 || !strings.Contains(unknown[0], "pid 16") {
		t.Fatalf("the server whose data directory could not be determined was not named: %v", unknown)
	}
	if !strings.Contains(unknown[0], "what a data directory holds") {
		t.Errorf("the line does not say what was tried: %s", unknown[0])
	}
}

// And a drill beside a database whose data directory could not be determined
// is refused, rather than allowed by a comparison that was never made.
func TestADrillIsRefusedBesideADatabaseThisHostCannotPlace(t *testing.T) {
	root := t.TempDir()
	previous := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = previous })
	dir := filepath.Join(root, "99")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte("/usr/lib/postgresql/17/bin/postgres\x00-D\x00main\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	reason := drillFilesystemShared(isolationDrill(t.TempDir()))
	if reason == "" {
		t.Fatal("a drill was allowed beside a cluster whose data directory could not be determined")
	}
	for _, want := range []string{"could not be determined", "absolute -D", "pid 99"} {
		if !strings.Contains(reason, want) {
			t.Errorf("the refusal does not say %q: %s", want, reason)
		}
	}
}

// The restored cluster is told where its own data directory is. `-D` names the
// directory PostgreSQL reads its configuration from, and data_directory inside
// that configuration names the one it runs on -- which Debian and Ubuntu
// packages set, and a restore brings that file with it.
func TestTheRestoredClusterIsToldWhichDataDirectoryItRunsOn(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	settings := drillSettings(drill)
	for _, want := range []string{
		"data_directory=/var/lib/kloudview/drill/data",
		"external_pid_file=",
		"log_directory=/var/lib/kloudview/drill/log",
		"log_statement=none",
		"recovery_target_timeline=current",
	} {
		if !slices.Contains(settings, want) {
			t.Errorf("the restored cluster is not told %s:\n%v", want, settings)
		}
	}
	// And it is read back out of the running cluster, because being told is not
	// being so.
	want := drillWant(drill)
	for _, name := range []string{"data_directory", "external_pid_file", "log_statement", "log_directory"} {
		if !slices.Contains(drillProvenSettings, name) {
			t.Errorf("%s is set on the command line and never read back", name)
		}
		if _, listed := want[name]; !listed {
			t.Errorf("%s is read back and nothing says what it has to read", name)
		}
	}
	if want["data_directory"] != drill.DataDir() {
		t.Errorf("data_directory is proven against %q and not the drill's own directory", want["data_directory"])
	}
}

// Every directory a drill makes is inside the drill directory, so the
// clean-up's one removal takes all of them.
func TestEveryDirectoryADrillMakesIsInsideItsOwn(t *testing.T) {
	drill := isolationDrill("/var/lib/kloudview/drill")
	for _, dir := range drill.DrillDirectories() {
		if !within(dir, drill.Directory) {
			t.Errorf("%s is not inside %s, so the clean-up would leave it behind", dir, drill.Directory)
		}
	}
	for _, dir := range []string{drill.TablespaceDir(), drill.LockDir(), drill.ConfigIncludeDir()} {
		if !slices.Contains(drill.DrillDirectories(), dir) {
			t.Errorf("%s is named by the drill and is not one of the directories it makes", dir)
		}
	}
}

// A drill reads a copy of a backup. The one thing it must never do is write
// into the repository that copy came from -- and restic writes a lock file
// into the repository for a read as much as for a write unless it is told not
// to. This is here because the barrier found it: with the repository read-only,
// `restic snapshots` retried the lock write silently until it was killed.
func TestNoResticRunInADrillTakesALockOnTheRepository(t *testing.T) {
	drill := isolationDrill(t.TempDir())
	drill.Tool = "restic"
	drill.RepositoryFile = "/etc/kloudview/drill-repository"
	drill.PasswordFile = "/etc/kloudview/drill-password"
	args := resticArguments(drill)
	for _, wanted := range []string{"--no-lock", "--no-cache"} {
		if !slices.Contains(args, wanted) {
			t.Errorf("every restic run in a drill carries %s, and these carry %v", wanted, args)
		}
	}
}
