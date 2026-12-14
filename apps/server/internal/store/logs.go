package store

import (
	"crypto/rand"
	"encoding/hex"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Streamed logs are held in memory for a day so the evidence for a node-side
// failure is on the server before the node goes quiet. With a database the
// history writer also copies them there, and keeps them for as long as the
// operator chose; memory is then the write buffer and the fallback.
const (
	logRetention    = 24 * time.Hour
	logLinesPerNode = 20000
)

// logMinute is one node's counts for one minute: the host's journal, then its
// containers', each in domain.LogPriorityNames order.
type logMinute struct {
	counts  [2 * len(domain.LogPriorityNames)]int
	dropped int
	// authFailures and kernelIOErrors are counted by the server from the
	// lines, for rules. The history keeps the lines rather than these.
	authFailures, kernelIOErrors int
}

func (m *logMinute) add(other *logMinute) {
	for index, count := range other.counts {
		m.counts[index] += count
	}
	m.dropped += other.dropped
	m.authFailures += other.authFailures
	m.kernelIOErrors += other.kernelIOErrors
}

// value is the minute's share of a log count reading, as the catalog names
// it: a host journal priority, or one of the counts read from lines.
func (m *logMinute) value(metric string) (int, bool) {
	switch metric {
	case "log_auth_failures":
		return m.authFailures, true
	case "log_kernel_io_errors":
		return m.kernelIOErrors, true
	}
	priority, ok := strings.CutPrefix(metric, "log_")
	if !ok {
		return 0, false
	}
	position := slices.Index(domain.LogPriorityNames[:], priority)
	if position < 0 {
		return 0, false
	}
	return m.counts[position], true
}

// nodeMinute is one minute of a node's counts as memory holds them.
type nodeMinute struct {
	at time.Time
	logMinute
}

// logMinuteKey names one node's minute in what is owed to the database.
type logMinuteKey struct {
	node   string
	minute int64
}

// logBatch is one write to the database: the lines numbered past the last
// write up to upTo, and the counts added since. id is fixed when the batch is
// taken, so a write retried after a lost commit reply is recognised as done.
type logBatch struct {
	id      string
	lines   []domain.LogLine
	minutes map[logMinuteKey]*logMinute
	upTo    uint64
}

// KeepLogHistory marks lines and counts as owed to the database until a
// batch carrying them is written.
func (s *Memory) KeepLogHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logHistory = true
}

// windowMinute is the minute a reporting window is filed under: the one
// holding its midpoint. The agent reports at least once a minute, so a window
// rarely spans more than about one.
func windowMinute(window domain.LogCounters) time.Time {
	at := window.To
	if !window.From.IsZero() && window.From.Before(window.To) {
		at = window.From.Add(window.To.Sub(window.From) / 2)
	}
	return at.UTC().Truncate(time.Minute)
}

// windowCounts is a window's counts in logMinute's layout.
func windowCounts(window domain.LogCounters) *logMinute {
	minute := &logMinute{dropped: window.Dropped, authFailures: window.AuthFailures, kernelIOErrors: window.KernelIOErrors}
	for position, name := range domain.LogPriorityNames {
		minute.counts[position] = window.Counts[name]
		minute.counts[len(domain.LogPriorityNames)+position] = window.Containers[name]
	}
	return minute
}

