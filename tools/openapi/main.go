package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var routePattern = regexp.MustCompile(`"(GET|POST|PUT|DELETE) (/[^" ]+)"`)
var parameterPattern = regexp.MustCompile(`\{([^}]+)\}`)

type operation struct {
	Tags        []string         `json:"tags"`
	OperationID string           `json:"operationId"`
	Summary     string           `json:"summary"`
	Parameters  []map[string]any `json:"parameters,omitempty"`
	RequestBody map[string]any   `json:"requestBody,omitempty"`
	Responses   map[string]any   `json:"responses"`
	Security    []map[string]any `json:"security,omitempty"`
}

type document struct {
	OpenAPI    string                          `json:"openapi"`
	Info       map[string]string               `json:"info"`
	Servers    []map[string]string             `json:"servers"`
	Paths      map[string]map[string]operation `json:"paths"`
	Components map[string]any                  `json:"components"`
}

func main() {
	check := flag.Bool("check", false, "verify generated document")
	output := flag.String("output", "docs/openapi.json", "document path")
	flag.Parse()
	data, err := generate(flag.Args())
	if err != nil {
		fatal(err)
	}
	if *check {
		current, err := os.ReadFile(*output)
		if err != nil {
			fatal(err)
		}
		if !bytes.Equal(bytes.TrimSpace(current), bytes.TrimSpace(data)) {
			fatal(fmt.Errorf("%s is stale; run make openapi", *output))
		}
		return
	}
	if err := os.WriteFile(*output, data, 0o644); err != nil {
		fatal(err)
	}
}

func generate(patterns []string) ([]byte, error) {
	if len(patterns) == 0 {
		patterns = []string{"apps/server/internal/api/routes_*.go"}
	}
	routes := map[string]map[string]operation{}
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			content, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			for _, match := range routePattern.FindAllStringSubmatch(string(content), -1) {
				method, path := strings.ToLower(match[1]), match[2]
				if routes[path] == nil {
					routes[path] = map[string]operation{}
				}
				if _, exists := routes[path][method]; exists {
					return nil, fmt.Errorf("duplicate route %s %s", method, path)
				}
				routes[path][method] = buildOperation(method, path)
			}
		}
	}
	if len(routes) == 0 {
		return nil, fmt.Errorf("no routes found")
	}
	doc := document{
		OpenAPI: "3.1.0",
		Info: map[string]string{
			"title":       "KloudView API",
			"version":     "0.1.0",
			"description": "Infrastructure inventory, observation, incident response, execution, and access control API.",
		},
		Servers: []map[string]string{{"url": "/", "description": "Same-origin Server"}},
		Paths:   routes,
		Components: map[string]any{
			"securitySchemes": map[string]any{
				"agentBearer":   map[string]string{"type": "http", "scheme": "bearer"},
				"headerSubject": map[string]string{"type": "apiKey", "in": "header", "name": "X-KloudView-Subject"},
			},
			"schemas": map[string]any{
				"Error": map[string]any{"type": "object", "properties": map[string]any{"error": map[string]any{"type": "object"}}},
			},
		},
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	return append(data, '\n'), err
}

