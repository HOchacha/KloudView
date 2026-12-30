package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Receiving and reading restore drills.
//
// A drill arrives by a route of its own rather than as the evidence of a
// runbook step. A step's evidence is flattened to one key=value line on its way
// through the agent, and what a drill records -- every stage it timed, every
// question it asked and what the answer proves -- is a document. Flattening it
// would leave an operator reading "passed=true" about a restore of a bank's
// ledger, which is exactly the claim this whole feature exists to make
// checkable.

// drillStore is where restore drill records are kept. A server with no database
// gets store.NewMemoryDrills, which answers the routes and loses the history on
// the next stop; a production server is wired in main.go to
// (*store.Postgres).Drills().
type drillStore interface {
	SaveDrill(ctx context.Context, record domain.DrillRecord) (domain.DrillRecord, error)
	GroupDrills(ctx context.Context, groupIDs []string) (map[string][]domain.DrillRecord, error)
	Drills(ctx context.Context, groupID string) ([]domain.DrillRecord, error)
	Drill(ctx context.Context, id string) (domain.DrillRecord, bool, error)
	DrillsUpTo(ctx context.Context, groupID string, before time.Time) ([]domain.DrillRecord, error)
}

// WithDrills supplies the store restore drill records are kept in.
func (s *Server) WithDrills(drills drillStore) *Server {
	s.drills = drills
	return s
}

// maxDrillBytes caps one drill record. A drill records a bounded number of
// stages and at most sixteen declared checks, each with a sentence saying what
// it proves, so this is room to spare rather than room to grow into.
const maxDrillBytes = 64 << 10

// drillRequest is what an agent sends. The node and the group are named by the
// sender and checked here: an agent may report only about a node it manages,
// and only about a group that node is in.
type drillRequest struct {
	NodeID  string             `json:"nodeId"`
	GroupID string             `json:"groupId"`
	Record  domain.DrillRecord `json:"record"`
}

func (s *Server) ingestDrill(w http.ResponseWriter, r *http.Request) {
	if s.drills == nil {
		writeError(w, http.StatusServiceUnavailable, "drills_unavailable",
			"this server keeps no restore drill records")
		return
	}
	var request drillRequest
	if err := readJSONLimit(r, &request, maxDrillBytes); err != nil {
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
	group, ok := s.store.ProtectionGroup(request.GroupID)
	if !ok {
		writeError(w, http.StatusNotFound, "group_not_found", "protection group is not registered")
		return
	}
	// A host may report a drill only about a group it is actually part of.
	// Without this an agent could write a passing drill against any group on
	// the server, which is the one lie that would turn a group green.
	if !s.nodeIsInGroup(group, request.NodeID) {
		writeError(w, http.StatusForbidden, "node_not_in_group",
			"this node is neither a member of that protection group nor a source of one")
		return
	}
	if err := domain.CheckDrillRecord(request.Record); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	record := request.Record
	record.GroupID = group.ID
	record.NodeID = request.NodeID
	record.NodeName = node.Name
	record.SiteID, record.SiteName = s.drillSiteOf(node.ID)
	// Whether this ran at the recovery site is the server's to decide. A host
	// does not know what it is a recovery site for, and a host that decided it
	// for itself could claim a drill proved something it did not.
	record.OnRecoverySite = group.RecoverySiteID != "" && record.SiteID == group.RecoverySiteID
	// And so is what the person who asked for it recorded about restoring a
	// copy of real customer data. It comes off the run this drill names, never
	// off the request: the host was never told it, and a host that could set
	// it would be writing its own permission. A drill that names no run -- one
	// an operator started on the host itself -- carries none, and the console
	// says so rather than leaving the field looking answered.
	record.CustomerDataBasisRequired = domain.DrillCustomerDataBasisRequired(group.ProfileID)
	record.CustomerDataBasis = ""
	if record.RunID != "" && s.runs != nil {
		if run, found, err := s.runs.Run(r.Context(), record.RunID); err == nil && found {
			record.CustomerDataBasis = run.CustomerDataBasis
		}
	}
	record.ReceivedAt = time.Now().UTC().Truncate(time.Microsecond)
	if record.ID == "" {
		record.ID = fmt.Sprintf("drill-%s-%s-%d", record.NodeID, record.Drill, record.StartedAt.UnixNano())
	}

	// What the group had signed up to when this drill was first reported, and
	// never what the host sent. A drill is reported when it starts and again
	// when it ends, and an edit in between does not change what it is held to.
	target := domain.TargetOf(group, record.ReceivedAt)
	record.Target = &target
	earlier, reported, err := s.drills.Drill(r.Context(), record.ID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "drill_not_saved", "the drill record could not be stored")
		return
	}
	if reported && earlier.GroupID == record.GroupID {
		record.Target = earlier.Target
	}

	stored, err := s.drills.SaveDrill(r.Context(), record)
	if err != nil {
		slog.Error("a restore drill record could not be stored",
			"groupId", group.ID, "nodeId", record.NodeID, "error", err)
		writeError(w, http.StatusBadGateway, "drill_not_saved", "the drill record could not be stored")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"accepted": true, "id": stored.ID, "passed": stored.Passed(),
		// Said on every acceptance, because this is the sentence everything
		// downstream depends on being understood.
		"note": domain.DrillIsNotAFailoverDrill, "noteKorean": domain.DrillIsNotAFailoverDrillKorean,
	})
}

