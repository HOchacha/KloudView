package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func member(node, service string, order int) domain.ProtectionMember {
	return domain.ProtectionMember{NodeID: node, Service: service, StartOrder: order}
}

// memberNames writes a membership as "node/service@order", in the order it came
// back, so a test says what it means in one line.
func memberNames(members []domain.ProtectionMember) string {
	parts := make([]string, 0, len(members))
	for _, m := range members {
		parts = append(parts, m.NodeID+"/"+m.Service)
	}
	return strings.Join(parts, ",")
}

// groupOf writes a group with its members, the way the API does.
func groupOf(t *testing.T, memory *Memory, id, name string, members ...domain.ProtectionMember) domain.ProtectionGroup {
	t.Helper()
	if conflict, ok := memory.AssignProtectionMembers(id, members); !ok {
		t.Fatalf("assigning %s = %+v", id, conflict)
	}
	return memory.PutProtectionGroup(domain.ProtectionGroup{ID: id, Name: name, PrimarySiteID: "site-seoul"})
}

// A service belongs to one group, and the map that holds the membership is
// what makes that true: a second group naming it is refused and nothing is
// written, so no group is ever left half assigned.
func TestAServiceIsInOneProtectionGroup(t *testing.T) {
	memory := NewMemory()
	groupOf(t, memory, "pg-core", "Core banking", member("node-a", "postgresql.service", 1))
	groupOf(t, memory, "pg-web", "Web", member("node-b", "nginx.service", 1))

	conflict, ok := memory.AssignProtectionMembers("pg-web", []domain.ProtectionMember{
		member("node-b", "nginx.service", 1), member("node-a", "postgresql.service", 2),
	})
	if ok {
		t.Fatal("a service another group holds was taken")
	}
	if conflict.GroupID != "pg-core" || conflict.NodeID != "node-a" || conflict.Service != "postgresql.service" {
		t.Fatalf("the refusal names %+v", conflict)
	}
	// Nothing was written: the web group still holds exactly what it did.
	if got := memberNames(memory.ProtectionMembers("pg-web")); got != "node-b/nginx.service" {
		t.Fatalf("after the refusal the web group holds %s", got)
	}
	// Releasing it there first makes it free to join.
	if _, ok := memory.AssignProtectionMembers("pg-core", nil); !ok {
		t.Fatal("releasing the service")
	}
	if _, ok := memory.AssignProtectionMembers("pg-web", []domain.ProtectionMember{member("node-a", "postgresql.service", 2)}); !ok {
		t.Fatal("a released service was still refused")
	}
}

// Members come back in the order a recovery would start them, whatever order
// they were written in.
func TestMembersComeBackInStartOrder(t *testing.T) {
	memory := NewMemory()
	groupOf(t, memory, "pg-1", "Core",
		member("node-b", "app.service", 3),
		member("node-a", "postgresql.service", 1),
		member("node-a", "redis.service", 2),
		member("node-a", "api.service", 3),
	)
	got := memberNames(memory.ProtectionMembers("pg-1"))
	want := "node-a/postgresql.service,node-a/redis.service,node-a/api.service,node-b/app.service"
	if got != want {
		t.Fatalf("members are %s, want %s", got, want)
	}
}

// The record and the membership are one write, and only while the group holds
// what the caller read: a check made against one membership must not authorize
// a write that lands on another.
func TestAGroupThatMovedUnderTheCallerIsAConflict(t *testing.T) {
	memory := NewMemory()
	group := groupOf(t, memory, "pg-1", "Core", member("node-a", "postgresql.service", 1))
	read := memory.ProtectionMembers("pg-1")

	// Somebody else adds a service in between.
	if _, ok := memory.AssignProtectionMembers("pg-1", []domain.ProtectionMember{
		member("node-a", "postgresql.service", 1), member("node-b", "app.service", 2),
	}); !ok {
		t.Fatal("the concurrent write was refused")
	}
	group.Name = "Core banking"
	if _, _, err := memory.UpdateProtectionGroup(group, group.UpdatedAt, read, read); !errors.Is(err, ErrChanged) {
		t.Fatalf("the stale write answered %v, want ErrChanged", err)
	}
	// And nothing of it landed.
	if stored, _ := memory.ProtectionGroup("pg-1"); stored.Name != "Core" {
		t.Fatalf("the refused write renamed the group to %q", stored.Name)
	}
	// A reorder on its own is a change too: writing an old list back would
	// undo it.
	read = memory.ProtectionMembers("pg-1")
	moved := []domain.ProtectionMember{member("node-a", "postgresql.service", 2), member("node-b", "app.service", 1)}
	if _, ok := memory.AssignProtectionMembers("pg-1", moved); !ok {
		t.Fatal("the reorder was refused")
	}
	if _, _, err := memory.UpdateProtectionGroup(group, group.UpdatedAt, read, read); !errors.Is(err, ErrChanged) {
		t.Fatalf("a write over a reorder answered %v, want ErrChanged", err)
	}
}

