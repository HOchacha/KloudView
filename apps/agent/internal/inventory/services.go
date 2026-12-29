package inventory

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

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

// ServiceResult is what systemd recorded for a unit's last run. It is the one
// property that tells a clean stop from a failure, and it is a closed
// vocabulary: a value outside the list is dropped rather than passed through,
// because a word nothing downstream knows would have to be guessed at during a
// recovery. The strings are the contract's serviceResults.
//
// What it cannot say is who. systemd records no actor at all, so success
// covers an operator's systemctl stop, a program that exited 0 on its own, and
// a unit refused a start because something it needs failed, alike.
type ServiceResult string

const (
	ResultSuccess       ServiceResult = "success"
	ResultProtocol      ServiceResult = "protocol"
	ResultTimeout       ServiceResult = "timeout"
	ResultExitCode      ServiceResult = "exit-code"
	ResultSignal        ServiceResult = "signal"
	ResultCoreDump      ServiceResult = "core-dump"
	ResultWatchdog      ServiceResult = "watchdog"
	ResultStartLimitHit ServiceResult = "start-limit-hit"
	ResultResources     ServiceResult = "resources"
	ResultOOMKill       ServiceResult = "oom-kill"
)

// UnitFileState is whether the unit file is enabled, disabled or masked. A
// unit that is disabled or masked and down is more likely down on purpose, so
// this is evidence an operator reads beside the rest, never a verdict on its
// own: a running unit can be disabled, as ssh.service is on the host this was
// measured on, and a unit with no [Install] section is static whatever anyone
// intends. The strings are the contract's serviceUnitFileStates.
type UnitFileState string

const (
	UnitFileEnabled        UnitFileState = "enabled"
	UnitFileEnabledRuntime UnitFileState = "enabled-runtime"
	UnitFileLinked         UnitFileState = "linked"
	UnitFileLinkedRuntime  UnitFileState = "linked-runtime"
	UnitFileMasked         UnitFileState = "masked"
	UnitFileMaskedRuntime  UnitFileState = "masked-runtime"
	UnitFileStatic         UnitFileState = "static"
	UnitFileDisabled       UnitFileState = "disabled"
	UnitFileIndirect       UnitFileState = "indirect"
	UnitFileGenerated      UnitFileState = "generated"
	UnitFileTransient      UnitFileState = "transient"
	UnitFileBad            UnitFileState = "bad"
)

