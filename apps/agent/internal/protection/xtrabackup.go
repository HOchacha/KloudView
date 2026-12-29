package protection

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Reading Percona XtraBackup and mariabackup copies.
//
// Nothing is executed here. Both tools write their own account of a copy
// beside it, as two documents of `key = value` lines, and those documents are
// the evidence: there is no xtrabackup on the agent's allowlist of binaries,
// no command built from the declaration, and no connection to the server the
// copy came from. Reading a file needs none of it.
//
// What is never read, and why this file says so twice. xtrabackup_info
// carries tool_command, the command line the operator ran, and on a great many
// sites that line holds --password=. It is not read into the report, not
// written to the log, and not quoted in a detail or an error. The guard is
// that infoKeys is an allowlist rather than a list of keys to drop afterwards:
// a key that is not in it reaches no variable that outlives one turn of the
// loop, so there is nowhere for a field added to the report later to pick it
// up from. Anything else a release puts in these documents is dropped the
// same way until somebody adds it to the list on purpose.
//
// binlog_pos is the exception that proves the rule. The file name, offset and
// identifier set on that line are what make a point between two copies
// reachable, so they are parsed out and reported; nothing else on the line is.
//
// Only the checkpoints document is evidence. It is the one that says whether
// a copy would start, so a checkpoints file whose grammar this agent does not
// follow makes the whole source unreadable rather than yielding a copy nobody
// can vouch for. The info document adds context to a copy the checkpoints has
// already established, so a line this agent cannot parse there costs that one
// fact and not the node's evidence.

// The two spellings of the same two documents. mariabackup has always written
// xtrabackup_checkpoints and xtrabackup_info; recent MariaDB writes
// mariadb_backup_checkpoints and mariadb_backup_info with the same grammar,
// and an upgrade leaves the copies taken before it where they are. A site
// that read only one spelling would report a blank for half its retention.
var (
	checkpointsNames = []string{"xtrabackup_checkpoints", "mariadb_backup_checkpoints"}
	infoNames        = []string{"xtrabackup_info", "mariadb_backup_info"}
)

// checkpointsFigures are the log sequence numbers read from a checkpoints
// document. A key that is not here is skipped rather than refused, for the
// version reason in pgbackrest.go: these tools add a line between releases,
// and an agent that refused a document with one in it would report nothing at
// all on the day a site upgrades. Which is why the key is matched before its
// value is parsed, and not after.
var checkpointsFigures = []string{"from_lsn", "to_lsn", "last_lsn", "flushed_lsn"}

// infoKeys is every key read from an info document. It is an allowlist and
// not a list of keys to skip, because the one thing that must never be read
// out of this document is a key that is in it. See the note above.
var infoKeys = []string{
	"uuid", "server_version", "tool_name", "start_time", "end_time",
	"binlog_pos", "format", "compressed", "encrypted", "partial",
}

// binlogPosition is the shape of binlog_pos. Only the three capturing groups
// are kept: the rest of the line, including the words around them, is not
// reported.
var binlogPosition = regexp.MustCompile(`filename '([^']*)', position '([^']*)'(?:, GTID of the last change '([^']*)')?`)

// metadataTimeLayout is how both tools write start_time and end_time: a wall
// clock with no zone on it. See xtraBackupTime.
const metadataTimeLayout = "2006-01-02 15:04:05"

// errNotMetadata is a checkpoints document this agent does not read. It never
// reaches the report: the reading says malformed and carries no detail,
// because what is in one of these files is the site's own and this agent has
// no idea what a release put there.
var errNotMetadata = errors.New("not a document this agent reads")

