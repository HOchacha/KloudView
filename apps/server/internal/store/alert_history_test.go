package store

import (
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func TestADeletedAlertSurvivesARestart(t *testing.T) {
	memory := NewMemory()
	start := time.Now().UTC().Add(-time.Hour)
	memory.PutAlert(domain.Alert{ID: "alert-a", Name: "a", Status: "firing", ResourceID: "node-01", StartedAt: start})
	if err := memory.DeleteAlert("alert-a"); err != nil {
		t.Fatal(err)
	}
	if err := memory.DeleteAlert("alert-a"); err != ErrNotFound {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
	// Deleted while open, it ended at the delete: a later period does not
	// see it as still open.
	if later := memory.AlertHistory(time.Now().UTC().Add(time.Minute), time.Now().UTC().Add(time.Hour)); len(later) != 0 {
		t.Fatalf("history after the delete = %+v, want none", later)
	}
	data, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.ListAlerts()) != 0 {
		t.Fatal("a deleted alert came back on the live list after a restart")
	}
	if _, ok := restored.Alert("alert-a"); ok {
		t.Fatal("a deleted alert can still be fetched")
	}
	history := restored.AlertHistory(start.Add(-time.Minute), time.Now().UTC())
	if len(history) != 1 || history[0].DeletedAt == nil {
		t.Fatalf("history = %+v, want the deleted alert", history)
	}
}

// Nothing but the sweep removes a deleted alert: no later delete is needed,
// one run removes at most its limit, and a younger deleted alert stays.
func TestThePurgeSweepDropsDeletedAlertsPastRetentionInBoundedRuns(t *testing.T) {
	memory := NewMemory()
	for _, id := range []string{"old-1", "old-2", "old-3", "recent"} {
		memory.PutAlert(domain.Alert{ID: id, Name: id, Status: "firing", ResourceID: "node-01"})
		if err := memory.DeleteAlert(id); err != nil {
			t.Fatal(err)
		}
	}
	expired := time.Now().UTC().Add(-domain.AlertHistoryRetention - time.Hour)
	memory.mu.Lock()
	for _, id := range []string{"old-1", "old-2", "old-3"} {
		old := memory.alerts[id]
		old.DeletedAt = &expired
		memory.alerts[id] = old
	}
	memory.mu.Unlock()
	everything := func() []domain.Alert { return memory.AlertHistory(time.Time{}, time.Now().UTC().Add(time.Minute)) }

	cutoff := time.Now().UTC().Add(-domain.AlertHistoryRetention)
	if purged := memory.PurgeDeletedAlerts(cutoff, 2); purged != 2 || len(everything()) != 2 {
		t.Fatalf("first run purged %d, history = %+v; want 2 purged and 2 left", purged, everything())
	}
	if purged := memory.PurgeDeletedAlerts(cutoff, 2); purged != 1 {
		t.Fatalf("second run purged %d, want the last expired one", purged)
	}
	if got := everything(); len(got) != 1 || got[0].ID != "recent" {
		t.Fatalf("history = %+v, want only the alert deleted within retention", got)
	}
}

// A writer that read the alert before it was deleted, such as a rule
// resolving it, writes after the delete. The alert stays deleted.
func TestAWriteRacingADeleteDoesNotBringTheAlertBack(t *testing.T) {
	memory := NewMemory()
	memory.PutAlert(domain.Alert{ID: "alert-a", Name: "a", Status: "firing", ResourceID: "node-01"})
	read, _ := memory.Alert("alert-a")
	if err := memory.DeleteAlert("alert-a"); err != nil {
		t.Fatal(err)
	}
	read.Status = "resolved"
	if stored := memory.PutAlert(read); stored.DeletedAt == nil {
		t.Fatalf("write returned %+v, want the deleted alert", stored)
	}
	if _, ok := memory.Alert("alert-a"); ok {
		t.Fatal("the deleted alert came back after a racing write")
	}
	if len(memory.ListAlerts()) != 0 {
		t.Fatal("the deleted alert is on the live list after a racing write")
	}
	history := memory.AlertHistory(time.Time{}, time.Now().UTC().Add(time.Minute))
	if len(history) != 1 || history[0].Status != "firing" || history[0].ResolvedAt != nil {
		t.Fatalf("history = %+v, want the alert as it was deleted", history)
	}
}