// serviceResults and serviceUnitFileStates are the closed vocabularies the two
// properties draw from. TestTheStateVocabulariesMatchTheContract holds them to
// the contract in both directions, so a value this agent can emit is always
// one the server was tested to accept.
var (
	serviceResults = []ServiceResult{
		ResultSuccess, ResultProtocol, ResultTimeout, ResultExitCode,
		ResultSignal, ResultCoreDump, ResultWatchdog, ResultStartLimitHit,
		ResultResources, ResultOOMKill,
	}
	serviceUnitFileStates = []UnitFileState{
		UnitFileEnabled, UnitFileEnabledRuntime, UnitFileLinked,
		UnitFileLinkedRuntime, UnitFileMasked, UnitFileMaskedRuntime,
		UnitFileStatic, UnitFileDisabled, UnitFileIndirect, UnitFileGenerated,
		UnitFileTransient, UnitFileBad,
	}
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

	// Database is the database program running under this service, from
	// databaseProcesses, and is reported whether or not a data directory was
	// found for it. A packaged mysqld, mariadbd or redis-server is configured
	// from its own file and started with no path in argv, so its directory is
	// unknown and the service still holds data: the server reads a database
	// with no database-data-directory path as "holds data, nobody said where"
	// rather than as a service that writes nothing. Absent from an agent older
	// than this, whose services carry no verdict of their own anyway.
	Database string `json:"database,omitempty"`

	// DataPaths and ConfigPaths carry no omitempty, like Host.Unreadable: nil
	// means the agent did not look, which is an older agent, a unit whose
	// properties would not read, or a unit discovery passes over; [] means it
	// looked and found none. The server needs that distinction to say unknown
	// rather than "this service holds nothing".
	DataPaths   []ServicePath `json:"dataPaths"`
	ConfigPaths []ServicePath `json:"configPaths"`

	// The five systemd properties a diagnosis is read from. They exist only
	// for units describeUnits describes: a container has no unit, a unit the
	// describe filter passes over is not asked about, and a unit systemd has
	// released is not in the list at all. Each is absent rather than empty
	// when systemd said nothing, because "nobody said" and "it said zero" send
	// an operator at different things.
	//
	// Restarts is NRestarts, a pointer so that a reported 0 is on the wire and
	// an unreported one leaves the key out. systemd counts cumulatively until
	// the unit starts cleanly or somebody runs reset-failed, so the count is a
	// crash loop only beside a recent state change.
	Restarts *int          `json:"restarts,omitempty"`
	Result   ServiceResult `json:"result,omitempty"`
	// ActiveEnterAt and InactiveEnterAt are when systemd last saw the unit
	// enter active and inactive, on the NODE'S OWN CLOCK, in the node's own
	// zone offset. Nothing downstream may compare either with the server's
	// clock to decide anything: the product already treats a node's clock as
	// something to measure rather than to trust. Either is absent whenever
	// systemd printed nothing after the =, which is every unit that has not
	// run and every unit it has released; a failed unit keeps the stamp of the
	// last start it did manage, so ActiveEnterAt alone never means "up now".
	ActiveEnterAt   *time.Time    `json:"activeEnterAt,omitempty"`
	InactiveEnterAt *time.Time    `json:"inactiveEnterAt,omitempty"`
	UnitFileState   UnitFileState `json:"unitFileState,omitempty"`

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
	// serviceLimit bounds how many units discovery asks systemctl about, and
	// nothing else. The reported list is never capped: a unit missing from it
	// reads to the server's service rules as a unit that is not installed, and
	// an active oneshot dropped that way turns a quiet rule into a firing one.
	// 167 units were measured on a developer host, 41 of them describable.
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
	// allowedServiceLimit bounds the restart allow list the agent reports. A
	// host that will restart more than 64 named services on request is not
	// what this setting is for, and a whole fleet reporting an unbounded list
	// would grow every inventory body by whatever one environment file holds.
	allowedServiceLimit = 64
)

