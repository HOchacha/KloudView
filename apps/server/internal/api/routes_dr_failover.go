package api

import (
	"net/http"
)

// Declaring a disaster, reading a group's failover plan, and starting it.
//
// Every route is written here rather than beside its handlers, for the reason
// routes_dr_switch.go gives: the tool that generates docs/openapi.json reads
// the routes_*.go files and nothing else, so a route registered anywhere else
// serves traffic while being absent from the published API, and the openapi
// check stays green because it never saw it.
//
// The order below is the order a recovery uses them in: read the plan, declare,
// approve, start. Reading comes first on purpose -- the plan is the dry run,
// and the only thing in a recovery that should be done before the night is
// reading it.
func (s *Server) registerDRFailoverRoutes(mux *http.ServeMux) {
	// The plan, and what stands in its way. A read that changes nothing, so it
	// needs only the grant to read the group and is marked as the read it is.
	mux.Handle("GET /api/v1/protection-groups/{id}/failover-plan",
		readOnly(s.require(protectionGroupResource, "read", http.HandlerFunc(s.getFailoverPlan)).ServeHTTP))

	// Declaring that a group's site or server is lost. Two grants, because the
	// whole of this step is that one account cannot be both people. Whoever
	// holds either still has to be on the group's own list of declarers at the
	// moment they act: see mayDeclare.
	mux.Handle("POST /api/v1/protection-groups/{id}/declarations",
		s.require(protectionGroupResource, declarePermission, http.HandlerFunc(s.declareDisaster)))
	mux.Handle("GET /api/v1/disaster-declarations",
		readOnly(s.require(protectionGroupResource, "read", http.HandlerFunc(s.listDeclarations)).ServeHTTP))
	mux.Handle("GET /api/v1/disaster-declarations/{id}",
		readOnly(s.require(protectionGroupResource, "read", http.HandlerFunc(s.getDeclaration)).ServeHTTP))
	mux.Handle("POST /api/v1/disaster-declarations/{id}/approve",
		s.require(protectionGroupResource, approveDeclarationPermission, http.HandlerFunc(s.approveDeclaration)))
	// Taking one back, which is one request until the first host is touched and
	// refused for ever afterwards.
	mux.Handle("POST /api/v1/disaster-declarations/{id}/withdraw",
		s.require(protectionGroupResource, declarePermission, http.HandlerFunc(s.withdrawDeclaration)))

	// Starting the failover a declaration authorises. It creates a run, so it
	// needs the grant to create one on every node it would touch, and the
	// grant for every server step in the procedure -- the power fence
	// included. The declaration is named in the request rather than looked up,
	// so that whoever starts a failover is starting the one they read.
	mux.Handle("POST /api/v1/protection-groups/{id}/failover",
		s.require("runbook-runs", "create", http.HandlerFunc(s.startFailover)))

	// The record of one failover: the page and the download, from one reading,
	// so what somebody signs and what they send an examiner cannot differ. It
	// is a document that leaves this product, so who took it is audited.
	mux.Handle("GET /api/v1/runbook-runs/{id}/failover-record",
		egress(s.require("runbook-runs", "read", http.HandlerFunc(s.getFailoverRecord))))
	mux.Handle("GET /api/v1/runbook-runs/{id}/failover-record.txt",
		egress(s.require("runbook-runs", "read", http.HandlerFunc(s.downloadFailoverRecord))))

	// The report of one restore drill, and of one group over a period.
	mux.Handle("GET /api/v1/dr-drills/{id}/report",
		egress(s.require(protectionGroupResource, "read", http.HandlerFunc(s.getRestoreDrillReport))))
	mux.Handle("GET /api/v1/protection-groups/{id}/readiness-report",
		egress(s.require(protectionGroupResource, "read", http.HandlerFunc(s.getReadinessReport))))
}
