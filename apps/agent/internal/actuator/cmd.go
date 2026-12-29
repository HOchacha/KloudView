package actuator

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The actuator's own entry points. The binary is the agent's, copied by the
// installer to a root-owned path the agent account cannot write, and run from
// a root-owned unit as `kloudview-actuator actuator serve`. Copying one binary
// rather than shipping two is what keeps the actuator out of the agent's
// self-update: self-update replaces /var/lib/kloudview/bin/kloudview-agent as
// the kloudview account, and that account cannot write
// /usr/local/lib/kloudview. The copy is updated by running the installer
// again with --actuator, and by nothing else.

// InstalledPath is where the installer puts the root-owned copy.
const InstalledPath = "/usr/local/lib/kloudview/kloudview-actuator"

// DefaultPeerAccount is the account the actuator serves. The unit passes it
// explicitly; this is what it passes.
const DefaultPeerAccount = "kloudview"

// idleExit is how long the actuator waits with nothing to do before it stops.
// systemd starts it again on the next connection, so a host that recovers
// nothing for weeks runs no privileged process at all in between.
const idleExit = 15 * time.Minute

// Main runs the actuator subcommands. It returns the process's exit status so
// the caller's defers still run.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: kloudview-actuator actuator <serve|check|release> [options]")
		return 2
	}
	switch args[0] {
	case "serve":
		return serveMain(args[1:], stderr)
	case "check":
		return checkMain(args[1:], stdout, stderr)
	case "release":
		return releaseMain(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "kloudview-actuator: %q is not an actuator command\n", args[0])
		return 2
	}
}

// serveMain is the daemon. It refuses to start anywhere but as root, because
// an actuator that is not root cannot do the one thing it exists for and would
// sit there answering every request with a failure that reads like the unit's
// fault.
func serveMain(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	peer := flags.String("peer", DefaultPeerAccount, "the account whose requests are answered")
	socket := flags.String("socket", SocketPath, "where to listen when systemd did not pass a socket")
	state := flags.String("state", StateDir, "where the record and the journal are kept")
	declaration := flags.String("declaration", DeclarationPath, "the file that says what this host allows")
	idle := flags.Duration("idle-exit", idleExit, "stop after this long with nothing to do; systemd starts it again on the next request")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "kloudview-actuator: the actuator has to run as root; it is started by kloudview-actuator.socket")
		return 1
	}
	uid, err := accountUID(*peer)
	if err != nil {
		fmt.Fprintf(stderr, "kloudview-actuator: %v\n", err)
		return 1
	}
	act, err := New(Config{StateDir: *state, DeclarationPath: *declaration, PeerUID: uid})
	if err != nil {
		fmt.Fprintf(stderr, "kloudview-actuator: %v\n", err)
		return 1
	}
	defer act.Close()

	listener, err := listen(*socket)
	if err != nil {
		fmt.Fprintf(stderr, "kloudview-actuator: %v\n", err)
		return 1
	}
	defer listener.Close()

	// What this build will and will not do, said once at startup, so an
	// operator reading the journal after an install sees the limit rather than
	// having to infer it from a refusal later.
	declared := (Loader{}).Load(*declaration)
	slog.Info("actuator listening", "socket", *socket, "peer", *peer, "uid", uid,
		"declaration", *declaration, "declarationState", declared.State, "declarationDigest", declared.Digest,
		"services", len(declared.Services), "clusters", len(declared.Postgres), "vips", len(declared.VIPs))
	if declared.State != DeclarationRead {
		slog.Warn("the actuator will refuse every action until the declaration is readable",
			"declaration", *declaration, "state", declared.State, "reason", declared.reasonOrDefault())
	}
	for _, record := range HeldFences(*state) {
		slog.Warn("this host is holding a unit stopped", "unit", record.Unit, "since", record.At, "hold", record.HoldSummary())
	}
	// A drill this host was left running belongs to a process that is gone,
	// so what it restored is on the disk with nothing watching it. This is the
	// clean-up a host restart needs, and it runs before the first request is
	// answered.
	act.SweepDrills(context.Background())

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ctx, stopIdle := withIdleExit(ctx, act, *idle)
	defer stopIdle()
	act.Serve(ctx, listener)
	slog.Info("actuator stopped")
	return 0
}

