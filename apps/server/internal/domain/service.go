package domain

import "time"

// ServiceKind is what a reported service is. A service with no kind at all is
// a unit: every service an agent older than service discovery reported came
// from systemctl list-units.
type ServiceKind string

const (
	ServiceUnit      ServiceKind = "unit"
	ServiceContainer ServiceKind = "container"
)

// ObserveServiceKind reads the kind an inventory row carries.
func ObserveServiceKind(kind string) ServiceKind {
	if ServiceKind(kind) == ServiceContainer {
		return ServiceContainer
	}
	return ServiceUnit
}

// StatefulCandidate is whether a service holds data that a recovery would have
// to bring with it. It has three values and never two: an agent older than
// service discovery reports no data paths at all, and answering "no" for it
// would tell an operator this node holds nothing to protect.
type StatefulCandidate string

const (
	StatefulYes StatefulCandidate = "yes"
	StatefulNo  StatefulCandidate = "no"
	// StatefulUnknown is a service nothing could be read of. Like
	// watchUnknown it is not a verdict: it says the question is open.
	StatefulUnknown StatefulCandidate = "unknown"
)

// Valid reports whether the verdict is one of the three. An operator's
// correction may be empty, which is no correction; see ServiceDecision.
func (c StatefulCandidate) Valid() bool {
	switch c {
	case StatefulYes, StatefulNo, StatefulUnknown:
		return true
	}
	return false
}

// ServicePath is one path a service writes or reads, with the signal that
// found it. The signal travels with the path because "this is a data
// directory" is a guess, and an operator confirming it needs to see what the
// guess rests on. The vocabulary is serviceDataSignals and
// serviceConfigSignals in docs/contracts/agent-server.json.
type ServicePath struct {
	Path   string `json:"path"`
	Signal string `json:"signal"`
}

// Health check types an operator may choose for a service: what a recovery
// would wait for before calling the service back. Nothing probes any of them
// in this phase; each is a declaration recorded now and acted on later.
const (
	// HealthCheckNone is a service nobody has chosen a check for.
	HealthCheckNone = "none"
	// HealthCheckUnitActive waits for the unit to be active.
	HealthCheckUnitActive = "unit-active"
	// HealthCheckListenPort waits for a port to answer.
	HealthCheckListenPort = "listen-port"
	// HealthCheckHTTP waits for the service to answer over HTTP.
	HealthCheckHTTP = "http"
)

// ServiceHealthCheck is the check an operator chose for one service. Port is
// which port the check reads, and is kept for an http check too: a recovery
// waiting on HTTP has to know where to ask.
type ServiceHealthCheck struct {
	Type string `json:"type"`
	Port int    `json:"port"`
}

// ValidHealthCheckType reports whether the type is one a decision may carry.
func ValidHealthCheckType(check string) bool {
	switch check {
	case HealthCheckNone, HealthCheckUnitActive, HealthCheckListenPort, HealthCheckHTTP:
		return true
	}
	return false
}

// EffectiveType is the check of a decision stored before a type was written,
// or of a service nobody has chosen one for: none, which waits for nothing.
func (c ServiceHealthCheck) EffectiveType() string {
	if c.Type == "" {
		return HealthCheckNone
	}
	return c.Type
}

