package protection_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

// The fixtures below are Percona XtraBackup's and mariabackup's own
// metadata, written into a temporary directory by these tests. They began as
// what this file's author believed the tools write, and were afterwards
// checked against MariaDB's published page and against backup_mysql.cc in
// both trees, which is the file that writes the info document. That found one
// value wrong -- see the caveat in docs/dr-protection.md for what is settled
// and the three words that are not.
// Neither tool is installed on the host this was built on and neither was
// run: nothing here is captured from an execution. The files in
// testdata/xtrabackup are what this file's author believed a full backup that was
// then prepared, and the constants in this file are the variants of it that
// a site produces -- an unprepared copy, an incremental, MariaDB's spelling
// of the same two files, and the malformed shapes.
//
// The first site to install this is still the first to read a real one. The
// grammar is two lines of `key = value`, which is why reading it from the
// documentation is defensible where parsing a tool's JSON would be less so.

// theCopyTheTestsDeclare is the directory a declaration would name, the one
// an operator points xtrabackup --target-dir inside of.
const theCopyTheTestsDeclare = "2026-12-27_22-00-01"

// unpreparedCheckpoints is a complete copy that nobody has prepared. On disk
// it is indistinguishable from the prepared one above: same files, same
// size, same datafiles. Only this line says that InnoDB would refuse to
// start on it.
const unpreparedCheckpoints = `backup_type = full-backuped
from_lsn = 0
to_lsn = 15188961605
last_lsn = 15188962731
flushed_lsn = 15188961605
`

const incrementalCheckpoints = `backup_type = incremental
from_lsn = 15188961605
to_lsn = 15190004412
last_lsn = 15190004412
flushed_lsn = 15190004412
`

const incrementalInfo = `uuid = 9c1d2e3f-4a5b-11ec-8d3f-0242ac130002
tool_name = xtrabackup
tool_command = --backup --incremental-basedir=/var/backups/mysql/2026-12-27_22-00-01 --password=hunter2
server_version = 8.0.35
start_time = 2026-12-28 02:00:00
end_time = 2026-12-28 02:03:17
binlog_pos = filename 'binlog.000038', position '4096', GTID of the last change '3ff3b0a1-f0e9-11ec-9a1a-0242ac130002:1-91'
partial = N
incremental = Y
format = file
compressed = N
encrypted = N
`

// mariabackupInfo is what MariaDB 10.6 writes. The keys are the same, the
// tool is not, and the copy must be prepared with the tool that wrote it.
const mariabackupInfo = `uuid = 7b2c3d4e-5f60-11ec-9d3f-0242ac130002
tool_name = mariabackup
tool_command = --backup --target-dir=/srv/backup/2026-12-27_22-00-01 --password=hunter2
tool_version = 10.6.16-MariaDB
server_version = 10.6.16-MariaDB-1:10.6.16+maria~ubu2004
start_time = 2026-12-27 22:00:01
end_time = 2026-12-27 22:41:03
binlog_pos = filename 'mysql-bin.000037', position '1234', GTID of the last change '0-1-5'
partial = N
incremental = N
format = file
compressed = N
encrypted = N
`

