package store

import (
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// bad holds both things Postgres refuses: a NUL and a byte that is not UTF-8.
const bad = "a\x00b\xffc"

// Each path that carries reported text into a saved table: the agent's
// inventory, a resource, a log line in an operation's output and an alert.
// One such string once failed every later save until a restart.
func TestPostgresSavesStringsPostgresRefuses(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	cases := []struct {
		name  string
		put   func(*Memory)
		check func(*Memory) string
	}{
		{"inventory process arg", func(m *Memory) {
			m.PutInventory(domain.AgentInventory{AgentID: "agent-" + bad, NodeID: "node-01", ObservedAt: now, Data: map[string]any{
				"processes": []any{map[string]any{"pid": 7, "args": []any{"--name=" + bad}}},
			}})
		}, func(m *Memory) string {
			for _, inventory := range m.Inventories() {
				return inventory.AgentID + " " + inventory.Data["processes"].([]any)[0].(map[string]any)["args"].([]any)[0].(string)
			}
			return ""
		}},
		{"resource attribute", func(m *Memory) {
			m.UpsertResource(domain.Resource{ID: "process-" + bad, Name: "sh", Type: domain.ResourceProcess, Attributes: map[string]string{"cmdline": bad}})
		}, func(m *Memory) string {
			for _, resource := range m.ListResources() {
				return resource.ID + " " + resource.Attributes["cmdline"]
			}
			return ""
		}},
		{"log line", func(m *Memory) {
			m.PutOperation(domain.Operation{ID: "op-1", Type: "service.status", Status: "succeeded", TargetIDs: []string{"node-01"}, Result: "Dec 14 sshd[7]: " + bad})
		}, func(m *Memory) string {
			operation, _ := m.Operation("op-1")
			return operation.Result
		}},
		{"metric sample resource id", func(m *Memory) {
			// Its resource too: a restart reloads samples only for resources
			// the store holds.
			m.UpsertResource(domain.Resource{ID: "process-" + bad, Name: "sh", Type: domain.ResourceProcess})
			m.AddMetric(domain.MetricSample{ResourceID: "process-" + bad, Timestamp: now, CPU: 1})
		}, func(m *Memory) string {
			for id := range m.LatestMetrics() {
				return id
			}
			return ""
		}},
		{"alert summary", func(m *Memory) {
			m.PutAlert(domain.Alert{ID: "alert-1", Name: "disk", Severity: "warning", Status: "firing", ResourceID: "node-01", Summary: bad})
		}, func(m *Memory) string {
			alert, _ := m.Alert("alert-1")
			return alert.Summary
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			database, ctx := openTestPostgres(t)
			memory := NewMemory()
			c.put(memory)
			if err := database.Save(ctx, memory, []byte(`{"roles":{},"scopes":{},"bindings":{}}`)); err != nil {
				t.Fatalf("save: %v", err)
			}
			restored, _, err := database.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got := c.check(restored)
			if !strings.Contains(got, "a�b�c") {
				t.Fatalf("restored %q, want the refused bytes replaced by U+FFFD", got)
			}
			// The next save still goes through: the failure this guards
			// against repeated on every save, not once.
			memory.PutGroup(domain.Group{ID: "rack-01", Name: "Rack 01", Type: "rack"})
			if err := database.Save(ctx, memory, nil); err != nil {
				t.Fatalf("second save: %v", err)
			}
		})
	}
}

// A removed resource is deleted by the id its row was written under.
func TestPostgresDeletesAResourceWhoseIDWasCleaned(t *testing.T) {
	database, ctx := openTestPostgres(t)
	memory := NewMemory()
	memory.UpsertResource(domain.Resource{ID: "process-" + bad, Name: "sh", Type: domain.ResourceProcess})
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	if err := memory.DeleteResource("process-" + bad); err != nil {
		t.Fatal(err)
	}
	if err := database.Save(ctx, memory, nil); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, ctx, `SELECT count(*) FROM resources`); n != 0 {
		t.Fatalf("resources = %d after the delete was saved", n)
	}
}