// documentedResponses are statuses a route answers beyond success and the
// generic error, for a client to branch on.
var documentedResponses = map[string]map[string]any{
	"get /api/v1/metrics/daily-summary": {
		"400": map[string]any{"description": "invalid_export: a bad period, zone or format, or a period before raw samples are kept"},
		"429": map[string]any{"description": "summary_busy: another daily summary is being read; retry after Retry-After seconds", "headers": map[string]any{"Retry-After": map[string]any{"schema": map[string]string{"type": "integer"}}}},
		"503": map[string]any{"description": "history_unavailable: the server keeps no metric database"},
		"504": map[string]any{"description": "summary_timeout: a statement of the read ran past 120 seconds; ask for a shorter period"},
	},
	"get /api/v1/judgement-sheets": {
		"503": map[string]any{"description": "sheets_unavailable: the server keeps no database, and a sheet must outlive a restart"},
	},
	"get /api/v1/judgement-sheets/{date}": {
		"400": map[string]any{"description": "invalid_export: format must be csv or json"},
		"404": map[string]any{"description": "not_found: no sheet has been generated for that date"},
		"503": map[string]any{"description": "sheets_unavailable: the server keeps no database, and a sheet must outlive a restart"},
	},
	"post /api/v1/judgement-sheets": {
		"400": map[string]any{"description": "invalid_date or period_not_ended: a date that is not YYYY-MM-DD, one before raw samples are kept, or one whose 09:00 has not come"},
		"409": map[string]any{"description": "sheet_confirmed: the day is signed off and is never rewritten"},
		"429": map[string]any{"description": "summary_busy: a daily summary is being read; retry after Retry-After seconds", "headers": map[string]any{"Retry-After": map[string]any{"schema": map[string]string{"type": "integer"}}}},
		"503": map[string]any{"description": "sheets_unavailable or history_unavailable: the server keeps no database"},
		"504": map[string]any{"description": "summary_timeout: the period read ran past 120 seconds"},
	},
	"post /api/v1/judgement-sheets/{date}/confirm": {
		"400": map[string]any{"description": "generated_at_required: the confirmation must name the generatedAt of the sheet that was read"},
		"404": map[string]any{"description": "not_found: no sheet has been generated for that date"},
		"409": map[string]any{"description": "sheet_confirmed, sheet_failed_not_confirmable or sheet_changed: the day is already signed off, could not be judged, or was judged again since it was read"},
		"503": map[string]any{"description": "sheets_unavailable: the server keeps no database"},
	},
	"post /api/v1/sites": {
		"400": map[string]any{"description": "fields_required, invalid_role, invalid_description, invalid_tags, too_many_nodes, invalid_nodes or node_not_found: a site with no name, a role that is not primary or recovery, a bound exceeded, or a node id the fleet does not have"},
		"409": map[string]any{"description": "node_in_other_site: another site holds a node this one names, and is named in the message; nothing was written"},
	},
	"put /api/v1/sites/{id}": {
		"400": map[string]any{"description": "fields_required, invalid_role, invalid_description, invalid_tags, too_many_nodes, invalid_nodes or node_not_found: as for creating a site"},
		"403": map[string]any{"description": "access_denied: the site's tags, or a node this write names, adds or releases, is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such site"},
		"409": map[string]any{"description": "node_in_other_site or site_changed: another site holds a node this one names, or the site's nodes changed since they were read; nothing was written"},
	},
	"delete /api/v1/sites/{id}": {
		"403": map[string]any{"description": "access_denied: the site's tags, or a node the delete would release, is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such site"},
		"409": map[string]any{"description": "site_changed or in_protection_group: the site's nodes changed since they were read, or a protection group runs in or recovers to this site and is named in the message; nothing was written"},
	},
	"delete /api/v1/agents/{id}": {
		"403": map[string]any{"description": "access_denied: the agent's node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such agent"},
		"409": map[string]any{"description": "in_protection_group: a protection group names this agent's node as a member or a protection source, and is named in the message; nothing was removed"},
	},
	"delete /api/v1/resources/{id}": {
		"403": map[string]any{"description": "access_denied: the resource is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such resource"},
		"409": map[string]any{"description": "agent_managed_resource or in_protection_group: an agent owns this resource, or a protection group names it; nothing was removed"},
	},
	"post /api/v1/protection-groups": {
		"400": map[string]any{"description": "fields_required, invalid_description, invalid_tags, site_not_found, invalid_recovery_site, invalid_profile, invalid_tier, invalid_owner, invalid_declarer, invalid_target, invalid_members, too_many_members, invalid_source, too_many_sources or node_not_found: a group with no name, owner, site or profile, a tier the profile does not have, a target outside 0 to 525600 minutes, a profile version this server does not define, a source that covers nothing, or a node id the fleet does not have. A target looser than the profile allows is not refused: it is saved and reported in findings"},
		"403": map[string]any{"description": "access_denied or declare_authority_required: the group's tags, or a node this group names, is outside the caller's scope, or the group names declarers and the caller does not hold protection-groups:declare-authority"},
		"409": map[string]any{"description": "service_in_other_group: another group holds a service this one names, and is named in the message; nothing was written"},
	},
	"put /api/v1/protection-groups/{id}": {
		"400": map[string]any{"description": "as for creating a group"},
		"403": map[string]any{"description": "access_denied or declare_authority_required: the group's tags, or a node this write names, adds or releases, is outside the caller's scope, or the write changes the declarers and the caller does not hold protection-groups:declare-authority"},
		"404": map[string]any{"description": "not_found: no such protection group"},
		"409": map[string]any{"description": "service_in_other_group or protection_group_changed: another group holds a service this one names, or the group's services changed since they were read; nothing was written"},
	},
	"delete /api/v1/protection-groups/{id}": {
		"403": map[string]any{"description": "access_denied: the group's tags, or a node the delete would release, is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group"},
		"409": map[string]any{"description": "protection_group_changed: the group's services changed since they were read; nothing was written"},
	},
	"get /api/v1/power-controllers/{nodeId}": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found or no_power_controller: no such node, one that runs no services, or a node with no controller recorded"},
	},
	"put /api/v1/power-controllers/{nodeId}": {
		"400": map[string]any{"description": "invalid_controller or invalid_request: a kind other than redfish or ipmi, an address the outbound rules refuse, a certificate with no way to check it, a credential reference that is not a name, or an unknown field"},
		"403": map[string]any{"description": "access_denied: protection-groups:declare-authority is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such node, or one that runs no services"},
	},
	"delete /api/v1/power-controllers/{nodeId}": {
		"403": map[string]any{"description": "access_denied: protection-groups:declare-authority is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no controller is recorded for this node"},
	},
	"post /api/v1/power-controllers/{nodeId}/check": {
		"400": map[string]any{"description": "invalid_request: a body with an unknown field, or a reason over 1000 characters"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found or no_power_controller: no such node, one that runs no services, or a node with no controller recorded"},
		"409": map[string]any{"description": "the attempt itself, with outcome refused and the reason in unproven, not the usual error object: an IPMI controller, a credential that cannot be used, an address the rules refuse, or a controller not proven to belong to this server; nothing was sent"},
	},
	"post /api/v1/power-controllers/{nodeId}/fence": {
		"400": map[string]any{"description": "fields_required or invalid_request: no reason for cutting the power, one over 1000 characters, or an unknown field"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found or no_power_controller: no such node, one that runs no services, or a node with no controller recorded"},
		"409": map[string]any{"description": "the attempt itself, with outcome refused and the reason in unproven, not the usual error object: an IPMI controller, a credential that cannot be used, an address the rules refuse, a controller not proven to belong to this server, a host that may hold a protection group's live primary, or a request that could not be recorded first; nothing was sent"},
	},
	"post /api/v1/power-controllers/{nodeId}/power-on": {
		"400": map[string]any{"description": "fields_required or invalid_request: no reason for switching the server on, one over 1000 characters, or an unknown field"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found or no_power_controller: no such node, one that runs no services, or a node with no controller recorded"},
		"409": map[string]any{"description": "the attempt itself, with outcome refused and the reason in unproven, not the usual error object: an IPMI controller, a credential that cannot be used, an address the rules refuse, a controller not proven to belong to this server, or a request that could not be recorded first; nothing was sent"},
	},
	"get /api/v1/power-controllers/{nodeId}/attempts": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"502": map[string]any{"description": "attempts_unreadable: the record of attempts could not be read"},
	},
	"post /api/v1/runbook-runs/{id}/fence-attestations": {
		"400": map[string]any{"description": "fields_required, invalid_attestation or invalid_request: nothing said about what was checked, a state or a method that is not on the list, or an unknown field"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such run, or no such node"},
		"409": map[string]any{"description": "run_finished: the run has ended, so a word about its server bears on nothing"},
		"502": map[string]any{"description": "runs_unreadable: the run could not be read"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"get /api/v1/runbook-runs/{id}/fence-attestations": {
		"400": map[string]any{"description": "fields_required: nodeId is missing from the query"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the node is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such run"},
		"502": map[string]any{"description": "runs_unreadable: the run could not be read"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"get /api/v1/protection-groups/{id}/declarers": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group"},
	},
	"get /api/v1/protection-groups/{id}/traffic-switch": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group, or it has no traffic switch"},
	},
	"put /api/v1/protection-groups/{id}/traffic-switch": {
		"400": map[string]any{"description": "fields_required, invalid_request, invalid_note, invalid_timeout, invalid_webhook, invalid_body_template, invalid_zone, invalid_record, invalid_resolver, invalid_tsig or invalid_address: neither a webhook nor a DNS update, a record outside its zone, no TSIG key or one that cannot be read, no resolver to check from, a header credential on a plain http URL, or an address the outbound rules refuse"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group"},
	},
	"delete /api/v1/protection-groups/{id}/traffic-switch": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group, or it has no traffic switch"},
		"409": map[string]any{"description": "traffic_switch_in_flight: an attempt is still open, and it is the only record that an update may be in flight; settle it with observe, then remove the switch"},
	},
	"post /api/v1/protection-groups/{id}/traffic-switch/switch": {
		"400": map[string]any{"description": "traffic_switch_refused: a credential could not be read, or it would travel over plain http, and nothing was sent"},
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group, or it has no traffic switch"},
		"409": map[string]any{"description": "traffic_switch_in_flight: an earlier attempt is still open; settle it with observe rather than by sending the update again"},
	},
	"post /api/v1/protection-groups/{id}/traffic-switch/observe": {
		"403": map[string]any{"description": "access_denied: the grant is missing, or the group is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such protection group, or it has no traffic switch"},
	},
	"post /api/v1/service-checks": {
		"400": map[string]any{"description": "fields_required, invalid_request, invalid_service, invalid_kind, invalid_port, invalid_timeout, invalid_address, invalid_http, invalid_database, invalid_trust, invalid_credential, invalid_note, invalid_name, too_many_checks or node_not_found: a check with no name or address, a kind that is not one of the four, an address the outbound rules refuse, a block that belongs to another kind, a password over a connection with no TLS, a credential this server cannot read, a name this service's checks already use, or a node id the fleet does not have"},
		"403": map[string]any{"description": "access_denied: the node this check names is outside the caller's scope"},
	},
	"put /api/v1/service-checks/{id}": {
		"400": map[string]any{"description": "as for creating a check"},
		"403": map[string]any{"description": "access_denied: the node this check names, before or after the edit, is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such check"},
		"409": map[string]any{"description": "service_check_changed: the check changed since it was read; nothing was written"},
	},
	"delete /api/v1/service-checks/{id}": {
		"403": map[string]any{"description": "access_denied: the node this check names is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such check"},
	},
	"post /api/v1/service-checks/{id}/run": {
		"403": map[string]any{"description": "access_denied: the node this check names is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such check"},
	},
	"get /api/v1/criteria-profiles/{id}": {
		"400": map[string]any{"description": "invalid_request: version is not a number"},
		"404": map[string]any{"description": "not_found: no such profile, or no such version of it"},
	},
	"post /api/v1/agents/{id}/protection": {
		"400": map[string]any{"description": "invalid_request: the body or the report is not one this server reads; a report is refused whole, and the message names the field"},
		"403": map[string]any{"description": "resource_ownership_mismatch: another agent manages that node"},
		"404": map[string]any{"description": "resource_not_found: the node is not registered"},
		"502": map[string]any{"description": "protection_not_saved: the node's evidence could not be stored"},
	},
	"get /api/v1/protection": {
		"403": map[string]any{"description": "access_denied: the node nodeId names is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: nodeId names no node of this fleet"},
		"502": map[string]any{"description": "protection_unreadable: the fleet's evidence could not be read"},
	},
	"post /api/v1/agents/{id}/actuator-declaration": {
		"400": map[string]any{"description": "invalid_request: the body or the declaration is not one this server reads -- a state that is not one of read, missing, unsafe-permissions, malformed or too-large, a verb no declaration grants, a unit named twice, or more than 64 entries of a kind. A declaration is refused whole, and the message names what is wrong"},
		"403": map[string]any{"description": "resource_ownership_mismatch: another agent manages that node, and an agent may say only what its own host allows"},
		"404": map[string]any{"description": "resource_not_found: the node is not registered"},
		"502": map[string]any{"description": "actuator_declaration_not_saved: the host's declaration could not be stored"},
	},
	"get /api/v1/actuator-declarations": {
		"403": map[string]any{"description": "access_denied: the node nodeId names is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: nodeId names no node of this fleet"},
		"502": map[string]any{"description": "actuator_declarations_unreadable: the fleet's declarations could not be read"},
	},
	"post /api/v1/runbook-runs": {
		"400": map[string]any{"description": "fields_required, invalid_reason, invalid_target or invalid_request: no runbook, no targets, no reason, or a target no agent manages"},
		"403": map[string]any{"description": "access_denied: a node this execution would touch is outside the caller's scope, or the procedure carries a power.fence step and the caller does not hold power-fencing:fence on every target -- a procedure is not a way round a grant"},
		"404": map[string]any{"description": "not_found: no such runbook"},
		"409": map[string]any{"description": "run_refused or run_in_flight: a limit or a check refused it, and the body's refusals say which; the node may already be carrying out a procedure"},
		"503": map[string]any{"description": "runs_unavailable: executions are kept in the database, and this server keeps none"},
	},
	"post /api/v1/runbook-runs/plan": {
		"403": map[string]any{"description": "access_denied: a node the dry run names is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such runbook"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"post /api/v1/runbook-runs/{id}/approve": {
		"403": map[string]any{"description": "access_denied: a node this execution touches is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such execution, or none the caller may read"},
		"409": map[string]any{"description": "run_not_awaiting_approval, self_approval_refused, approval_expired, approval_stale or stop_refused: nothing to decide, a step that could stop a protection group's live primary, the requester approving alone without runbook-runs:approve-self, an approval past its validity, or a procedure or target set changed since it was shown"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"post /api/v1/runbook-runs/{id}/observe": {
		"400": map[string]any{"description": "invalid_choice or invalid_reason: a choice that is not continue, again or stop, or nothing written down about what was found on the host"},
		"403": map[string]any{"description": "access_denied: a node this execution touches is outside the caller's scope, or the caller does not hold runbook-runs:approve"},
		"404": map[string]any{"description": "not_found: no such execution, or none the caller may read"},
		"409": map[string]any{"description": "run_not_awaiting_person, self_observation_refused, run_refused, run_past_deadline, run_not_past_deadline or run_past_lifetime_cap: nothing to decide or somebody else decided first, the requester deciding alone without runbook-runs:approve-self, a limit refusing the step being sent again, a run past its time limit with no extension asked for, an extension asked for by a run still inside its limit, or a run past the four-hour cap no extension may pass"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"post /api/v1/runbook-runs/{id}/stop": {
		"403": map[string]any{"description": "access_denied: a node this execution touches is outside the caller's scope"},
		"404": map[string]any{"description": "not_found: no such execution, or none the caller may read"},
		"409": map[string]any{"description": "run_finished: the execution already ended, and what it did stays recorded"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"get /api/v1/runbook-runs/{id}/timeline": {
		"400": map[string]any{"description": "invalid_export: format must be csv or json"},
		"403": map[string]any{"description": "access_denied: a node this record names is outside the caller's scope, and a record is answered whole or not at all"},
		"404": map[string]any{"description": "not_found: no such execution"},
		"503": map[string]any{"description": "runs_unavailable: the server keeps no database"},
	},
	"post /api/v1/runbooks/{id}/execute": {
		"409": map[string]any{"description": "engine_runbook, write_refused or stop_refused: the procedure has a typed step and is carried out by POST /api/v1/runbook-runs instead, or a step would write a protection group's data or could stop its live primary"},
	},
	"put /api/v1/resources/{id}/services/{service}": {
		"400": map[string]any{"description": "invalid_service, invalid_stateful, invalid_path, too_many_paths, invalid_note or invalid_health_check: a service name a host would not report, a verdict that is not yes/no/unknown, a path that is not absolute and clean, or a health check whose type and port disagree"},
		"404": map[string]any{"description": "not_found: no such node"},
	},
}

func buildOperation(method, path string) operation {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	parts := []string{method}
	for _, segment := range segments {
		segment = strings.Trim(segment, "{}")
		segment = strings.ReplaceAll(segment, "-", " ")
		for _, word := range strings.Fields(segment) {
			parts = append(parts, strings.ToUpper(word[:1])+word[1:])
		}
	}
	tag := "system"
	if len(segments) > 2 && segments[0] == "api" {
		tag = strings.Trim(segments[2], "{}")
	}
	op := operation{
		Tags:        []string{tag},
		OperationID: strings.Join(parts, ""),
		Summary:     strings.ToUpper(method) + " " + path,
		Responses: map[string]any{
			"2XX":     map[string]string{"description": "Successful response"},
			"default": map[string]any{"description": "Error response", "content": map[string]any{"application/json": map[string]any{"schema": map[string]string{"$ref": "#/components/schemas/Error"}}}},
		},
	}
	for status, response := range documentedResponses[method+" "+path] {
		op.Responses[status] = response
	}
	for _, match := range parameterPattern.FindAllStringSubmatch(path, -1) {
		op.Parameters = append(op.Parameters, map[string]any{"name": match[1], "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
	}
	if method == "post" || method == "put" {
		op.RequestBody = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]string{"type": "object"}}}}
	}
	agentRoute := strings.Contains(path, "/agents/{id}/") && method == "post" ||
		strings.Contains(path, "/agents/{id}/") && method == "put"
	if agentRoute {
		op.Security = []map[string]any{{"agentBearer": []string{}}}
	} else if path != "/healthz" && path != "/api/v1/agents/enroll" {
		op.Security = []map[string]any{{"headerSubject": []string{}}}
	}
	return op
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
