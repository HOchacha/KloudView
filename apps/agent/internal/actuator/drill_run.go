package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Running a restore drill.
//
// This is the only thing in this product that writes a large amount of
// customer data to a host, and the only one that starts a database. Both of
// those are done beside a live cluster, often on the same machine the data
// came from, so the order of this file is the order of the argument:
//
//  1. Everything that could make this unsafe is refused before a byte is
//     written -- the directory, the filesystem, the free space, the account,
//     the host's own load, and whether this host is in the middle of a
//     recovery already.
//  2. The restore and the cluster run as an unprivileged account, inside a
//     transient systemd scope with the declared share of the host, so a
//     restore cannot starve production of cpu, memory or disk reads.
//  3. The restored cluster is told, on its own command line, to listen on
//     nothing but a private socket, to archive nothing, to contact nobody, to
//     load no extension and to run no command at the end of recovery. Then it
//     is asked what it actually did, and a cluster that is not what it was
//     told to be is a failed drill rather than a checked one.
//  4. It is cleaned up on every path out, including the one where this
//     process is killed and the one where the host is restarted.
//
// The thing this file is written against is a drill that reports success
// without a usable restore. Every check below says, in the record, what it
// proves; none of them says the recovery as a whole would work.

// drillPoll is how often a drill's own worker looks at what it started. A
// restore of a real database takes minutes to hours, so this is a slow loop
// on purpose: it exists to notice a finish, not to measure one.
const drillPoll = time.Second

// drillStartWait is how long the restored cluster has to open its socket and
// reach the point it was told to stop at. PostgreSQL's own startup on a
// restored cluster is bounded by how much write-ahead log the backup carries,
// which is the backup's business and not this product's, so the real bound is
// the drill's own maxSeconds and this is only the slice given to the open.
const drillStartWait = 10 * time.Minute

// drillPressureLimits are when this host is too busy to restore anything.
// Pressure stall information is read rather than load average because load
// counts processes and this asks about waiting: "some avg10" is the share of
// the last ten seconds in which at least one task was stalled on that
// resource. Twenty per cent is chosen, and the refusal says so -- nothing in
// any reference quantifies it -- on the grounds that a host stalling a fifth
// of the time is one whose operators have a problem already, and a drill is
// the one thing on it that can wait.
const drillPressureLimit = 20.0

// drillSettings is what the restored cluster is told to be, on its own command
// line, where it beats both postgresql.conf and postgresql.auto.conf.
// Measured on PostgreSQL 17.2 against a cluster restored by pgBackRest 2.60.2:
// every one of these reads back with source "command line", and the
// production archive_command the restore brought with it reads "(disabled)".
//
// Each line is here for a reason an operator can check:
//
//	listen_addresses, ssl          never on a network
//	unix_socket_*                  one private socket in the drill directory
//	archive_mode, archive_command  never pushes into the real repository
//	primary_conninfo, slot         never contacts the primary
//	hot_standby                    so the checks can read it during recovery
//	recovery_target*               stop at the backup's own consistent point
//	*_preload_libraries            no extension's background worker loads
//	max_logical_replication_*      no subscription's worker connects out
//	recovery_end_command,          neither runs a command out of production's
//	archive_cleanup_command          own configuration at the end of recovery
//	hba_file, ident_file           the drill's own, narrower than the restore's
//	autovacuum                     a read-only copy writes nothing
//	data_directory                 the drill's own, and this one is the reason
//	                               the list is read back at all
//	external_pid_file              writes, and on shutdown removes, a file at a
//	                               path production names
//	log_directory, log_statement   nothing of the data is written or logged
//	recovery_target_timeline         outside the drill directory
//
// data_directory is the one to read twice. `-D` names the directory
// PostgreSQL reads its configuration from, and `data_directory` inside that
// configuration names the directory it actually runs on. Debian and Ubuntu
// packages set it -- `data_directory = '/var/lib/postgresql/17/main'` is in
// every postgresql.conf they ship -- and a restore brings that file with it. A
// drill that started the restored directory without overriding it would have
// started a second postmaster on production's own data directory.
//
// archive_library is deliberately absent. It is PostgreSQL 15's replacement
// for archive_command and a drill restoring a 13 or a 14 copy would be given a
// parameter that version does not know, which is a cluster that will not start
// at all. It needs no override: it does nothing while archive_mode is off, and
// archive_mode is off here and read back.
//
// restore_command is deliberately absent: pgBackRest writes it into
// postgresql.auto.conf and it is how the backup's own write-ahead log is
// fetched out of the repository, which is a read of the repository and not a
// write to it. Which program that is, is pinned on pgBackRest's own command
// line instead -- see the cmd option in drill_options.go.
func drillSettings(drill DeclaredDrill) []string {
	return []string{
		"data_directory=" + drill.DataDir(),
		"external_pid_file=",
		"listen_addresses=",
		"ssl=off",
		"unix_socket_directories=" + drill.SocketDir(),
		"unix_socket_group=",
		"unix_socket_permissions=0700",
		"port=" + strconv.Itoa(drill.Port),
		"archive_mode=off",
		"archive_command=",
		"archive_cleanup_command=",
		"recovery_end_command=",
		"primary_conninfo=",
		"primary_slot_name=",
		"hot_standby=on",
		"recovery_target=immediate",
		"recovery_target_action=pause",
		"recovery_target_timeline=current",
		"shared_preload_libraries=",
		"session_preload_libraries=",
		"local_preload_libraries=",
		"max_logical_replication_workers=0",
		"hba_file=" + filepath.Join(drill.Directory, "pg_hba.conf"),
		"ident_file=" + filepath.Join(drill.Directory, "pg_ident.conf"),
		"autovacuum=off",
		"logging_collector=off",
		"log_destination=stderr",
		"log_directory=" + drill.LogDir(),
		"log_statement=none",
		"log_min_duration_statement=-1",
		"cluster_name=kloudview-drill",
	}
}

