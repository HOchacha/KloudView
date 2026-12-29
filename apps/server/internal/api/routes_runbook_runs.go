package api

import "net/http"

// Carrying out a written procedure is split into four grants, because the four
// are different trusts: editing a procedure, asking for one to be run,
// approving it, and ending one that is under way. Editing is runbooks:update
// and stays where it was, so somebody who may rewrite a procedure still cannot
// approve the running of it.
func (s *Server) registerRunbookRunRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/runbook-runs", s.require("runbook-runs", "read", http.HandlerFunc(s.listRunbookRuns)))
	mux.Handle("POST /api/v1/runbook-runs", s.require("runbook-runs", "create", http.HandlerFunc(s.createRunbookRun)))
	// The dry run does nothing, so it needs only the grant to read.
	mux.Handle("POST /api/v1/runbook-runs/plan", readOnly(s.require("runbook-runs", "read", http.HandlerFunc(s.planRunbookRun)).ServeHTTP))
	mux.Handle("GET /api/v1/runbook-runs/{id}", s.require("runbook-runs", "read", http.HandlerFunc(s.getRunbookRun)))
	mux.Handle("POST /api/v1/runbook-runs/{id}/approve", s.require("runbook-runs", "approve", http.HandlerFunc(s.approveRunbookRun)))
	// Recording what was found on a host the engine lost track of, and
	// choosing what happens next, carries the approve grant: it is the same
	// judgement about the same fleet, made with less information.
	mux.Handle("POST /api/v1/runbook-runs/{id}/observe", s.require("runbook-runs", "approve", http.HandlerFunc(s.observeRunbookRun)))
	mux.Handle("POST /api/v1/runbook-runs/{id}/stop", s.require("runbook-runs", "stop", http.HandlerFunc(s.stopRunbookRun)))
	mux.Handle("GET /api/v1/runbook-runs/{id}/timeline", egress(s.require("runbook-runs", "read", http.HandlerFunc(s.getRunbookRunTimeline))))
	// The recovery record: what was wrong, who decided what, and how long each
	// part took. It is data leaving KloudView, so it is an egress route like
	// every other download.
	mux.Handle("GET /api/v1/runbook-runs/{id}/record", egress(s.require("runbook-runs", "read", http.HandlerFunc(s.getRunbookRunRecord))))
}
