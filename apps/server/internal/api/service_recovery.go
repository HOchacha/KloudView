package api

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The proposal: what is wrong with one service, which written procedure fits,
// whether this host will even allow the restart, and what would stop it. It
// starts nothing. An operator reads it, and then asks for a run if they want
// one.
//
// This file is also the boundary where the node's report becomes the pure input
// the diagnosis rules read. Nothing in domain reads a store, and nothing here
// decides a verdict.

// serviceFacts builds a diagnosis's input from one node's latest inventory, its
// latest metric sample and its agent's heartbeat.
func (s *Server) serviceFacts(resource domain.Resource, unit string, now time.Time) domain.ServiceFacts {
	report, services, inventory := s.nodeServices(resource, now)
	facts := domain.ServiceFacts{
		Now:         now,
		NodeID:      resource.ID,
		Known:       report.status == serviceStatusOK,
		InventoryAt: inventory.ObservedAt,
		Resources:   s.resourcePressure(resource.ID, now),
	}
	if agent, ok := s.store.Agent(resource.AgentID); ok {
		facts.AgentSeenAt = agent.LastSeenAt
	}
	index := map[string]domain.NodeService{}
	for _, service := range services {
		index[service.Name] = service
	}
	service, described := index[unit]
	row, listed := report.rows[unit]
	switch {
	case described:
		facts.Service = service
		facts.Confirmed = service.Confirmed
	case listed && row.load != "":
		// The node lists this unit; only the services model leaves it out,
		// because it is a oneshot or a transient unit. "Not a service this
		// product recovers" is not the claim "the node does not have it", and
		// answering the second is how an operator reaches a dead end: the
		// dependency procedure's whole output is "recover kv-prep.service
		// first", and asking about that unit used to say nobody knew whether
		// it was stopped or had never been installed, and offer nothing. The
		// two screens disagreed about one unit on one report.
		//
		// So a subject is read from the node's list the same way a dependency
		// is. It carries the state and no discovery detail, which is honest:
		// nobody looked at what it holds or what it needs.
		facts.Service = domain.NodeService{
			Name: unit, Kind: domain.ServiceUnit, State: domain.ObserveService(row.load, row.active),
		}
	default:
		// The node has a list and this unit is not in it. That is a fact about
		// the list, not about the service: systemd releases a cleanly stopped
		// unit nothing references, so absent covers "never installed" and
		// "stopped and let go" alike, and the rules say which they can tell.
		facts.Service = domain.NodeService{Name: unit, Kind: domain.ServiceUnit, State: domain.ServiceAbsent}
	}
	facts.Dependencies, facts.DependencyCycle = domain.ResolveDependencies(facts.Service, serviceGraph(index, report, inventory))
	return facts
}

// serviceGraph is the node's own report of its units and mounts, which is the
// only thing a dependency is resolved against.
func serviceGraph(index map[string]domain.NodeService, report serviceReport, inventory domain.AgentInventory) domain.ServiceGraph {
	// Every unit the node LISTED, which is more than the services model keeps.
	// The agent describes only the units a recovery is about, and the model
	// leaves the rest out as "not a service this product recovers": a oneshot,
	// a transient unit, a unit file that is gone.
	//
	// A dependency is one of those more often than not. A prep task, a
	// mount-prep unit, a database's check-dir unit are all oneshots, and when
	// one of them fails it is exactly what is holding the service down. Its
	// state is a fact the node reported either way, and it is the ONLY fact
	// that tells a blocked service from one somebody stopped -- measured on
	// systemd 255, the two are byte-for-byte identical in every property the
	// agent reads. Resolved against the described units alone, a service
	// blocked by a failed oneshot is diagnosed "stopped, and systemd recorded
	// no failure", and the product offers to restart a service that cannot
	// start while the thing that is broken goes unnamed. Found by running the
	// real agent against real units; the fixtures had described dependencies.
	//
	// Such a row carries the four columns and nothing else, so it enters as a
	// state and no edges of its own, which stops the walk there and is honest:
	// nobody looked at what it needs.
	units := make(map[string]domain.NodeService, len(report.rows)+len(index))
	for name, row := range report.rows {
		// A container has no unit file to load, so an empty load is what tells
		// one from a unit, and only a unit is ever named by a Requires=.
		if row.load == "" {
			continue
		}
		units[name] = domain.NodeService{
			Name: name, Kind: domain.ServiceUnit, State: domain.ObserveService(row.load, row.active),
		}
	}
	// A described unit overwrites its own bare row: it carries the same state
	// and its edges besides.
	maps.Copy(units, index)
	graph := domain.ServiceGraph{
		Services:      units,
		ServicesKnown: report.status == serviceStatusOK,
		Mounts:        map[string]bool{},
	}
	if mounts, ok := readReportedMounts(inventory.Data); ok && graph.ServicesKnown {
		graph.MountsKnown = true
		for path := range mounts.paths {
			graph.Mounts[path] = true
		}
	}
	return graph
}

