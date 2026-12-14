package store

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func auditIDs(memory *Memory) map[string]bool {
	ids := map[string]bool{}
	for _, event := range memory.Audit() {
		ids[event.ID] = true
	}
	return ids
}

// Refused agents retrying every few seconds fill the machine cap, not people's.
func TestAMachineFloodDoesNotEvictAPersonsEvent(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	memory.AddAudit(domain.AuditEvent{ID: "rule-change", Timestamp: now, Actor: "operator", Action: "PUT", Target: "/api/v1/alert-rules/cpu"})
	flood := DefaultAuditRetention.MaxMachine * 3
	for index := 0; index < flood; index++ {
		actor := domain.AuditActorAnonymous
		if index%2 == 0 {
			actor = domain.AuditActorAgent
		}
		memory.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("machine-%d", index), Timestamp: now, Actor: actor, Result: "failed"})
	}
	ids := auditIDs(memory)
	if !ids["rule-change"] {
		t.Fatal("the person's event was evicted by machine events")
	}
	if len(ids) != DefaultAuditRetention.MaxMachine+1 {
		t.Fatalf("held %d events, want the machine cap %d plus the person's", len(ids), DefaultAuditRetention.MaxMachine)
	}
	if ids["machine-0"] || !ids[fmt.Sprintf("machine-%d", flood-1)] {
		t.Fatal("the cap should drop the oldest machine events and keep the newest")
	}
}

func TestAuditEventsPastTheRetentionWindowAreDropped(t *testing.T) {
	now := time.Now().UTC()
	state, err := json.Marshal(snapshot{Audit: []domain.AuditEvent{
		{ID: "expired-person", Timestamp: now.Add(-366 * 24 * time.Hour), Actor: "operator"},
		{ID: "expired-agent", Timestamp: now.Add(-366 * 24 * time.Hour), Actor: domain.AuditActorAgent},
		{ID: "kept-person", Timestamp: now.Add(-364 * 24 * time.Hour), Actor: "operator"},
		{ID: "kept-agent", Timestamp: now.Add(-time.Hour), Actor: domain.AuditActorAgent},
	}})
	if err != nil {
		t.Fatal(err)
	}
	memory, err := RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	ids := auditIDs(memory)
	if ids["expired-person"] || ids["expired-agent"] || !ids["kept-person"] || !ids["kept-agent"] {
		t.Fatalf("after restore with the default 365 days: %v", ids)
	}

	// A shorter window set at startup applies to what is already held.
	memory.SetAuditRetention(AuditRetention{MaxAge: 30 * 24 * time.Hour, MaxPeople: 10, MaxMachine: 10})
	ids = auditIDs(memory)
	if ids["kept-person"] || !ids["kept-agent"] {
		t.Fatalf("after a 30-day window: %v", ids)
	}
}

// The state document keeps both kinds, and a restart restores them.
func TestAuditSurvivesTheStateDocument(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	memory.AddAudit(domain.AuditEvent{ID: "person", Timestamp: now.Add(-time.Minute), Actor: "operator"})
	memory.AddAudit(domain.AuditEvent{ID: "agent", Timestamp: now, Actor: domain.AuditActorAgent})
	data, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(data)
	if err != nil {
		t.Fatal(err)
	}
	events := restored.Audit()
	if len(events) != 2 || events[0].ID != "agent" || events[1].ID != "person" {
		t.Fatalf("restored %+v", events)
	}
}

// A huge configured window is capped rather than overflowing into a negative
// age that would drop every event.
func TestAHugeRetentionWindowKeepsRecentEvents(t *testing.T) {
	if got := AuditRetentionDays(200000); got != MaxAuditRetentionDays*24*time.Hour {
		t.Fatalf("200000 days became %v", got)
	}
	m := NewMemory()
	m.SetAuditRetention(AuditRetention{MaxAge: AuditRetentionDays(math.MaxInt), MaxPeople: 10, MaxMachine: 10})
	m.AddAudit(domain.AuditEvent{Actor: "admin", Action: "POST", Timestamp: time.Now()})
	if len(m.Audit()) != 1 {
		t.Fatal("a recent event was dropped under a huge retention window")
	}
}

// Anyone can make refused sign-ins, so a guessing run evicts its own kind and
// leaves people's actions alone.
func TestRefusedSignInsEvictTheirOwnKindBeforePeoplesEvents(t *testing.T) {
	memory := NewMemory()
	memory.SetAuditRetention(AuditRetention{MaxAge: time.Hour, MaxPeople: 10, MaxMachine: 10})
	now := time.Now().UTC()
	for index := 0; index < 10; index++ {
		memory.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("person-%d", index), Timestamp: now, Actor: "operator", Action: "PUT"})
	}
	flood := MaxRefusedSignIns + 50
	for index := 0; index < flood; index++ {
		memory.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("refused-%d", index), Timestamp: now, Actor: domain.AuditActorAnonymous, Result: "failed", Metadata: map[string]string{domain.AuditAttemptedUser: "admin"}})
	}
	ids := auditIDs(memory)
	for index := 0; index < 10; index++ {
		if !ids[fmt.Sprintf("person-%d", index)] {
			t.Fatalf("person-%d was evicted by refused sign-ins", index)
		}
	}
	if len(ids) != 10+MaxRefusedSignIns || ids["refused-0"] || !ids[fmt.Sprintf("refused-%d", flood-1)] {
		t.Fatalf("held %d events, want the 10 people's and the newest %d refused sign-ins", len(ids), MaxRefusedSignIns)
	}
}
