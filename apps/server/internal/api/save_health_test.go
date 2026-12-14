package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Saves that keep failing were once visible only to someone reading the log.
// The failure here is real: the pool the saves go through is closed.
func TestSaveFailuresReachHealthAndAlerts(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	memory := store.NewMemory()
	server := New(memory, "test-token", "").WithVersion("v9.9.9")
	handler := server.WithStorageHealth(func(context.Context) error { return nil }).Handler()
	health := func() (int, map[string]string) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		body := map[string]string{}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("healthz body %q: %v", recorder.Body, err)
		}
		return recorder.Code, body
	}
	saveAlerts := func() []domain.Alert {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/alerts?q=State+is+not+being+saved", nil)
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		var page struct {
			Items []domain.Alert `json:"items"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items
	}
	now := time.Now().UTC()
	server.RecordSave(database.Save(ctx, memory, nil), now)

	database.Close()
	for attempt := 1; attempt <= saveFailuresReported; attempt++ {
		err := database.Save(ctx, memory, nil)
		if err == nil {
			t.Fatal("a save through a closed pool succeeded")
		}
		server.RecordSave(err, now.Add(time.Duration(attempt)*5*time.Second))
		code, _ := health()
		if attempt < saveFailuresReported && (code != http.StatusOK || len(saveAlerts()) != 0) {
			t.Fatalf("after %d failures: healthz %d, alerts %v; one or two are not yet news", attempt, code, saveAlerts())
		}
	}
	code, body := health()
	if code != http.StatusServiceUnavailable || body["status"] != "unavailable" || body["version"] != "v9.9.9" || body["reason"] != "state save failing" {
		t.Fatalf("healthz while failing = %d %v", code, body)
	}
	alerts := saveAlerts()
	if len(alerts) != 1 || alerts[0].Status != "firing" || alerts[0].Severity != "critical" {
		t.Fatalf("alerts while failing = %+v", alerts)
	}

	database, err = store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	server.RecordSave(database.Save(ctx, memory, nil), now.Add(time.Minute))
	if code, body := health(); code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("healthz after recovery = %d %v", code, body)
	}
	alerts = saveAlerts()
	if len(alerts) != 1 || alerts[0].Status != "resolved" || alerts[0].ResolvedAt == nil {
		t.Fatalf("alerts after recovery = %+v", alerts)
	}
	// The resolution is itself state, so it goes out with the next save.
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
}

// An alert left firing by an earlier process, saved by the save that ended
// its run of failures, is resolved by this process's first good save.
func TestFirstGoodSaveResolvesAnAlertFromBeforeARestart(t *testing.T) {
	memory := store.NewMemory()
	memory.PutAlert(domain.Alert{ID: saveAlertPrefix + "1", Name: "State is not being saved", Severity: "critical", Status: "firing", StartedAt: time.Now().UTC().Add(-time.Hour)})
	server := New(memory, "test-token", "")
	server.RecordSave(nil, time.Now().UTC())
	if alert, _ := memory.Alert(saveAlertPrefix + "1"); alert.Status != "resolved" {
		t.Fatalf("alert = %+v", alert)
	}
}
