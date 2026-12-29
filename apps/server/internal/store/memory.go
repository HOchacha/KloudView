package store

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

var ErrNotFound = errors.New("not found")

type Memory struct {
	// Held apart from everything below because it is never persisted: a log
	// read's answer is evidence while someone is looking at it, not state.
	reports *reportStore

	// scopeReads counts the fleet-wide scope resolutions this store has done.
	// Resolving them is a pass over every membership and relation, so the one
	// thing that must never do it on a timer is counted: a background job that
	// starts calling ResourceScopes is a cost nothing else would show, and a
	// test holds the readiness job to never doing it.
	scopeReads atomic.Uint64

	mu                     sync.RWMutex
	agents                 map[string]domain.Agent
	resources              map[string]domain.Resource
	groups                 map[string]domain.Group
	relations              map[string]domain.Relation
	members                map[string]domain.GroupMembership
	metrics                map[string][]domain.MetricSample
	alerts                 map[string]domain.Alert
	incidents              map[string]domain.Incident
	incidentEvents         map[string][]domain.IncidentEvent
	operations             map[string]domain.Operation
	batches                map[string]domain.OperationBatch
	alertRules             map[string]domain.AlertRule
	alertSilences          map[string]domain.AlertSilence
	alertInhibitions       map[string]domain.AlertInhibition
	notificationChannels   map[string]domain.NotificationChannel
	notificationRoutes     map[string]domain.NotificationRoute
	notificationDeliveries map[string]domain.NotificationDelivery
	runbooks               map[string]domain.Runbook
	executions             map[string]domain.RunbookExecution
	terminals              map[string]domain.TerminalSession
	terminalCommands       map[string]domain.TerminalCommand
	terminalRecordings     map[string]domain.TerminalRecording
	enrollmentTokens       map[string]domain.EnrollmentToken
	audit                  auditLog
	inventories            map[string]domain.AgentInventory
	users                  map[string]domain.User
	teams                  map[string]domain.Team
	sites                  map[string]domain.Site
	// siteNodes is each node's site, by node id. A node cannot be in two
	// sites because this map cannot hold two values for it.
	siteNodes map[string]string
	// serviceDecisions is what operators said about services, by
	// domain.ServiceDecisionKey. Only their decisions live here; every
	// discovered fact is read from the node's latest inventory.
	serviceDecisions map[string]domain.ServiceDecision
	protectionGroups map[string]domain.ProtectionGroup
	// protectionMembers is each service's protection group, by
	// domain.ProtectionMemberKey. A service cannot be in two groups because
	// this map cannot hold two values for it.
	protectionMembers map[string]domain.ProtectionMember
	// powerControllers is each node's management controller, by node. One node
	// has one controller, which is why it is a map by node rather than a list.
	powerControllers map[string]domain.PowerController
	// fenceAttempts is what has been tried on each node's power, newest first.
	fenceAttempts map[string][]domain.FenceAttempt
	// fenceAttestations is each person's word about one server in one run, by
	// domain.FenceAttestationKey. Keyed by who gave it, so one person can never
	// be two.
	fenceAttestations map[string]domain.FenceAttestation
	// trafficSwitches is each group's traffic switch, by group id, and
	// trafficAttempts every attempt at one, by attempt id. See
	// traffic_switch.go; both are created on first write, so a store restored
	// from a snapshot written before this item has them empty rather than nil
	// at every read site.
	trafficSwitches map[string]domain.TrafficSwitch
	trafficAttempts map[string]domain.TrafficSwitchAttempt
	// serviceChecks is how each service can be proved to answer from outside
	// its node, by check id. See service_checks.go. It is created on the
	// first write rather than at start-up, so a state document written before
	// this existed restores without one.
	serviceChecks  map[string]domain.ServiceCheck
	pendingMetrics []domain.MetricSample
	// pendingMetricsBase is how many samples have ever left the front of the
	// queue, written or dropped: the position of pendingMetrics[0] in the
	// stream of every sample added.
	pendingMetricsBase int
	droppedMetrics     int
	// recentMetricsLoading is set while a restart is still reading the last
	// day of samples back. Until then metrics holds each resource's newest
	// sample and what arrived since.
	recentMetricsLoading bool
	logLines             map[string][]domain.LogLine
	// logMinutes holds each node's counts by minute, oldest first.
	logMinutes map[string][]nodeMinute
	// logHeldSince is, per node, the start of the earliest report this
	// process received: counts before it were never held here.
	logHeldSince map[string]time.Time
	// logSeq numbers every line as it arrives. With history on,
	// logFlushedSeq is how far the database has them; everything past it is
	// still to be written, and is held here until it is. logOwed is the counts
	// added since the last batch was taken, and logInflight the batch being
	// written, kept until a write of it succeeds.
	logSeq         uint64
	logFlushedSeq  uint64
	logHistory     bool
	logHistoryLost int
	logOwed        map[logMinuteKey]*logMinute
	logInflight    *logBatch
	// Resources are persisted incrementally rather than inside the state
	// document, so what changed since the last save is tracked here.
	dirtyResources   map[string]bool
	deletedResources map[string]bool
	dirtyInventories map[string]bool
}

func NewMemory() *Memory {
	return &Memory{reports: newReportStore(), agents: map[string]domain.Agent{}, resources: map[string]domain.Resource{}, groups: map[string]domain.Group{}, relations: map[string]domain.Relation{}, members: map[string]domain.GroupMembership{}, metrics: map[string][]domain.MetricSample{}, alerts: map[string]domain.Alert{}, incidents: map[string]domain.Incident{}, incidentEvents: map[string][]domain.IncidentEvent{}, operations: map[string]domain.Operation{}, batches: map[string]domain.OperationBatch{}, alertRules: map[string]domain.AlertRule{}, alertSilences: map[string]domain.AlertSilence{}, alertInhibitions: map[string]domain.AlertInhibition{}, notificationChannels: map[string]domain.NotificationChannel{}, notificationRoutes: map[string]domain.NotificationRoute{}, notificationDeliveries: map[string]domain.NotificationDelivery{}, runbooks: map[string]domain.Runbook{}, executions: map[string]domain.RunbookExecution{}, terminals: map[string]domain.TerminalSession{}, terminalCommands: map[string]domain.TerminalCommand{}, terminalRecordings: map[string]domain.TerminalRecording{}, enrollmentTokens: map[string]domain.EnrollmentToken{}, inventories: map[string]domain.AgentInventory{}, users: map[string]domain.User{}, teams: map[string]domain.Team{}, sites: map[string]domain.Site{}, siteNodes: map[string]string{}, serviceDecisions: map[string]domain.ServiceDecision{}, protectionGroups: map[string]domain.ProtectionGroup{}, protectionMembers: map[string]domain.ProtectionMember{}, powerControllers: map[string]domain.PowerController{}, fenceAttempts: map[string][]domain.FenceAttempt{}, fenceAttestations: map[string]domain.FenceAttestation{}, audit: auditLog{retention: DefaultAuditRetention}, logLines: map[string][]domain.LogLine{}, logMinutes: map[string][]nodeMinute{}, dirtyResources: map[string]bool{}, deletedResources: map[string]bool{}, dirtyInventories: map[string]bool{}}
}

func (s *Memory) UpsertAgent(agent domain.Agent) domain.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.agents[agent.ID]; ok {
		agent.CreatedAt = previous.CreatedAt
	} else {
		agent.CreatedAt = time.Now().UTC()
	}
	s.agents[agent.ID] = agent
	return agent
}

func (s *Memory) ListAgents() []domain.Agent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Agent, 0, len(s.agents))
	for _, item := range s.agents {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Hostname < items[j].Hostname })
	return items
}

