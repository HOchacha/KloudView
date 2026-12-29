package actuator

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A drill's record, and everything this host is asked about a declared drill
// before one is allowed to start.
//
// The record is what the drill is for. A restore that worked and was not
// written down is a restore nobody can show an auditor, and a restore that
// failed and was not written down is a host with a directory full of customer
// data and nothing saying why.
//
// Nothing in a record is the content of what was restored. It holds times,
// sizes, a log position, a system identifier, and whether each declared check
// passed. It never holds a row, a column value, a file's contents or a
// password, because a drill restores real customer data and a record is read
// by people who were not meant to see it.

// drillName is the state directory a drill's record lives in, beside the
// journal, the ledger and the fence records. Root-owned 0700: the agent
// account can read none of it.
const drillName = "drills"

// currentDrillName is the one drill this host is running, if any. One file,
// so "is a drill under way" is a question with one answer however many drills
// are declared. It is written before the restore starts and removed when the
// drill is cleaned up, which is also what a crash leaves behind for the next
// start to find.
const currentDrillName = "current"

// Where a drill got to. A drill that stopped reports the stage it stopped in,
// because "the restore failed" and "the restore worked and the cluster would
// not start" are different findings about a site.
const (
	DrillStagePrepare = "prepare"
	DrillStageRestore = "restore"
	DrillStageRecover = "recover"
	DrillStageChecks  = "checks"
	DrillStageCleanup = "cleanup"
	DrillStageDone    = "done"
)

// DrillStages is every stage a drill passes through, in order.
func DrillStages() []string {
	return []string{DrillStagePrepare, DrillStageRestore, DrillStageRecover, DrillStageChecks, DrillStageCleanup, DrillStageDone}
}

// How a drill ended. running is not an answer, it is the absence of one, and
// it is reported as itself rather than as a failure: a drill under way has not
// failed.
const (
	DrillRunning = "running"
	DrillPassed  = "passed"
	DrillFailed  = "failed"
	DrillRefused = "refused"
)

// What a drill's clean-up came to. A drill is not finished until this says
// removed: customer data left on a host is the drill's own failure, whatever
// the restore did.
const (
	DrillCleanupPending = "pending"
	DrillCleanupRemoved = "removed"
	DrillCleanupFailed  = "failed"
)

