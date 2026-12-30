package domain

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Health string

const (
	HealthHealthy     Health = "healthy"
	HealthWarning     Health = "warning"
	HealthCritical    Health = "critical"
	HealthUnknown     Health = "unknown"
	HealthMaintenance Health = "maintenance"
)

type ResourceType string

const (
	ResourceNode       ResourceType = "node"
	ResourceHypervisor ResourceType = "hypervisor"
	ResourceVM         ResourceType = "vm"
	ResourceContainer  ResourceType = "container"
	ResourceProcess    ResourceType = "process"
)

type Resource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Alias is the name operators give a resource. Name is what its agent
	// reports and is rewritten with every inventory; the alias is never.
	Alias      string            `json:"alias,omitempty"`
	Type       ResourceType      `json:"type"`
	Health     Health            `json:"health"`
	AgentID    string            `json:"agentId,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
	// Lifecycle of agent-discovered children. LastSeenAt is the last inventory
	// that still listed it; TerminatedAt is set when one no longer does, so a
	// container that stopped is a record rather than a row that quietly ages.
	LastSeenAt   time.Time  `json:"lastSeenAt,omitzero"`
	TerminatedAt *time.Time `json:"terminatedAt,omitempty"`
}

// DisplayName is the alias when one is set, else the reported name.
func (r Resource) DisplayName() string {
	if r.Alias != "" {
		return r.Alias
	}
	return r.Name
}

type Relation struct {
	ID        string    `json:"id"`
	SourceID  string    `json:"sourceId"`
	TargetID  string    `json:"targetId"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"createdAt"`
}

type GroupMembership struct {
	ID         string    `json:"id"`
	GroupID    string    `json:"groupId"`
	ResourceID string    `json:"resourceId"`
	CreatedAt  time.Time `json:"createdAt"`
}

type Group struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Type        string            `json:"type"`
	ParentID    string            `json:"parentId,omitempty"`
	Path        string            `json:"path,omitempty"`
	Mode        string            `json:"mode,omitempty"`
	Selector    map[string]string `json:"selector,omitempty"`
	Description string            `json:"description,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

type Agent struct {
	ID       string `json:"id"`
	NodeID   string `json:"nodeId"`
	Hostname string `json:"hostname"`
	// MachineID is the id the host's own system keeps, which two machines
	// sharing a hostname do not share. Empty for a host whose system keeps
	// none, and for one enrolled before agents reported it.
	MachineID    string            `json:"machineId,omitempty"`
	Version      string            `json:"version"`
	Protocol     string            `json:"protocolVersion"`
	Status       string            `json:"status"`
	Capabilities []string          `json:"capabilities"`
	Labels       map[string]string `json:"labels,omitempty"`
	LastSeenAt   time.Time         `json:"lastSeenAt"`
	CreatedAt    time.Time         `json:"createdAt"`
	// When this agent first reported its current Version. A staged rollout
	// soaks the canary against this, so it must be the moment the version
	// changed, not the moment of the last heartbeat.
	VersionSince time.Time `json:"versionSince,omitzero"`
	// Runtime credential, stored as a hash. PreviousHash keeps the value the
	// agent held before a rotation and is cleared once the new one is used, so
	// an agent that fails to persist a rotation is never locked out.
	CredentialHash     string    `json:"-"`
	PreviousHash       string    `json:"-"`
	CredentialIssuedAt time.Time `json:"credentialIssuedAt,omitzero"`
}

type MetricSample struct {
	ResourceID string    `json:"resourceId"`
	Timestamp  time.Time `json:"timestamp"`
	CPU        float64   `json:"cpu"`
	Memory     float64   `json:"memory"`
	Disk       float64   `json:"disk"`
	NetworkRx  uint64    `json:"networkRx"`
	NetworkTx  uint64    `json:"networkTx"`
	// Values carries every reading that is not one of the five above: an OOM
	// kill, a throttled container, pressure, swap, the usage of a mount that is
	// not "/". Held here rather than in columns because several have no fixed
	// cardinality - a host has as many filesystems as it has - and because a
	// reading without history cannot be charted or alerted on.
	Values map[string]float64 `json:"values,omitempty"`
}

