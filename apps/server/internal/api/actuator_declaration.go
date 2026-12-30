package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What a host's privileged helper says it is allowed to do, as the host itself
// says. The server validates it, dates it, keeps the latest per node and hands
// it back. It decides nothing about it: whether a plan's promote would be
// refused is a verdict the plan reads off this, and a verdict needs to be able
// to tell a host that said no from a host that said nothing.
//
// See docs/actuator.md. The declaration itself never leaves the host. What
// arrives here is the declared names, the verbs, which hold a fence would get,
// whether a unit cannot be held, and the file's digest; never a path, a port, a
// system identifier or an address.

// actuatorCapability is what an agent advertises when its host has a privileged
// helper to ask. See docs/contracts/agent-server.json. An agent that does not
// advertise it is on a host with no helper, so nothing on that host can ever
// say what it allows, which is a different silence from one that has not
// reported yet.
const actuatorCapability = "actuator"

// maxActuatorDeclarationBytes bounds the body of one report. A declaration is
// 64 entries of each kind at most, each a name, a few verbs and a sentence, so
// this is many times the largest honest report and still a bound.
const maxActuatorDeclarationBytes = 64 << 10

// What a node's declaration can say, in one word. These are the three words the
// protection route uses, for the one reason that matters: an operator reading
// an empty answer has to be able to tell a host nobody asked from a host that
// allows nothing, and the two routes must not answer that question in different
// vocabularies.
const (
	// declarationStatusOK is a declaration the server holds. Only here is there
	// anything to read, and only here does a no mean no.
	declarationStatusOK = "ok"
	// declarationStatusNotReported is a node with no privileged helper at all:
	// an agent older than this, or one on a host the actuator was never
	// installed on. Nothing on that host can say what it allows.
	declarationStatusNotReported = "not-reported"
	// declarationStatusAwaiting is a node whose agent has a helper to ask and
	// has sent nothing yet: enrolled a moment ago, failing to report, or
	// holding a helper too old to answer the question. Not a host that allows
	// nothing. Nobody has said.
	declarationStatusAwaiting = "awaiting-report"
)

// actuatorDeclarationStore is where each node's declaration is kept. A server
// with no database gets store.NewMemoryActuatorDeclarations, which answers the
// routes and loses them on the next stop; a production server is wired in
// main.go to (*store.Postgres).ActuatorDeclarations().
type actuatorDeclarationStore interface {
	SaveActuatorDeclaration(ctx context.Context, incoming domain.ActuatorDeclaration) (domain.ActuatorDeclaration, error)
	ActuatorDeclarations(ctx context.Context, nodeIDs []string) ([]domain.ActuatorDeclaration, error)
	// AddressDeclarations is every host in the fleet that declares one of
	// these addresses, asked where an address is about to be added somewhere.
	AddressDeclarations(ctx context.Context, names []string) ([]domain.ActuatorDeclaration, error)
}

// WithActuatorDeclarations supplies the store the declarations are kept in.
func (s *Server) WithActuatorDeclarations(declarations actuatorDeclarationStore) *Server {
	s.actuatorDeclarations = declarations
	return s
}

// actuatorDeclarationRequest is one node's declaration as its agent posts it.
type actuatorDeclarationRequest struct {
	NodeID      string                     `json:"nodeId"`
	Declaration domain.ActuatorDeclaration `json:"declaration"`
}

