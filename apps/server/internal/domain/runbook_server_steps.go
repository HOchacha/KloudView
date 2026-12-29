package domain

import (
	"fmt"
	"sort"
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
)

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
	}
	return nil
}
