package api

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// serviceCapability is what an agent advertises when it reports what each
// service runs from and writes, rather than only the four columns
// systemctl list-units prints. See docs/contracts/agent-server.json.
const serviceCapability = "services"

// Why a confirmed service's verdict is unknown when the report says less than
// it did. missing is a report that does not carry it at all; the other two are
// a report that lists it and no longer describes it, which is the agent's DR
// filter and not the service going away.
const (
	reasonServiceMissing      = "missing"
	reasonServiceNotDescribed = "not-described"
	reasonServiceTruncated    = "truncated"
	// reasonDatabaseDataUnknown is a service that runs a database and whose
	// data directory nothing found. It is a reason for a yes, not for an
	// unknown: the service holds data either way, and the reason says the
	// paths beside it are not where that data lives.
	reasonDatabaseDataUnknown = "database-data-unknown"
)

// signalDatabaseDataDirectory is the one signal with a meaning the verdict
// turns on: it is the database's own directory, read from how the process was
// started, so a database report carrying it has said where the data is.
const signalDatabaseDataDirectory = "database-data-directory"

// servicePathLimit and serviceNameLimit bound what one reported service may
// carry into a response. The agent bounds its own report; these bound what a
// report that ignored its caps can make the server hold.
const (
	servicePathLimit = 16
	serviceListLimit = 16
	serviceNameLimit = 128
)

// allowedServicesLimit bounds the allow list one host may make the server
// hold. The agent bounds its own report; this bounds a report that ignored its
// cap. Sixty-four is the agent's own number.
const allowedServicesLimit = 64

// readServiceRuntime reads the systemd properties one unit row carries. It is
// three-valued throughout, like the rest of this file: a key that is not there
// is not a zero, and a value outside a closed vocabulary is read as nothing
// reported rather than passed through, so nothing downstream has to know which
// words systemd actually uses.
//
// Reported is true as soon as the row carried any of them, which is what says
// a unit was described at all. A container row carries none, and so does every
// row from an agent older than this contract.
func readServiceRuntime(row map[string]any) domain.ServiceRuntime {
	runtime := domain.ServiceRuntime{}
	if raw, carries := row["restarts"]; carries {
		// systemd counts up from zero and never reports a negative, so a
		// negative is a report nobody should read rather than a count.
		if count, err := strconv.Atoi(fmt.Sprint(raw)); err == nil && count >= 0 {
			runtime.Restarts = &count
			runtime.Reported = true
		}
	}
	if result := stringField(row, "result"); domain.ValidServiceResult(result) {
		runtime.Result = result
		runtime.Reported = true
	}
	if state := stringField(row, "unitFileState"); domain.ValidServiceUnitFileState(state) {
		runtime.UnitFileState = state
		runtime.Reported = true
	}
	// Both stamps are the node's own clock. An unparseable or empty value is
	// absent, never a zero: systemd prints nothing after the "=" for a unit
	// that has never been in that state, and that is very common.
	if stamp := readNodeStamp(row, "activeEnterAt"); stamp != nil {
		runtime.ActiveEnterAt = stamp
		runtime.Reported = true
	}
	if stamp := readNodeStamp(row, "inactiveEnterAt"); stamp != nil {
		runtime.InactiveEnterAt = stamp
		runtime.Reported = true
	}
	// A row that carried one of the five keys but nothing readable in it was
	// still described, so the question is open rather than unasked.
	for _, key := range []string{"restarts", "result", "unitFileState", "activeEnterAt", "inactiveEnterAt"} {
		if _, carries := row[key]; carries {
			runtime.Reported = true
		}
	}
	return runtime
}

func readNodeStamp(row map[string]any, key string) *time.Time {
	parsed, err := time.Parse(time.RFC3339, stringField(row, key))
	if err != nil {
		return nil
	}
	stamp := parsed.UTC()
	return &stamp
}

