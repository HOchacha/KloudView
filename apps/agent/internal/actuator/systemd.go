package actuator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What the actuator does to a unit, and how it proves it.
//
// Every one of these runs one program at a fixed absolute path with a fixed
// argument list and an environment of four variables. There is no shell, no
// command string and no path taken from a request: the only value that varies
// is a unit name the declaration already named and already held to a shape.
//
// A fence is the one that needs explaining. Stopping a service is easy and
// proves nothing: systemd will restart it, a dependency will pull it back, a
// timer will fire, a reboot will start it. Holding it down means masking it
// first, so every one of those start paths fails, and then stopping it. And
// then proving it, because a fence that is believed rather than checked is the
// kind of thing a split brain is made of.

// Program paths. Looked up from a fixed list of the places these live on the
// supported distributions, never from PATH and never from a request: a helper
// that ran the first thing on an inherited PATH would be running whatever the
// caller's environment chose.
var (
	systemctlCandidates = []string{"/usr/bin/systemctl", "/bin/systemctl", "/usr/sbin/systemctl", "/sbin/systemctl"}
	ipCandidates        = []string{"/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip", "/bin/ip"}
)

// commandEnv is the whole environment a program the actuator runs is given.
// Nothing from the caller, and nothing from this process either. LC_ALL=C is
// what keeps systemctl's output in the words this code parses.
var commandEnv = []string{"LC_ALL=C", "LANG=C", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0"}

// unitProperties is what a unit is read with. One call, so every fact in an
// answer describes one moment rather than several.
var unitProperties = []string{
	"Id", "LoadState", "ActiveState", "SubState", "UnitFileState", "FragmentPath",
	"MainPID", "ControlPID", "ControlGroup", "NRestarts", "Result",
	"ActiveEnterTimestamp", "InactiveEnterTimestamp", "InvocationID", "TriggeredBy",
}

// settleTimeout bounds how long a fence waits for the last process to go.
// systemd's own default stop timeout is 90 seconds, so a fence that gave up
// sooner would call a service unfenced that was still shutting down.
const settleTimeout = 100 * time.Second

// etcUnitDir is where an ordinary mask puts its symlink. A unit whose own file
// is already at that exact path cannot be masked the ordinary way.
const etcUnitDir = "/etc/systemd/system/"

// controlUnitDir is the first entry in systemd's unit load path, above
// /etc/systemd/system, and the second place a mask can be put. It is where
// `systemctl set-property` keeps what it writes; nothing else on a host puts a
// unit file there, which is what makes a symlink to /dev/null in it a hold
// this helper can recognise as its own later.
//
// Verified in systemd's own documentation and source for 239, 249, 252 and
// 255: systemd.unit(5) "Table 1: Load path when running in system mode" lists
// it first in all four, src/basic/path-lookup.c (src/shared in 239) puts
// persistent_control ahead of "/etc/systemd/system" in all four, and the
// masking decision in unit_load_fragment is an fstat of the opened fragment
// against /dev/null with no directory special-cased, in all four.
const controlUnitDir = "/etc/systemd/system.control"

// devNull is what a mask of either kind points at.
const devNull = "/dev/null"

// hostOps is the real machine. Its fields are the seams a test replaces: the
// programs it runs, where it reads cgroups and sockets, and its clock.
type hostOps struct {
	systemctl   string
	ip          string
	run         func(ctx context.Context, path string, args ...string) (string, error)
	cgroupRoots []string
	procNet     string
	// controlDir is systemd's highest-precedence unit directory, where a hold
	// goes for a unit an ordinary mask cannot reach. A field so a test writes
	// into a scratch directory and the real symlink code is what runs.
	controlDir string
	fences     *fenceStore
	now        func() time.Time
	// settle is how long a fence waits for the last process to go, and
	// promoteFor how long a promote waits for the cluster to open. Fields
	// rather than constants so a test can drive the giving-up branch of each
	// without waiting out a real minute.
	settle     time.Duration
	promoteFor time.Duration
	connect    func(ctx context.Context, cluster DeclaredCluster) (pgSession, error)
	arp        arpProber
	// drills is the half of this that runs restore drills: its own record
	// store, its own programs and the one drill a host may be running.
	drills *drillRunner
}

func newHostOps(fences *fenceStore, now func() time.Time) *hostOps {
	return &hostOps{
		systemctl:   firstExisting(systemctlCandidates),
		ip:          firstExisting(ipCandidates),
		run:         runCommand,
		cgroupRoots: []string{"/sys/fs/cgroup", "/sys/fs/cgroup/systemd"},
		procNet:     "/proc/net",
		controlDir:  controlUnitDir,
		fences:      fences,
		now:         now,
		settle:      settleTimeout,
		promoteFor:  promoteWait,
		connect:     dialCluster,
		arp:         linkARP{},
		drills: &drillRunner{
			store:      &drillStore{dir: drillDirFor(fences)},
			pgBackRest: firstExisting(pgBackRestCandidates),
			restic:     firstExisting(resticCandidates),
			systemdRun: firstExisting(systemdRunCandidates),
			env:        firstExisting(envCandidates),
			unitPrefix: DrillUnitPrefix,
			startWait:  drillStartWait,
			// A restore of a real database replays as much write-ahead log as
			// the backup carries, which is the backup's business. The whole
			// drill is bounded by its own declared maxSeconds and this is the
			// slice the recovery gets of it.
			recoverWait: 30 * time.Minute,
			pressure:    func() (map[string]float64, error) { return readPressure("/proc/pressure") },
			connect:     dialDrillCluster,
		},
	}
}

// Program paths for the two tools a drill restores with, and for systemd-run.
// A fixed list of the places these live on the supported distributions, never
// PATH: a privileged helper that ran the first pgbackrest on an inherited PATH
// would be running whatever the caller's environment chose.
var (
	pgBackRestCandidates = []string{"/usr/bin/pgbackrest", "/usr/local/bin/pgbackrest", "/bin/pgbackrest"}
	resticCandidates     = []string{"/usr/bin/restic", "/usr/local/bin/restic", "/bin/restic"}
	systemdRunCandidates = []string{"/usr/bin/systemd-run", "/bin/systemd-run"}
)

// DrillUnitPrefix is what the transient units a drill runs in are called. A
// prefix nothing else on a host uses, so a unit of this name is this helper's
// and an operator reading systemctl knows what it is.
const DrillUnitPrefix = "kloudview-drill-"

// drillDirFor is the drill record directory beside a fence store's, which is
// how newHostOps gets one without being handed the state directory twice.
func drillDirFor(fences *fenceStore) string {
	return filepath.Join(filepath.Dir(fences.dir), drillName)
}

func firstExisting(candidates []string) string {
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// runCommand runs one program with a fixed argv and the fixed environment. Its
// output is bounded: a program that printed without end would otherwise be a
// privileged process filling its own memory.
func runCommand(ctx context.Context, path string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, path, args...)
	command.Env = commandEnv
	command.Stdin = nil
	output, err := command.Output()
	text := string(output)
	if len(text) > 64<<10 {
		text = text[:64<<10] + "...(cut)"
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			stderr := strings.TrimSpace(string(exit.Stderr))
			if len(stderr) > 4<<10 {
				stderr = stderr[:4<<10] + "...(cut)"
			}
			return text, fmt.Errorf("%s %s exited %d: %s", filepath.Base(path), strings.Join(args, " "), exit.ExitCode(), stderr)
		}
		return text, fmt.Errorf("%s %s: %w", filepath.Base(path), strings.Join(args, " "), err)
	}
	return text, nil
}

