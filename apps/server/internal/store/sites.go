package store

import (
	"errors"
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func (s *Memory) PutSite(site domain.Site) domain.Site {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putSiteLocked(site)
}

func (s *Memory) putSiteLocked(site domain.Site) domain.Site {
	now := time.Now().UTC()
	if previous, ok := s.sites[site.ID]; ok {
		site.CreatedAt = previous.CreatedAt
	} else {
		site.CreatedAt = now
	}
	site.UpdatedAt = now
	s.sites[site.ID] = site
	return site
}

func (s *Memory) Site(id string) (domain.Site, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	site, ok := s.sites[id]
	return site, ok
}

func (s *Memory) ListSites() []domain.Site {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Site, 0, len(s.sites))
	for _, site := range s.sites {
		items = append(items, site)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// Errors a site write answers with. ErrChanged is the one that keeps a check
// and the write it authorized together: the caller checked the nodes a site
// held when it read them, and a write landing on a different assignment would
// release a node nobody checked. ErrConflict is another site's claim on a node.
var (
	ErrChanged  = errors.New("the site's nodes changed after they were read")
	ErrConflict = errors.New("another site holds one of these nodes")
)

// DeleteSite removes the site and the assignments that named it, and only
// while those assignments are still the ones the caller was authorized
// against: releasing a node is a change to that node, and a node that joined
// the site since was never checked. A node left pointing at a site that is
// gone would be in a site nobody can open.
func (s *Memory) DeleteSite(id string, expected []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sites[id]; !ok {
		return ErrNotFound
	}
	if !sameNodes(s.siteNodesLocked(id), expected) {
		return ErrChanged
	}
	// A protection group names where its services run and where they come
	// back. Deleting a site out from under one would leave it pointing at a
	// place nobody can open, so the delete is refused and names the group.
	if err := s.protectionUseOfSiteLocked(id); err != nil {
		return err
	}
	delete(s.sites, id)
	for nodeID, siteID := range s.siteNodes {
		if siteID == id {
			delete(s.siteNodes, nodeID)
		}
	}
	return nil
}

// UpdateSite writes a site's record and its nodes as one step, and only while
// the site still exists and holds the nodes the caller read.
//
// The three are one write because the authorization was one decision. A node
// this update releases was checked as the site held it a moment ago, so a
// concurrent write that moved it would leave that check answering for a
// different node; and a site a delete removed in between must not come back
// holding what this request happened to name.
func (s *Memory) UpdateSite(site domain.Site, nodeIDs, expected []string) (domain.Site, SiteConflict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sites[site.ID]; !ok {
		return domain.Site{}, SiteConflict{}, ErrNotFound
	}
	if !sameNodes(s.siteNodesLocked(site.ID), expected) {
		return domain.Site{}, SiteConflict{}, ErrChanged
	}
	if conflict, ok := s.assignSiteNodesLocked(site.ID, nodeIDs); !ok {
		return domain.Site{}, conflict, ErrConflict
	}
	return s.putSiteLocked(site), SiteConflict{}, nil
}

// sameNodes compares an assignment with the one a caller read, as sets.
func sameNodes(held, expected []string) bool {
	if len(held) != len(expected) {
		return false
	}
	seen := make(map[string]bool, len(expected))
	for _, nodeID := range expected {
		seen[nodeID] = true
	}
	for _, nodeID := range held {
		if !seen[nodeID] {
			return false
		}
	}
	return true
}

// SiteConflict is a node a site may not take, and the site that holds it.
type SiteConflict struct {
	NodeID string
	SiteID string
}

// AssignSiteNodes makes nodeIDs exactly the nodes of siteID. A node another
// site already holds is refused and nothing is written: moving it would change
// a record the operator was not looking at. A node is in at most one site
// because the map cannot hold two for it, so no rule enforces that.
func (s *Memory) AssignSiteNodes(siteID string, nodeIDs []string) (SiteConflict, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assignSiteNodesLocked(siteID, nodeIDs)
}

func (s *Memory) assignSiteNodesLocked(siteID string, nodeIDs []string) (SiteConflict, bool) {
	wanted := make(map[string]bool, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		if held, ok := s.siteNodes[nodeID]; ok && held != siteID {
			return SiteConflict{NodeID: nodeID, SiteID: held}, false
		}
		wanted[nodeID] = true
	}
	for nodeID, held := range s.siteNodes {
		if held == siteID && !wanted[nodeID] {
			delete(s.siteNodes, nodeID)
		}
	}
	for nodeID := range wanted {
		s.siteNodes[nodeID] = siteID
	}
	return SiteConflict{}, true
}

// SiteNodes are the nodes assigned to a site, in order.
func (s *Memory) SiteNodes(siteID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.siteNodesLocked(siteID)
}

func (s *Memory) siteNodesLocked(siteID string) []string {
	nodes := []string{}
	for nodeID, held := range s.siteNodes {
		if held == siteID {
			nodes = append(nodes, nodeID)
		}
	}
	sort.Strings(nodes)
	return nodes
}

// NodeSites is every node's site, read once for a list that would otherwise
// ask node by node.
func (s *Memory) NodeSites() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sites := make(map[string]string, len(s.siteNodes))
	for nodeID, siteID := range s.siteNodes {
		sites[nodeID] = siteID
	}
	return sites
}

// PutServiceDecision records what an operator said about one service.
func (s *Memory) PutServiceDecision(decision domain.ServiceDecision) domain.ServiceDecision {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.serviceDecisions[domain.ServiceDecisionKey(decision.NodeID, decision.Service)] = decision
	return decision
}

func (s *Memory) ServiceDecision(nodeID, service string) (domain.ServiceDecision, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	decision, ok := s.serviceDecisions[domain.ServiceDecisionKey(nodeID, service)]
	return decision, ok
}

// ServiceDecisionsByNode is every decision, by node id and then by service
// name. A list over the fleet reads it once rather than asking node by node.
func (s *Memory) ServiceDecisionsByNode() map[string]map[string]domain.ServiceDecision {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byNode := map[string]map[string]domain.ServiceDecision{}
	for _, decision := range s.serviceDecisions {
		if byNode[decision.NodeID] == nil {
			byNode[decision.NodeID] = map[string]domain.ServiceDecision{}
		}
		byNode[decision.NodeID][decision.Service] = decision
	}
	return byNode
}

// SeeServices moves the LastSeenAt of this node's confirmed services that the
// named list still carries. A confirmed service the list does not carry keeps
// the moment it was last there, which is what makes it readable as missing
// rather than as never having existed.
func (s *Memory) SeeServices(nodeID string, present []string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range present {
		key := domain.ServiceDecisionKey(nodeID, name)
		decision, ok := s.serviceDecisions[key]
		if !ok || !decision.LastSeenAt.Before(at) {
			continue
		}
		decision.LastSeenAt = at
		s.serviceDecisions[key] = decision
	}
}