// withIdleExit cancels ctx once nothing has been asked for a while. The
// actuator is socket-activated, so stopping is free: the next request starts
// it again.
func withIdleExit(parent context.Context, act *Actuator, idle time.Duration) (context.Context, func()) {
	if idle <= 0 {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(idle):
				// A drill runs for as long as its declaration allows and asks
				// for nothing while it does, so the last request is no measure
				// of whether this process is busy. Stopping here would kill a
				// restore in the middle and leave the data behind.
				if act.DrillRunning() {
					continue
				}
				if time.Since(act.LastRequest()) >= idle {
					slog.Info("actuator idle; stopping until the next request", "idle", idle)
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

// listen takes the socket systemd passed, or opens one itself when nothing
// did. Socket activation hands the listening socket as file descriptor 3 with
// LISTEN_FDS set, which is how the socket comes to be root-owned and group
// kloudview without this process choosing either.
func listen(path string) (net.Listener, error) {
	if count, err := strconv.Atoi(os.Getenv("LISTEN_FDS")); err == nil && count > 0 {
		if pid, err := strconv.Atoi(os.Getenv("LISTEN_PID")); err == nil && pid != os.Getpid() {
			return nil, fmt.Errorf("LISTEN_PID is %d and this process is %d, so the socket was passed to something else", pid, os.Getpid())
		}
		file := os.NewFile(3, "kloudview-actuator.socket")
		listener, err := net.FileListener(file)
		if err != nil {
			return nil, fmt.Errorf("the socket systemd passed could not be used: %w", err)
		}
		// The duplicate the listener holds is the one that stays open.
		_ = file.Close()
		return listener, nil
	}
	// Nothing passed one. Used by a test and by an operator checking an
	// install by hand; the socket unit is how it runs in production.
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("%s could not be opened: %w", path, err)
	}
	// 0660 root:root until something changes the group. The socket unit is
	// what grants the agent's group, so this path serves root alone.
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return nil, fmt.Errorf("%s could not be given its permissions: %w", path, err)
	}
	return listener, nil
}

// checkMain prints what this host allows and why, and fails when the
// declaration is one the actuator would refuse. The installer runs it, and so
// does an operator who has just written the file.
//
// checkLoader is the seam a test replaces: a temporary file cannot be owned by
// root, and what is under test here is what the check says, not the ownership
// rule the declaration tests already cover.
var checkLoader = Loader{}

func checkMain(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	declaration := flags.String("declaration", DeclarationPath, "the file that says what this host allows")
	state := flags.String("state", StateDir, "where the record and the journal are kept")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	declared := checkLoader.Load(*declaration)
	fmt.Fprintf(stdout, "declaration: %s\nstate: %s\n", *declaration, declared.State)
	if declared.Digest != "" {
		fmt.Fprintf(stdout, "digest: %s\n", declared.Digest)
	}
	if declared.Reason != "" {
		fmt.Fprintf(stdout, "reason: %s\n", declared.Reason)
	}
	// How each declared unit would be held down, asked of systemd now rather
	// than found out during a failover. Which of the two holds a unit gets
	// depends on where its own unit file is, and an operator should be able to
	// read that off the check rather than infer it from a fence's answer.
	host := checkHost(*state)
	cannotHold := []string{}
	cannotDrill := []string{}
	for _, service := range declared.Services {
		fmt.Fprintf(stdout, "service: %s %v", service.Unit, service.Verbs())
		if service.Fence {
			fmt.Fprintf(stdout, " ports=%s", orNone(joinInts(service.FencePorts())))
			how, reason := fenceReadiness(host, service.Unit)
			switch {
			case reason != "":
				fmt.Fprintf(stdout, " CANNOT BE HELD (%s)", reason)
				cannotHold = append(cannotHold, service.Unit+": "+reason)
			case how != "":
				fmt.Fprintf(stdout, " hold=%s", how)
			}
		}
		fmt.Fprintln(stdout)
	}
	for _, cluster := range declared.Postgres {
		fmt.Fprintf(stdout, "postgres: %s systemIdentifier=%s\n", cluster.Cluster, cluster.SystemIdentifier)
	}
	for _, vip := range declared.VIPs {
		fmt.Fprintf(stdout, "vip: %s %s on %s\n", vip.Name, vip.Address, vip.Interface)
	}
	// Every declared drill, with the directory it would restore into and
	// whether that directory is one the host would accept today. The free
	// space and the emptiness are read here rather than discovered during a
	// drill, because an operator who has just written the file is the one who
	// can still move the directory.
	for _, drill := range declared.Drills {
		fmt.Fprintf(stdout, "drill: %s %s into %s as %s, at most %s in %ds",
			drill.Name, drill.Tool, drill.Directory, drill.Account, bytesText(drill.MaxBytes), drill.MaxSeconds)
		if reason := drillDirectoryReady(drill); reason != "" {
			fmt.Fprintf(stdout, " CANNOT RESTORE (%s)", reason)
			cannotDrill = append(cannotDrill, drill.Name+": "+reason)
		}
		fmt.Fprintln(stdout)
	}
	if record, running := HeldDrill(*state); running {
		fmt.Fprintf(stdout, "drill under way: %s since %s, stage %s, status %s\n",
			record.Name, record.StartedAt.Format(time.RFC3339), orNone(record.Stage), orNone(record.Status))
	}
	held := HeldFences(*state)
	for _, record := range held {
		fmt.Fprintf(stdout, "held: %s since %s, hold=%s\n", record.Unit, record.At, record.HoldSummary())
	}
	if len(declared.Services) == 0 && len(declared.Postgres) == 0 && len(declared.VIPs) == 0 && len(declared.Drills) == 0 {
		fmt.Fprintln(stdout, "this host allows nothing; every action will be refused")
	}
	if len(cannotHold) > 0 {
		fmt.Fprintf(stdout, "\nThese units are declared for fencing and cannot be held down:\n")
		for _, line := range cannotHold {
			fmt.Fprintf(stdout, "  %s\n", line)
		}
		fmt.Fprintln(stdout, "Until then a fence of these units is refused and the host is left as it was.")
	}
	if len(cannotDrill) > 0 {
		fmt.Fprintf(stdout, "\nThese drills are declared and their directories are not ready:\n")
		for _, line := range cannotDrill {
			fmt.Fprintf(stdout, "  %s\n", line)
		}
		fmt.Fprintln(stdout, "Until then a drill is refused and nothing is restored.")
	}
	switch declared.State {
	case DeclarationRead, DeclarationMissing:
		if len(cannotDrill) > 0 {
			return 1
		}
		return 0
	default:
		return 1
	}
}

// checkHost is the seam a test replaces. The check reads each declared unit
// from the real systemd, and a test needs one whose answers it writes.
var checkHost = func(state string) *hostOps {
	// No fence record is read or written through this one: it only reads units.
	return newHostOps(&fenceStore{dir: stateFenceDir(state)}, time.Now)
}

// fenceReadiness is how a unit would be held down and what, if anything,
// stands in the way, asked of systemd. Both answers are empty when systemd
// cannot be reached at all: a check that could not ask is not a check that
// found a problem.
func fenceReadiness(host *hostOps, unit string) (how string, reason string) {
	if host.systemctlReady() != nil {
		return "", ""
	}
	properties, err := host.unitFacts(context.Background(), unit)
	if err != nil {
		return "", ""
	}
	if properties["LoadState"] == "not-found" {
		return "", "systemd does not know this unit"
	}
	if id := strings.TrimSpace(properties["Id"]); id != "" && id != unit {
		return "", fmt.Sprintf("systemd calls this unit %s, and a hold put on %s would leave %s startable; declare %s instead", id, unit, id, id)
	}
	if heldByAMask(properties) {
		return "none needed: it is already masked, and a fence will leave that mask exactly as it is", ""
	}
	plan, planErr := host.holdPlan(unit, properties)
	if planErr != nil {
		_, controlErr := host.controlHoldAvailable(unit)
		return "", holdObstacle(properties, controlErr)
	}
	switch {
	case len(plan) == 1 && plan[0] == HoldControlMask:
		return fmt.Sprintf("%s, a symlink to %s at %s, because its own unit file %s is where an ordinary mask would go",
			HoldControlMask, devNull, filepath.Join(host.controlDir, unit), properties["FragmentPath"]), ""
	case len(plan) > 1:
		return fmt.Sprintf("%s, and %s if systemd does not act on it", plan[0], plan[1]), ""
	}
	return plan[0], ""
}

// releaseMain lets go of every unit this actuator is holding down. The
// uninstaller runs it, because a host left with a unit masked and nobody told
// is the worst thing an uninstall can leave behind. It unmasks and it does not
// start: the services stay stopped, and every line says which they are.
func releaseMain(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	flags.SetOutput(stderr)
	state := flags.String("state", StateDir, "where the record and the journal are kept")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "kloudview-actuator: releasing a hold has to run as root")
		return 1
	}
	fences := &fenceStore{dir: stateFenceDir(*state)}
	return releaseAll(newHostOps(fences, time.Now), fences, stdout, stderr)
}

