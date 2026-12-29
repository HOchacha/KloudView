package inventory

import "strings"

// A service on this node is either a systemd service unit or a container, and
// what an operator planning recovery needs of one is the same either way: what
// it runs from, what it writes, what must be up before it, and how to tell it
// is back. This file is that shape and the discovery that fills it. The four
// columns systemctl list-units prints keep their names and meanings, because
// the server's service rules and the console's services tab already read them.

// ServiceKind is what a reported service is. A service with no kind at all is
// a unit: every service an agent older than this discovery reported came from
// list-units. The strings are the contract's serviceKinds.
type ServiceKind string

const (
	ServiceKindUnit      ServiceKind = "unit"
	ServiceKindContainer ServiceKind = "container"
)

// PathSignal names what found a path. It travels with the path because "this
// is a data directory" is a guess, and an operator confirming it needs to see
// what the guess rests on: a StateDirectory= is near certain, a container's
// bind mount could be either, and a database's data directory was read from
// how the process was started. The strings are the contract's
// serviceDataSignals and serviceConfigSignals.
type PathSignal string

const (
	SignalStateDirectory        PathSignal = "state-directory"
	SignalLogsDirectory         PathSignal = "logs-directory"
	SignalWorkingDirectory      PathSignal = "working-directory"
	SignalWritablePath          PathSignal = "writable-path"
	SignalBindMount             PathSignal = "bind-mount"
	SignalVolume                PathSignal = "volume"
	SignalDatabaseDataDirectory PathSignal = "database-data-directory"

	SignalConfigurationDirectory PathSignal = "configuration-directory"
	SignalUnitFile               PathSignal = "unit-file"
)

// dataSignals and configSignals are the closed vocabularies the two path lists
// draw from. TestServiceVocabularyMatchesTheContract holds them to the
// contract's lists in both directions, so a signal this agent can emit is
// always one the server was tested to accept.
var (
	dataSignals = []PathSignal{
		SignalStateDirectory, SignalLogsDirectory, SignalWorkingDirectory,
		SignalWritablePath, SignalBindMount, SignalVolume,
		SignalDatabaseDataDirectory,
	}
	configSignals = []PathSignal{SignalConfigurationDirectory, SignalUnitFile}
)

// UnreadableReason says why a service's detail is missing, so it reads as
// unreadable rather than as absent. The strings are the contract's
// serviceUnreadableReasons.
type UnreadableReason string

const (
	// UnreadableProperties is a unit systemctl show returned no record for.
	UnreadableProperties UnreadableReason = "properties"
	// UnreadableMounts is a container whose runtime would not list its
	// mounts, so the container is still reported and only its paths are not.
	UnreadableMounts UnreadableReason = "mounts"
)

var unreadableReasons = []UnreadableReason{UnreadableProperties, UnreadableMounts}

// serviceKindNames is every kind this agent emits.
var serviceKinds = []ServiceKind{ServiceKindUnit, ServiceKindContainer}

// ServicePath is one path a service uses and what found it.
type ServicePath struct {
	Path   string     `json:"path"`
	Signal PathSignal `json:"signal"`
}

// Service is one service on the node. Name, Load, Active and Sub are the four
// columns systemctl list-units prints and mean exactly what they did before
// discovery: every unit the command lists is still reported, including the
// not-found and oneshot units that discovery itself passes over, because a
// unit missing from this list reads to the server's service rules as a unit
// that is not installed.
type Service struct {
	Name   string `json:"name"`
	Load   string `json:"load"`
	Active string `json:"active"`
	Sub    string `json:"sub"`

	// Kind is absent from an agent older than discovery, which reads as unit.
	Kind ServiceKind `json:"kind,omitempty"`

	ContainerID string `json:"containerId,omitempty"`
	Image       string `json:"image,omitempty"`

	// DataPaths and ConfigPaths carry no omitempty, like Host.Unreadable: nil
	// means the agent did not look, which is an older agent, a unit whose
	// properties would not read, or a unit discovery passes over; [] means it
	// looked and found none. The server needs that distinction to say unknown
	// rather than "this service holds nothing".
	DataPaths   []ServicePath `json:"dataPaths"`
	ConfigPaths []ServicePath `json:"configPaths"`

	DependsOn   []string `json:"dependsOn,omitempty"`
	NeedsMounts []string `json:"needsMounts,omitempty"`

	// ListenPort is a health check the operator can accept: the port this
	// service listens on, set only where exactly one port ties to it.
	ListenPort int `json:"listenPort,omitempty"`

	Unreadable UnreadableReason `json:"unreadable,omitempty"`

	// Truncated says this service's own lists stopped at their cap.
	Truncated bool `json:"truncated,omitempty"`
}

// The caps that bound one node's service report. The server refuses an
// inventory over 1 MiB whole, which would leave every rule judging the last
// one that fit, so every list here stops and says it stopped.
const (
	// serviceLimit is the service list's own cap. 167 units were measured on
	// a developer host and 41 of them carry discovery; at roughly 600 B a row
	// this keeps the list near 150 KB.
	serviceLimit = 256
	// serviceDataPathLimit and serviceConfigPathLimit bound one service's
	// paths. A unit with more writable paths than this is describing a
	// sandbox, not the data an operator would protect.
	serviceDataPathLimit   = 16
	serviceConfigPathLimit = 8
	// serviceRelationLimit bounds DependsOn and NeedsMounts each.
	serviceRelationLimit = 16
	// servicePathLimit drops a path longer than this rather than cutting it:
	// half a path is a lie an operator would act on.
	servicePathLimit = 256
	// serviceNameLimit bounds the names discovery asks systemctl about. A
	// longer name is still reported, with its four columns, and only passes
	// over discovery, because truncating the name would break a rule on it.
	serviceNameLimit = 128
)

// cappedAt stops a list at the cap it was given and says whether it did.
func cappedAt[T any](list []T, limit int) ([]T, bool) {
	if len(list) > limit {
		return list[:limit], true
	}
	return list, false
}

func services() []Service {
	output := commandOutput("systemctl", "list-units", "--type=service", "--all", "--no-legend", "--no-pager", "--plain")
	items := []Service{}
	for _, line := range strings.Split(output, "\n") {
		if service, ok := parseServiceLine(line); ok {
			items = append(items, service)
		}
	}
	return items
}

// parseServiceLine reads one list-units row. systemctl marks failed and
// not-found units with a leading glyph, which shifts every column and leaves
// the unit nameless -- exactly the units worth reading. --plain suppresses it;
// this drops it too, for systemd versions that lack the flag.
func parseServiceLine(line string) (Service, bool) {
	fields := strings.Fields(line)
	if len(fields) > 0 && !strings.Contains(fields[0], ".") {
		fields = fields[1:]
	}
	if len(fields) < 4 {
		return Service{}, false
	}
	return Service{Name: fields[0], Load: fields[1], Active: fields[2], Sub: fields[3], Kind: ServiceKindUnit}, true
}
