package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func openAuditTest(t *testing.T, retention AuditRetention) (*Postgres, *PostgresAudit, context.Context) {
	t.Helper()
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, resources, agent_inventories, audit_events`); err != nil {
		t.Fatal(err)
	}
	return database, database.Audit(retention), ctx
}

func everyone(AuditKey) bool { return true }

func pageIDs(page AuditPage) []string {
	ids := []string{}
	for _, event := range page.Items {
		ids = append(ids, event.ID)
	}
	return ids
}

func countAudit(t *testing.T, database *Postgres, ctx context.Context, where string) int {
	t.Helper()
	return count(t, database, ctx, `SELECT count(*) FROM audit_events WHERE `+where)
}

// The table answers every filter, page and authorization the way the
// in-memory log did, which is what the audit page was built against.
func TestAuditTablePagesLikeMemory(t *testing.T) {
	_, audit, ctx := openAuditTest(t, DefaultAuditRetention)
	memory := NewMemory()
	now := time.Now().UTC().Truncate(time.Microsecond)
	actors := []string{"admin", "operator", domain.AuditActorAgent, domain.AuditActorAnonymous}
	actions := []string{"POST", "PUT", "DELETE", "post"}
	for index := range 60 {
		metadata := map[string]string{"status": "200"}
		switch index % 3 {
		case 0:
			metadata["scope"] = []string{"production", "staging", ""}[index%9/3]
		case 1:
			metadata["resourceId"] = fmt.Sprintf("node-%d", index%4)
		}
		event := domain.AuditEvent{
			ID: fmt.Sprintf("audit-%02d", index), Timestamp: now.Add(-time.Duration(index) * time.Minute),
			Actor: actors[index%len(actors)], Action: actions[index%len(actions)], Target: fmt.Sprintf("/api/v1/thing/%d", index),
			Result: "succeeded", SourceIP: "10.0.0.1:5000", Metadata: metadata,
		}
		memory.AddAudit(event)
		audit.AddAudit(event)
	}
	visibility := map[string]func(AuditKey) bool{
		"everyone": everyone,
		"nobody":   func(AuditKey) bool { return false },
		"production and node-1": func(key AuditKey) bool {
			return key.ResourceID == "node-1" || (key.ResourceID == "" && key.Scope == "production")
		},
	}
	for name, visible := range visibility {
		for _, actor := range []string{"", "people", "operator", domain.AuditActorAgent, "nobody"} {
			for _, action := range []string{"", "post", "PUT"} {
				for _, window := range [][2]int{{200, 0}, {7, 0}, {7, 7}, {5, 13}, {10, 1000}} {
					query := AuditQuery{Actor: actor, Action: action, Limit: window[0], Offset: window[1], Visible: visible}
					want, _ := memory.AuditPage(ctx, query)
					got, err := audit.AuditPage(ctx, query)
					if err != nil {
						t.Fatal(err)
					}
					if got.Total != want.Total || got.Offset != want.Offset || !reflect.DeepEqual(pageIDs(got), pageIDs(want)) {
						t.Fatalf("%s actor=%q action=%q window=%v: got %d/%d %v, want %d/%d %v", name, actor, action, window,
							got.Total, got.Offset, pageIDs(got), want.Total, want.Offset, pageIDs(want))
					}
					if !reflect.DeepEqual(got.Items, want.Items) {
						t.Fatalf("events differ:\n got %+v\nwant %+v", got.Items, want.Items)
					}
				}
			}
		}
	}
}

func TestAuditTablePrunesByTime(t *testing.T) {
	database, audit, ctx := openAuditTest(t, AuditRetention{MaxAge: AuditRetentionDays(365), MaxPeople: 10, MaxMachine: 10})
	now := time.Now().UTC()
	for _, event := range []domain.AuditEvent{
		{ID: "expired-person", Timestamp: now.Add(-366 * 24 * time.Hour), Actor: "operator"},
		{ID: "expired-agent", Timestamp: now.Add(-366 * 24 * time.Hour), Actor: domain.AuditActorAgent},
		{ID: "kept-person", Timestamp: now.Add(-364 * 24 * time.Hour), Actor: "operator"},
		{ID: "kept-agent", Timestamp: now.Add(-time.Hour), Actor: domain.AuditActorAgent},
	} {
		// Written directly: the buffer would already drop what is past the window.
		if err := audit.write(ctx, []domain.AuditEvent{event}, nil); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := audit.Prune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := audit.AuditPage(ctx, AuditQuery{Limit: 10, Visible: everyone})
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 || !reflect.DeepEqual(pageIDs(page), []string{"kept-agent", "kept-person"}) {
		t.Fatalf("deleted %d, kept %v", deleted, pageIDs(page))
	}
	if countAudit(t, database, ctx, "true") != 2 {
		t.Fatal("pruning left rows behind")
	}
}

// A revoked agent retrying in a loop fills the machine cap and nothing else.
func TestAuditTableMachineFloodKeepsThePersonsEvent(t *testing.T) {
	database, audit, ctx := openAuditTest(t, AuditRetention{MaxAge: AuditRetentionDays(365), MaxPeople: 1000, MaxMachine: 50})
	now := time.Now().UTC()
	audit.AddAudit(domain.AuditEvent{ID: "rule-change", Timestamp: now.Add(-time.Hour), Actor: "operator", Action: "PUT"})
	for index := range 2000 {
		actor := domain.AuditActorAgent
		if index%2 == 1 {
			actor = domain.AuditActorAnonymous
		}
		audit.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("machine-%d", index), Timestamp: now.Add(time.Duration(index) * time.Millisecond), Actor: actor, Result: "failed"})
		if index%40 == 0 {
			if err := audit.Flush(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := audit.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countAudit(t, database, ctx, "machine"); got != 50 {
		t.Fatalf("machine rows = %d, want the cap of 50", got)
	}
	if countAudit(t, database, ctx, "id = 'rule-change'") != 1 {
		t.Fatal("the person's event was evicted by the flood")
	}
	if countAudit(t, database, ctx, "id = 'machine-1999'") != 1 || countAudit(t, database, ctx, "id = 'machine-1949'") != 0 {
		t.Fatal("the cap should keep the newest machine rows")
	}
}

// A request path can carry a NUL byte or invalid UTF-8, which Postgres text
// refuses. That event is written, and so is every event behind it.
func TestAuditTableWritesUnwritableTextAndWhatFollows(t *testing.T) {
	database, audit, ctx := openAuditTest(t, DefaultAuditRetention)
	now := time.Now().UTC()
	audit.AddAudit(domain.AuditEvent{ID: "nul", Timestamp: now, Actor: domain.AuditActorAnonymous, Action: "POST", Target: "/api/v1/\x00\xff", Metadata: map[string]string{"scope": "a\x00b"}})
	audit.AddAudit(domain.AuditEvent{ID: "after", Timestamp: now.Add(time.Second), Actor: "operator", Action: "POST"})
	if err := audit.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if countAudit(t, database, ctx, "true") != 2 {
		t.Fatal("events were not written")
	}
}

// The events a state document carries move into the table once. A second run
// of the migration finds the document without them and moves nothing, and
// the document still loads with everything else in it.
func TestAuditMovesOutOfTheStateDocumentOnce(t *testing.T) {
	database, _, ctx := openAuditTest(t, DefaultAuditRetention)
	now := time.Now().UTC().Truncate(time.Microsecond)
	legacy := NewMemory()
	legacy.PutGroup(domain.Group{ID: "rack-01", Name: "Rack 01", Type: "rack"})
	events := []domain.AuditEvent{
		{ID: "person", Timestamp: now.Add(-time.Hour), Actor: "operator", Action: "PUT", Target: "/api/v1/alert-rules/cpu", Result: "succeeded", SourceIP: "10.0.0.1:1", Metadata: map[string]string{"scope": "production", "status": "200"}},
		{ID: "agent", Timestamp: now.Add(-time.Minute), Actor: domain.AuditActorAgent, Action: "POST", Target: "/api/v1/agents/a/heartbeat", Result: "failed", Metadata: map[string]string{"resourceId": "node-01", "status": "409"}},
		{ID: "anonymous", Timestamp: now, Actor: domain.AuditActorAnonymous, Action: "POST", Target: "/api/v1/auth/login", Result: "failed"},
	}
	for _, event := range events {
		legacy.AddAudit(event)
	}
	document, err := legacy.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.pool.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload) VALUES ('state', $1)`, document); err != nil {
		t.Fatal(err)
	}
	for run := range 2 {
		if err := migratePostgres(ctx, database.pool); err != nil {
			t.Fatalf("run %d: %v", run+1, err)
		}
		if got := countAudit(t, database, ctx, "true"); got != len(events) {
			t.Fatalf("run %d: %d rows, want %d", run+1, got, len(events))
		}
	}
	if countAudit(t, database, ctx, "machine") != 2 || countAudit(t, database, ctx, "resource_id = 'node-01'") != 1 || countAudit(t, database, ctx, "scope = 'production'") != 1 {
		t.Fatal("machine, resource or scope columns not derived from the document")
	}
	var payload []byte
	if err := database.pool.QueryRow(ctx, `SELECT payload FROM kloudview_documents WHERE kind = 'state'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["audit"]; ok {
		t.Fatal("the state document still carries audit")
	}

	loaded, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.ListGroups()) != 1 || len(loaded.Audit()) != 0 {
		t.Fatalf("loaded %d groups and %d audit events in memory", len(loaded.ListGroups()), len(loaded.Audit()))
	}
	page, err := database.Audit(DefaultAuditRetention).AuditPage(ctx, AuditQuery{Limit: 10, Visible: everyone})
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.AuditEvent{events[2], events[1], events[0]}
	if !reflect.DeepEqual(page.Items, want) {
		t.Fatalf("moved events differ:\n got %+v\nwant %+v", page.Items, want)
	}

	// A save writes the document without audit.
	if err := database.Save(ctx, loaded, nil); err != nil {
		t.Fatal(err)
	}
	if count(t, database, ctx, `SELECT count(*) FROM kloudview_documents WHERE kind = 'state' AND payload ? 'audit'`) != 0 {
		t.Fatal("a save wrote audit back into the state document")
	}
}
