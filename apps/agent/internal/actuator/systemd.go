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
// argument list and an environment of three variables. There is no shell, no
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
// is already in there cannot be masked the ordinary way.
const etcUnitDir = "/etc/systemd/system/"

// hostOps is the real machine. Its fields are the seams a test replaces: the
// programs it runs, where it reads cgroups and sockets, and its clock.
type hostOps struct {
	systemctl   string
	ip          string
	run         func(ctx context.Context, path string, args ...string) (string, error)
	cgroupRoots []string
	procNet     string
	fences      *fenceStore
	now         func() time.Time
	// settle is how long a fence waits for the last process to go, and
	// promoteFor how long a promote waits for the cluster to open. Fields
	// rather than constants so a test can drive the giving-up branch of each
	// without waiting out a real minute.
	settle     time.Duration
	promoteFor time.Duration
	connect    func(ctx context.Context, cluster DeclaredCluster) (pgSession, error)
	arp        arpProber
}

func newHostOps(fences *fenceStore, now func() time.Time) *hostOps {
	return &hostOps{
		systemctl:   firstExisting(systemctlCandidates),
		ip:          firstExisting(ipCandidates),
		run:         runCommand,
		cgroupRoots: []string{"/sys/fs/cgroup", "/sys/fs/cgroup/systemd"},
		procNet:     "/proc/net",
		fences:      fences,
		now:         now,
		settle:      settleTimeout,
		promoteFor:  promoteWait,
		connect:     dialCluster,
		arp:         linkARP{},
	}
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
	wasMasked := strings.HasPrefix(before["UnitFileState"], "masked")
	// A mask is a symlink at /etc/systemd/system/<unit>. When the unit's own
	// file is already that path -- one an operator wrote by hand, or one a
	// product installed there -- systemd will not put the symlink over it, and
	// there is no second place to put it: /etc/systemd/system outranks
	// /run/systemd/system, so a runtime mask of such a unit has no effect at
	// all. Both were measured on a live host, systemd 255.
	//
	// So this unit cannot be held down, and the fence says so before it
	// changes anything. A service stopped with nothing holding it is worse
	// than a refusal: a timer, a dependency or Restart= brings it back
	// seconds later while the procedure carries on believing it is down.
	// kloudview-actuator check reports this at install time, which is where
	// an operator should find it rather than during a failover.
	if !wasMasked && strings.HasPrefix(before["FragmentPath"], etcUnitDir) {
		return nil, refuse("%s cannot be held down and was left alone: its own unit file is %s, which is the path a mask would use, and systemd will not mask over it. "+
			"Move the unit to /usr/lib/systemd/system and keep only a drop-in in /etc/systemd/system/%s.d/, then fence it",
			service.Unit, before["FragmentPath"], service.Unit)
	}
	record := FenceRecord{
		Unit: service.Unit, At: fenceNow(h.now),
		WasUnitFileState: before["UnitFileState"], WasMasked: wasMasked,
		MaskedByUs:      !wasMasked,
		WasFragmentPath: before["FragmentPath"],
	}
	// The record goes down before the mask. A kill between the two leaves a
	// record of a fence that did nothing, which an unfence handles; the other
	// order would leave a masked unit nobody recorded.
	if err := h.fences.put(record); err != nil {
		return nil, fmt.Errorf("what this fence would change could not be written down, so it was not carried out: %v", err)
	}
	// Mask before stop, in that order: between a stop and a mask there is a
	// window in which a dependency, a timer or systemd's own Restart= brings
	// the service straight back.
	if !wasMasked {
		if _, err := h.run(ctx, h.systemctl, "mask", "--", service.Unit); err != nil {
			return nil, fmt.Errorf("%s could not be masked, so it was not fenced: %v", service.Unit, err)
		}
	}
	if _, err := h.run(ctx, h.systemctl, "stop", "--", service.Unit); err != nil {
		// Reported, not returned: the proofs below are what decide, and a stop
		// that complained about a unit that is already down is not a failure.
		slog := fmt.Sprintf("the stop reported: %v", err)
		facts, proofErr := h.proveFenced(ctx, service, record)
		facts["stopReported"] = clip(slog)
		return facts, proofErr
	}
	return h.proveFenced(ctx, service, record)
}

// proveFenced is the four proofs, read after the stop. Each one is a fact in
// the answer whether it holds or not, so an operator is told what is true
// rather than only whether the word "fenced" came back.
func (h *hostOps) proveFenced(ctx context.Context, service DeclaredService, record FenceRecord) (map[string]string, error) {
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

	alive := []string{}

	inactive := properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed"
	facts["proofInactive"] = strconv.FormatBool(inactive)
	if !inactive {
		alive = append(alive, fmt.Sprintf("the unit is %s (%s)", properties["ActiveState"], properties["SubState"]))
	}

	// The hold has to be one systemd is acting on, not one that was merely
	// accepted. LoadState is systemd's own answer to that: it reads "masked"
	// only when the unit it would load is the mask. FragmentPath is not the
	// test -- on systemd 255 it is the symlink's own path and never /dev/null,
	// which a live host settled.
	masked := properties["LoadState"] == "masked"
	facts["proofHeld"] = strconv.FormatBool(masked)
	facts["fragmentPath"] = properties["FragmentPath"]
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
	if !held {
		properties, err := h.unitFacts(ctx, service.Unit)
		if err != nil {
			return map[string]string{"outcome": "not-fenced"}, fmt.Errorf("%s could not be read: %v", service.Unit, err)
		}
		facts := unitReport(properties)
		facts["outcome"] = "not-fenced"
		facts["note"] = "this actuator is not holding this unit down, so there was nothing to release"
		return facts, nil
	}
	if record.MaskedByUs {
		if _, err := h.run(ctx, h.systemctl, "unmask", "--", service.Unit); err != nil {
			return nil, fmt.Errorf("%s could not be unmasked, so it is still held down: %v", service.Unit, err)
		}
	}
	properties, err := h.unitFacts(ctx, service.Unit)
	if err != nil {
		return nil, fmt.Errorf("%s could not be read after the unmask, so nothing proves the hold is gone: %v", service.Unit, err)
	}
	facts := unitReport(properties)
	facts["wasUnitFileState"] = record.WasUnitFileState
	facts["maskedByActuator"] = strconv.FormatBool(record.MaskedByUs)
	if record.MaskedByUs && strings.HasPrefix(properties["UnitFileState"], "masked") {
		facts["outcome"] = "still-held"
		return facts, fmt.Errorf("%s is still masked after the unmask, so the hold is not gone", service.Unit)
	}
	if !record.MaskedByUs {
		facts["note"] = fmt.Sprintf("this unit was already %s before the fence, so its state is left exactly as the person who set it left it", orNone(record.WasUnitFileState))
	}
	if err := h.fences.clear(service.Unit); err != nil {
		facts["outcome"] = "released"
		return facts, fmt.Errorf("%s was released but the record of the fence could not be removed, so a later unfence will try again: %v", service.Unit, err)
	}
	facts["outcome"] = "released"
	// What the service is doing now, read rather than assumed. A fence that
	// never managed to stop it leaves it running, and saying it is stopped
	// would be the one sentence an operator must not be given.
	if properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed" {
		facts["note2"] = "the hold is gone and the service is still stopped; start it with service.start"
	} else {
		facts["note2"] = fmt.Sprintf("the hold is gone and the service is %s; nothing here stopped it", properties["ActiveState"])
	}
	return facts, nil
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