func (s *Memory) HasAgent(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.agents[id]
	return ok
}

func (s *Memory) Agent(id string) (domain.Agent, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	agent, ok := s.agents[id]
	return agent, ok
}

func (s *Memory) DeleteAgent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	agent, ok := s.agents[id]
	if !ok {
		return ErrNotFound
	}
	// Removing the agent removes its node, and a node a protection group
	// names is one a recovery would start. Nothing is touched: the refusal
	// names the group, and taking the node out of it is a change somebody
	// makes and the audit log keeps.
	if err := s.protectionUseOfNodeLocked(agent.NodeID); err != nil {
		return err
	}
	delete(s.agents, id)
	delete(s.inventories, id)
	now := time.Now().UTC()
	for sessionID, session := range s.terminals {
		if session.TargetID != agent.NodeID || session.Status == "closed" {
			continue
		}
		session.Status = "closed"
		session.ClosedAt = &now
		s.terminals[sessionID] = session
		for commandID, command := range s.terminalCommands {
			if command.SessionID == sessionID && command.Status == "queued" {
				command.Status = "canceled"
				command.FinishedAt = &now
				s.terminalCommands[commandID] = command
			}
		}
	}
	for operationID, operation := range s.operations {
		if !contains(operation.TargetIDs, agent.NodeID) || operation.Status == "succeeded" || operation.Status == "failed" || operation.Status == "canceled" {
			continue
		}
		operation.Status = "failed"
		operation.Error = "owning agent removed"
		operation.UpdatedAt = now
		operation.FinishedAt = &now
		operation.LeaseUntil = nil
		s.operations[operationID] = operation
		if execution, ok := s.executions[operation.ExecutionID]; ok {
			execution.Status = "failed"
			execution.UpdatedAt = now
			execution.FinishedAt = &now
			s.executions[execution.ID] = execution
		}
	}
	removed := map[string]bool{agent.NodeID: true}
	for resourceID, resource := range s.resources {
		if resource.AgentID == id || resourceID == agent.NodeID {
			removed[resourceID] = true
			delete(s.resources, resourceID)
			delete(s.metrics, resourceID)
			s.markResourceDeleted(resourceID)
		}
	}
	for relationID, relation := range s.relations {
		if removed[relation.SourceID] || removed[relation.TargetID] {
			delete(s.relations, relationID)
		}
	}
	for membershipID, membership := range s.members {
		if removed[membership.ResourceID] {
			delete(s.members, membershipID)
		}
	}
	s.forgetNodeLocked(agent.NodeID)
	return nil
}

// forgetNodeLocked drops what operators recorded about a node that is gone:
// it is in no site, and nobody decided anything about its services. Left
// behind, both would show a site holding a node nothing else can open.
func (s *Memory) forgetNodeLocked(id string) {
	delete(s.siteNodes, id)
	for key, decision := range s.serviceDecisions {
		if decision.NodeID == id {
			delete(s.serviceDecisions, key)
		}
	}
	s.forgetNodeChecksLocked(id)
}

// How long a stopped VM or container stays queryable. Each is a named,
// deliberately created thing whose stopping is an event worth a month of
// history.
const terminatedResourceRetention = 30 * 24 * time.Hour

// keepsTerminatedRecord reports whether a type outlives its own inventory.
//
// A process does not: inventory samples every few minutes while a host churns
// hundreds an hour, so the ones caught between samples are an arbitrary
// fraction of what ran, burying the stopped containers that are evidence. A
// process missing from the latest inventory is dropped outright.
func keepsTerminatedRecord(resourceType domain.ResourceType) bool {
	return resourceType != domain.ResourceProcess
}

// PruneAgentResources marks children absent from the latest inventory as
// terminated, keeping them queryable, and removes those whose retention has
// passed. Deleting a VM or container on the first missing report would erase
// the evidence of what was running when something failed.
func (s *Memory) PruneAgentResources(agentID, nodeID string, retained map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	removed := map[string]bool{}
	for resourceID, resource := range s.resources {
		if resource.AgentID != agentID || resourceID == nodeID || retained[resourceID] {
			continue
		}
		if keepsTerminatedRecord(resource.Type) {
			if resource.TerminatedAt == nil {
				terminated := now
				resource.TerminatedAt = &terminated
				resource.UpdatedAt = now
				s.resources[resourceID] = resource
				s.markResourceDirty(resourceID)
				continue
			}
			if now.Sub(*resource.TerminatedAt) < terminatedResourceRetention {
				continue
			}
		}
		removed[resourceID] = true
		delete(s.resources, resourceID)
		delete(s.metrics, resourceID)
		s.markResourceDeleted(resourceID)
	}
	for relationID, relation := range s.relations {
		if removed[relation.SourceID] || removed[relation.TargetID] {
			delete(s.relations, relationID)
		}
	}
	for membershipID, membership := range s.members {
		if removed[membership.ResourceID] {
			delete(s.members, membershipID)
		}
	}
}

func (s *Memory) UpsertResource(resource domain.Resource) domain.Resource {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.resources[resource.ID]; ok {
		resource.CreatedAt = previous.CreatedAt
	} else {
		resource.CreatedAt = now
	}
	resource.UpdatedAt = now
	s.resources[resource.ID] = resource
	s.markResourceDirty(resource.ID)
	return resource
}

// markResourceDirty records a change for the next incremental save. Callers
// hold the write lock.
func (s *Memory) markResourceDirty(id string) {
	if s.dirtyResources == nil {
		s.dirtyResources = map[string]bool{}
		s.deletedResources = map[string]bool{}
	}
	s.dirtyResources[id] = true
	delete(s.deletedResources, id)
}

func (s *Memory) markResourceDeleted(id string) {
	if s.dirtyResources == nil {
		s.dirtyResources = map[string]bool{}
		s.deletedResources = map[string]bool{}
	}
	s.deletedResources[id] = true
	delete(s.dirtyResources, id)
}

// PendingResourceChanges returns what to write and what to remove, without
// clearing them; the caller acknowledges once the write has committed.
func (s *Memory) PendingResourceChanges() ([]domain.Resource, []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	changed := make([]domain.Resource, 0, len(s.dirtyResources))
	for id := range s.dirtyResources {
		if resource, ok := s.resources[id]; ok {
			changed = append(changed, resource)
		}
	}
	removed := make([]string, 0, len(s.deletedResources))
	for id := range s.deletedResources {
		removed = append(removed, id)
	}
	return changed, removed
}

func (s *Memory) acknowledgeResourceChanges(changed []domain.Resource, removed []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, resource := range changed {
		if current, ok := s.resources[resource.ID]; ok && current.UpdatedAt.Equal(resource.UpdatedAt) {
			delete(s.dirtyResources, resource.ID)
		}
	}
	for _, id := range removed {
		delete(s.deletedResources, id)
	}
}

// markAllResourcesDirty schedules every resource for the next save, used when
// they are carried in from a store that held them another way.
func (s *Memory) markAllResourcesDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirtyResources == nil {
		s.dirtyResources = map[string]bool{}
		s.deletedResources = map[string]bool{}
	}
	for id := range s.resources {
		s.dirtyResources[id] = true
	}
}

// ReplaceResources loads a set read from storage without marking it dirty.
func (s *Memory) ReplaceResources(items []domain.Resource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resources = make(map[string]domain.Resource, len(items))
	for _, item := range items {
		s.resources[item.ID] = item
	}
	s.dirtyResources = map[string]bool{}
	s.deletedResources = map[string]bool{}
}

// ListLiveResources excludes terminated records. Live views -- health totals,
// the heatmap, utilization, metric scoping -- describe what is running now, so
// a stopped container must not go on counting against them.
func (s *Memory) ListLiveResources() []domain.Resource {
	items := s.ListResources()
	live := items[:0]
	for _, item := range items {
		if item.TerminatedAt == nil {
			live = append(live, item)
		}
	}
	return live
}