// systemctlReady refuses before anything else when this host has no systemctl
// to run. A refusal here names what is missing; an exec error further in would
// read as the unit's fault.
func (h *hostOps) systemctlReady() error {
	if h.systemctl == "" {
		return refuse("this host has no systemctl in %v, so no service action can be carried out", systemctlCandidates)
	}
	return nil
}

// unitFacts reads one unit's properties in a single call.
func (h *hostOps) unitFacts(ctx context.Context, unit string) (map[string]string, error) {
	output, err := h.run(ctx, h.systemctl, "show", "--no-pager", "--property="+strings.Join(unitProperties, ","), "--", unit)
	if err != nil {
		return nil, err
	}
	properties := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		name, value, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok {
			continue
		}
		properties[name] = value
	}
	return properties, nil
}

// unitReport is the facts an answer carries about a unit. The names are the
// ones systemd uses, lower-cased, so an operator reading the journal and an
// operator reading systemctl see the same words.
func unitReport(properties map[string]string) map[string]string {
	facts := map[string]string{
		"unit":                 properties["Id"],
		"loadState":            properties["LoadState"],
		"activeState":          properties["ActiveState"],
		"subState":             properties["SubState"],
		"unitFileState":        properties["UnitFileState"],
		"mainPid":              properties["MainPID"],
		"result":               properties["Result"],
		"restarts":             properties["NRestarts"],
		"activeEnterTimestamp": properties["ActiveEnterTimestamp"],
		"invocationId":         properties["InvocationID"],
	}
	if triggered := strings.TrimSpace(properties["TriggeredBy"]); triggered != "" {
		facts["triggeredBy"] = triggered
	}
	for key, value := range facts {
		if value == "" {
			delete(facts, key)
		}
	}
	return facts
}

// ServiceRestart restarts a declared unit and reports what the unit says about
// itself afterwards. A restart that exits zero on a unit that is not running
// is a failure: the exit code says the job was accepted, the facts say whether
// the service came back.
func (h *hostOps) ServiceRestart(ctx context.Context, service DeclaredService) (map[string]string, error) {
	return h.startOrRestart(ctx, service, "restart", "restarted")
}

// ServiceStart starts a declared unit. A unit that is already running is
// started again by systemd as a no-op, so this converges rather than failing
// on the second try.
func (h *hostOps) ServiceStart(ctx context.Context, service DeclaredService) (map[string]string, error) {
	return h.startOrRestart(ctx, service, "start", "started")
}

func (h *hostOps) startOrRestart(ctx context.Context, service DeclaredService, verb, outcome string) (map[string]string, error) {
	if err := h.systemctlReady(); err != nil {
		return nil, err
	}
	// A masked unit cannot be started, and systemd's refusal reads as a unit
	// problem rather than as what it is. A unit this actuator is holding down
	// is named as such, because starting it is a decision somebody has to make
	// rather than a job that failed.
	if record, held := h.fences.get(service.Unit); held {
		return nil, refuse("%s is being held stopped by this actuator since %s; unfence it before starting it", service.Unit, record.At)
	}
	_, runErr := h.run(ctx, h.systemctl, verb, "--", service.Unit)
	properties, factsErr := h.unitFacts(ctx, service.Unit)
	if factsErr != nil {
		if runErr != nil {
			return nil, fmt.Errorf("%s did not %s and the unit could not be read afterwards: %v", service.Unit, verb, runErr)
		}
		return nil, fmt.Errorf("%s was %s and the unit could not be read afterwards, so nothing proves it came back: %v", service.Unit, outcome, factsErr)
	}
	facts := unitReport(properties)
	if runErr != nil {
		facts["outcome"] = "not-" + outcome
		return facts, fmt.Errorf("%s did not %s: %v", service.Unit, verb, runErr)
	}
	// A oneshot unit ends inactive on purpose, and its Result is how systemd
	// says it did what it was asked.
	active := properties["ActiveState"] == "active" || properties["ActiveState"] == "activating"
	if !active && properties["Result"] != "success" {
		facts["outcome"] = "not-" + outcome
		return facts, fmt.Errorf("%s was %s and is %s (%s), not running", service.Unit, outcome, properties["ActiveState"], properties["SubState"])
	}
	facts["outcome"] = outcome
	return facts, nil
}