// releaseAll lets go of every hold in the record, whichever kind each one is.
// A hold whose origin the record cannot settle is left in place and named: the
// one thing this must never do is take away a mask a person set.
func releaseAll(host *hostOps, fences *fenceStore, stdout, stderr io.Writer) int {
	held := fences.held()
	if len(held) == 0 {
		fmt.Fprintln(stdout, "no unit is being held stopped by this actuator")
		return 0
	}
	status := 0
	for _, record := range held {
		facts, err := host.ServiceUnfence(context.Background(), DeclaredService{Unit: record.Unit, Fence: true})
		if err != nil {
			fmt.Fprintf(stderr, "WARNING: %s is still held down (hold: %s): %v\n", record.Unit, record.HoldSummary(), err)
			status = 1
			continue
		}
		fmt.Fprintf(stdout, "%s: the %s is gone and the service is still stopped (%s). Start it with: systemctl start %s\n",
			record.Unit, record.HoldSummary(), facts["outcome"], record.Unit)
	}
	return status
}

func stateFenceDir(state string) string {
	if state == "" {
		state = StateDir
	}
	return state + "/" + fenceName
}

// accountUID is the uid of the account the actuator answers. A name that is
// not on the host stops the actuator: serving nobody looks identical to
// serving everybody until the first request, and this says which it is.
func accountUID(name string) (uint32, error) {
	account, err := user.Lookup(name)
	if err != nil {
		return 0, fmt.Errorf("there is no account called %q on this host, so the actuator does not know whose requests to answer: %w", name, err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("the account %q has uid %q, which is not a number", name, account.Uid)
	}
	if uid == 0 {
		return 0, fmt.Errorf("the account %q is root; the actuator serves an unprivileged account", name)
	}
	return uint32(uid), nil
}
