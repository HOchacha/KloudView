package actuator

import (
	"context"
	"fmt"
	"os/user"
	"slices"
	"strconv"
	"strings"
)

// The barrier that does not depend on arguments.
//
// Everything else a drill does to stay inside its own directory is an argument:
// the target path, the tablespace map, the links, the options the command line
// pins down. Arguments are how a mistake gets in. A restore tool reads a
// configuration file this product did not write, a future version of it grows
// an option nobody here has read about, a path is spelled with a trailing
// slash -- and each of those is a restore writing somewhere it was not meant
// to, with nothing in the way.
//
// So the restore and the cluster started from it run in transient systemd
// units whose whole file system is read-only except the drill directory. A
// write outside it is EROFS from the kernel, whatever the argument said, and a
// production data directory is not even visible. The arguments stay, because
// two reasons to fail are better than one and the arguments give the better
// message; this is what holds when they are wrong.
//
// Measured on systemd 255.4, a unit with these properties and the drill
// directory in ReadWritePaths: a write to the production tablespace path
// answers "Read-only file system", the production data directory answers "No
// such file or directory", /tmp is the unit's own, and the drill directory is
// writable.
//
// The restore used to run in a transient scope. A scope is a cgroup around
// processes the caller forked, so systemd sets no file system up for it at all
// and refuses every execution property on one -- that is why the core limit had
// to be set twice. A service is what carries the properties, and
// `systemd-run --pipe --wait` keeps what the old scope was chosen for: the
// program's output and its exit status both come back.

// drillUnitKind says which of the two things a drill runs is being started.
// They differ in one property and one word, and the word is in the record.
type drillUnitKind string

const (
	// drillUnitTool is a restore tool: pgBackRest or restic. It may reach a
	// network, because a repository can be on another host.
	drillUnitTool drillUnitKind = "tool"
	// drillUnitCluster is the database started from what was restored. It gets
	// a network namespace of its own with nothing in it: a restored cluster has
	// no business reaching anything, and its own socket is a file in the drill
	// directory.
	drillUnitCluster drillUnitKind = "cluster"
)

// drillSandbox is what every unit a drill runs is held to. One list for both
// kinds, because a protection on one and not the other is a protection an
// operator believes is everywhere; the two differences are at the end and are
// named.
//
// Each line is here for something an operator can check:
//
//	ProtectSystem=strict      every filesystem read-only, including /etc and /var
//	ReadWritePaths            the drill directory, and nothing else
//	InaccessiblePaths         the data directory of every database running here
//	PrivateTmp                /tmp and /var/tmp are the unit's own and go with it
//	PrivateDevices            no block device, so no raw write to a disk
//	ProtectHome               /home and /root are not there
//	ProtectProc=invisible     no other process's /proc entry, so no cmdline and
//	                          no environ of a live cluster
//	ProtectKernel*            no sysctl, no module, no kernel log
//	ProtectClock, ProtectHostname
//	NoNewPrivileges           no setuid program raises this back
//	CapabilityBoundingSet=    no capability at all
//	RestrictSUIDSGID, RestrictNamespaces, LockPersonality, RemoveIPC
//	SystemCallFilter          mount, swap, reboot, module load, raw io refused
//	UMask=0077                what the restore writes is the account's alone
//	LimitCORE=0               nothing it runs may dump core
func drillSandbox(drill DeclaredDrill, kind drillUnitKind, inaccessible []string) []string {
	properties := []string{
		"--property=ProtectSystem=strict",
		"--property=ReadWritePaths=" + drill.Directory,
		"--property=PrivateTmp=yes",
		"--property=PrivateDevices=yes",
		"--property=ProtectHome=yes",
		"--property=ProtectProc=invisible",
		"--property=ProtectKernelTunables=yes",
		"--property=ProtectKernelModules=yes",
		"--property=ProtectKernelLogs=yes",
		"--property=ProtectControlGroups=yes",
		"--property=ProtectClock=yes",
		"--property=ProtectHostname=yes",
		"--property=NoNewPrivileges=yes",
		"--property=CapabilityBoundingSet=",
		"--property=RestrictSUIDSGID=yes",
		"--property=RestrictNamespaces=yes",
		"--property=RestrictRealtime=yes",
		"--property=LockPersonality=yes",
		"--property=RemoveIPC=yes",
		"--property=KeyringMode=private",
		"--property=SystemCallFilter=~@mount @swap @reboot @module @debug @raw-io @obsolete",
		"--property=SystemCallArchitectures=native",
		"--property=UMask=0077",
		"--property=LimitCORE=0",
	}
	for _, path := range inaccessible {
		// A data directory inside the drill directory would make the drill's
		// own tree unreadable, which cannot happen -- the drill is refused on a
		// filesystem a running database writes to -- but is cheap to rule out
		// here rather than reason about there.
		if withinDrill(path, drill.Directory) {
			continue
		}
		properties = append(properties, "--property=InaccessiblePaths=-"+path)
	}
	switch kind {
	case drillUnitCluster:
		// No network of any kind, and no address family but the Unix socket it
		// was told to listen on. listen_addresses is empty on its command line
		// as well; this is what holds when that is wrong.
		properties = append(properties,
			"--property=PrivateNetwork=yes",
			"--property=RestrictAddressFamilies=AF_UNIX",
			// Its own log goes into the drill directory rather than the
			// journal. A restored cluster's log is about customer data, and the
			// journal outlives the drill.
			"--property=StandardOutput=append:"+drill.LogDir()+"/cluster.log",
			"--property=StandardError=append:"+drill.LogDir()+"/cluster.log",
		)
	default:
		// A repository can be on another host, so a tool keeps the three
		// address families that reach one and loses the rest.
		properties = append(properties,
			"--property=RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6",
			// /proc/meminfo and the rest are left in place for the cluster,
			// which reads them at startup; a restore tool reads none of them.
			"--property=ProcSubset=pid",
		)
	}
	return properties
}