// The members did not move, but the record did: writing it back would undo a
// target or a source somebody else just saved.
func TestAGroupRecordThatMovedIsAConflict(t *testing.T) {
	memory := NewMemory()
	group := groupOf(t, memory, "pg-1", "Core", member("node-a", "postgresql.service", 1))
	members := memory.ProtectionMembers("pg-1")
	stale := group.UpdatedAt.Add(-time.Second)
	if _, _, err := memory.UpdateProtectionGroup(group, stale, members, members); !errors.Is(err, ErrChanged) {
		t.Fatalf("a write from an older record answered %v, want ErrChanged", err)
	}
	if _, _, err := memory.UpdateProtectionGroup(group, group.UpdatedAt, members, members); err != nil {
		t.Fatalf("a write from the stored record = %v", err)
	}
}

// A delete takes the memberships with it, so no service is left pointing at a
// group nobody can open.
func TestDeletingAGroupReleasesItsServices(t *testing.T) {
	memory := NewMemory()
	groupOf(t, memory, "pg-1", "Core", member("node-a", "postgresql.service", 1))
	held := memory.ProtectionMembers("pg-1")
	if err := memory.DeleteProtectionGroup("pg-1", held); err != nil {
		t.Fatalf("delete = %v", err)
	}
	if groups := memory.ServiceProtectionGroups(); len(groups) != 0 {
		t.Fatalf("a deleted group still holds %v", groups)
	}
	if err := memory.DeleteProtectionGroup("pg-1", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting it twice = %v", err)
	}
}

// A delete is authorized against the members the caller read, as a site's is.
func TestDeletingAGroupThatMovedIsAConflict(t *testing.T) {
	memory := NewMemory()
	groupOf(t, memory, "pg-1", "Core", member("node-a", "postgresql.service", 1))
	held := memory.ProtectionMembers("pg-1")
	if _, ok := memory.AssignProtectionMembers("pg-1", []domain.ProtectionMember{
		member("node-a", "postgresql.service", 1), member("node-b", "app.service", 2),
	}); !ok {
		t.Fatal("the concurrent write was refused")
	}
	if err := memory.DeleteProtectionGroup("pg-1", held); !errors.Is(err, ErrChanged) {
		t.Fatalf("deleting a group that grew = %v, want ErrChanged", err)
	}
	if _, ok := memory.ProtectionGroup("pg-1"); !ok {
		t.Fatal("the refused delete removed the group anyway")
	}
}

// A site a group runs in or recovers to is not deleted out from under it. The
// refusal names the group and what it uses the site as, which is the whole of
// what an operator is told.
func TestASiteAGroupUsesIsNotDeleted(t *testing.T) {
	memory := NewMemory()
	memory.PutSite(domain.Site{ID: "site-seoul", Name: "Seoul", Role: domain.SitePrimary})
	memory.PutSite(domain.Site{ID: "site-busan", Name: "Busan", Role: domain.SiteRecovery})
	memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "pg-1", Name: "Core banking", PrimarySiteID: "site-seoul", RecoverySiteID: "site-busan",
	})

	var use *ProtectionUse
	err := memory.DeleteSite("site-seoul", nil)
	if !errors.As(err, &use) || use.GroupName != "Core banking" || use.Field != "primary site" {
		t.Fatalf("deleting the primary site = %v (%+v)", err, use)
	}
	if _, ok := memory.Site("site-seoul"); !ok {
		t.Fatal("the refused delete removed the site anyway")
	}
	err = memory.DeleteSite("site-busan", nil)
	if !errors.As(err, &use) || use.Field != "recovery site" {
		t.Fatalf("deleting the recovery site = %v (%+v)", err, use)
	}
	// Once no group names it, it goes.
	memory.PutProtectionGroup(domain.ProtectionGroup{ID: "pg-1", Name: "Core banking", PrimarySiteID: "site-seoul"})
	if err := memory.DeleteSite("site-busan", nil); err != nil {
		t.Fatalf("deleting a site no group names = %v", err)
	}
	// A site no group ever named was never in the way.
	memory.PutSite(domain.Site{ID: "site-jeju", Name: "Jeju", Role: domain.SiteRecovery})
	if err := memory.DeleteSite("site-jeju", nil); err != nil {
		t.Fatalf("deleting an unused site = %v", err)
	}
}