// aCopy writes one backup where the tool would have left it: a subdirectory
// of the declared directory, holding the two metadata files under the names
// the given tool writes them.
func aCopy(t *testing.T, root, name, checkpointsFile, infoFile, checkpoints, info string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if checkpoints != "" {
		if err := os.WriteFile(filepath.Join(dir, checkpointsFile), []byte(checkpoints), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if info != "" {
		if err := os.WriteFile(filepath.Join(dir, infoFile), []byte(info), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func anXtraBackupCopy(t *testing.T, root, name, checkpoints, info string) {
	t.Helper()
	aCopy(t, root, name, "xtrabackup_checkpoints", "xtrabackup_info", checkpoints, info)
}

func aMariabackupCopy(t *testing.T, root, name, checkpoints, info string) {
	t.Helper()
	aCopy(t, root, name, "mariadb_backup_checkpoints", "mariadb_backup_info", checkpoints, info)
}

func declaredXtraBackup(directory string) protection.DeclaredBackup {
	return protection.DeclaredBackup{Name: "card-switch", Tool: "xtrabackup", Directory: directory}
}

func readXtraBackup(t *testing.T, directory string) protection.Backup {
	t.Helper()
	return answering(nil, nil, nil).Read(context.Background(), declaredXtraBackup(directory))
}

// localWallClock is how a time from these files is compared. XtraBackup
// writes start_time and end_time as a wall clock with no zone on it, so the
// reader reads them in the zone of the host that wrote them, which is the
// host it runs on. The expectation is built the same way rather than written
// out as a UTC string, so this test says what the reader promises in every
// zone a node might be installed in.
func localWallClock(t *testing.T, text string) string {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04:05", text, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	utc := at.UTC()
	return timeText(&utc)
}

func TestAPreparedCopyIsReadAsOneWhoseRedoLogWasApplied(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		string(fixture(t, "xtrabackup/full-prepared.info")))

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q detail %q, want read", backup.State, backup.Reason, backup.Detail)
	}
	if backup.Name != "card-switch" || backup.Tool != protection.ToolXtraBackup {
		t.Errorf("name %q tool %q", backup.Name, backup.Tool)
	}
	if backup.Source != root {
		t.Errorf("source %q, want the declared directory %q", backup.Source, root)
	}
	if len(backup.Copies) != 1 || backup.CopiesTruncated {
		t.Fatalf("%d copies, truncated %v, want the one copy on disk", len(backup.Copies), backup.CopiesTruncated)
	}

	made := backup.Copies[0]
	if made.ID != theCopyTheTestsDeclare {
		t.Errorf("copy id %q, want the directory an operator would restore from", made.ID)
	}
	if made.Type != "full-prepared" {
		t.Errorf("copy type %q, want the tool's own backup_type", made.Type)
	}
	if got := timeText(made.StartedAt); got != localWallClock(t, "2026-12-27 22:00:01") {
		t.Errorf("started %q", got)
	}
	if got := timeText(made.FinishedAt); got != localWallClock(t, "2026-12-27 22:41:03") {
		t.Errorf("finished %q", got)
	}
	// The metadata says nothing about how the run ended and nothing about
	// reading the copy back, so neither field is filled in from a guess.
	if made.Result != "" {
		t.Errorf("result %q, want none: this metadata does not say how a run ended", made.Result)
	}
	if made.Verification != nil {
		t.Errorf("verification %+v, want none: applying a redo log is not reading a copy back", *made.Verification)
	}

	state := made.XtraBackup
	if state == nil {
		t.Fatal("no xtrabackup state, so nothing says whether this copy would start")
	}
	if state.Prepared == nil || !*state.Prepared {
		t.Errorf("prepared %v, want true for a full-prepared copy", state.Prepared)
	}
	if state.ToolName != "xtrabackup" || state.ServerVersion != "8.0.35" {
		t.Errorf("written by %q from server %q", state.ToolName, state.ServerVersion)
	}
	if state.UUID != "2a4b5c6d-7e8f-11ec-9d3f-0242ac130002" {
		t.Errorf("uuid %q", state.UUID)
	}
	if state.Format != "file" {
		t.Errorf("format %q", state.Format)
	}
	assertLSN(t, "from", state.FromLSN, 0)
	assertLSN(t, "to", state.ToLSN, 15188961605)
	assertLSN(t, "last", state.LastLSN, 15188961605)
	assertLSN(t, "flushed", state.FlushedLSN, 15188961605)
	assertFlag(t, "compressed", state.Compressed, false)
	assertFlag(t, "encrypted", state.Encrypted, false)
	assertFlag(t, "partial", state.Partial, false)

	if state.BinlogFile != "binlog.000037" {
		t.Errorf("binary log file %q", state.BinlogFile)
	}
	if state.BinlogPosition == nil || *state.BinlogPosition != 1234 {
		t.Errorf("binary log position %v", state.BinlogPosition)
	}
	if state.BinlogGTIDSet != "3ff3b0a1-f0e9-11ec-9a1a-0242ac130002:1-5" {
		t.Errorf("binary log gtid %q", state.BinlogGTIDSet)
	}
}

// The failure this reader exists to prevent. A copy that was never prepared
// is a complete directory of datafiles that InnoDB will not open, and on
// disk it looks exactly like one that would.
func TestAnUnpreparedCopyIsNotPresentedAsOneThatWouldStart(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare, unpreparedCheckpoints, string(fixture(t, "xtrabackup/full-prepared.info")))

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read: the metadata is there", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 1 {
		t.Fatalf("%d copies", len(backup.Copies))
	}
	made := backup.Copies[0]
	if made.Type != "full-backuped" {
		t.Errorf("copy type %q, want the tool's own word for a copy nobody prepared", made.Type)
	}
	if made.XtraBackup == nil || made.XtraBackup.Prepared == nil {
		t.Fatalf("prepared %+v, want a stated false", made.XtraBackup)
	}
	if *made.XtraBackup.Prepared {
		t.Error("an unprepared copy is reported as prepared")
	}
	// Nothing else in the report may be read as this copy being ready. The
	// two fields a reader would look at for that are both empty.
	if made.Result != "" || made.Verification != nil {
		t.Errorf("result %q verification %+v on a copy that will not start", made.Result, made.Verification)
	}
}

func TestEachBackupTypeSaysWhetherTheRedoLogWasApplied(t *testing.T) {
	cases := []struct {
		backupType string
		prepared   *bool
	}{
		{"full-backuped", flag(false)},
		{"full-prepared", flag(true)},
		{"log-applied", flag(true)},
		{"incremental", flag(false)},
		// A word from a release this agent was not written against is carried
		// through as it is and claims nothing. Reading an unknown type as
		// prepared is the one mistake here that reports a copy as better than
		// it is.
		{"full-compacted", nil},
	}

	for _, test := range cases {
		t.Run(test.backupType, func(t *testing.T) {
			root := t.TempDir()
			anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
				"backup_type = "+test.backupType+"\nfrom_lsn = 0\nto_lsn = 15188961605\n", "")

			backup := readXtraBackup(t, root)

			if backup.State != protection.StateRead {
				t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
			}
			made := backup.Copies[0]
			if made.Type != test.backupType {
				t.Errorf("type %q, want the tool's own word %q", made.Type, test.backupType)
			}
			switch {
			case test.prepared == nil && made.XtraBackup.Prepared != nil:
				t.Errorf("prepared %v on a backup type this agent does not know", *made.XtraBackup.Prepared)
			case test.prepared != nil && (made.XtraBackup.Prepared == nil || *made.XtraBackup.Prepared != *test.prepared):
				t.Errorf("prepared %v, want %v", made.XtraBackup.Prepared, *test.prepared)
			}
		})
	}
}