// ListResources shares each resource's maps with the store, since copying them
// for every resource on every listing is the cost of the fleet's size. Read
// them; to change one, take it from Resource, which returns maps of its own.
func (s *Memory) ListResources() []domain.Resource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Resource, 0, len(s.resources))
	for _, item := range s.resources {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return ResourceBefore(items[i], items[j]) })
	return items
}

// ResourceBefore is the order ListResources returns: by type rank, then name,
// then ID. A cursor into that listing has to compare by the same three.
func ResourceBefore(a, b domain.Resource) bool {
	if ra, rb := ResourceTypeRank(a.Type), ResourceTypeRank(b.Type); ra != rb {
		return ra < rb
	}
	if a.Name == b.Name {
		return a.ID < b.ID
	}
	return a.Name < b.Name
}

// ResourceTypeRank orders resources from most to least operationally significant
// so hosts and hypervisors surface ahead of the many discovered processes.
func ResourceTypeRank(t domain.ResourceType) int {
	switch t {
	case domain.ResourceNode:
		return 0
	case domain.ResourceHypervisor:
		return 1
	case domain.ResourceVM:
		return 2
	case domain.ResourceContainer:
		return 3
	case domain.ResourceProcess:
		return 4
	default:
		return 5
	}
}

func (s *Memory) HasResource(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.resources[id]
	return ok
}

// Resource returns a copy the caller may change and write back: its maps are
// its own. The stored maps are read without the lock by every listing, so a
// change made to them in place is a concurrent map write.
func (s *Memory) Resource(id string) (domain.Resource, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	resource, ok := s.resources[id]
	resource.Attributes = maps.Clone(resource.Attributes)
	resource.Tags = maps.Clone(resource.Tags)
	return resource, ok
}

func (s *Memory) DeleteResource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.resources[id]; !ok {
		return ErrNotFound
	}
	if err := s.protectionUseOfNodeLocked(id); err != nil {
		return err
	}
	delete(s.resources, id)
	delete(s.metrics, id)
	s.markResourceDeleted(id)
	for relationID, relation := range s.relations {
		if relation.SourceID == id || relation.TargetID == id {
			delete(s.relations, relationID)
		}
	}
	for membershipID, membership := range s.members {
		if membership.ResourceID == id {
			delete(s.members, membershipID)
		}
	}
	s.forgetNodeLocked(id)
	return nil
}

func (s *Memory) PutGroup(group domain.Group) domain.Group {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.groups[group.ID]; ok {
		group.CreatedAt = previous.CreatedAt
	} else {
		group.CreatedAt = now
	}
	group.UpdatedAt = now
	s.groups[group.ID] = group
	if group.Mode == "dynamic" {
		for id, member := range s.members {
			if member.GroupID == group.ID {
				delete(s.members, id)
			}
		}
	}
	return group
}

func (s *Memory) ListGroups() []domain.Group {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Group, 0, len(s.groups))
	for _, item := range s.groups {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func (s *Memory) Group(id string) (domain.Group, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.groups[id]
	return item, ok
}
func (s *Memory) HasChildGroups(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, group := range s.groups {
		if group.ParentID == id {
			return true
		}
	}
	return false
}
func (s *Memory) WouldCreateGroupCycle(id, parentID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id == parentID {
		return true
	}
	seen := map[string]bool{id: true}
	current := parentID
	for current != "" {
		if seen[current] {
			return true
		}
		seen[current] = true
		group, ok := s.groups[current]
		if !ok {
			return false
		}
		current = group.ParentID
	}
	return false
}
func (s *Memory) EntityExists(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, resourceOK := s.resources[id]
	_, groupOK := s.groups[id]
	return resourceOK || groupOK
}

func (s *Memory) DeleteGroup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[id]; !ok {
		return ErrNotFound
	}
	delete(s.groups, id)
	for key, member := range s.members {
		if member.GroupID == id {
			delete(s.members, key)
		}
	}
	return nil
}

func (s *Memory) PutRelation(relation domain.Relation) domain.Relation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if relation.CreatedAt.IsZero() {
		relation.CreatedAt = time.Now().UTC()
	}
	s.relations[relation.ID] = relation
	return relation
}

func (s *Memory) ListRelations() []domain.Relation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Relation, 0, len(s.relations))
	for _, item := range s.relations {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

func (s *Memory) DeleteRelation(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.relations[id]; !ok {
		return ErrNotFound
	}
	delete(s.relations, id)
	return nil
}

func (s *Memory) Relation(id string) (domain.Relation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	relation, ok := s.relations[id]
	return relation, ok
}

func (s *Memory) WouldCreateRelationCycle(sourceID, targetID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	queue := []string{targetID}
	visited := map[string]bool{}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if currentID == sourceID {
			return true
		}
		if visited[currentID] {
			continue
		}
		visited[currentID] = true
		for _, relation := range s.relations {
			if relation.SourceID == currentID && scopeInheritingRelation(relation.Type) {
				queue = append(queue, relation.TargetID)
			}
		}
	}
	return false
}

func (s *Memory) PutMembership(member domain.GroupMembership) domain.GroupMembership {
	s.mu.Lock()
	defer s.mu.Unlock()
	if member.CreatedAt.IsZero() {
		member.CreatedAt = time.Now().UTC()
	}
	s.members[member.ID] = member
	return member
}

