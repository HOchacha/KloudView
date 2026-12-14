package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// openAuditTable gives the test its own schema, so the store package's tests
// can truncate theirs at the same time.
func openAuditTable(t *testing.T) *store.PostgresAudit {
	t.Helper()
	return openAuditSchema(t, "kloudview_api_audit")
}

func openAuditSchema(t *testing.T, schema string) *store.PostgresAudit {
	t.Helper()
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE; CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	separator := "?"
	if strings.Contains(databaseURL, "?") {
		separator = "&"
	}
	database, err := store.OpenPostgres(ctx, databaseURL+separator+"search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return database.Audit(store.DefaultAuditRetention)
}

type auditListing struct {
	Items      []domain.AuditEvent `json:"items"`
	Total      int                 `json:"total"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	NextOffset *int                `json:"nextOffset"`
}

func listAudit(t *testing.T, handler http.Handler, query string, credentials func(*http.Request)) auditListing {
	t.Helper()
	recorder := serve(handler, http.MethodGet, "/api/v1/audit-events"+query, "", credentials)
	if recorder.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var listing auditListing
	if err := json.Unmarshal(recorder.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	return listing
}

// No request changes or removes a recorded event. Every attempt is refused,
// and the events read back exactly as they were written.
func TestAuditTableHasNoUpdateOrDeleteRoute(t *testing.T) {
	audit := openAuditTable(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	written := []domain.AuditEvent{
		{ID: "audit-person", Timestamp: now.Add(-time.Hour), Actor: "operator", Action: "PUT", Target: "/api/v1/alert-rules/cpu", Result: "succeeded", Metadata: map[string]string{"scope": "production", "status": "200"}},
		{ID: "audit-agent", Timestamp: now.Add(-time.Minute), Actor: domain.AuditActorAgent, Action: "POST", Target: "/api/v1/agents/a/heartbeat", Result: "failed", Metadata: map[string]string{"status": "409"}},
	}
	for _, event := range written {
		audit.AddAudit(event)
	}
	handler := New(store.NewMemory(), "test-token", "").WithAuditLog(audit).Handler()
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range []string{"/api/v1/audit-events", "/api/v1/audit-events/audit-person", "/api/v1/audit-events/audit-agent"} {
			if recorder := serve(handler, method, path, `{"actor":"someone-else","result":"succeeded"}`, authorize); recorder.Code < 400 {
				t.Errorf("%s %s = %d, want it refused", method, path, recorder.Code)
			}
		}
	}
	// The refused attempts are themselves recorded; the originals are intact.
	listing := listAudit(t, handler, "?limit=1000", authorize)
	kept := map[string]domain.AuditEvent{}
	for _, event := range listing.Items {
		kept[event.ID] = event
	}
	for _, event := range written {
		if !reflect.DeepEqual(kept[event.ID], event) {
			t.Fatalf("%s reads back as %+v, want %+v", event.ID, kept[event.ID], event)
		}
	}
	if listing.Total != len(written)+12 {
		t.Fatalf("total = %d, want the two written and the twelve refused attempts", listing.Total)
	}
}

// The listing keeps its shape and its filters when it reads the table, and a
// person's own action is visible on the next read without waiting for the
// background flush.
func TestAuditTableListingKeepsItsShapeAndScopes(t *testing.T) {
	audit := openAuditTable(t)
	memory := store.NewMemory()
	now := time.Now().UTC()
	memory.UpsertResource(domain.Resource{ID: "node-production", Name: "node-production", Type: domain.ResourceNode})
	memory.PutGroup(domain.Group{ID: "production", Name: "Production", Type: "environment", Path: "production"})
	memory.PutMembership(domain.GroupMembership{ID: "member-production", GroupID: "production", ResourceID: "node-production"})
	audit.AddAudit(domain.AuditEvent{ID: "production", Timestamp: now, Actor: "operator", Metadata: map[string]string{"scope": "production/rack-01"}})
	audit.AddAudit(domain.AuditEvent{ID: "agent-production", Timestamp: now.Add(-time.Second), Actor: "agent", Metadata: map[string]string{"resourceId": "node-production"}})
	audit.AddAudit(domain.AuditEvent{ID: "staging", Timestamp: now.Add(-2 * time.Second), Actor: "operator", Metadata: map[string]string{"scope": "staging"}})
	audit.AddAudit(domain.AuditEvent{ID: "unscoped", Timestamp: now.Add(-3 * time.Second), Actor: "agent"})
	server := New(memory, "test-token", "").WithAuditLog(audit)
	bindOperator(server)
	handler := server.Handler()
	operator := func(request *http.Request) {
		request.Header.Set("X-KloudView-Subject", "test-operator")
		request.Header.Set("X-KloudView-Scope", "production")
	}
	listing := listAudit(t, handler, "", operator)
	if ids := auditListingIDs(listing); !reflect.DeepEqual(ids, []string{"production", "agent-production"}) || listing.Total != 2 {
		t.Fatalf("operator sees %v of %d", ids, listing.Total)
	}

	if recorder := serve(handler, http.MethodPost, "/api/v1/groups", `{"name":"Rack 02","type":"rack"}`, authorize); recorder.Code >= 300 {
		t.Fatalf("create group = %d %s", recorder.Code, recorder.Body.String())
	}
	listing = listAudit(t, handler, "?actor=people&action=post&limit=1", authorize)
	if len(listing.Items) != 1 || listing.Items[0].Actor != "admin" || listing.Items[0].Target != "/api/v1/groups" || listing.Total != 1 || listing.NextOffset != nil {
		t.Fatalf("admin's own action: %+v", listing)
	}
	listing = listAudit(t, handler, "?limit=2&offset=1", authorize)
	if listing.Total != 5 || listing.Limit != 2 || listing.Offset != 1 || listing.NextOffset == nil || *listing.NextOffset != 3 {
		t.Fatalf("paging: %+v", listing)
	}
}

func auditListingIDs(listing auditListing) []string {
	ids := []string{}
	for _, event := range listing.Items {
		ids = append(ids, event.ID)
	}
	return ids
}
