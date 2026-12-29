package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// siteBody is a site as the API reads and writes it: the record, plus the
// nodes assigned to it the way a team carries its members. The assignment is
// kept as a node-to-site map rather than on the record, so no site can list a
// node another site also lists.
type siteBody struct {
	domain.Site
	// NodeIDs are the nodes assigned to the site that the reader may see, and
	// HiddenNodes how many more it holds. A reader scoped to part of the fleet
	// is told that the site holds nodes they cannot name, because a filtered
	// list with nothing beside it reads as the whole of what the site holds.
	NodeIDs     []string `json:"nodeIds"`
	HiddenNodes int      `json:"hiddenNodes"`
}

// site reads a site back with the nodes this reader may see, filling the role
// a record stored before roles existed does not carry. visible answers for one
// node at a time with the whole fleet's scopes already resolved, so a list of
// sites resolves them once rather than once per site.
func (s *Server) site(stored domain.Site, visible func(string) bool) siteBody {
	stored.Role = stored.EffectiveRole()
	body := siteBody{Site: stored, NodeIDs: []string{}}
	for _, nodeID := range s.store.SiteNodes(stored.ID) {
		if visible(nodeID) {
			body.NodeIDs = append(body.NodeIDs, nodeID)
			continue
		}
		body.HiddenNodes++
	}
	return body
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	visible := s.resourceAuthorizer(r, "sites", "read")
	items := []siteBody{}
	for _, stored := range s.store.ListSites() {
		if s.authorizeConfiguredScope(r, "sites", "read", "", stored.Tags) {
			items = append(items, s.site(stored, visible))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request) {
	var body siteBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if code, err := validateSite(&body.Site, body.NodeIDs); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "sites", "create", "", body.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "site scope is not assigned")
		return
	}
	// One scope resolution for the whole request: each call scans every
	// membership and relation, which on a fleet of tens of thousands of
	// resources is the most expensive thing a site write does.
	scopes := s.store.ResourceScopes()
	// A site being created holds nothing yet, so every node it names is one
	// joining it, and putting a node in a site is a statement about that node.
	if !s.siteNodeChangesAllowed(w, s.resourceAuthorizerWith(r, "sites", "create", scopes), nil, body.NodeIDs) {
		return
	}
	body.ID = fmt.Sprintf("site-%d", time.Now().UnixNano())
	// The nodes are taken before the site is written, so a refused node
	// leaves no half-made site behind: assignment is what can be refused, and
	// writing the record cannot fail.
	if !s.assignSiteNodes(w, body.ID, body.NodeIDs) {
		return
	}
	writeJSON(w, http.StatusCreated, s.site(s.store.PutSite(body.Site), s.resourceAuthorizerWith(r, "sites", "read", scopes)))
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.Site(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	var body siteBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	body.ID = current.ID
	if code, err := validateSite(&body.Site, body.NodeIDs); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	// Both the site as it is and as it would be: a tag change must not move a
	// site out of a scope its editor may not reach, either way round.
	if !s.authorizeConfiguredScope(r, "sites", "update", "", current.Tags) || !s.authorizeConfiguredScope(r, "sites", "update", "", body.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "site scope is not assigned")
		return
	}
	scopes := s.store.ResourceScopes()
	visible := s.resourceAuthorizerWith(r, "sites", "read", scopes)
	held := s.store.SiteNodes(current.ID)
	if !s.siteNodesNamed(w, body.NodeIDs, visible) {
		return
	}
	// The nodes this editor cannot see are kept, because the list they were
	// shown never named them: releasing one would change a record the operator
	// never saw. Every node whose assignment does change is checked next.
	wanted := withHiddenNodes(body.NodeIDs, held, visible)
	if !s.siteNodeChangesAllowed(w, s.resourceAuthorizerWith(r, "sites", "update", scopes), held, wanted) {
		return
	}
	updated, conflict, err := s.store.UpdateSite(body.Site, wanted, held)
	if err != nil {
		s.writeSiteWriteError(w, err, conflict)
		return
	}
	writeJSON(w, http.StatusOK, s.site(updated, visible))
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	site, ok := s.store.Site(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	if !s.authorizeConfiguredScope(r, "sites", "delete", "", site.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "site scope is not assigned")
		return
	}
	// A delete releases every node the site holds, which is the same change to
	// each of them as taking one out by hand, and needs the same grant.
	held := s.store.SiteNodes(site.ID)
	if !s.siteNodeChangesAllowed(w, s.resourceAuthorizer(r, "sites", "delete"), held, nil) {
		return
	}
	if err := s.store.DeleteSite(site.ID, held); err != nil {
		s.writeSiteWriteError(w, err, store.SiteConflict{})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// withHiddenNodes is the assignment a write leaves: the nodes the caller named,
// plus the ones the site holds that they cannot see. A console can only send
// back what it was shown, so a PUT from a reader scoped to part of the fleet
// would otherwise release every node outside their scope. Keeping them is the
// documented choice, in docs/api.md: the alternative, refusing the write, would
// leave such a site uneditable by anyone who cannot see all of it.
func withHiddenNodes(named, held []string, visible func(string) bool) []string {
	wanted := slices.Clone(named)
	for _, nodeID := range held {
		if !visible(nodeID) && !slices.Contains(wanted, nodeID) {
			wanted = append(wanted, nodeID)
		}
	}
	return wanted
}

// siteNodesNamed checks the nodes a write names: each exists, and each is one
// the caller may see. A node outside their scope is refused even where naming
// it changes nothing, so a write cannot be used to find out which of the nodes
// a site holds were kept back from the reader.
func (s *Server) siteNodesNamed(w http.ResponseWriter, named []string, visible func(string) bool) bool {
	for _, nodeID := range named {
		if !s.store.HasResource(nodeID) {
			writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("node %s not found", nodeID))
			return false
		}
		if !visible(nodeID) {
			writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
			return false
		}
	}
	return true
}

// siteNodeChangesAllowed checks every node whose assignment a write changes:
// one joining the site and one leaving it are both statements about that node,
// and either needs the grant for it. The nodes that stay are not checked,
// because nothing about them changes.
func (s *Server) siteNodeChangesAllowed(w http.ResponseWriter, allowed func(string) bool, held, wanted []string) bool {
	for _, nodeID := range changedAssignments(held, wanted) {
		if !s.store.HasResource(nodeID) {
			writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("node %s not found", nodeID))
			return false
		}
		if !allowed(nodeID) {
			writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
			return false
		}
	}
	return true
}