func (s *Memory) ListMemberships(groupID string) []domain.GroupMembership {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.GroupMembership{}
	for _, item := range s.members {
		if groupID == "" || item.GroupID == groupID {
			items = append(items, item)
		}
	}
	for id, group := range s.groups {
		if group.Mode != "dynamic" || (groupID != "" && groupID != id) {
			continue
		}
		for _, resource := range s.resources {
			if tagsMatch(resource.Tags, group.Selector) {
				items = append(items, domain.GroupMembership{ID: "dynamic-" + id + "-" + resource.ID, GroupID: id, ResourceID: resource.ID, CreatedAt: group.CreatedAt})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

func (s *Memory) ResourceMatchesScope(resourceID, scopePath string, selector map[string]string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if (scopePath == "" || scopePath == "*") && len(selector) == 0 {
		return true
	}
	resource, ok := s.resources[resourceID]
	if !ok {
		return false
	}
	if !tagsMatch(resource.Tags, selector) {
		return false
	}
	if scopePath == "" || scopePath == "*" {
		return true
	}
	normalized := normalizePath(scopePath)
	for _, groupID := range s.resourceGroupIDsLocked(resourceID) {
		if group, exists := s.groups[groupID]; exists {
			path := groupPath(group, s.groups)
			if path == normalized || strings.HasPrefix(path, normalized+"/") {
				return true
			}
		}
	}
	return false
}

func (s *Memory) ResourceGroupIDs(resourceID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.resourceGroupIDsLocked(resourceID)
}

func (s *Memory) resourceGroupIDsLocked(resourceID string) []string {
	return s.resourceGroupIDsWith(s.scopeIndexLocked(), resourceID)
}

func (s *Memory) resourceGroupIDsWith(index *scopeIndex, resourceID string) []string {
	groupIDs := map[string]bool{}
	queue := []string{resourceID}
	visited := map[string]bool{}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if visited[currentID] {
			continue
		}
		visited[currentID] = true
		current := s.resources[currentID]
		for _, groupID := range index.membershipsOf(currentID) {
			groupIDs[groupID] = true
		}
		for _, group := range index.dynamic {
			if tagsMatch(current.Tags, group.Selector) {
				groupIDs[group.ID] = true
			}
		}
		for _, parentID := range index.parentsOf(currentID) {
			if !visited[parentID] {
				queue = append(queue, parentID)
			}
		}
	}
	// A group grants its scope to everything under it, so every ancestor of a
	// matched group counts as matched too.
	seeds := make([]string, 0, len(groupIDs))
	for groupID := range groupIDs {
		seeds = append(seeds, groupID)
	}
	for _, groupID := range seeds {
		for _, ancestor := range s.ancestorsOf(index, groupID) {
			groupIDs[ancestor] = true
		}
	}
	items := make([]string, 0, len(groupIDs))
	for groupID := range groupIDs {
		items = append(items, groupID)
	}
	sort.Strings(items)
	return items
}

func scopeInheritingRelation(relationType string) bool {
	return relationType == "hosts" || relationType == "runs" || relationType == "contains"
}

func (s *Memory) ResourceAccessContext(resourceID string) ([]string, map[string]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	resource, ok := s.resources[resourceID]
	if !ok {
		return nil, nil, false
	}
	return s.accessPathsWith(s.scopeIndexLocked(), resourceID), cloneMap(resource.Tags), true
}

func (s *Memory) accessPathsWith(index *scopeIndex, resourceID string) []string {
	return s.pathsOfGroups(index, s.resourceGroupIDsWith(index, resourceID))
}

// pathsOfGroups is the scope path set a resource in these groups is matched
// against. A resource with no group still gets one empty path, so a binding
// that names no path matches it.
func (s *Memory) pathsOfGroups(index *scopeIndex, groupIDs []string) []string {
	paths := []string{}
	seen := map[string]bool{}
	for _, groupID := range groupIDs {
		path, exists := s.groupPathOf(index, groupID)
		if !exists || seen[path] {
			continue
		}
		paths, seen[path] = append(paths, path), true
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		paths = append(paths, "")
	}
	return paths
}

func (s *Memory) GroupAccessContext(groupID string) (string, map[string]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	group, ok := s.groups[groupID]
	if !ok {
		return "", nil, false
	}
	return groupPath(group, s.groups), cloneMap(group.Tags), true
}

func cloneMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func tagsMatch(tags, selector map[string]string) bool {
	for key, value := range selector {
		if tags[key] != value {
			return false
		}
	}
	return true
}
func normalizePath(value string) string {
	value = strings.ToLower(strings.Trim(value, " /"))
	return strings.ReplaceAll(value, " ", "-")
}
func groupPath(group domain.Group, groups map[string]domain.Group) string {
	if group.Path != "" {
		return normalizePath(group.Path)
	}
	parts := []string{normalizePath(group.Name)}
	seen := map[string]bool{group.ID: true}
	parentID := group.ParentID
	for parentID != "" && !seen[parentID] {
		parent, ok := groups[parentID]
		if !ok {
			break
		}
		seen[parentID] = true
		parts = append([]string{normalizePath(parent.Name)}, parts...)
		parentID = parent.ParentID
	}
	return strings.Join(parts, "/")
}

func (s *Memory) DeleteMembership(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.members[id]; !ok {
		return ErrNotFound
	}
	delete(s.members, id)
	return nil
}

func (s *Memory) Membership(id string) (domain.GroupMembership, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	membership, ok := s.members[id]
	return membership, ok
}

// pendingMetricLimit bounds the samples waiting to be written. Everything else
// held in memory has a ceiling — the audit log, log lines and
// counters age out — and this queue drains only when a save commits, so a
// storage fault that lasts hours would otherwise grow it until the process
// dies. Past the limit the oldest samples go: the newest readings are the ones
// the console and the rules are asking about.
const pendingMetricLimit = 100000

// pendingMetricBatchLimit bounds one save's worth. A backlog is drained over
// several saves rather than in a single transaction large enough to hold a
// lock for minutes.
const pendingMetricBatchLimit = 10000

func (s *Memory) AddMetric(sample domain.MetricSample) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := append(s.metrics[sample.ResourceID], sample)
	s.metrics[sample.ResourceID] = compactMetrics(items)
	s.pendingMetrics = append(s.pendingMetrics, sample)
	if excess := len(s.pendingMetrics) - pendingMetricLimit; excess > 0 {
		// Advanced, not copied: a full queue drops one sample per sample
		// added, and copying the rest each time under the store's lock is a
		// hundred thousand moves per reading. append reallocates, keeping
		// only what is still queued, once the backing array runs out.
		clear(s.pendingMetrics[:excess])
		s.pendingMetrics = s.pendingMetrics[excess:]
		s.pendingMetricsBase += excess
		s.droppedMetrics += excess
	}
}

// resourceKinds maps the resources the samples belong to onto their kinds, so
// each sample is stored with the retention of its kind. A sample for a
// resource the store no longer holds gets "", the default retention.
func (s *Memory) resourceKinds(samples []domain.MetricSample) map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	kinds := map[string]string{}
	for _, sample := range samples {
		if _, done := kinds[sample.ResourceID]; done {
			continue
		}
		kinds[sample.ResourceID] = string(s.resources[sample.ResourceID].Type)
	}
	return kinds
}

// DroppedMetrics reports how many samples were discarded because the write
// queue was full, so a caller can say so rather than lose them silently.
func (s *Memory) DroppedMetrics() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.droppedMetrics
}

// metricBatch is a save's share of the queue: the samples, and where in the
// stream of every sample added they end.
type metricBatch struct {
	samples []domain.MetricSample
	end     int
}

func (s *Memory) pendingMetricBatch() metricBatch {
	s.mu.RLock()
	defer s.mu.RUnlock()
	size := min(len(s.pendingMetrics), pendingMetricBatchLimit)
	items := append([]domain.MetricSample(nil), s.pendingMetrics[:size]...)
	return metricBatch{samples: items, end: s.pendingMetricsBase + size}
}

// acknowledgeMetricBatch removes a written batch from the queue. The queue may
// have moved while the batch was being written: if it overflowed, the oldest
// samples, the batch's own among them, were dropped from its front, and what
// is there now was not written. So the batch is removed by its position in
// the stream, not by its length, and only what is still queued of it goes.
func (s *Memory) acknowledgeMetricBatch(batch metricBatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	written := min(max(batch.end-s.pendingMetricsBase, 0), len(s.pendingMetrics))
	clear(s.pendingMetrics[:written])
	s.pendingMetrics = s.pendingMetrics[written:]
	s.pendingMetricsBase += written
}

func compactMetrics(items []domain.MetricSample) []domain.MetricSample {
	const (
		retention     = 24 * time.Hour
		rawRetention  = time.Hour
		archiveBucket = 5 * time.Minute
		maxRawSamples = 720
	)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Timestamp.Before(items[j].Timestamp) })
	deduplicated := make([]domain.MetricSample, 0, len(items))
	for _, sample := range items {
		if len(deduplicated) > 0 && sample.Timestamp.Equal(deduplicated[len(deduplicated)-1].Timestamp) {
			deduplicated[len(deduplicated)-1] = sample
			continue
		}
		deduplicated = append(deduplicated, sample)
	}
	if len(deduplicated) == 0 {
		return deduplicated
	}
	newest := deduplicated[len(deduplicated)-1].Timestamp
	retentionStart := newest.Add(-retention)
	rawStart := newest.Add(-rawRetention)
	archived := make([]domain.MetricSample, 0, 288)
	recent := make([]domain.MetricSample, 0, maxRawSamples)
	var archiveKey int64 = -1
	for _, sample := range deduplicated {
		if sample.Timestamp.Before(retentionStart) {
			continue
		}
		if sample.Timestamp.Before(rawStart) {
			key := sample.Timestamp.UnixNano() / archiveBucket.Nanoseconds()
			if len(archived) > 0 && key == archiveKey {
				archived[len(archived)-1] = sample
			} else {
				archived = append(archived, sample)
				archiveKey = key
			}
			continue
		}
		recent = append(recent, sample)
	}
	if len(recent) > maxRawSamples {
		recent = recent[len(recent)-maxRawSamples:]
	}
	return append(archived, recent...)
}