// An incremental is only as good as the chain under it, and the link is that
// its from_lsn is its base's to_lsn. The reader reports both numbers for
// every copy so that whatever judges this evidence can follow the chain, and
// so that a chain with a hole in it is visible as a hole.
func TestAnIncrementalChainIsReportedWithTheNumbersThatLinkIt(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		string(fixture(t, "xtrabackup/full-prepared.info")))
	anXtraBackupCopy(t, root, "2026-12-28_02-00-00", incrementalCheckpoints, incrementalInfo)

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 2 {
		t.Fatalf("%d copies, want the base and its incremental", len(backup.Copies))
	}
	newest, base := backup.Copies[0], backup.Copies[1]
	if newest.ID != "2026-12-28_02-00-00" || base.ID != theCopyTheTestsDeclare {
		t.Fatalf("copies are %q then %q, want the newest first", newest.ID, base.ID)
	}
	if newest.Type != "incremental" {
		t.Errorf("newest type %q", newest.Type)
	}
	if newest.XtraBackup.FromLSN == nil || base.XtraBackup.ToLSN == nil {
		t.Fatalf("from %v and to %v, want both so the chain can be followed", newest.XtraBackup.FromLSN, base.XtraBackup.ToLSN)
	}
	if *newest.XtraBackup.FromLSN != *base.XtraBackup.ToLSN {
		t.Errorf("the incremental starts at %d and its base ends at %d", *newest.XtraBackup.FromLSN, *base.XtraBackup.ToLSN)
	}
	if newest.XtraBackup.BinlogFile != "binlog.000038" || newest.XtraBackup.BinlogPosition == nil || *newest.XtraBackup.BinlogPosition != 4096 {
		t.Errorf("the incremental's binary log coordinate is %q at %v", newest.XtraBackup.BinlogFile, newest.XtraBackup.BinlogPosition)
	}
}

