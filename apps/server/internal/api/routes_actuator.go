package api

import "net/http"

// What each host's privileged helper says it allows. The report is agent
// authenticated and shaped like the protection report's route; the read is for
// operators and sits under the grant that already covers reading a node, since
// what it answers is a fact about a node.
func (s *Server) registerActuatorRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/agents/{id}/actuator-declaration", s.requireAgentKey(agentTelemetry, s.ingestActuatorDeclaration))
	mux.Handle("GET /api/v1/actuator-declarations", s.require("resources", "read", http.HandlerFunc(s.listActuatorDeclarations)))
}
