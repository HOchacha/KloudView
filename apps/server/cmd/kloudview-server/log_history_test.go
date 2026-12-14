package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/api"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// A log history write that cannot finish holds up no state save, and its
// failure is reported as its own: healthz stays healthy and names it.
func TestStuckLogWriteNeitherDelaysNorFailsTheStateSave(t *testing.T) {
	databaseURL := pgtest.Fresh(t)
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	memory := store.NewMemory()
	memory.KeepLogHistory()
	now := time.Now().UTC()
	memory.AddLogBatch("node-a", "agent-a", domain.LogCounters{To: now, Counts: map[string]int{"err": 1}},
		[]domain.LogLine{{At: now, Priority: 3, Unit: "kernel", Message: "I/O error, dev sda"}})

	// Another session holds the lines table, so a log write waits on it, as
	// it would behind a backlogged COPY or a stuck connection.
	locker, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close(ctx)
	lock, err := locker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(ctx, `LOCK TABLE log_lines IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	saveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	started := time.Now()
	if err := saveState(saveCtx, memory, access.NewEngine(), database, "", ""); err != nil {
		t.Fatalf("state save failed while the log tables were held: %v", err)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("state save took %v while the log tables were held", took)
	}

	server := api.New(memory, "test-token", "")
	handler := server.WithStorageHealth(database.Ping).Handler()
	health := func() (int, map[string]string) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		body := map[string]string{}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return recorder.Code, body
	}
	for range 3 {
		if err := flushLogHistory(ctx, server, memory, database, 200*time.Millisecond); err == nil {
			t.Fatal("a log write past its timeout succeeded")
		}
	}
	if code, body := health(); code != http.StatusOK || body["status"] != "ok" || body["logHistory"] != "write failing" {
		t.Fatalf("healthz while log writes fail = %d %v, want 200 ok naming the log history", code, body)
	}

	// Released, the write that was owed goes through and the report clears.
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := flushLogHistory(ctx, server, memory, database, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if code, body := health(); code != http.StatusOK || body["logHistory"] != "" {
		t.Fatalf("healthz after the write recovered = %d %v", code, body)
	}
	lines, err := database.LogLines(ctx, nil, now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(lines) != 1 {
		t.Fatalf("lines after the write recovered = %+v, %v", lines, err)
	}
}