// The directory an operator prunes by hand, or a retention script that
// deleted the base and kept the incrementals. The incremental is reported
// with the from_lsn no copy on this node ends at, so the hole is a fact
// rather than a silence.
func TestAnIncrementalWhoseBaseIsGoneSaysWhatItNeeds(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, "2026-12-28_02-00-00", incrementalCheckpoints, incrementalInfo)

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 1 {
		t.Fatalf("%d copies", len(backup.Copies))
	}
	orphan := backup.Copies[0]
	if orphan.XtraBackup.FromLSN == nil || *orphan.XtraBackup.FromLSN != 15188961605 {
		t.Fatalf("from lsn %v, want the base's end so a reader can see which base is missing", orphan.XtraBackup.FromLSN)
	}
	if orphan.XtraBackup.Prepared == nil || *orphan.XtraBackup.Prepared {
		t.Errorf("prepared %v, want a stated false: an incremental needs its base applied first", orphan.XtraBackup.Prepared)
	}
	for _, made := range backup.Copies {
		if made.XtraBackup.ToLSN != nil && *made.XtraBackup.ToLSN == *orphan.XtraBackup.FromLSN {
			t.Errorf("copy %q ends where the incremental begins, so this node does hold the base", made.ID)
		}
	}
}

func TestADirectoryThisAgentCannotReadHasNoCopiesRatherThanNone(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "never-taken")

	unreadable := t.TempDir()
	anXtraBackupCopy(t, unreadable, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")), "")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o755) })

	notADirectory := filepath.Join(t.TempDir(), "backups")
	if err := os.WriteFile(notADirectory, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		directory string
		want      string
	}{
		{"a directory no backup ever wrote", missing, protection.ReasonMissing},
		{"a directory this account may not read", unreadable, protection.ReasonNoPermission},
		{"a path that is a file", notADirectory, protection.ReasonNotConfigured},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.want == protection.ReasonNoPermission && os.Geteuid() == 0 {
				t.Skip("root reads a directory whatever its mode says")
			}

			backup := readXtraBackup(t, test.directory)

			if backup.State != protection.StateUnreadable || backup.Reason != test.want {
				t.Fatalf("state %q reason %q, want unreadable and %q", backup.State, backup.Reason, test.want)
			}
			if backup.Copies == nil || len(backup.Copies) != 0 {
				t.Errorf("copies %v, want an empty list and never a copy nobody read", backup.Copies)
			}
		})
	}
}

// A copy this agent could only half read is not a shorter list of copies.
// Every case below leaves the other copies in the directory readable, so a
// reader that reported what it could would report a source that looks
// smaller and healthy.
func TestMetadataThisAgentCannotReadRefusesTheWholeSource(t *testing.T) {
	const token = "the-secret-target-dir"
	cases := []struct {
		name        string
		checkpoints string
		want        string
	}{
		{"a file cut off before it said what kind of copy this is", "from_lsn = 0\nto_" + token, protection.ReasonMalformed},
		{"a file with no backup_type at all", "from_lsn = 0\nto_lsn = 15188961605\n", protection.ReasonMalformed},
		{"a figure that is not a number", "backup_type = full-prepared\nto_lsn = " + token + "\n", protection.ReasonMalformed},
		{"a figure that is negative", "backup_type = full-prepared\nto_lsn = -1\n", protection.ReasonMalformed},
		{"a figure too large for the number this reports", "backup_type = full-prepared\nto_lsn = 18446744073709551615\n", protection.ReasonMalformed},
		{"a line that is not key = value", "backup_type = full-prepared\n" + token + "\n", protection.ReasonMalformed},
		{"a line with a value and no key", "backup_type = full-prepared\n = " + token + "\n", protection.ReasonMalformed},
		{"a file over the cap", "backup_type = full-prepared\n# " + strings.Repeat("x", protection.MaxBackupMetadataBytes) + "\n", protection.ReasonTooLarge},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			anXtraBackupCopy(t, root, "2026-12-26_22-00-01",
				string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
				string(fixture(t, "xtrabackup/full-prepared.info")))
			anXtraBackupCopy(t, root, theCopyTheTestsDeclare, test.checkpoints, "")

			backup := readXtraBackup(t, root)

			if backup.State != protection.StateUnreadable || backup.Reason != test.want {
				t.Fatalf("state %q reason %q, want unreadable and %q", backup.State, backup.Reason, test.want)
			}
			if len(backup.Copies) != 0 {
				t.Errorf("%d copies beside a source that could not be read whole", len(backup.Copies))
			}
			if backup.Detail != "" {
				t.Errorf("detail %q: nothing from a file this agent could not parse may be reported", backup.Detail)
			}
			if strings.Contains(backup.Detail+backup.ToolError+backup.Source, token) {
				t.Error("the reading quotes the file's own content")
			}
		})
	}
}