// allowedServiceNames is the restart allow list as it goes on the wire:
// sorted, de-duplicated and bounded, so one node's configuration cannot inflate
// the inventory and so the same configuration reports the same list on every
// beat. A name past serviceNameLimit is dropped whole rather than cut, because
// a cut unit name is a different unit and the server compares these by name.
//
// It never returns nil, even for an empty configuration: this agent always
// knows its own list, so [] means "it said nothing is allowed". Nil on the
// wire is reserved for an agent too old to report one at all, and the server
// reads that as unknown rather than as no.
//
// Past the cap the sorted tail is dropped, and the second result says so, as
// every other cap on this report does. It matters more here than elsewhere: a
// dropped name reads to the console as a service this host will not restart,
// and an operator sent to widen a list that already holds the service has been
// told the wrong thing. Reported, the console can say the list was cut instead.
func allowedServiceNames(configured []string) ([]string, bool) {
	names := make([]string, 0, len(configured))
	for _, name := range configured {
		if name = strings.TrimSpace(name); name != "" && len(name) <= serviceNameLimit {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return cappedAt(slices.Compact(names), allowedServiceLimit)
}

// cappedAt stops a list at the cap it was given and says whether it did.
func cappedAt[T any](list []T, limit int) ([]T, bool) {
	if len(list) > limit {
		return list[:limit], true
	}
	return list, false
}

// commandRunner runs a collection command and returns its standard output,
// empty when it could not be run at all. Collect passes commandOutput, which
// already handles a missing binary and logs each failure once; a test passes
// fixture output, so discovery needs no systemd on the machine running it.
type commandRunner func(name string, args ...string) string

// unitProperties is every systemd property discovery asks for, and the only
// ones it asks for. Environment, EnvironmentFile, ExecStart and ExecStartPre
// are deliberately absent: a unit's command line and environment are where
// passwords live, and leaving them out of the request is what makes it
// certain none is ever read. The guarantee is this list, not a filter after
// the fact.
var unitProperties = append([]string{
	"Id", "LoadState", "Transient", "Type",
	"StateDirectory", "LogsDirectory", "WorkingDirectory", "ReadWritePaths",
	"ConfigurationDirectory", "FragmentPath",
	"Requires", "RequiresMountsFor",
	"Listen", "Triggers",
}, serviceStateProperties...)

// serviceStateProperties is every property the five diagnosis facts are read
// from, and the only ones they are read from. They are part of unitProperties
// above rather than a call of their own: the show call is already made, so a
// node pays nothing for them. The contract publishes this list, so a reviewer
// can see that it is five fixed names and nothing else, and
// TestTheStateVocabulariesMatchTheContract holds the two together.
var serviceStateProperties = []string{
	"NRestarts", "Result", "ActiveEnterTimestamp", "InactiveEnterTimestamp",
	"UnitFileState",
}

// unitPathProperty is one property that names a path, the signal it becomes,
// the prefix a relative value resolves against, and whether the property
// holds a list. systemd reports StateDirectory=fwupd rather than a path, and
// the prefix is the directory the property owns.
type unitPathProperty struct {
	property string
	signal   PathSignal
	prefix   string
	many     bool
}

// unitDataProperties name paths the service writes and unitConfigProperties
// paths it reads. Order matters: the same directory can arrive twice, as a
// StateDirectory= and again as a ReadWritePaths= entry, and the first signal
// to claim it is the one an operator learns the most from.
var (
	unitDataProperties = []unitPathProperty{
		{"StateDirectory", SignalStateDirectory, "/var/lib", true},
		{"LogsDirectory", SignalLogsDirectory, "/var/log", true},
		{"WorkingDirectory", SignalWorkingDirectory, "", false},
		{"ReadWritePaths", SignalWritablePath, "", true},
	}
	unitConfigProperties = []unitPathProperty{
		{"ConfigurationDirectory", SignalConfigurationDirectory, "/etc", true},
		{"FragmentPath", SignalUnitFile, "", false},
	}
)

// socketGlob rides along in the same systemctl show call to tie a listening
// port to the service a socket activates. Globbing is unreliable for service
// units -- it returned 56 of 147 loaded units on a developer host, silently
// dropping the dead oneshots -- but it is exactly right for sockets: it
// matches the loaded ones, and a socket that is not loaded is not listening.
const socketGlob = "*.socket"

// discoverServices reports every service on the node: one row per systemd
// service unit, then one per container, with what each runs from and writes
// for the ones discovery treats as services worth recovering. The second
// result says more units could have been described than serviceLimit allowed
// asking about.
func discoverServices(run commandRunner, procs []Process, running []Container) ([]Service, bool) {
	units := unitRows(run)
	truncated := describeUnits(run, units)
	named := make(map[string]bool, len(units))
	for _, unit := range units {
		named[unit.Name] = true
	}
	services := append(units, containerServices(run, running, named)...)
	attachDatabases(services, procs)
	return services, truncated
}

// databaseProcesses are the processes a packaged database runs as, and
// databaseDataFlags the flags that name its data directory. Only the value of
// one of these flags is ever copied. The rest of a command line is where a
// --requirepass or a connection string lives, and never looking at it is what
// keeps one out of the report. The two lists are the contract's
// serviceDatabasePrograms and serviceDatabaseDataFlags.
//
// A program missing from the first list is a database that reads as holding no
// data, so it holds every name the packages use: postgres and the postmaster
// symlink Red Hat still ships, mysqld and mariadbd, redis-server and the
// valkey fork, and mongod.
var (
	databaseProcesses = map[string]bool{
		"postgres": true, "postmaster": true, "mysqld": true, "mariadbd": true,
		"redis-server": true, "valkey-server": true, "mongod": true,
	}
	databaseDataFlags = map[string]bool{
		"-D": true, "--datadir": true, "--data-dir": true, "--dir": true,
		"--pgdata": true, "--dbpath": true,
	}
)

// attachDatabases marks each service that runs a database and ties the data
// directory to it where its arguments name one. Collect's process table
// already carries the unit or container a process runs under, read from its
// cgroup, so this needs no new scan of /proc and no second guess at who owns
// what.
//
// The mark is set whether or not a directory was found, because the packages
// start mysqld, mariadbd and redis-server from a config file with no path in
// argv: "a database runs here and nothing said where its data is" is the fact
// an operator has to see, and it is the one a verdict derived from paths alone
// cannot express. Nothing guesses a default path: a guessed path would read
// exactly like a discovered one.
func attachDatabases(services []Service, procs []Process) {
	for _, process := range procs {
		if !databaseProcesses[process.Name] {
			continue
		}
		directory, found := databaseDirectory(process.Args)
		for i := range services {
			if !attributable(services[i], process) || !described(services[i]) {
				continue
			}
			services[i].Database = process.Name
			if found {
				addDataPath(&services[i], ServicePath{Path: directory, Signal: SignalDatabaseDataDirectory})
			}
		}
	}
}

// databaseDirectory is the data directory a database was started with, as a
// path on this host. A relative value is not one, and reporting it would send
// an operator somewhere that does not exist.
func databaseDirectory(args []string) (string, bool) {
	value, found := databaseDataDirectory(args)
	if !found {
		return "", false
	}
	return resolvePath(value, "")
}

// databaseDataDirectory reads a data directory out of a process's arguments,
// taking only the value of an allowlisted flag and no other part of argv.
// Three spellings reach the same place: a separate argument, a value joined
// to the short flag, and one after an equals sign.
func databaseDataDirectory(args []string) (string, bool) {
	for i, arg := range args {
		flag, value, joined := strings.Cut(arg, "=")
		switch {
		case joined && databaseDataFlags[flag]:
			return value, true
		case databaseDataFlags[arg] && i+1 < len(args):
			return args[i+1], true
		case strings.HasPrefix(arg, "-D") && len(arg) > 2:
			return arg[2:], true
		}
	}
	return "", false
}

// attributable says whether a process belongs to this service. A runtime
// reports a short container id where the cgroup carries the full one, so the
// service's id is a prefix of the process's rather than equal to it.
func attributable(service Service, process Process) bool {
	switch service.Kind {
	case ServiceKindUnit:
		return process.Unit != "" && process.Unit == service.Name
	case ServiceKindContainer:
		return service.ContainerID != "" && strings.HasPrefix(process.ContainerID, service.ContainerID)
	}
	return false
}

// described says discovery looked at this service, whether it read everything
// or said why it could not. A unit the filter passed over keeps its nil list:
// one directory or one database process found from the process table does not
// make a boot-time task a service worth recovering, and claiming it does would
// say the rest of its paths were looked for.
func described(service Service) bool {
	return service.DataPaths != nil || service.Unreadable != ""
}

// addDataPath adds a path to a service discovery already looked at.
func addDataPath(service *Service, found ServicePath) {
	if !described(*service) {
		return
	}
	if slices.ContainsFunc(service.DataPaths, func(existing ServicePath) bool { return existing.Path == found.Path }) {
		return
	}
	if len(service.DataPaths) >= serviceDataPathLimit {
		service.Truncated = true
		return
	}
	service.DataPaths = append(service.DataPaths, found)
}

// mountCapableRuntimes are the runtimes asked for their containers' mounts.
// containerd is read through ctr, which lists containers rather than tasks
// and takes no format string, so its containers are reported with their
// paths unreadable rather than guessed at.
var mountCapableRuntimes = map[string]bool{"docker": true, "podman": true, "nerdctl": true}

// containerServices reports each container as a service of its own. What it
// runs from is its image, and what it writes is what is mounted into it: a
// bind mount's source is a host path, the thing an operator would protect,
// where a named volume is the runtime's own storage that moves with the
// runtime. The two carry different signals because the recovery they imply is
// different.
func containerServices(run commandRunner, running []Container, named map[string]bool) []Service {
	mounts := map[string]map[string][]string{}
	for _, container := range running {
		if _, read := mounts[container.Runtime]; !read && mountCapableRuntimes[container.Runtime] {
			mounts[container.Runtime] = containerMounts(run, container.Runtime)
		}
	}
	services := []Service{}
	for _, container := range running {
		name := container.Name
		if name == "" {
			name = container.ID
		}
		// A container named like a unit would overwrite that unit in the
		// server's name-keyed view and leave a rule judging the container.
		// The container is still reported under Host.Containers.
		if named[name] || len(name) > serviceNameLimit {
			continue
		}
		named[name] = true
		active, sub := containerState(container.State)
		service := Service{
			Name: name, Active: active, Sub: sub,
			Kind: ServiceKindContainer, ContainerID: container.ID, Image: container.Image,
		}
		entries, read := mounts[container.Runtime][container.ID]
		if !read {
			service.Unreadable = UnreadableMounts
			services = append(services, service)
			continue
		}
		service.DataPaths, service.Truncated = cappedAt(mountPaths(entries), serviceDataPathLimit)
		service.ConfigPaths = []ServicePath{}
		services = append(services, service)
	}
	return services
}

// containerMounts reads each container's mounts from one extra ps call, kept
// separate from the call that lists the containers themselves. A runtime that
// does not know .Mounts then fails only this call, so its containers are
// still reported with unreadable: "mounts" rather than disappearing from the
// inventory. A container absent from the answer is one whose mounts were not
// read, which is not the same as one with none.
func containerMounts(run commandRunner, runtimeName string) map[string][]string {
	mounts := map[string][]string{}
	for _, line := range strings.Split(run(runtimeName, "ps", "-a", "--format", "{{.ID}}\t{{.Mounts}}"), "\n") {
		id, field, ok := strings.Cut(line, "\t")
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			continue
		}
		entries := []string{}
		for _, entry := range strings.Split(field, ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				entries = append(entries, entry)
			}
		}
		mounts[id] = entries
	}
	return mounts
}

