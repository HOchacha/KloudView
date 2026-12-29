package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// serviceNoteLimit bounds what an operator writes beside a decision: a
// sentence or two and a ticket number, as a rule's reason is bounded.
const serviceNoteLimit = 1000

// serviceDecisionInput is what an operator sends when they confirm or correct
// one service. It carries only their own fields: a report's discovered facts
// are never written here, so a confirmation cannot restate one and a report
// cannot undo a confirmation.
type serviceDecisionInput struct {
	Stateful    domain.StatefulCandidate  `json:"operatorStateful"`
	DataPaths   []string                  `json:"operatorDataPaths"`
	Note        string                    `json:"operatorNote"`
	HealthCheck domain.ServiceHealthCheck `json:"healthCheck"`
}

// confirmResourceService records an operator confirming or correcting what one
// service holds, which is the decision this whole model rests on.
//
// It writes the whole decision, so a field left out is cleared: sending an
// empty operatorStateful and an empty operatorDataPaths returns the service to
// its discovered verdict, which is how a correction made in error is undone.
// Sending the same body twice leaves the same record.
func (s *Server) confirmResourceService(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !s.authorizeResourceTarget(r, "services", "update", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	var input serviceDecisionInput
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	name := r.PathValue("service")
	if code, err := validateServiceDecision(name, &input); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	now := time.Now().UTC()
	report, _, inventory := s.nodeServices(resource, now)
	reported, isReported := serviceNamed(report, name)
	decision := domain.ServiceDecision{
		NodeID: resource.ID, Service: name, Kind: reported.Kind,
		Stateful: input.Stateful, DataPaths: input.DataPaths, Note: input.Note, HealthCheck: input.HealthCheck,
		ConfirmedBy: s.subjectFromRequest(r), ConfirmedAt: now,
	}
	before, existed := s.store.ServiceDecision(resource.ID, name)
	if existed {
		// What an operator cannot restate stays as it was: the service has
		// been there since it was first confirmed, whoever confirms it again.
		decision.FirstSeenAt, decision.LastSeenAt = before.FirstSeenAt, before.LastSeenAt
		if decision.Kind == "" {
			decision.Kind = before.Kind
		}
	}
	// A service the report still lists is here now, whether or not the report
	// goes on to describe it: being dropped from the agent's DR filter is not
	// disappearing. One the report does not list at all is confirmed without a
	// sighting, and carries no first-seen moment rather than a made-up one.
	row, stillListed := report.rows[name]
	if (isReported || stillListed) && !inventory.ObservedAt.IsZero() {
		if decision.FirstSeenAt.IsZero() {
			decision.FirstSeenAt = inventory.ObservedAt
		}
		decision.LastSeenAt = inventory.ObservedAt
	}
	stored := s.store.PutServiceDecision(decision)
	s.recordServiceDecision(r, resource, stored, existed, before)
	// What this answer may call missing is what a read of the same node would,
	// because the console draws this reply in place of the row it just sent:
	// disagreeing here paints a running service red until the next refresh.
	// Missing is a claim only a readable report earns.
	service := reported
	switch {
	case isReported:
	case stillListed:
		service = undescribedService(name, stored, row, report.truncated)
	case report.status == serviceStatusOK:
		service = missingService(name, stored)
	default:
		// The report does not speak for now, so nothing about this service is
		// known -- least of all that it is gone.
		service = missingService(name, stored)
		service.Missing, service.State, service.StatefulReason = false, domain.ServiceStateUnknown, ""
		if !report.discovery {
			service.StatefulReason = reasonAgentUpdate
		}
	}
	writeJSON(w, http.StatusOK, confirm(service, stored))
}

// serviceNamed is one service of a parsed report.
func serviceNamed(report serviceReport, name string) (domain.NodeService, bool) {
	for _, service := range report.services {
		if service.Name == name {
			return service, true
		}
	}
	return domain.NodeService{}, false
}

// recordServiceDecision writes one decision to the audit log, naming the
// fields the operator corrected. Modelled on recordRuleChange: a decision that
// changes what a recovery would protect is a change worth naming field by
// field, not a bare "a PUT succeeded".
func (s *Server) recordServiceDecision(r *http.Request, resource domain.Resource, after domain.ServiceDecision, existed bool, before domain.ServiceDecision) {
	change := "confirmed"
	var previous *domain.ServiceDecision
	if existed {
		change, previous = "updated", &before
	}
	fields := diffFields(decisionFields(previous), decisionFields(&after))
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditServiceDecision, Target: servicePath(resource.ID, after.Service), Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"resourceId": resource.ID, "scope": r.Header.Get("X-KloudView-Scope"),
			"service": auditCut(after.Service, ruleValueLimit), "change": change,
			"fields": plainJSON(fields),
		},
	})
}

func servicePath(nodeID, service string) string {
	return "/api/v1/resources/" + nodeID + "/services/" + service
}

// decisionFields is what an operator decided, by JSON name: what they can set,
// and nothing the server stamps. A nil decision is one that did not exist, so
// every field reads as added.
func decisionFields(decision *domain.ServiceDecision) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if decision == nil {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(decision)), &fields)
	for _, name := range []string{"nodeId", "service", "kind", "confirmedBy", "confirmedAt", "firstSeenAt", "lastSeenAt"} {
		delete(fields, name)
	}
	return fields
}

