package inventory

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/metrics"
)

type Host struct {
	Hostname    string             `json:"hostname"`
	MachineID   string             `json:"machineId,omitempty"`
	OS          string             `json:"os"`
	Kernel      string             `json:"kernel"`
	Arch        string             `json:"arch"`
	CPUCount    int                `json:"cpuCount"`
	MemoryBytes uint64             `json:"memoryBytes"`
	Disks       []Disk             `json:"disks"`
	Interfaces  []NetworkInterface `json:"interfaces"`
	Services    []Service          `json:"services"`
	// ServicesTruncated says more units could have been described than the
	// agent asked systemctl about, so a service here with no discovery may
	// still hold data. Every unit is listed either way.
	ServicesTruncated bool `json:"servicesTruncated,omitempty"`
	// AllowedServices is what this host's agent will restart when it is asked
	// to, read from KLOUDVIEW_ALLOWED_SERVICES, so the console can say whether
	// the host permits a restart before anybody asks for one. The agent
	// reports it and never widens it: nothing the server sends can change the
	// list, and the executor checks the same setting again before it runs
	// anything.
	//
	// No omitempty, like Unreadable and a service's DataPaths: nil means this
	// agent did not say, which is an agent older than this, and [] means it
	// said nothing is allowed. Unknown is not no, and the server decides
	// differently on each.
	AllowedServices []string `json:"allowedServices"`
	// AllowedServicesTruncated says the list above stopped at its cap, so a
	// service missing from it may still be one this host allows. Without it the
	// console would send an operator to widen a list that already holds the
	// service they are looking at.
	AllowedServicesTruncated bool             `json:"allowedServicesTruncated,omitempty"`
	VMs                      []VirtualMachine `json:"vms"`
	Containers               []Container      `json:"containers"`
	// ContainerRuntimesUnreadable are the container runtimes installed on this
	// node whose containers the agent could not list: a daemon that is down, a
	// socket it is refused. Their output is empty either way, so without this
	// a refused runtime reads as a node with no containers. Absent on a host
	// with no runtime installed, which is a host without one rather than a
	// host nobody could read.
	ContainerRuntimesUnreadable []string  `json:"containerRuntimesUnreadable,omitempty"`
	Processes                   []Process `json:"processes"`
	// ProcessesTruncated says the table stopped at processLimit, so a process
	// missing from it may still run.
	ProcessesTruncated bool       `json:"processesTruncated,omitempty"`
	Listeners          []Listener `json:"listeners"`
	ListenersTruncated bool       `json:"listenersTruncated,omitempty"`
	Mounts             []Mount    `json:"mounts"`
	MountsTruncated    bool       `json:"mountsTruncated,omitempty"`
	// MountsHidden are paths whose mounts the agent cannot see, so a mount
	// rule on one is unknown rather than present or absent.
	MountsHidden []string `json:"mountsHidden,omitempty"`
	// Unreadable are the mounts whose usage the agent cannot read, with the
	// readings that never arrive for them, so a rule on one is unknown rather
	// than quiet. Null when the mount table could not be read.
	Unreadable          []metrics.UnreadableMount `json:"unreadable"`
	UnreadableTruncated bool                      `json:"unreadableTruncated,omitempty"`
	// JournalStorage is persistent when the journal survives a reboot and
	// volatile when it does not. Absent when the agent cannot tell.
	JournalStorage string `json:"journalStorage,omitempty"`
	// Sysctls are the kernel parameters the server's sysctl rules name, read
	// with ReadSysctls. Absent when none were asked for, which the server
	// takes as not collected.
	Sysctls []Sysctl `json:"sysctls,omitempty"`
	// Probes is what the agent says of the collection config the server
	// sends it. An agent without it takes none.
	Probes *Probes `json:"probes,omitempty"`
}

// Probes reports the collection config: the newest document shape this
// agent reads, the version it applied, and why it refused the last one it
// was sent, if it did.
type Probes struct {
	ConfigSchema  int    `json:"configSchema"`
	ConfigVersion string `json:"configVersion"`
	ConfigError   string `json:"configError"`
	// Ping is the state of probing: ok, denied (the kernel refuses this
	// agent ICMP, Reason says why) or idle (no targets).
	Ping *PingStatus `json:"ping,omitempty"`
	// Unavailable lists readings the config asks for that cannot arrive,
	// such as the gateway's on a node with no default route.
	Unavailable []UnavailableReading `json:"unavailable,omitempty"`
}