// changedAssignments are the nodes whose site a write changes: those joining
// and those leaving, in a fixed order so a refusal names the same node twice
// running.
func changedAssignments(held, wanted []string) []string {
	changed := []string{}
	for _, nodeID := range wanted {
		if !slices.Contains(held, nodeID) {
			changed = append(changed, nodeID)
		}
	}
	for _, nodeID := range held {
		if !slices.Contains(wanted, nodeID) {
			changed = append(changed, nodeID)
		}
	}
	sort.Strings(changed)
	return changed
}

// writeSiteWriteError answers a refused site write. An assignment that moved
// under the caller and a node another site holds are the same kind of answer:
// read the site again and decide against what it says now.
func (s *Server) writeSiteWriteError(w http.ResponseWriter, err error, conflict store.SiteConflict) {
	var use *store.ProtectionUse
	switch {
	case errors.Is(err, store.ErrChanged):
		writeError(w, http.StatusConflict, "site_changed", "this site's nodes changed since it was read; read it again and retry")
	case errors.Is(err, store.ErrConflict):
		s.writeNodeConflict(w, conflict)
	case errors.As(err, &use):
		// A site a protection group runs in or recovers to is not deleted out
		// from under it; the refusal names the group to change first.
		writeProtectionUse(w, use)
	default:
		writeError(w, http.StatusNotFound, "not_found", "site not found")
	}
}

// writeNodeConflict refuses a write because another site holds one of its
// nodes. A node is never moved out of a site the operator was not looking at:
// the answer names the site that holds it so they can go and change that one.
// It names what an operator recognises, not the ids they would have to look
// up: this message is the whole of what the console shows them, which has no
// second request to resolve either id with.
func (s *Server) writeNodeConflict(w http.ResponseWriter, conflict store.SiteConflict) {
	node := conflict.NodeID
	if resource, found := s.store.Resource(conflict.NodeID); found {
		node = resource.DisplayName()
	}
	site := conflict.SiteID
	if held, found := s.store.Site(conflict.SiteID); found {
		site = held.Name
	}
	writeError(w, http.StatusConflict, "node_in_other_site", fmt.Sprintf("node %s is already in site %s; remove it there first", node, site))
}

// assignSiteNodes writes a new site's nodes, or refuses the whole list because
// another site holds one of them.
func (s *Server) assignSiteNodes(w http.ResponseWriter, siteID string, nodeIDs []string) bool {
	conflict, ok := s.store.AssignSiteNodes(siteID, nodeIDs)
	if !ok {
		s.writeNodeConflict(w, conflict)
		return false
	}
	return true
}