// mountPaths tells a bind mount from a named volume. The runtimes print both
// in one field, and only a host path starts with a separator.
func mountPaths(entries []string) []ServicePath {
	paths := []ServicePath{}
	seen := map[string]bool{}
	for _, entry := range entries {
		signal, value := SignalVolume, entry
		if strings.HasPrefix(entry, "/") {
			resolved, ok := resolvePath(entry, "")
			if !ok {
				continue
			}
			signal, value = SignalBindMount, resolved
		}
		if len(value) > servicePathLimit || seen[value] {
			continue
		}
		seen[value] = true
		paths = append(paths, ServicePath{Path: value, Signal: signal})
	}
	return paths
}

// containerState maps a runtime's own word for a container's state onto the
// columns a service row carries. Load stays empty because a container has no
// unit file to load, and Sub keeps the runtime's word, which is what the
// console shows. A container ctr merely listed has no state the agent read,
// and says so by leaving the column empty rather than claiming it is stopped.
func containerState(state string) (active, sub string) {
	switch state {
	case "", "discovered":
		return "", state
	case "running":
		return "active", state
	}
	return "inactive", state
}

func unitRows(run commandRunner) []Service {
	output := run("systemctl", "list-units", "--type=service", "--all", "--no-legend", "--no-pager", "--plain")
	items := []Service{}
	for _, line := range strings.Split(output, "\n") {
		if service, ok := parseServiceLine(line); ok {
			items = append(items, service)
		}
	}
	return items
}