// Value returns a reading by name, whether it is one of the five that have a
// field of their own or one carried in Values.
func (m MetricSample) Value(name string) (float64, bool) {
	switch name {
	case "cpu":
		return m.CPU, true
	case "memory":
		return m.Memory, true
	case "disk":
		return m.Disk, true
	}
	value, ok := m.Values[name]
	return value, ok
}

type MetricSummary struct {
	ResourceID    string    `json:"resourceId,omitempty"`
	Count         int       `json:"count"`
	CPUAvg        float64   `json:"cpuAvg"`
	CPUMax        float64   `json:"cpuMax"`
	MemoryAvg     float64   `json:"memoryAvg"`
	MemoryMax     float64   `json:"memoryMax"`
	DiskAvg       float64   `json:"diskAvg"`
	DiskMax       float64   `json:"diskMax"`
	NetworkRx     uint64    `json:"networkRx"`
	NetworkTx     uint64    `json:"networkTx"`
	NetworkRxRate float64   `json:"networkRxRate"`
	NetworkTxRate float64   `json:"networkTxRate"`
	ObservedAt    time.Time `json:"observedAt"`
}

type NetworkRate struct {
	Rx float64 `json:"rx"`
	Tx float64 `json:"tx"`
}

// RateBetween is the network throughput from one sample's counters to the
// next. A counter that went down was reset, and reads as no traffic.
func RateBetween(previous, latest MetricSample) (NetworkRate, bool) {
	seconds := latest.Timestamp.Sub(previous.Timestamp).Seconds()
	if seconds <= 0 {
		return NetworkRate{}, false
	}
	rate := NetworkRate{}
	if latest.NetworkRx >= previous.NetworkRx {
		rate.Rx = float64(latest.NetworkRx-previous.NetworkRx) / seconds
	}
	if latest.NetworkTx >= previous.NetworkTx {
		rate.Tx = float64(latest.NetworkTx-previous.NetworkTx) / seconds
	}
	return rate, true
}

type MetricPoint struct {
	Timestamp     time.Time `json:"timestamp"`
	Count         int       `json:"count"`
	Hosts         int       `json:"hosts"`
	CPU           float64   `json:"cpu"`
	Memory        float64   `json:"memory"`
	Disk          float64   `json:"disk"`
	NetworkRxRate float64   `json:"networkRxRate"`
	NetworkTxRate float64   `json:"networkTxRate"`
}

type Alert struct {
	ID          string     `json:"id"`
	RuleID      string     `json:"ruleId,omitempty"`
	Name        string     `json:"name"`
	Severity    string     `json:"severity"`
	Status      string     `json:"status"`
	ResourceID  string     `json:"resourceId"`
	Summary     string     `json:"summary,omitempty"`
	Assignee    string     `json:"assignee,omitempty"`
	StartedAt   time.Time  `json:"startedAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	ResolvedAt  *time.Time `json:"resolvedAt,omitempty"`
	Inhibited   bool       `json:"inhibited,omitempty"`
	InhibitedBy []string   `json:"inhibitedBy,omitempty"`
	// Unit is the target a service, process, port or mount rule's alert is
	// about: a systemd unit, a process, a port such as tcp/3306, or a mount
	// path. One rule watching several targets raises one alert per target, so
	// a second one failing is news of its own.
	Unit string `json:"unit,omitempty"`
	// SilencedAt is when the alert was first silenced. It stays set after the
	// alert resolves, so the history still says the alert was silenced.
	SilencedAt *time.Time `json:"silencedAt,omitempty"`
	// DeletedAt marks an alert removed from the live list. It is kept for
	// AlertHistoryRetention, so a delete does not erase the history an
	// export is built from.
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

// EndedAt is when the alert stopped being open: resolved, or deleted while it
// was still open. Nil while it is open.
func (a Alert) EndedAt() *time.Time {
	if a.ResolvedAt != nil {
		return a.ResolvedAt
	}
	return a.DeletedAt
}

// MetricSampleMaxAge is the oldest a metric sample may be when it arrives;
// anything older is refused. The rollup sweep relies on it: a save rolls up
// its own samples, so only this window can hold a bucket a save has not
// summarised since.
const MetricSampleMaxAge = 24 * time.Hour

// ClockSkewTolerance is how far a node's clock may run ahead of the server's
// and its readings still be believed. A node further off than this, in either
// direction, is shown as having its clock skewed.
const ClockSkewTolerance = 5 * time.Minute

// AlertHistoryRetention is how long a deleted alert stays in the history.
// An inspection asks about the past year, so this covers a year and a margin.
const AlertHistoryRetention = 400 * 24 * time.Hour

type Incident struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Severity    string     `json:"severity"`
	Status      string     `json:"status"`
	Commander   string     `json:"commander,omitempty"`
	Description string     `json:"description,omitempty"`
	AlertIDs    []string   `json:"alertIds,omitempty"`
	ResourceIDs []string   `json:"resourceIds,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	ResolvedAt  *time.Time `json:"resolvedAt,omitempty"`
}

