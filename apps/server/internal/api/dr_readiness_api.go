package api

import (
	"net/http"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// readinessBodies is each group's verdict as this reader may see it, for the
// groups named. One scope resolution answers for every node of every group:
// asking per node scans every membership and relation.
func (s *Server) readinessBodies(r *http.Request, groups []domain.ProtectionGroup) ([]groupReadinessBody, error) {
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	rows, err := s.readiness.GroupReadinessRows(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	stored := make(map[string]domain.GroupReadiness, len(rows))
	for _, row := range rows {
		stored[row.GroupID] = row
	}
	visible := s.resourceAuthorizer(r, "protection-groups", "read")
	bodies := make([]groupReadinessBody, 0, len(groups))
	for _, group := range groups {
		judged, ok := stored[group.ID]
		if !ok {
			bodies = append(bodies, awaitingReadiness(group))
			continue
		}
		body := visibleReadiness(judged, visible)
		// The name as the group is called now: it can have been renamed since
		// the verdict was written, and a stale name on the one screen a manager
		// opens reads as a group they do not have.
		body.GroupName = group.Name
		bodies = append(bodies, body)
	}
	return bodies, nil
}

// readableGroups are the protection groups this reader may read at all, by the
// group's own tags, exactly as the protection group list decides it.
func (s *Server) readableGroups(r *http.Request) []domain.ProtectionGroup {
	groups := []domain.ProtectionGroup{}
	for _, stored := range s.store.ListProtectionGroups() {
		if s.authorizeConfiguredScope(r, "protection-groups", "read", "", stored.Tags) {
			groups = append(groups, stored)
		}
	}
	return groups
}

// listDRReadiness answers the one question this product exists for, for every
// group the reader may read: if this fails now, can we recover it, and within
// the target.
func (s *Server) listDRReadiness(w http.ResponseWriter, r *http.Request) {
	items, err := s.readinessBodies(r, s.readableGroups(r))
	if err != nil {
		writeError(w, http.StatusBadGateway, "readiness_unreadable", "the recovery verdicts could not be read")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// getDRReadiness is one group's verdict and everything it was read from.
func (s *Server) getDRReadiness(w http.ResponseWriter, r *http.Request) {
	group, ok := s.store.ProtectionGroup(r.PathValue("groupId"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, "protection-groups", "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	items, err := s.readinessBodies(r, []domain.ProtectionGroup{group})
	if err != nil || len(items) != 1 {
		writeError(w, http.StatusBadGateway, "readiness_unreadable", "the recovery verdict could not be read")
		return
	}
	writeJSON(w, http.StatusOK, items[0])
}
