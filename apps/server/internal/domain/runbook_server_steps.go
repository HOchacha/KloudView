package domain

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
)

// The steps the KloudView server carries out itself.
//
// Every other step in a procedure is work on a host: the engine sends it to
// that host's agent and the agent answers. A server step is work this server
// does from outside the failed host, which is the only work there is when the
// host does not answer. RunStepServer has been the reserved kind for it since
// the engine was written; this is its vocabulary.
//
// The names are kept out of RunbookStep's own file and off its struct: a server
// step names what it does in the step's existing operation field, and its
// arguments go in the existing parameters. That is not only to avoid a conflict
// with work going on beside this -- it is also one fewer field for a procedure
// to be half-written in, and it means every check that already runs over a
// step's parameters runs over these too.

// ServerStepSpec is one thing this server can be asked to do in a procedure.
type ServerStepSpec struct {
	// Name is what a procedure writes in its operation field.
	Name string
	// Summary is what the step does, in the words a console shows.
	Summary string
	// Parameters are the arguments it takes, by name, and whether each is
	// required. A parameter not named here cannot be stored.
	Parameters map[string]bool
	// Unknowable marks a step whose outcome can come back neither done nor
	// failed but unknown. The engine never repeats one of those: a person is
	// asked. Every step that changes something outside this server is one.
	Unknowable bool
}

// Server step names. They are deliberately unlike the agent action names a
// host carries out, so that reading a procedure tells you which side of the
// wire a step happens on.
const (
	// ServerStepPowerFence cuts the target's power through its management
	// controller and says whether that is proven.
	ServerStepPowerFence = "power.fence"
	// ServerStepFenceAttested waits for two people to say the target is off or
	// isolated. It is the answer when the power cannot be cut or cutting it
	// proved nothing, and what it concludes is attested, never proven.
	ServerStepFenceAttested = "fence.attested"
	// ServerStepEvidenceRecheck reads the declaration's evidence again and
	// stops the run where it no longer says what it said when somebody
	// approved. A declaration is approved minutes before a run starts, and in
	// those minutes a standby can lose its upstream or a member can come back.
	ServerStepEvidenceRecheck = "evidence.recheck"
	// ServerStepStandbyPosition is the last look at how far the recovery
	// side's standby has got, after the fence and before the promote. It is
	// where the recovery point stops being a forecast and becomes a figure, so
	// a standby further behind than the group's recovery point objective stops
	// the run and asks a person rather than being promoted quietly.
	ServerStepStandbyPosition = "standby.position"
	// ServerStepTrafficSwitch moves the group's traffic, by whatever its
	// traffic settings name. Its outcome is often unknown while customers may
	// still hold the old address, and unknown is never read as a failure and
	// never sent a second time.
	ServerStepTrafficSwitch = "traffic.switch"
	// ServerStepServiceProve asks the group's service checks, from outside
	// every host, whether the service answers and whether it accepts writes.
	// A listening socket the node reported about itself was never that.
	ServerStepServiceProve = "service.prove"
)

// GroupServerSteps are the server steps that are about a protection group
// rather than about one node. A run that carries one and names no group is
// refused before it starts: there would be nothing for the step to read.
func GroupServerSteps() []string {
	return []string{ServerStepEvidenceRecheck, ServerStepStandbyPosition, ServerStepTrafficSwitch, ServerStepServiceProve}
}

// GroupServerStep reports whether a server step is about a group.
func GroupServerStep(name string) bool { return slices.Contains(GroupServerSteps(), name) }

