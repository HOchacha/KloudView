package store

import (
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Streamed logs are held in memory for a day so the evidence for a node-side
// failure is on the server before the node goes quiet. With a database the
// history writer also copies them there, and keeps them for as long as the
// operator chose; memory is then the write buffer and the fallback.
const (
	logRetention      = 24 * time.Hour
	logLinesPerNode   = 20000
	logWindowsPerNode = 24 * 60
)

// KeepLogHistory marks lines and windows as owed to the database until
// markLogsFlushed says they are written.
func (s *Memory) KeepLogHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logHistory = true
}

// AddLogBatch records one reporting window from a node.
func (s *Memory) AddLogBatch(nodeID, agentID string, counters domain.LogCounters, lines []domain.LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logLines == nil {
		s.logLines = map[string][]domain.LogLine{}
		s.logCounters = map[string][]domain.LogCounters{}
	}
	cutoff := time.Now().UTC().Add(-logRetention)
	// Reads walk a node's window backwards and stop at the retention edge, so
	// the window has to be ordered. The batch arrives over HTTP, so the order
	// is established here rather than assumed of the sender.
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.Before(lines[j].At) })
	for index, line := range lines {
		line.NodeID = nodeID
		line.AgentID = agentID
		if line.At.IsZero() {
			line.At = counters.To
		}
		line.ID = nodeID + "-" + strconv.FormatInt(line.At.UnixNano(), 36) + "-" + strconv.Itoa(index)
		s.logSeq++
		line.Seq = s.logSeq
		s.logLines[nodeID] = append(s.logLines[nodeID], line)
	}
	var lost int
	s.logLines[nodeID], lost = trimLogLines(s.logLines[nodeID], cutoff, s.owedAfter())
	s.logHistoryLost += lost

	counters.NodeID = nodeID
	s.logSeq++
	counters.Seq = s.logSeq
	s.logCounters[nodeID] = append(s.logCounters[nodeID], counters)
	windows := s.logCounters[nodeID]
	kept := windows[:0]
	for _, window := range windows {
		if window.To.After(cutoff) {
			kept = append(kept, window)
		}
	}
	if len(kept) > logWindowsPerNode {
		kept = kept[len(kept)-logWindowsPerNode:]
	}
	s.logCounters[nodeID] = append([]domain.LogCounters(nil), kept...)
}

// owedAfter is the sequence past which a trimmed line was never written to
// the database. Without history nothing is owed.
func (s *Memory) owedAfter() uint64 {
	if !s.logHistory {
		return math.MaxUint64
	}
	return s.logFlushedSeq
}

// trimLogLines drops what has aged out. Lines arrive in time order, so the
// expired ones are a prefix and the rest is re-sliced rather than copied. It
// reports how many of the dropped lines were numbered past owed: lines the
// database never received.
func trimLogLines(items []domain.LogLine, cutoff time.Time, owed uint64) ([]domain.LogLine, int) {
	drop := 0
	for drop < len(items) && !items[drop].At.After(cutoff) {
		drop++
	}
	drop = max(drop, len(items)-logLinesPerNode)
	lost := 0
	for _, line := range items[:drop] {
		if line.Seq > owed {
			lost++
		}
	}
	items = items[drop:]
	// Re-slicing keeps the original array alive; compact once it is mostly
	// dead weight.
	if cap(items) > 2*logLinesPerNode && cap(items) > 2*len(items) {
		items = append(make([]domain.LogLine, 0, len(items)+logLinesPerNode/4), items...)
	}
	return items, lost
}

// LogHistoryLost counts lines that aged out of memory before the database
// took them, so a long outage says what it cost.
func (s *Memory) LogHistoryLost() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.logHistoryLost
}

// logBatch is what the database does not have yet, up to sequence upTo.
type logBatch struct {
	lines   []domain.LogLine
	windows []domain.LogCounters
	upTo    uint64
}

// unflushedLogs collects every line and window numbered past what the
// database has. Each node's slices are in arrival order, so the walk stops at
// the first one already written.
func (s *Memory) unflushedLogs() logBatch {
	s.mu.RLock()
	defer s.mu.RUnlock()
	batch := logBatch{upTo: s.logSeq}
	if !s.logHistory {
		return batch
	}
	for _, lines := range s.logLines {
		for index := len(lines) - 1; index >= 0 && lines[index].Seq > s.logFlushedSeq; index-- {
			batch.lines = append(batch.lines, lines[index])
		}
	}
	for _, windows := range s.logCounters {
		for index := len(windows) - 1; index >= 0 && windows[index].Seq > s.logFlushedSeq; index-- {
			batch.windows = append(batch.windows, windows[index])
		}
	}
	return batch
}

func (s *Memory) markLogsFlushed(upTo uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logFlushedSeq = max(s.logFlushedSeq, upTo)
}

// LogLines returns streamed lines after from and up to to, newest first, for
// the nodes in allowed, or every node when allowed is nil.
//
// Only the newest `limit` of each node can reach the answer, so that many are
// taken from each tail and merged rather than sorting the whole window under
// the read lock.
func (s *Memory) LogLines(allowed map[string]bool, from, to time.Time, limit int) []domain.LogLine {
	if limit <= 0 {
		limit = logLinesPerNode
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	// One cursor per node, walking its window backwards. Each step takes the
	// newest line still available, so the cost is the page size times the node
	// count rather than the size of everything retained.
	windows := make([][]domain.LogLine, 0, len(s.logLines))
	for id, lines := range s.logLines {
		if allowed != nil && !allowed[id] {
			continue
		}
		if len(lines) > 0 {
			windows = append(windows, lines)
		}
	}
	cursors := make([]int, len(windows))
	for index, lines := range windows {
		cursor := len(lines) - 1
		for cursor >= 0 && lines[cursor].At.After(to) {
			cursor--
		}
		cursors[index] = cursor
	}
	items := make([]domain.LogLine, 0, min(limit, 256))
	for len(items) < limit {
		newest := -1
		for index, cursor := range cursors {
			if cursor < 0 || !windows[index][cursor].At.After(from) {
				continue
			}
			if newest < 0 || windows[index][cursor].At.After(windows[newest][cursors[newest]].At) {
				newest = index
			}
		}
		if newest < 0 {
			break
		}
		items = append(items, windows[newest][cursors[newest]])
		cursors[newest]--
	}
	return items
}

// LogCounterWindows returns the severity counts of windows ending after from
// and by to, newest last, so a chart reads left to right.
func (s *Memory) LogCounterWindows(allowed map[string]bool, from, to time.Time) []domain.LogCounters {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.LogCounters{}
	for id, windows := range s.logCounters {
		if allowed != nil && !allowed[id] {
			continue
		}
		for _, window := range windows {
			if window.To.After(from) && !window.To.After(to) {
				items = append(items, window)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].To.Before(items[j].To) })
	return items
}

// LogCount sums a log count reading over a node's windows that ended after
// from and by to. Memory holds a day of windows, which bounds how long a
// rule's duration may be.
func (s *Memory) LogCount(nodeID, metric string, from, to time.Time) (float64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total, known := 0.0, false
	for _, window := range s.logCounters[nodeID] {
		if !window.To.After(from) || window.To.After(to) {
			continue
		}
		value, ok := window.Value(metric)
		if !ok {
			return 0, false
		}
		total, known = total+value, true
	}
	return total, known
}