// EnrollmentToken is a time-boxed credential that lets any agent enrol during
// its window. Only the hash is stored; the value is shown once at creation.
type EnrollmentToken struct {
	ID     string `json:"id"`
	Prefix string `json:"prefix"`
	Hash   string `json:"-"`
	Note   string `json:"note,omitempty"`
	// Optional bindings. A token that carries them is refused when presented by
	// a host that does not match, so a stolen value cannot enrol another node.
	Hostname    string     `json:"hostname,omitempty"`
	AllowedCIDR string     `json:"allowedCidr,omitempty"`
	MaxUses     int        `json:"maxUses"`
	Uses        int        `json:"uses"`
	CreatedBy   string     `json:"createdBy"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
}

// IncidentEvent is one line of an incident's timeline. Types declared, status,
// note and resource are written by people and stored; operation, terminal,
// approval and alert are derived at read time from what was already recorded
// elsewhere, and Source says which kind a line is. Derived lines are not
// stored, so they appear for actions taken before the incident was declared —
// which is most of them, since an incident is usually declared after the first
// few attempts to fix it.
type IncidentEvent struct {
	ID         string            `json:"id"`
	IncidentID string            `json:"incidentId"`
	Type       string            `json:"type"`
	Actor      string            `json:"actor"`
	Message    string            `json:"message"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	// Source is "recorded" or "derived"; empty on older stored events, which the
	// API reads as "recorded".
	Source string `json:"source,omitempty"`
}

// Event sources and the derived event types.
const (
	EventRecorded  = "recorded"
	EventDerived   = "derived"
	EventOperation = "operation"
	EventTerminal  = "terminal"
	EventApproval  = "approval"
	EventAlert     = "alert"
)

type Operation struct {
	ID          string            `json:"id"`
	Type        string            `json:"type"`
	Status      string            `json:"status"`
	TargetIDs   []string          `json:"targetIds"`
	Parameters  map[string]string `json:"parameters,omitempty"`
	RequestedBy string            `json:"requestedBy"`
	Reason      string            `json:"reason"`
	ApprovedBy  string            `json:"approvedBy,omitempty"`
	Result      string            `json:"result,omitempty"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	StartedAt   *time.Time        `json:"startedAt,omitempty"`
	FinishedAt  *time.Time        `json:"finishedAt,omitempty"`
	LeaseUntil  *time.Time        `json:"leaseUntil,omitempty"`
	Attempts    int               `json:"attempts"`
	ExecutionID string            `json:"executionId,omitempty"`
	StepIndex   int               `json:"stepIndex,omitempty"`
	// BatchID marks an operation carried out as one target of a batch. Such
	// an operation starts "queued", which agents do not claim, and the batch
	// releases it when its wave comes.
	BatchID string `json:"batchId,omitempty"`
	// RunID and IdempotencyKey mark an operation the procedure engine sent.
	// The key names one step of one run for all time, and the agent refuses to
	// run a key it has already finished, answering with the result it
	// recorded. An operation created any other way carries neither, and
	// behaves exactly as it did before the engine existed.
	RunID          string `json:"runId,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	// OutcomeUnknown says the agent answered that it cannot tell whether this
	// operation touched the host: it holds a start for the step and no finish.
	// The status is "failed", because it certainly did not succeed, and this
	// says the failure is a failure to know rather than a step that did not
	// run. The engine reads it as a step nobody can account for and asks a
	// person.
	OutcomeUnknown bool `json:"outcomeUnknown,omitempty"`
}