// drillProvenSettings are the ones read back from the running cluster and
// compared with what it was told. A cluster that is not what it was told to be
// fails the drill before a single declared check is counted, because the one
// thing worse than a drill that did not work is a drill that worked on
// production.
var drillProvenSettings = []string{
	"data_directory", "external_pid_file",
	"listen_addresses", "ssl", "unix_socket_directories", "port",
	"archive_mode", "primary_conninfo", "shared_preload_libraries",
	"session_preload_libraries", "local_preload_libraries",
	"max_logical_replication_workers", "recovery_end_command",
	"archive_cleanup_command", "autovacuum", "log_statement", "log_directory",
}

// drillWant is what each proven setting has to read back as. An empty string
// is a setting that has to be empty.
func drillWant(drill DeclaredDrill) map[string]string {
	return map[string]string{
		"data_directory":                  drill.DataDir(),
		"external_pid_file":               "",
		"log_statement":                   "none",
		"log_directory":                   drill.LogDir(),
		"listen_addresses":                "",
		"ssl":                             "off",
		"unix_socket_directories":         drill.SocketDir(),
		"port":                            strconv.Itoa(drill.Port),
		"archive_mode":                    "off",
		"primary_conninfo":                "",
		"shared_preload_libraries":        "",
		"session_preload_libraries":       "",
		"local_preload_libraries":         "",
		"max_logical_replication_workers": "0",
		"recovery_end_command":            "",
		"archive_cleanup_command":         "",
		"autovacuum":                      "off",
	}
}

// drillHBA is the restored cluster's whole authentication file. One line: the
// declared role, over the private socket in the drill directory, which is
// mode 0700 and owned by the drill account. There is no host line at all, so
// even a cluster that somehow came up listening on a network would
// authenticate nobody over it. This is narrower than the pg_hba.conf the
// restore brought with it, which is production's.
func drillHBA(drill DeclaredDrill) string {
	return "# Written by the KloudView actuator for one restore drill, and removed with it.\n" +
		"# One role, over one private socket in a directory only the drill account can enter.\n" +
		"local all " + drill.Role + " trust\n"
}

// drillIdent is the restored cluster's whole identity map: none. A map out of
// production's own file could turn an operating system account on this host
// into a role in the restored cluster.
const drillIdent = "# Written by the KloudView actuator for one restore drill. No map, on purpose.\n"

// drillWorker is one drill under way. The actuator keeps at most one, because
// one drill per host at a time is the rule.
type drillWorker struct {
	name   string
	cancel context.CancelFunc
	done   chan struct{}
}

// drillRunner is the half of hostOps that runs drills. It is separated out so
// the fields a drill needs -- its record store, the programs it runs, the one
// worker it may have -- read as the drill's own and not as the fence's.
type drillRunner struct {
	store      *drillStore
	pgBackRest string
	restic     string
	systemdRun string
	// env is env(1), which every program a drill runs goes through so that it
	// starts from no environment at all rather than from the service manager's.
	// extraEnv is what a host needs added to this product's own list: a library
	// path, where the tools are not installed from a package.
	env        string
	extraEnv   []string
	unitPrefix string
	// startWait is how long the restored cluster has to open and how long it
	// has to come out of recovery once it is let out, and recoverWait how long
	// the recovery itself has to reach the point it was told to stop at.
	// Fields so a test can drive each giving-up branch without waiting out the
	// real minutes.
	startWait   time.Duration
	recoverWait time.Duration
	// connect opens a session to what a drill restored. A field for the same
	// reason the declared clusters' is: a test drives the readings and the
	// refusals without a cluster.
	connect func(ctx context.Context, drill DeclaredDrill) (pgSession, error)
	// pressure is this host's own stall readings, a field so a test can hold
	// the refusal without loading the machine it runs on.
	pressure func() (map[string]float64, error)

	mu     sync.Mutex
	worker *drillWorker
}

// DrillParameters is what a drill.start takes. Drill names a declared entry;
// SystemIdentifier is the cluster the procedure believes this backup is of,
// checked against the declaration before anything runs and against the
// restored cluster's own answer afterwards. There is no path, no command and
// no option: all of those are in the declaration.
type DrillParameters struct {
	Drill            string `json:"drill"`
	SystemIdentifier string `json:"systemIdentifier"`
}

// DrillNameParameters is what the two actions that read or end a drill take.
type DrillNameParameters struct {
	Drill string `json:"drill"`
}