// readXtraBackup reads a directory of XtraBackup or mariabackup copies, one
// copy to a subdirectory. Nothing is run and nothing is written.
func (r BackupReader) readXtraBackup(ctx context.Context, declared DeclaredBackup) Backup {
	backup := Backup{
		Observation: r.observe(declared.Name, declared.Directory),
		Tool:        ToolXtraBackup,
		Copies:      []Copy{},
	}
	names, reason := backupDirectoryEntries(declared.Directory)
	if reason != "" {
		return r.unreadable(backup, reason, "")
	}
	copies := make([]Copy, 0, len(names))
	for _, name := range names {
		// A directory of copies is read entry by entry, so the deadline is
		// checked between them rather than only at the end: a round that ran
		// out of time must say so, and must not report the copies it reached
		// as though they were all of them.
		if ctx.Err() != nil {
			return r.unreadable(backup, ReasonTimedOut, "")
		}
		made, isCopy, reason := readXtraBackupCopy(filepath.Join(declared.Directory, name), name)
		if reason != "" {
			// One copy this agent could only half read is not a shorter list
			// of copies. The other copies in the directory are readable, so
			// reporting them would be reporting a source that looks smaller
			// and healthy.
			return r.unreadable(backup, reason, "")
		}
		if !isCopy {
			continue
		}
		copies = append(copies, made)
	}
	// make above is why this list is empty rather than absent on a directory
	// with no copies in it, as restic.go relies on for the same reason: an
	// empty list is a reading and a null is not.
	backup.Copies, backup.CopiesTruncated = newestCopies(copies)
	return r.read(backup)
}