// AddLogBatch records one reporting window from a node.
func (s *Memory) AddLogBatch(nodeID, agentID string, counters domain.LogCounters, lines []domain.LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logLines == nil {
		s.logLines = map[string][]domain.LogLine{}
	}
	if s.logMinutes == nil {
		s.logMinutes = map[string][]nodeMinute{}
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

	if s.logHeldSince == nil {
		s.logHeldSince = map[string]time.Time{}
	}
	start := counters.To
	if !counters.From.IsZero() && counters.From.Before(start) {
		start = counters.From
	}
	if since, ok := s.logHeldSince[nodeID]; !ok || start.Before(since) {
		s.logHeldSince[nodeID] = start
	}
	at, counts := windowMinute(counters), windowCounts(counters)
	s.logMinutes[nodeID] = addLogMinute(s.logMinutes[nodeID], at, counts, cutoff)
	if s.logHistory {
		if s.logOwed == nil {
			s.logOwed = map[logMinuteKey]*logMinute{}
		}
		key := logMinuteKey{node: nodeID, minute: at.Unix()}
		if owed := s.logOwed[key]; owed != nil {
			owed.add(counts)
		} else {
			s.logOwed[key] = counts
		}
	}
}

// addLogMinute adds counts to a node's minute at, keeping the minutes in
// order and dropping those that have aged out. One entry per minute, rather
// than per report, is what lets a node that reports every few seconds keep
// the whole day: the size is set by time, not by how often it speaks.
func addLogMinute(minutes []nodeMinute, at time.Time, counts *logMinute, cutoff time.Time) []nodeMinute {
	if !at.Add(time.Minute).After(cutoff) {
		return minutes
	}
	position := sort.Search(len(minutes), func(i int) bool { return !minutes[i].at.Before(at) })
	if position < len(minutes) && minutes[position].at.Equal(at) {
		minutes[position].add(counts)
	} else {
		minutes = slices.Insert(minutes, position, nodeMinute{at: at, logMinute: *counts})
	}
	expired := sort.Search(len(minutes), func(i int) bool { return minutes[i].at.Add(time.Minute).After(cutoff) })
	if expired > 0 {
		minutes = append(minutes[:0], minutes[expired:]...)
	}
	return minutes
}

// owedAfter is the sequence past which a trimmed line has not been taken into
// a write. Without history nothing is owed.
func (s *Memory) owedAfter() uint64 {
	if !s.logHistory {
		return math.MaxUint64
	}
	if s.logInflight != nil {
		return s.logInflight.upTo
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

// takeLogBatch returns the batch to write next. A batch whose write failed is
// returned again, unchanged, until one succeeds: its id is what lets the
// database tell a retry from new data. Otherwise it is every line numbered
// past the last write and every count added since. Nil when nothing is owed.
func (s *Memory) takeLogBatch() *logBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logInflight != nil {
		return s.logInflight
	}
	if !s.logHistory || s.logSeq == s.logFlushedSeq && len(s.logOwed) == 0 {
		return nil
	}
	batch := &logBatch{id: newLogBatchID(), upTo: s.logSeq, minutes: s.logOwed}
	// Each node's lines are in arrival order, so the walk stops at the first
	// one already written.
	for _, lines := range s.logLines {
		for index := len(lines) - 1; index >= 0 && lines[index].Seq > s.logFlushedSeq; index-- {
			batch.lines = append(batch.lines, lines[index])
		}
	}
	s.logOwed = nil
	s.logInflight = batch
	return batch
}

// logBatchWritten records that the database has batch.
func (s *Memory) logBatchWritten(batch *logBatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logInflight == batch {
		s.logInflight = nil
	}
	s.logFlushedSeq = max(s.logFlushedSeq, batch.upTo)
}

func newLogBatchID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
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

// LogCounterWindows returns each node's counts by minute for the minutes
// overlapping from to to, oldest first, so a chart reads left to right.
func (s *Memory) LogCounterWindows(allowed map[string]bool, from, to time.Time) []domain.LogCounters {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := []domain.LogCounters{}
	for id, minutes := range s.logMinutes {
		if allowed != nil && !allowed[id] {
			continue
		}
		for _, minute := range minutes {
			if !minute.at.Add(time.Minute).After(from) || minute.at.After(to) {
				continue
			}
			window := domain.LogCounters{NodeID: id, From: minute.at, To: minute.at.Add(time.Minute), Counts: map[string]int{}, Containers: map[string]int{}, Dropped: minute.dropped}
			for position, name := range domain.LogPriorityNames {
				if count := minute.counts[position]; count > 0 {
					window.Counts[name] = count
				}
				if count := minute.counts[len(domain.LogPriorityNames)+position]; count > 0 {
					window.Containers[name] = count
				}
			}
			items = append(items, window)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].From.Equal(items[j].From) {
			return items[i].From.Before(items[j].From)
		}
		return items[i].NodeID < items[j].NodeID
	})
	return items
}

// LogCount sums a log count reading over a node's minutes that overlap from
// to to, so the count reaches back to the start of from's minute. Memory
// holds a day of minutes, which bounds how long a rule's duration may be,
// and at most one entry per minute is read however often the node reports.
//
// The count is unknown until this server has held the node's reports since
// from. Right after a start it holds only the minutes since, and their sum
// would read as a fall: a rule on "more than" would resolve and fire again,
// and one on "fewer than" would fire on nothing.
func (s *Memory) LogCount(nodeID, metric string, from, to time.Time) (float64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if since, ok := s.logHeldSince[nodeID]; !ok || since.After(from) {
		return 0, false
	}
	minutes := s.logMinutes[nodeID]
	total, known := 0, false
	for _, minute := range minutes[sort.Search(len(minutes), func(i int) bool { return minutes[i].at.Add(time.Minute).After(from) }):] {
		if minute.at.After(to) {
			break
		}
		value, ok := minute.value(metric)
		if !ok {
			return 0, false
		}
		total, known = total+value, true
	}
	return float64(total), known
}