// DrillStart refuses everything it can before it writes anything, and then
// starts the drill on a worker of its own. It answers at once: a restore of a
// real database takes minutes to hours, and an action that held the host's one
// lock for that long would refuse every other action on the host, an unfence
// included.
func (h *hostOps) DrillStart(ctx context.Context, drill DeclaredDrill, params DrillParameters) (map[string]string, error) {
	facts := map[string]string{"drill": drill.Name, "tool": drill.Tool, "directory": drill.Directory}
	if err := h.drills.refuseDrill(h, drill); err != nil {
		facts["outcome"] = "not-started"
		return facts, err
	}
	record := DrillRecord{
		Name: drill.Name, Tool: drill.Tool, Source: drillSource(drill), Account: drill.Account,
		StartedAt: h.now(), Stage: DrillStagePrepare, Status: DrillRunning,
		Outcome: "started", Cleanup: DrillCleanupPending,
		SystemIdentifier: drill.SystemIdentifier, Seconds: map[string]float64{},
	}
	// The record goes down before the claim, and the claim before anything is
	// restored. A host killed between the two has a record of a drill that
	// never started, which reads as a drill that never started; the other
	// order leaves a claim with nothing behind it.
	if err := h.drills.store.save(record); err != nil {
		facts["outcome"] = "not-started"
		return facts, refuse("this drill was not recorded, so it was not started: %v", err)
	}
	if err := h.drills.store.claim(drill.Name); err != nil {
		facts["outcome"] = "not-started"
		return facts, refuse("this host could not be marked as running a drill, so none was started: %v", err)
	}
	h.drills.launch(h, drill, record)
	for key, value := range record.Facts() {
		facts[key] = value
	}
	facts["outcome"] = "started"
	return facts, nil
}

// DrillStatus is what the drill came to, read from the record. It touches
// nothing, so it is the one drill action that is safe to ask for at any
// moment and as often as a procedure likes.
func (h *hostOps) DrillStatus(ctx context.Context, drill DeclaredDrill) (map[string]string, error) {
	record, found, err := h.drills.store.read(drill.Name)
	if err != nil {
		return map[string]string{"drill": drill.Name, "outcome": "record-unreadable"},
			fmt.Errorf("this host is holding a record of the drill %s that does not read back, so what it left behind is not known from here: %v", drill.Name, err)
	}
	if !found {
		return map[string]string{"drill": drill.Name, "outcome": "no-drill-recorded"},
			refuse("this host has no record of the drill %s", drill.Name)
	}
	facts := record.Facts()
	// The whole record, as the document it is. The flattened facts above are
	// what an operator reads in a step's evidence; this is what the agent
	// forwards to the server, which keeps it, shows it and judges a group's
	// recovery from it. A drill's stages, its checks and the sentence each
	// check carries about what it proves do not survive being flattened to one
	// key=value line, and that sentence is the whole point.
	if document, err := json.Marshal(record); err == nil {
		facts[FactDrillRecord] = string(document)
	}
	if record.Status == DrillRunning {
		facts["outcome"] = "running"
		return facts, nil
	}
	if record.Passed() {
		return facts, nil
	}
	return facts, fmt.Errorf("the drill %s ended %s at the %s stage: %s", drill.Name, record.Status, record.Stage, orNone(record.Reason))
}

// DrillRelease ends a drill and removes what it restored, whatever state it
// is in. It is what a procedure calls when a drill has to stop, and what the
// uninstaller and the next start of this actuator call for a drill a killed
// process left behind.
func (h *hostOps) DrillRelease(ctx context.Context, drill DeclaredDrill) (map[string]string, error) {
	h.drills.stopWorker(drill.Name)
	record, found, _ := h.drills.store.read(drill.Name)
	if !found {
		record = DrillRecord{Name: drill.Name, Tool: drill.Tool, Source: drillSource(drill), StartedAt: h.now(),
			Status: DrillFailed, Stage: DrillStageCleanup,
			Reason: "this host held no record of the drill, so what it removed is all that is known"}
	}
	h.cleanUpDrill(ctx, drill, &record)
	if record.Status == DrillRunning {
		record.Status = DrillFailed
		record.Outcome = "released"
		if record.Reason == "" {
			record.Reason = "the drill was ended before it finished"
		}
	}
	finished := h.now()
	record.FinishedAt = &finished
	_ = h.drills.store.save(record)
	_ = h.drills.store.release()
	facts := record.Facts()
	if record.Cleanup != DrillCleanupRemoved {
		return facts, fmt.Errorf("the drill %s was ended and %s still holds data: %s", drill.Name, drill.Directory, orNone(record.CleanupProof))
	}
	facts["outcome"] = "released"
	return facts, nil
}

// drillSource is what the record calls what was restored from: the stanza, or
// the word repository for a tool whose repository is a path the reader of a
// record may not be shown.
func drillSource(drill DeclaredDrill) string {
	if drill.Stanza != "" {
		return drill.Stanza
	}
	return "repository"
}

// refuseDrill is every reason this host will not start a drill right now.
// Order matters: the cheap refusals that need nothing of the host come first,
// so a host that is simply busy is not stat'ed and read before it is told so.
func (r *drillRunner) refuseDrill(h *hostOps, drill DeclaredDrill) error {
	if running := r.store.current(); running != "" {
		if running == drill.Name {
			return refuse("the drill %s is already under way on this host; ask for its status, or release it", running)
		}
		return refuse("the drill %s is under way on this host, and one host runs one drill at a time", running)
	}
	// A host in the middle of a recovery is not a host to restore a copy on.
	// The fence records are the actuator's own, so this costs one directory
	// read and says something no other check does.
	if held := HeldFences(filepath.Dir(r.store.dir)); len(held) > 0 {
		units := make([]string, 0, len(held))
		for _, record := range held {
			units = append(units, record.Unit)
		}
		return refuse("this host is holding %v stopped, so it is in the middle of a recovery; a drill is the one thing here that can wait", units)
	}
	if reason := drillDirectoryReady(drill); reason != "" {
		return refuse("the drill %s cannot restore into %s: %s", drill.Name, drill.Directory, reason)
	}
	empty, holding, err := directoryEmpty(drill.Directory)
	if err != nil {
		return refuse("%s could not be read, so nothing says whether it is empty: %v", drill.Directory, err)
	}
	if !empty {
		return refuse("%s is not empty (it holds %v), and a drill restores into an empty directory and nothing else; release the last drill, or empty it by hand once you know what is in it",
			drill.Directory, holding)
	}
	// What the tool would be configured with, before it is run. An option in a
	// configuration file that the command line cannot safely override is a
	// refusal here rather than a restore that went somewhere else.
	if reason := refuseDrillConfiguration(drill); reason != "" {
		return refuse("the drill %s would be run with a configuration that can send the restore outside %s: %s",
			drill.Name, drill.Directory, reason)
	}
	if reason := drillFilesystemShared(drill); reason != "" {
		return refuse("%s", reason)
	}
	if reason, err := r.hostUnderPressure(); err == nil && reason != "" {
		return refuse("%s", reason)
	}
	return nil
}

