package inventory

import (
	"strconv"
	"strings"
)

// parseDomstats reads `virsh domstats --raw` output into per-domain figures.
// Everything here is the hypervisor's view: how much the host spends on a
// guest. It says nothing about the guest's own filesystem or processes.
func parseDomstats(output string) map[string]VirtualMachine {
	domains := map[string]VirtualMachine{}
	unused := map[string]uint64{}
	// state.reason can arrive before or after state.state, and its number
	// means something different under each state, so both are read first.
	states := map[string][2]uint64{}
	current := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if name, ok := strings.CutPrefix(line, "Domain: "); ok {
			current = strings.Trim(name, "'\"")
			domains[current] = VirtualMachine{Name: current, State: "unknown"}
			continue
		}
		if current == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vm := domains[current]
		number, _ := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		switch {
		case key == "state.state":
			pair := states[current]
			pair[0] = number
			states[current] = pair
			vm.State = domainState(number)
		case key == "state.reason":
			pair := states[current]
			pair[1] = number
			states[current] = pair
		case key == "cpu.time":
			// Nanoseconds of host CPU burnt on this guest since it started.
			vm.CPUTimeNanos = number
		case key == "vcpu.current":
			vm.VCPUs = int(number)
		case key == "balloon.current":
			// KiB the host has assigned to the guest.
			vm.MemoryBytes = number * 1024
		case key == "balloon.unused":
			// What the guest says it is not using. Guest usage is the
			// assignment less this, and libvirt reports it only when the guest
			// runs a balloon driver.
			unused[current] = number * 1024
		case key == "balloon.rss":
			// The emulator's resident size on the host, not the guest's memory
			// use: it includes the emulator and routinely exceeds the memory
			// the guest was given.
			vm.HostMemoryBytes = number * 1024
		case strings.HasPrefix(key, "block.") && strings.HasSuffix(key, ".rd.bytes"):
			vm.DiskReadBytes += number
		case strings.HasPrefix(key, "block.") && strings.HasSuffix(key, ".wr.bytes"):
			vm.DiskWriteBytes += number
		case strings.HasPrefix(key, "net.") && strings.HasSuffix(key, ".rx.bytes"):
			vm.NetworkRxBytes += number
		case strings.HasPrefix(key, "net.") && strings.HasSuffix(key, ".tx.bytes"):
			vm.NetworkTxBytes += number
		}
		domains[current] = vm
	}
	for name, pair := range states {
		vm := domains[name]
		vm.StateReason = domainStateReason(pair[0], pair[1])
		domains[name] = vm
	}
	for name, free := range unused {
		vm := domains[name]
		if vm.MemoryBytes > free {
			vm.MemoryUsedBytes = vm.MemoryBytes - free
			domains[name] = vm
		}
	}
	return domains
}

// domainState maps libvirt's numeric domain state (virDomainState).
func domainState(value uint64) string {
	switch value {
	case 1:
		return "running"
	case 2:
		return "blocked"
	case 3:
		return "paused"
	case 4:
		return "shutting down"
	case 5:
		return "shut off"
	case 6:
		return "crashed"
	case 7:
		return "suspended"
	default:
		return "unknown"
	}
}

// domainStateReasons are libvirt's reason codes, one list per state, in the
// order of its virDomain<State>Reason enums and named after them. The reason is
// what tells a guest an operator or its owner stopped (shut off, shutdown or
// destroyed) from one the host stopped (shut off, crashed; paused, ioerror).
var domainStateReasons = map[uint64][]string{
	1: {"unknown", "booted", "migrated", "restored", "from_snapshot", "unpaused", "migration_canceled", "save_canceled", "wakeup", "crashed", "postcopy", "postcopy_failed"},
	2: {"unknown"},
	3: {"unknown", "user", "migration", "save", "dump", "ioerror", "watchdog", "from_snapshot", "shutting_down", "snapshot", "crashed", "starting_up", "postcopy", "postcopy_failed", "api_error"},
	4: {"unknown", "user"},
	5: {"unknown", "shutdown", "destroyed", "crashed", "migrated", "saved", "failed", "from_snapshot", "daemon"},
	6: {"unknown", "panicked"},
	7: {"unknown"},
}

// domainStateReason names a state's reason code. A code newer than this list
// is unknown rather than a guess.
func domainStateReason(state, reason uint64) string {
	names := domainStateReasons[state]
	if reason < uint64(len(names)) {
		return names[reason]
	}
	return "unknown"
}