// backupDirectoryEntries is every name in the declared directory, sorted, or
// the reason there are none to give. A plain file where a directory was
// declared is not-configured rather than missing: the path is there and the
// source is not what the declaration says it is, which is a different thing
// for an operator to fix.
func backupDirectoryEntries(directory string) ([]string, string) {
	dir, err := os.Open(directory)
	if err != nil {
		return nil, directoryReason(err)
	}
	defer dir.Close()
	// One more than the cap, so a directory over it is told from one at it.
	// An empty directory ends in io.EOF, and it is a reading: it is what a
	// declared directory looks like before the first backup has run, which
	// is a fact an operator needs and not a failure to read one.
	entries, err := dir.ReadDir(MaxBackupDirectories + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, directoryReason(err)
	}
	if len(entries) > MaxBackupDirectories {
		// Which copies are the newest is only knowable from the metadata
		// inside them, so a directory this agent cannot read through is
		// refused rather than answered from the names it happened to see
		// first.
		return nil, ReasonTooLarge
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		// Directories only, and a symbolic link is not one. The `latest`
		// link most retention scripts keep would otherwise be read as a
		// second copy of whatever it points at, and a link out of a
		// directory the agent account does not own would be a way to make
		// this reader open a file somewhere else.
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	// Sorted so that two copies the metadata timed the same keep an order a
	// reader can predict. The directory's own order is whatever the file
	// system last did.
	slices.Sort(names)
	return names, ""
}

// directoryReason says why a declared directory gave nothing. Each reason is
// a different thing for an operator to do, which is why there is no single
// one for "it did not open".
func directoryReason(err error) string {
	switch {
	case errors.Is(err, syscall.ENOTDIR):
		return ReasonNotConfigured
	case errors.Is(err, fs.ErrNotExist):
		return ReasonMissing
	case errors.Is(err, fs.ErrPermission):
		return ReasonNoPermission
	}
	return ReasonUnreachable
}

// readXtraBackupCopy reads one copy's own account of itself. isCopy is false
// for a directory that holds neither document, which is not a failure: a
// backup directory is often a mount point, so lost+found is in it, and a
// retention script leaves its own working directories beside the copies.
func readXtraBackupCopy(dir, name string) (made Copy, isCopy bool, reason string) {
	checkpointsRaw, hasCheckpoints, reason := readMetadataDocument(dir, checkpointsNames)
	if reason != "" {
		return Copy{}, true, reason
	}
	infoRaw, hasInfo, reason := readMetadataDocument(dir, infoNames)
	if reason != "" {
		return Copy{}, true, reason
	}
	if !hasCheckpoints {
		if !hasInfo {
			return Copy{}, false, ""
		}
		// A copy still being written has its data files and its info and not
		// yet its checkpoints. It is not evidence of a backup, and it is not
		// a directory this agent can say anything about either.
		return Copy{}, true, ReasonMalformed
	}
	state := XtraBackupCopy{}
	backupType, err := readCheckpoints(checkpointsRaw, &state)
	if err != nil {
		return Copy{}, true, ReasonMalformed
	}
	state.Prepared = preparedFromBackupType(backupType)
	var startedAt, finishedAt *time.Time
	if hasInfo {
		startedAt, finishedAt = readInfo(infoRaw, &state)
	}
	made = Copy{
		// The directory is the copy's id because it is what an operator
		// points --target-dir at, which is the name a recovery is performed
		// by. The tool's own uuid is reported beside it.
		ID:         name,
		Type:       sanitizeText(backupType),
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		XtraBackup: &state,
	}
	// Result and Verification stay empty. This metadata is written when a
	// copy finishes, so there is no word in it for how a run ended, and
	// applying a redo log is not reading a copy back: a prepared copy is not
	// a verified one and must not arrive looking like one. SizeBytes stays
	// empty for the same kind of reason -- the size of a copy is the size of
	// the data files, which is a walk of the directory and not a fact either
	// tool recorded.
	return made, true, ""
}

// readMetadataDocument reads whichever spelling of one document is there.
// present is true as soon as a file of either name exists, so a document that
// is there and cannot be read is never mistaken for one that was never
// written.
func readMetadataDocument(dir string, names []string) (raw []byte, present bool, reason string) {
	for _, name := range names {
		raw, reason := readCappedFile(filepath.Join(dir, name), MaxBackupMetadataBytes)
		if reason == ReasonMissing {
			continue
		}
		if reason != "" {
			return nil, true, reason
		}
		return raw, true, ""
	}
	return nil, false, ""
}

// readCheckpoints reads the document that decides whether a copy would start,
// and gives back the tool's own word for what kind of copy it is. Its grammar
// is held to strictly: a figure that is not a number, or a line that is not
// `key = value`, is a document this agent does not read, and a copy whose
// checkpoints could not be read is not a copy whose state anybody knows.
func readCheckpoints(raw []byte, state *XtraBackupCopy) (backupType string, err error) {
	for line := range strings.Lines(string(raw)) {
		key, value, ok := metadataLine(line)
		if key == "" {
			if !ok {
				return "", errNotMetadata
			}
			continue
		}
		if key == "backup_type" {
			backupType = value
			continue
		}
		if value == "" || !slices.Contains(checkpointsFigures, key) {
			continue
		}
		figure, err := strconv.ParseInt(value, 10, 64)
		// A negative log sequence number is not one, and one too large for
		// this figure would be reported as a different number. Either is a
		// document this agent does not read, rather than a figure quietly
		// absent from a copy whose chain a reader is about to check.
		if err != nil || figure < 0 {
			return "", errNotMetadata
		}
		switch key {
		case "from_lsn":
			state.FromLSN = &figure
		case "to_lsn":
			state.ToLSN = &figure
		case "last_lsn":
			state.LastLSN = &figure
		case "flushed_lsn":
			state.FlushedLSN = &figure
		}
	}
	if backupType == "" {
		return "", errNotMetadata
	}
	return backupType, nil
}

// readInfo reads the context around a copy the checkpoints has established.
// A line it cannot parse is skipped: this document grows between releases and
// none of it decides whether the copy would start.
func readInfo(raw []byte, state *XtraBackupCopy) (startedAt, finishedAt *time.Time) {
	for line := range strings.Lines(string(raw)) {
		key, value, _ := metadataLine(line)
		if key == "" || value == "" || !slices.Contains(infoKeys, key) {
			// Every other key ends here, tool_command among them. Its value
			// got as far as the local above and goes no further: the next
			// line overwrites it, and nothing between here and the switch
			// below can put it in the report, the log or an error.
			continue
		}
		switch key {
		case "uuid":
			state.UUID = sanitizeText(value)
		case "server_version":
			state.ServerVersion = sanitizeText(value)
		case "tool_name":
			state.ToolName = sanitizeText(value)
		case "format":
			state.Format = sanitizeText(value)
		case "compressed":
			state.Compressed = compressedFlag(value)
		case "encrypted":
			state.Encrypted = metadataFlag(value)
		case "partial":
			state.Partial = metadataFlag(value)
		case "start_time":
			startedAt = xtraBackupTime(value)
		case "end_time":
			finishedAt = xtraBackupTime(value)
		case "binlog_pos":
			readBinlogPosition(value, state)
		}
	}
	return startedAt, finishedAt
}

// readBinlogPosition takes the coordinates out of binlog_pos and nothing
// else. A line that does not match leaves all three empty rather than a
// position of 0, which is a real offset into a log file.
func readBinlogPosition(value string, state *XtraBackupCopy) {
	found := binlogPosition.FindStringSubmatch(value)
	if found == nil {
		return
	}
	state.BinlogFile = sanitizeText(found[1])
	state.BinlogGTIDSet = sanitizeText(found[3])
	if offset, err := strconv.ParseInt(found[2], 10, 64); err == nil && offset >= 0 {
		state.BinlogPosition = &offset
	}
}

// metadataLine splits one `key = value` line. A blank line gives no key and
// is not an error; a line with no separator gives no key and says so, which
// the strict reader refuses and the lenient one skips.
func metadataLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", "", true
	}
	// Split on the first separator only. A value may hold as many more as it
	// likes, and one of the values this would otherwise cut up is the command
	// line that is never read.
	name, rest, found := strings.Cut(line, "=")
	key = strings.TrimSpace(name)
	if !found || key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(rest), true
}

