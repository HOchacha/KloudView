package actuator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Protocol is the version of the request and answer this build speaks. The
// agent binary and the root-owned copy that serves as the actuator are updated
// separately -- the agent may replace itself, the actuator never does -- so a
// request names the version it was written against and a mismatch is refused
// with the fix rather than half-understood.
const Protocol = 1

// SocketPath is where the actuator listens. systemd creates it from the socket
// unit, root-owned and group kloudview, so the agent account can connect to it
// and cannot change who else may. It is a constant for the same reason the
// declaration path is: a socket path the agent could choose is a socket the
// agent could stand up itself.
const SocketPath = "/run/kloudview-actuator.sock"

// MaxRequestBytes bounds one request. A privileged reader stops at a bound.
const MaxRequestBytes = 8 << 10

// The actions the actuator carries out. Each is a verb a recovery needs and
// nothing more: there is no action that takes a command, a script, a path or
// an address, so there is nothing a caller could put in one.
const (
	ActionServiceRestart  = "service.restart"
	ActionServiceStart    = "service.start"
	ActionServiceFence    = "service.fence"
	ActionServiceUnfence  = "service.unfence"
	ActionPostgresPromote = "postgres.promote"
	ActionVIPAdd          = "vip.add"
	ActionVIPRemove       = "vip.remove"
	// A restore drill is three actions and not one, because a restore of a
	// real database takes minutes to hours. An action that held the host's one
	// lock for that long would refuse every other action on the host, an
	// unfence included, and a request that waited that long would outlive
	// every deadline between here and the server. So drill.start refuses
	// everything it can, starts the drill and answers; drill.status is read
	// from the record and touches nothing; and drill.release ends a drill and
	// removes what it restored.
	ActionDrillStart   = "drill.start"
	ActionDrillStatus  = "drill.status"
	ActionDrillRelease = "drill.release"
)

// ActionDeclarationRead is the one request that changes nothing: it answers
// with what the declaration allows, in declared names only.
//
// It is deliberately not one of the actions above and not in ActionParameters.
// Those are the operations the server dispatches as procedure steps, each with
// an idempotency key and a record; nothing dispatches a read, it carries no
// key, and an engine that could send it would be sending a step that does
// nothing. A build too old to know it refuses it by name, which is how the
// agent tells "this helper has not said" from "this host allows nothing".
const ActionDeclarationRead = "declaration.read"

// How a request ended.
//
// refused and failed are kept apart because they ask different things of the
// reader. refused means the actuator did not touch the host: the declaration
// does not allow it, a parameter did not pass, or a precondition said this is
// the wrong host. failed means it tried and the host did not end up where the
// action says it should. unknown means a previous attempt under this key was
// recorded as started and never finished, so nobody can say whether the host
// was changed, and it has not been tried again.
const (
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusRefused   = "refused"
	StatusUnknown   = "unknown"
)

// Statuses is every status an answer may carry.
func Statuses() []string {
	return []string{StatusSucceeded, StatusFailed, StatusRefused, StatusUnknown}
}

// Request is one typed action. Parameters is the action's own object and is
// decoded against that action's type with unknown keys refused, so a key the
// action does not have cannot travel inside a request that otherwise passes.
//
// Key is the engine's idempotency key for the step. It is required for every
// action: the actuator records a start under it before the host is touched,
// and that record is what keeps a redelivery from doing the thing twice.
type Request struct {
	Protocol   int             `json:"protocol"`
	Action     string          `json:"action"`
	Key        string          `json:"key"`
	RunID      string          `json:"runId"`
	StepID     string          `json:"stepId"`
	Parameters json.RawMessage `json:"parameters"`
}