type PingStatus struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type UnavailableReading struct {
	Reading string `json:"reading"`
	Reason  string `json:"reason"`
}

type Disk struct {
	Name      string `json:"name"`
	Model     string `json:"model,omitempty"`
	SizeBytes uint64 `json:"sizeBytes"`
}
type NetworkInterface struct {
	Name      string   `json:"name"`
	MAC       string   `json:"mac,omitempty"`
	Addresses []string `json:"addresses"`
	MTU       int      `json:"mtu"`
	Flags     string   `json:"flags"`
}

// VirtualMachine holds the hypervisor's view of a guest. MemoryBytes is what
// the host assigned; MemoryUsedBytes is what the guest reports through the
// balloon driver and is absent without it. Guest filesystem usage and guest
// processes are not visible from here at all.
type VirtualMachine struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// StateReason is libvirt's reason for the state, such as crashed for a
	// guest that is shut off. Empty when libvirt did not say.
	StateReason  string `json:"stateReason,omitempty"`
	VCPUs        int    `json:"vcpus,omitempty"`
	CPUTimeNanos uint64 `json:"cpuTimeNanos,omitempty"`
	// MemoryBytes is what the host assigned the guest, and MemoryUsedBytes what
	// the guest reports using. The second needs a balloon driver in the guest;
	// without one it stays zero rather than being filled with a number that
	// means something else.
	MemoryBytes     uint64 `json:"memoryBytes,omitempty"`
	MemoryUsedBytes uint64 `json:"memoryUsedBytes,omitempty"`
	// HostMemoryBytes is the emulator's resident size on the host, which counts
	// the emulator itself and can exceed the memory the guest was given. It is
	// what the VM costs the host, not what the guest is using.
	HostMemoryBytes uint64 `json:"hostMemoryBytes,omitempty"`
	DiskReadBytes   uint64 `json:"diskReadBytes,omitempty"`
	DiskWriteBytes  uint64 `json:"diskWriteBytes,omitempty"`
	NetworkRxBytes  uint64 `json:"networkRxBytes,omitempty"`
	NetworkTxBytes  uint64 `json:"networkTxBytes,omitempty"`
}
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image,omitempty"`
	State   string `json:"state"`
	Runtime string `json:"runtime"`
}
type Process struct {
	PID         int      `json:"pid"`
	Name        string   `json:"name"`
	State       string   `json:"state"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	Environment []EnvVar `json:"environment,omitempty"`
	RSSBytes    uint64   `json:"rssBytes"`
	// What the process belongs to, read from its cgroup. Only a few dozen
	// processes on a host get their own metrics, so the rest need somewhere
	// to send an operator looking for a trend.
	Unit        string `json:"unit,omitempty"`
	ContainerID string `json:"containerId,omitempty"`
}

// Collect reports the node. allowedServices is the restart allow list the
// agent was configured with, which it reports and never widens; it is a
// parameter rather than something a caller fills in afterwards so that no path
// that builds an inventory can leave it out and have the server read this
// agent as one too old to say.
func Collect(allowedServices []string) Host {
	hostname, _ := os.Hostname()
	table, truncated := processes(processLimit)
	sockets, socketsTruncated := listeners(procRoot)
	mounted, mountsTruncated, hidden := mounts(procRoot)
	var unreadable []metrics.UnreadableMount
	var unreadableTruncated bool
	if mounted != nil {
		unreadable, unreadableTruncated = capped(metrics.UnreadableMounts(procRoot))
	}
	machineID := readTrimmed("/etc/machine-id")
	running, runtimesUnreadable := containers(runCommand)
	service, servicesTruncated := discoverServices(commandOutput, table, running)
	allowedNames, allowedTruncated := allowedServiceNames(allowedServices)
	return Host{Hostname: hostname, MachineID: machineID, OS: osName(), Kernel: kernelVersion(), Arch: runtime.GOARCH, CPUCount: runtime.NumCPU(), MemoryBytes: totalMemory(), Disks: disks(), Interfaces: interfaces(), Services: service, ServicesTruncated: servicesTruncated, AllowedServices: allowedNames, AllowedServicesTruncated: allowedTruncated, VMs: virtualMachines(), Containers: running, ContainerRuntimesUnreadable: runtimesUnreadable, Processes: table, ProcessesTruncated: truncated, Listeners: sockets, ListenersTruncated: socketsTruncated, Mounts: mounted, MountsTruncated: mountsTruncated, MountsHidden: hidden, Unreadable: unreadable, UnreadableTruncated: unreadableTruncated, JournalStorage: journalStorage("/", machineID)}
}

func osName() string {
	file, err := os.Open("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if ok && key == "PRETTY_NAME" {
			return strings.Trim(value, `"`)
		}
	}
	return runtime.GOOS
}

