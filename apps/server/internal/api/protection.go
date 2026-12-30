package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A node's recovery evidence: what the agent read of PostgreSQL replication
// and of the backups taken. The server validates it, dates it, keeps the
// latest per node and the times the state moved, and hands it back. It decides
// nothing about it. Whether a node is protected well enough is a verdict, and
// a verdict needs "since when", which is what the change history is for.

// protectionCapability is what an agent advertises when it reads a node's
// replication and backup state. See docs/contracts/agent-server.json.
const protectionCapability = "protection"

// What a node's evidence can say, in one word. The distinction that matters is
// between a node nobody reads and a node with nothing to protect: an operator
// reading an empty answer has to know which of the two it is, and only the
// server knows.
const (
	// protectionStatusOK is a report the server holds. Only here is there
	// anything to read.
	protectionStatusOK = "ok"
	// protectionStatusNotReported is an agent that does not read protection at
	// all: one older than this, or one the capability was not turned on for.
	// Its node is not a node that is unprotected, it is a node nobody asked.
	protectionStatusNotReported = "not-reported"
	// protectionStatusAwaiting is an agent that reads protection and has sent
	// nothing yet: enrolled a moment ago, or failing to report.
	protectionStatusAwaiting = "awaiting-report"
)

// protectionStore is where a node's evidence is kept. A server with no
// database gets store.NewMemoryProtection, which answers the routes and loses
// the evidence on the next stop; a production server is wired in main.go to
// (*store.Postgres).Protection(), which is also the copy a verdict reads the
// change history from.
type protectionStore interface {
	SaveProtectionReport(ctx context.Context, incoming domain.StoredProtectionReport) (domain.StoredProtectionReport, error)
	ProtectionReports(ctx context.Context, nodeIDs []string) ([]domain.StoredProtectionReport, error)
	// ClusterPrimaries is every node in the fleet whose own reading says it
	// holds a primary of one of these clusters. It is its own question because
	// it is asked at the moment a step is about to let a side write, and
	// reading every node's whole report to find out whether any of them says
	// "primary" is not a thing to do there.
	ClusterPrimaries(ctx context.Context, identities, names []string) ([]domain.ClusterPrimary, error)
}

// WithProtection supplies the store a node's recovery evidence is kept in.
func (s *Server) WithProtection(protection protectionStore) *Server {
	s.protection = protection
	return s
}

// protectionRequest is one node's evidence as its agent posts it.
type protectionRequest struct {
	NodeID string                  `json:"nodeId"`
	Report domain.ProtectionReport `json:"report"`
}

// ingestProtection takes one node's report, whole or not at all. A report that
// fails any check is refused entire: a partly accepted one would be evidence
// with a hole in it that nothing names, and a verdict read off it would be
// about a node that does not exist.
func (s *Server) ingestProtection(w http.ResponseWriter, r *http.Request) {
	var request protectionRequest
	// readJSON's cap is a megabyte, which is twice what a report may be, so
	// this route carries its own.
	if err := readJSONLimit(r, &request, domain.MaxProtectionBytes); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := domain.CheckProtectionReport(request.Report); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	agentID := r.PathValue("id")
	node, ok := s.store.Resource(request.NodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "resource_not_found", "node is not registered")
		return
	}
	if node.AgentID != agentID {
		writeError(w, http.StatusForbidden, "resource_ownership_mismatch", "node is managed by another agent")
		return
	}
	// Received to the microsecond, which is what the database keeps, so the
	// since this answers is the since a later read returns.
	receivedAt := time.Now().UTC().Truncate(time.Microsecond)
	s.clocks.observe(agentID, request.Report.ObservedAt, receivedAt)
	stored, err := s.protection.SaveProtectionReport(r.Context(), domain.StoredProtectionReport{
		NodeID:     request.NodeID,
		AgentID:    agentID,
		ObservedAt: request.Report.ObservedAt,
		ReceivedAt: receivedAt,
		Signature:  domain.ProtectionSignature(request.Report),
		Report:     request.Report,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "protection_not_saved", "the node's protection evidence could not be stored")
		return
	}
	// The signature and since are the stored ones, which are not this report's
	// when a newer one has already landed: an agent retrying an old report is
	// told what the server holds rather than what it sent.
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "signature": stored.Signature, "since": stored.Since})
}