// describeUnits fills in what one systemctl show call says about each unit,
// in place. Every unit list-units printed keeps its row either way: a unit
// the filter passes over, or one the call returned no record for, keeps nil
// path lists, which read as "not a service worth recovering" or "the agent
// could not look" rather than as a service with no data. Dropping those rows
// instead would tell the server's service rules that a watched oneshot is not
// installed, which turns a quiet rule into a firing one.
//
// The result says whether more units could have been described than
// serviceLimit allowed asking about.
func describeUnits(run commandRunner, units []Service) bool {
	names := make([]string, 0, len(units))
	for _, unit := range units {
		if describable(unit) {
			names = append(names, unit.Name)
		}
	}
	names, truncated := cappedAt(names, serviceLimit)
	if len(names) == 0 {
		return truncated
	}
	asked := map[string]bool{}
	for _, name := range names {
		asked[name] = true
	}
	args := append([]string{"show", "--no-pager"}, names...)
	args = append(args, socketGlob)
	for _, property := range unitProperties {
		args = append(args, "-p", property)
	}
	records := unitRecords(run("systemctl", args...))
	ports := listenPortsByService(records)
	for i := range units {
		if !asked[units[i].Name] {
			continue
		}
		record, ok := records[units[i].Name]
		switch {
		case !ok:
			units[i].Unreadable = UnreadableProperties
		case keepUnit(record):
			describeUnit(&units[i], record)
			units[i].ListenPort = ports[units[i].Name]
		}
	}
	return truncated
}