// ServiceFence stops a declared unit and holds it down, then proves it. It
// reports fenced only when every proof holds: the unit is inactive, the mask
// that holds it is the file systemd actually loads, no process is left in its
// control group, and none of its declared ports has a listener. Otherwise it
// reports what is still alive and fails, with the hold still in place -- a
// half-fenced service is one somebody has to look at, not one to quietly let
// go.
func (h *hostOps) ServiceFence(ctx context.Context, service DeclaredService) (map[string]string, error) {
	if err := h.systemctlReady(); err != nil {
		return nil, err
	}
	before, err := h.unitFacts(ctx, service.Unit)
	if err != nil {
		return nil, fmt.Errorf("%s could not be read, so there is nothing to put back afterwards: %v", service.Unit, err)
	}
	if before["LoadState"] == "not-found" {
		return nil, refuse("%s is not a unit on this host", service.Unit)
	}
	// systemd answers about a unit under its own name whichever of its names
	// was asked about. A hold put on an alias holds the alias: systemd keeps
	// loading the unit as its real name and a start by that name still runs
	// the service. Measured on a live host, systemd 255.
	if id := strings.TrimSpace(before["Id"]); id != "" && id != service.Unit {
		return nil, refuse("%s cannot be held down and was left alone: systemd calls this unit %s and %s is one of its other names, "+
			"and a hold put on %s would leave %s startable. Declare %s instead and fence that",
			service.Unit, id, service.Unit, service.Unit, id, id)
	}
	record, alreadyHeld := h.fences.get(service.Unit)
	if alreadyHeld && record.hasHold(HoldUnknown) {
		return h.fenceOnAnUnreadableRecord(ctx, service, before)
	}
	at := fenceNow(h.now)
	if alreadyHeld {
		// The record a fence finds is the record it keeps. What an unfence
		// puts back is the state from before the FIRST fence, and this fence
		// is looking at a unit its own predecessor masked.
		record.Fences++
		record.LastAt = at
	} else {
		record = FenceRecord{
			Unit: service.Unit, At: at, LastAt: at, Fences: 1,
			WasUnitFileState: before["UnitFileState"],
			WasMasked:        strings.HasPrefix(before["UnitFileState"], "masked"),
			WasFragmentPath:  before["FragmentPath"],
		}
	}
	// Hold before stop, in that order: between a stop and a hold there is a
	// window in which a dependency, a timer or systemd's own Restart= brings
	// the service straight back.
	if err := h.holdDown(ctx, service.Unit, &record, before); err != nil {
		var refusal Refusal
		if errors.As(err, &refusal) {
			return nil, err // nothing was written and nothing was touched
		}
		return map[string]string{"outcome": "not-fenced", "hold": record.HoldSummary()}, err
	}
	if _, err := h.run(ctx, h.systemctl, "stop", "--", service.Unit); err != nil {
		// Reported, not returned: the proofs below are what decide, and a stop
		// that complained about a unit that is already down is not a failure.
		slog := fmt.Sprintf("the stop reported: %v", err)
		facts, proofErr := h.proveFenced(ctx, service, record, alreadyHeld)
		facts["stopReported"] = clip(slog)
		return facts, proofErr
	}
	return h.proveFenced(ctx, service, record, alreadyHeld)
}

// heldByAMask is systemd's own answer to "would I load a mask for this unit".
// LoadState and not UnitFileState: a mask systemd accepted but is shadowed by
// a file higher in the load path reads as masked in the second and as loaded
// in the first, and the first is the one that decides whether the service can
// still be started.
func heldByAMask(properties map[string]string) bool {
	return properties["LoadState"] == "masked"
}

// holdPlan is the ways this unit can be held down, in the order to try them,
// or the refusal that says there are none. Asked before anything is written
// and anything is touched, because a service stopped with nothing holding it
// is worse than a refusal: a timer, a dependency or Restart= brings it back
// seconds later while the procedure carries on believing it is down.
func (h *hostOps) holdPlan(unit string, before map[string]string) ([]string, error) {
	// An ordinary mask is a symlink at /etc/systemd/system/<unit>, and systemd
	// will not put one over a file already at that exact path, nor over a
	// symlink an operator put there. The unit's own file being somewhere else
	// under /etc is not in the way: a template's file is at
	// /etc/systemd/system/<template>@.service and an instance masks normally.
	// Both measured on a live host, systemd 255.
	inTheWay := before["FragmentPath"] == etcUnitDir+unit || strings.HasPrefix(before["UnitFileState"], "masked")
	control, controlErr := h.controlHoldAvailable(unit)
	switch {
	case !inTheWay && control:
		return []string{HoldMask, HoldControlMask}, nil
	case !inTheWay:
		return []string{HoldMask}, nil
	case control:
		return []string{HoldControlMask}, nil
	}
	return nil, refuse("%s cannot be held down and was left alone: %s", unit, holdObstacle(before["FragmentPath"], controlErr))
}

