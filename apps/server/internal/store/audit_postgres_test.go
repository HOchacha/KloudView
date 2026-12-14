package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	if _, err := database.pool.Exec(ctx, `TRUNCATE kloudview_documents, resources, agent_inventories`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, database.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, auditPrune); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM audit_events`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return database, database.Audit(retention), ctx
}

func refusedAsAppendOnly(t *testing.T, err error, statement string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "audit_events is append-only") {
		t.Fatalf("%s: got %v, want the append-only refusal", statement, err)
	}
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
		if actors[index%len(actors)] == domain.AuditActorAnonymous && index%8 == 7 {
			metadata[domain.AuditAttemptedUser] = "ops"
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
		if err := audit.write(ctx, auditLog{people: []domain.AuditEvent{event}}); err != nil {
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

// A guessing run at the sign-in page is filed under People, so it is capped
// apart: it keeps the newest MaxRefusedSignIns refusals and evicts nobody's
// own actions.
func TestAuditTableGuessingRunKeepsThePeoplesEvents(t *testing.T) {
	database, audit, ctx := openAuditTest(t, AuditRetention{MaxAge: AuditRetentionDays(365), MaxPeople: 1000, MaxMachine: 50})
	now := time.Now().UTC()
	audit.AddAudit(domain.AuditEvent{ID: "rule-change", Timestamp: now.Add(-time.Hour), Actor: "operator", Action: "PUT"})
	total := MaxRefusedSignIns + 500
	for index := range total {
		audit.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("refused-%d", index), Timestamp: now.Add(time.Duration(index) * time.Millisecond),
			Actor: domain.AuditActorAnonymous, Action: "POST", Target: "/api/v1/auth/login", Result: "failed",
			Metadata: map[string]string{domain.AuditAttemptedUser: "admin"}})
		if index%300 == 0 {
			if err := audit.Flush(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := audit.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countAudit(t, database, ctx, "NOT machine AND actor = 'anonymous'"); got != MaxRefusedSignIns {
		t.Fatalf("refused sign-ins = %d, want the cap of %d", got, MaxRefusedSignIns)
	}
	newest, evicted := fmt.Sprintf("id = 'refused-%d'", total-1), fmt.Sprintf("id = 'refused-%d'", total-MaxRefusedSignIns-1)
	if countAudit(t, database, ctx, newest) != 1 || countAudit(t, database, ctx, evicted) != 0 {
		t.Fatal("the cap should keep the newest refusals")
	}
	if countAudit(t, database, ctx, "id = 'rule-change'") != 1 {
		t.Fatal("the person's event was evicted by the guessing run")
	}
	page, err := audit.AuditPage(ctx, AuditQuery{Actor: "people", Limit: 1, Visible: everyone})
	if err != nil || page.Total != MaxRefusedSignIns+1 {
		t.Fatalf("people = %d (%v), want the refusals and the person's event", page.Total, err)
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
		// A refused sign-in that named an account is a person's, as in the table.
		{ID: "refused", Timestamp: now.Add(-30 * time.Second), Actor: domain.AuditActorAnonymous, Action: "POST", Target: "/api/v1/auth/login", Result: "failed", Metadata: map[string]string{domain.AuditAttemptedUser: "ops", "status": "401"}},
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
	want := []domain.AuditEvent{events[2], events[3], events[1], events[0]}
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

// Without the prune setting the table refuses every change to a row and
// every way of emptying it, and the row reads back as it was written. A
// second migration run changes nothing and leaves the refusals in place.
func TestAuditTableRefusesUpdateDeleteAndTruncate(t *testing.T) {
	database, audit, ctx := openAuditTest(t, DefaultAuditRetention)
	event := domain.AuditEvent{ID: "rule-change", Timestamp: time.Now().UTC().Truncate(time.Microsecond), Actor: "operator", Action: "PUT", Target: "/api/v1/alert-rules/cpu", Result: "succeeded"}
	if err := audit.write(ctx, auditLog{people: []domain.AuditEvent{event}}); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var ledger, triggers string
		if err := database.pool.QueryRow(ctx, `SELECT string_agg(version || '@' || applied_at, ',' ORDER BY version) FROM kloudview_schema_migrations`).Scan(&ledger); err != nil {
			t.Fatal(err)
		}
		if err := database.pool.QueryRow(ctx, `SELECT string_agg(tgname || '#' || oid, ',' ORDER BY tgname) FROM pg_trigger WHERE tgrelid = 'audit_events'::regclass AND NOT tgisinternal`).Scan(&triggers); err != nil {
			t.Fatal(err)
		}
		return ledger + " " + triggers
	}
	before := state()
	if err := migratePostgres(ctx, database.pool); err != nil {
		t.Fatal(err)
	}
	if after := state(); after != before {
		t.Fatalf("a second migration run changed the schema:\n%s\n%s", before, after)
	}
	for _, statement := range []string{
		`UPDATE audit_events SET result = 'failed'`,
		`DELETE FROM audit_events`,
		`TRUNCATE audit_events`,
	} {
		_, err := database.pool.Exec(ctx, statement)
		refusedAsAppendOnly(t, err, statement)
	}
	page, err := audit.AuditPage(ctx, AuditQuery{Limit: 10, Visible: everyone})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(page.Items, []domain.AuditEvent{event}) {
		t.Fatalf("the event changed: %+v", page.Items)
	}
}

// The prune setting lasts only for the prune's transaction. The pool hands
// its one connection to the next caller, and a plain delete there is refused
// after the machine cap and after the time sweep alike.
func TestAuditPruneSettingEndsWithItsTransaction(t *testing.T) {
	openAuditTest(t, DefaultAuditRetention)
	ctx := context.Background()
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	separator := "?"
	if strings.Contains(databaseURL, "?") {
		separator = "&"
	}
	database, err := OpenPostgres(ctx, databaseURL+separator+"pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	audit := database.Audit(AuditRetention{MaxAge: AuditRetentionDays(365), MaxPeople: 10, MaxMachine: 1})
	pid := func() int {
		var pid int
		if err := database.pool.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	connection := pid()
	plainDeleteRefused := func(after string, rows int) {
		t.Helper()
		_, err := database.pool.Exec(ctx, `DELETE FROM audit_events`)
		refusedAsAppendOnly(t, err, "DELETE after "+after)
		if got := countAudit(t, database, ctx, "true"); got != rows {
			t.Fatalf("after %s: %d rows, want %d", after, got, rows)
		}
	}
	now := time.Now().UTC()
	if err := audit.write(ctx, auditLog{
		people:  []domain.AuditEvent{{ID: "expired", Timestamp: now.Add(-366 * 24 * time.Hour), Actor: "operator"}},
		machine: []domain.AuditEvent{{ID: "capped", Timestamp: now.Add(-time.Minute), Actor: domain.AuditActorAgent}, {ID: "kept", Timestamp: now, Actor: domain.AuditActorAgent}},
	}); err != nil {
		t.Fatal(err)
	}
	plainDeleteRefused("the machine cap", 2)
	deleted, err := audit.Prune(ctx)
	if err != nil || deleted != 1 {
		t.Fatalf("the time sweep deleted %d: %v", deleted, err)
	}
	plainDeleteRefused("the time sweep", 1)
	if pid() != connection {
		t.Fatal("the pool did not reuse its connection")
	}
	if countAudit(t, database, ctx, "id = 'kept'") != 1 {
		t.Fatal("the wrong row survived")
	}
}

// An event in the document whose time is missing or unreadable must not stop
// the move, and with it the server's start. It is kept, stamped with the time
// of the move, and marked so a reader knows the time is not its own.
func TestAnAuditEventWithABadTimeStillMoves(t *testing.T) {
	database, _, ctx := openAuditTest(t, DefaultAuditRetention)
	document := `{"audit":[
		{"id":"good","timestamp":"2026-12-01T00:00:00Z","actor":"operator","action":"PUT","target":"/a","result":"succeeded"},
		{"id":"missing","actor":"operator","action":"PUT","target":"/b","result":"succeeded"},
		{"id":"broken","timestamp":"2026-13-45T99:00:00Z","actor":"operator","action":"PUT","target":"/c","result":"succeeded"},
		{"id":"null","timestamp":null,"actor":"agent","action":"POST","target":"/d","result":"failed"}
	]}`
	if _, err := database.pool.Exec(ctx, `INSERT INTO kloudview_documents (kind, payload) VALUES ('state', $1)`, document); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Minute)
	if err := migratePostgres(ctx, database.pool); err != nil {
		t.Fatalf("migration with bad times: %v", err)
	}
	rows, err := database.pool.Query(ctx, `SELECT id, at, coalesce(metadata->>'timestampInvalid', '') FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var id, invalid string
		var at time.Time
		if err := rows.Scan(&id, &at, &invalid); err != nil {
			t.Fatal(err)
		}
		if invalid != "" && at.Before(before) {
			t.Errorf("%s: stamped %v, before the move", id, at)
		}
		got[id] = invalid
	}
	want := map[string]string{"good": "", "missing": "(missing)", "broken": "2026-13-45T99:00:00Z", "null": "(missing)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("moved %v, want %v", got, want)
	}
}

// The refused cap's index arrives as its own migration, so a database that
// already ran the audit table's migration gets it too.
func TestTheRefusedSignInIndexReachesAMigratedDatabase(t *testing.T) {
	database, _, ctx := openAuditTest(t, DefaultAuditRetention)
	if got := count(t, database, ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'audit_events_refused_seq'`); got != 1 {
		t.Fatalf("audit_events_refused_seq indexes = %d, want 1", got)
	}
}