// describable says whether discovery asks systemctl about a unit at all. A
// unit systemd could not load has no properties to read, and a name past
// serviceNameLimit is left off the command line rather than cut, because a
// cut name would ask about a different unit.
func describable(unit Service) bool {
	return unit.Load == "loaded" && len(unit.Name) <= serviceNameLimit
}

// keepUnit is the unit filter: which units are treated as services worth
// recovering and carry discovery, never which units are reported. A oneshot
// is a boot-time task rather than a service that
// runs and holds data, and a transient unit is a systemd-run invocation that
// will not exist next beat; both would be noise in a recovery inventory. On a
// developer host 167 units reduce to 41. Transient is tested for "yes" rather
// than "no" so that a systemd which does not report the property at all
// leaves every unit described instead of none.
func keepUnit(record propertySet) bool {
	return record.first("LoadState") == "loaded" &&
		record.first("Transient") != "yes" &&
		record.first("Type") != "oneshot"
}

func describeUnit(service *Service, record propertySet) {
	data, dataTruncated := cappedAt(record.servicePaths(unitDataProperties), serviceDataPathLimit)
	config, configTruncated := cappedAt(record.servicePaths(unitConfigProperties), serviceConfigPathLimit)
	depends, dependsTruncated := cappedAt(dependencies(record.first("Requires")), serviceRelationLimit)
	needs, needsTruncated := cappedAt(boundedFields(record.first("RequiresMountsFor"), servicePathLimit), serviceRelationLimit)
	service.DataPaths, service.ConfigPaths = data, config
	service.DependsOn, service.NeedsMounts = depends, needs
	service.Truncated = dataTruncated || configTruncated || dependsTruncated || needsTruncated
	service.Restarts = record.restarts()
	service.Result = record.result()
	service.ActiveEnterAt = record.timestamp("ActiveEnterTimestamp")
	service.InactiveEnterAt = record.timestamp("InactiveEnterTimestamp")
	service.UnitFileState = record.unitFileState()
}