// A node a group would start, or whose agent report would carry a group's
// evidence, is not deleted either. Removing the agent is the usual way a node
// goes, so it is refused there too.
func TestANodeAGroupUsesIsNotDeleted(t *testing.T) {
	memory := NewMemory()
	for _, id := range []string{"node-a", "node-b", "node-c"} {
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: domain.ResourceNode, Health: domain.HealthHealthy})
	}
	memory.UpsertAgent(domain.Agent{ID: "agent-a", NodeID: "node-a", Status: "online"})
	memory.UpsertAgent(domain.Agent{ID: "agent-b", NodeID: "node-b", Status: "online"})
	groupOf(t, memory, "pg-1", "Core banking", member("node-a", "postgresql.service", 1))
	memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "pg-1", Name: "Core banking", PrimarySiteID: "site-seoul",
		Sources: []domain.ProtectionSource{{ID: "ps-1", Kind: domain.SourcePgBackRest, NodeID: "node-b", Name: "main"}},
	})

	var use *ProtectionUse
	if err := memory.DeleteResource("node-a"); !errors.As(err, &use) || use.Field != "member" {
		t.Fatalf("deleting a member node = %v (%+v)", err, use)
	}
	if err := memory.DeleteAgent("agent-a"); !errors.As(err, &use) || use.GroupName != "Core banking" {
		t.Fatalf("removing a member node's agent = %v (%+v)", err, use)
	}
	if _, ok := memory.Agent("agent-a"); !ok {
		t.Fatal("the refused removal took the agent anyway")
	}
	if err := memory.DeleteAgent("agent-b"); !errors.As(err, &use) || use.Field != "protection source" {
		t.Fatalf("removing the node a source reads = %v (%+v)", err, use)
	}
	// A node no group names is removed as it always was.
	if err := memory.DeleteResource("node-c"); err != nil {
		t.Fatalf("deleting an unused node = %v", err)
	}
}

// Groups ride the state document, so a restart does not lose what protects
// what.
func TestProtectionGroupsSurviveARestart(t *testing.T) {
	memory := NewMemory()
	rpo := 5
	groupOf(t, memory, "pg-1", "Core", member("node-a", "postgresql.service", 1))
	memory.PutProtectionGroup(domain.ProtectionGroup{
		ID: "pg-1", Name: "Core banking", PrimarySiteID: "site-seoul", ProfileID: domain.ProfileFinance,
		ProfileVersion: 1, Tier: "core", RPOMinutes: &rpo, CoreBusinessFunction: true,
		Owner:     domain.Principal{Kind: domain.PrincipalTeam, ID: "team-dba"},
		Declarers: []domain.Principal{{Kind: domain.PrincipalUser, ID: "kim"}},
		Sources:   []domain.ProtectionSource{{ID: "ps-1", Kind: domain.SourcePostgreSQLReplication, NodeID: "node-a", Name: "kloudview", RetentionDays: 28}},
	})
	state, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	group, ok := restored.ProtectionGroup("pg-1")
	if !ok || group.Tier != "core" || group.ProfileVersion != 1 || group.RPOMinutes == nil || *group.RPOMinutes != 5 {
		t.Fatalf("after a restart the group is %+v (found %v)", group, ok)
	}
	if len(group.Sources) != 1 || group.Sources[0].Kind != domain.SourcePostgreSQLReplication {
		t.Fatalf("after a restart the sources are %+v", group.Sources)
	}
	if group.Owner.ID != "team-dba" || len(group.Declarers) != 1 {
		t.Fatalf("after a restart the people are %+v / %+v", group.Owner, group.Declarers)
	}
	if got := memberNames(restored.ProtectionMembers("pg-1")); got != "node-a/postgresql.service" {
		t.Fatalf("after a restart the group holds %s", got)
	}
}

// Two writers racing for the same service: one gets it and the other is told
// which group holds it. Neither leaves a group holding a service it never
// listed.
func TestTwoGroupsRacingForOneServiceEndWithOneHoldingIt(t *testing.T) {
	memory := NewMemory()
	memory.PutProtectionGroup(domain.ProtectionGroup{ID: "pg-1", Name: "One"})
	memory.PutProtectionGroup(domain.ProtectionGroup{ID: "pg-2", Name: "Two"})
	taken := member("node-a", "postgresql.service", 1)

	var wait sync.WaitGroup
	results := make(chan bool, 2)
	for _, id := range []string{"pg-1", "pg-2"} {
		wait.Add(1)
		go func(groupID string) {
			defer wait.Done()
			_, ok := memory.AssignProtectionMembers(groupID, []domain.ProtectionMember{taken})
			results <- ok
		}(id)
	}
	wait.Wait()
	close(results)
	won := 0
	for ok := range results {
		if ok {
			won++
		}
	}
	// Both can succeed only if they ran in sequence after one released
	// nothing; what must never happen is the service ending in two groups.
	if won == 0 {
		t.Fatal("neither group took a free service")
	}
	groups := memory.ServiceProtectionGroups()
	if len(groups) != 1 {
		t.Fatalf("one service is in %d groups: %v", len(groups), groups)
	}
}