// preparedFromBackupType is the distinction this whole reader exists for.
//
// full-backuped is a complete copy of the data files with the redo log
// written beside them and not applied, so InnoDB will refuse to open it; it
// is a copy and it is not a recovery anybody could perform today.
// full-prepared and log-applied have had the log applied. incremental needs
// its base and every incremental between applied before any of that is true.
//
// A word this agent does not know claims nothing. Reading one as prepared
// would report a copy as better than it is, which is the one failure this
// collection must never produce.
func preparedFromBackupType(backupType string) *bool {
	prepared := true
	switch backupType {
	case "full-prepared", "log-applied":
		return &prepared
	case "full-backuped", "incremental":
		prepared = false
		return &prepared
	}
	return nil
}

// metadataFlag reads the Y or N both tools write. A word that is neither is
// nothing said, never a no: "this copy is not encrypted" and "the metadata
// did not mention encryption" are different facts about whether a restore
// would work.
func metadataFlag(value string) *bool {
	yes := true
	no := false
	switch strings.ToLower(value) {
	case "y", "yes", "true", "1":
		return &yes
	case "n", "no", "false", "0":
		return &no
	}
	return nil
}

// compressedFlag reads the compressed key, which is the one flag here that
// does not take Y and N. Both tools write the word "compressed" when
// --compress was given and "N" when it was not -- it is
// `xtrabackup_compress ? "compressed" : "N"` in backup_mysql.cc in each tree,
// not a MariaDB divergence -- so metadataFlag returns nil for a copy that is
// compressed, reporting "nothing said" about the one thing standing between
// that copy and a restore.
//
// The default is the opposite way round from every other flag in this file,
// and the asymmetry is the reason. A copy reported compressed when it is
// plain understates the verdict, which this product prefers. A copy reported
// plain when it is compressed overstates it: beside prepared, it reads as a
// copy that would start, when it will not until somebody decompresses it. So
// anything that is not plainly a no is read as compressed.
//
// metadataFlag is deliberately not widened to take the word: partial and
// incremental are documented as Y and N on the same page, and nil for an
// unknown value is right for them.
func compressedFlag(value string) *bool {
	plain := false
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "n", "no", "false", "0":
		return &plain
	}
	compressed := true
	return &compressed
}

// xtraBackupTime reads start_time and end_time.
//
// Both tools write a wall clock with no zone on it, so the only zone there is
// to read it in is the one the writer was in. The agent reads a file written
// by a process on its own host, so that is this host's zone, and it is read
// that way rather than as UTC: on a node east of UTC, reading a local time as
// UTC makes a copy look FRESHER than it is -- a wall clock of 22:41 written in
// KST happened at 13:41Z and would be read as 22:41Z, nine hours late -- and
// that is the direction this product must never be wrong in. West of UTC the
// same mistake makes a copy look older, which is safe. A value in no shape at
// all is no time rather than the zero time, which would read as 1970 and sort
// a copy last.
//
// Both tools build these with strftime("%Y-%m-%d %H:%M:%S") over localtime_r,
// so reading them in the host's zone is what the writer meant and not an
// assumption about it.
func xtraBackupTime(value string) *time.Time {
	at, err := time.ParseInLocation(metadataTimeLayout, value, time.Local)
	if err != nil {
		return nil
	}
	return timeOrNil(at)
}
