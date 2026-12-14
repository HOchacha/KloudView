package store

import (
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Reads take the newest lines per node and merge, so the window has to stay
// ordered whatever order the agent sent it in.
func TestLogLinesReturnTheNewestAcrossNodes(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	for _, node := range []string{"node-a", "node-b"} {
		memory.AddLogBatch(node, "agent", domain.LogCounters{To: now}, []domain.LogLine{
			// Deliberately out of order.
			{At: now.Add(-30 * time.Second), Priority: 4, Message: node + "-mid"},
			{At: now.Add(-90 * time.Second), Priority: 4, Message: node + "-old"},
			{At: now.Add(-5 * time.Second), Priority: 4, Message: node + "-new"},
		})
	}

	got := memory.LogLines(nil, now.Add(-time.Minute), now, 4)
	if len(got) != 4 {
		t.Fatalf("returned %d lines, want the 4 newest inside the window", len(got))
	}
	for index := 1; index < len(got); index++ {
		if got[index].At.After(got[index-1].At) {
			t.Fatalf("not newest first: %v then %v", got[index-1].At, got[index].At)
		}
	}
	for _, line := range got {
		if line.Message == "node-a-old" || line.Message == "node-b-old" {
			t.Fatal("a line outside the window was returned")
		}
	}

	// A scope that names one node never reads the other.
	only := memory.LogLines(map[string]bool{"node-a": true}, now.Add(-time.Hour), now, 10)
	for _, line := range only {
		if line.NodeID != "node-a" {
			t.Fatalf("read outside the allowed set: %+v", line)
		}
	}
	if len(only) != 3 {
		t.Fatalf("allowed node returned %d lines, want 3", len(only))
	}
}

// A node that reports every few seconds keeps the whole day of counts, as a
// node that reports once a minute does: what memory holds is set by time,
// not by how often the node speaks.
func TestABusyNodeKeepsTheDayOfCounts(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	start := now.Add(-23 * time.Hour)
	reports := 0
	for at := start; at.Before(now); at = at.Add(5 * time.Second) {
		memory.AddLogBatch("node-busy", "agent-busy", domain.LogCounters{From: at.Add(-5 * time.Second), To: at, Counts: map[string]int{"err": 1}}, nil)
		reports++
	}
	total := 0
	for _, window := range memory.LogCounterWindows(nil, start.Add(-time.Minute), now) {
		total += window.Counts["err"]
	}
	if total != reports {
		t.Fatalf("23 hours of counts sum to %d, want %d", total, reports)
	}
}

// A rule over most of a day counts all of it for a node that reports every
// few seconds, as for one that reports once a minute.
func TestABusyNodesCountCoversTheRulesWholeDuration(t *testing.T) {
	memory := NewMemory()
	// Half a minute past the minute, so the rule's start is too. Where in its
	// minute the start falls decides how much the count reaches back.
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	for at := now.Add(-23*time.Hour - 30*time.Minute); !at.After(now); at = at.Add(5 * time.Second) {
		memory.AddLogBatch("node-busy", "agent-busy", domain.LogCounters{From: at.Add(-5 * time.Second), To: at, Counts: map[string]int{"err": 1}}, nil)
	}
	count, known := memory.LogCount("node-busy", "log_err", now.Add(-23*time.Hour), now)
	// Twelve reports a minute for 23 hours, and the six of the half minute
	// before the start: the count reaches back to the start of its minute.
	if want := float64(23*60*12 + 6); !known || count != want {
		t.Fatalf("23 hours of errors counted %v (known %v), want %v", count, known, want)
	}
}
