package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// siteBody is a site as the API reads and writes it: the record, plus the
// nodes assigned to it the way a team carries its members. The assignment is
// kept as a node-to-site map rather than on the record, so no site can list a
// node another site also lists.
type siteBody struct {
	domain.Site
	NodeIDs []string `json:"nodeIds"`
}

// site reads a site back with its nodes, filling the role a record stored
// before roles existed does not carry.
func (s *Server) site(stored domain.Site) siteBody {
	stored.Role = stored.EffectiveRole()
	return siteBody{Site: stored, NodeIDs: s.store.SiteNodes(stored.ID)}
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	items := []siteBody{}
	for _, stored := range s.store.ListSites() {
		if s.authorizeConfiguredScope(r, "sites", "read", "", stored.Tags) {
			items = append(items, s.site(stored))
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
	if !s.sitesNodesAllowed(w, r, "create", body.NodeIDs) {
		return
	}
	body.ID = fmt.Sprintf("site-%d", time.Now().UnixNano())
	// The nodes are taken before the site is written, so a refused node
	// leaves no half-made site behind: assignment is what can be refused, and
	// writing the record cannot fail.
	if !s.assignSiteNodes(w, body.ID, body.NodeIDs) {
		return
	}
	writeJSON(w, http.StatusCreated, s.site(s.store.PutSite(body.Site)))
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
	if !s.sitesNodesAllowed(w, r, "update", body.NodeIDs) {
		return
	}
	if !s.assignSiteNodes(w, current.ID, body.NodeIDs) {
		return
	}
	writeJSON(w, http.StatusOK, s.site(s.store.PutSite(body.Site)))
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
	if err := s.store.DeleteSite(site.ID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sitesNodesAllowed checks that every node a site names exists and that the
// caller may act on it: putting a node in a site is a statement about that
// node. The whole fleet's scopes are resolved once, because asking per node
// scans every membership and relation.
func (s *Server) sitesNodesAllowed(w http.ResponseWriter, r *http.Request, action string, nodeIDs []string) bool {
	allowed := s.resourceAuthorizer(r, "sites", action)
	for _, nodeID := range nodeIDs {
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

// assignSiteNodes writes the site's nodes, or refuses the whole list because
// another site holds one of them. A node is never moved out of a site the
// operator was not looking at: the answer names the site that holds it so they
// can go and change that one.
func (s *Server) assignSiteNodes(w http.ResponseWriter, siteID string, nodeIDs []string) bool {
	conflict, ok := s.store.AssignSiteNodes(siteID, nodeIDs)
	if !ok {
		// The names an operator recognises, not the ids they would have to look
		// up:
		// this message is the whole of what the console shows them, which has
		// no second request to resolve either id with.
		node := conflict.NodeID
		if resource, found := s.store.Resource(conflict.NodeID); found {
			node = resource.DisplayName()
		}
		site := conflict.SiteID
		if held, found := s.store.Site(conflict.SiteID); found {
			site = held.Name
		}
		writeError(w, http.StatusConflict, "node_in_other_site", fmt.Sprintf("node %s is already in site %s; remove it there first", node, site))
		return false
	}
	return true
}
