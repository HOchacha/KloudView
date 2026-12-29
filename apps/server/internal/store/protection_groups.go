package store

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Protection groups are kept the way sites are, and for the same reason. The
// record is one map and the membership another, keyed by the service rather
// than listed on the group, so no group can name a service another group also
// names: the map cannot hold two groups for one service, and no rule has to
// enforce it.

func (s *Memory) PutProtectionGroup(group domain.ProtectionGroup) domain.ProtectionGroup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putProtectionGroupLocked(group)
}

func (s *Memory) putProtectionGroupLocked(group domain.ProtectionGroup) domain.ProtectionGroup {
	now := time.Now().UTC()
	if previous, ok := s.protectionGroups[group.ID]; ok {
		group.CreatedAt = previous.CreatedAt
	} else {
		group.CreatedAt = now
	}
	group.UpdatedAt = now
	s.protectionGroups[group.ID] = group
	return group
}

func (s *Memory) ProtectionGroup(id string) (domain.ProtectionGroup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	group, ok := s.protectionGroups[id]
	return group, ok
}

func (s *Memory) ListProtectionGroups() []domain.ProtectionGroup {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]domain.ProtectionGroup, 0, len(s.protectionGroups))
	for _, group := range s.protectionGroups {
		items = append(items, group)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// MemberConflict is a service a group may not take, and the group that holds
// it.
type MemberConflict struct {
	NodeID  string
	Service string
	GroupID string
}

// ErrMemberConflict is another group's claim on a service.
var ErrMemberConflict = errors.New("another protection group holds one of these services")

// ProtectionUse is a protection group that names a record something is trying
// to delete. It is an error so a delete can refuse under the same lock that
// would have carried it out, rather than checking first and racing a group
// written in between.
//
// The alternative, deleting anyway and marking the group, was not taken: a
// group is a record of what a recovery would do, and a member or a site
// disappearing out of one changes what it says without anybody deciding to.
// Refusing leaves the operator one step to take -- remove it from the group --
// and that step is audited.
type ProtectionUse struct {
	GroupID   string
	GroupName string
	// Field is how the group uses the record: its primary site, its recovery
	// site, a member or a protection source.
	Field string
}

func (u *ProtectionUse) Error() string {
	return fmt.Sprintf("protection group %s names this as its %s", u.GroupName, u.Field)
}

// AssignProtectionMembers makes members exactly the members of groupID. A
// service another group holds is refused and nothing is written.
func (s *Memory) AssignProtectionMembers(groupID string, members []domain.ProtectionMember) (MemberConflict, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assignProtectionMembersLocked(groupID, members)
}

func (s *Memory) assignProtectionMembersLocked(groupID string, members []domain.ProtectionMember) (MemberConflict, bool) {
	wanted := make(map[string]domain.ProtectionMember, len(members))
	for _, member := range members {
		key := domain.ProtectionMemberKey(member.NodeID, member.Service)
		if held, ok := s.protectionMembers[key]; ok && held.GroupID != groupID {
			return MemberConflict{NodeID: member.NodeID, Service: member.Service, GroupID: held.GroupID}, false
		}
		member.GroupID = groupID
		wanted[key] = member
	}
	for key, held := range s.protectionMembers {
		if held.GroupID == groupID {
			if _, keep := wanted[key]; !keep {
				delete(s.protectionMembers, key)
			}
		}
	}
	for key, member := range wanted {
		s.protectionMembers[key] = member
	}
	return MemberConflict{}, true
}

// ProtectionMembers are a group's members, by node and then by service.
func (s *Memory) ProtectionMembers(groupID string) []domain.ProtectionMember {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.protectionMembersLocked(groupID)
}

func (s *Memory) protectionMembersLocked(groupID string) []domain.ProtectionMember {
	members := []domain.ProtectionMember{}
	for _, member := range s.protectionMembers {
		if member.GroupID == groupID {
			members = append(members, member)
		}
	}
	sortMembers(members)
	return members
}

// sortMembers puts a group's members in the order a recovery would start them,
// and names within an order in a fixed one, so two reads agree.
func sortMembers(members []domain.ProtectionMember) {
	sort.Slice(members, func(i, j int) bool {
		if members[i].StartOrder != members[j].StartOrder {
			return members[i].StartOrder < members[j].StartOrder
		}
		if members[i].NodeID != members[j].NodeID {
			return members[i].NodeID < members[j].NodeID
		}
		return members[i].Service < members[j].Service
	})
}

// ServiceProtectionGroups is every service's group, by the key a membership is
// stored under, read once for a list that would otherwise ask service by
// service.
func (s *Memory) ServiceProtectionGroups() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	groups := make(map[string]string, len(s.protectionMembers))
	for key, member := range s.protectionMembers {
		groups[key] = member.GroupID
	}
	return groups
}