// serverSteps is the whole list. A procedure naming anything else cannot be
// stored, so no procedure, import or API caller can reach a part of this
// server that was not written to be reached this way.
var serverSteps = map[string]ServerStepSpec{
	ServerStepPowerFence: {
		Name:    ServerStepPowerFence,
		Summary: "cut this server's power through its management controller, and prove it is off",
		// A fence is about the run's own target, read twice, by this server.
		// There is nothing for a procedure to parameterise, and an address or a
		// credential name here would be a second place for them to live.
		Parameters: map[string]bool{},
		Unknowable: true,
	},
	ServerStepFenceAttested: {
		Name:    ServerStepFenceAttested,
		Summary: "wait for two people to say this server is off or isolated, and record it as attested and not proven",
		Parameters: map[string]bool{
			// A procedure may insist that the two people say the power is off
			// rather than that the server is merely cut off from its storage
			// and network. Where it does not, either answer counts.
			"state": false,
		},
		Unknowable: true,
	},
	ServerStepEvidenceRecheck: {
		Name:    ServerStepEvidenceRecheck,
		Summary: "read the declaration's evidence again, and stop if it no longer says what it said when this was approved",
		// What to read is the run's declaration. A procedure naming a group or
		// a declaration of its own would be a second place for them to live,
		// and a second place for them to be wrong.
		Parameters: map[string]bool{},
		// A reading nobody could take is unknown, not false: a report that has
		// not arrived says nothing about whether the evidence changed.
		Unknowable: true,
	},
	ServerStepStandbyPosition: {
		Name:    ServerStepStandbyPosition,
		Summary: "read how far behind the recovery side's standby is, and stop if it is further behind than the group's recovery point allows",
		Parameters: map[string]bool{
			// A procedure may hold the standby to a tighter figure than the
			// group's own recovery point objective. Where it does not, the
			// group's figure is what it is held to, and where the group has
			// none, any distance stops the run and asks a person.
			"maxBehindSeconds": false,
		},
		Unknowable: true,
	},
	ServerStepTrafficSwitch: {
		Name:       ServerStepTrafficSwitch,
		Summary:    "move this group's traffic to the recovery side, by DNS or by webhook, as its traffic settings say",
		Parameters: map[string]bool{},
		Unknowable: true,
	},
	ServerStepServiceProve: {
		Name:    ServerStepServiceProve,
		Summary: "ask this group's services from outside whether they answer, and whether they accept writes",
		Parameters: map[string]bool{
			// One check by name, for a procedure that proves one service at a
			// time. Empty asks every check the group's recovery side has.
			"check": false,
		},
		Unknowable: true,
	},
}

// ServerStep is the specification of one server step, if it is one.
func ServerStep(name string) (ServerStepSpec, bool) {
	spec, ok := serverSteps[name]
	return spec, ok
}

// ServerSteps is every server step, in a fixed order, for a console and for
// the API documentation.
func ServerSteps() []string {
	names := make([]string, 0, len(serverSteps))
	for name := range serverSteps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ValidateServerStep answers for a server step as it would be stored. It is
// the whole of what can be checked without a controller in front of it, and it
// is checked when the procedure is written rather than when a recovery runs
// it, because a procedure with a mistake in it is found on the day it is
// needed otherwise.
func ValidateServerStep(step RunbookStep) error {
	spec, ok := ServerStep(step.Operation)
	if !ok {
		if step.Operation == "" {
			return fmt.Errorf("a server step says what this server is to do, in its operation field: one of %v", ServerSteps())
		}
		return fmt.Errorf("%q is not something this server does; a server step is one of %v", step.Operation, ServerSteps())
	}
	for name, value := range step.Parameters {
		if _, known := spec.Parameters[name]; !known {
			return fmt.Errorf("%s does not take a %q", spec.Name, name)
		}
		if err := validateServerStepValue(spec.Name, name, value); err != nil {
			return err
		}
	}
	for name, required := range spec.Parameters {
		if !required {
			continue
		}
		if _, ok := step.Parameters[name]; !ok {
			return fmt.Errorf("%s needs a %s", spec.Name, name)
		}
	}
	return nil
}

// validateServerStepValue holds each parameter to the closed list it comes
// from, so a value nobody checked can never reach a controller or a record.
func validateServerStepValue(step, name, value string) error {
	switch {
	case step == ServerStepFenceAttested && name == "state":
		if !AttestStateAllowed(value) {
			return fmt.Errorf("%s's state is %q or %q", ServerStepFenceAttested, AttestStateOff, AttestStateIsolated)
		}
	case step == ServerStepStandbyPosition && name == "maxBehindSeconds":
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds < 0 || seconds > StandbyPositionMaxBehindLimit {
			return fmt.Errorf("%s's maxBehindSeconds is a whole number of seconds between 0 and %d",
				ServerStepStandbyPosition, StandbyPositionMaxBehindLimit)
		}
	case step == ServerStepServiceProve && name == "check":
		if err := validateIdentifier("a service check", value); err != nil {
			return err
		}
	}
	return nil
}

// StandbyPositionMaxBehindLimit bounds what a procedure may ask of a standby's
// position. A day is far looser than any recovery point objective this product
// has seen, and a figure beyond it is a mistake rather than a policy.
const StandbyPositionMaxBehindLimit = 86400

// validateIdentifier holds a parameter that names another record to the shape
// an id in this product has, so a value nobody checked never reaches a lookup.
func validateIdentifier(what, value string) error {
	if value == "" {
		return fmt.Errorf("%s is named by its id", what)
	}
	if len(value) > 128 {
		return fmt.Errorf("%s's id is longer than 128 characters", what)
	}
	for _, letter := range value {
		switch {
		case letter >= 'a' && letter <= 'z', letter >= 'A' && letter <= 'Z',
			letter >= '0' && letter <= '9', letter == '-', letter == '_':
		default:
			return fmt.Errorf("%s's id holds %q, which an id does not", what, string(letter))
		}
	}
	return nil
}