// drillFilesystemShared refuses a drill directory on a filesystem a database
// running on this host writes its data to. A restore that fills that
// filesystem takes production down, and it would take the backups with it on
// a host whose repository is there too.
func drillFilesystemShared(drill DeclaredDrill) string {
	device, err := deviceOf(drill.Directory)
	if err != nil {
		return fmt.Sprintf("the filesystem holding %s could not be read, so nothing says whether production writes to it", drill.Directory)
	}
	running, unknown := runningDatabases()
	// A database whose data directory could not be settled is a database this
	// comparison cannot make, so the drill is refused rather than allowed by an
	// answer nobody took. It used to be allowed: a cluster started with a
	// relative -D gave a relative path, which cannot be resolved from another
	// process, and that cluster was left out of the comparison in silence.
	if len(unknown) > 0 {
		return fmt.Sprintf("this host is running %d database server(s) whose data directory could not be determined, so nothing says whether %s shares a filesystem with one of them: %s. Start each of them with an absolute -D, or stop it, and ask for the drill again",
			len(unknown), drill.Directory, strings.Join(unknown, "; "))
	}
	for _, database := range running {
		other, err := deviceOf(database.DataDir)
		if err != nil || other != device {
			continue
		}
		return fmt.Sprintf("%s is on the same filesystem as %s, which a database running on this host is writing to (%s); a restore that filled it would take that database down",
			drill.Directory, database.DataDir, database.How)
	}
	return ""
}

// hostUnderPressure reads this host's own stall readings. An error means the
// kernel does not publish them, which is not a reason to refuse: a reading
// that could not be taken says nothing, and the drill's own cpu, io and
// memory limits are what hold it back in that case.
func (r *drillRunner) hostUnderPressure() (string, error) {
	readings, err := r.pressure()
	if err != nil {
		return "", err
	}
	for _, resource := range []string{"cpu", "io", "memory"} {
		stalled, ok := readings[resource]
		if !ok || stalled < drillPressureLimit {
			continue
		}
		return fmt.Sprintf("this host stalled on %s for %.0f%% of the last ten seconds, over the %.0f%% a drill is allowed to start at; the figure is this product's own and the drill is the one thing here that can wait",
			resource, stalled, drillPressureLimit), nil
	}
	return "", nil
}

// readPressure is the kernel's own pressure stall information. "some avg10"
// is the share of the last ten seconds in which at least one task was stalled
// waiting for that resource.
func readPressure(root string) (map[string]float64, error) {
	readings := map[string]float64{}
	for _, resource := range []string{"cpu", "io", "memory"} {
		raw, err := os.ReadFile(filepath.Join(root, resource))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(line, "some ") {
				continue
			}
			for _, field := range strings.Fields(line) {
				value, found := strings.CutPrefix(field, "avg10=")
				if !found {
					continue
				}
				if parsed, err := strconv.ParseFloat(value, 64); err == nil {
					readings[resource] = parsed
				}
			}
		}
	}
	if len(readings) == 0 {
		return nil, errors.New("this kernel publishes no pressure stall information")
	}
	return readings, nil
}

// launch starts the worker. The worker's context is not the request's: the
// request is answered in a moment and the drill runs for as long as the
// declaration allows it.
func (r *drillRunner) launch(h *hostOps, drill DeclaredDrill, record DrillRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(drill.MaxSeconds)*time.Second)
	worker := &drillWorker{name: drill.Name, cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	r.worker = worker
	r.mu.Unlock()
	go func() {
		defer close(worker.done)
		defer cancel()
		h.runDrill(ctx, drill, record)
		r.mu.Lock()
		if r.worker == worker {
			r.worker = nil
		}
		r.mu.Unlock()
	}()
}

// Running reports whether a drill is under way on this host, which is what
// keeps the actuator's idle timer from stopping a process in the middle of
// one.
func (r *drillRunner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.worker != nil
}

// stopWorker ends the drill this process is running, if it is running one,
// and waits for its clean-up.
func (r *drillRunner) stopWorker(name string) {
	r.mu.Lock()
	worker := r.worker
	r.mu.Unlock()
	if worker == nil || (name != "" && worker.name != name) {
		return
	}
	worker.cancel()
	<-worker.done
}

