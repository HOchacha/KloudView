package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func trafficRecord(groupID string) domain.TrafficSwitch {
	return domain.TrafficSwitch{
		GroupID: groupID,
		DNS: &domain.TrafficDNSPlan{
			Server: "192.0.2.53", Zone: "example.com.", TSIGRef: "tsig-core",
			Records:   []domain.TrafficRecord{{Name: "core.example.com.", Type: "A", Value: "203.0.113.10", TTL: 30}},
			Resolvers: []string{"192.0.2.53"},
		},
	}
}

// A switch and the attempts at it survive a restart, because an attempt whose
// answer was lost has to outlive the restart that lost it.
func TestATrafficSwitchAndItsOpenAttemptSurviveARestart(t *testing.T) {
	memory := NewMemory()
	memory.PutProtectionGroup(domain.ProtectionGroup{ID: "pg-1", Name: "Core banking"})
	memory.PutTrafficSwitch(trafficRecord("pg-1"))
	memory.PutTrafficSwitchAttempt(domain.TrafficSwitchAttempt{
		ID: "ts-open", GroupID: "pg-1", StartedAt: time.Now().UTC(), Outcome: domain.TrafficUnknown,
	})

	path := filepath.Join(t.TempDir(), "state.json")
	if err := memory.Save(path); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	record, ok := restored.TrafficSwitch("pg-1")
	if !ok || record.DNS == nil || record.DNS.TSIGRef != "tsig-core" {
		t.Fatalf("restored switch = %+v %v", record, ok)
	}
	open, ok := restored.OpenTrafficSwitchAttempt("pg-1")
	if !ok || open.ID != "ts-open" {
		t.Fatalf("restored open attempt = %+v %v", open, ok)
	}
}

// The attempt history is capped so a loop cannot grow the snapshot without
// bound, and an open attempt is never the one dropped: it is the record that
// stops a lost answer from being settled by sending the update again.
func TestTheAttemptHistoryIsCappedAndNeverDropsAnOpenAttempt(t *testing.T) {
	memory := NewMemory()
	start := time.Now().UTC().Add(-time.Hour)
	memory.PutTrafficSwitchAttempt(domain.TrafficSwitchAttempt{ID: "ts-open", GroupID: "pg-1", StartedAt: start})
	for i := 0; i < trafficAttemptsKept+20; i++ {
		finished := start.Add(time.Duration(i) * time.Second)
		memory.PutTrafficSwitchAttempt(domain.TrafficSwitchAttempt{
			ID:      "ts-" + string(rune('a'+i%26)) + finished.Format("150405.000000000"),
			GroupID: "pg-1", StartedAt: finished, FinishedAt: &finished,
		})
	}
	attempts := memory.TrafficSwitchAttempts("pg-1")
	if len(attempts) != trafficAttemptsKept+1 {
		t.Fatalf("the group holds %d attempts, want %d finished ones and the open one", len(attempts), trafficAttemptsKept+1)
	}
	if _, ok := memory.OpenTrafficSwitchAttempt("pg-1"); !ok {
		t.Fatal("the open attempt was dropped to make room for finished ones")
	}
}

// A traffic switch goes with its group: an instruction about a group nobody can
// name is one nobody will review.
func TestDeletingAGroupTakesItsTrafficSwitchWithIt(t *testing.T) {
	memory := NewMemory()
	memory.PutProtectionGroup(domain.ProtectionGroup{ID: "pg-1", Name: "Core banking"})
	memory.PutTrafficSwitch(trafficRecord("pg-1"))
	attempt := domain.TrafficSwitchAttempt{ID: "ts-1", GroupID: "pg-1", StartedAt: time.Now().UTC()}
	memory.PutTrafficSwitchAttempt(attempt)
	// Open, it is the only record that traffic may be moving, so nothing goes.
	if err := memory.DeleteProtectionGroup("pg-1", nil); !errors.Is(err, ErrTrafficInFlight) {
		t.Fatalf("deleting over an open attempt = %v, want ErrTrafficInFlight", err)
	}
	if _, ok := memory.TrafficSwitch("pg-1"); !ok {
		t.Fatal("the refused delete took the traffic switch")
	}
	finished := time.Now().UTC()
	attempt.FinishedAt = &finished
	memory.PutTrafficSwitchAttempt(attempt)
	if err := memory.DeleteProtectionGroup("pg-1", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := memory.TrafficSwitch("pg-1"); ok {
		t.Fatal("the deleted group's traffic switch is still stored")
	}
	if attempts := memory.TrafficSwitchAttempts("pg-1"); len(attempts) != 0 {
		t.Fatalf("the deleted group still holds %d attempts", len(attempts))
	}
	// And the document a backup and the recovery site's copy carry no longer
	// names it either.
	state, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(state), "tsig-core") {
		t.Fatalf("the saved state still carries the deleted group's switch: %s", state)
	}
}
