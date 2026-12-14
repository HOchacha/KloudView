package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// logBatchLimits bound one report, so a misbehaving or hostile agent cannot
// use the endpoint to fill server memory.
const (
	logBatchMaxLines  = 2000
	logBatchMaxLength = 4000
	// logUnitMaxLength is past any systemd unit or syslog identifier.
	logUnitMaxLength = 256
	logWindowMaxAge  = 24 * time.Hour
	// logClockSkew is how far ahead of the server a node's clock may run and
	// still be believed.
	logClockSkew = 5 * time.Minute
	// Sized to the caps above so a full batch parses; the agent's own limits
	// are well inside it.
	logBatchMaxBody = 8 << 20
)

// logBatchRequest is what the agent posts each reporting window.
type logBatchRequest struct {
	NodeID     string         `json:"nodeId"`
	From       time.Time      `json:"from"`
	To         time.Time      `json:"to"`
	Counters   map[string]int `json:"counters"`
	Containers map[string]int `json:"containers"`
	Dropped    int            `json:"dropped"`
	Lines      []struct {
		At       time.Time `json:"at"`
		Priority int       `json:"priority"`
		Unit     string    `json:"unit"`
		Message  string    `json:"message"`
		Repeat   int       `json:"repeat"`
	} `json:"lines"`
}

func (s *Server) ingestLogs(w http.ResponseWriter, r *http.Request) {
	var request logBatchRequest
	if err := readJSONLimit(r, &request, logBatchMaxBody); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	agentID := r.PathValue("id")
	resource, ok := s.store.Resource(request.NodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "resource_not_found", "node is not registered")
		return
	}
	if resource.AgentID != agentID {
		writeError(w, http.StatusForbidden, "resource_ownership_mismatch", "node is managed by another agent")
		return
	}
	now := time.Now().UTC()
	if request.To.IsZero() {
		request.To = now
	}
	if request.To.Before(now.Add(-logWindowMaxAge)) || request.To.After(now.Add(logClockSkew)) {
		writeError(w, http.StatusBadRequest, "invalid_window", "window is outside the accepted range")
		return
	}
	if len(request.Lines) > logBatchMaxLines {
		request.Lines = request.Lines[:logBatchMaxLines]
	}
	// A line is kept for the history's retention counted from its own time,
	// so a time far off would keep it for years or drop it at once. It is
	// held to the window it came in, and to what the server's clock allows.
	earliest, latest := request.To.Add(-logWindowMaxAge), now.Add(logClockSkew)
	lines := make([]domain.LogLine, 0, len(request.Lines))
	for _, item := range request.Lines {
		if item.Priority < 0 || item.Priority > 7 {
			continue
		}
		message := strings.TrimSpace(item.Message)
		if message == "" {
			continue
		}
		if len(message) > logBatchMaxLength {
			message = message[:logBatchMaxLength]
		}
		at := item.At
		if at.IsZero() {
			at = request.To
		}
		if at.Before(earliest) {
			at = earliest
		} else if at.After(latest) {
			at = latest
		}
		unit := item.Unit
		if len(unit) > logUnitMaxLength {
			unit = unit[:logUnitMaxLength]
		}
		lines = append(lines, domain.LogLine{At: at, Priority: item.Priority, Unit: unit, Message: message, Repeat: logCount(item.Repeat)})
	}
	if request.From.Before(earliest) || request.From.After(request.To) {
		request.From = time.Time{}
	}
	counters := domain.LogCounters{From: request.From, To: request.To, Counts: logCounts(request.Counters), Containers: logCounts(request.Containers), Dropped: logCount(request.Dropped)}
	for _, line := range lines {
		times := 1 + max(line.Repeat, 0)
		if authFailure(line) {
			counters.AuthFailures += times
		}
		if kernelIOError(line) {
			counters.KernelIOErrors += times
		}
	}
	s.store.AddLogBatch(request.NodeID, agentID, counters, lines)
	s.evaluateLogRules(request.NodeID, now)
	w.WriteHeader(http.StatusAccepted)
}

// logCount holds a count an agent sent to what the history can store: never
// below zero, never past a 32-bit column.
func logCount(value int) int {
	return min(max(value, 0), math.MaxInt32)
}

func logCounts(values map[string]int) map[string]int {
	for name, value := range values {
		values[name] = logCount(value)
	}
	return values
}

// authFailure reports a line that records one failed login. Each attempt is
// logged more than once -- sshd writes "Failed password" and PAM writes
// "authentication failure" for the same try -- so each sender is read by one
// phrase only: sshd by its own line, everything else by PAM's.
func authFailure(line domain.LogLine) bool {
	switch line.Unit {
	case "sshd", "sshd-session":
		return strings.HasPrefix(line.Message, "Failed password for ") || strings.HasPrefix(line.Message, "Failed keyboard-interactive/pam for ")
	}
	return strings.Contains(line.Message, "authentication failure;")
}

// kernelIOError reports a kernel line about a failed block I/O, whichever
// layer wrote it: "blk_update_request: I/O error", "Buffer I/O error on dev".
func kernelIOError(line domain.LogLine) bool {
	return line.Unit == "kernel" && strings.Contains(line.Message, "I/O error")
}