// RecentMetricsLoading reports whether a restart is still reading the last
// day of samples back. Until it has, a resource's series in memory is its
// newest stored sample and what arrived since, and figures taken over the
// day would be taken over minutes.
func (s *Memory) RecentMetricsLoading() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recentMetricsLoading
}

// resourceIDs are the resources the store holds, the ones a restart reads
// samples back for. A pruned process keeps its rows until retention takes
// them, and reloading them would put a day of series for resources that no
// longer exist back into memory: about 14k in production, each one startup
// time and memory for nothing.
func (s *Memory) resourceIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.resources))
	for id := range s.resources {
		ids = append(ids, id)
	}
	return ids
}

// mergeRecentMetrics puts the day read back from the database under what
// arrived while it was read, and ends the loading. A sample at the same
// instant as a live one gives way to it. A resource removed meanwhile stays
// removed.
func (s *Memory) mergeRecentMetrics(loaded map[string][]domain.MetricSample) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for resourceID, samples := range loaded {
		if _, held := s.resources[resourceID]; !held {
			continue
		}
		s.metrics[resourceID] = compactMetrics(append(samples, s.metrics[resourceID]...))
	}
	s.recentMetricsLoading = false
}

// MetricsWith is a resource's series with samples read from the database
// merged under it, as mergeRecentMetrics would, without keeping them.
func (s *Memory) MetricsWith(resourceID string, loaded []domain.MetricSample) []domain.MetricSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return compactMetrics(append(append([]domain.MetricSample(nil), loaded...), s.metrics[resourceID]...))
}

func (s *Memory) Metrics(resourceID string) []domain.MetricSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]domain.MetricSample(nil), s.metrics[resourceID]...)
}

// LatestMetric is one resource's newest sample.
func (s *Memory) LatestMetric(resourceID string) (domain.MetricSample, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	samples := s.metrics[resourceID]
	if len(samples) == 0 {
		return domain.MetricSample{}, false
	}
	return samples[len(samples)-1], true
}

// MetricBefore is one resource's newest sample taken before at.
func (s *Memory) MetricBefore(resourceID string, at time.Time) (domain.MetricSample, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	samples := s.metrics[resourceID]
	index := sort.Search(len(samples), func(i int) bool { return !samples[i].Timestamp.Before(at) })
	if index == 0 {
		return domain.MetricSample{}, false
	}
	return samples[index-1], true
}

// fleetHost reports whether a resource is one of the hosts the fleet figures
// are made of. A guest's traffic leaves through its host's NIC, and its CPU
// and memory are drawn from its host's, as are a process's: counting them
// again would count the same work twice, and averaging thousands of
// processes in with a few dozen hosts drags every figure toward zero.
//
// A sample whose resource the store no longer holds is no host's: a restart
// reloads a day of samples, those of every process pruned since among them.
// The caller holds s.mu.
func (s *Memory) fleetHost(resourceID string) bool {
	resource, ok := s.resources[resourceID]
	return ok && (resource.Type == domain.ResourceNode || resource.Type == domain.ResourceHypervisor)
}

// hostCapacity is a resource's cores and memory from its agent's inventory,
// zero when there is none. The caller holds s.mu.
func (s *Memory) hostCapacity(resourceID string) (cores, memoryBytes float64) {
	return s.inventories[s.resources[resourceID].AgentID].Capacity()
}

func (s *Memory) LatestMetrics() map[string]domain.MetricSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make(map[string]domain.MetricSample, len(s.metrics))
	for resourceID, samples := range s.metrics {
		if len(samples) > 0 {
			items[resourceID] = samples[len(samples)-1]
		}
	}
	return items
}

// ResourceAveragesSince returns the mean CPU/Memory/Disk per resource over
// samples at or after `since`, for judging sustained rather than momentary usage.
func (s *Memory) ResourceAveragesSince(since time.Time) map[string]domain.MetricSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	averages := make(map[string]domain.MetricSample, len(s.metrics))
	for resourceID, samples := range s.metrics {
		var cpu, memory, disk float64
		count := 0
		for i := range samples {
			if samples[i].Timestamp.Before(since) {
				continue
			}
			cpu += samples[i].CPU
			memory += samples[i].Memory
			disk += samples[i].Disk
			count++
		}
		if count > 0 {
			averages[resourceID] = domain.MetricSample{ResourceID: resourceID, CPU: cpu / float64(count), Memory: memory / float64(count), Disk: disk / float64(count)}
		}
	}
	return averages
}

func (s *Memory) NetworkRates() map[string]domain.NetworkRate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make(map[string]domain.NetworkRate, len(s.metrics))
	for resourceID, samples := range s.metrics {
		if rate, ok := networkRate(samples); ok {
			items[resourceID] = rate
		}
	}
	return items
}

func (s *Memory) NetworkRate(resourceID string) domain.NetworkRate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rate, _ := networkRate(s.metrics[resourceID])
	return rate
}

func networkRate(samples []domain.MetricSample) (domain.NetworkRate, bool) {
	if len(samples) < 2 {
		return domain.NetworkRate{}, false
	}
	return domain.RateBetween(samples[len(samples)-2], samples[len(samples)-1])
}

func (s *Memory) AggregatedMetrics(since time.Time, bucket time.Duration) []domain.MetricPoint {
	return s.AggregatedMetricsFor(since, bucket, nil)
}

// AggregatedMetricsFor buckets the samples of the hosts in allowed. A nil
// allowed means every host; an empty one means none. Callers narrow a
// caller's visible set into allowed, so an empty map must never be read as
// "no filter": that would widen a request that matched nothing to the fleet.
//
// Each host's samples in a bucket are averaged first, so a host that reported
// twice counts once. CPU, memory and disk then combine as a domain.Usage, and
// network is each host's rate summed into the fleet's throughput.
//
// Only buckets that lie wholly between since and now are returned. The bucket
// holding now is still filling: early in it only the hosts that have already
// reported are in it, so its sum of network rates reads low and its weighted
// means shift with whichever hosts happen to be in. The bucket that starts
// before since is cut the same way at its other end.
func (s *Memory) AggregatedMetricsFor(since time.Time, bucket time.Duration, allowed map[string]bool) []domain.MetricPoint {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if bucket <= 0 {
		bucket = time.Minute
	}
	first := (since.UnixNano() + bucket.Nanoseconds() - 1) / bucket.Nanoseconds()
	current := time.Now().UnixNano() / bucket.Nanoseconds()
	type hostBucket struct {
		cpu, memory, disk float64
		samples           int
		rx, tx            float64
		rates             int
	}
	buckets := map[int64]map[string]*hostBucket{}
	for resourceID, samples := range s.metrics {
		if allowed != nil && !allowed[resourceID] {
			continue
		}
		if !s.fleetHost(resourceID) {
			continue
		}
		var previous *domain.MetricSample
		for i := range samples {
			sample := samples[i]
			if key := sample.Timestamp.UnixNano() / bucket.Nanoseconds(); key >= first && key < current {
				if buckets[key] == nil {
					buckets[key] = map[string]*hostBucket{}
				}
				host := buckets[key][resourceID]
				if host == nil {
					host = &hostBucket{}
					buckets[key][resourceID] = host
				}
				host.samples++
				host.cpu += sample.CPU
				host.memory += sample.Memory
				host.disk += sample.Disk
				// Network is a counter, so its rate comes from consecutive samples.
				if previous != nil {
					seconds := sample.Timestamp.Sub(previous.Timestamp).Seconds()
					if seconds > 0 && sample.NetworkRx >= previous.NetworkRx && sample.NetworkTx >= previous.NetworkTx {
						host.rx += float64(sample.NetworkRx-previous.NetworkRx) / seconds
						host.tx += float64(sample.NetworkTx-previous.NetworkTx) / seconds
						host.rates++
					}
				}
			}
			previous = &samples[i]
		}
	}
	items := make([]domain.MetricPoint, 0, len(buckets))
	for key, hosts := range buckets {
		point := domain.MetricPoint{Timestamp: time.Unix(0, key*bucket.Nanoseconds()).UTC()}
		var usage domain.Usage
		for resourceID, host := range hosts {
			n := float64(host.samples)
			cores, memoryBytes := s.hostCapacity(resourceID)
			usage.Add(host.cpu/n, host.memory/n, host.disk/n, cores, memoryBytes)
			point.Count += host.samples
			point.Hosts++
			if host.rates > 0 {
				point.NetworkRxRate += host.rx / float64(host.rates)
				point.NetworkTxRate += host.tx / float64(host.rates)
			}
		}
		point.CPU, point.Memory, point.Disk = usage.CPU(), usage.Memory(), usage.Disk()
		items = append(items, point)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Timestamp.Before(items[j].Timestamp) })
	return items
}

