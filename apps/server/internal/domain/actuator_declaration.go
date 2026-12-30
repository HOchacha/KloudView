package domain

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// What a host's privileged helper is allowed to do, as the host itself says.
//
// The actuator's own declaration, `/etc/kloudview/actions.json`, is the whole
// of what may happen to a host: see docs/actuator.md. Neither this server nor
// the agent can read that file or write it. What reaches here is what the
// actuator tells the agent about it -- which units may be acted on with which
// verbs, and the names of the declared clusters and addresses -- and never a
// path, a port, a system identifier or an address.
//
// It is reported so that a failover plan can say, before the night it matters,
// that the promote it would send is not something this host allows. The
// alternative is a plan whose first privileged step is refused on the host,
// which is the one time an operator cannot do anything about it.

// ActuatorVerb is one thing a declaration allows on one unit.
const (
	ActuatorVerbRestart = "restart"
	ActuatorVerbStart   = "start"
	ActuatorVerbFence   = "fence"
)

// ActuatorService is one declared unit and what it allows.
type ActuatorService struct {
	Unit  string   `json:"unit"`
	Verbs []string `json:"verbs"`
	// Hold is which of the two holds a fence of this unit would get, or empty
	// where the unit does not allow a fence. CannotHold says the unit cannot
	// be held at all, with Reason why and Remedy what would fix it -- which is
	// what `kloudview-actuator actuator check` prints, found at install time
	// rather than during a recovery.
	Hold       string `json:"hold,omitempty"`
	CannotHold bool   `json:"cannotHold,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Remedy     string `json:"remedy,omitempty"`
	// Held is whether this actuator is holding the unit stopped right now.
	Held bool `json:"held,omitempty"`
}

// Allows reports whether this unit allows one verb.
func (s ActuatorService) Allows(verb string) bool { return slices.Contains(s.Verbs, verb) }

// ActuatorDeclaration is one host's answer, as of one reading.
type ActuatorDeclaration struct {
	NodeID string `json:"nodeId"`
	// State is the declaration's own state: read, missing, unsafe-permissions,
	// malformed or too-large. Only "read" allows anything, and the other four
	// each say something different to whoever has to fix it.
	State string `json:"state"`
	// Reason is why, where the state is not read.
	Reason string `json:"reason,omitempty"`
	// Digest is the declaration file's SHA-256, as a 16-digit prefix, so a
	// reader can see that a host's declaration changed without the file
	// leaving the host.
	Digest    string            `json:"digest,omitempty"`
	Services  []ActuatorService `json:"services"`
	Clusters  []string          `json:"clusters"`
	Addresses []string          `json:"addresses"`
	// Drills are the names of the restore drills the file declares. A drill is
	// started by name -- drill.start carries one -- so this is the same kind of
	// fact as a cluster or an address, and it is here for the same reason: a
	// drill procedure that names a drill this host does not declare should say
	// so on the plan page, not on the host at the one moment nobody can do
	// anything about it.
	Drills     []string  `json:"drills"`
	ObservedAt time.Time `json:"observedAt"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// ActuatorDeclarationStates are every value State takes. They are the
// actuator's own five words, so a reader of this report and a reader of
// `actuator check` on the host see the same answer.
var ActuatorDeclarationStates = []string{"read", "missing", "unsafe-permissions", "malformed", "too-large"}

// ActuatorDeclarationRead is the one state that allows anything.
const ActuatorDeclarationRead = "read"

// Service finds one declared unit by name.
func (d ActuatorDeclaration) Service(unit string) (ActuatorService, bool) {
	for _, service := range d.Services {
		if service.Unit == unit {
			return service, true
		}
	}
	return ActuatorService{}, false
}

// HasCluster reports whether a cluster of this name is declared.
func (d ActuatorDeclaration) HasCluster(name string) bool { return slices.Contains(d.Clusters, name) }

// HasAddress reports whether an address of this name is declared.
func (d ActuatorDeclaration) HasAddress(name string) bool { return slices.Contains(d.Addresses, name) }

// HasDrill reports whether a restore drill of this name is declared.
func (d ActuatorDeclaration) HasDrill(name string) bool { return slices.Contains(d.Drills, name) }

// Allows is why this host would refuse one typed action, empty where it would
// allow it. The name is the declared entry the action would act on: a unit, a
// cluster or an address.
//
// It answers from what the host said, so a host that has not reported is
// "nobody has said" and not "no". That difference is the point: unknown is not
// a refusal, and a plan that read it as one would tell an operator to change a
// file that is already right.
func (d ActuatorDeclaration) Allows(action, name string) string {
	if d.State != ActuatorDeclarationRead {
		return fmt.Sprintf("this host's declaration is %s, so it allows nothing. %s", d.State, d.Reason)
	}
	switch action {
	case "service.restart", "service.start", "service.fence", "service.unfence":
		verb := map[string]string{
			"service.restart": ActuatorVerbRestart, "service.start": ActuatorVerbStart,
			"service.fence": ActuatorVerbFence, "service.unfence": ActuatorVerbFence,
		}[action]
		service, ok := d.Service(name)
		if !ok {
			return fmt.Sprintf("%s does not name %s, so no verb on it is allowed. Add an entry for it to "+
				"/etc/kloudview/actions.json on that host", declarationPath, name)
		}
		if !service.Allows(verb) {
			return fmt.Sprintf("%s names %s and does not allow %s on it. Add %q: true to its entry in %s on that host",
				declarationPath, name, verb, verb, declarationPath)
		}
		if verb == ActuatorVerbFence && service.CannotHold {
			return fmt.Sprintf("%s cannot be held stopped on this host: %s. %s", name, service.Reason, service.Remedy)
		}
		return ""
	case "postgres.promote":
		if !d.HasCluster(name) {
			return fmt.Sprintf("%s names no cluster called %s, so this host will not promote it. Add it, with its "+
				"own system identifier, to %s on that host", declarationPath, name, declarationPath)
		}
		return ""
	case "vip.add", "vip.remove":
		if !d.HasAddress(name) {
			return fmt.Sprintf("%s names no address called %s, so this host will not move it. Add it, with its "+
				"address and interface, to %s on that host", declarationPath, name, declarationPath)
		}
		return ""
	case "drill.start", "drill.status", "drill.release":
		if !d.HasDrill(name) {
			return fmt.Sprintf("%s names no drill called %s, so this host will not run it. Add it, with the cluster "+
				"it restores into, to %s on that host", declarationPath, name, declarationPath)
		}
		return ""
	default:
		return ""
	}
}

// declarationPath is the one path the actuator reads, named once so every
// message about it says the same thing.
const declarationPath = "/etc/kloudview/actions.json"

// ActuatorDeclarationPath is that path, for the API reference and the console.
func ActuatorDeclarationPath() string { return declarationPath }

// CheckActuatorDeclaration refuses a report this server would not store.
func CheckActuatorDeclaration(declaration ActuatorDeclaration) error {
	if !slices.Contains(ActuatorDeclarationStates, declaration.State) {
		return fmt.Errorf("state is one of %v", ActuatorDeclarationStates)
	}
	if len(declaration.Services) > MaxActuatorEntries || len(declaration.Clusters) > MaxActuatorEntries ||
		len(declaration.Addresses) > MaxActuatorEntries || len(declaration.Drills) > MaxActuatorEntries {
		return fmt.Errorf("a host declares at most %d of each kind", MaxActuatorEntries)
	}
	names := map[string]bool{}
	for _, service := range declaration.Services {
		if service.Unit == "" {
			return fmt.Errorf("a declared service has no unit name")
		}
		if names[service.Unit] {
			return fmt.Errorf("%s is named twice", service.Unit)
		}
		names[service.Unit] = true
		for _, verb := range service.Verbs {
			if verb != ActuatorVerbRestart && verb != ActuatorVerbStart && verb != ActuatorVerbFence {
				return fmt.Errorf("%s is not a verb a declaration grants", verb)
			}
		}
	}
	sort.Strings(declaration.Clusters)
	sort.Strings(declaration.Addresses)
	sort.Strings(declaration.Drills)
	return nil
}

// MaxActuatorEntries is the actuator's own ceiling, which docs/actuator.md
// states: a host declares a handful, not a fleet's worth.
const MaxActuatorEntries = 64