// holdObstacle is why neither hold can reach a unit, as one sentence without
// the unit's name in it: the fence puts the name in front of it and the
// installer check puts it in a column. It names the paths, so it stays on the
// host: UnitHold carries the redacted form that travels.
func holdObstacle(fragment string, controlErr error) string {
	return fmt.Sprintf("its own unit file is %s, which is the path an ordinary mask would use, "+
		"and the one directory systemd reads above that one is not usable here: %v. %s",
		orNone(fragment), controlErr, installerRemedy)
}

// installerRemedy is what clears that obstacle, said the same way wherever it
// is read. It names no path, so it travels with the declaration answer.
const installerRemedy = "Run the agent installer again with --actuator, which creates that directory, then fence this unit"

// UnitHold is what systemd says about holding one unit down. It is read once
// and rendered twice: `actuator check` prints it with the paths an operator on
// the host needs, and the declaration answer carries the kind of hold, whether
// the unit can be held at all, and nothing else.
//
// It is read and nothing is written. Nothing on the host moves, which is why a
// declaration read may take it without a lock, a key or a journal line.
type UnitHold struct {
	// Asked is false when systemd could not be reached or would not answer
	// about this unit. Everything else is then empty and nothing is claimed:
	// a reading that could not be taken is not a reading that found a problem.
	Asked bool
	// Plan is the holds a fence would try, in order. Empty where none reaches
	// the unit, which is what Obstacle is then about.
	Plan []string
	// AlreadyMasked is a mask already in force, this helper's or a person's. A
	// fence leaves it exactly as it is, so Plan names the mask it would have
	// put on and the check says none is needed.
	AlreadyMasked bool
	// Obstacle is why no hold reaches this unit, empty where one does, and
	// Remedy is what would clear it. Both are written without a path and
	// without anything read out of the declaration, because both travel to the
	// server with the declaration answer.
	Obstacle string
	Remedy   string
	// Fragment is the unit's own unit file, Id the name systemd answers about
	// it under, and ControlError why the highest-precedence directory is not
	// usable. All three are read off the host for the check to print, and the
	// declaration answer carries none of them.
	Fragment     string
	Id           string
	ControlError error
}

// Declared is the four values that leave the host: which hold a fence of this
// unit would get, whether it cannot be held at all, why, and what would fix it.
// Each is a fixed phrase or a unit name systemd reports, so what the server is
// told says nothing about the declaration or the layout of the host.
func (u UnitHold) Declared() (hold string, cannotHold bool, reason, remedy string) {
	switch {
	case !u.Asked, len(u.Plan) == 0 && u.Obstacle == "":
		return "", false, "", ""
	case u.Obstacle != "":
		return "", true, u.Obstacle, u.Remedy
	default:
		// A unit a mask already holds reports that mask: a fence of it leaves
		// the mask as it is, and `systemctl unmask` is what releases it, which
		// is the only thing a reader of this does with the answer.
		return u.Plan[0], false, "", ""
	}
}

// UnitHold asks systemd how this unit would be held down. It is the one read in
// the Host interface: nothing it does changes the host.
func (h *hostOps) UnitHold(ctx context.Context, unit string) UnitHold {
	if h.systemctlReady() != nil {
		return UnitHold{}
	}
	properties, err := h.unitFacts(ctx, unit)
	if err != nil {
		return UnitHold{}
	}
	hold := UnitHold{Asked: true, Fragment: properties["FragmentPath"], Id: strings.TrimSpace(properties["Id"])}
	switch {
	case properties["LoadState"] == "not-found":
		hold.Obstacle = "systemd does not know this unit"
		hold.Remedy = "install the unit on this host, or take it out of the declaration"
		return hold
	case hold.Id != "" && hold.Id != unit:
		// The name systemd answers about is in the obstacle because it is the
		// name the operator has to declare instead. It is systemd's, not the
		// declaration's, so saying it gives away nothing about the file.
		hold.Obstacle = fmt.Sprintf("systemd calls this unit %s, and a hold put on %s would leave %s startable",
			hold.Id, unit, hold.Id)
		hold.Remedy = "declare " + hold.Id + " instead"
		return hold
	case heldByAMask(properties):
		hold.AlreadyMasked = true
		hold.Plan = []string{HoldMask}
		return hold
	}
	plan, planErr := h.holdPlan(unit, properties)
	if planErr != nil {
		_, controlErr := h.controlHoldAvailable(unit)
		hold.ControlError = controlErr
		hold.Obstacle = "its own unit file is where an ordinary mask would go, and the one directory systemd " +
			"reads above that one is not usable on this host"
		hold.Remedy = installerRemedy
		return hold
	}
	hold.Plan = plan
	return hold
}