// missingService is the row for a confirmed service no current report carries.
func missingService(name string, decision domain.ServiceDecision) domain.NodeService {
	return domain.NodeService{
		Name: name, Kind: decision.Kind, State: domain.ServiceAbsent, Missing: true,
		StatefulCandidate: domain.StatefulUnknown, StatefulReason: reasonServiceMissing,
		DataPaths: []domain.ServicePath{}, ConfigPaths: []domain.ServicePath{},
		DependsOn: []string{}, NeedsMounts: []string{}, OperatorDataPaths: []string{},
	}
}

// undescribedService is the row for a confirmed service a report still lists
// but no longer describes. It has not disappeared, so it is not missing; what
// it holds is simply unknown again.
func undescribedService(name string, decision domain.ServiceDecision, row reportedUnit, truncated bool) domain.NodeService {
	reason := reasonServiceNotDescribed
	if truncated {
		reason = reasonServiceTruncated
	}
	state := domain.ObserveService(row.load, row.active)
	if row.active == "" && state != domain.ServiceAbsent {
		state = domain.ServiceStateUnknown
	}
	return domain.NodeService{
		Name: name, Kind: decision.Kind, State: state, Sub: row.sub,
		StatefulCandidate: domain.StatefulUnknown, StatefulReason: reason,
		DataPaths: []domain.ServicePath{}, ConfigPaths: []domain.ServicePath{},
		DependsOn: []string{}, NeedsMounts: []string{}, OperatorDataPaths: []string{},
	}
}

// validateServiceDecision answers for a service name in a path and the
// decision an operator wrote about it.
func validateServiceDecision(name string, input *serviceDecisionInput) (string, error) {
	if !validServiceName(name) {
		return "invalid_service", fmt.Errorf("a service name is 1 to %d characters of letters, digits, and . _ - @ :", serviceNameLimit)
	}
	if input.Stateful != "" && !input.Stateful.Valid() {
		return "invalid_stateful", fmt.Errorf("operatorStateful is %s, %s, %s, or empty to accept the discovered verdict", domain.StatefulYes, domain.StatefulNo, domain.StatefulUnknown)
	}
	if len(input.DataPaths) > servicePathLimit {
		return "too_many_paths", fmt.Errorf("a service carries at most %d data paths", servicePathLimit)
	}
	seen := map[string]bool{}
	for _, value := range input.DataPaths {
		if !absolutePath(value) {
			return "invalid_path", fmt.Errorf("invalid data path %q: give an absolute path such as /var/lib/mysql", value)
		}
		if seen[value] {
			return "invalid_path", fmt.Errorf("data path %s is listed twice", value)
		}
		seen[value] = true
	}
	if len(input.Note) > serviceNoteLimit {
		return "invalid_note", fmt.Errorf("operatorNote is longer than %d characters", serviceNoteLimit)
	}
	if input.HealthCheck.Type == "" {
		input.HealthCheck.Type = domain.HealthCheckNone
	}
	if !domain.ValidHealthCheckType(input.HealthCheck.Type) {
		return "invalid_health_check", fmt.Errorf("a health check is %s, %s, %s or %s", domain.HealthCheckNone, domain.HealthCheckUnitActive, domain.HealthCheckListenPort, domain.HealthCheckHTTP)
	}
	needsPort := input.HealthCheck.Type == domain.HealthCheckListenPort || input.HealthCheck.Type == domain.HealthCheckHTTP
	if needsPort && (input.HealthCheck.Port < 1 || input.HealthCheck.Port > 65535) {
		return "invalid_health_check", fmt.Errorf("a %s check needs a port of 1 to 65535", input.HealthCheck.Type)
	}
	if !needsPort && input.HealthCheck.Port != 0 {
		return "invalid_health_check", fmt.Errorf("a port is given only for a %s or %s check", domain.HealthCheckListenPort, domain.HealthCheckHTTP)
	}
	if input.DataPaths == nil {
		input.DataPaths = []string{}
	}
	return "", nil
}

// validServiceName is what a host can call a service: a systemd unit, template
// instance included, or a container name. The key a decision is stored under
// joins the node and the service with "|", which no such name carries, and a
// name with a slash or a space is not one systemd or a runtime would report.
func validServiceName(name string) bool {
	if name == "" || len(name) > serviceNameLimit {
		return false
	}
	return !slices.ContainsFunc([]rune(name), func(letter rune) bool {
		switch {
		case letter >= 'a' && letter <= 'z', letter >= 'A' && letter <= 'Z', letter >= '0' && letter <= '9':
			return false
		case letter == '.' || letter == '_' || letter == '-' || letter == '@' || letter == ':':
			return false
		}
		return true
	})
}

// seeServices moves the last-seen moment of this node's confirmed services
// that a new report still carries. A confirmed service a report no longer
// carries keeps the moment it was last there, which is what lets it read as
// missing rather than as never having existed.
//
// It goes by every name the report listed, described or not: a service that
// has left the agent's DR filter is still running, so it has still been seen.
func (s *Server) seeServices(inventory domain.AgentInventory) {
	report := readServices(inventory.Data, s.agentDiscoversServices(inventory.AgentID))
	names := make([]string, 0, len(report.rows))
	for name := range report.rows {
		names = append(names, name)
	}
	s.store.SeeServices(inventory.NodeID, names, inventory.ObservedAt)
}