// OperationBatch is one operation asked for once, approved once, and carried
// out host by host with at most BatchSize in flight. It stops releasing
// hosts once more than MaxFailures have failed.
type OperationBatch struct {
	ID          string            `json:"id"`
	Type        string            `json:"type"`
	Parameters  map[string]string `json:"parameters,omitempty"`
	Reason      string            `json:"reason"`
	TargetIDs   []string          `json:"targetIds"`
	BatchSize   int               `json:"batchSize"`
	MaxFailures int               `json:"maxFailures"`
	// awaiting_approval, running, succeeded, partial, halted, aborted
	Status      string        `json:"status"`
	RequestedBy string        `json:"requestedBy"`
	ApprovedBy  string        `json:"approvedBy,omitempty"`
	Targets     []BatchTarget `json:"targets"`
	CreatedAt   time.Time     `json:"createdAt"`
	UpdatedAt   time.Time     `json:"updatedAt"`
	FinishedAt  *time.Time    `json:"finishedAt,omitempty"`
}

// BatchTarget is a batch's own record of one host, kept on the batch so its
// progress outlives the pruning of finished operations.
type BatchTarget struct {
	ResourceID  string `json:"resourceId"`
	OperationID string `json:"operationId"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
}

type AlertRule struct {
	ID   string        `json:"id"`
	Name string        `json:"name"`
	Kind AlertRuleKind `json:"kind,omitempty"`
	// Metric, Operator and Threshold are a metric rule's condition. They stay
	// in the JSON when zero: "oom_kills > 0" has a threshold of 0.
	Metric    string  `json:"metric"`
	Operator  string  `json:"operator"`
	Threshold float64 `json:"threshold"`
	// Units are a service rule's condition: the systemd units that must stay
	// active, with or without the .service suffix.
	Units []string `json:"units,omitempty"`
	// Processes, Ports and Mounts are the conditions of a process, port and
	// mount rule: what must exist on every node the rule applies to.
	Processes []ProcessTarget `json:"processes,omitempty"`
	Ports     []PortTarget    `json:"ports,omitempty"`
	Mounts    []string        `json:"mounts,omitempty"`
	// Sysctls are a sysctl rule's condition: kernel parameters and the value
	// each must hold.
	Sysctls []SysctlTarget `json:"sysctls,omitempty"`
	// Probe is the target a ping_loss_ or ping_rtt_ metric rule measures.
	Probe     *PingProbe        `json:"probe,omitempty"`
	Duration  string            `json:"duration"`
	Severity  string            `json:"severity"`
	ScopePath string            `json:"scopePath,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	Selector  map[string]string `json:"selector,omitempty"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

// AlertRuleKind is what a rule watches. A rule stored before kinds existed has
// none and is a metric rule, so no stored rule needs rewriting.
type AlertRuleKind string

const (
	RuleKindMetric  AlertRuleKind = "metric"
	RuleKindService AlertRuleKind = "service"
	RuleKindProcess AlertRuleKind = "process"
	RuleKindPort    AlertRuleKind = "port"
	RuleKindMount   AlertRuleKind = "mount"
	RuleKindSysctl  AlertRuleKind = "sysctl"
	// RuleKindVMState watches libvirt guests for a stop the host caused: see
	// ObserveVM.
	RuleKindVMState AlertRuleKind = "vm-state"
)

// IsMetric reports whether the rule compares a reading from metric samples.
func (r AlertRule) IsMetric() bool { return r.Kind == "" || r.Kind == RuleKindMetric }

// WatchesInventory reports whether the rule watches targets in a node's
// inventory: services, processes, ports, mounts or kernel parameters. A
// vm-state rule reads the node's guests instead.
func (r AlertRule) WatchesInventory() bool {
	switch r.Kind {
	case RuleKindService, RuleKindProcess, RuleKindPort, RuleKindMount, RuleKindSysctl:
		return true
	}
	return false
}

// ProcessTarget is a process a rule expects to run: one called Name, or one
// whose command line matches the regular expression Command. Exactly one is
// set.
type ProcessTarget struct {
	Name    string `json:"name,omitempty"`
	Command string `json:"command,omitempty"`
}

// Label names the target in alerts and on the node: mysqld, or
// /java .*cloudstack/ for a command pattern.
func (t ProcessTarget) Label() string {
	if t.Name != "" {
		return t.Name
	}
	return "/" + t.Command + "/"
}

// PortTarget is a socket a rule expects a node to listen on. Without an
// address any local address will do.
type PortTarget struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Address  string `json:"address,omitempty"`
}