// controlHoldAvailable says whether a hold can be put in systemd's own
// highest-precedence unit directory for this unit, and why not when it cannot.
// Asked before a record is written, so a unit that cannot be held this way is
// refused with the host exactly as it was found.
//
// The installer creates the directory and the actuator's unit grants write to
// it and to nothing else under /etc.
func (h *hostOps) controlHoldAvailable(unit string) (bool, error) {
	info, err := os.Stat(h.controlDir)
	switch {
	case err != nil:
		return false, fmt.Errorf("%s could not be read: %w", h.controlDir, err)
	case !info.IsDir():
		return false, fmt.Errorf("%s is not a directory", h.controlDir)
	}
	// Nothing on a host puts a unit file at that path: the directory holds the
	// <unit>.d/ directories systemctl set-property writes. So anything there
	// that is not this helper's own hold was put there deliberately, and
	// replacing it is not this helper's to do.
	path := filepath.Join(h.controlDir, unit)
	ours, err := isDevNullLink(path)
	if err != nil {
		return false, err
	}
	if _, taken := os.Lstat(path); taken == nil && !ours {
		return false, fmt.Errorf("%s already exists and is not the symbolic link to %s this helper writes, so something else put it there; read it, and remove it if it is not wanted", path, devNull)
	}
	return true, nil
}

// holdPath is the file one kind of hold is.
func (h *hostOps) holdPath(hold, unit string) string {
	switch hold {
	case HoldMask:
		return etcUnitDir + unit
	case HoldControlMask:
		return filepath.Join(h.controlDir, unit)
	}
	return ""
}

// holdDown puts a hold on the unit unless a mask already holds it, records
// every hold before it puts it on, and keeps going down the plan until systemd
// itself reports the unit as masked. A hold systemd accepted and is not acting
// on holds nothing, and the whole point of a fence is that a dependency, a
// timer or a reboot cannot start the service.
func (h *hostOps) holdDown(ctx context.Context, unit string, record *FenceRecord, before map[string]string) error {
	if heldByAMask(before) {
		// A mask is already in force, this actuator's own or a person's. There
		// is nothing to put on, and the record still goes down so this fence's
		// time and count are on disk before the stop.
		return h.writeRecord(*record)
	}
	plan, err := h.holdPlan(unit, before)
	if err != nil {
		return err
	}
	var tried []string
	for _, hold := range plan {
		record.addHold(hold)
		// Written, and synced, before the hold goes on. A kill between the two
		// leaves a record of a hold that is not there, which an unfence and
		// the next fence both handle; the other order leaves a held unit
		// nobody recorded.
		if err := h.writeRecord(*record); err != nil {
			return err
		}
		if err := h.applyHold(ctx, hold, unit); err != nil {
			tried = append(tried, fmt.Sprintf("the %s was refused: %v", hold, err))
			continue
		}
		after, err := h.unitFacts(ctx, unit)
		if err != nil {
			return fmt.Errorf("%s could not be read after the %s, so nothing proves the hold is in force: %v", unit, hold, err)
		}
		if heldByAMask(after) {
			return nil
		}
		tried = append(tried, fmt.Sprintf("the %s was accepted and systemd still reports %s as %q, so it holds nothing",
			hold, unit, orNone(after["LoadState"])))
	}
	return fmt.Errorf("%s was not held down, so it was not fenced and it was not stopped: %s", unit, strings.Join(tried, "; "))
}

func (h *hostOps) writeRecord(record FenceRecord) error {
	if err := h.fences.put(record); err != nil {
		return fmt.Errorf("what this fence would change could not be written down, so it was not carried out: %v", err)
	}
	return nil
}

// applyHold puts one hold on.
func (h *hostOps) applyHold(ctx context.Context, hold, unit string) error {
	switch hold {
	case HoldMask:
		_, err := h.run(ctx, h.systemctl, "mask", "--", unit)
		return err
	case HoldControlMask:
		return h.controlMask(ctx, unit)
	}
	return fmt.Errorf("%q is not a hold this build puts on", clip(hold))
}

// releaseHold takes one hold off. Each is written so that running it twice,
// or running it on a hold somebody already removed, is a success: an unfence
// has to work whatever happened in between.
func (h *hostOps) releaseHold(ctx context.Context, hold, unit string) error {
	switch hold {
	case HoldMask:
		_, err := h.run(ctx, h.systemctl, "unmask", "--", unit)
		return err
	case HoldControlMask:
		return h.controlUnmask(ctx, unit)
	}
	return fmt.Errorf("%q is not a hold this build takes off", clip(hold))
}

// controlMask writes the symlink and then asks systemd to read it. The write
// is through a temporary name and a rename with the directory synced, so a
// power cut leaves either the hold or nothing, and never half a symlink.
func (h *hostOps) controlMask(ctx context.Context, unit string) error {
	path := filepath.Join(h.controlDir, unit)
	ours, err := isDevNullLink(path)
	if err != nil {
		return err
	}
	if !ours {
		// The second lock on the door holdPlan already checked: nothing that is
		// not this helper's own hold is ever replaced.
		if _, taken := os.Lstat(path); taken == nil {
			return fmt.Errorf("%s already exists and is not the symbolic link to %s this helper writes, so it was left alone", path, devNull)
		}
		if err := symlinkDurably(devNull, path); err != nil {
			return fmt.Errorf("%s could not be written: %w", path, err)
		}
	}
	// systemd reads its unit directories when it is told to, so the symlink is
	// not a hold until this returns. `systemctl mask` makes the same call for
	// the same reason.
	_, reloadErr := h.run(ctx, h.systemctl, "daemon-reload")
	return reloadErr
}

