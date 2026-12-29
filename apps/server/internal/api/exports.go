package api

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	// The server image carries no zone files, and an export is read in the
	// reader's zone.
	_ "time/tzdata"
)

// defaultExportPeriod is the period an export covers when the caller names
// none.
const defaultExportPeriod = 30 * 24 * time.Hour

// exportQuery is what every export is asked for: a period, a format, and the
// zone its times are written in.
type exportQuery struct {
	from, to time.Time
	csv      bool
	// bom writes a UTF-8 byte order mark before the CSV. Excel reads a file
	// without one as the system code page, which turns Korean into mojibake;
	// the judgement sheet is read in Excel and asks for it.
	bom      bool
	location *time.Location
}

func parseExportQuery(r *http.Request, now time.Time) (exportQuery, error) {
	values := r.URL.Query()
	query := exportQuery{to: now, location: time.UTC}
	switch values.Get("format") {
	case "", "json":
	case "csv":
		query.csv = true
	default:
		return query, errors.New("format must be csv or json")
	}
	if name := values.Get("tz"); name != "" {
		location, err := time.LoadLocation(name)
		if err != nil {
			return query, fmt.Errorf("tz %q is not a time zone", name)
		}
		query.location = location
	}
	if value := values.Get("to"); value != "" {
		to, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return query, errors.New("to must be an RFC 3339 time")
		}
		query.to = to.UTC()
	}
	query.from = query.to.Add(-defaultExportPeriod)
	if value := values.Get("from"); value != "" {
		from, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return query, errors.New("from must be an RFC 3339 time")
		}
		query.from = from.UTC()
	}
	if !query.from.Before(query.to) {
		return query, errors.New("from must be before to")
	}
	return query, nil
}

// at writes a time to the minute in the export's zone, with its offset, so a
// reader never has to guess which zone a cell is in. A missing time is empty.
func (q exportQuery) at(value *time.Time) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.In(q.location).Format("2006-01-02T15:04Z07:00")
}