// Response is what one request is answered with. Facts is what the actuator
// read on the host after the action, so a caller is told what is true rather
// than only that a command exited zero. Reason says why a refusal or a failure
// happened and never carries anything from the declaration a caller may not
// read.
type Response struct {
	Protocol int               `json:"protocol"`
	Status   string            `json:"status"`
	Outcome  string            `json:"outcome,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	Repeat   bool              `json:"repeat,omitempty"`
	Facts    map[string]string `json:"facts,omitempty"`
	// Declared answers ActionDeclarationRead and nothing else. It is a field of
	// its own rather than more Facts because what it carries is a list of
	// declared entries, and because everything in it is redacted by one rule
	// that is easier to hold to over a type than over a string map.
	Declared *Summary `json:"declared,omitempty"`
}

// ServiceParameters is what every service action takes: a unit the declaration
// already names, and nothing else.
type ServiceParameters struct {
	Unit string `json:"unit"`
}

// PromoteParameters is what a promote takes. Cluster names a declared entry.
// SystemIdentifier is the cluster the caller believes it is promoting, checked
// against what the cluster says about itself; MinReceiveLSN is an optional
// floor on how far the standby has received.
type PromoteParameters struct {
	Cluster          string `json:"cluster"`
	SystemIdentifier string `json:"systemIdentifier"`
	MinReceiveLSN    string `json:"minReceiveLsn"`
}

// Drill parameters live in drill_run.go beside the action itself.

// VIPParameters names a declared address. The address and the interface are in
// the declaration and never in the request.
type VIPParameters struct {
	VIP string `json:"vip"`
}

// ActionParameters is every parameter key each action takes. It is the agent's
// and the actuator's copy of what the server will send, and the contract test
// holds all three to the same list.
var ActionParameters = map[string][]string{
	ActionServiceRestart:  {"unit"},
	ActionServiceStart:    {"unit"},
	ActionServiceFence:    {"unit"},
	ActionServiceUnfence:  {"unit"},
	ActionPostgresPromote: {"cluster", "systemIdentifier", "minReceiveLsn"},
	ActionVIPAdd:          {"vip"},
	ActionVIPRemove:       {"vip"},
	ActionDrillStart:      {"drill", "systemIdentifier"},
	ActionDrillStatus:     {"drill"},
	ActionDrillRelease:    {"drill"},
}

// actionUndo pairs each action with the one that undoes it. A promote has no
// entry: demoting a cluster that has accepted writes is not an undo, it is a
// second decision with its own data loss, and a procedure that offered one
// would be offering something this product cannot do safely. A restart and a
// start have none either: there is no state to put back.
//
// A drill has one: starting it is undone by releasing it, which stops what it
// started and removes what it restored. That is a real undo and not a second
// decision, because a drill restores into a directory nothing else uses.
var actionUndo = map[string]string{
	ActionDrillStart:     ActionDrillRelease,
	ActionServiceFence:   ActionServiceUnfence,
	ActionServiceUnfence: ActionServiceFence,
	ActionVIPAdd:         ActionVIPRemove,
	ActionVIPRemove:      ActionVIPAdd,
}

// Actions lists every action the actuator carries out, in a stable order.
func Actions() []string {
	names := make([]string, 0, len(ActionParameters))
	for name := range ActionParameters {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// ActionKnown reports whether an action is one this build carries out.
func ActionKnown(action string) bool {
	_, ok := ActionParameters[action]
	return ok
}

// ActionUndo is the action that undoes this one, and false when there is no
// safe one.
func ActionUndo(action string) (string, bool) {
	undo, ok := actionUndo[action]
	return undo, ok
}

// Refusal is an error the actuator raises when it did not touch the host. It
// is a type and not a string so the one thing a caller must be able to tell
// apart -- nothing happened -- cannot be lost in formatting.
type Refusal struct{ Reason string }

func (r Refusal) Error() string { return r.Reason }

// refuse builds a Refusal from a format, for the many places that raise one.
func refuse(format string, args ...any) error {
	return Refusal{Reason: fmt.Sprintf(format, args...)}
}

// decodeParameters reads an action's own parameter object, refusing any key the
// action does not take. Absent parameters read as an empty object, so an action
// that takes none needs no object at all.
func decodeParameters(raw json.RawMessage, into any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return refuse("the parameters are not the ones this action takes: %v", err)
	}
	if decoder.More() {
		return refuse("the parameters hold more than one object")
	}
	return nil
}