// UpdateProtectionGroup writes a group's record and its members as one step,
// and only while the group is still the one the caller read: read is that
// record's UpdatedAt. The two are one write because the authorization was one
// decision: a member this update releases was checked as the group held it a
// moment ago. The record is compared as well as the members, because a target
// or a protection source somebody else just saved would otherwise be written
// over by an author who never saw it.
func (s *Memory) UpdateProtectionGroup(group domain.ProtectionGroup, read time.Time, members, expected []domain.ProtectionMember) (domain.ProtectionGroup, MemberConflict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.protectionGroups[group.ID]
	if !ok {
		return domain.ProtectionGroup{}, MemberConflict{}, ErrNotFound
	}
	if !current.UpdatedAt.Equal(read) || !sameMembers(s.protectionMembersLocked(group.ID), expected) {
		return domain.ProtectionGroup{}, MemberConflict{}, ErrChanged
	}
	if conflict, ok := s.assignProtectionMembersLocked(group.ID, members); !ok {
		return domain.ProtectionGroup{}, conflict, ErrMemberConflict
	}
	return s.putProtectionGroupLocked(group), MemberConflict{}, nil
}

// DeleteProtectionGroup removes the group and the memberships that named it,
// and only while those memberships are still the ones the caller was
// authorized against.
func (s *Memory) DeleteProtectionGroup(id string, expected []domain.ProtectionMember) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.protectionGroups[id]; !ok {
		return ErrNotFound
	}
	if !sameMembers(s.protectionMembersLocked(id), expected) {
		return ErrChanged
	}
	// An attempt nobody has settled is the only record that this group's
	// traffic may be moving. It cannot go with the group while it is open.
	for _, attempt := range s.trafficAttempts {
		if attempt.GroupID == id && attempt.Open() {
			return ErrTrafficInFlight
		}
	}
	delete(s.protectionGroups, id)
	for key, member := range s.protectionMembers {
		if member.GroupID == id {
			delete(s.protectionMembers, key)
		}
	}
	// A traffic switch is a standing instruction to move a named group's
	// traffic, so it goes with the group rather than being left behind as a
	// record nothing can reach and nobody will review.
	s.deleteTrafficSwitchLocked(id)
	return nil
}

// sameMembers compares a membership with the one a caller read. The start
// order counts: a group whose order moved under the caller is a group they
// have not seen, and writing their list back would undo the move.
func sameMembers(held, expected []domain.ProtectionMember) bool {
	if len(held) != len(expected) {
		return false
	}
	seen := make(map[string]int, len(expected))
	for _, member := range expected {
		seen[domain.ProtectionMemberKey(member.NodeID, member.Service)] = member.StartOrder
	}
	for _, member := range held {
		order, ok := seen[domain.ProtectionMemberKey(member.NodeID, member.Service)]
		if !ok || order != member.StartOrder {
			return false
		}
	}
	return true
}

// protectionUseOfNodeLocked is the group that names this node, if one does: as
// a member or in a protection source. It is what a delete refuses on.
func (s *Memory) protectionUseOfNodeLocked(nodeID string) error {
	uses := []*ProtectionUse{}
	for _, member := range s.protectionMembers {
		if member.NodeID == nodeID {
			uses = append(uses, s.useLocked(member.GroupID, "member"))
		}
	}
	for _, group := range s.protectionGroups {
		for _, source := range group.Sources {
			if source.NodeID == nodeID {
				uses = append(uses, &ProtectionUse{GroupID: group.ID, GroupName: group.Name, Field: "protection source"})
			}
		}
	}
	return firstUse(uses)
}

// protectionUseOfSiteLocked is the group that names this site, if one does.
func (s *Memory) protectionUseOfSiteLocked(siteID string) error {
	uses := []*ProtectionUse{}
	for _, group := range s.protectionGroups {
		if group.PrimarySiteID == siteID {
			uses = append(uses, &ProtectionUse{GroupID: group.ID, GroupName: group.Name, Field: "primary site"})
		}
		if group.RecoverySiteID == siteID {
			uses = append(uses, &ProtectionUse{GroupID: group.ID, GroupName: group.Name, Field: "recovery site"})
		}
	}
	return firstUse(uses)
}

func (s *Memory) useLocked(groupID, field string) *ProtectionUse {
	use := &ProtectionUse{GroupID: groupID, Field: field}
	if group, ok := s.protectionGroups[groupID]; ok {
		use.GroupName = group.Name
	}
	return use
}

// firstUse names one group, in a fixed order, so a refusal reads the same way
// twice running. An operator clears them one at a time whichever is named.
func firstUse(uses []*ProtectionUse) error {
	if len(uses) == 0 {
		return nil
	}
	sort.Slice(uses, func(i, j int) bool {
		if uses[i].GroupName != uses[j].GroupName {
			return uses[i].GroupName < uses[j].GroupName
		}
		return uses[i].Field < uses[j].Field
	})
	return uses[0]
}