func readTrimmed(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func kernelVersion() string {
	var info syscall.Utsname
	if syscall.Uname(&info) != nil {
		return ""
	}
	bytes := make([]byte, 0, len(info.Release))
	for _, value := range info.Release {
		if value == 0 {
			break
		}
		bytes = append(bytes, byte(value))
	}
	return string(bytes)
}

func totalMemory() uint64 {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			value, _ := strconv.ParseUint(fields[1], 10, 64)
			return value * 1024
		}
	}
	return 0
}

func disks() []Disk {
	paths, _ := filepath.Glob("/sys/block/*")
	items := []Disk{}
	for _, path := range paths {
		name := filepath.Base(path)
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") {
			continue
		}
		sectors, _ := strconv.ParseUint(readTrimmed(filepath.Join(path, "size")), 10, 64)
		items = append(items, Disk{Name: name, Model: readTrimmed(filepath.Join(path, "device/model")), SizeBytes: sectors * 512})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func interfaces() []NetworkInterface {
	values, err := net.Interfaces()
	if err != nil {
		return nil
	}
	items := make([]NetworkInterface, 0, len(values))
	for _, value := range values {
		addresses, _ := value.Addrs()
		list := make([]string, 0, len(addresses))
		for _, address := range addresses {
			list = append(list, address.String())
		}
		items = append(items, NetworkInterface{Name: value.Name, MAC: value.HardwareAddr.String(), Addresses: list, MTU: value.MTU, Flags: value.Flags.String()})
	}
	return items
}

// virshArgs prefixes a virsh invocation with the connection to use. An agent
// runs as its own unprivileged account, and virsh with no connection named
// picks qemu:///session — a per-user daemon that has never been asked to run
// anything. It answers "no domains" successfully, so a host full of virtual
// machines reads as a host with none. The system daemon is the one that has
// them. LIBVIRT_DEFAULT_URI still wins where an operator has set it.
func virshArgs(args ...string) []string {
	if os.Getenv("LIBVIRT_DEFAULT_URI") != "" {
		return args
	}
	return append([]string{"--connect", "qemu:///system"}, args...)
}

// commandResult is what running a collection command did, which its output
// cannot say: a host without docker and a host whose docker refuses the agent
// both answer nothing, and only one of them is a host with no containers.
type commandResult int

const (
	// commandMissing is a command the host does not have. A host without a
	// hypervisor or a container runtime is simply a host without one.
	commandMissing commandResult = iota
	// commandFailed is a command that is installed and would not run: a daemon
	// that is down, a socket the agent is refused, a timeout.
	commandFailed
	commandRan
)

// commandReader is runCommand, for the collection that has to tell the three
// results apart. A test passes a fake, so it needs no runtime on the machine
// running it.
type commandReader func(report bool, name string, args ...string) (string, commandResult)

func commandOutput(name string, args ...string) string {
	output, _ := runCommand(true, name, args...)
	return output
}

// commandOutputQuiet is commandOutput for a reading that another source has
// already covered, where a failure costs nothing and a warning about it would
// only teach an operator to ignore the ones that matter.
func commandOutputQuiet(name string, args ...string) string {
	output, _ := runCommand(false, name, args...)
	return output
}

func runCommand(report bool, name string, args ...string) (string, commandResult) {
	if _, err := exec.LookPath(name); err != nil {
		return "", commandMissing
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		// A command that is installed and then fails is a host the agent
		// cannot read, which looks exactly like a host with nothing on it once
		// the output is empty. Saying so once per reason is the difference
		// between an empty list and an empty list nobody knew was wrong.
		if report {
			reportCommandFailure(name, err)
		}
		return "", commandFailed
	}
	return string(output), commandRan
}

var (
	reportedFailures   = map[string]bool{}
	reportedFailuresMu sync.Mutex
)

// reportCommandFailure logs the first failure of each command, with whatever
// the command wrote to stderr. Every beat repeats the same collection, so the
// log would otherwise be the same line forever.
func reportCommandFailure(name string, err error) {
	detail := err.Error()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		detail = strings.TrimSpace(string(exit.Stderr))
	}
	reportedFailuresMu.Lock()
	seen := reportedFailures[name]
	reportedFailures[name] = true
	reportedFailuresMu.Unlock()
	if !seen {
		slog.Warn("collection command failed; what it reads will look empty", "command", name, "error", detail)
	}
}

