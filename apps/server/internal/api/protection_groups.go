package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// protectionGroupBody is a group as the API reads and writes it: the record,
// the services it holds the way a site carries its nodes, and what its own
// figures do not meet.
//
// Findings are derived on every read and never stored. There is one place that
// decides whether a target meets a standard, and a stored verdict would be a
// second one that could disagree with it.
type protectionGroupBody struct {
	domain.ProtectionGroup
	// Members are the services the reader may see and HiddenMembers how many
	// more the group holds; the same for the protection sources, which name
	// nodes too. A filtered list with nothing beside it reads as the whole of
	// what the group protects, which is the wrong thing to believe before a
	// recovery.
	Members       []domain.ProtectionMember `json:"members"`
	HiddenMembers int                       `json:"hiddenMembers"`
	HiddenSources int                       `json:"hiddenSources"`
	Findings      []domain.CriteriaFinding  `json:"findings"`
	// ProfileKnown is false for a group pinned to a profile version this
	// server no longer defines. Nothing is judged then: reading it against
	// whatever the newest version says is exactly what pinning prevents.
	ProfileKnown bool `json:"profileKnown"`
	// ProfileLatestVersion is the newest version of the group's profile, so a
	// console can offer to move a group that is behind. Moving it is always
	// somebody's decision.
	ProfileLatestVersion int `json:"profileLatestVersion"`
}

// Bounds on one group. Each is a cap on what one operator's typing can cost
// every later read, not a judgement about how a fleet should be organised.
const (
	protectionMemberLimit   = 500
	protectionSourceLimit   = 64
	protectionDeclarerLimit = 32
	protectionPathLimit     = 16
	protectionNoteLimit     = 1000
	protectionNameLimit     = 64
	// protectionStartOrderLimit is the last position a recovery can start
	// something in: one per member and a little room between them.
	protectionStartOrderLimit = 9999
	// protectionTargetLimit is the longest recovery target a group may carry,
	// in minutes: a year. A longer one is a typing slip, not a plan.
	protectionTargetLimit = 525600
	// protectionRetentionLimit is the longest retention a source may claim, in
	// days: ten years.
	protectionRetentionLimit = 3650
)

// protectionBody reads a group back with the members and sources this reader may see,
// and with what it does not meet. visible answers for one node at a time with
// the whole fleet's scopes already resolved, so a list of groups resolves them
// once rather than once per group.
func protectionBody(stored domain.ProtectionGroup, members []domain.ProtectionMember, visible func(string) bool) protectionGroupBody {
	body := protectionGroupBody{ProtectionGroup: stored, Members: []domain.ProtectionMember{}, Findings: []domain.CriteriaFinding{}}
	for _, member := range members {
		if visible(member.NodeID) {
			member.GroupID = ""
			body.Members = append(body.Members, member)
			continue
		}
		body.HiddenMembers++
	}
	sources := []domain.ProtectionSource{}
	for _, source := range stored.Sources {
		if visible(source.NodeID) {
			sources = append(sources, source)
			continue
		}
		body.HiddenSources++
	}
	body.Sources = sources
	if latest, ok := domain.LatestProfile(stored.ProfileID); ok {
		body.ProfileLatestVersion = latest.Version
	}
	if profile, ok := domain.Profile(stored.ProfileID, stored.ProfileVersion); ok {
		body.ProfileKnown = true
		body.Findings = domain.ProtectionFindings(stored, profile)
	}
	return body
}