// Label names the target in alerts and on the node: tcp/443,
// tcp/10.0.0.5:3306 or udp/[::1]:53.
func (t PortTarget) Label() string {
	if t.Address == "" {
		return t.Protocol + "/" + strconv.Itoa(t.Port)
	}
	return t.Protocol + "/" + net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
}

// ServiceState is what a watched unit was last seen doing. Only active is
// healthy; the other three are why it is not.
type ServiceState string

const (
	ServiceActive   ServiceState = "active"
	ServiceFailed   ServiceState = "failed"
	ServiceInactive ServiceState = "inactive"
	// ServiceAbsent is a unit the node does not have: never installed,
	// removed, or a unit file that is gone.
	ServiceAbsent ServiceState = "absent"
	// ServiceStateUnknown is a service nothing could be read of: a container
	// a runtime listed without saying whether it runs. ObserveService never
	// returns it, so no alert rule is ever judged on it.
	ServiceStateUnknown ServiceState = "unknown"
)

// ObserveService classifies one unit from systemd's LOAD and ACTIVE columns.
// Reloading is active: the service keeps running while it rereads its
// configuration. Activating is not: a unit that crashes and restarts sits in
// activating (auto-restart) between attempts, and counting that as healthy
// would hide a crash loop. A slow start is what the rule's duration is for.
func ObserveService(load, active string) ServiceState {
	switch {
	case load == "not-found":
		return ServiceAbsent
	case active == "active" || active == "reloading" || active == "refreshing":
		return ServiceActive
	case active == "failed":
		return ServiceFailed
	default:
		return ServiceInactive
	}
}

// ServiceUnitName is the name systemd lists a watched unit under: the
// .service suffix is optional when a rule names it.
func ServiceUnitName(name string) string {
	if strings.HasSuffix(name, ".service") {
		return name
	}
	return name + ".service"
}