func virtualMachines() []VirtualMachine {
	// domstats carries the resource figures; fall back to the name list when
	// libvirt is present but stats are unavailable.
	if stats := parseDomstats(commandOutput("virsh", virshArgs("domstats", "--raw")...)); len(stats) > 0 {
		items := make([]VirtualMachine, 0, len(stats))
		for _, vm := range stats {
			items = append(items, vm)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
		return items
	}
	items := []VirtualMachine{}
	for _, name := range strings.Split(commandOutput("virsh", virshArgs("list", "--all", "--name")...), "\n") {
		if name = strings.TrimSpace(name); name != "" {
			items = append(items, VirtualMachine{Name: name, State: "unknown"})
		}
	}
	return items
}

// containerRuntimes are the runtimes asked for their containers, in order.
var containerRuntimes = []string{"docker", "podman", "nerdctl"}

// containers lists every container on the node, and names the runtimes that
// are installed and would not answer. The second result exists because a
// refused runtime is indistinguishable from an absent one by its output alone:
// both leave the list empty, and a node whose docker refuses the agent is not
// a node with no containers. A host with no runtime installed names none, so
// the fleet that runs none carries no warning.
func containers(read commandReader) ([]Container, []string) {
	items := []Container{}
	seen := map[string]bool{}
	unreadable := []string{}
	for _, runtimeName := range containerRuntimes {
		output, result := read(true, runtimeName, "ps", "-a", "--format", "{{.ID}}\t{{.Names}}\t{{.Image}}\t{{.State}}")
		if result == commandFailed {
			unreadable = append(unreadable, runtimeName)
		}
		for _, item := range parseFormattedContainers(output, runtimeName) {
			if !seen[item.ID] {
				items = append(items, item)
				seen[item.ID] = true
			}
		}
	}
	// containerd is read directly only to catch what no higher-level runtime
	// reported. Its socket is root-owned with no group to join, so an
	// unprivileged agent is refused — which costs nothing on a host where
	// docker has already listed the same containers under its own namespace,
	// and is worth saying only where it leaves the agent with none at all.
	// That is the same condition either way: the refusal is reported exactly
	// where it is logged.
	alone := len(items) == 0
	output, result := read(alone, "ctr", "containers", "list", "-q")
	if alone && result == commandFailed {
		unreadable = append(unreadable, "containerd")
	}
	for _, id := range strings.Split(output, "\n") {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			items = append(items, Container{ID: id, Name: id, Runtime: "containerd", State: "discovered"})
			seen[id] = true
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, unreadable
}

func parseFormattedContainers(output, runtimeName string) []Container {
	items := []Container{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) >= 4 && strings.TrimSpace(fields[0]) != "" {
			items = append(items, Container{ID: fields[0], Name: fields[1], Image: fields[2], State: fields[3], Runtime: runtimeName})
		}
	}
	return items
}

// processLimit guards against a runaway process table; below it the whole
// table is reported.
const processLimit = 5000

func processes(limit int) ([]Process, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	items := []Process{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		process, ok := readProcess(pid)
		if ok {
			items = append(items, process)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RSSBytes > items[j].RSSBytes })
	// A limit of zero reports every process. The cap is a guard against a
	// runaway host, not a sampling policy; heaviest first, so a truncated
	// report still carries what matters.
	if limit > 0 && len(items) > limit {
		return items[:limit], true
	}
	return items, false
}

func readProcess(pid int) (Process, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return Process{}, false
	}
	process := Process{PID: pid}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "Name":
			process.Name = value
		case "State":
			process.State = value
		case "VmRSS":
			fields := strings.Fields(value)
			if len(fields) > 0 {
				rss, _ := strconv.ParseUint(fields[0], 10, 64)
				process.RSSBytes = rss * 1024
			}
		}
	}
	process.Unit, process.ContainerID = processUnit(pid)
	command, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	process.Command = executableFromCmdline(command)
	process.Args = readCmdline(pid)
	if enabled, allowed := envPolicy.snapshot(); enabled {
		process.Environment = readEnviron(pid, allowed)
	}
	return process, true
}

func executableFromCmdline(command []byte) string {
	executable, _, _ := strings.Cut(string(command), "\x00")
	return strings.TrimSpace(executable)
}