// drillInaccessiblePaths is every data directory a database running on this
// host is writing to, which is what the restore and the restored cluster are
// given no access to at all. Read at the moment the unit is started rather than
// at the moment the drill was asked for: a cluster started in between is one
// this would otherwise not know about.
func drillInaccessiblePaths() []string {
	running, _ := runningDatabases()
	paths := make([]string, 0, len(running))
	for _, database := range running {
		paths = appendUnique(paths, database.DataDir)
	}
	slices.Sort(paths)
	return paths
}

// sandboxed runs one program as the drill account, in a transient service
// holding the declared share of the host and the file system above. It waits
// for the program and gives back what it printed, which is what the stage that
// called it reports.
func (h *hostOps) sandboxed(ctx context.Context, drill DeclaredDrill, kind drillUnitKind, stage string, path string, args ...string) (string, error) {
	launch, err := h.drillLaunch(drill, kind, stage)
	if err != nil {
		return "", err
	}
	launch = append(launch, "--pipe", "--wait")
	launch = append(launch, h.drillProgram(path, args...)...)
	out, err := h.run(ctx, h.drills.systemdRun, launch...)
	return out, drillToolError(err)
}

// drillLaunch is the part of a systemd-run command line that is the same for
// everything a drill starts: the unit's name, the account, the share of the
// host and the barrier.
func (h *hostOps) drillLaunch(drill DeclaredDrill, kind drillUnitKind, stage string) ([]string, error) {
	if h.drills.systemdRun == "" {
		return nil, fmt.Errorf("this host has no systemd-run, so a restore could not be held to the share of the host the drill declares, nor to a filesystem it cannot write outside of")
	}
	if h.drills.env == "" {
		return nil, fmt.Errorf("this host has no env in %v, so nothing could give a restore tool an environment this product chose rather than one it inherited", envCandidates)
	}
	account, err := user.Lookup(drill.Account)
	if err != nil {
		return nil, fmt.Errorf("there is no account called %q on this host: %w", clip(drill.Account), err)
	}
	launch := []string{
		"--quiet", "--collect",
		"--unit=" + h.drills.unitPrefix + drill.Name + "-" + stage,
		"--uid=" + account.Uid, "--gid=" + account.Gid,
	}
	launch = append(launch, drillUnitProperties(drill.Limits)...)
	launch = append(launch, drillSandbox(drill, kind, drillInaccessiblePaths())...)
	return launch, nil
}

// drillProgram is the program and its arguments, run through env(1) with the
// environment this product chose. It is `--`, env, -i, the variables, the
// program, the arguments: the second `--` is left out because env(1) reads one
// as a file name to run.
func (h *hostOps) drillProgram(path string, args ...string) []string {
	program := []string{"--", h.drills.env, "-i"}
	program = append(program, h.drills.environment()...)
	program = append(program, path)
	return append(program, args...)
}

// environment is the whole environment a drill's programs are given: this
// product's own, plus whatever the host needed added. A field on the runner
// rather than a constant because a host whose tools are not installed from a
// package needs a library path, and the live tests are such a host.
func (r *drillRunner) environment() []string {
	if len(r.extraEnv) == 0 {
		return drillToolEnv
	}
	return append(slices.Clone(drillToolEnv), r.extraEnv...)
}

// drillUnitName is the transient unit one stage of a drill runs in, which is
// also what stops it.
func (h *hostOps) drillUnitName(drill DeclaredDrill, stage string) string {
	return h.drills.unitPrefix + drill.Name + "-" + stage + ".service"
}

// drillUnitProperties is the share of the host every unit a drill runs in is
// held to. One list, because a limit that is on one and not the other is a
// limit an operator believes is everywhere.
//
// Measured on systemd 255 with cgroup v2: a unit asked for CPUQuota=25%,
// IOWeight=10 and MemoryMax=512M reads back cpu.max "25000 100000", io.weight
// "default 10" and memory.max 536870912 from inside itself.
func drillUnitProperties(limits *DeclaredDrillLimits) []string {
	return []string{
		"--property=CPUQuota=" + strconv.Itoa(limits.CPUPercent) + "%",
		"--property=IOWeight=" + strconv.Itoa(limits.IOWeight),
		"--property=MemoryMax=" + strconv.FormatInt(limits.MemoryMaxBytes, 10),
		"--property=TasksMax=512",
	}
}

// drillSandboxSummary is what the record says about the barrier: the
// protections the units carried, short enough to read and specific enough to
// check against systemctl show. It is not the list above repeated -- it names
// the four an operator would ask about first and counts the rest.
func drillSandboxSummary(drill DeclaredDrill, inaccessible []string) string {
	summary := "the restore and the cluster ran in transient services with every filesystem read-only except " +
		drill.Directory + ", /tmp and /var/tmp their own, no block device, no capability"
	if len(inaccessible) > 0 {
		summary += ", and no access at all to " + strings.Join(inaccessible, ", ")
	}
	return summary + "; the cluster also had a network namespace of its own with nothing in it"
}