// nodeIsInGroup is whether this node is a member of the group or a source of
// one. A drill restores a source's copy, and the host holding the repository
// is often not a member of the group at all.
func (s *Server) nodeIsInGroup(group domain.ProtectionGroup, nodeID string) bool {
	for _, member := range s.store.ProtectionMembers(group.ID) {
		if member.NodeID == nodeID {
			return true
		}
	}
	for _, source := range group.Sources {
		if source.NodeID == nodeID {
			return true
		}
	}
	return false
}

// drillSiteOf is the site a node is in, by id and by name. Read the same way
// the readiness job reads it, from the store's own node-to-site map, so a
// drill and a verdict never disagree about where a host is.
func (s *Server) drillSiteOf(nodeID string) (string, string) {
	siteID := s.store.NodeSites()[nodeID]
	if siteID == "" {
		return "", ""
	}
	for _, site := range s.store.ListSites() {
		if site.ID == siteID {
			return site.ID, site.Name
		}
	}
	return siteID, ""
}

// listDrills is one group's drills, newest first.
func (s *Server) listDrills(w http.ResponseWriter, r *http.Request) {
	if s.drills == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{},
			"note": domain.DrillIsNotAFailoverDrill, "noteKorean": domain.DrillIsNotAFailoverDrillKorean})
		return
	}
	groupID := strings.TrimSpace(r.URL.Query().Get("groupId"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "groupId is required")
		return
	}
	if _, ok := s.store.ProtectionGroup(groupID); !ok {
		writeError(w, http.StatusNotFound, "group_not_found", "protection group is not registered")
		return
	}
	records, err := s.drills.Drills(r.Context(), groupID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "drills_unreadable", "the drill records could not be read")
		return
	}
	items := make([]map[string]any, 0, len(records))
	for _, record := range records {
		// Only the nodes this reader may see. A drill names a host, and a
		// reader whose scope does not cover that host is shown nothing about
		// it, as every other node-scoped answer here is filtered.
		if !s.authorizeResourceTarget(r, "protection-groups", "read", record.NodeID) {
			continue
		}
		items = append(items, map[string]any{"drill": record, "passed": record.Passed()})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"note":       domain.DrillIsNotAFailoverDrill,
		"noteKorean": domain.DrillIsNotAFailoverDrillKorean,
	})
}

// groupDrills is every group's drills in one read, for the readiness job, with
// whether the read itself failed. "None" and "could not be read" are different
// answers and the engine has a different rule for each.
func (s *Server) groupDrills(ctx context.Context, groups []domain.ProtectionGroup) (map[string][]domain.DrillRecord, bool) {
	if s.drills == nil || len(groups) == 0 {
		return map[string][]domain.DrillRecord{}, false
	}
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	byGroup, err := s.drills.GroupDrills(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("the restore drill records could not be read", "error", err)
		}
		return map[string][]domain.DrillRecord{}, true
	}
	return byGroup, false
}