// resourcePressure is every catalog reading of this node that is at or past the
// point where a restart cannot work. The names come from MetricCatalog and the
// readings go through the same gate the engine's own conditions do, so a
// reading nobody sent is not read as a zero.
func (s *Server) resourcePressure(nodeID string, now time.Time) []domain.ResourcePressure {
	facts := runFacts{server: s}
	pressure := []domain.ResourcePressure{}
	for _, reading := range []struct{ kind, metric string }{
		{"disk", domain.DiagnosisDiskMetric},
		{"inodes", domain.DiagnosisInodeMetric},
		{"memory", domain.DiagnosisMemoryMetric},
	} {
		value, observed, ok := facts.MetricValue(nodeID, reading.metric)
		if !ok || observed.At.IsZero() {
			continue
		}
		// A reading too old to speak for now says nothing about whether a
		// write would fail, so it is left out rather than acted on.
		if age := now.Sub(observed.At); age > domain.DefaultMetricMaxAge {
			continue
		}
		if value < domain.ResourceExhaustedPercent {
			continue
		}
		pressure = append(pressure, domain.ResourcePressure{
			Kind: reading.kind, Metric: reading.metric, Value: value,
			Threshold:  domain.ResourceExhaustedPercent,
			ObservedAt: observed.At,
			AgeSeconds: int(now.Sub(observed.At).Seconds()),
		})
	}
	return pressure
}

// serviceAllowance is whether this host's agent will restart this unit. The
// server reads the list and never writes it: there is no path in this product
// that widens an agent's allow list, which is what makes it a limit.
func (s *Server) serviceAllowance(nodeID, unit string) domain.ServiceAllowance {
	allowance := domain.ServiceAllowance{Setting: domain.AllowedServicesSetting, Current: []string{}}
	resource, ok := s.store.Resource(nodeID)
	if !ok || resource.AgentID == "" {
		return allowance
	}
	inventory, ok := s.store.Inventory(resource.AgentID)
	if !ok || inventory.Data == nil {
		return allowance
	}
	names, known := readAllowedServices(inventory.Data)
	if !known {
		return allowance
	}
	allowance.Known, allowance.Current = true, names
	// The agent matches on the name it was given, so both spellings of a unit
	// count: a list naming nginx allows nginx.service.
	bare := strings.TrimSuffix(unit, ".service")
	allowance.Allowed = slices.Contains(names, unit) || slices.Contains(names, bare)
	if !allowance.Allowed {
		widened := append(slices.Clone(names), unit)
		slices.Sort(widened)
		allowance.Change = fmt.Sprintf("%s=%s", domain.AllowedServicesSetting, strings.Join(widened, ","))
	}
	return allowance
}

// databaseCaution is what is known, and what is not, about restarting a service
// that runs a database. Nil for a service that runs none.
func (s *Server) databaseCaution(nodeID string, service domain.NodeService) *domain.DatabaseCaution {
	if service.Database == "" {
		return nil
	}
	caution := domain.DatabaseCaution{
		Program:              service.Database,
		DataPaths:            []string{},
		DataDirectoryUnknown: service.DatabaseDataUnknown,
		Confirmed:            service.Confirmed,
		Unknowns:             domain.DatabaseUnknowns(),
	}
	for _, path := range service.DataPaths {
		caution.DataPaths = append(caution.DataPaths, path.Path)
	}
	// An operator's own paths come first where they wrote any: they are the
	// correction, and a database's real data directory is very often something
	// only a person can say.
	for _, path := range service.OperatorDataPaths {
		if !slices.Contains(caution.DataPaths, path) {
			caution.DataPaths = append(caution.DataPaths, path)
		}
	}
	if siteID, ok := s.store.NodeSites()[nodeID]; ok {
		if site, found := s.store.Site(siteID); found {
			caution.SiteRole = string(site.EffectiveRole())
		}
	}
	return &caution
}