// runDrill is the drill itself. Every path out of it goes through the
// clean-up, including the one where the context was cancelled and the one
// where a stage returned an error, because customer data left on a host is
// the drill's own failure whatever the restore did.
func (h *hostOps) runDrill(ctx context.Context, drill DeclaredDrill, record DrillRecord) {
	began := h.now()
	// Before anything of the copy is on this host. A failure here is recorded
	// and the drill goes on: a host that will not take the limit is not a host
	// to leave a bank without a drill, and what it means is written down.
	if err := forbidCore(); err != nil {
		record.Disabled = appendUnique(record.Disabled, "core dumps could not be forbidden: "+err.Error())
	} else {
		record.Disabled = appendUnique(record.Disabled, "core dumps forbidden for this process and its children")
	}
	// The barrier, written down before it is relied on. What the units were
	// held to does not depend on any argument this drill passes, so a reader of
	// the record can check it against systemctl show while the drill is
	// running, and read it afterwards against what the drill claimed.
	record.Disabled = appendUnique(record.Disabled, drillSandboxSummary(drill, drillInaccessiblePaths()))
	defer func() {
		// A panic here would leave a restored database and its data on the
		// host with nothing saying so. It is reported as a failed drill and
		// the clean-up still runs.
		if panicked := recover(); panicked != nil {
			record.Status = DrillFailed
			record.Reason = fmt.Sprintf("the drill stopped unexpectedly: %v", panicked)
			slog.Error("drill panicked", "drill", drill.Name, "panic", panicked)
		}
		h.cleanUpDrill(context.WithoutCancel(ctx), drill, &record)
		if record.Status == DrillRunning {
			record.Status = DrillPassed
			record.Outcome = "passed"
		}
		if record.Cleanup != DrillCleanupRemoved && record.Status == DrillPassed {
			record.Status = DrillFailed
			record.Outcome = "not-cleaned-up"
			record.Reason = "the restore worked and what it restored is still on this host"
		}
		finished := h.now()
		record.FinishedAt = &finished
		record.Stage = DrillStageDone
		record.Measure("total", finished.Sub(began).Seconds())
		if err := h.drills.store.save(record); err != nil {
			slog.Error("a finished drill was not recorded", "drill", drill.Name, "error", err)
		}
		if err := h.drills.store.release(); err != nil {
			slog.Error("this host is still marked as running a drill", "drill", drill.Name, "error", err)
		}
		slog.Info("drill finished", "drill", drill.Name, "status", record.Status,
			"stage", record.Stage, "cleanup", record.Cleanup, "seconds", record.Seconds["total"])
	}()

	stages := []struct {
		name string
		run  func(context.Context, DeclaredDrill, *DrillRecord) error
	}{
		{DrillStagePrepare, h.drillPrepare},
		{DrillStageRestore, h.drillRestore},
		{DrillStageRecover, h.drillRecover},
		{DrillStageChecks, h.drillChecks},
	}
	for _, stage := range stages {
		record.Stage = stage.name
		_ = h.drills.store.save(record)
		started := h.now()
		err := stage.run(ctx, drill, &record)
		record.Measure(stage.name, h.now().Sub(started).Seconds())
		if err != nil {
			record.Status = DrillFailed
			record.Outcome = stage.name + "-failed"
			record.Reason = err.Error()
			return
		}
	}
}

// drillPrepare makes the directories a drill needs, owned by the drill
// account, and writes the restored cluster's own authentication files. All of
// it is inside the drill directory, so all of it goes when that is emptied.
func (h *hostOps) drillPrepare(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	account, err := user.Lookup(drill.Account)
	if err != nil {
		return fmt.Errorf("there is no account called %q on this host: %w", clip(drill.Account), err)
	}
	uid, _ := strconv.Atoi(account.Uid)
	gid, _ := strconv.Atoi(account.Gid)
	if uid == 0 {
		return fmt.Errorf("the account %q is root, and a restore of customer data does not run as root", clip(drill.Account))
	}
	// The drill directory itself stays root-owned, and the account has to be
	// able to reach what is inside it. Mode 0710 with the account's own group
	// is traversal and nothing else: the account can open the three
	// directories below by name and cannot list the directory to find out
	// what else is there. It goes back to 0700 root:root when the drill is
	// cleaned up, so a host between drills has a directory nothing but root
	// can enter.
	if err := os.Chown(drill.Directory, 0, gid); err != nil {
		return fmt.Errorf("%s could not be given the group of %s: %w", drill.Directory, drill.Account, err)
	}
	if err := os.Chmod(drill.Directory, 0o710); err != nil {
		return fmt.Errorf("%s could not be opened to %s: %w", drill.Directory, drill.Account, err)
	}
	for _, dir := range drill.DrillDirectories() {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return fmt.Errorf("%s could not be created: %w", dir, err)
		}
		if err := os.Chown(dir, uid, gid); err != nil {
			return fmt.Errorf("%s could not be given to %s: %w", dir, drill.Account, err)
		}
		// Mode is set after the chown: chown clears the set-user-id and
		// set-group-id bits, and a mode set first would be a mode the chown
		// changed.
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("%s could not be given its permissions: %w", dir, err)
		}
	}
	if !drill.Restores() {
		return nil
	}
	for name, body := range map[string]string{"pg_hba.conf": drillHBA(drill), "pg_ident.conf": drillIdent} {
		path := filepath.Join(drill.Directory, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return fmt.Errorf("%s could not be written: %w", path, err)
		}
		if err := os.Chown(path, uid, gid); err != nil {
			return fmt.Errorf("%s could not be given to %s: %w", path, drill.Account, err)
		}
	}
	return nil
}

// drillRestore runs the tool. Nothing here is a shell and no argument comes
// from anywhere but the declaration.
func (h *hostOps) drillRestore(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	switch drill.Tool {
	case DrillToolPgBackRest:
		return h.restorePgBackRest(ctx, drill, record)
	case DrillToolRestic:
		return h.restoreRestic(ctx, drill, record)
	}
	return fmt.Errorf("%q is not a tool this build restores with", clip(drill.Tool))
}