// A figure the metadata does not give is absent. Zero is a real LSN and a
// real binary log position, so neither may stand in for one that was not
// written down.
func TestAFigureTheMetadataDoesNotGiveIsAbsentAndNeverZero(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		"backup_type = full-prepared\nto_lsn = 15188961605\n",
		"tool_name = xtrabackup\nbinlog_pos = \nstart_time = \n")

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	state := backup.Copies[0].XtraBackup
	if state.FromLSN != nil {
		t.Errorf("from lsn %d on a copy whose metadata gives none", *state.FromLSN)
	}
	if state.LastLSN != nil || state.FlushedLSN != nil {
		t.Errorf("last %v and flushed %v, want neither", state.LastLSN, state.FlushedLSN)
	}
	if state.BinlogPosition != nil {
		t.Errorf("binary log position %d where the server has no binary log", *state.BinlogPosition)
	}
	if state.BinlogFile != "" || state.BinlogGTIDSet != "" {
		t.Errorf("binary log %q at gtid %q", state.BinlogFile, state.BinlogGTIDSet)
	}
	if state.Compressed != nil || state.Encrypted != nil || state.Partial != nil {
		t.Errorf("compressed %v encrypted %v partial %v, want nothing said", state.Compressed, state.Encrypted, state.Partial)
	}
	if backup.Copies[0].StartedAt != nil || backup.Copies[0].FinishedAt != nil {
		t.Errorf("started %q finished %q on a copy with no times",
			timeText(backup.Copies[0].StartedAt), timeText(backup.Copies[0].FinishedAt))
	}
}

// Both tools append the GTID clause to binlog_pos only when GTIDs are on,
// so the shorter line is what a site running without them writes for every
// copy it takes. It must read as the coordinates it gives and not as a copy
// that recorded none: a point-in-time recovery is reachable from a file and
// an offset whether or not an identifier set was written beside them.
func TestACopyTakenWithGtidsOffStillReportsItsBinaryLogCoordinates(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		"tool_name = xtrabackup\nbinlog_pos = filename 'binlog.000041', position '9180'\n")

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	state := backup.Copies[0].XtraBackup
	if state.BinlogFile != "binlog.000041" {
		t.Errorf("binary log file %q, want the one the copy ends at", state.BinlogFile)
	}
	if state.BinlogPosition == nil || *state.BinlogPosition != 9180 {
		t.Errorf("binary log position %v, want the offset the copy ends at", state.BinlogPosition)
	}
	// Absent rather than wrong: the server wrote no identifier set, so there
	// is none to report, and reporting one would be inventing it.
	if state.BinlogGTIDSet != "" {
		t.Errorf("gtid set %q where the metadata gives none", state.BinlogGTIDSet)
	}
}