// builtinInput is what a built-in is filled in for, from one diagnosis.
func builtinInput(service domain.NodeService, result domain.ServiceDiagnosisResult, now time.Time) domain.BuiltinInput {
	input := domain.BuiltinInput{
		Service:      result.Service,
		HealthCheck:  service.HealthCheck.EffectiveType(),
		Port:         service.HealthCheck.Port,
		Dependencies: result.Dependencies,
		WatchSeconds: domain.DefaultServiceWatchSeconds,
		Now:          now,
	}
	// A service nobody chose a check for, but whose listening port the node
	// reported, still has one honest port to wait on.
	if input.Port == 0 && service.ListenPort > 0 && input.HealthCheck == domain.HealthCheckListenPort {
		input.Port = service.ListenPort
	}
	return input
}

// recoveryProcedure is the built-in that fits a verdict, already filled in, and
// nothing when none fits.
func recoveryProcedure(service domain.NodeService, result domain.ServiceDiagnosisResult, now time.Time) (domain.Runbook, bool) {
	id := domain.BuiltinForVerdict(result.Verdict, service.Database != "")
	if id == "" {
		return domain.Runbook{}, false
	}
	runbook, err := domain.BuiltinRunbook(id, builtinInput(service, result, now))
	if err != nil {
		return domain.Runbook{}, false
	}
	return runbook, true
}

// recoveryProcedureView is the procedure as the proposal returns it: in full,
// because the one approval at the top covers all of it and nobody should
// approve a procedure they have not read.
type recoveryProcedureView struct {
	ID      string               `json:"id"`
	Name    string               `json:"name"`
	Version int                  `json:"version"`
	Steps   []domain.RunbookStep `json:"steps"`
}

// getServiceRecovery answers the proposal for one service on one node. It is a
// read: it starts nothing, writes nothing, and the engine has no run to show
// for it afterwards.
func (s *Server) getServiceRecovery(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !runsServices(resource) {
		writeError(w, http.StatusNotFound, "not_found", "only a node or hypervisor runs services")
		return
	}
	if !s.authorizeResourceTarget(r, "services", "read", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("service"))
	if raw == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "service is required: a diagnosis is about one service")
		return
	}
	if !validServiceName(raw) {
		writeError(w, http.StatusBadRequest, "invalid_service", "that is not a service name")
		return
	}
	now := time.Now().UTC()
	unit := domain.ServiceUnitName(raw)
	facts := s.serviceFacts(resource, unit, now)
	result := domain.DiagnoseService(facts)

	response := map[string]any{
		"nodeId":              resource.ID,
		"service":             unit,
		"diagnosis":           result,
		"procedure":           nil,
		"allowList":           s.serviceAllowance(resource.ID, unit),
		"database":            s.databaseCaution(resource.ID, facts.Service),
		"recoverFirst":        result.RecoverFirst(),
		"watchSeconds":        domain.DefaultServiceWatchSeconds,
		"dependenciesLeftOut": domain.BuiltinDependenciesLeftOut(result.Dependencies),
		"refusals":            []runRefusal{},
	}
	runbook, fits := recoveryProcedure(facts.Service, result, now)
	if fits {
		response["procedure"] = recoveryProcedureView{
			ID: runbook.ID, Name: runbook.Name, Version: domain.RunbookVersion(runbook), Steps: runbook.Steps,
		}
		// What would stop it, said before anybody presses anything. It is the
		// same function the request itself calls, so the screen and the
		// refusal can never disagree.
		if s.runs != nil {
			response["refusals"] = s.checkRunPrerequisites(r.Context(), runbook, runRequest{TargetIDs: []string{resource.ID}}, now)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

// runSubject is what a recovery run records about what it was asked for. It is
// read once, here, and never recomputed: the record has to say what was decided
// on rather than what is true now.
func (s *Server) runSubject(resource domain.Resource, unit string, now time.Time) *domain.RunSubject {
	facts := s.serviceFacts(resource, unit, now)
	result := domain.DiagnoseService(facts)
	return &domain.RunSubject{
		NodeID:       resource.ID,
		Service:      unit,
		Diagnosis:    result,
		AllowList:    s.serviceAllowance(resource.ID, unit),
		Database:     s.databaseCaution(resource.ID, facts.Service),
		WatchSeconds: domain.DefaultServiceWatchSeconds,
	}
}