// drillToolError keeps the tool's own words and drops the command line.
//
// runCommand writes the whole argv into its error, which is right for a fence:
// an operator reading the journal wants to see exactly what was run. A drill's
// error goes somewhere else -- into the record, to the server, onto a console
// -- and the argv carries the declaration's own paths: the repository, the
// password file, the configuration. The whole point of keeping the
// declaration on the host is that the server never learns those, and an error
// message is no reason to send them.
func drillToolError(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if _, after, found := strings.Cut(text, " exited "); found {
		if status, output, split := strings.Cut(after, ": "); split {
			if output = strings.TrimSpace(output); output != "" {
				return fmt.Errorf("the tool exited %s and said: %s", status, clip(output))
			}
			return fmt.Errorf("the tool exited %s and said nothing", status)
		}
		return fmt.Errorf("the tool exited %s", strings.TrimSpace(after))
	}
	// Anything that is not an exit status is this host's own problem --
	// no such program, a deadline, a signal -- and says nothing about a path.
	return err
}

// drillLogFault is what the tool wrote in its own log about why it stopped,
// for the one case the record most needs it in: pgBackRest answers a repository
// whose stored files have been altered with an exit status and nothing at all
// on the console, and the log it wrote the reason to is inside the drill
// directory and is removed with it. So it is read here, while it is still
// there, and reduced to the fault -- the tool's own words for it, because what
// a bank needs is pgBackRest's account of its repository and not this
// product's guess at one.
//
// Every absolute path is taken out of it. The log names files inside the
// repository and the data directory, and the record travels to the server and
// onto a screen: what a reader needs is "invalid checksum", not where a bank
// keeps its backups.
func drillLogFault(drill DeclaredDrill) string {
	entries, err := os.ReadDir(drill.LogDir())
	if err != nil {
		return ""
	}
	var fault string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(drill.LogDir(), entry.Name()))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(body), "\n") {
			if index := strings.Index(line, "ERROR:"); index >= 0 {
				fault = strings.TrimSpace(line[index:])
			}
		}
	}
	if fault == "" {
		return ""
	}
	return ", and its log says: " + clip(withoutPaths(fault))
}

// withoutPaths replaces every absolute path in a line with <path>.
var absolutePath = regexp.MustCompile(`/[^\s'"]+`)

func withoutPaths(line string) string {
	return absolutePath.ReplaceAllString(line, "<path>")
}

// forbidCore stops this process and everything it forks from dumping core.
//
// This is here because of something that happened. Stopping a restored cluster
// sends SIGQUIT, which is a crash as far as the kernel is concerned, and on a
// host whose core_pattern pipes to a crash handler -- Ubuntu's apport does --
// that wrote a 2.3 MB report of a drill process's memory into /var/crash. The
// clean-up read the drill directory back and correctly reported it empty. The
// bank's restored data was outside it, in a file nothing in this product looks
// at and nothing in this product put there.
//
// A restore tool holds pieces of that data in memory too, so the limit is set
// on this process before a drill starts and inherited by every scope a stage
// runs in. A kernel that is not allowed to dump never calls the handler.
func forbidCore() error {
	return syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})
}

func (h *hostOps) restorePgBackRest(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	if h.drills.pgBackRest == "" {
		return errors.New("pgbackrest is not installed on this host, so there is nothing to restore with")
	}
	// What the repository holds, before anything is restored, so the record
	// names the copy this drill was of and the size is checked against what
	// the declaration allows.
	read := drillReadArguments(drill, h.drills.pgBackRest)
	info, err := h.sandboxed(ctx, drill, drillUnitTool, "info", h.drills.pgBackRest,
		append(slices.Clone(read), "--output=json", "info")...)
	if err != nil {
		return fmt.Errorf("pgbackrest would not say what the stanza %s holds: %v", drill.Stanza, err)
	}
	label, size, err := newestPgBackRestBackup(info)
	if err != nil {
		return err
	}
	record.Copy = label
	if size > drill.MaxBytes {
		return fmt.Errorf("the newest copy of %s is %s and this drill allows a restore of up to %s",
			drill.Stanza, bytesText(size), bytesText(drill.MaxBytes))
	}
	if free, err := freeBytes(drill.Directory); err == nil && free < size {
		return fmt.Errorf("%s has %s free and the copy to restore is %s", drill.Directory, bytesText(free), bytesText(size))
	}
	// Every option of the restore that could write outside the drill, delete
	// something, start a program or change recovery, on the command line, where
	// it beats the configuration file the declaration named.
	restore := append(drillRestoreArguments(drill, h.drills.pgBackRest, label), "restore")
	if _, err := h.sandboxed(ctx, drill, drillUnitTool, "restore", h.drills.pgBackRest, restore...); err != nil {
		return fmt.Errorf("the restore of %s failed: %v%s", drill.Stanza, err, drillLogFault(drill))
	}
	record.DataBytes = directoryBytes(drill.DataDir()) + directoryBytes(drill.TablespaceDir())
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckRestore, Target: drill.Stanza, Passed: true,
		Detail: "pgbackrest restored " + label + " and said it succeeded; that the files are there, not that they open",
	})
	// And every link in what it wrote points inside the drill directory. This
	// is read back from the restored tree, after the restore and before
	// anything is started from it, because a link out of pg_tblspc is a cluster
	// that writes to production the moment it opens.
	return h.proveDrillPathsInside(drill, record)
}