func (s *Memory) MetricSummary(resourceID string) domain.MetricSummary {
	return s.MetricSummaryFor(resourceID, nil)
}

// MetricSummaryFor is one resource's latest figures, or with no resourceID
// the fleet's: its hosts' latest samples combined as a domain.Usage, the
// busiest host as the maximum, and the hosts' network summed.
func (s *Memory) MetricSummaryFor(resourceID string, allowed map[string]bool) domain.MetricSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	summary := domain.MetricSummary{ResourceID: resourceID}
	var usage domain.Usage
	for id, samples := range s.metrics {
		if resourceID != "" && id != resourceID {
			continue
		}
		if allowed != nil && !allowed[id] {
			continue
		}
		if len(samples) == 0 {
			continue
		}
		if resourceID == "" && !s.fleetHost(id) {
			continue
		}
		sample := samples[len(samples)-1]
		cores, memoryBytes := s.hostCapacity(id)
		usage.Add(sample.CPU, sample.Memory, sample.Disk, cores, memoryBytes)
		summary.CPUMax = max(summary.CPUMax, sample.CPU)
		summary.MemoryMax = max(summary.MemoryMax, sample.Memory)
		summary.DiskMax = max(summary.DiskMax, sample.Disk)
		if sample.Timestamp.After(summary.ObservedAt) {
			summary.ObservedAt = sample.Timestamp
		}
		summary.NetworkRx += sample.NetworkRx
		summary.NetworkTx += sample.NetworkTx
		if len(samples) > 1 {
			previous := samples[len(samples)-2]
			seconds := sample.Timestamp.Sub(previous.Timestamp).Seconds()
			if seconds > 0 {
				if sample.NetworkRx >= previous.NetworkRx {
					summary.NetworkRxRate += float64(sample.NetworkRx-previous.NetworkRx) / seconds
				}
				if sample.NetworkTx >= previous.NetworkTx {
					summary.NetworkTxRate += float64(sample.NetworkTx-previous.NetworkTx) / seconds
				}
			}
		}
	}
	summary.Count = usage.Hosts
	summary.CPUAvg, summary.MemoryAvg, summary.DiskAvg = usage.CPU(), usage.Memory(), usage.Disk()
	return summary
}

// PutAlert stores an alert. A write to a deleted alert is dropped and the
// deleted copy returned: a writer that read the alert before the delete, or
// one that rebuilds the same ID after a restart, cannot bring it back.
func (s *Memory) PutAlert(alert domain.Alert) domain.Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	// Only the store sets these, whatever a caller's copy carries.
	alert.SilencedAt, alert.DeletedAt = nil, nil
	if previous, ok := s.alerts[alert.ID]; ok && previous.DeletedAt != nil {
		return previous
	} else if ok {
		alert.StartedAt = previous.StartedAt
		alert.SilencedAt = previous.SilencedAt
	} else if alert.StartedAt.IsZero() {
		alert.StartedAt = now
	}
	alert.UpdatedAt = now
	if alert.Status == "resolved" && alert.ResolvedAt == nil {
		alert.ResolvedAt = &now
	} else if alert.Status != "resolved" {
		alert.ResolvedAt = nil
	}
	if alert.Status == "silenced" && alert.SilencedAt == nil {
		alert.SilencedAt = &now
	}
	s.alerts[alert.ID] = alert
	return alert
}

// ListAlerts is the live list: every alert not deleted, newest change first.
func (s *Memory) ListAlerts() []domain.Alert {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Alert, 0, len(s.alerts))
	for _, item := range s.alerts {
		if item.DeletedAt == nil {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items
}

// AlertHistory is every alert, deleted ones included, that was open at some
// moment in [from, to), oldest first. An alert deleted while open counts as
// open until its delete.
func (s *Memory) AlertHistory(from, to time.Time) []domain.Alert {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.Alert{}
	for _, item := range s.alerts {
		if ended := item.EndedAt(); item.StartedAt.Before(to) && (ended == nil || !ended.Before(from)) {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].StartedAt.Equal(items[j].StartedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].StartedAt.Before(items[j].StartedAt)
	})
	return items
}

func (s *Memory) Alert(id string) (domain.Alert, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.alerts[id]
	if item.DeletedAt != nil {
		return domain.Alert{}, false
	}
	return item, ok
}

// DeleteAlert takes an alert off the live list and keeps it in the history.
// PurgeDeletedAlerts drops it once it has outlived AlertHistoryRetention.
func (s *Memory) DeleteAlert(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	alert, ok := s.alerts[id]
	if !ok || alert.DeletedAt != nil {
		return ErrNotFound
	}
	now := time.Now().UTC()
	alert.DeletedAt = &now
	s.alerts[id] = alert
	return nil
}

// PurgeDeletedAlerts drops at most limit alerts deleted before cutoff and
// returns how many it dropped. The limit bounds one run; a backlog is worked
// off by the runs after it.
func (s *Memory) PurgeDeletedAlerts(cutoff time.Time, limit int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	purged := 0
	for key, item := range s.alerts {
		if purged == limit {
			break
		}
		if item.DeletedAt != nil && item.DeletedAt.Before(cutoff) {
			delete(s.alerts, key)
			purged++
		}
	}
	return purged
}

func (s *Memory) PutIncident(incident domain.Incident) domain.Incident {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.incidents[incident.ID]; ok {
		incident.CreatedAt = previous.CreatedAt
	} else {
		incident.CreatedAt = now
	}
	incident.UpdatedAt = now
	if incident.Status == "resolved" && incident.ResolvedAt == nil {
		incident.ResolvedAt = &now
	} else if incident.Status != "resolved" {
		incident.ResolvedAt = nil
	}
	s.incidents[incident.ID] = incident
	return incident
}

func (s *Memory) ListIncidents() []domain.Incident {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Incident, 0, len(s.incidents))
	for _, item := range s.incidents {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}
func (s *Memory) Incident(id string) (domain.Incident, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.incidents[id]
	return item, ok
}
func (s *Memory) AddIncidentEvent(event domain.IncidentEvent) domain.IncidentEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incidentEvents[event.IncidentID] = append(s.incidentEvents[event.IncidentID], event)
	return event
}
func (s *Memory) IncidentEvents(incidentID string) []domain.IncidentEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := append([]domain.IncidentEvent(nil), s.incidentEvents[incidentID]...)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	return items
}

