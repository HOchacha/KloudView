package store

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/textclean"
)

// seedFleet builds the state a fleet of production's size holds: 43 agents,
// about 35k resources, each process also a relation and a line in its agent's
// inventory.
func seedFleet(b *testing.B) *Memory {
	b.Helper()
	const agents, processes = 43, 814
	memory := NewMemory()
	now := time.Now().UTC()
	for a := range agents {
		agentID, nodeID := fmt.Sprintf("agent-%02d", a), fmt.Sprintf("node-%02d", a)
		memory.UpsertResource(domain.Resource{ID: nodeID, Name: nodeID, Type: domain.ResourceNode, AgentID: agentID, Attributes: map[string]string{"agentVersion": "v1.4.2"}})
		items := make([]any, 0, processes)
		for p := range processes {
			id := fmt.Sprintf("process-%s-%d", nodeID, 1000+p)
			cmdline := fmt.Sprintf("/usr/lib/jvm/java-17/bin/java -Xmx2g -Dservice.instance=%d -jar /opt/app/service.jar --spring.profiles.active=prod", p)
			attributes := map[string]string{"pid": fmt.Sprint(1000 + p), "user": "svc", "cmdline": cmdline, "state": "S", "discoveredBy": agentID, "cpuPercent": "0.3", "rssBytes": "734003200"}
			memory.UpsertResource(domain.Resource{ID: id, Name: "java", Type: domain.ResourceProcess, AgentID: agentID, Attributes: attributes, LastSeenAt: now})
			memory.PutRelation(domain.Relation{ID: "relation-" + nodeID + "-runs-" + id, SourceID: nodeID, TargetID: id, Type: "runs"})
			items = append(items, map[string]any{"pid": 1000 + p, "name": "java", "user": "svc", "cmdline": cmdline,
				"args": []any{"-Xmx2g", "-jar", "/opt/app/service.jar"}, "environment": map[string]any{"LANG": "C.UTF-8", "PATH": "/usr/local/bin:/usr/bin:/bin"}})
		}
		memory.PutInventory(domain.AgentInventory{AgentID: agentID, NodeID: nodeID, ObservedAt: now, Data: map[string]any{"processes": items, "services": []any{}}})
	}
	return memory
}

// The cleaning against what it rides on: the marshal it follows. The state
// document is what Postgres saves every five seconds; the full document,
// resources and inventories included, is what the file path writes.
func BenchmarkCleanStateDocument(b *testing.B) {
	memory := seedFleet(b)
	for _, doc := range []struct {
		name                   string
		resources, inventories bool
	}{{"postgres-state", false, false}, {"file-full", true, true}} {
		state := func() snapshot {
			s := snapshot{Agents: persistAgents(memory.agents), Relations: memory.relations, Alerts: memory.alerts, Operations: memory.operations, Audit: memory.audit.all(), Users: memory.users}
			if doc.resources {
				s.Resources = memory.resources
			}
			if doc.inventories {
				s.Inventories = memory.inventories
			}
			return s
		}()
		data, err := json.Marshal(state)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(doc.name+"/marshal", func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for range b.N {
				if _, err := json.Marshal(state); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(doc.name+"/clean", func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for range b.N {
				textclean.JSON(data)
			}
		})
		// A document that does carry NULs. The copy puts them back after each
		// pass rewrites them in place.
		b.Run(doc.name+"/clean-with-nuls", func(b *testing.B) {
			withNULs := markNULs(data)
			work := make([]byte, len(withNULs))
			b.SetBytes(int64(len(withNULs)))
			b.ResetTimer()
			for range b.N {
				copy(work, withNULs)
				textclean.JSON(work)
			}
		})
	}
}

// markNULs overwrites one string's text with a NUL escape every 64 KiB.
func markNULs(data []byte) []byte {
	out := append([]byte(nil), data...)
	for at := 64 << 10; at < len(out); at += 64 << 10 {
		// Inside the next process's cmdline, which is all plain characters.
		for i := at; i+14 < len(out); i++ {
			if string(out[i:i+11]) == `"cmdline":"` {
				copy(out[i+11:], `\u0000`)
				break
			}
		}
	}
	return out
}