// propertySet is one unit's properties as systemctl show printed them. A key
// can repeat -- a socket has one Listen= line per address it binds -- so the
// values accumulate rather than overwrite.
type propertySet map[string][]string

func (p propertySet) first(key string) string {
	if values := p[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// restarts is how many times systemd has restarted the unit, and nil when
// systemd printed nothing readable. Nil is not zero: the server has to tell
// "systemd said 0 restarts" from "nobody said", because the first says the
// unit is not looping and the second says nothing at all.
func (p propertySet) restarts() *int {
	count, err := strconv.Atoi(strings.TrimSpace(p.first("NRestarts")))
	if err != nil || count < 0 {
		return nil
	}
	return &count
}

// result is Result=, dropped when it is outside the vocabulary.
func (p propertySet) result() ServiceResult {
	value := ServiceResult(strings.TrimSpace(p.first("Result")))
	if !slices.Contains(serviceResults, value) {
		return ""
	}
	return value
}

// unitFileState is UnitFileState=, dropped when it is outside the vocabulary.
func (p propertySet) unitFileState() UnitFileState {
	value := UnitFileState(strings.TrimSpace(p.first("UnitFileState")))
	if !slices.Contains(serviceUnitFileStates, value) {
		return ""
	}
	return value
}

// timestamp reads one systemd timestamp as an instant on the node's own clock.
// It is read in the agent's own zone, which is the zone systemctl printed it
// in: both read TZ and /etc/localtime, and the agent is the process that
// starts systemctl.
func (p propertySet) timestamp(property string) *time.Time {
	return parseUnitTimestamp(p.first(property), time.Local)
}

// unitTimestampLayouts are the three forms systemd prints a timestamp in,
// measured on this host by asking for one unit under several TZ settings:
// "Tue 2026-12-29 20:31:19 KST", "Tue 2026-12-29 17:16:19 +0545" and
// "Tue 2026-12-29 16:31:19 +05". The numeric forms come first because Go's
// abbreviation layout accepts "+05" as a zone name it does not know and calls
// it UTC without complaining, which would move every timestamp on a node in
// Almaty five hours.
var unitTimestampLayouts = []string{
	"Mon 2006-01-02 15:04:05 -0700",
	"Mon 2006-01-02 15:04:05 -07",
	"Mon 2006-01-02 15:04:05 MST",
}

// parseUnitTimestamp reads what systemd printed, in the zone given. An empty
// or unreadable value is absent and never a zero time: systemd prints nothing
// at all after the = for a unit that has not run, and a zero time would reach
// an operator as 1 January year one and a span measured against it as two
// thousand years.
//
// An abbreviation the zone does not know reads with a zero offset, which Go
// does silently. It is not reachable from the one caller -- systemctl formats
// in the same zone the agent reads -- and the alternative, refusing the value,
// would throw away the stamp of every node whose zone has no abbreviation in
// the tzdata the agent was built against.
func parseUnitTimestamp(value string, in *time.Location) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	for _, layout := range unitTimestampLayouts {
		if parsed, err := time.ParseInLocation(layout, value, in); err == nil {
			return &parsed
		}
	}
	return nil
}

// servicePaths reads every path these properties name, resolved to a host
// path, with the first signal to claim a path keeping it.
func (p propertySet) servicePaths(properties []unitPathProperty) []ServicePath {
	out := []ServicePath{}
	seen := map[string]bool{}
	for _, property := range properties {
		for _, value := range p[property.property] {
			fields := []string{value}
			if property.many {
				fields = strings.Fields(value)
			}
			for _, field := range fields {
				resolved, ok := resolvePath(field, property.prefix)
				if ok && !seen[resolved] {
					seen[resolved] = true
					out = append(out, ServicePath{Path: resolved, Signal: property.signal})
				}
			}
		}
	}
	return out
}

// unitRecords splits systemctl show output into one property set per unit,
// keyed by Id. Records are separated by a blank line and the properties
// inside one come in no fixed order, so a record is keyed only once it ends.
func unitRecords(output string) map[string]propertySet {
	records := map[string]propertySet{}
	current := propertySet{}
	flush := func() {
		if id := current.first("Id"); id != "" {
			records[id] = current
		}
		current = propertySet{}
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			current[key] = append(current[key], value)
		}
	}
	flush()
	return records
}