// MariaDB writes the same two documents under its own names. A site running
// MariaDB must not report a blank where a MySQL site reports a backup.
func TestMariabackupsSpellingReadsTheSameAsXtraBackups(t *testing.T) {
	mariadb := t.TempDir()
	aMariabackupCopy(t, mariadb, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")), mariabackupInfo)

	backup := readXtraBackup(t, mariadb)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 1 {
		t.Fatalf("%d copies", len(backup.Copies))
	}
	made := backup.Copies[0]
	if made.Type != "full-prepared" {
		t.Errorf("type %q", made.Type)
	}
	if made.XtraBackup.Prepared == nil || !*made.XtraBackup.Prepared {
		t.Errorf("prepared %v", made.XtraBackup.Prepared)
	}
	assertLSN(t, "to", made.XtraBackup.ToLSN, 15188961605)
	// Which tool wrote it is reported, because a copy mariabackup took is
	// prepared with mariabackup and xtrabackup will not do it.
	if made.XtraBackup.ToolName != "mariabackup" {
		t.Errorf("tool name %q, want the tool that wrote the copy", made.XtraBackup.ToolName)
	}
	if !strings.HasPrefix(made.XtraBackup.ServerVersion, "10.6.16-MariaDB") {
		t.Errorf("server version %q", made.XtraBackup.ServerVersion)
	}
	if made.XtraBackup.BinlogFile != "mysql-bin.000037" || made.XtraBackup.BinlogGTIDSet != "0-1-5" {
		t.Errorf("binary log %q at gtid %q, want MariaDB's own coordinates",
			made.XtraBackup.BinlogFile, made.XtraBackup.BinlogGTIDSet)
	}
}

// A copy written under one spelling and read beside one written under the
// other is still one copy, not two: a MariaDB upgrade changes the names the
// tool writes and leaves the old backups where they are.
func TestBothSpellingsInOneDirectoryAreOneCopyEach(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, "2026-12-26_22-00-01",
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")), mariabackupInfo)
	aMariabackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")), mariabackupInfo)

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 2 {
		t.Fatalf("%d copies, want one for each directory", len(backup.Copies))
	}
}

// tool_command is the command line the operator ran. On a great many sites
// it carries --password=, which is why it is never read, never logged and
// never reported. The whole reading is marshalled here because a field this
// agent added later would otherwise carry it quietly.
func TestNothingFromToolCommandReachesTheReport(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		string(fixture(t, "xtrabackup/full-prepared.info")))
	anXtraBackupCopy(t, root, "2026-12-28_02-00-00", incrementalCheckpoints, incrementalInfo)

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	body, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"hunter2",
		"--password",
		"password=",
		"tool_command",
		"--backup",
		"--target-dir",
		"--incremental-basedir",
		"kloudview_backup",
		"192.0.2.31",
	} {
		if strings.Contains(string(body), forbidden) {
			t.Errorf("the report carries %q from tool_command:\n%s", forbidden, body)
		}
	}
	// The coordinates on the same metadata are not secrets and are reported,
	// so this test fails if the whole file was dropped to pass the lines
	// above.
	if !strings.Contains(string(body), "binlog.000037") {
		t.Error("the binary log coordinate is missing, so nothing above was proven")
	}
}

func TestXtraBackupCopiesStopAtTheCapAndKeepTheNewest(t *testing.T) {
	const extra = 6
	root := t.TempDir()
	for i := range protection.MaxCopies + extra {
		anXtraBackupCopy(t, root, fmt.Sprintf("backup-%03d", i),
			fmt.Sprintf("backup_type = full-prepared\nfrom_lsn = 0\nto_lsn = %d\n", 15188961605+i),
			fmt.Sprintf("tool_name = xtrabackup\nstart_time = 2026-12-%02d %02d:00:00\nend_time = 2026-12-%02d %02d:30:00\n",
				1+i/24, i%24, 1+i/24, i%24))
	}

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != protection.MaxCopies || !backup.CopiesTruncated {
		t.Fatalf("%d copies, truncated %v, want %d and true", len(backup.Copies), backup.CopiesTruncated, protection.MaxCopies)
	}
	// Each fixture above is taken an hour after the one before it, so the
	// newest copies are the last names and the cap bites at the other end.
	kept := map[string]bool{}
	for _, made := range backup.Copies {
		kept[made.ID] = true
	}
	if !kept[fmt.Sprintf("backup-%03d", protection.MaxCopies+extra-1)] {
		t.Error("the newest copy was dropped")
	}
	if kept["backup-000"] {
		t.Error("the oldest copy was kept over a newer one")
	}
}

// Nothing is executed for one of these. The directory is the evidence, and
// there is no xtrabackup on the allowlist of binaries to run.
func TestAnXtraBackupSourceRunsNoCommandAtAll(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")), "")
	var argv []string

	answering(nil, nil, &argv).Read(context.Background(), declaredXtraBackup(root))

	if argv != nil {
		t.Errorf("an xtrabackup source ran %q", argv)
	}
	if path, found := protection.LookupTool(protection.ToolXtraBackup); found {
		t.Errorf("the lookup offers %q to run, and this reader must never run one", path)
	}
}

