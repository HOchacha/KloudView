package store

import (
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func TestADeletedAlertSurvivesARestartAndExpiresAfterRetention(t *testing.T) {
	memory := NewMemory()
	start := time.Now().UTC().Add(-time.Hour)
	memory.PutAlert(domain.Alert{ID: "alert-a", Name: "a", Status: "firing", ResourceID: "node-01", StartedAt: start})
	if err := memory.DeleteAlert("alert-a"); err != nil {
		t.Fatal(err)
	}
	if err := memory.DeleteAlert("alert-a"); err != ErrNotFound {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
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

	// Past retention, the next delete sweeps it out.
	expired := time.Now().UTC().Add(-domain.AlertHistoryRetention - time.Hour)
	restored.mu.Lock()
	old := restored.alerts["alert-a"]
	old.DeletedAt = &expired
	restored.alerts["alert-a"] = old
	restored.mu.Unlock()
	restored.PutAlert(domain.Alert{ID: "alert-b", Name: "b", Status: "firing", ResourceID: "node-01"})
	if err := restored.DeleteAlert("alert-b"); err != nil {
		t.Fatal(err)
	}
	if got := restored.AlertHistory(time.Time{}, time.Now().UTC().Add(time.Minute)); len(got) != 1 || got[0].ID != "alert-b" {
		t.Fatalf("history = %+v, want only alert-b", got)
	}
}