// readAllowedServices is the allow list the node's agent reported, and whether
// it reported one at all. The three values matter: nil and false is an agent
// that did not say, which is never read as "no"; an empty list and true is an
// agent that said nothing is allowed, which is an answer.
func readAllowedServices(data map[string]any) ([]string, bool) {
	raw, carries := data["allowedServices"]
	if !carries {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	names := []string{}
	for _, item := range items {
		name, ok := item.(string)
		if !ok || name == "" || len(name) > serviceNameLimit || slices.Contains(names, name) {
			continue
		}
		if names = append(names, name); len(names) == allowedServicesLimit {
			break
		}
	}
	slices.Sort(names)
	return names, true
}

// What a node's report can say about its services, in one word. Three
// booleans would express eleven states that must never occur, and the
// precedence between them is a decision about what is true: resolved here
// once, rather than in every client that reads a services list.
const (
	// serviceStatusOK is a live report from an agent that reports discovery.
	// Only here does an empty list mean the node runs nothing stateful.
	serviceStatusOK = "ok"
	// serviceStatusStale is a report past twice the collection cadence. It
	// says nothing about now, whatever it carries.
	serviceStatusStale = "stale"
	// serviceStatusNotReported is an agent older than service discovery. Its
	// node is not a node holding nothing.
	serviceStatusNotReported = "not-reported"
	// serviceStatusUnreadable is an agent that reports discovery and sent no
	// list: systemctl was not read.
	serviceStatusUnreadable = "unreadable"
)

// serviceReport is what one node's latest inventory says about its services.
type serviceReport struct {
	services []domain.NodeService
	// status is what this report can say, in one of the four words above.
	status string
	// discovery says the agent reports service discovery at all. It decides
	// how a row with no detail reads, which is why it is kept apart from
	// status: a stale report from a discovery agent is still stale.
	discovery bool
	// rows is every name the agent's list carried, described or not. A
	// confirmed service absent from it has disappeared; one in it carrying no
	// detail has only left the agent's DR filter.
	rows      map[string]reportedUnit
	truncated bool
	// containersUnreadable are the node's container runtimes that are
	// installed and would not answer. Their containers are missing from the
	// list, so the list is partial in the same way a truncated one is: an
	// empty services table on such a node is not a node running nothing.
	containersUnreadable []string
}

// containerRuntimeLimit and containerRuntimeNameLimit bound what one report's
// unreadable runtimes may make the server hold. The agent asks four runtimes
// by name; a report naming more is not describing runtimes.
const (
	containerRuntimeLimit     = 8
	containerRuntimeNameLimit = 32
)

// readUnreadableRuntimes reads the container runtimes a node says it could not
// list. A name is machine text from the node, so it is bounded here.
func readUnreadableRuntimes(data map[string]any) []string {
	names := []string{}
	for _, item := range listField(data, "containerRuntimesUnreadable") {
		name, ok := item.(string)
		if !ok || name == "" || len(name) > containerRuntimeNameLimit || slices.Contains(names, name) {
			continue
		}
		if names = append(names, name); len(names) == containerRuntimeLimit {
			break
		}
	}
	return names
}

// readServices parses a node's services out of one decoded inventory.
// discovers says the agent advertises the services capability.
//
// It is a pure function over the report so it tests without a server, and it
// is where the agent's ambiguous wire shape becomes an unambiguous model: a
// missing dataPaths key, a null one and an empty one are three different
// things on the wire and are three different verdicts here, while every list
// it returns is a list so no reader has to check for null.
//
// The list the agent sends is much longer than the list this returns. The
// agent keeps reporting every unit, because a unit it stopped listing would
// read as absent to a service alert rule watching it; its DR filter decides
// only which units carry discovery detail. A unit with a null dataPaths and no
// unreadable reason is one outside that filter - a oneshot, a transient unit,
// a unit file that is gone - and is left out here. Nothing is unknown about
// it; it is not a service this model is about.
func readServices(data map[string]any, discovers bool) serviceReport {
	rows, listed := reportedRows(data, "services")
	report := serviceReport{services: []domain.NodeService{}, discovery: discovers, rows: map[string]reportedUnit{}}
	report.truncated, _ = data["servicesTruncated"].(bool)
	report.containersUnreadable = readUnreadableRuntimes(data)
	for _, row := range rows {
		if _, carries := row["dataPaths"]; carries {
			report.discovery = true
		}
		if name := stringField(row, "name"); name != "" {
			report.rows[name] = reportedUnit{load: stringField(row, "load"), active: stringField(row, "active"), sub: stringField(row, "sub")}
		}
	}
	switch {
	case !report.discovery:
		report.status = serviceStatusNotReported
	case !listed:
		report.status = serviceStatusUnreadable
	default:
		report.status = serviceStatusOK
	}
	for _, row := range rows {
		name, _ := row["name"].(string)
		if name == "" || len(name) > serviceNameLimit {
			continue
		}
		service := domain.NodeService{
			Name:              name,
			Kind:              domain.ObserveServiceKind(stringField(row, "kind")),
			State:             observeServiceState(row),
			Sub:               stringField(row, "sub"),
			ContainerID:       stringField(row, "containerId"),
			Image:             stringField(row, "image"),
			Unreadable:        stringField(row, "unreadable"),
			DataPaths:         []domain.ServicePath{},
			ConfigPaths:       []domain.ServicePath{},
			DependsOn:         []string{},
			NeedsMounts:       []string{},
			OperatorDataPaths: []string{},
			HealthCheck:       domain.ServiceHealthCheck{Type: domain.HealthCheckNone},
			Runtime:           readServiceRuntime(row),
		}
		if database := stringField(row, "database"); len(database) <= serviceNameLimit {
			service.Database = database
		}
		service.Truncated, _ = row["truncated"].(bool)
		if port, err := strconv.Atoi(fmt.Sprint(row["listenPort"])); err == nil && port > 0 && port <= 65535 {
			service.ListenPort = port
		}
		// An agent older than service discovery sends the four list-units
		// columns and nothing else. Every service it reports is listed with
		// the question open, because what each holds was never looked at.
		if !report.discovery {
			service.StatefulCandidate, service.StatefulReason = domain.StatefulUnknown, reasonAgentUpdate
			report.services = append(report.services, service)
			continue
		}
		raw, carries := row["dataPaths"]
		paths, enriched := raw.([]any)
		switch {
		case !carries:
			// A row with no key at all in a report that otherwise carries
			// discovery: nothing says this unit was looked at.
			continue
		case enriched:
			service.DataPaths = readServicePaths(paths)
			service.ConfigPaths = readServicePaths(listField(row, "configPaths"))
			service.DependsOn = readServiceList(row, "dependsOn")
			service.NeedsMounts = readServiceList(row, "needsMounts")
			service.StatefulCandidate, service.StatefulReason, service.DatabaseDataUnknown = statefulVerdict(service.DataPaths, service.Database)
		case service.Unreadable != "" && service.Database != "":
			// Nothing could be read of this one, and it does not have to be: a
			// service running a database holds data whatever its mounts would
			// have said. The unreadable reason rides along beside the verdict.
			service.StatefulCandidate, service.StatefulReason, service.DatabaseDataUnknown = statefulVerdict(nil, service.Database)
		case service.Unreadable != "":
			// Enriched, and the unit's properties or the container's mounts
			// would not be read. Unreadable is not empty.
			service.StatefulCandidate, service.StatefulReason = domain.StatefulUnknown, service.Unreadable
		default:
			// Null with no reason: a unit outside the agent's DR filter.
			continue
		}
		report.services = append(report.services, service)
	}
	sort.Slice(report.services, func(i, j int) bool { return report.services[i].Name < report.services[j].Name })
	return report
}

// observeServiceState is what a reported service was last seen doing. A row
// with no active state at all is unknown rather than inactive: a container
// listed by a runtime that would not say whether it runs is not a stopped
// container. A unit the node does not have is still absent, because that is
// known.
func observeServiceState(row map[string]any) domain.ServiceState {
	active := stringField(row, "active")
	state := domain.ObserveService(stringField(row, "load"), active)
	if active == "" && state != domain.ServiceAbsent {
		return domain.ServiceStateUnknown
	}
	return state
}

// statefulVerdict is whether a service holds data a recovery would have to
// bring with it, derived from its data paths and the database it runs every
// time it is read rather than stored beside them. One source of truth: the
// report says it.
//
// A service running a database holds data wherever that data is. The packaged
// mysqld, mariadbd and redis-server are started from a config file with no
// path on the command line, so the data directory is genuinely unknown and the
// paths that were found -- a config directory, a log directory, the runtime's
// own volume -- are not it. Deriving "no" from that is the one mistake this
// model exists to avoid, so a database with no data directory is a yes whose
// reason says the directory was not found, and an operator fills it in. The
// third result is that fact, kept so the console can say it in words rather
// than by reading the reason back apart.
func statefulVerdict(paths []domain.ServicePath, database string) (domain.StatefulCandidate, string, bool) {
	signals := []string{}
	for _, candidate := range paths {
		if candidate.Signal != "" && !slices.Contains(signals, candidate.Signal) {
			signals = append(signals, candidate.Signal)
		}
	}
	if database != "" && !slices.Contains(signals, signalDatabaseDataDirectory) {
		return domain.StatefulYes, strings.Join(append(signals, reasonDatabaseDataUnknown), ", "), true
	}
	if len(paths) == 0 {
		return domain.StatefulNo, "", false
	}
	return domain.StatefulYes, strings.Join(signals, ", "), false
}

func stringField(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func listField(row map[string]any, key string) []any {
	value, _ := row[key].([]any)
	return value
}

// readServicePaths reads a path list, each path with the signal that found it.
// A path without a signal is dropped: a candidate data directory with nothing
// behind it is a claim an operator cannot judge.
func readServicePaths(raw []any) []domain.ServicePath {
	paths := []domain.ServicePath{}
	for _, item := range raw {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		candidate := domain.ServicePath{Path: stringField(row, "path"), Signal: stringField(row, "signal")}
		if candidate.Path == "" || candidate.Signal == "" || len(candidate.Path) > pathLimit {
			continue
		}
		if slices.ContainsFunc(paths, func(seen domain.ServicePath) bool { return seen.Path == candidate.Path }) {
			continue
		}
		if paths = append(paths, candidate); len(paths) == servicePathLimit {
			break
		}
	}
	return paths
}

func readServiceList(row map[string]any, key string) []string {
	values := []string{}
	for _, item := range listField(row, key) {
		value, ok := item.(string)
		if !ok || value == "" || len(value) > pathLimit || slices.Contains(values, value) {
			continue
		}
		if values = append(values, value); len(values) == serviceListLimit {
			break
		}
	}
	return values
}

// withDecisions puts what operators decided beside what the agent discovered,
// and adds a row for each confirmed service this report no longer carries. The
// two never overwrite each other: a decision is only ever read onto the
// operator's own fields, so a new report cannot undo a confirmation and a
// confirmation cannot restate a discovered fact.
func withDecisions(report serviceReport, decisions map[string]domain.ServiceDecision, observedAt time.Time) []domain.NodeService {
	seen := observedAt
	services := make([]domain.NodeService, 0, len(report.services)+len(decisions))
	for _, service := range report.services {
		decision, confirmed := decisions[service.Name]
		if confirmed {
			service = confirm(service, decision)
		}
		if !seen.IsZero() {
			service.LastSeenAt = &seen
		}
		services = append(services, service)
	}
	// A confirmed service the current report does not carry at all is shown
	// as missing rather than deleted: an operator's decision outlives the
	// service going away, and its absence is the news. One the report still
	// lists but no longer describes has not disappeared; it has left the
	// agent's DR filter, usually because a grown host hit the describe cap,
	// and calling that missing would raise a false alarm in the one direction
	// this model exists to avoid. While the list is unknown nothing is
	// missing, because nothing is known.
	if report.status == serviceStatusOK {
		for name, decision := range decisions {
			if slices.ContainsFunc(report.services, func(service domain.NodeService) bool { return service.Name == name }) {
				continue
			}
			row, stillListed := report.rows[name]
			if !stillListed {
				services = append(services, confirm(missingService(name, decision), decision))
				continue
			}
			// It is still listed, so it is still there: its last-seen moment
			// is this report's, as for any service the report carries.
			undescribed := confirm(undescribedService(name, decision, row, report.truncated), decision)
			if !seen.IsZero() {
				undescribed.LastSeenAt = &seen
			}
			services = append(services, undescribed)
		}
	}
	sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
	return services
}

// confirm reads an operator's decision onto a service's operator fields.
func confirm(service domain.NodeService, decision domain.ServiceDecision) domain.NodeService {
	service.Confirmed = true
	service.ConfirmedBy = decision.ConfirmedBy
	service.OperatorStateful = decision.Stateful
	service.OperatorNote = decision.Note
	service.OperatorDataPaths = decision.DataPaths
	if service.OperatorDataPaths == nil {
		service.OperatorDataPaths = []string{}
	}
	service.HealthCheck = domain.ServiceHealthCheck{Type: decision.HealthCheck.EffectiveType(), Port: decision.HealthCheck.Port}
	if !decision.ConfirmedAt.IsZero() {
		confirmedAt := decision.ConfirmedAt
		service.ConfirmedAt = &confirmedAt
	}
	if !decision.FirstSeenAt.IsZero() {
		firstSeenAt := decision.FirstSeenAt
		service.FirstSeenAt = &firstSeenAt
	}
	if !decision.LastSeenAt.IsZero() {
		lastSeenAt := decision.LastSeenAt
		service.LastSeenAt = &lastSeenAt
	}
	return service
}

// runsServices reports whether a resource is the thing an agent runs on, which
// is the only thing that has a service list.
//
// Every process, container and VM the inventory materializes carries the
// reporting agent's AgentID, exactly as its node does. Reading a service list
// off AgentID alone therefore answers a node's whole list once per resource
// that shares the agent: on one host with 38 processes the fleet list came
// back 39 times over, attributing the node's services to process rows. Only
// the node resource is typed node or hypervisor, so the type is the question
// to ask.
func runsServices(resource domain.Resource) bool {
	return resource.Type == domain.ResourceNode || resource.Type == domain.ResourceHypervisor
}

// nodeServices reads one node's services: what its latest inventory discovered
// and what operators decided about each.
func (s *Server) nodeServices(resource domain.Resource, now time.Time) (serviceReport, []domain.NodeService, domain.AgentInventory) {
	inventory, _ := s.store.Inventory(resource.AgentID)
	report, services := s.nodeServicesWith(resource, now, s.store.ServiceDecisionsByNode())
	return report, services, inventory
}

// nodeServicesWith is nodeServices with the fleet's service decisions already
// read. Reading them is a pass over every decision the site holds, so a job
// that walks every node reads them once instead of once a node.
func (s *Server) nodeServicesWith(resource domain.Resource, now time.Time, decisions map[string]map[string]domain.ServiceDecision) (serviceReport, []domain.NodeService) {
	inventory, _ := s.store.Inventory(resource.AgentID)
	stale := inventoryStale(inventory, now)
	data := inventory.Data
	if stale {
		data = nil
	}
	report := readServices(data, s.agentDiscoversServices(resource.AgentID))
	// A report too old to speak for now is stale whatever else it is, so the
	// one word says that rather than what the agent can do.
	if stale {
		report.status = serviceStatusStale
	}
	return report, withDecisions(report, decisions[resource.ID], inventory.ObservedAt)
}

func (s *Server) agentDiscoversServices(agentID string) bool {
	agent, ok := s.store.Agent(agentID)
	return ok && slices.Contains(agent.Capabilities, serviceCapability)
}

// listResourceServices is what runs on one node and which of it holds data a
// recovery would have to bring along. A node whose agent does not report
// service discovery, whose report carries no services list, or whose report is
// too old to speak for now answers no services and says in one word which of
// the three it is, rather than answering that the node holds nothing.
func (s *Server) listResourceServices(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !runsServices(resource) {
		writeError(w, http.StatusNotFound, "not_found", "only a node or hypervisor runs services")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "read", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	report, items, inventory := s.nodeServices(resource, time.Now().UTC())
	var observedAt *time.Time
	if !inventory.ObservedAt.IsZero() {
		observedAt = &inventory.ObservedAt
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "observedAt": observedAt, "status": report.status, "truncated": report.truncated,
		"containerRuntimesUnreadable": report.containersUnreadable,
	})
}

// fleetService is one service on one node as the fleet list returns it.
type fleetService struct {
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	SiteID   string `json:"siteId"`
	SiteName string `json:"siteName"`
	// GroupID and GroupName are the protection group this service is in, and
	// are empty for one in none. A service that holds data and is in no group
	// is the first thing a customer has to see, so the row says which it is
	// rather than leaving the console to join two lists.
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	domain.NodeService
}

// listServices is every service the caller's nodes run, for the one question a
// site has to answer before a recovery: what runs here and what holds data.
// unknownNodes counts the caller's nodes that could not answer in full: no
// discovery, no list, a report too old to speak for now, a list cut short at
// the agent's cap, or a container runtime that would not answer. An operator reading an empty list can then tell "nothing
// here" from "nobody said", and a count above zero means the list is partial.
func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, 1000)
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	site := r.URL.Query().Get("site")
	group := r.URL.Query().Get("group")
	kind := r.URL.Query().Get("kind")
	stateful := r.URL.Query().Get("stateful")
	state := r.URL.Query().Get("state")
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	now := time.Now().UTC()
	// One pass over the fleet's scopes, rather than one scope resolution per
	// row: asking per row scans every membership and relation.
	allowed := s.resourceAuthorizer(r, "services", "read")
	nodeSites := s.store.NodeSites()
	siteNames := map[string]string{}
	for _, stored := range s.store.ListSites() {
		siteNames[stored.ID] = stored.Name
	}
	serviceGroups := s.store.ServiceProtectionGroups()
	groupNames := map[string]string{}
	for _, stored := range s.store.ListProtectionGroups() {
		groupNames[stored.ID] = stored.Name
	}
	items, unknown := []fleetService{}, 0
	for _, resource := range s.store.ListResources() {
		if resource.AgentID == "" || !runsServices(resource) || !allowed(resource.ID) {
			continue
		}
		siteID := nodeSites[resource.ID]
		if site != "" && siteID != site {
			continue
		}
		report, services, _ := s.nodeServices(resource, now)
		if report.status != serviceStatusOK || report.truncated || len(report.containersUnreadable) > 0 {
			unknown++
		}
		for _, service := range services {
			if !matchesServiceFilters(service, kind, stateful, state, query, resource) {
				continue
			}
			groupID := serviceGroups[domain.ProtectionMemberKey(resource.ID, service.Name)]
			if !matchesGroupFilter(group, groupID) {
				continue
			}
			items = append(items, fleetService{
				NodeID: resource.ID, NodeName: resource.DisplayName(), SiteID: siteID, SiteName: siteNames[siteID],
				GroupID: groupID, GroupName: groupNames[groupID], NodeService: service,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].NodeName != items[j].NodeName {
			return items[i].NodeName < items[j].NodeName
		}
		return items[i].Name < items[j].Name
	})
	total := len(items)
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	response := map[string]any{"items": items[offset:end], "total": total, "limit": limit, "offset": offset, "unknownNodes": unknown}
	if end < total {
		response["nextOffset"] = end
	}
	writeJSON(w, http.StatusOK, response)
}

// matchesGroupFilter applies the group filter to one row. "none" is the one
// that matters: a service that holds data and no group protects is what an
// operator opens this list to find.
func matchesGroupFilter(filter, groupID string) bool {
	switch filter {
	case "":
		return true
	case "none":
		return groupID == ""
	default:
		return groupID == filter
	}
}

// matchesServiceFilters applies the fleet list's filters to one row. stateful
// matches the verdict an operator would act on: their own correction where
// they made one, the derived verdict where they did not.
func matchesServiceFilters(service domain.NodeService, kind, stateful, state, query string, resource domain.Resource) bool {
	if kind != "" && string(service.Kind) != kind {
		return false
	}
	if state != "" && string(service.State) != state {
		return false
	}
	if stateful != "" {
		verdict := service.StatefulCandidate
		if service.OperatorStateful != "" {
			verdict = service.OperatorStateful
		}
		if string(verdict) != stateful {
			return false
		}
	}
	if query == "" {
		return true
	}
	searchable := strings.ToLower(service.Name + " " + service.Image + " " + resource.Name + " " + resource.Alias)
	for _, path := range service.DataPaths {
		searchable += " " + strings.ToLower(path.Path)
	}
	for _, path := range service.OperatorDataPaths {
		searchable += " " + strings.ToLower(path)
	}
	return strings.Contains(searchable, query)
}