// ingestActuatorDeclaration takes one node's declaration, whole or not at all.
// A declaration that fails any check is refused entire: a partly accepted one
// would say a host allows some of what it allows and nothing would name which
// half, and a plan read off it would be about a host that does not exist.
func (s *Server) ingestActuatorDeclaration(w http.ResponseWriter, r *http.Request) {
	var request actuatorDeclarationRequest
	if err := readJSONLimit(r, &request, maxActuatorDeclarationBytes); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := domain.CheckActuatorDeclaration(request.Declaration); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// The domain check asks for no reading time and this route has to, because
	// observedAt is the whole of what keeps a retried older read from rolling
	// the answer backwards. A declaration with none would pin a node's row to
	// whichever report landed first, for good.
	if request.Declaration.ObservedAt.IsZero() {
		writeError(w, http.StatusBadRequest, "fields_required", "the declaration does not say when it was read")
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
	// receivedAt this answers is the one a later read returns.
	receivedAt := time.Now().UTC().Truncate(time.Microsecond)
	s.clocks.observe(agentID, request.Declaration.ObservedAt, receivedAt)
	declaration := request.Declaration
	// The node and the arrival are the server's to set. An agent naming another
	// node in the body it posts about its own would otherwise write a row under
	// a node it does not manage.
	declaration.NodeID = request.NodeID
	declaration.ReceivedAt = receivedAt
	stored, err := s.actuatorDeclarations.SaveActuatorDeclaration(r.Context(), declaration)
	if err != nil {
		writeError(w, http.StatusBadGateway, "actuator_declaration_not_saved", "the host's actuator declaration could not be stored")
		return
	}
	// The digest and receivedAt are the stored ones, which are not this
	// report's when a newer one has already landed: an agent retrying an old
	// read is told what the server holds rather than what it sent.
	writeJSON(w, http.StatusAccepted, map[string]any{
		"accepted": true, "state": stored.State, "digest": stored.Digest, "receivedAt": stored.ReceivedAt,
	})
}

// actuatorDeclarationEntry is one node on the read route. Every piece of the
// declaration is omitted rather than zeroed when there is none, so a host
// nobody has heard from does not answer with a 1970 reading of a host that
// allows nothing.
type actuatorDeclarationEntry struct {
	NodeID      string                      `json:"nodeId"`
	AgentID     string                      `json:"agentId"`
	Status      string                      `json:"status"`
	ObservedAt  *time.Time                  `json:"observedAt,omitempty"`
	ReceivedAt  *time.Time                  `json:"receivedAt,omitempty"`
	State       string                      `json:"state,omitempty"`
	Digest      string                      `json:"digest,omitempty"`
	Declaration *domain.ActuatorDeclaration `json:"declaration,omitempty"`
}

// listActuatorDeclarations is the latest declaration of every node the caller
// may see, or of one node when nodeId names it. It carries the path the
// declaration lives at once, because every remedy an operator reads off this
// ends in editing that file and the console should not have to know its name.
func (s *Server) listActuatorDeclarations(w http.ResponseWriter, r *http.Request) {
	nodes, ok := s.actuatorDeclarationNodes(w, r)
	if !ok {
		return
	}
	nodeIDs := make([]string, 0, len(nodes))
	for _, node := range nodes {
		nodeIDs = append(nodeIDs, node.ID)
	}
	declarations, err := s.actuatorDeclarations.ActuatorDeclarations(r.Context(), nodeIDs)
	if err != nil {
		writeError(w, http.StatusBadGateway, "actuator_declarations_unreadable", "the fleet's actuator declarations could not be read")
		return
	}
	stored := map[string]domain.ActuatorDeclaration{}
	for _, declaration := range declarations {
		stored[declaration.NodeID] = declaration
	}
	items := make([]actuatorDeclarationEntry, 0, len(nodes))
	for _, node := range nodes {
		items = append(items, actuatorDeclarationOf(node, stored, s.agentHasActuator(node.AgentID)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "declarationPath": domain.ActuatorDeclarationPath()})
}

// actuatorDeclarationNodes is the set of nodes one read covers: the node named
// by nodeId, or every node the caller may see. The two are authorized
// differently for the reason the protection route's are. One node is checked
// with authorizeResourceTarget, as a node's service list is; a whole fleet
// resolves its scopes once, because asking per row scans every membership and
// relation.
func (s *Server) actuatorDeclarationNodes(w http.ResponseWriter, r *http.Request) ([]domain.Resource, bool) {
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

// agentHasActuator reports whether this node's agent has a privileged helper to
// ask at all.
func (s *Server) agentHasActuator(agentID string) bool {
	agent, ok := s.store.Agent(agentID)
	return ok && slices.Contains(agent.Capabilities, actuatorCapability)
}

// actuatorDeclarationOf is one node's entry: its declaration when the host has
// said what it allows, and otherwise which of the two kinds of silence it is.
// Neither silence is a refusal, which is the whole reason they are statuses and
// not an empty declaration.
func actuatorDeclarationOf(node domain.Resource, stored map[string]domain.ActuatorDeclaration, hasActuator bool) actuatorDeclarationEntry {
	declaration, found := stored[node.ID]
	if !found {
		status := declarationStatusNotReported
		if hasActuator {
			status = declarationStatusAwaiting
		}
		return actuatorDeclarationEntry{NodeID: node.ID, AgentID: node.AgentID, Status: status}
	}
	return actuatorDeclarationEntry{
		NodeID: node.ID, AgentID: node.AgentID, Status: declarationStatusOK,
		ObservedAt: &declaration.ObservedAt, ReceivedAt: &declaration.ReceivedAt,
		State: declaration.State, Digest: declaration.Digest, Declaration: &declaration,
	}
}