// controlUnmask removes the symlink, and only the symlink this helper writes.
// Anything else at that path is left alone and named: the directory is also
// where `systemctl set-property` keeps what an operator asked for.
func (h *hostOps) controlUnmask(ctx context.Context, unit string) error {
	path := filepath.Join(h.controlDir, unit)
	switch ours, err := isDevNullLink(path); {
	case err != nil:
		return err
	case !ours:
		if _, missing := os.Lstat(path); errors.Is(missing, fs.ErrNotExist) {
			return nil // somebody already took it off, which is the end state wanted
		}
		return fmt.Errorf("%s is not the symbolic link to %s that this helper writes, so it was left alone", path, devNull)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("%s could not be removed: %w", path, err)
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	_, err := h.run(ctx, h.systemctl, "daemon-reload")
	return err
}

// isDevNullLink says whether a path is a symbolic link to /dev/null, which is
// what both kinds of mask are. A path that is not there is not one; a path
// that is something else is reported as an error only when the caller cares.
func isDevNullLink(path string) (bool, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("%s could not be read: %w", path, err)
	case info.Mode()&fs.ModeSymlink == 0:
		return false, nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false, fmt.Errorf("%s could not be read: %w", path, err)
	}
	return target == devNull, nil
}

// symlinkDurably puts a symbolic link at path and makes the directory entry
// survive a power cut.
func symlinkDurably(target, path string) error {
	temp := path + ".tmp"
	_ = os.Remove(temp)
	if err := os.Symlink(target, temp); err != nil {
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

// fenceOnAnUnreadableRecord answers a fence of a unit whose record does not
// parse. Nothing is written over it: the record is the only account of what
// the unit's state was before anybody fenced it, and a fresh one would lose
// that for good. What can still be done is to read the unit and say honestly
// whether it is held.
func (h *hostOps) fenceOnAnUnreadableRecord(ctx context.Context, service DeclaredService, before map[string]string) (map[string]string, error) {
	path := h.fences.path(service.Unit)
	if !heldByAMask(before) {
		return nil, refuse("%s was left alone: %s is the record of a fence of this unit and it does not read back, so nothing says whether a mask on this unit is this actuator's or a person's. "+
			"Holding it now would overwrite that record. Read %s, which names every fence this host carried out, decide whose any mask is, remove %s, and fence it again",
			service.Unit, path, filepath.Join(filepath.Dir(filepath.Dir(path)), journalName), path)
	}
	record, _ := h.fences.get(service.Unit)
	facts, err := h.proveFenced(ctx, service, record, true)
	facts["recordUnreadable"] = path
	facts["note"] = fmt.Sprintf("this unit is held down and %s does not read back, so nothing here says whose mask it is. The hold was left exactly as it was found and no record was written. "+
		"An unfence of this unit will report the same thing rather than guess", path)
	return facts, err
}

// proveFenced is the four proofs, read after the stop. Each one is a fact in
// the answer whether it holds or not, so an operator is told what is true
// rather than only whether the word "fenced" came back.
func (h *hostOps) proveFenced(ctx context.Context, service DeclaredService, record FenceRecord, alreadyHeld bool) (map[string]string, error) {
	// The processes are given until the unit's own stop timeout to go. Nothing
	// else is waited for: the mask, the state and the ports are read once the
	// processes have.
	deadline := h.now().Add(h.settle)
	var properties map[string]string
	var processes []int
	for {
		var err error
		properties, err = h.unitFacts(ctx, service.Unit)
		if err != nil {
			return map[string]string{"outcome": "not-fenced"}, fmt.Errorf("%s could not be read after the stop, so nothing proves it is down: %v", service.Unit, err)
		}
		processes = h.unitProcesses(properties["ControlGroup"])
		inactive := properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed"
		if inactive && len(processes) == 0 {
			break
		}
		if !h.now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return map[string]string{"outcome": "not-fenced"}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}

	facts := unitReport(properties)
	facts["wasUnitFileState"] = record.WasUnitFileState
	facts["maskedByActuator"] = strconv.FormatBool(record.MaskedByUs)
	facts["hold"] = record.HoldSummary()
	facts["fences"] = strconv.Itoa(record.Fences)
	if alreadyHeld {
		facts["alreadyHeld"] = "true"
	}

	alive := []string{}

	inactive := properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed"
	facts["proofInactive"] = strconv.FormatBool(inactive)
	if !inactive {
		alive = append(alive, fmt.Sprintf("the unit is %s (%s)", properties["ActiveState"], properties["SubState"]))
	}

	// The hold has to be one systemd is acting on, not one that was merely
	// accepted. LoadState is systemd's own answer to that: it reads "masked"
	// only when the unit it would load is the mask, whichever directory the
	// mask is in. FragmentPath is not the test -- on systemd 255 it is the
	// symlink's own path and never /dev/null, which a live host settled.
	//
	// Nothing here tries to start the unit. A start attempt that a hold did
	// not stop is the harm this whole action exists to prevent, and systemd's
	// own state answers the question without taking that chance.
	masked := heldByAMask(properties)
	facts["proofHeld"] = strconv.FormatBool(masked)
	facts["fragmentPath"] = properties["FragmentPath"]
	if last := lastHold(record); last != "" {
		// Where this actuator's own hold is, which is what an unfence removes.
		// It is also what the operator looks at when systemd loaded something
		// else: both files are then named rather than one inferred.
		facts["holdPath"] = h.holdPath(last, service.Unit)
		if masked && properties["FragmentPath"] != facts["holdPath"] {
			facts["holdNote"] = fmt.Sprintf("the mask systemd loaded is %s and this actuator's own hold is %s; both are in place and the unfence takes off only the second",
				orNone(properties["FragmentPath"]), facts["holdPath"])
		}
	}
	if !masked {
		alive = append(alive, fmt.Sprintf("the hold is not in force: systemd reports this unit as %q with unit file state %q, so a dependency, a timer or a reboot can still start it",
			orNone(properties["LoadState"]), orNone(properties["UnitFileState"])))
	}

	facts["proofNoProcesses"] = strconv.FormatBool(len(processes) == 0)
	if len(processes) > 0 {
		facts["processes"] = joinInts(processes)
		alive = append(alive, fmt.Sprintf("%d process(es) are still in the unit's control group: %s", len(processes), joinInts(processes)))
	}

	open, portErr := h.listeningPorts(service.FencePorts())
	switch {
	case portErr != nil:
		facts["proofPortsClosed"] = "unknown"
		alive = append(alive, fmt.Sprintf("the declared ports could not be read, so nothing proves they are closed: %v", portErr))
	default:
		facts["proofPortsClosed"] = strconv.FormatBool(len(open) == 0)
		facts["portsChecked"] = joinInts(service.FencePorts())
		if len(open) > 0 {
			facts["portsOpen"] = joinInts(open)
			alive = append(alive, fmt.Sprintf("something is still listening on %s; a socket unit or another service holds the port", joinInts(open)))
		}
	}

	if triggered := facts["triggeredBy"]; triggered != "" {
		facts["triggeredBy"] = triggered
	}

	if len(alive) > 0 {
		facts["outcome"] = "not-fenced"
		return facts, fmt.Errorf("%s is not fenced: %s. The hold is still in place; unfence it to let it go", service.Unit, strings.Join(alive, "; "))
	}
	facts["outcome"] = "fenced"
	return facts, nil
}

// ServiceUnfence releases a hold this actuator put in place, and only that. A
// unit a person had already masked keeps its mask, because the record says the
// fence did not put it there.
//
// It does not start the service. A fence is asked for when a service must not
// write; letting it go and starting it are two decisions, and a procedure that
// wants both says service.unfence and then service.start.
func (h *hostOps) ServiceUnfence(ctx context.Context, service DeclaredService) (map[string]string, error) {
	if err := h.systemctlReady(); err != nil {
		return nil, err
	}
	record, held := h.fences.get(service.Unit)
	if !held || record.hasHold(HoldUnknown) {
		return h.unfenceWithoutAUsableRecord(ctx, service, held)
	}
	// Every hold this actuator put on, taken off in turn. A fence that had to
	// escalate put two on; taking off only the last would leave the first.
	for _, hold := range record.Holds {
		if err := h.releaseHold(ctx, hold, service.Unit); err != nil {
			return nil, fmt.Errorf("the %s on %s could not be taken off, so it is still held down: %v", hold, service.Unit, err)
		}
	}
	properties, err := h.unitFacts(ctx, service.Unit)
	if err != nil {
		return nil, fmt.Errorf("%s could not be read after the release, so nothing proves the hold is gone: %v", service.Unit, err)
	}
	facts := unitReport(properties)
	facts["wasUnitFileState"] = record.WasUnitFileState
	facts["maskedByActuator"] = strconv.FormatBool(record.MaskedByUs)
	facts["hold"] = record.HoldSummary()
	// A unit that was masked before the fence staying masked is right. One
	// this actuator masked and that is still masked is a hold that did not
	// come off, and the answer must not call that released.
	if heldByAMask(properties) && !record.WasMasked {
		facts["outcome"] = "still-held"
		return facts, fmt.Errorf("%s is still masked after the %s was taken off, so the hold is not gone; systemd loads %s for it",
			service.Unit, record.HoldSummary(), orNone(properties["FragmentPath"]))
	}
	if len(record.Holds) == 0 {
		facts["note"] = fmt.Sprintf("this unit was already %s before the fence, so its state is left exactly as the person who set it left it", orNone(record.WasUnitFileState))
	}
	if err := h.fences.clear(service.Unit); err != nil {
		facts["outcome"] = "released"
		return facts, fmt.Errorf("%s was released but the record of the fence could not be removed, so a later unfence will try again: %v", service.Unit, err)
	}
	facts["outcome"] = "released"
	return h.unfenceState(facts, properties), nil
}

// unfenceState says what the service is doing now, read rather than assumed. A
// fence that never managed to stop it leaves it running, and "the service is
// still stopped" is the one sentence an operator must not be handed then.
func (h *hostOps) unfenceState(facts, properties map[string]string) map[string]string {
	if properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed" {
		facts["note2"] = "the hold is gone and the service is still stopped; start it with service.start"
	} else {
		facts["note2"] = fmt.Sprintf("the hold is gone and the service is %s; nothing here stopped it", properties["ActiveState"])
	}
	return facts
}

// lastHold is the hold this actuator put on most recently, which is the file
// an unfence removes and the one an operator is pointed at.
func lastHold(record FenceRecord) string {
	for index := len(record.Holds) - 1; index >= 0; index-- {
		if record.Holds[index] != HoldUnknown {
			return record.Holds[index]
		}
	}
	return ""
}

// unfenceWithoutAUsableRecord answers an unfence of a unit this actuator has
// no readable record for: the record was never written, a restored disk is
// missing it, somebody cleared the directory, or it does not parse.
//
// The one thing it must never do is say "not fenced" about a unit that is
// held. That unit cannot be started, and an operator who is told nothing holds
// it is the one who brings a second primary up beside it.
//
// There is one hold it can still own with certainty. A symlink to /dev/null at
// /etc/systemd/system.control/<unit> is written by this helper and by nothing
// else on a host, so finding one is proof the hold is this actuator's, record
// or no record, and it is taken off. A mask at /etc/systemd/system/<unit> is
// what `systemctl mask` writes, so it may be a person's; that one is left
// exactly as it is and the answer says what a person has to decide and how.
func (h *hostOps) unfenceWithoutAUsableRecord(ctx context.Context, service DeclaredService, recorded bool) (map[string]string, error) {
	properties, err := h.unitFacts(ctx, service.Unit)
	if err != nil {
		return map[string]string{"outcome": "unknown"}, fmt.Errorf("%s could not be read, so nothing says whether it is held: %v", service.Unit, err)
	}
	ours, lookErr := isDevNullLink(filepath.Join(h.controlDir, service.Unit))
	if ours {
		if err := h.controlUnmask(ctx, service.Unit); err != nil {
			return unitReport(properties), fmt.Errorf("the control-mask on %s could not be taken off, so it is still held down: %v", service.Unit, err)
		}
		properties, err = h.unitFacts(ctx, service.Unit)
		if err != nil {
			return nil, fmt.Errorf("%s could not be read after the release, so nothing proves the hold is gone: %v", service.Unit, err)
		}
	}
	facts := unitReport(properties)
	switch {
	case ours:
		facts["outcome"] = "released"
		facts["hold"] = HoldControlMask
		facts["note"] = fmt.Sprintf("there is no readable record of this fence, and the hold was a symlink to %s at %s, which this helper writes and nothing else does, so it was taken off",
			devNull, filepath.Join(h.controlDir, service.Unit))
		return h.unfenceState(facts, properties), nil
	case !heldByAMask(properties):
		facts["outcome"] = "not-fenced"
		facts["note"] = "this actuator is not holding this unit down, so there was nothing to release"
		if lookErr != nil {
			facts["note"] += "; " + lookErr.Error()
		}
		return facts, nil
	}
	// Held, by a mask that could be a person's.
	facts["outcome"] = "held-unknown-origin"
	facts["holdPath"] = properties["FragmentPath"]
	record := h.fences.path(service.Unit)
	because := "this actuator has no record of fencing it"
	if recorded {
		because = fmt.Sprintf("the record of the fence at %s does not read back", record)
	}
	facts["note"] = fmt.Sprintf("%s is masked and cannot be started, and %s, so nothing here says whether the mask is this actuator's or a person's. It was left exactly as it was found. "+
		"Read %s, which names every fence this host carried out and whose mask each one put on. To let it go once that is settled: `systemctl unmask %s` for a mask at %s<unit>, "+
		"or `rm %s` for one at %s; then `systemctl daemon-reload`",
		service.Unit, because, filepath.Join(filepath.Dir(filepath.Dir(record)), journalName),
		service.Unit, etcUnitDir, filepath.Join(h.controlDir, service.Unit), h.controlDir)
	return facts, fmt.Errorf("%s is held down and nothing says by whom, so it was left alone: %s", service.Unit, facts["note"])
}

// unitProcesses is every process still in a unit's control group, the group
// itself and anything below it. systemd puts a unit's processes in one cgroup
// and removes the directory when the last of them goes, so this is the
// question "is anything from this unit still running" asked of the kernel
// rather than of a pid file.
func (h *hostOps) unitProcesses(controlGroup string) []int {
	controlGroup = strings.TrimSpace(controlGroup)
	if controlGroup == "" || controlGroup == "/" {
		return nil
	}
	var pids []int
	for _, root := range h.cgroupRoots {
		base := filepath.Join(root, filepath.Clean(controlGroup))
		_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if entry.Name() != "cgroup.procs" && entry.Name() != "tasks" {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			for _, line := range strings.Fields(string(raw)) {
				if pid, err := strconv.Atoi(line); err == nil && !slices.Contains(pids, pid) {
					pids = append(pids, pid)
				}
			}
			return nil
		})
	}
	slices.Sort(pids)
	return pids
}