func (s *Memory) DeleteIncident(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.incidents[id]; !ok {
		return ErrNotFound
	}
	delete(s.incidents, id)
	delete(s.incidentEvents, id)
	return nil
}

// Operations live in the state document, which is rewritten whole on every
// save, and an inventory refresh answers with the whole host report -- already
// stored as the inventory. Both are bounded so the duplicate stays small.
const (
	operationResultLimit = 4 << 10
	operationHistory     = 500
)

// Report returns one operation's full output while it is still held.
func (s *Memory) Report(operationID string) (string, bool) {
	return s.reports.Get(operationID)
}

// summariseReport is what goes in the state document instead of the report.
// A trailing newline ends the last line rather than starting another one.
func summariseReport(result string) string {
	lines := strings.Count(strings.TrimSuffix(result, "\n"), "\n") + 1
	return fmt.Sprintf("%d lines, %d bytes", lines, len(result))
}

func truncateResult(result string) string {
	if len(result) <= operationResultLimit {
		return result
	}
	return result[:operationResultLimit] + "\n… truncated; the full report is on the resource it describes"
}

func (s *Memory) PutOperation(operation domain.Operation) domain.Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.operations[operation.ID]; ok {
		operation.CreatedAt = previous.CreatedAt
	} else {
		operation.CreatedAt = now
	}
	operation.UpdatedAt = now
	operation.Result = truncateResult(operation.Result)
	s.operations[operation.ID] = operation
	s.pruneOperations()
	return operation
}

// pruneOperations keeps the most recent finished operations. Callers hold the
// write lock; anything unfinished is kept whatever its age.
func (s *Memory) pruneOperations() {
	if len(s.operations) <= operationHistory {
		return
	}
	finished := make([]domain.Operation, 0, len(s.operations))
	for _, operation := range s.operations {
		if operation.FinishedAt != nil {
			finished = append(finished, operation)
		}
	}
	if len(finished) <= operationHistory {
		return
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].UpdatedAt.After(finished[j].UpdatedAt) })
	for _, operation := range finished[operationHistory:] {
		delete(s.operations, operation.ID)
	}
}

func (s *Memory) ListOperations() []domain.Operation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Operation, 0, len(s.operations))
	for _, item := range s.operations {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

func (s *Memory) Operation(id string) (domain.Operation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	operation, ok := s.operations[id]
	return operation, ok
}

func (s *Memory) ClaimOperation(nodeID string) (domain.Operation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	var selected domain.Operation
	found := false
	for id, operation := range s.operations {
		expired := operation.Status == "running" && operation.LeaseUntil != nil && operation.LeaseUntil.Before(now)
		if !contains(operation.TargetIDs, nodeID) || operation.Status != "pending" && !expired {
			continue
		}
		// An action that changes the host is never retried on a lost lease.
		// The agent held it, the lease ran out, and nobody can say whether the
		// host was touched; sending it again would be a restart, a fence or a
		// promote nobody asked for twice. It fails here and a person decides.
		if expired && (operation.Attempts >= 3 || domain.ActuatorAction(operation.Type)) {
			operation.Status = "failed"
			operation.Error = "operation lease expired after maximum attempts"
			if domain.ActuatorAction(operation.Type) {
				operation.Error = operation.Type + " completion unknown; automatic retry disabled"
			}
			operation.UpdatedAt = now
			operation.FinishedAt = &now
			operation.LeaseUntil = nil
			s.operations[id] = operation
			if execution, ok := s.executions[operation.ExecutionID]; ok {
				execution.Status = "failed"
				execution.UpdatedAt = now
				execution.FinishedAt = &now
				s.executions[execution.ID] = execution
			}
			continue
		}
		if !found || operation.CreatedAt.Before(selected.CreatedAt) {
			selected = operation
			found = true
		}
	}
	if !found {
		return domain.Operation{}, false
	}
	leaseUntil := now.Add(45 * time.Second)
	selected.Status = "running"
	selected.StartedAt = &now
	selected.LeaseUntil = &leaseUntil
	selected.Attempts++
	selected.UpdatedAt = now
	s.operations[selected.ID] = selected
	return selected, true
}

func (s *Memory) CompleteOperation(id, nodeID, status, result, operationError string) (domain.Operation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	operation, ok := s.operations[id]
	if !ok || operation.Status != "running" || !contains(operation.TargetIDs, nodeID) {
		return domain.Operation{}, false
	}
	now := time.Now().UTC()
	operation.Status = status
	// A log read answers with more than the state document should carry, so
	// the text is held aside and the operation keeps a line saying what is
	// there. Everything else keeps its output where it always was.
	if operation.Type == "logs.capture" && result != "" {
		s.reports.Put(id, result)
		operation.Result = summariseReport(result)
	} else {
		operation.Result = truncateResult(result)
	}
	operation.Error = operationError
	operation.UpdatedAt = now
	operation.FinishedAt = &now
	operation.LeaseUntil = nil
	s.operations[id] = operation
	if operation.ExecutionID != "" {
		if execution, exists := s.executions[operation.ExecutionID]; exists {
			execution.UpdatedAt = now
			if status == "failed" {
				execution.Status = "failed"
				execution.FinishedAt = &now
			} else {
				nextFound := false
				for _, operationID := range execution.OperationIDs {
					next := s.operations[operationID]
					if next.StepIndex == operation.StepIndex+1 {
						next.Status = "pending"
						next.UpdatedAt = now
						s.operations[operationID] = next
						nextFound = true
						break
					}
				}
				if !nextFound {
					execution.Status = "succeeded"
					execution.FinishedAt = &now
				}
			}
			s.executions[execution.ID] = execution
		}
	}
	return operation, true
}

// allowSelf carries the caller's operations:approve-self grant.
func (s *Memory) ApproveOperation(id, approver string, allowSelf bool) (domain.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	operation, ok := s.operations[id]
	if !ok {
		return domain.Operation{}, ErrNotFound
	}
	if operation.Status != "awaiting_approval" {
		return domain.Operation{}, errors.New("operation is not awaiting approval")
	}
	if operation.RequestedBy == approver && !allowSelf {
		return domain.Operation{}, errors.New("the requester cannot approve their own operation; this needs a second identity, or a role holding operations:approve-self")
	}
	now := time.Now().UTC()
	operation.ApprovedBy = approver
	operation.Status = "pending"
	operation.UpdatedAt = now
	s.operations[id] = operation
	return operation, nil
}

func (s *Memory) PutAlertRule(rule domain.AlertRule) domain.AlertRule {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.alertRules[rule.ID]; ok {
		rule.CreatedAt = previous.CreatedAt
	} else {
		rule.CreatedAt = now
	}
	rule.UpdatedAt = now
	s.alertRules[rule.ID] = rule
	return rule
}
func (s *Memory) ListAlertRules() []domain.AlertRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.AlertRule, 0, len(s.alertRules))
	for _, item := range s.alertRules {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}
func (s *Memory) AlertRule(id string) (domain.AlertRule, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.alertRules[id]
	return item, ok
}
func (s *Memory) DeleteAlertRule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.alertRules[id]; !ok {
		return ErrNotFound
	}
	delete(s.alertRules, id)
	return nil
}

func (s *Memory) PutAlertSilence(silence domain.AlertSilence) domain.AlertSilence {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.alertSilences[silence.ID]; ok {
		silence.CreatedAt = previous.CreatedAt
	} else if silence.CreatedAt.IsZero() {
		silence.CreatedAt = time.Now().UTC()
	}
	s.alertSilences[silence.ID] = silence
	return silence
}