// evaluateLogRules checks every rule on a log count against what the node
// logged over the rule's duration. It runs as each report arrives, which is at
// least once a minute, so a count that falls back under the threshold
// resolves on the next report.
func (s *Server) evaluateLogRules(nodeID string, now time.Time) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	for _, rule := range s.store.ListAlertRules() {
		if !rule.Enabled || rule.IsService() || !logCountRule(rule) {
			continue
		}
		if !s.store.ResourceMatchesScope(nodeID, rule.ScopePath, rule.Selector) || s.alertSilenced(nodeID, now) {
			continue
		}
		window, err := time.ParseDuration(rule.Duration)
		if err != nil {
			continue
		}
		value, ok := s.store.LogCount(nodeID, rule.Metric, now.Add(-window), now.Add(logClockSkew))
		if !ok {
			continue
		}
		summary := fmt.Sprintf("%s %s %.0f within %s, observed %.0f", rule.Metric, rule.Operator, rule.Threshold, rule.Duration, value)
		s.observeCondition(rule, nodeID, "", compareMetric(value, rule.Operator, rule.Threshold), summary, now)
	}
}

// logCountRule reports a rule on a reading counted from log reports.
func logCountRule(rule domain.AlertRule) bool {
	reading, ok := domain.LookupMetric(rule.Metric)
	return ok && reading.Source == domain.ReadingFromLogs
}

func (s *Server) listLogLines(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("nodeId")
	if nodeID != "" && !s.authorizeResourceTarget(r, "resources", "read", nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", "node scope is not assigned")
		return
	}
	window, err := s.logWindow(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_time", err.Error())
		return
	}
	raw := s.canReadRawLogs(r)
	// The scope check decides which nodes are read, rather than filtering the
	// result afterwards, so the store never assembles lines the caller cannot
	// see and the page limit is honest.
	allowed := s.authorizedLogNodes(r, nodeID)
	var items []domain.LogLine
	if s.logHistory != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		items, err = s.logHistory.LogLines(ctx, allowed, window.from, window.to, window.limit)
		window.read(err)
	}
	if window.source == "memory" {
		items = s.store.LogLines(allowed, window.from, window.to, window.limit)
	}
	if !raw {
		for index := range items {
			items[index].Message = redactSecrets(items[index].Message)
		}
	}
	writeJSON(w, http.StatusOK, window.answer(map[string]any{"items": items, "raw": raw}))
}

func (s *Server) listLogCounters(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("nodeId")
	if nodeID != "" && !s.authorizeResourceTarget(r, "resources", "read", nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", "node scope is not assigned")
		return
	}
	window, err := s.logWindow(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_time", err.Error())
		return
	}
	allowed := s.authorizedLogNodes(r, nodeID)
	var items []domain.LogCounters
	if s.logHistory != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		items, err = s.logHistory.LogCounters(ctx, allowed, window.from, window.to)
		window.read(err)
	}
	if window.source == "memory" {
		items = s.store.LogCounterWindows(allowed, window.from, window.to)
	}
	writeJSON(w, http.StatusOK, window.answer(map[string]any{"items": items}))
}

// authorizedLogNodes is the set of nodes this request may read. A named node
// is already checked by the caller; without one every reporting node is
// checked once, here, instead of once per line.
func (s *Server) authorizedLogNodes(r *http.Request, nodeID string) map[string]bool {
	if nodeID != "" {
		return map[string]bool{nodeID: true}
	}
	allowed := map[string]bool{}
	for _, agent := range s.store.ListAgents() {
		if agent.NodeID != "" && s.authorizeResourceTarget(r, "resources", "read", agent.NodeID) {
			allowed[agent.NodeID] = true
		}
	}
	return allowed
}

// logReadWindow is one read of the log endpoints: the range, the page size,
// and where the answer came from.
type logReadWindow struct {
	from, to time.Time
	limit    int
	// source is "history" when the database answered and "memory" otherwise.
	source        string
	historyDays   int
	historyFailed bool
}

// logWindow reads either from and to (RFC3339) or minutes back from now. Memory
// holds a day, so without history minutes stop there; with it they reach as
// far back as the history keeps.
func (s *Server) logWindow(r *http.Request) (logReadWindow, error) {
	window := logReadWindow{limit: 500, source: "memory"}
	reach := 24 * time.Hour
	if s.logHistory != nil {
		reach = s.logHistory.LogRetention()
		window.historyDays = int(reach / (24 * time.Hour))
	}
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		window.limit = min(value, 2000)
	}
	from, to, ranged, err := parseMetricWindow(r)
	if err != nil {
		return window, err
	}
	if !ranged {
		minutes := 60
		if value, err := strconv.Atoi(r.URL.Query().Get("minutes")); err == nil && value > 0 {
			minutes = min(value, int(reach/time.Minute))
		}
		now := time.Now().UTC()
		// Up to now, and past it by as much as a node's clock may run ahead,
		// or a line stamped a second early in the server's terms goes missing.
		from, to = now.Add(-time.Duration(minutes)*time.Minute), now.Add(logClockSkew)
	}
	window.from, window.to = from, to
	return window, nil
}

// read records how the history read went. A database that cannot answer
// leaves the day memory holds, which is better than an empty page.
func (w *logReadWindow) read(err error) {
	if err != nil {
		slog.Warn("log history read failed; answering from memory", "error", err)
		w.historyFailed = true
		return
	}
	w.source = "history"
}

func (w logReadWindow) answer(body map[string]any) map[string]any {
	body["from"], body["to"], body["source"] = w.from, w.to, w.source
	if w.historyDays > 0 {
		body["historyDays"] = w.historyDays
	}
	if w.historyFailed {
		body["historyUnavailable"] = true
	}
	return body
}