// listeningPorts is which of the declared ports something is still listening
// on. Read from /proc/net rather than from a tool, so there is nothing to
// install and nothing to parse but the kernel's own table.
func (h *hostOps) listeningPorts(declared []int) ([]int, error) {
	if len(declared) == 0 {
		return nil, nil
	}
	listening := map[int]bool{}
	var readErr error
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		raw, err := os.ReadFile(filepath.Join(h.procNet, name))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue // a host without IPv6, or without that protocol
			}
			readErr = err
			continue
		}
		for _, port := range parseListeners(string(raw), strings.HasPrefix(name, "tcp")) {
			listening[port] = true
		}
	}
	if readErr != nil && len(listening) == 0 {
		return nil, readErr
	}
	open := []int{}
	for _, port := range declared {
		if listening[port] {
			open = append(open, port)
		}
	}
	slices.Sort(open)
	return slices.Compact(open), nil
}

// parseListeners reads /proc/net/tcp or /proc/net/udp. For TCP only sockets in
// state 0A (listen) count; a UDP socket has no listen state, so a bound one
// does.
func parseListeners(table string, tcp bool) []int {
	var ports []int
	for index, line := range strings.Split(table, "\n") {
		if index == 0 {
			continue // the header
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		if tcp && fields[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(hexPort, 16, 32)
		if err != nil || port == 0 {
			continue
		}
		ports = append(ports, int(port))
	}
	return ports
}

func joinInts(values []int) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.Itoa(value))
	}
	return strings.Join(parts, ",")
}

func orNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "nothing"
	}
	return value
}