func (s *Memory) ListAlertSilences() []domain.AlertSilence {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.AlertSilence, 0, len(s.alertSilences))
	for _, item := range s.alertSilences {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].StartsAt.After(items[j].StartsAt) })
	return items
}

func (s *Memory) AlertSilence(id string) (domain.AlertSilence, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.alertSilences[id]
	return item, ok
}

func (s *Memory) DeleteAlertSilence(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.alertSilences[id]; !ok {
		return ErrNotFound
	}
	delete(s.alertSilences, id)
	return nil
}

func (s *Memory) PutRunbook(runbook domain.Runbook) domain.Runbook {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if previous, ok := s.runbooks[runbook.ID]; ok {
		runbook.CreatedAt = previous.CreatedAt
		// The version counts the writes. An approval of a procedure binds to
		// it, so an edit after the procedure was shown is approved again
		// rather than run. The caller never sets it.
		runbook.Version = domain.RunbookVersion(previous) + 1
	} else {
		runbook.CreatedAt = now
		runbook.Version = 1
	}
	runbook.UpdatedAt = now
	s.runbooks[runbook.ID] = runbook
	return runbook
}
func (s *Memory) ListRunbooks() []domain.Runbook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.Runbook, 0, len(s.runbooks))
	for _, item := range s.runbooks {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}
func (s *Memory) DeleteRunbook(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runbooks[id]; !ok {
		return ErrNotFound
	}
	delete(s.runbooks, id)
	return nil
}

func (s *Memory) Runbook(id string) (domain.Runbook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.runbooks[id]
	return item, ok
}

func (s *Memory) CreateRunbookExecution(execution domain.RunbookExecution, operations []domain.Operation) domain.RunbookExecution {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executions[execution.ID] = execution
	for _, operation := range operations {
		s.operations[operation.ID] = operation
	}
	return execution
}
func (s *Memory) ListRunbookExecutions() []domain.RunbookExecution {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.RunbookExecution, 0, len(s.executions))
	for _, item := range s.executions {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

func (s *Memory) RunbookExecution(id string) (domain.RunbookExecution, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	execution, ok := s.executions[id]
	return execution, ok
}

// allowSelf carries the caller's runbooks:approve-self grant.
func (s *Memory) ApproveRunbookExecution(id, approver string, allowSelf bool) (domain.RunbookExecution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	execution, ok := s.executions[id]
	if !ok {
		return domain.RunbookExecution{}, ErrNotFound
	}
	if execution.Status != "awaiting_approval" {
		return domain.RunbookExecution{}, errors.New("execution is not awaiting approval")
	}
	if execution.RequestedBy == approver && !allowSelf {
		return domain.RunbookExecution{}, errors.New("the requester cannot approve their own execution; this needs a second identity, or a role holding runbooks:approve-self")
	}
	now := time.Now().UTC()
	execution.ApprovedBy = approver
	execution.Status = "running"
	execution.UpdatedAt = now
	if len(execution.OperationIDs) > 0 {
		operation := s.operations[execution.OperationIDs[0]]
		operation.Status = "pending"
		operation.ApprovedBy = approver
		operation.UpdatedAt = now
		s.operations[operation.ID] = operation
	}
	s.executions[id] = execution
	return execution, nil
}

func (s *Memory) PutTerminal(session domain.TerminalSession) domain.TerminalSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.terminals[session.ID]; ok {
		session.CreatedAt = previous.CreatedAt
	}
	s.terminals[session.ID] = session
	return session
}
func (s *Memory) ListTerminals() []domain.TerminalSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.TerminalSession, 0, len(s.terminals))
	for _, item := range s.terminals {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}
func (s *Memory) Terminal(id string) (domain.TerminalSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.terminals[id]
	return item, ok
}

func (s *Memory) PutTerminalCommand(command domain.TerminalCommand) domain.TerminalCommand {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalCommands[command.ID] = command
	return command
}

func (s *Memory) TerminalCommands(sessionID string) []domain.TerminalCommand {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.TerminalCommand{}
	for _, command := range s.terminalCommands {
		if command.SessionID == sessionID {
			items = append(items, command)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	return items
}

func (s *Memory) ClaimTerminalCommand(targetID string) (domain.TerminalCommand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var selected domain.TerminalCommand
	found := false
	now := time.Now().UTC()
	for id, command := range s.terminalCommands {
		if command.Status == "running" && command.StartedAt != nil && command.StartedAt.Before(now.Add(-45*time.Second)) {
			command.Status = "failed"
			command.Error = "terminal command completion unknown after execution timeout"
			command.FinishedAt = &now
			s.terminalCommands[id] = command
			continue
		}
		if command.TargetID != targetID || command.Status != "queued" {
			continue
		}
		session, ok := s.terminals[command.SessionID]
		if !ok || session.Status != "active" {
			continue
		}
		if !found || command.CreatedAt.Before(selected.CreatedAt) {
			selected, found = command, true
		}
	}
	if !found {
		return domain.TerminalCommand{}, false
	}
	selected.Status = "running"
	selected.StartedAt = &now
	s.terminalCommands[selected.ID] = selected
	return selected, true
}

func (s *Memory) CompleteTerminalCommand(id, targetID, status, output, commandError string) (domain.TerminalCommand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	command, ok := s.terminalCommands[id]
	if !ok || command.Status != "running" || command.TargetID != targetID {
		return domain.TerminalCommand{}, false
	}
	now := time.Now().UTC()
	command.Status = status
	command.Output = output
	command.Error = commandError
	command.FinishedAt = &now
	s.terminalCommands[id] = command
	return command, true
}

func (s *Memory) CancelTerminalCommands(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for id, command := range s.terminalCommands {
		if command.SessionID != sessionID || command.Status != "queued" {
			continue
		}
		command.Status = "canceled"
		command.FinishedAt = &now
		s.terminalCommands[id] = command
	}
}

func (s *Memory) PutInventory(inventory domain.AgentInventory) domain.AgentInventory {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inventories[inventory.AgentID] = inventory
	if s.dirtyInventories == nil {
		s.dirtyInventories = map[string]bool{}
	}
	s.dirtyInventories[inventory.AgentID] = true
	return inventory
}

// PendingInventories returns the reports changed since the last save.
func (s *Memory) PendingInventories() []domain.AgentInventory {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.AgentInventory, 0, len(s.dirtyInventories))
	for agentID := range s.dirtyInventories {
		if inventory, ok := s.inventories[agentID]; ok {
			items = append(items, inventory)
		}
	}
	return items
}

func (s *Memory) acknowledgeInventories(items []domain.AgentInventory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range items {
		if current, ok := s.inventories[item.AgentID]; ok && current.ObservedAt.Equal(item.ObservedAt) {
			delete(s.dirtyInventories, item.AgentID)
		}
	}
}

// ReplaceInventories loads reports read from storage without marking them dirty.
func (s *Memory) ReplaceInventories(items []domain.AgentInventory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inventories = make(map[string]domain.AgentInventory, len(items))
	for _, item := range items {
		s.inventories[item.AgentID] = item
	}
	s.dirtyInventories = map[string]bool{}
}

// markAllInventoriesDirty schedules every report for the next save, used when
// they are carried in from a store that held them another way.
func (s *Memory) markAllInventoriesDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirtyInventories == nil {
		s.dirtyInventories = map[string]bool{}
	}
	for agentID := range s.inventories {
		s.dirtyInventories[agentID] = true
	}
}
func (s *Memory) Inventory(agentID string) (domain.AgentInventory, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.inventories[agentID]
	return item, ok
}
func (s *Memory) Inventories() []domain.AgentInventory {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.AgentInventory, 0, len(s.inventories))
	for _, item := range s.inventories {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ObservedAt.After(items[j].ObservedAt) })
	return items
}

func contains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}