// minutes is a duration in minutes to one decimal.
func minutes(d time.Duration) string {
	return strconv.FormatFloat(d.Minutes(), 'f', 1, 64)
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// csvCell keeps a cell a spreadsheet would run as a formula as text. Names
// and hostnames come from operators and agents.
func csvCell(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}

// writeExport answers an export as a CSV table or as JSON with the same rows.
// A period is written only for exports that have one.
func writeExport[T any](w http.ResponseWriter, name string, q exportQuery, period bool, columns []string, items []T, cells func(T) []string) {
	stamp := q.to.In(q.location).Format("20060102")
	if period {
		stamp = q.from.In(q.location).Format("20060102") + "-" + stamp
	}
	filename := "kloudview-" + name + "-" + stamp
	if !q.csv {
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.json"`)
		body := map[string]any{"generatedAt": time.Now().In(q.location).Format(time.RFC3339), "timezone": q.location.String(), "items": items}
		if period {
			body["from"], body["to"] = q.at(&q.from), q.at(&q.to)
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.csv"`)
	writeCSV(w, q.bom, columns, items, cells)
}

// writeCSV writes the header and one line per item, each cell kept as text.
// The caller has set the headers.
func writeCSV[T any](w http.ResponseWriter, bom bool, columns []string, items []T, cells func(T) []string) {
	if bom {
		_, _ = w.Write([]byte("\xef\xbb\xbf"))
	}
	out := csv.NewWriter(w)
	_ = out.Write(columns)
	for _, item := range items {
		row := cells(item)
		for index := range row {
			row[index] = csvCell(row[index])
		}
		_ = out.Write(row)
	}
	out.Flush()
}

// alertRecord is one alert in the history export.
type alertRecord struct {
	ID              string `json:"id"`
	Alert           string `json:"alert"`
	RuleID          string `json:"ruleId"`
	Severity        string `json:"severity"`
	Target          string `json:"target"`
	TargetID        string `json:"targetId"`
	Unit            string `json:"unit"`
	FiredAt         string `json:"firedAt"`
	ResolvedAt      string `json:"resolvedAt"`
	DurationMinutes string `json:"durationMinutes"`
	Status          string `json:"status"`
	Silenced        bool   `json:"silenced"`
	SilencedAt      string `json:"silencedAt"`
	DeletedAt       string `json:"deletedAt"`
}

var alertRecordColumns = []string{"id", "alert", "ruleId", "severity", "target", "targetId", "unit", "firedAt", "resolvedAt", "durationMinutes", "status", "silenced", "silencedAt", "deletedAt"}

func (a alertRecord) cells() []string {
	return []string{a.ID, a.Alert, a.RuleID, a.Severity, a.Target, a.TargetID, a.Unit, a.FiredAt, a.ResolvedAt, a.DurationMinutes, a.Status, yesNo(a.Silenced), a.SilencedAt, a.DeletedAt}
}

// exportAlerts is every alert open at some moment in the period, deleted ones
// included: the history, not the live list.
func (s *Server) exportAlerts(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	query, err := parseExportQuery(r, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	allowed := s.alertAuthorizer(r)
	items := []alertRecord{}
	for _, alert := range s.store.AlertHistory(query.from, query.to) {
		if !allowed(alert) {
			continue
		}
		end := now
		if ended := alert.EndedAt(); ended != nil {
			end = *ended
		}
		items = append(items, alertRecord{
			ID: alert.ID, Alert: alert.Name, RuleID: alert.RuleID, Severity: alert.Severity,
			Target: s.resourceName(alert.ResourceID), TargetID: alert.ResourceID, Unit: alert.Unit,
			FiredAt: query.at(&alert.StartedAt), ResolvedAt: query.at(alert.ResolvedAt),
			DurationMinutes: minutes(end.Sub(alert.StartedAt)), Status: alert.Status,
			// An alert silenced before silencedAt was recorded has only its status.
			Silenced:   alert.SilencedAt != nil || alert.Status == "silenced",
			SilencedAt: query.at(alert.SilencedAt), DeletedAt: query.at(alert.DeletedAt),
		})
	}
	writeExport(w, "alerts", query, true, alertRecordColumns, items, alertRecord.cells)
}

func (s *Server) resourceName(id string) string {
	if resource, ok := s.store.Resource(id); ok && resource.Name != "" {
		return resource.Name
	}
	return id
}

// resourceNames writes a few of them the way a sentence does, for a step that
// acts on more than one node.
func (s *Server) resourceNames(ids []string) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, s.resourceName(id))
	}
	return strings.Join(names, ", ")
}

// outageRecord is one stretch of an agent not reporting.
type outageRecord struct {
	Hostname        string `json:"hostname"`
	AgentID         string `json:"agentId"`
	DisconnectedAt  string `json:"disconnectedAt"`
	RecoveredAt     string `json:"recoveredAt"`
	DurationMinutes string `json:"durationMinutes"`
	Ongoing         bool   `json:"ongoing"`
	DeletedAt       string `json:"deletedAt"`
}

var outageRecordColumns = []string{"hostname", "agentId", "disconnectedAt", "recoveredAt", "durationMinutes", "ongoing", "deletedAt"}

func (o outageRecord) cells() []string {
	return []string{o.Hostname, o.AgentID, o.DisconnectedAt, o.RecoveredAt, o.DurationMinutes, yesNo(o.Ongoing), o.DeletedAt}
}

// exportOutages reads disconnections from the "Agent stopped reporting"
// alerts in the history, deleted ones included. The disconnection starts at
// the agent's last report; it recovers when the server next saw it report.
func (s *Server) exportOutages(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	query, err := parseExportQuery(r, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	allowed := s.alertAuthorizer(r)
	items := []outageRecord{}
	for _, alert := range s.store.AlertHistory(query.from, query.to) {
		agentID, ok := connectivityAlertAgent(alert)
		if !ok || !allowed(alert) {
			continue
		}
		hostname := strings.TrimPrefix(alert.Name, connectivityAlertName)
		if agent, known := s.store.Agent(agentID); known {
			hostname = agent.Hostname
		}
		record := outageRecord{Hostname: hostname, AgentID: agentID, DisconnectedAt: query.at(&alert.StartedAt), RecoveredAt: query.at(alert.ResolvedAt), DeletedAt: query.at(alert.DeletedAt)}
		switch {
		case alert.ResolvedAt != nil:
			record.DurationMinutes = minutes(alert.ResolvedAt.Sub(alert.StartedAt))
		case alert.DeletedAt == nil:
			record.Ongoing = true
			record.DurationMinutes = minutes(now.Sub(alert.StartedAt))
		}
		// Deleted before the agent returned: the recovery was never recorded,
		// and the row says so by leaving it and the duration empty.
		items = append(items, record)
	}
	writeExport(w, "agent-outages", query, true, outageRecordColumns, items, outageRecord.cells)
}

// coverageRecord is one agent, or one expected host no agent reports for.
type coverageRecord struct {
	Hostname     string   `json:"hostname"`
	AgentID      string   `json:"agentId"`
	Status       string   `json:"status"`
	Version      string   `json:"version"`
	LastSeenAt   string   `json:"lastSeenAt"`
	Capabilities []string `json:"capabilities"`
	Expected     string   `json:"expected"`
}

var coverageRecordColumns = []string{"hostname", "agentId", "status", "version", "lastSeenAt", "capabilities", "expected"}

func (c coverageRecord) cells() []string {
	return []string{c.Hostname, c.AgentID, c.Status, c.Version, c.LastSeenAt, strings.Join(c.Capabilities, " "), c.Expected}
}

// hostKey is how an expected host is matched to an agent: case aside, and by
// the short name, so "hv-01" in a list finds the agent that says
// "hv-01.example.local".
func hostKey(hostname string) string {
	short, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(hostname)), ".")
	return short
}