type AlertSilence struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	ScopePath string            `json:"scopePath,omitempty"`
	Selector  map[string]string `json:"selector,omitempty"`
	// ResourceIDs narrows the silence to these resources, on top of the scope
	// and selector: planned work is usually on one host and what it runs, not
	// on everything that shares its tags. Empty means no narrowing.
	ResourceIDs []string `json:"resourceIds,omitempty"`
	// Reason says why alerts are held, and NoticeID which announcement of
	// planned work it is, so whoever finds the silence later need not ask.
	Reason    string    `json:"reason,omitempty"`
	NoticeID  string    `json:"noticeId,omitempty"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

type AlertInhibition struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	SourceSeverity string            `json:"sourceSeverity"`
	TargetSeverity string            `json:"targetSeverity"`
	ScopePath      string            `json:"scopePath,omitempty"`
	Selector       map[string]string `json:"selector,omitempty"`
	EqualLabels    []string          `json:"equalLabels,omitempty"`
	Enabled        bool              `json:"enabled"`
	CreatedAt      time.Time         `json:"createdAt"`
	UpdatedAt      time.Time         `json:"updatedAt"`
}

type NotificationChannel struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	// BodyTemplate lets the receiver decide the payload shape. Empty sends the
	// default body. See api.renderNotificationBody.
	BodyTemplate string    `json:"bodyTemplate,omitempty"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type NotificationRoute struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	ChannelIDs []string          `json:"channelIds"`
	Severities []string          `json:"severities,omitempty"`
	Events     []string          `json:"events,omitempty"`
	ScopePath  string            `json:"scopePath,omitempty"`
	Selector   map[string]string `json:"selector,omitempty"`
	Continue   bool              `json:"continue"`
	Enabled    bool              `json:"enabled"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

type NotificationDelivery struct {
	ID          string     `json:"id"`
	RouteID     string     `json:"routeId"`
	ChannelID   string     `json:"channelId"`
	AlertID     string     `json:"alertId"`
	Event       string     `json:"event"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	StatusCode  int        `json:"statusCode,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	DeliveredAt *time.Time `json:"deliveredAt,omitempty"`
}

// RunbookBranch says where a branch step goes. A target names a later step, so
// a procedure always ends; an empty target carries on to the next step, and an
// empty OnUnknown hands the run to a person rather than guessing a way.
type RunbookBranch struct {
	OnTrue    string `json:"onTrue,omitempty"`
	OnFalse   string `json:"onFalse,omitempty"`
	OnUnknown string `json:"onUnknown,omitempty"`
}

// RunbookStep is one step of a written procedure. Every field below Parameters
// was added for the execution engine and is optional: a step with no Kind is an
// action, and a runbook stored before the engine keeps both its meaning and its
// stored JSON.
type RunbookStep struct {
	Name       string            `json:"name"`
	Operation  string            `json:"operation"`
	Parameters map[string]string `json:"parameters,omitempty"`

	// TargetID is the one node this step acts on, which has to be one of the
	// run's targets. Empty acts on every target, which is what a procedure
	// written before this field meant and still means.
	//
	// It exists because a group's failover is one procedure over several
	// nodes: the old primary is fenced, the standby is promoted, and sending
	// either of those to both would be the failure the whole product is
	// against. A condition has named its node since the engine was written;
	// this is the same field for the step itself.
	TargetID string `json:"targetId,omitempty"`

	// Kind is one of the engine's step kinds. Empty means action.
	Kind string `json:"kind,omitempty"`
	// OnFailure is stop, handover or undo. Empty means handover: stop and hand
	// over to a person. No policy carries on to the next step.
	OnFailure string `json:"onFailure,omitempty"`
	// Condition is what a wait, verify or branch step reads.
	Condition *RunCondition `json:"condition,omitempty"`
	// TimeoutSeconds is this step's own time limit. Zero takes the engine's.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// UndoOperation is the typed action an OnFailureUndo step runs.
	UndoOperation  string            `json:"undoOperation,omitempty"`
	UndoParameters map[string]string `json:"undoParameters,omitempty"`
	// Branch says where a branch step goes.
	Branch *RunbookBranch `json:"branch,omitempty"`
	// NotifyRouteIDs are the routes a notify step checks exist. Nothing is
	// sent to them: this comment said they were "what a notify step sends",
	// which is what a procedure author reads before putting a notify step in a
	// failover, and it was not true. NotifyMessage is stored, length-checked
	// and read by nothing at all. See sendNotify.
	NotifyRouteIDs []string `json:"notifyRouteIds,omitempty"`
	NotifyMessage  string   `json:"notifyMessage,omitempty"`
}

type Runbook struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk"`
	// Version counts the writes to this runbook. An approval binds to it, so a
	// procedure edited after it was shown is approved again rather than run.
	// A runbook stored before the engine has no version; RunbookVersion reads
	// that as one.
	Version   int           `json:"version,omitempty"`
	Steps     []RunbookStep `json:"steps"`
	CreatedAt time.Time     `json:"createdAt"`
	UpdatedAt time.Time     `json:"updatedAt"`
}

// RunbookVersion is the version a runbook carries, reading the zero a record
// written before the engine holds as the first version.
func RunbookVersion(runbook Runbook) int {
	if runbook.Version < 1 {
		return 1
	}
	return runbook.Version
}

type RunbookExecution struct {
	ID        string `json:"id"`
	RunbookID string `json:"runbookId"`
	// Recorded at execution time. An execution outlives the runbook it ran, and
	// the ID alone cannot say what was executed once that runbook is deleted.
	RunbookName  string     `json:"runbookName,omitempty"`
	Status       string     `json:"status"`
	TargetIDs    []string   `json:"targetIds"`
	OperationIDs []string   `json:"operationIds"`
	RequestedBy  string     `json:"requestedBy"`
	ApprovedBy   string     `json:"approvedBy,omitempty"`
	Reason       string     `json:"reason"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`
}

