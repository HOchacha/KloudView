package api

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) registerCoreRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if s.storageHealth != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := s.storageHealth(ctx); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "version": s.version})
				return
			}
		}
		// A server that cannot save keeps running on what it holds and loses
		// it on the next stop, so it is not healthy either.
		if s.saveFailing() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "version": s.version, "reason": "state save failing"})
			return
		}
		body := map[string]string{"status": "ok", "version": s.version}
		// Named, but not unhealthy: log history is behind, state is not.
		if s.logHistoryFailing() {
			body["logHistory"] = "write failing"
		}
		writeJSON(w, http.StatusOK, body)
	})
	// Authentication (public) and user management (RBAC-gated).
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("GET /api/v1/auth/me", s.me)
	mux.HandleFunc("PUT /api/v1/auth/me", s.updateMe)
	mux.Handle("GET /api/v1/users", s.require("users", "read", http.HandlerFunc(s.listUsers)))
	mux.Handle("POST /api/v1/users", s.require("users", "create", http.HandlerFunc(s.createUser)))
	mux.Handle("PUT /api/v1/users/{id}", s.require("users", "update", http.HandlerFunc(s.updateUser)))
	mux.Handle("DELETE /api/v1/users/{id}", s.require("users", "delete", http.HandlerFunc(s.deleteUser)))
	mux.Handle("GET /api/v1/teams", s.require("teams", "read", http.HandlerFunc(s.listTeams)))
	mux.Handle("POST /api/v1/teams", s.require("teams", "create", http.HandlerFunc(s.createTeam)))
	mux.Handle("PUT /api/v1/teams/{id}", s.require("teams", "update", http.HandlerFunc(s.updateTeam)))
	mux.Handle("DELETE /api/v1/teams/{id}", s.require("teams", "delete", http.HandlerFunc(s.deleteTeam)))
	mux.Handle("GET /api/v1/system/info", s.require("resources", "read", http.HandlerFunc(s.systemInfo)))
	mux.HandleFunc("POST /api/v1/agents/enroll", s.enrollAgent)
	mux.Handle("POST /api/v1/agents/{id}/heartbeat", s.requireAgentKey(agentTelemetry, s.heartbeat))
	mux.Handle("POST /api/v1/agents/{id}/inventory", s.requireAgentKey(agentTelemetry, s.putInventory))
	mux.Handle("POST /api/v1/agents/{id}/operations/claim", s.requireAgentKey(agentPoll, s.claimOperation))
	mux.Handle("PUT /api/v1/agents/{id}/operations/{operationId}", s.requireAgentKey(agentAction, s.completeOperation))
	mux.Handle("GET /api/v1/agents", s.require("resources", "read", http.HandlerFunc(s.listAgents)))
	mux.Handle("GET /api/v1/agents/coverage", egress(s.require("resources", "read", http.HandlerFunc(s.exportCoverage))))
	mux.Handle("GET /api/v1/agents/outages", egress(s.require("alerts", "read", http.HandlerFunc(s.exportOutages))))
	mux.Handle("GET /api/v1/agents/rollout", s.require("agents", "read", http.HandlerFunc(s.getRollout)))
	mux.Handle("DELETE /api/v1/agents/{id}", s.require("agents", "delete", http.HandlerFunc(s.deleteAgent)))
	mux.Handle("GET /api/v1/inventories", s.require("resources", "read", http.HandlerFunc(s.listInventories)))
	mux.Handle("GET /api/v1/agent-releases", s.require("agents", "read", http.HandlerFunc(s.listAgentReleases)))
	mux.HandleFunc("GET /api/v1/agent-releases/{arch}", s.downloadAgentRelease)
	mux.HandleFunc("GET /api/v1/agent-install.sh", s.agentInstallScript)
	mux.HandleFunc("GET /api/v1/agent-uninstall.sh", s.agentUninstallScript)
	mux.Handle("GET /api/v1/enrollment-tokens", s.require("agents", "read", http.HandlerFunc(s.listEnrollmentTokens)))
	mux.Handle("POST /api/v1/enrollment-tokens", s.require("agents", "create", http.HandlerFunc(s.createEnrollmentToken)))
	mux.Handle("DELETE /api/v1/enrollment-tokens/{id}", s.require("agents", "delete", http.HandlerFunc(s.revokeEnrollmentToken)))
	mux.Handle("GET /api/v1/agents/{id}/inventory", s.require("resources", "read", http.HandlerFunc(s.getInventory)))
	mux.Handle("GET /api/v1/resources", s.require("resources", "read", http.HandlerFunc(s.listResources)))
	mux.Handle("GET /api/v1/resources/{id}", s.require("resources", "read", http.HandlerFunc(s.getResource)))
	mux.Handle("POST /api/v1/resources", s.require("resources", "create", http.HandlerFunc(s.createResource)))
	mux.Handle("POST /api/v1/resources/bulk", s.require("resources", "update", http.HandlerFunc(s.bulkUpdateResources)))
	mux.Handle("PUT /api/v1/resources/{id}", s.require("resources", "update", http.HandlerFunc(s.updateResource)))
	mux.Handle("DELETE /api/v1/resources/{id}", s.require("resources", "delete", http.HandlerFunc(s.deleteResource)))
	mux.Handle("GET /api/v1/overview", s.require("resources", "read", http.HandlerFunc(s.overview)))
	mux.Handle("GET /api/v1/utilization", s.require("resources", "read", http.HandlerFunc(s.utilization)))
	mux.Handle("GET /api/v1/network", s.require("resources", "read", http.HandlerFunc(s.networkBreakdown)))
	mux.Handle("GET /api/v1/groups", s.require("groups", "read", http.HandlerFunc(s.listGroups)))
	mux.Handle("POST /api/v1/groups", s.require("groups", "create", http.HandlerFunc(s.createGroup)))
	mux.Handle("PUT /api/v1/groups/{id}", s.require("groups", "update", http.HandlerFunc(s.updateGroup)))
	mux.Handle("DELETE /api/v1/groups/{id}", s.require("groups", "delete", http.HandlerFunc(s.deleteGroup)))
	mux.Handle("GET /api/v1/memberships", s.require("groups", "read", http.HandlerFunc(s.listMemberships)))
	mux.Handle("POST /api/v1/memberships", s.require("groups", "update", http.HandlerFunc(s.createMembership)))
	mux.Handle("DELETE /api/v1/memberships/{id}", s.require("groups", "update", http.HandlerFunc(s.deleteMembership)))
	mux.Handle("GET /api/v1/relations", s.require("relations", "read", http.HandlerFunc(s.listRelations)))
	mux.Handle("POST /api/v1/relations", s.require("relations", "create", http.HandlerFunc(s.createRelation)))
	mux.Handle("DELETE /api/v1/relations/{id}", s.require("relations", "delete", http.HandlerFunc(s.deleteRelation)))
	mux.Handle("POST /api/v1/agents/{id}/metrics", s.requireAgentKey(agentTelemetry, s.ingestMetric))
	mux.Handle("POST /api/v1/agents/{id}/container-metrics", s.requireAgentKey(agentTelemetry, s.ingestContainerMetrics))
	mux.Handle("POST /api/v1/agents/{id}/vm-metrics", s.requireAgentKey(agentTelemetry, s.ingestVMMetrics))
	mux.Handle("POST /api/v1/agents/{id}/process-metrics", s.requireAgentKey(agentTelemetry, s.ingestProcessMetrics))
	mux.Handle("POST /api/v1/agents/{id}/logs", s.requireAgentKey(agentTelemetry, s.ingestLogs))
	mux.Handle("POST /api/v1/agents/{id}/protection", s.requireAgentKey(agentTelemetry, s.ingestProtection))
	mux.Handle("GET /api/v1/protection", s.require("resources", "read", http.HandlerFunc(s.listProtection)))
	mux.Handle("GET /api/v1/logs/lines", s.require("resources", "read", http.HandlerFunc(s.listLogLines)))
	mux.Handle("GET /api/v1/logs/counters", s.require("resources", "read", http.HandlerFunc(s.listLogCounters)))
	mux.Handle("GET /api/v1/metrics/summary", s.require("metrics", "read", http.HandlerFunc(s.metricSummary)))
	mux.Handle("GET /api/v1/metrics/daily-summary", egress(s.require("metrics", "read", http.HandlerFunc(s.exportDailySummary))))
	mux.Handle("GET /api/v1/judgement-sheets", s.require("metrics", "read", http.HandlerFunc(s.listJudgementSheets)))
	mux.Handle("GET /api/v1/judgement-sheets/{date}", egress(s.require("metrics", "read", http.HandlerFunc(s.getJudgementSheet))))
	mux.Handle("POST /api/v1/judgement-sheets", s.require("judgement-sheets", "create", http.HandlerFunc(s.generateJudgementSheet)))
	mux.Handle("POST /api/v1/judgement-sheets/{date}/confirm", s.require("judgement-sheets", "confirm", http.HandlerFunc(s.confirmJudgementSheet)))
	mux.Handle("GET /api/v1/metrics/timeseries", s.require("metrics", "read", http.HandlerFunc(s.metricTimeseries)))
	mux.Handle("GET /api/v1/resources/{id}/metrics", s.require("metrics", "read", http.HandlerFunc(s.listMetrics)))
	mux.Handle("GET /api/v1/resources/{id}/watches", s.require("resources", "read", http.HandlerFunc(s.listResourceWatches)))
	mux.Handle("GET /api/v1/resources/{id}/services", s.require("resources", "read", http.HandlerFunc(s.listResourceServices)))
	// What is wrong with one service and which written procedure fits. It
	// reads and starts nothing, so it is marked read-only and needs only the
	// grant to read services.
	mux.Handle("GET /api/v1/resources/{id}/service-recovery",
		readOnly(s.require("services", "read", http.HandlerFunc(s.getServiceRecovery)).ServeHTTP))
	mux.Handle("PUT /api/v1/resources/{id}/services/{service}", s.require("services", "update", http.HandlerFunc(s.confirmResourceService)))
	mux.Handle("GET /api/v1/services", s.require("services", "read", http.HandlerFunc(s.listServices)))
	mux.Handle("GET /api/v1/sites", s.require("sites", "read", http.HandlerFunc(s.listSites)))
	mux.Handle("POST /api/v1/sites", s.require("sites", "create", http.HandlerFunc(s.createSite)))
	mux.Handle("PUT /api/v1/sites/{id}", s.require("sites", "update", http.HandlerFunc(s.updateSite)))
	mux.Handle("DELETE /api/v1/sites/{id}", s.require("sites", "delete", http.HandlerFunc(s.deleteSite)))
	mux.Handle("GET /api/v1/protection-groups", s.require("protection-groups", "read", http.HandlerFunc(s.listProtectionGroups)))
	mux.Handle("POST /api/v1/protection-groups", s.require("protection-groups", "create", http.HandlerFunc(s.createProtectionGroup)))
	mux.Handle("PUT /api/v1/protection-groups/{id}", s.require("protection-groups", "update", http.HandlerFunc(s.updateProtectionGroup)))
	mux.Handle("DELETE /api/v1/protection-groups/{id}", s.require("protection-groups", "delete", http.HandlerFunc(s.deleteProtectionGroup)))
	// A drill arrives by a route of its own rather than as a step's evidence:
	// a step's evidence is flattened to one key=value line on its way through
	// the agent, and what a drill records is a document.
	mux.Handle("POST /api/v1/agents/{id}/drills", s.requireAgentKey(agentTelemetry, s.ingestDrill))
	mux.Handle("GET /api/v1/dr-drills", s.require("protection-groups", "read", http.HandlerFunc(s.listDrills)))
	mux.Handle("GET /api/v1/dr-readiness", s.require("protection-groups", "read", http.HandlerFunc(s.listDRReadiness)))
	mux.Handle("GET /api/v1/dr-readiness/{groupId}", s.require("protection-groups", "read", http.HandlerFunc(s.getDRReadiness)))
	mux.Handle("GET /api/v1/dr-sheets", s.require("protection-groups", "read", http.HandlerFunc(s.listDRSheets)))
	mux.Handle("GET /api/v1/dr-sheets/{date}", egress(s.require("protection-groups", "read", http.HandlerFunc(s.getDRSheet))))
	mux.Handle("POST /api/v1/dr-sheets", s.require("dr-sheets", "create", http.HandlerFunc(s.takeDRSheet)))
	mux.Handle("POST /api/v1/dr-sheets/{date}/confirm", s.require("dr-sheets", "confirm", http.HandlerFunc(s.confirmDRSheet)))
	mux.Handle("GET /api/v1/criteria-profiles", s.require("protection-groups", "read", http.HandlerFunc(s.listCriteriaProfiles)))
	mux.Handle("GET /api/v1/criteria-profiles/{id}", s.require("protection-groups", "read", http.HandlerFunc(s.getCriteriaProfile)))
}