// A backup directory is often a mount point, so lost+found is in it, and a
// retention script leaves its own log beside the copies. Neither is a copy
// and neither may blank a node's evidence.
func TestAnEntryThatIsNotABackupIsNotACopyAndNotAFailure(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		string(fixture(t, "xtrabackup/full-prepared.info")))
	if err := os.Mkdir(filepath.Join(root, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "prune.log"), []byte("removed 2026-12-20_22-00-01\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The link most retention scripts keep. Followed, it would be the newest
	// copy on the node and the same copy twice.
	if err := os.Symlink(filepath.Join(root, theCopyTheTestsDeclare), filepath.Join(root, "latest")); err != nil {
		t.Fatal(err)
	}

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if len(backup.Copies) != 1 || backup.Copies[0].ID != theCopyTheTestsDeclare {
		t.Fatalf("copies %+v, want only the one backup in the directory", backup.Copies)
	}
}

// The declared directory before the first backup has run. It is a reading of
// a node that is set up and has nothing yet, which an operator has to be able
// to tell from a node whose backups this agent could not read at all.
func TestADirectoryNoBackupHasRunInYetIsARead(t *testing.T) {
	backup := readXtraBackup(t, t.TempDir())

	if backup.State != protection.StateRead || backup.Reason != "" {
		t.Fatalf("state %q reason %q, want read: the directory is there and empty", backup.State, backup.Reason)
	}
	if backup.Copies == nil || len(backup.Copies) != 0 {
		t.Errorf("copies %v, want an empty list", backup.Copies)
	}
}

// A copy still being written has its datafiles and not yet its checkpoints.
// It is not evidence of a backup, and it is not a reason to report nothing
// about the backups that did finish.
func TestACopyStillBeingWrittenIsNotReportedAsOne(t *testing.T) {
	root := t.TempDir()
	anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
		string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
		string(fixture(t, "xtrabackup/full-prepared.info")))
	aCopy(t, root, "2026-12-29_02-00-00", "xtrabackup_checkpoints", "xtrabackup_info", "", "tool_name = xtrabackup\n")

	backup := readXtraBackup(t, root)

	if backup.State != protection.StateUnreadable || backup.Reason != protection.ReasonMalformed {
		t.Fatalf("state %q reason %q, want unreadable and malformed: a copy with metadata and no checkpoints was half read",
			backup.State, backup.Reason)
	}
}

func assertLSN(t *testing.T, name string, got *int64, want int64) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s lsn %v, want %d", name, got, want)
	}
}

func assertFlag(t *testing.T, name string, got *bool, want bool) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s %v, want a stated %v", name, got, want)
	}
}

func flag(value bool) *bool { return &value }

// compressed is the one flag in the info document that does not take Y and N.
// MariaDB documents it as the word "compressed" when --compress was given and
// "N" when it was not:
//
//	https://mariadb.com/kb/en/files-created-by-mariabackup/
//	"If the --compress option was provided, then this value are `compressed`.
//	 Otherwise, this value are `N`."
//
// Read with the flag parser the other keys use, the word came back as nothing
// said -- so a compressed copy reported nothing about the one thing standing
// between it and a restore, and beside prepared, nothing-said reads as a copy
// that would start. It will not, until somebody decompresses it. That is a
// verdict better than the truth, and no fixture caught it because every
// fixture agreed with the reader: only the published format disagreed.
func TestACompressedCopyIsNotReportedAsOneThatWouldRestore(t *testing.T) {
	for _, one := range []struct {
		name  string
		value string
		want  bool
	}{
		{"the word MariaDB actually writes", "compressed", true},
		{"not compressed", "N", false},
		{"not compressed, spelled the other way", "no", false},
		// Anything this reader does not recognise is read as compressed,
		// because that is the direction that understates the verdict: a copy
		// called plain when it is compressed overstates it.
		{"a word from a release nobody taught this", "lz4", true},
	} {
		t.Run(one.name, func(t *testing.T) {
			root := t.TempDir()
			anXtraBackupCopy(t, root, theCopyTheTestsDeclare,
				string(fixture(t, "xtrabackup/full-prepared.checkpoints")),
				"compressed = "+one.value+"\n")

			backup := readXtraBackup(t, root)
			if len(backup.Copies) != 1 {
				t.Fatalf("state %q reason %q: %d copies", backup.State, backup.Reason, len(backup.Copies))
			}
			made := backup.Copies[0].XtraBackup
			if made == nil {
				t.Fatal("the copy carries no xtrabackup section")
			}
			if made.Compressed == nil {
				t.Fatalf("compressed = %q reads as nothing said, which beside prepared reads as a copy that would restore",
					one.value)
			}
			if *made.Compressed != one.want {
				t.Errorf("compressed = %q reads %v, want %v", one.value, *made.Compressed, one.want)
			}
		})
	}
}