// ServiceDecision is what an operator said about one service on one node. It
// holds only what an agent can never report: that a person looked at this
// service, what they corrected, the check they chose, and since when the
// service has been there. Every discovered fact is read from the node's
// latest inventory and is never copied here, so a new agent report cannot
// overwrite what an operator confirmed.
type ServiceDecision struct {
	NodeID  string `json:"nodeId"`
	Service string `json:"service"`
	// Kind is recorded at confirmation time, as RunbookExecution records the
	// name of the runbook it ran: a decision outlives the service it is
	// about, and once the service is gone nothing can say what it was.
	Kind ServiceKind `json:"kind,omitempty"`
	// Stateful is the operator's correction of the derived verdict. Empty
	// means they accepted what was derived rather than that they said "no".
	Stateful StatefulCandidate `json:"stateful,omitempty"`
	// DataPaths are the paths the operator says must be protected. They
	// correct the discovered list rather than replacing it: the discovered
	// paths keep their signals and stay readable beside these.
	DataPaths   []string           `json:"dataPaths,omitempty"`
	HealthCheck ServiceHealthCheck `json:"healthCheck,omitzero"`
	Note        string             `json:"note,omitempty"`
	ConfirmedBy string             `json:"confirmedBy"`
	ConfirmedAt time.Time          `json:"confirmedAt"`
	// FirstSeenAt is the inventory that listed the service when it was first
	// confirmed, LastSeenAt the latest one that listed it. A confirmed
	// service the current inventory does not list is reported missing rather
	// than deleted: an operator's decision outlives the service going away.
	FirstSeenAt time.Time `json:"firstSeenAt"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
}

// ServiceDecisionKey names one node's decision about one service. A unit name
// and a container name both come from the host and carry no "|".
func ServiceDecisionKey(nodeID, service string) string { return nodeID + "|" + service }

// ServiceRuntime is what systemd said about one unit beyond the four columns
// list-units prints: whether the last run ended in a failure, how many times
// systemd has restarted it, since when it has been up or down, and whether the
// unit file is enabled. It is grouped rather than spread over five fields
// because the five are one answer to one question -- what does systemd record
// about this unit -- and because a reader has to be able to see at a glance
// that none of them was reported for a container.
//
// Every value a node may simply not have said is a pointer or an empty string.
// A count nobody sent is not a count of zero, and a service that has been
// restarted zero times and one systemd would not say must stay tellable apart:
// an operator reading "0 restarts" would otherwise be reading silence.
type ServiceRuntime struct {
	// Reported is true when the node said any of the five. False for a
	// container row, which carries none of them, for an agent older than this
	// contract, and for a unit outside the agent's describe filter. A
	// diagnosis on such a service rests on fewer facts and says so.
	Reported bool `json:"reported"`
	// Restarts is NRestarts: how many times systemd has restarted the unit
	// since it last started cleanly. Nil when systemd did not say.
	Restarts *int `json:"restarts,omitempty"`
	// Result is what systemd recorded for the last run, from the closed
	// vocabulary in serviceResults. Empty when nothing was reported, which is
	// not the same as success.
	Result string `json:"result,omitempty"`
	// ActiveEnterAt and InactiveEnterAt are on the node's own clock. Nothing
	// compares them with the server's to decide anything; they are shown and
	// labelled as the node's. Nil is very common: systemd reports no time for
	// a unit that has never been in that state, and releases the state of a
	// stopped unit nothing references.
	ActiveEnterAt   *time.Time `json:"activeEnterAt,omitempty"`
	InactiveEnterAt *time.Time `json:"inactiveEnterAt,omitempty"`
	// UnitFileState is enabled, disabled, masked, static and the rest. It is
	// evidence an operator reads and never a rule driver: a unit with no
	// [Install] section reports static whatever it is doing, and a running
	// service can report disabled.
	UnitFileState string `json:"unitFileState,omitempty"`
}

// NodeService is one service on a node as the API returns it: what the latest
// inventory discovered, what an operator decided, and the candidate verdict
// derived from the data paths. The discovered and the decided are separate
// fields throughout, so neither can be read as the other.
type NodeService struct {
	Name        string       `json:"name"`
	Kind        ServiceKind  `json:"kind"`
	State       ServiceState `json:"state"`
	Sub         string       `json:"sub"`
	ContainerID string       `json:"containerId"`
	Image       string       `json:"image"`
	// StatefulCandidate and StatefulReason are derived from DataPaths on
	// every read and are never stored, so there is one source of truth for
	// "this service holds data".
	StatefulCandidate StatefulCandidate `json:"statefulCandidate"`
	StatefulReason    string            `json:"statefulReason"`
	// Database is the database program the agent found running under this
	// service, from serviceDatabasePrograms in the contract, and is empty where
	// none runs. DatabaseDataUnknown is one whose data directory nothing found:
	// the packages start mysqld, mariadbd and redis-server from their own
	// config file with no path in argv. It is derived beside the verdict rather
	// than stored, and it is why that verdict is yes with paths that are not
	// the data: a service running a database holds data wherever that data is,
	// and the operator is the one who can say where.
	Database            string `json:"database"`
	DatabaseDataUnknown bool   `json:"databaseDataUnknown"`
	// Runtime is what systemd records about the unit. Empty for a container
	// and for an agent that does not report it.
	Runtime     ServiceRuntime `json:"runtime"`
	DataPaths   []ServicePath  `json:"dataPaths"`
	ConfigPaths []ServicePath  `json:"configPaths"`
	DependsOn   []string       `json:"dependsOn"`
	NeedsMounts []string       `json:"needsMounts"`
	ListenPort  int            `json:"listenPort"`
	// Unreadable says why detail is missing, from serviceUnreadableReasons:
	// "properties" or "mounts". It reads as unreadable, never as absent.
	Unreadable string `json:"unreadable"`
	Truncated  bool   `json:"truncated"`
	// The operator's own fields. Confirmed is false and the rest are empty
	// until somebody has looked at this service.
	Confirmed         bool               `json:"confirmed"`
	ConfirmedAt       *time.Time         `json:"confirmedAt"`
	ConfirmedBy       string             `json:"confirmedBy"`
	OperatorStateful  StatefulCandidate  `json:"operatorStateful"`
	OperatorDataPaths []string           `json:"operatorDataPaths"`
	OperatorNote      string             `json:"operatorNote"`
	HealthCheck       ServiceHealthCheck `json:"healthCheck"`
	// Missing is a confirmed service the current inventory does not list. It
	// is never true while the list is unknown: a node whose agent has gone
	// quiet says nothing about what runs on it now.
	Missing     bool       `json:"missing"`
	FirstSeenAt *time.Time `json:"firstSeenAt"`
	LastSeenAt  *time.Time `json:"lastSeenAt"`
}