func (s *Server) listProtectionGroups(w http.ResponseWriter, r *http.Request) {
	visible := s.resourceAuthorizer(r, "protection-groups", "read")
	items := []protectionGroupBody{}
	for _, stored := range s.store.ListProtectionGroups() {
		if s.authorizeConfiguredScope(r, "protection-groups", "read", "", stored.Tags) {
			items = append(items, protectionBody(stored, s.store.ProtectionMembers(stored.ID), visible))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createProtectionGroup(w http.ResponseWriter, r *http.Request) {
	var body protectionGroupBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if code, err := s.validateProtectionGroup(&body.ProtectionGroup, body.Members, domain.ProtectionGroup{}); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "protection-groups", "create", "", body.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	// Who may declare a disaster for this group is its own grant, and nobody
	// writes themselves onto the list. A group created with a list already on
	// it is the same change as one added later. See declarer_authority.go.
	if refusal := s.declarerChangeRefused(r, nil, body.Declarers, body.Tags); refusal != "" {
		s.recordAuthorityRefused(r, "protection-group-declarers", "", refusal)
		writeError(w, http.StatusForbidden, "declare_authority_required", refusal)
		return
	}
	// One scope resolution for the whole request: each call scans every
	// membership and relation, which on a fleet of tens of thousands of
	// resources is the most expensive thing a group write does.
	scopes := s.store.ResourceScopes()
	visible := s.resourceAuthorizerWith(r, "protection-groups", "read", scopes)
	if !s.protectionNodesNamed(w, body.Members, body.Sources, visible) {
		return
	}
	// A group being created holds nothing yet, so every service it names is
	// one joining it, and putting a service in a group is a statement about
	// the node that runs it.
	if !s.protectionMemberChangesAllowed(w, s.resourceAuthorizerWith(r, "protection-groups", "create", scopes), nil, body.Members) {
		return
	}
	body.ID = fmt.Sprintf("pg-%d", time.Now().UnixNano())
	// The services are taken before the record is written, so a refused one
	// leaves no half-made group behind: assignment is what can be refused, and
	// writing the record cannot fail.
	conflict, ok := s.store.AssignProtectionMembers(body.ID, body.Members)
	if !ok {
		s.writeMemberConflict(w, conflict)
		return
	}
	stored := s.store.PutProtectionGroup(body.ProtectionGroup)
	s.recordProtectionGroup(r, stored, body.Members, nil, nil, "created")
	if len(stored.Declarers) > 0 {
		s.recordAuthorityChange(r, "protection-group-declarers", stored.ID,
			declarerAuditFields(nil), declarerAuditFields(stored.Declarers))
	}
	writeJSON(w, http.StatusCreated, protectionBody(stored, s.store.ProtectionMembers(stored.ID), visible))
}

func (s *Server) updateProtectionGroup(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	var body protectionGroupBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	body.ID = current.ID
	// The version the author had on screen. A client that sends it is told
	// when somebody saved in between, however long the form was open; without
	// it only a change during this request is caught.
	if !body.UpdatedAt.IsZero() && !body.UpdatedAt.Equal(current.UpdatedAt) {
		s.writeProtectionWriteError(w, store.ErrChanged, store.MemberConflict{})
		return
	}
	if code, err := s.validateProtectionGroup(&body.ProtectionGroup, body.Members, current); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	// Both the group as it is and as it would be: a tag change must not move a
	// group out of a scope its editor may not reach, either way round.
	if !s.authorizeConfiguredScope(r, "protection-groups", "update", "", current.Tags) || !s.authorizeConfiguredScope(r, "protection-groups", "update", "", body.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	// The one field of a group that an editor's grant does not reach. Both tag
	// sets have just been checked, so the scope this is asked under is the
	// group's own either way round.
	if refusal := s.declarerChangeRefused(r, current.Declarers, body.Declarers, body.Tags); refusal != "" {
		s.recordAuthorityRefused(r, "protection-group-declarers", current.ID, refusal)
		writeError(w, http.StatusForbidden, "declare_authority_required", refusal)
		return
	}
	scopes := s.store.ResourceScopes()
	visible := s.resourceAuthorizerWith(r, "protection-groups", "read", scopes)
	held := s.store.ProtectionMembers(current.ID)
	if !s.protectionNodesNamed(w, body.Members, body.Sources, visible) {
		return
	}
	// What this editor cannot see is kept, because the list they were shown
	// never named it: releasing a service outside their scope would change a
	// record the operator never saw. Every service whose group does change is
	// checked next.
	wanted := withHiddenMembers(body.Members, held, visible)
	body.Sources = withHiddenSources(body.Sources, current.Sources, visible)
	if !s.protectionMemberChangesAllowed(w, s.resourceAuthorizerWith(r, "protection-groups", "update", scopes), held, wanted) {
		return
	}
	updated, conflict, err := s.store.UpdateProtectionGroup(body.ProtectionGroup, current.UpdatedAt, wanted, held)
	if err != nil {
		s.writeProtectionWriteError(w, err, conflict)
		return
	}
	s.recordProtectionGroup(r, updated, wanted, &current, held, "updated")
	// A change to the list goes to the authority log as well as the group's
	// own, so an examiner asking who may declare does not have to read every
	// description change to find it.
	if len(addedPrincipals(current.Declarers, updated.Declarers)) > 0 || len(addedPrincipals(updated.Declarers, current.Declarers)) > 0 {
		s.recordAuthorityChange(r, "protection-group-declarers", updated.ID,
			declarerAuditFields(current.Declarers), declarerAuditFields(updated.Declarers))
	}
	writeJSON(w, http.StatusOK, protectionBody(updated, s.store.ProtectionMembers(updated.ID), visible))
}

func (s *Server) deleteProtectionGroup(w http.ResponseWriter, r *http.Request) {
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, "protection-groups", "delete", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	// A delete releases every service the group holds, which is the same
	// change to each of them as taking one out by hand, and needs the same
	// grant.
	held := s.store.ProtectionMembers(group.ID)
	if !s.protectionMemberChangesAllowed(w, s.resourceAuthorizer(r, "protection-groups", "delete"), held, nil) {
		return
	}
	if err := s.store.DeleteProtectionGroup(group.ID, held); err != nil {
		s.writeProtectionWriteError(w, err, store.MemberConflict{})
		return
	}
	// The group's verdict and its open alert go with it. A verdict for a group
	// nobody can name is a row nothing will read, and an alert about one is a
	// row nobody can act on or close.
	if err := s.readiness.DeleteGroupReadiness(r.Context(), group.ID); err != nil {
		slog.Warn("a deleted group's recovery verdict could not be removed", "groupId", group.ID, "error", err)
	}
	s.closeReadinessAlert(group.ID, time.Now().UTC())
	s.recordProtectionGroup(r, domain.ProtectionGroup{ID: group.ID, Name: group.Name}, nil, &group, held, "deleted")
	w.WriteHeader(http.StatusNoContent)
}

// withHiddenMembers is the membership a write leaves: the services the caller
// named, plus the ones the group holds on nodes they cannot see. A console can
// only send back what it was shown, so a PUT from a reader scoped to part of
// the fleet would otherwise release every service outside their scope. It is
// the same choice sites make, for the same reason: refusing the write instead
// would leave such a group uneditable by anyone who cannot see all of it.
func withHiddenMembers(named, held []domain.ProtectionMember, visible func(string) bool) []domain.ProtectionMember {
	wanted := slices.Clone(named)
	for _, member := range held {
		if visible(member.NodeID) {
			continue
		}
		if !slices.ContainsFunc(wanted, func(other domain.ProtectionMember) bool {
			return other.NodeID == member.NodeID && other.Service == member.Service
		}) {
			wanted = append(wanted, member)
		}
	}
	return wanted
}

// withHiddenSources keeps the protection sources on nodes the caller cannot
// see, for the same reason their members are kept.
func withHiddenSources(named, held []domain.ProtectionSource, visible func(string) bool) []domain.ProtectionSource {
	sources := slices.Clone(named)
	for _, source := range held {
		if !visible(source.NodeID) {
			sources = append(sources, source)
		}
	}
	return sources
}

// protectionNodesNamed checks the nodes a write names, as a member or as the
// node whose report carries a source's evidence: each exists, runs services,
// and is one the caller may see. A node outside their scope is refused even
// where naming it changes nothing, so a write cannot be used to find out which
// of a group's members were kept back from the reader.
func (s *Server) protectionNodesNamed(w http.ResponseWriter, members []domain.ProtectionMember, sources []domain.ProtectionSource, visible func(string) bool) bool {
	named := make([]string, 0, len(members)+len(sources))
	for _, member := range members {
		named = append(named, member.NodeID)
	}
	for _, source := range sources {
		named = append(named, source.NodeID)
	}
	for _, nodeID := range named {
		resource, found := s.store.Resource(nodeID)
		if !found {
			writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("node %s not found", nodeID))
			return false
		}
		if !runsServices(resource) {
			writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("%s is not a node or hypervisor, so it runs no services", nodeID))
			return false
		}
		if !visible(nodeID) {
			writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
			return false
		}
	}
	return true
}

// protectionMemberChangesAllowed checks every service whose group a write
// changes: one joining and one leaving are both statements about the node that
// runs it, and either needs the grant for that node. A service that stays is
// not checked, because nothing about it changes. A reorder is a change to the
// group and not to the node, so it needs no node grant.
func (s *Server) protectionMemberChangesAllowed(w http.ResponseWriter, allowed func(string) bool, held, wanted []domain.ProtectionMember) bool {
	for _, nodeID := range changedMemberNodes(held, wanted) {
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

// changedMemberNodes are the nodes of the services a write adds or removes, in
// a fixed order so a refusal names the same node twice running.
func changedMemberNodes(held, wanted []domain.ProtectionMember) []string {
	keys := func(members []domain.ProtectionMember) map[string]string {
		byKey := make(map[string]string, len(members))
		for _, member := range members {
			byKey[domain.ProtectionMemberKey(member.NodeID, member.Service)] = member.NodeID
		}
		return byKey
	}
	before, after := keys(held), keys(wanted)
	changed := []string{}
	for key, nodeID := range after {
		if _, stays := before[key]; !stays && !slices.Contains(changed, nodeID) {
			changed = append(changed, nodeID)
		}
	}
	for key, nodeID := range before {
		if _, stays := after[key]; !stays && !slices.Contains(changed, nodeID) {
			changed = append(changed, nodeID)
		}
	}
	sort.Strings(changed)
	return changed
}

// writeProtectionWriteError answers a refused group write. A membership that
// moved under the caller and a service another group holds are the same kind
// of answer: read the group again and decide against what it says now.
func (s *Server) writeProtectionWriteError(w http.ResponseWriter, err error, conflict store.MemberConflict) {
	var use *store.ProtectionUse
	switch {
	case errors.Is(err, store.ErrTrafficInFlight):
		writeError(w, http.StatusConflict, "traffic_switch_in_flight", "an attempt to move this group's traffic is still open; settle it by looking from outside, then delete the group")
	case errors.Is(err, store.ErrChanged):
		writeError(w, http.StatusConflict, "protection_group_changed", "this group changed since it was read; read it again and retry")
	case errors.Is(err, store.ErrMemberConflict):
		s.writeMemberConflict(w, conflict)
	case errors.As(err, &use):
		writeProtectionUse(w, use)
	default:
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
	}
}

// writeMemberConflict refuses a write because another group holds one of its
// services. It names what an operator recognises rather than the ids they
// would have to look up: this message is the whole of what the console shows
// them, and it has no second request to resolve either id with.
func (s *Server) writeMemberConflict(w http.ResponseWriter, conflict store.MemberConflict) {
	node := conflict.NodeID
	if resource, found := s.store.Resource(conflict.NodeID); found {
		node = resource.DisplayName()
	}
	group := conflict.GroupID
	if held, found := s.store.ProtectionGroup(conflict.GroupID); found {
		group = held.Name
	}
	writeError(w, http.StatusConflict, "service_in_other_group",
		fmt.Sprintf("%s on %s is already in protection group %s; remove it there first", conflict.Service, node, group))
}

// writeProtectionUse refuses deleting a record a group names. The group and
// what it uses the record as are both in the message, because the operator has
// to go to that group and change it.
func writeProtectionUse(w http.ResponseWriter, use *store.ProtectionUse) {
	writeError(w, http.StatusConflict, "in_protection_group",
		fmt.Sprintf("protection group %s names this as its %s; change that group first", use.GroupName, use.Field))
}

// validateProtectionGroup answers for a group an operator wrote. current is
// the stored group for an edit and a zero value for a creation: the profile
// version is read from it, because moving a group to a newer version of a
// standard is a decision, never a side effect of saving a name change.
func (s *Server) validateProtectionGroup(group *domain.ProtectionGroup, members []domain.ProtectionMember, current domain.ProtectionGroup) (string, error) {
	group.Name = strings.TrimSpace(group.Name)
	if err := validateName(group.Name); err != nil {
		return "fields_required", err
	}
	group.Description = strings.TrimSpace(group.Description)
	if len(group.Description) > siteDescriptionLimit {
		return "invalid_description", fmt.Errorf("description is longer than %d characters", siteDescriptionLimit)
	}
	if code, err := validateTags(group.Tags); err != nil {
		return code, err
	}
	if code, err := s.validateProtectionSites(group); err != nil {
		return code, err
	}
	if code, err := validateProtectionProfile(group, current); err != nil {
		return code, err
	}
	for name, target := range map[string]*int{"rtoMinutes": group.RTOMinutes, "rpoMinutes": group.RPOMinutes} {
		if target != nil && (*target < 0 || *target > protectionTargetLimit) {
			return "invalid_target", fmt.Errorf("%s is 0 to %d minutes, or absent where nobody has decided yet", name, protectionTargetLimit)
		}
	}
	if code, err := s.validateProtectionPeople(group); err != nil {
		return code, err
	}
	if code, err := validateProtectionMembers(members); err != nil {
		return code, err
	}
	if code, err := s.validateGroupDependencies(group); err != nil {
		return code, err
	}
	return validateProtectionSources(group)
}

// protectionDependencyLimit is how many groups one may depend on. A shared base
// is one or two things -- the directory, the name service -- and a group that
// named eight would be describing its whole estate rather than its order.
const protectionDependencyLimit = 8

// validateGroupDependencies answers for the groups this one needs first.
//
// A cycle is refused here rather than at the moment somebody tries to fail over,
// because there is no order that satisfies a cycle and the night of the
// disaster is the worst time to discover it. The walk starts from the group as
// it would be saved, so a cycle an edit would create is refused by the edit.
func (s *Server) validateGroupDependencies(group *domain.ProtectionGroup) (string, error) {
	if len(group.DependsOn) == 0 {
		group.DependsOn = []string{}
		return "", nil
	}
	if len(group.DependsOn) > protectionDependencyLimit {
		return "invalid_dependency", fmt.Errorf("a group depends on at most %d others: a shared base is one or two "+
			"things, and a longer list is an estate rather than an order", protectionDependencyLimit)
	}
	named := map[string]bool{}
	for index, dependency := range group.DependsOn {
		dependency = strings.TrimSpace(dependency)
		group.DependsOn[index] = dependency
		switch {
		case dependency == "":
			return "invalid_dependency", fmt.Errorf("a dependency with no group id")
		case dependency == group.ID:
			return "invalid_dependency", fmt.Errorf("a group cannot depend on itself")
		case named[dependency]:
			return "invalid_dependency", fmt.Errorf("%s is named twice", dependency)
		}
		named[dependency] = true
		if _, ok := s.store.ProtectionGroup(dependency); !ok {
			return "group_not_found", fmt.Errorf("protection group %s not found", dependency)
		}
	}
	// Walk from each dependency and refuse a path that comes back here. The
	// stored groups are read as they are, with this group's own new list
	// standing in for whatever is stored for it.
	edges := func(id string) []string {
		if id == group.ID {
			return group.DependsOn
		}
		stored, ok := s.store.ProtectionGroup(id)
		if !ok {
			return nil
		}
		return stored.DependsOn
	}
	seen := map[string]bool{group.ID: true}
	queue := append([]string{}, group.DependsOn...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if id == group.ID {
			return "invalid_dependency", fmt.Errorf("this would make a circle of groups that each need the other " +
				"first, and no order satisfies that. Decide which of them is the shared base")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		queue = append(queue, edges(id)...)
	}
	return "", nil
}

// validateProtectionSites answers for where a group runs and where it comes
// back. A group that fails over to the site it already runs in is refused: it
// reads as a recovery plan and is none.
func (s *Server) validateProtectionSites(group *domain.ProtectionGroup) (string, error) {
	if group.PrimarySiteID == "" {
		return "fields_required", fmt.Errorf("primarySiteId is required: a group runs somewhere")
	}
	if _, ok := s.store.Site(group.PrimarySiteID); !ok {
		return "site_not_found", fmt.Errorf("site %s not found", group.PrimarySiteID)
	}
	if group.RecoverySiteID == "" {
		return "", nil
	}
	if _, ok := s.store.Site(group.RecoverySiteID); !ok {
		return "site_not_found", fmt.Errorf("site %s not found", group.RecoverySiteID)
	}
	if group.RecoverySiteID == group.PrimarySiteID {
		return "invalid_recovery_site", fmt.Errorf("a group cannot recover to the site it already runs in")
	}
	return "", nil
}

// validateProtectionProfile answers for the criteria a group is written
// against, and pins the version.
func validateProtectionProfile(group *domain.ProtectionGroup, current domain.ProtectionGroup) (string, error) {
	if group.ProfileID == "" {
		return "fields_required", fmt.Errorf("profileId is required: it is where this group's targets come from")
	}
	latest, known := domain.LatestProfile(group.ProfileID)
	if !known {
		return "invalid_profile", fmt.Errorf("profileId is one of %v", domain.ProfileIDs())
	}
	switch {
	case group.ProfileVersion == 0 && current.ProfileID == group.ProfileID:
		// An edit that says nothing about the version keeps the one the group
		// was written with.
		group.ProfileVersion = current.ProfileVersion
	case group.ProfileVersion == 0:
		group.ProfileVersion = latest.Version
	}
	profile, defined := domain.Profile(group.ProfileID, group.ProfileVersion)
	if !defined {
		return "invalid_profile", fmt.Errorf("%s version %d is not one this server defines; the newest is %d", group.ProfileID, group.ProfileVersion, latest.Version)
	}
	group.Tier = strings.TrimSpace(group.Tier)
	if len(profile.Tiers) == 0 {
		// A customer's own policy has whatever tiers they use, and this
		// server checks none of them.
		if len(group.Tier) > protectionNameLimit {
			return "invalid_tier", fmt.Errorf("tier is at most %d characters", protectionNameLimit)
		}
		return "", nil
	}
	if group.Tier == "" {
		return "fields_required", fmt.Errorf("tier is required on %s: it is which of its figures this group follows", profile.ID)
	}
	if _, ok := profile.Tier(group.Tier); !ok {
		names := make([]string, 0, len(profile.Tiers))
		for _, tier := range profile.Tiers {
			names = append(names, tier.Name)
		}
		return "invalid_tier", fmt.Errorf("tier on %s version %d is one of %v", profile.ID, profile.Version, names)
	}
	return "", nil
}

// validateProtectionPeople answers for the group's owner and for who may
// declare a disaster. Each is an existing user or team: a name typed into a
// box is nobody to call at three in the morning.
func (s *Server) validateProtectionPeople(group *domain.ProtectionGroup) (string, error) {
	if group.Owner.ID == "" {
		return "fields_required", fmt.Errorf("owner is required: somebody answers for this group")
	}
	if code, err := s.validatePrincipal(group.Owner, "owner"); err != nil {
		return code, err
	}
	if len(group.Declarers) > protectionDeclarerLimit {
		return "invalid_declarers", fmt.Errorf("a group names at most %d people who may declare a disaster", protectionDeclarerLimit)
	}
	seen := map[string]bool{}
	for _, declarer := range group.Declarers {
		if code, err := s.validatePrincipal(declarer, "declarer"); err != nil {
			return code, err
		}
		key := string(declarer.Kind) + "|" + declarer.ID
		if seen[key] {
			return "invalid_declarers", fmt.Errorf("%s %s is listed twice", declarer.Kind, declarer.ID)
		}
		seen[key] = true
	}
	if group.Declarers == nil {
		group.Declarers = []domain.Principal{}
	}
	return "", nil
}

func (s *Server) validatePrincipal(principal domain.Principal, field string) (string, error) {
	code := "invalid_" + field
	if !principal.Kind.Valid() {
		return code, fmt.Errorf("%s kind is %s or %s", field, domain.PrincipalUser, domain.PrincipalTeam)
	}
	if principal.Kind == domain.PrincipalTeam {
		if _, ok := s.store.Team(principal.ID); !ok {
			return code, fmt.Errorf("team %s not found", principal.ID)
		}
		return "", nil
	}
	if _, ok := s.store.User(principal.ID); !ok {
		return code, fmt.Errorf("user %s not found", principal.ID)
	}
	return "", nil
}

// validateProtectionMembers answers for the services a group names. The nodes
// are checked against the fleet and the caller's scope elsewhere; this is the
// shape of the list.
func validateProtectionMembers(members []domain.ProtectionMember) (string, error) {
	if len(members) > protectionMemberLimit {
		return "too_many_members", fmt.Errorf("a group names at most %d services", protectionMemberLimit)
	}
	seen := map[string]bool{}
	for _, member := range members {
		if member.NodeID == "" {
			return "invalid_members", fmt.Errorf("every member names a node")
		}
		if !validServiceName(member.Service) {
			return "invalid_members", fmt.Errorf("a service name is 1 to %d characters of letters, digits, and . _ - @ :", serviceNameLimit)
		}
		key := domain.ProtectionMemberKey(member.NodeID, member.Service)
		if seen[key] {
			return "invalid_members", fmt.Errorf("%s on %s is listed twice", member.Service, member.NodeID)
		}
		seen[key] = true
		if member.StartOrder < 1 || member.StartOrder > protectionStartOrderLimit {
			return "invalid_members", fmt.Errorf("a start order is 1 to %d; services that start together share one", protectionStartOrderLimit)
		}
	}
	return "", nil
}

// validateProtectionSources answers for what protects the group's data. A
// source names the node, kind and name its evidence will arrive under, and the
// data it covers; a report for it may not exist yet, and that is not an error.
func validateProtectionSources(group *domain.ProtectionGroup) (string, error) {
	if len(group.Sources) > protectionSourceLimit {
		return "too_many_sources", fmt.Errorf("a group names at most %d protection sources", protectionSourceLimit)
	}
	seen := map[string]bool{}
	for i := range group.Sources {
		source := &group.Sources[i]
		if !source.Kind.Valid() {
			return "invalid_source", fmt.Errorf("a protection source kind is one of %v", domain.ProtectionSourceKinds)
		}
		if source.NodeID == "" {
			return "invalid_source", fmt.Errorf("every protection source names the node whose agent reports it")
		}
		source.Name = strings.TrimSpace(source.Name)
		if source.Name == "" || len(source.Name) > protectionNameLimit {
			return "invalid_source", fmt.Errorf("a protection source name is 1 to %d characters: what the report calls it", protectionNameLimit)
		}
		key := source.NodeID + "|" + string(source.Kind) + "|" + source.Name
		if seen[key] {
			return "invalid_source", fmt.Errorf("%s %s on %s is listed twice", source.Kind, source.Name, source.NodeID)
		}
		seen[key] = true
		source.Database = strings.TrimSpace(source.Database)
		if len(source.Database) > protectionNameLimit {
			return "invalid_source", fmt.Errorf("a database name is at most %d characters", protectionNameLimit)
		}
		if code, err := validateSourcePaths(source); err != nil {
			return code, err
		}
		if source.RetentionDays < 0 || source.RetentionDays > protectionRetentionLimit {
			return "invalid_source", fmt.Errorf("retentionDays is 0 to %d, or 0 where nobody has decided yet", protectionRetentionLimit)
		}
		source.Note = strings.TrimSpace(source.Note)
		if len(source.Note) > protectionNoteLimit {
			return "invalid_source", fmt.Errorf("a protection source note is longer than %d characters", protectionNoteLimit)
		}
		if source.ID == "" {
			source.ID = fmt.Sprintf("ps-%d-%d", time.Now().UnixNano(), i)
		}
	}
	return "", nil
}

func validateSourcePaths(source *domain.ProtectionSource) (string, error) {
	if len(source.Paths) > protectionPathLimit {
		return "invalid_source", fmt.Errorf("a protection source covers at most %d paths", protectionPathLimit)
	}
	seen := map[string]bool{}
	for _, path := range source.Paths {
		if !absolutePath(path) {
			return "invalid_source", fmt.Errorf("invalid covered path %q: give an absolute path such as /var/lib/postgresql", path)
		}
		if seen[path] {
			return "invalid_source", fmt.Errorf("covered path %s is listed twice", path)
		}
		seen[path] = true
	}
	if source.Paths == nil {
		source.Paths = []string{}
	}
	// A source that covers nothing is not a statement about data. What an
	// operator keeps outside this product is the exception: there is nothing
	// here to name, and saying so is the point of recording it.
	if len(source.Paths) == 0 && source.Database == "" && source.Kind != domain.SourceOther {
		return "invalid_source", fmt.Errorf("protection source %s covers nothing: name the data paths or the database it protects", source.Name)
	}
	return "", nil
}

// validateTags answers for the tags that decide who may see and change a
// record. It is the bound site tags carry, applied to a group's.
func validateTags(tags map[string]string) (string, error) {
	if len(tags) > siteTagLimit {
		return "invalid_tags", fmt.Errorf("a record carries at most %d tags", siteTagLimit)
	}
	for key, value := range tags {
		if strings.TrimSpace(key) == "" || len(key) > 64 || len(value) > 256 {
			return "invalid_tags", fmt.Errorf("tag keys are required and at most 64 characters, values at most 256")
		}
	}
	return "", nil
}

// recordProtectionGroup writes one change to the audit log, field by field.
// What a group commits to is what a bank is examined on, so a change to it is
// worth naming rather than recording as a bare "a PUT succeeded".
func (s *Server) recordProtectionGroup(r *http.Request, after domain.ProtectionGroup, members []domain.ProtectionMember, before *domain.ProtectionGroup, held []domain.ProtectionMember, change string) {
	next := groupFields(&after, members)
	if change == "deleted" {
		next = map[string]json.RawMessage{}
	}
	fields := diffFields(groupFields(before, held), next)
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditProtectionGroup, Target: "/api/v1/protection-groups/" + after.ID, Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), "groupId": after.ID,
			"group": auditCut(after.Name, ruleValueLimit), "change": change,
			"fields": plainJSON(fields),
		},
	})
}

// groupFields is a group as the audit log keeps it, by JSON name: everything an
// operator can set, with the members in the group's own order and nothing the
// store stamps. A nil group is one that did not exist, so every field reads as
// added.
func groupFields(group *domain.ProtectionGroup, members []domain.ProtectionMember) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if group == nil {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(group)), &fields)
	for _, name := range []string{"id", "createdAt", "updatedAt"} {
		delete(fields, name)
	}
	named := make([]string, 0, len(members))
	for _, member := range members {
		named = append(named, fmt.Sprintf("%s|%s@%d", member.NodeID, member.Service, member.StartOrder))
	}
	sort.Strings(named)
	fields["members"] = json.RawMessage(plainJSON(named))
	return fields
}

// listCriteriaProfiles returns every version of every built-in profile. A
// console draws its form from this and docs/api.md quotes it, so the figures
// are written in exactly one place.
func (s *Server) listCriteriaProfiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": domain.CriteriaProfiles})
}

// getCriteriaProfile is one profile: the newest version, or the one a group
// pinned when ?version= names it.
func (s *Server) getCriteriaProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if raw := r.URL.Query().Get("version"); raw != "" {
		version, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "version is a number")
			return
		}
		profile, ok := domain.Profile(id, version)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("%s version %d is not one this server defines", id, version))
			return
		}
		writeJSON(w, http.StatusOK, profile)
		return
	}
	profile, ok := domain.LatestProfile(id)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "criteria profile not found")
		return
	}
	writeJSON(w, http.StatusOK, profile)
}