// jsonAfterWarnings is the document in a tool's output, with whatever the tool
// said before it dropped.
//
// pgBackRest writes its warnings to standard output, beside the JSON it was
// asked for, so a repository read with a configuration that earns one comes
// back as `P00 WARN: configuration file contains command-line only option
// 'force'` and then the document. Measured: the first version of this read the
// whole of that as JSON and failed the drill with "pgbackrest's own account of
// the repository could not be read: invalid character 'P'", which says nothing
// about the warning and nothing about the repository.
func jsonAfterWarnings(output string, opens byte) string {
	if index := strings.IndexByte(output, opens); index > 0 {
		return output[index:]
	}
	return output
}

// newestPgBackRestBackup is the label and the size of the copy a restore with
// no target would take, which is the newest one pgBackRest lists.
func newestPgBackRestBackup(output string) (string, int64, error) {
	var stanzas []struct {
		Name   string `json:"name"`
		Backup []struct {
			Label string `json:"label"`
			Info  struct {
				Size int64 `json:"size"`
			} `json:"info"`
		} `json:"backup"`
	}
	if err := json.Unmarshal([]byte(jsonAfterWarnings(output, '[')), &stanzas); err != nil {
		return "", 0, fmt.Errorf("pgbackrest's own account of the repository could not be read: %w", err)
	}
	for _, stanza := range stanzas {
		if len(stanza.Backup) == 0 {
			continue
		}
		newest := stanza.Backup[len(stanza.Backup)-1]
		return newest.Label, newest.Info.Size, nil
	}
	return "", 0, errors.New("the repository holds no copy to restore, so this drill has nothing to prove")
}

func (h *hostOps) restoreRestic(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	if h.drills.restic == "" {
		return errors.New("restic is not installed on this host, so there is nothing to restore with")
	}
	args := resticArguments(drill)
	listing, err := h.sandboxed(ctx, drill, drillUnitTool, "snapshots", h.drills.restic,
		append(slices.Clone(args), "snapshots", "--json", "--latest", "1")...)
	if err != nil {
		return fmt.Errorf("restic would not say what the repository holds: %v", err)
	}
	snapshot, err := newestResticSnapshot(listing)
	if err != nil {
		return err
	}
	record.Copy = snapshot
	restore := append(slices.Clone(args), "restore", snapshot, "--target", drill.DataDir())
	for _, path := range drill.Paths {
		restore = append(restore, "--include", path)
	}
	if _, err := h.sandboxed(ctx, drill, drillUnitTool, "restore", h.drills.restic, restore...); err != nil {
		return fmt.Errorf("the restore of %s failed: %v", snapshot, err)
	}
	record.DataBytes = directoryBytes(drill.DataDir())
	if record.DataBytes > drill.MaxBytes {
		return fmt.Errorf("the restore wrote %s and this drill allows up to %s", bytesText(record.DataBytes), bytesText(drill.MaxBytes))
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckRestore, Target: snapshot, Passed: true,
		Detail: "restic restored " + snapshot + " and said it succeeded; that the files are there, not that an application reads them",
	})
	// A snapshot carries the modes and the links of what was backed up, so a
	// file restore can put a link in the target as readily as a database
	// restore can. The same read-back answers both.
	return h.proveDrillPathsInside(drill, record)
}

func newestResticSnapshot(output string) (string, error) {
	var snapshots []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(jsonAfterWarnings(output, '[')), &snapshots); err != nil {
		return "", fmt.Errorf("restic's own account of the repository could not be read: %w", err)
	}
	if len(snapshots) == 0 {
		return "", errors.New("the repository holds no snapshot to restore, so this drill has nothing to prove")
	}
	return snapshots[0].ID, nil
}