type TerminalSession struct {
	ID          string     `json:"id"`
	TargetID    string     `json:"targetId"`
	Status      string     `json:"status"`
	RequestedBy string     `json:"requestedBy"`
	ApprovedBy  string     `json:"approvedBy,omitempty"`
	Reason      string     `json:"reason"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	ClosedAt    *time.Time `json:"closedAt,omitempty"`
}

type TerminalCommand struct {
	ID          string     `json:"id"`
	SessionID   string     `json:"sessionId"`
	TargetID    string     `json:"targetId"`
	Command     string     `json:"command"`
	Status      string     `json:"status"`
	Output      string     `json:"output,omitempty"`
	Error       string     `json:"error,omitempty"`
	RequestedBy string     `json:"requestedBy"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
}

type TerminalRecordingEvent struct {
	Sequence  int       `json:"sequence"`
	Direction string    `json:"direction"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

type TerminalRecording struct {
	SessionID string                   `json:"sessionId"`
	TargetID  string                   `json:"targetId"`
	Events    []TerminalRecordingEvent `json:"events"`
	Bytes     int                      `json:"bytes"`
	Truncated bool                     `json:"truncated"`
	CreatedAt time.Time                `json:"createdAt"`
	UpdatedAt time.Time                `json:"updatedAt"`
	ExpiresAt time.Time                `json:"expiresAt"`
}

type AuditEvent struct {
	ID        string            `json:"id"`
	Timestamp time.Time         `json:"timestamp"`
	Actor     string            `json:"actor"`
	Action    string            `json:"action"`
	Target    string            `json:"target"`
	Result    string            `json:"result"`
	SourceIP  string            `json:"sourceIp,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// Actors that are not a signed-in person.
const (
	AuditActorAgent     = "agent"
	AuditActorAnonymous = "anonymous"
)

// AuditAlertRule is the action of an event that records one change to an
// alert rule: its target is the rule's path, and its metadata says what
// changed, from what to what, and why. It sits beside the request's own event,
// because an import changes many rules in one request.
const AuditAlertRule = "alert-rule"

// AuditServiceDecision is the action of an event that records an operator
// confirming or correcting what one service on one node holds. It sits beside
// the request's own event, which says only that a PUT succeeded, because which
// fields the operator corrected is what the recovery model rests on.
const AuditServiceDecision = "service-decision"

// AuditProtectionGroup is the action of an event that records a change to a
// protection group: what fails over together, how fast it must come back, and
// what protects its data. It sits beside the request's own event, which says
// only that a PUT succeeded, because what a group commits to is what the
// customer is examined on, field by field.
const AuditProtectionGroup = "protection-group"

// AuditRunbookRun is the action of an event that records somebody asking for a
// procedure to be carried out, approving one, or stopping one. The event names
// the run, so the audit log and the run's own timeline lead to each other: the
// log says who reached for the fleet, the timeline says what the fleet did.
const AuditRunbookRun = "runbook-run"

// AuditRunID is the metadata key naming the run an audit event is about.
const AuditRunID = "runId"

// AuditJudgementSheet is the action of an event that records a judgement sheet
// being generated or signed off. The date it is about is in the metadata.
const AuditJudgementSheet = "judgement-sheet"

// AuditDRSheet is the action of an event that records a daily DR sheet being
// taken or signed off. The date it is about is in the metadata, and so is the
// snapshot that was signed: a day is taken again until somebody signs it, so
// the log alone must say which snapshot the person on duty stood behind.
const AuditDRSheet = "dr-sheet"

// AuditAttemptedUser is the metadata key for the username a refused sign-in
// gave. The actor stays anonymous: nobody proved that name.
const AuditAttemptedUser = "attemptedUser"

// AuditLockedPasswordMatched is the metadata key set on a sign-in refused
// because its account was locked, when the password it gave was correct.
// The account is the actor, as on a sign-in: its password was proven, so the
// event is filed with people's and not with refusals, which anyone can flood.
const AuditLockedPasswordMatched = "lockedPasswordMatched"

// ByPerson reports whether a person did this, rather than an agent or a caller
// nobody authenticated. A sign-in refused for a named account is a person's
// attempt, kept with people's events so guessing at an account shows there.
func (e AuditEvent) ByPerson() bool {
	if e.Actor == AuditActorAnonymous {
		return e.RefusedSignIn()
	}
	return e.Actor != AuditActorAgent
}

// RefusedSignIn reports whether this is a sign-in refused for a named account.
func (e AuditEvent) RefusedSignIn() bool {
	return e.Actor == AuditActorAnonymous && e.Metadata[AuditAttemptedUser] != ""
}

// LogLine is one line the agent shipped continuously: warning and worse, plus
// authentication activity at any severity. Repeat folds identical messages in
// one reporting window.
type LogLine struct {
	ID       string    `json:"id"`
	NodeID   string    `json:"nodeId"`
	AgentID  string    `json:"agentId"`
	At       time.Time `json:"at"`
	Priority int       `json:"priority"`
	Unit     string    `json:"unit"`
	Message  string    `json:"message"`
	Repeat   int       `json:"repeat,omitempty"`
	// Seq is the order the server received the line in, across every node.
	// The history writer copies what is past the last sequence it committed.
	Seq uint64 `json:"-"`
}

// LogPriorityNames are the syslog priorities as the agent names them in its
// counters, indexed by priority.
var LogPriorityNames = [8]string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

// LogCounters is one node's log volume by severity over a reporting window.
// Counting every severity is what makes "is this normal" answerable; Dropped
// records lines the agent's rate cap refused, so a short window is visibly
// short.
type LogCounters struct {
	NodeID string         `json:"nodeId"`
	From   time.Time      `json:"from"`
	To     time.Time      `json:"to"`
	Counts map[string]int `json:"counts"`
	// Containers is the same measurement for the applications running on the
	// node, kept apart because the two are read apart. A single total is
	// dominated by whichever application talks most and matches no read
	// anyone can make.
	Containers map[string]int `json:"containers,omitempty"`
	Dropped    int            `json:"dropped,omitempty"`
	// AuthFailures and KernelIOErrors are counted by the server from the
	// window's lines, for the rules on log_auth_failures and
	// log_kernel_io_errors. They are not kept in the history: the lines are.
	AuthFailures   int `json:"-"`
	KernelIOErrors int `json:"-"`
}

type AgentInventory struct {
	AgentID    string         `json:"agentId"`
	NodeID     string         `json:"nodeId"`
	Data       map[string]any `json:"data"`
	ObservedAt time.Time      `json:"observedAt"`
}

// User is a local account that can authenticate to the console. PasswordHash is
// persisted (internal state snapshot) but must be cleared before the record is
// returned from any API handler; see Public.
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName"`
	PasswordHash string    `json:"passwordHash,omitempty"`
	Status       string    `json:"status"` // active | disabled
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Public returns a copy safe to serialize in API responses (no password hash).
func (u User) Public() User {
	u.PasswordHash = ""
	return u
}

// Team groups users for ownership and organization.
type Team struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	MemberIDs   []string  `json:"memberIds"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Covers reports whether the silence reaches a resource the scope and selector
// already admit. The caller has checked those; this adds the named list.
func (s AlertSilence) Covers(resourceID string) bool {
	return len(s.ResourceIDs) == 0 || slices.Contains(s.ResourceIDs, resourceID)
}

// Overlaps reports whether an alert was open at some moment of the window:
// raised before it closed, and not resolved before it opened.
func (s AlertSilence) Overlaps(alert Alert) bool {
	return alert.StartedAt.Before(s.EndsAt) && (alert.ResolvedAt == nil || !alert.ResolvedAt.Before(s.StartsAt))
}

// ActiveAt reports whether the silence window contains the moment.
func (s AlertSilence) ActiveAt(now time.Time) bool {
	return !now.Before(s.StartsAt) && now.Before(s.EndsAt)
}

// Intersect is the part of from..to that falls inside the silence window, and
// whether any of it does. A judgement sheet asks this of a past breach: a
// stretch the window covered whole is held for review rather than called
// abnormal, so a point test at one end would answer the wrong question for a
// breach that straddles the window's edge.
func (s AlertSilence) Intersect(from, to time.Time) (time.Time, time.Time, bool) {
	if from.Before(s.StartsAt) {
		from = s.StartsAt
	}
	if to.After(s.EndsAt) {
		to = s.EndsAt
	}
	return from, to, from.Before(to)
}