// protectionEntry is one node on the read route. Every piece of evidence is
// omitted rather than zeroed when there is none, so a node nobody reads does
// not answer with a 1970 reading of an empty cluster.
type protectionEntry struct {
	NodeID     string                   `json:"nodeId"`
	AgentID    string                   `json:"agentId"`
	Status     string                   `json:"status"`
	ObservedAt *time.Time               `json:"observedAt,omitempty"`
	ReceivedAt *time.Time               `json:"receivedAt,omitempty"`
	Signature  string                   `json:"signature,omitempty"`
	Since      *time.Time               `json:"since,omitempty"`
	Report     *domain.ProtectionReport `json:"report,omitempty"`
}

// listProtection is the latest evidence of every node the caller may see, or of
// one node when nodeId names it. There is one read route and no second one for
// the change history: the history is read from the database by whatever turns
// this into a verdict, and since already answers the question an operator asks
// of it.
func (s *Server) listProtection(w http.ResponseWriter, r *http.Request) {
	nodes, ok := s.protectionNodes(w, r)
	if !ok {
		return
	}
	nodeIDs := make([]string, 0, len(nodes))
	for _, node := range nodes {
		nodeIDs = append(nodeIDs, node.ID)
	}
	reports, err := s.protection.ProtectionReports(r.Context(), nodeIDs)
	if err != nil {
		writeError(w, http.StatusBadGateway, "protection_unreadable", "the fleet's protection evidence could not be read")
		return
	}
	stored := map[string]domain.StoredProtectionReport{}
	for _, report := range reports {
		stored[report.NodeID] = report
	}
	items := make([]protectionEntry, 0, len(nodes))
	for _, node := range nodes {
		items = append(items, protectionOf(node, stored, s.agentReadsProtection(node.AgentID)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// protectionNodes is the set of nodes one read covers: the node named by
// nodeId, or every node the caller may see. The two are authorized differently
// on purpose. One node is checked with authorizeResourceTarget, as a node's
// service list is; a whole fleet resolves its scopes once, because asking per
// row scans every membership and relation.
func (s *Server) protectionNodes(w http.ResponseWriter, r *http.Request) ([]domain.Resource, bool) {
	if nodeID := r.URL.Query().Get("nodeId"); nodeID != "" {
		node, ok := s.store.Resource(nodeID)
		if !ok || !holdsProtection(node) {
			writeError(w, http.StatusNotFound, "not_found", "no such node")
			return nil, false
		}
		if !s.authorizeResourceTarget(r, "resources", "read", node.ID) {
			writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
			return nil, false
		}
		return []domain.Resource{node}, true
	}
	allowed := s.resourceAuthorizer(r, "resources", "read")
	nodes := []domain.Resource{}
	for _, resource := range s.store.ListResources() {
		if holdsProtection(resource) && allowed(resource.ID) {
			nodes = append(nodes, resource)
		}
	}
	return nodes, true
}

// holdsProtection reports whether a resource is one an agent reads protection
// on. Every process, container and VM an inventory materializes carries the
// reporting agent's id exactly as its node does, so the type is the question to
// ask; runsServices draws the same line for the same reason.
func holdsProtection(resource domain.Resource) bool {
	return resource.AgentID != "" && runsServices(resource)
}

func (s *Server) agentReadsProtection(agentID string) bool {
	agent, ok := s.store.Agent(agentID)
	return ok && slices.Contains(agent.Capabilities, protectionCapability)
}

// protectionOf is one node's entry: its evidence when it has reported, and
// otherwise which of the two kinds of silence it is.
func protectionOf(node domain.Resource, stored map[string]domain.StoredProtectionReport, reads bool) protectionEntry {
	report, found := stored[node.ID]
	if !found {
		status := protectionStatusNotReported
		if reads {
			status = protectionStatusAwaiting
		}
		return protectionEntry{NodeID: node.ID, AgentID: node.AgentID, Status: status}
	}
	return protectionEntry{
		NodeID: node.ID, AgentID: report.AgentID, Status: protectionStatusOK,
		ObservedAt: &report.ObservedAt, ReceivedAt: &report.ReceivedAt,
		Signature: report.Signature, Since: &report.Since, Report: &report.Report,
	}
}