// directoryBytes is how much a restore actually wrote, read from the
// filesystem rather than from what the tool said it would write.
func directoryBytes(dir string) int64 {
	var total int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

// cleanUpDrill stops whatever the drill started, proves it is gone, empties
// the drill directory and reads the directory back. It is written so that
// running it twice, or on a drill that never started, is a success.
//
// The order is the whole point. Emptying the directory first looks like it
// worked -- the entries go, and the directory reads back empty -- while the
// restored cluster carries on running on the inodes it still holds open, with
// a copy of a bank's data in its buffers and on a disk nothing can see any
// more. So the cluster is stopped and proven stopped first, and the directory
// is emptied after.
func (h *hostOps) cleanUpDrill(ctx context.Context, drill DeclaredDrill, record *DrillRecord) {
	started := h.now()
	stopped, proof := h.stopDrillUnits(ctx, drill)
	removed, emptied := h.emptyDrillDirectory(drill)
	// And nothing is running out of the drill directory afterwards, read from
	// the host rather than from what was stopped: a process that outlived its
	// unit is the case this is here for.
	var running []string
	for _, data := range runningDataDirectories() {
		if data == drill.DataDir() || within(data, drill.Directory) {
			running = appendUnique(running, data)
		}
	}
	record.Measure(DrillStageCleanup, h.now().Sub(started).Seconds())
	switch {
	case len(running) > 0:
		record.Cleanup = DrillCleanupFailed
		record.CleanupProof = fmt.Sprintf("a database is still running out of %v; %s", running, proof)
	case !stopped:
		record.Cleanup = DrillCleanupFailed
		record.CleanupProof = proof
	case !removed:
		record.Cleanup = DrillCleanupFailed
		record.CleanupProof = emptied
	default:
		record.Cleanup = DrillCleanupRemoved
		record.CleanupProof = proof + "; " + emptied
	}
}

// drillUnits is every transient unit a drill runs anything in. All of them are
// services: the cluster because it outlives the request that started it and
// something that is not this process has to be able to stop it, and every
// stage of the restore because only a service carries the file system the
// restore is held inside.
func (h *hostOps) drillUnits(drill DeclaredDrill) []string {
	units := []string{h.drillClusterUnit(drill) + ".service"}
	for _, stage := range drillStages {
		units = append(units, h.drillUnitName(drill, stage))
	}
	return units
}

// drillStages are the named units a drill may have run a program in.
var drillStages = []string{"restore", "info", "snapshots", "check", "list", "probe"}

// stopDrillUnits stops them and reads each one back. A unit that is not there
// is the state this wants, so "could not be found" is a success and not a
// failure.
func (h *hostOps) stopDrillUnits(ctx context.Context, drill DeclaredDrill) (bool, string) {
	if h.systemctl == "" {
		return false, "this host has no systemctl, so nothing here could stop what the drill started"
	}
	var left []string
	for _, unit := range h.drillUnits(drill) {
		_, _ = h.run(ctx, h.systemctl, "stop", "--", unit)
		if state := h.drillUnitState(ctx, unit); state != "" {
			left = append(left, unit+" is "+state)
		}
	}
	if len(left) > 0 {
		return false, "what the drill started is still running: " + strings.Join(left, ", ")
	}
	return true, "every unit the drill started reads back as gone"
}

// drillUnitState is a unit's state, or empty when it is not running at all.
func (h *hostOps) drillUnitState(ctx context.Context, unit string) string {
	deadline := h.now().Add(2 * time.Minute)
	for {
		out, err := h.run(ctx, h.systemctl, "show", "--no-pager", "--property=ActiveState", "--", unit)
		if err != nil {
			// A transient unit that was collected is not shown at all, which
			// is the answer this wants.
			return ""
		}
		_, state, _ := strings.Cut(strings.TrimSpace(out), "=")
		switch state {
		case "", "inactive", "failed", "dead":
			return ""
		}
		if !h.now().Before(deadline) {
			return state
		}
		select {
		case <-ctx.Done():
			return state
		case <-time.After(drillPoll):
		}
	}
}

// emptyDrillDirectory removes everything the drill put in its directory and
// reads the directory back. The directory itself is left, because an operator
// created it and it is not this helper's to delete.
func (h *hostOps) emptyDrillDirectory(drill DeclaredDrill) (bool, string) {
	entries, err := os.ReadDir(drill.Directory)
	if err != nil {
		if os.IsNotExist(err) {
			return true, drill.Directory + " is not there"
		}
		return false, fmt.Sprintf("%s could not be read: %v", drill.Directory, err)
	}
	var failures []string
	for _, entry := range entries {
		path := filepath.Join(drill.Directory, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", path, err))
		}
	}
	// The directory goes back to root alone, so a host between drills holds a
	// drill directory nothing but root can enter.
	_ = os.Chown(drill.Directory, 0, 0)
	_ = os.Chmod(drill.Directory, 0o700)
	// Read back rather than trust the removals. A file a process still holds
	// open is removed from the directory and is still on the disk, and a
	// directory that reads back empty is what says the drill's data is gone
	// from where anybody can find it.
	empty, holding, err := directoryEmpty(drill.Directory)
	switch {
	case err != nil:
		return false, fmt.Sprintf("%s could not be read back: %v", drill.Directory, err)
	case !empty:
		return false, fmt.Sprintf("%s still holds %v%s", drill.Directory, holding, joinFailures(failures))
	}
	return true, fmt.Sprintf("%s was read back and holds nothing", drill.Directory)
}

func joinFailures(failures []string) string {
	if len(failures) == 0 {
		return ""
	}
	return " (" + strings.Join(failures, "; ") + ")"
}

// SweepDrills is what the actuator does at every start about a drill a killed
// process left behind. The claim file names a drill and this process is not
// running one, so whatever was restored is still on the host with nothing
// watching it: it is removed and the record says so.
//
// This is the clean-up a host restart needs. A drill's directory survives a
// reboot, and the restored cluster does not, so after a restart there is a
// directory full of customer data and no process that knows about it.
func (a *Actuator) SweepDrills(ctx context.Context) {
	ops, ok := a.host.(*hostOps)
	if !ok {
		return
	}
	name := ops.drills.store.current()
	if name == "" {
		return
	}
	declared := a.loader.Load(a.declarationPath)
	drill, err := declared.Drill(name)
	if err != nil {
		// The declaration no longer names the drill this host says it is
		// running. Nothing here knows which directory to empty, so the record
		// is marked and the line names what a person has to settle.
		record, found, _ := ops.drills.store.read(name)
		if !found {
			record = DrillRecord{Name: name, StartedAt: a.now(), Stage: DrillStageCleanup}
		}
		record.Status = DrillFailed
		record.Outcome = "left-behind"
		record.Cleanup = DrillCleanupFailed
		record.Reason = "this host was left running the drill " + name + " and " + DeclarationPath +
			" no longer names it, so nothing here says which directory holds what it restored"
		_ = ops.drills.store.save(record)
		slog.Error("a drill was left behind and the declaration no longer names it",
			"drill", name, "declaration", DeclarationPath)
		return
	}
	slog.Warn("a drill was left behind by a process that stopped; removing what it restored",
		"drill", name, "directory", drill.Directory)
	facts, err := ops.DrillRelease(ctx, drill)
	if err != nil {
		slog.Error("what a left-behind drill restored is still on this host",
			"drill", name, "directory", drill.Directory, "error", err)
		return
	}
	slog.Info("a left-behind drill was cleaned up", "drill", name, "cleanup", facts["cleanupProof"])
}