// exportCoverage lists every agent the caller can see. With an expected list
// (comma, space or newline separated) each agent says whether it was
// expected, and each expected host with no agent is a "missing" row.
func (s *Server) exportCoverage(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	query, err := parseExportQuery(r, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	expected := strings.FieldsFunc(r.URL.Query().Get("expected"), func(c rune) bool { return c == ',' || c == ' ' || c == '\n' || c == '\r' || c == '\t' })
	wanted := map[string]bool{}
	for _, host := range expected {
		wanted[hostKey(host)] = true
	}
	found := map[string]bool{}
	items := []coverageRecord{}
	allowed := s.resourceAuthorizer(r, "resources", "read")
	for _, agent := range s.store.ListAgents() {
		if !allowed(agent.NodeID) {
			continue
		}
		status := "online"
		if !agentOnline(agent, now) {
			status = "offline"
		}
		record := coverageRecord{Hostname: agent.Hostname, AgentID: agent.ID, Status: status, Version: agent.Version, LastSeenAt: query.at(&agent.LastSeenAt), Capabilities: slices.Clone(agent.Capabilities)}
		if record.Capabilities == nil {
			record.Capabilities = []string{}
		}
		if len(wanted) > 0 {
			record.Expected = yesNo(wanted[hostKey(agent.Hostname)])
			found[hostKey(agent.Hostname)] = true
		}
		items = append(items, record)
	}
	for _, host := range expected {
		if key := hostKey(host); !found[key] {
			found[key] = true
			items = append(items, coverageRecord{Hostname: strings.TrimSpace(host), Status: "missing", Capabilities: []string{}, Expected: "yes"})
		}
	}
	writeExport(w, "agent-coverage", query, false, coverageRecordColumns, items, coverageRecord.cells)
}