// DrillCheckOutcome is one declared question and the answer the restored
// database gave it. Detail never carries a value out of the data: a count, a
// number of seconds and the column's name are facts about the restore; the
// newest row's own timestamp is not reported, because a timestamp out of
// customer data is customer data.
type DrillCheckOutcome struct {
	Check  string `json:"check"`
	Target string `json:"target"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// The checks a drill runs, named so a record reads the same way whoever wrote
// the declaration. The first five are run for every database drill and are
// not declarable: a drill that did not ask them proves nothing.
const (
	DrillCheckRestore    = "restore-succeeded"
	DrillCheckStarted    = "cluster-started"
	DrillCheckRecovered  = "recovery-finished"
	DrillCheckAnswers    = "answers-a-query"
	DrillCheckIdentity   = "system-identifier-matches"
	DrillCheckIsolated   = "isolated-from-production"
	DrillCheckTable      = "table-present"
	DrillCheckNotEmpty   = "table-not-empty"
	DrillCheckNewestRow  = "newest-row-recent-enough"
	DrillCheckSample     = "sample-matches-the-repository"
	DrillCheckRepository = "repository-verified"
	// DrillCheckPoint is the point the restore reached, read from the
	// restored cluster itself. It passes whenever the cluster answered; what
	// it says is how much of the point could be read, because a backup whose
	// own write-ahead log carries no commit has a position and no time, and
	// the difference decides whether a data loss can be measured against it
	// at all.
	DrillCheckPoint = "point-reached"
)

// DrillRecord is what one drill came to. It is written before the restore
// begins and replaced at every stage, so a host that lost power in the middle
// of a drill still says which drill it was and where it had got to.
type DrillRecord struct {
	Name string `json:"name"`
	Tool string `json:"tool"`
	// Source is the stanza or the word repository: what the drill restored
	// from, as the declaration names it and never as a path. A path would be
	// the content of a file the reader of this record may not read.
	Source string `json:"source"`
	// Copy is the backup label or snapshot this restore was taken from, which
	// is what ties a drill to one copy in the evidence the agent already
	// reports.
	Copy    string `json:"copy,omitempty"`
	Account string `json:"account"`

	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Stage      string     `json:"stage"`
	Status     string     `json:"status"`
	Outcome    string     `json:"outcome,omitempty"`
	Reason     string     `json:"reason,omitempty"`

	// Seconds is how long each stage took, which is the measurement the whole
	// drill exists to take. Total is the whole of it including the clean-up.
	Seconds map[string]float64 `json:"seconds,omitempty"`
	// DataBytes is how much was restored, read from the filesystem after the
	// restore rather than from what the tool said it would be.
	DataBytes int64 `json:"dataBytes,omitempty"`

	SystemIdentifier string `json:"systemIdentifier,omitempty"`
	// PointLSN and PointAt are the point the restore reached, read from the
	// restored database itself while it was still in recovery. PointAt is
	// empty where the write-ahead log the backup carries held no commit at
	// all, which is a reading that was not taken rather than a point of zero.
	PointLSN string     `json:"pointLsn,omitempty"`
	PointAt  *time.Time `json:"pointAt,omitempty"`
	// ServerVersion is what the restored cluster says it is, which is how a
	// later drill is known to have run against a different major version.
	ServerVersion string `json:"serverVersion,omitempty"`

	Checks []DrillCheckOutcome `json:"checks,omitempty"`
	// Disabled is what was switched off for this drill: the settings the
	// restored cluster confirmed, read back from the cluster rather than
	// assumed from what it was told, and whether this host took a core limit,
	// which is a thing about the host and not about the cluster.
	Disabled []string `json:"disabled,omitempty"`

	Cleanup      string `json:"cleanup"`
	CleanupProof string `json:"cleanupProof,omitempty"`

	RunID             string `json:"runId,omitempty"`
	StepID            string `json:"stepId,omitempty"`
	Key               string `json:"key,omitempty"`
	DeclarationDigest string `json:"declarationDigest,omitempty"`
}

// Finished reports whether this drill has stopped, whichever way.
// Measure records how long one stage took. A record read back from disk has
// no map at all -- an empty one is written out as nothing and read back as
// nil -- so every write to it goes through here. The clean-up of a drill a
// killed process left behind is the path that found this, which is the worst
// possible place for a crash: it is what removes a copy of real customer data
// from a host.
func (r *DrillRecord) Measure(stage string, seconds float64) {
	if r.Seconds == nil {
		r.Seconds = map[string]float64{}
	}
	r.Seconds[stage] = seconds
}

func (r DrillRecord) Finished() bool { return r.Status != DrillRunning }

// Passed reports whether every check this drill ran passed and the clean-up
// removed what it restored. A drill that restored a usable database and left
// it on the host has not passed: the data is still there.
func (r DrillRecord) Passed() bool {
	if r.Status != DrillPassed || r.Cleanup != DrillCleanupRemoved {
		return false
	}
	for _, check := range r.Checks {
		if !check.Passed {
			return false
		}
	}
	return true
}

// Facts is the record as the answer carries it. Flat strings, because that is
// what travels back through the agent; the agent posts the record itself
// separately.
func (r DrillRecord) Facts() map[string]string {
	facts := map[string]string{
		"drill": r.Name, "tool": r.Tool, "source": r.Source,
		"stage": r.Stage, "status": r.Status, "cleanup": r.Cleanup,
		"startedAt": r.StartedAt.UTC().Format(time.RFC3339),
	}
	if r.Outcome != "" {
		facts["outcome"] = r.Outcome
	}
	if r.Copy != "" {
		facts["copy"] = r.Copy
	}
	if r.FinishedAt != nil {
		facts["finishedAt"] = r.FinishedAt.UTC().Format(time.RFC3339)
	}
	for stage, seconds := range r.Seconds {
		facts[stage+"Seconds"] = strconv.FormatFloat(seconds, 'f', 1, 64)
	}
	if r.DataBytes > 0 {
		facts["dataBytes"] = strconv.FormatInt(r.DataBytes, 10)
	}
	if r.SystemIdentifier != "" {
		facts["systemIdentifier"] = r.SystemIdentifier
	}
	if r.PointLSN != "" {
		facts["pointLsn"] = r.PointLSN
	}
	if r.PointAt != nil {
		facts["pointAt"] = r.PointAt.UTC().Format(time.RFC3339)
	}
	if r.ServerVersion != "" {
		facts["serverVersion"] = r.ServerVersion
	}
	if len(r.Disabled) > 0 {
		facts["disabled"] = strings.Join(r.Disabled, ",")
	}
	if r.CleanupProof != "" {
		facts["cleanupProof"] = r.CleanupProof
	}
	passed, failed := []string{}, []string{}
	for _, check := range r.Checks {
		if check.Passed {
			passed = append(passed, check.Check)
			continue
		}
		failed = append(failed, check.Check)
	}
	if len(passed) > 0 {
		facts["checksPassed"] = strings.Join(passed, ",")
	}
	if len(failed) > 0 {
		facts["checksFailed"] = strings.Join(failed, ",")
	}
	return facts
}

// drillStore is where a drill's record is kept. One file per declared drill,
// holding the newest drill of it, plus one file naming the drill under way.
type drillStore struct{ dir string }

func stateDrillDir(state string) string {
	if state == "" {
		state = StateDir
	}
	return filepath.Join(state, drillName)
}

func (s *drillStore) path(name string) string { return filepath.Join(s.dir, name+".json") }

// save writes a record durably. A drill writes its record before it touches a
// disk and after every stage, so a host that lost power mid-restore still
// says which directory holds what.
func (s *drillStore) save(record DrillRecord) error {
	if err := makeDirDurably(s.dir, 0o700); err != nil {
		return fmt.Errorf("the drill record directory %s could not be created: %w", s.dir, err)
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeDurably(s.path(record.Name), append(raw, '\n'), 0o600)
}

// read is the newest record of one drill, and false when there is none or it
// does not parse. A record that does not parse is never read as "no drill
// happened": the caller reports it as unreadable, because a drill whose record
// is gone may have left a directory full of data behind.
func (s *drillStore) read(name string) (DrillRecord, bool, error) {
	raw, err := os.ReadFile(s.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return DrillRecord{}, false, nil
		}
		return DrillRecord{}, false, err
	}
	var record DrillRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return DrillRecord{}, false, fmt.Errorf("%s does not parse: %w", s.path(name), err)
	}
	return record, true, nil
}

// current is the drill this host is running, and "" when none is. It is a
// separate file from the records so the question has one answer: a record left
// saying "running" by a killed process is answered by the sweep at the next
// start, and until then this file is what refuses a second drill.
func (s *drillStore) current() string {
	raw, err := os.ReadFile(filepath.Join(s.dir, currentDrillName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (s *drillStore) claim(name string) error {
	if err := makeDirDurably(s.dir, 0o700); err != nil {
		return err
	}
	return writeDurably(filepath.Join(s.dir, currentDrillName), []byte(name+"\n"), 0o600)
}

func (s *drillStore) release() error {
	err := os.Remove(filepath.Join(s.dir, currentDrillName))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncDirectory(s.dir)
}

// HeldDrill is the drill a host says it is running, read from the state
// directory without starting an actuator. The startup line and the check
// command both read it, so an operator who finds a host with a full disk is
// told which drill filled it.
func HeldDrill(state string) (DrillRecord, bool) {
	store := &drillStore{dir: stateDrillDir(state)}
	name := store.current()
	if name == "" {
		return DrillRecord{}, false
	}
	record, found, err := store.read(name)
	if err != nil || !found {
		return DrillRecord{Name: name, Status: DrillRunning, Stage: DrillStagePrepare,
			Reason: "this host is holding a drill and its record could not be read"}, true
	}
	return record, true
}

// drillDirectoryReady is why this host would refuse to restore into a declared
// drill's directory, or "" when it would accept it. The emptiness of the
// directory and the state of the host are deliberately not in here: those
// change between one minute and the next, and this is what the check command
// prints at install time, where an operator can still move the directory.
func drillDirectoryReady(drill DeclaredDrill) string {
	info, err := os.Lstat(drill.Directory)
	switch {
	case os.IsNotExist(err):
		return fmt.Sprintf("%s does not exist; create it as root with: install -d -m 0755 -o root -g root %s", drill.Directory, drill.Directory)
	case err != nil:
		return fmt.Sprintf("%s could not be read", drill.Directory)
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Sprintf("%s is a symbolic link, and a drill removes everything under its directory", drill.Directory)
	case !info.IsDir():
		return fmt.Sprintf("%s is not a directory", drill.Directory)
	}
	// The same rule the declaration itself is held to, for the same reason: a
	// directory somebody else can write is a directory somebody else can put a
	// link in, and this one is about to be filled with customer data and then
	// removed.
	if reason, ok := (Loader{}).checkDirectories(filepath.Join(drill.Directory, "x")); !ok {
		return reason
	}
	if _, err := user.Lookup(drill.Account); err != nil {
		return fmt.Sprintf("there is no account called %q on this host to restore as", clip(drill.Account))
	}
	if free, err := freeBytes(drill.Directory); err != nil {
		return fmt.Sprintf("the free space on %s could not be read", drill.Directory)
	} else if free < drill.MaxBytes {
		return fmt.Sprintf("%s has %s free and the drill allows a restore of up to %s",
			drill.Directory, bytesText(free), bytesText(drill.MaxBytes))
	}
	if drill.Restores() {
		for _, binary := range drillPostgresBinaries {
			path := filepath.Join(drill.BinDir, binary)
			info, err := os.Stat(path)
			if err != nil {
				return fmt.Sprintf("%s is not there, so nothing would start what this drill restores", path)
			}
			if info.Mode().Perm()&0o022 != 0 {
				return fmt.Sprintf("%s is mode 0%03o, writable by someone other than root", path, info.Mode().Perm())
			}
		}
	}
	return ""
}

// drillPostgresBinaries are the two programs a restored cluster needs. They
// come from the declaration's binDir because a host may hold several major
// versions and a backup restores under exactly one of them, so there is no
// fixed path this could be -- which is why the directory is held to the same
// ownership rule as everything else the declaration names.
var drillPostgresBinaries = []string{"postgres"}

// directoryEmpty reports whether a directory holds nothing at all. A drill
// restores into an empty directory and nothing else: a directory with
// something already in it is either production's or the leavings of a drill
// nobody cleaned up, and neither is a thing to write a restore over.
func directoryEmpty(dir string) (bool, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
		if len(names) == 4 {
			break
		}
	}
	return len(entries) == 0, names, nil
}

// freeBytes is how much room is left on the filesystem holding a path, as the
// unprivileged account would see it: f_bavail rather than f_bfree, because the
// blocks reserved for root are not blocks this restore may have.
func freeBytes(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

// deviceOf is the filesystem a path is on, which is how a drill directory is
// told from a filesystem production writes.
func deviceOf(path string) (uint64, error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Dev), nil
}

// bytesText is a size as a person reads one. Powers of 1024, because that is
// what df and every database's own reporting use.
func bytesText(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, exponent := float64(bytes), 0
	for value >= unit && exponent < 4 {
		value /= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %s", value, []string{"B", "KiB", "MiB", "GiB", "TiB"}[exponent])
}

// runningDataDirectories are the data directories of the database servers
// running on this host, read from each process's own command line. It is how
// "not a mount production uses" is answered with something rather than with a
// guess: a drill directory on the same filesystem as a live cluster's data is
// a restore that can fill the disk production writes to.
//
// What it cannot see is said rather than left to be inferred: a server whose
// data directory is not on its command line -- the usual case on a host that
// sets PGDATA in the environment instead -- is not in this list, and a drill
// beside it is not refused.
func runningDataDirectories() []string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	found := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		if len(argv) == 0 {
			continue
		}
		switch filepath.Base(argv[0]) {
		case "postgres", "postmaster", "mysqld", "mariadbd":
		default:
			continue
		}
		for i, arg := range argv {
			switch {
			case arg == "-D" && i+1 < len(argv):
				found = appendUnique(found, argv[i+1])
			case strings.HasPrefix(arg, "--datadir="):
				found = appendUnique(found, strings.TrimPrefix(arg, "--datadir="))
			}
		}
	}
	slices.Sort(found)
	return found
}

func appendUnique(list []string, value string) []string {
	if value == "" || slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}