// resolvePath turns one property value into a host path. A relative value
// resolves against the prefix its property owns, because systemd reports
// StateDirectory=fwupd rather than /var/lib/fwupd. A ReadWritePaths entry can
// carry a leading - (ignore if absent) or + (below the unit's root
// directory); both are markers rather than part of the path. A path past
// servicePathLimit is dropped rather than cut, because half a path is a lie
// an operator would act on.
func resolvePath(value, prefix string) (string, bool) {
	value = strings.TrimLeft(strings.TrimSpace(value), "-+")
	if value == "" {
		return "", false
	}
	if !strings.HasPrefix(value, "/") {
		if prefix == "" {
			return "", false
		}
		value = prefix + "/" + value
	}
	if len(value) > servicePathLimit {
		return "", false
	}
	return path.Clean(value), true
}

// dependencies reads Requires= as the units a recovery plan has to bring up
// first. A .slice is a resource group rather than something that runs, and
// -.mount is the root filesystem, which every unit needs and which tells a
// plan nothing; between them they are most of what Requires= holds, and on a
// developer host they account for two of every unit's three or four entries.
// Everything else stays verbatim, a specific .mount above all: a service that
// requires one particular filesystem is exactly what a recovery plan is for.
// Dropping them here rather than in the console keeps it one decision in one
// place, instead of every later consumer repeating it over wire budget spent
// on system.slice for every unit of every node.
func dependencies(value string) []string {
	return slices.DeleteFunc(boundedFields(value, serviceNameLimit), func(unit string) bool {
		return unit == "-.mount" || strings.HasSuffix(unit, ".slice")
	})
}

// boundedFields splits a space-separated property and drops any entry past
// the length given, so one absurd value cannot inflate the inventory.
func boundedFields(value string, limit int) []string {
	out := []string{}
	for _, field := range strings.Fields(value) {
		if len(field) <= limit {
			out = append(out, field)
		}
	}
	return out
}

// listenPortsByService ties a socket unit's port to the service it activates,
// and only where the answer is unambiguous: a socket listening on a Unix path
// has no port, one listening on several addresses of the same port has one,
// and a service fronted by two sockets on different ports has none, because
// naming either would be a guess an operator might act on.
func listenPortsByService(records map[string]propertySet) map[string]int {
	found := map[string]map[int]bool{}
	for id, record := range records {
		triggers := strings.Fields(record.first("Triggers"))
		if !strings.HasSuffix(id, ".socket") || len(triggers) != 1 {
			continue
		}
		for _, value := range record["Listen"] {
			port, ok := listenPort(value)
			if !ok {
				continue
			}
			if found[triggers[0]] == nil {
				found[triggers[0]] = map[int]bool{}
			}
			found[triggers[0]][port] = true
		}
	}
	ports := map[string]int{}
	for unit, set := range found {
		for port := range set {
			if len(set) == 1 {
				ports[unit] = port
			}
		}
	}
	return ports
}

// listenPort reads the port out of a Listen= value such as
// "0.0.0.0:22 (Stream)" or "[::]:22 (Stream)". A Unix or abstract socket has
// no port and gives none.
func listenPort(value string) (int, bool) {
	address, _, _ := strings.Cut(strings.TrimSpace(value), " ")
	colon := strings.LastIndex(address, ":")
	if colon < 0 {
		return 0, false
	}
	port, err := strconv.Atoi(address[colon+1:])
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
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
