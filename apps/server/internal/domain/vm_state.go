package domain

// VMState is what a libvirt guest was last seen doing, graded once so the
// resource list and the vm-state rule agree on it.
//
// Health answers "is this guest doing what it should": running and blocked
// are healthy; a guest that is paused, stopping, stopped or asleep is
// a warning; a crashed guest is critical.
//
// Fault answers the narrower question a vm-state rule alerts on: did the host
// stop this guest, rather than its owner or an operator. libvirt says so in the
// state's reason, so a guest shut off from inside (shutdown) or forced off
// (destroyed) is not a fault, while one shut off because QEMU died (crashed),
// failed to start (failed) or was killed by libvirtd (daemon) is, as is one
// paused because its disk stopped answering (ioerror), the NFS case. A reason
// of unknown -- an older agent, or a guest libvirtd has not run since it
// started -- is not a fault: it cannot be told from an owner's stop, and
// counting it would page for every guest left off after a host reboot.
type VMState struct {
	Health Health
	Fault  bool
}

// vmFaultReasons are, per state, the reasons that mean the host stopped the
// guest. The names are the agent's, after libvirt's reason enums.
var vmFaultReasons = map[string]map[string]bool{
	"paused":   {"ioerror": true, "watchdog": true, "crashed": true, "postcopy_failed": true, "api_error": true},
	"shut off": {"crashed": true, "failed": true, "daemon": true},
}

// ObserveVM grades a guest from the state and reason the agent reports. A
// state this does not know, "unknown" included, is healthy: the agent sends
// unknown when libvirt gave it a name list but no states, and a guest is not
// put on the attention list for what the agent could not read.
func ObserveVM(state, reason string) VMState {
	switch state {
	case "crashed":
		return VMState{Health: HealthCritical, Fault: true}
	case "paused", "shut off":
		if vmFaultReasons[state][reason] {
			return VMState{Health: HealthCritical, Fault: true}
		}
		return VMState{Health: HealthWarning}
	case "shutting down", "suspended":
		return VMState{Health: HealthWarning}
	default:
		return VMState{Health: HealthHealthy}
	}
}
