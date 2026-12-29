package api

import (
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// collectionGap is the longest a node may go between samples before the
// stretch counts as not collected: six missed samples at the agent's default
// ten-second interval.
const collectionGap = time.Minute

// maxSummaryPeriod bounds one summary. Every sample of every node in the
// period is read, and a day is the period the inspection sheet is made for.
const maxSummaryPeriod = 7 * 24 * time.Hour

// summaryRetryAfter is what a summary refused for another in progress is told
// to wait: about how long a week's summary of a production fleet reads, so a
// retry finds the slot free rather than refused again. A day takes seconds.
const summaryRetryAfter = 30 * time.Second

// inspectionDayStarts is the hour of the inspection day's boundary: a sheet
// covers 09:00 the day before to 09:00 on the day.
const inspectionDayStarts = 9

// summaryInterval is a stretch of the period, to the minute in the export's
// zone, with its length.
type summaryInterval struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Minutes float64 `json:"minutes"`
}

// overInterval is a stretch in which every sample met a rule's condition,
// and the value furthest past its threshold.
type overInterval struct {
	summaryInterval
	Worst float64 `json:"worst"`
}

// ruleSummary is one rule that applies to the node, and where its condition
// held for at least its duration.
type ruleSummary struct {
	RuleID    string         `json:"ruleId"`
	Rule      string         `json:"rule"`
	Severity  string         `json:"severity"`
	Operator  string         `json:"operator"`
	Threshold float64        `json:"threshold"`
	Duration  string         `json:"duration"`
	Over      []overInterval `json:"over"`
}

// metricSummary is one reading of a node. Max is null when the node sent no
// value for it in the period; a reading no rule names has no rules.
type metricSummary struct {
	Metric string            `json:"metric"`
	Unit   domain.MetricUnit `json:"unit"`
	Max    *float64          `json:"max"`
	MaxAt  string            `json:"maxAt"`
	Rules  []ruleSummary     `json:"rules"`
}

// nodeSummary is one node's period: how much was collected, where it was
// not, and every reading.
type nodeSummary struct {
	Node          string            `json:"node"`
	NodeID        string            `json:"nodeId"`
	Type          string            `json:"type"`
	Samples       int               `json:"samples"`
	CollectionGap bool              `json:"collectionGap"`
	GapMinutes    float64           `json:"gapMinutes"`
	Gaps          []summaryInterval `json:"gaps"`
	Days          []daySummary      `json:"days"`
	Metrics       []metricSummary   `json:"metrics"`
}

// daySummary is the collection of one day of the period, from its start in
// the export's zone: what a sheet chains to find days in a row with gaps. A
// gap that spans midnight counts on both days.
type daySummary struct {
	From          string  `json:"from"`
	To            string  `json:"to"`
	Samples       int     `json:"samples"`
	CollectionGap bool    `json:"collectionGap"`
	GapMinutes    float64 `json:"gapMinutes"`
}

// summaryRow is one CSV line: a reading of a node under one rule, or under
// none. The node's collection columns repeat on each of its lines.
type summaryRow struct {
	node   nodeSummary
	metric metricSummary
	rule   *ruleSummary
}

var summaryRowColumns = []string{"node", "nodeId", "type", "metric", "unit", "max", "maxAt", "ruleId", "rule", "severity", "operator", "threshold", "duration", "overCount", "overMinutes", "over", "samples", "collectionGap", "gapMinutes", "gaps"}

func (row summaryRow) cells() []string {
	number := func(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
	cells := []string{row.node.Node, row.node.NodeID, row.node.Type, row.metric.Metric, string(row.metric.Unit), "", row.metric.MaxAt, "", "", "", "", "", "", "", "", "", strconv.Itoa(row.node.Samples), yesNo(row.node.CollectionGap), number(row.node.GapMinutes), joinIntervals(row.node.Gaps)}
	if row.metric.Max != nil {
		cells[5] = number(*row.metric.Max)
	}
	if rule := row.rule; rule != nil {
		total, spans := 0.0, make([]summaryInterval, 0, len(rule.Over))
		for _, over := range rule.Over {
			total += over.Minutes
			spans = append(spans, over.summaryInterval)
		}
		copy(cells[7:16], []string{rule.RuleID, rule.Rule, rule.Severity, rule.Operator, number(rule.Threshold), rule.Duration, strconv.Itoa(len(rule.Over)), number(roundMinutes(total)), joinIntervals(spans)})
	}
	return cells
}

// joinIntervals writes intervals as ISO 8601 from/to pairs, space separated.
func joinIntervals(intervals []summaryInterval) string {
	parts := make([]string, len(intervals))
	for index, interval := range intervals {
		parts[index] = interval.From + "/" + interval.To
	}
	return strings.Join(parts, " ")
}

func roundMinutes(minutes float64) float64 {
	return math.Round(minutes*10) / 10
}

// parseSummaryQuery reads an export query whose defaults are the inspection
// day: the zone is the site's, and the period the last full day from 09:00 to
// 09:00 in it.
func parseSummaryQuery(r *http.Request, now time.Time, site *time.Location) (exportQuery, error) {
	query, err := parseExportQuery(r, now)
	if err != nil {
		return query, err
	}
	values := r.URL.Query()
	if values.Get("tz") == "" {
		query.location = site
	}
	if values.Get("to") == "" {
		local := now.In(query.location)
		end := time.Date(local.Year(), local.Month(), local.Day(), inspectionDayStarts, 0, 0, 0, query.location)
		if end.After(now) {
			end = end.AddDate(0, 0, -1)
		}
		query.to = end.UTC()
	}
	if values.Get("from") == "" {
		query.from = query.to.In(query.location).AddDate(0, 0, -1).UTC()
	}
	switch {
	case !query.from.Before(query.to):
		return query, errors.New("from must be before to")
	case query.to.Sub(query.from) > maxSummaryPeriod:
		return query, errors.New("the period may be at most 7 days")
	case !query.from.Before(now):
		return query, errors.New("from must be in the past")
	}
	return query, nil
}

// judgeable says whether a summary can judge a rule: an enabled metric rule
// that compares a sample's reading with a threshold. Log counts are not in
// samples, and a counter's rise is a container's.
func judgeable(rule domain.AlertRule) bool {
	return rule.Enabled && rule.IsMetric() && !logCountRule(rule) && rule.Operator != domain.OperatorIncreased
}

// summaryRules are the rules a summary judges against: the judgeable ones the
// caller may read.
func (s *Server) summaryRules(r *http.Request) []domain.AlertRule {
	rules := []domain.AlertRule{}
	for _, rule := range s.store.ListAlertRules() {
		if judgeable(rule) && s.mayReadAlertRule(r, rule) {
			rules = append(rules, rule)
		}
	}
	return rules
}

// summaryReadings are the named readings the rules need from each sample. The
// five a sample has fields for are always there and are not asked for.
func summaryReadings(rules []domain.AlertRule) []string {
	readings := []string{}
	for _, rule := range rules {
		switch rule.Metric {
		case "cpu", "memory", "disk", "network_rx_rate", "network_tx_rate":
		default:
			if !slices.Contains(readings, rule.Metric) {
				readings = append(readings, rule.Metric)
			}
		}
	}
	return readings
}

// summaryNodes are the nodes and hypervisors a period is summarised for: the
// ones allowed tells apart that still existed when the period began.
func (s *Server) summaryNodes(allowed func(string) bool, from time.Time) ([]domain.Resource, []string) {
	nodes, ids := []domain.Resource{}, []string{}
	for _, resource := range s.store.ListResources() {
		if resource.Type != domain.ResourceNode && resource.Type != domain.ResourceHypervisor {
			continue
		}
		if resource.TerminatedAt != nil && !resource.TerminatedAt.After(from) || !allowed(resource.ID) {
			continue
		}
		nodes = append(nodes, resource)
		ids = append(ids, resource.ID)
	}
	return nodes, ids
}

// summaryReading says whether a reading belongs in a node's summary: one the
// catalog knows that a sample carries and that is a level, not a counter.
func summaryReading(name string) (domain.MetricReading, bool) {
	reading, ok := domain.LookupMetric(name)
	return reading, ok && reading.Source == "" && !reading.Cumulative
}

// exportDailySummary is each node's period for an inspection sheet: every
// reading's peak, where a rule's condition held for its duration, and where
// no samples arrived.
func (s *Server) exportDailySummary(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	query, err := parseSummaryQuery(r, now, s.siteLocation())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	if s.periodMetrics == nil {
		writeError(w, http.StatusServiceUnavailable, "history_unavailable", "the daily summary reads the metric history, and this server keeps none")
		return
	}
	select {
	case s.summaryRuns <- struct{}{}:
		defer func() { <-s.summaryRuns }()
	default:
		w.Header().Set("Retry-After", strconv.Itoa(int(summaryRetryAfter.Seconds())))
		writeError(w, http.StatusTooManyRequests, "summary_busy", "a daily summary is already being read")
		return
	}
	nodes, ids := s.summaryNodes(s.resourceAuthorizer(r, "metrics", "read"), query.from)
	rules := s.summaryRules(r)
	data, err := s.periodMetrics(r.Context(), ids, query.from, query.to, summaryReadings(rules))
	if errors.Is(err, store.ErrBeforeRawWindow) {
		writeError(w, http.StatusBadRequest, "invalid_export", err.Error())
		return
	}
	if errors.Is(err, store.ErrPeriodMetricsTimeout) {
		writeError(w, http.StatusGatewayTimeout, "summary_timeout", "the period took too long to read; ask for a shorter one")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "history_unavailable", "metric history could not be read")
		return
	}
	end := query.to
	if end.After(now) {
		end = now
	}
	items := make([]nodeSummary, 0, len(nodes))
	rows := []summaryRow{}
	for _, node := range nodes {
		var applied []domain.AlertRule
		for _, rule := range rules {
			if s.store.ResourceMatchesScope(node.ID, rule.ScopePath, rule.Selector) {
				applied = append(applied, rule)
			}
		}
		summary := summarizeNode(query, end, node, data[node.ID], applied)
		items = append(items, summary)
		if len(summary.Metrics) == 0 {
			rows = append(rows, summaryRow{node: summary})
		}
		for _, metric := range summary.Metrics {
			if len(metric.Rules) == 0 {
				rows = append(rows, summaryRow{node: summary, metric: metric})
			}
			for index := range metric.Rules {
				rows = append(rows, summaryRow{node: summary, metric: metric, rule: &metric.Rules[index]})
			}
		}
	}
	if query.csv {
		writeExport(w, "daily-summary", query, true, summaryRowColumns, rows, summaryRow.cells)
		return
	}
	writeExport[nodeSummary](w, "daily-summary", query, true, nil, items, nil)
}

// summarizeNode judges one node's samples. end is where collection is
// judged to: the period's end, or now if the period has not ended.
func summarizeNode(query exportQuery, end time.Time, node domain.Resource, data store.PeriodMetrics, rules []domain.AlertRule) nodeSummary {
	samples := data.Samples
	interval := func(from, to time.Time) summaryInterval {
		return summaryInterval{From: query.at(&from), To: query.at(&to), Minutes: roundMinutes(to.Sub(from).Minutes())}
	}
	summary := nodeSummary{Node: node.Name, NodeID: node.ID, Type: string(node.Type), Samples: len(samples), Gaps: []summaryInterval{}, Days: []daySummary{}, Metrics: []metricSummary{}}
	if summary.Node == "" {
		summary.Node = node.ID
	}
	var gaps [][2]time.Time
	last := query.from
	for _, at := range append(sampleTimes(samples), end) {
		if at.Sub(last) > collectionGap {
			gaps = append(gaps, [2]time.Time{last, at})
			summary.Gaps = append(summary.Gaps, interval(last, at))
		}
		last = at
	}
	summary.CollectionGap = len(gaps) > 0
	summary.GapMinutes = gapMinutesWithin(gaps, query.from, end)
	for dayStart := query.from; dayStart.Before(query.to); {
		dayEnd := dayStart.In(query.location).AddDate(0, 0, 1).UTC()
		if dayEnd.After(query.to) {
			dayEnd = query.to
		}
		day := daySummary{From: query.at(&dayStart), To: query.at(&dayEnd), GapMinutes: gapMinutesWithin(gaps, dayStart, dayEnd)}
		for _, sample := range samples {
			if !sample.Timestamp.Before(dayStart) && sample.Timestamp.Before(dayEnd) {
				day.Samples++
			}
		}
		day.CollectionGap = day.GapMinutes > 0
		summary.Days = append(summary.Days, day)
		dayStart = dayEnd
	}

	peaks := map[string]store.MetricPeak{}
	for name, peak := range data.Peaks {
		if _, ok := summaryReading(name); ok {
			peaks[name] = peak
		}
	}
	// The rates are not stored: they are taken between samples, as the rules
	// take them.
	for _, name := range []string{"network_rx_rate", "network_tx_rate"} {
		for index := range samples {
			if value, ok := readingAt(name, samples, index); ok {
				if peak, seen := peaks[name]; !seen || value > peak.Value {
					peaks[name] = store.MetricPeak{Value: value, At: samples[index].Timestamp}
				}
			}
		}
	}
	names := map[string]bool{}
	for name := range peaks {
		names[name] = true
	}
	for _, rule := range rules {
		names[rule.Metric] = true
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		reading, _ := domain.LookupMetric(name)
		metric := metricSummary{Metric: name, Unit: reading.Unit, Rules: []ruleSummary{}}
		if peak, ok := peaks[name]; ok {
			metric.Max = &peak.Value
			metric.MaxAt = query.at(&peak.At)
		}
		for _, rule := range rules {
			if rule.Metric != name {
				continue
			}
			judged := ruleSummary{RuleID: rule.ID, Rule: rule.Name, Severity: rule.Severity, Operator: rule.Operator, Threshold: rule.Threshold, Duration: rule.Duration, Over: []overInterval{}}
			for _, run := range breaches(rule, samples) {
				judged.Over = append(judged.Over, overInterval{summaryInterval: interval(run.from, run.to), Worst: run.worst})
			}
			metric.Rules = append(metric.Rules, judged)
		}
		summary.Metrics = append(summary.Metrics, metric)
	}
	return summary
}

// gapMinutesWithin is how much of the gaps falls between from and to.
func gapMinutesWithin(gaps [][2]time.Time, from, to time.Time) float64 {
	total := time.Duration(0)
	for _, gap := range gaps {
		start, stop := gap[0], gap[1]
		if start.Before(from) {
			start = from
		}
		if stop.After(to) {
			stop = to
		}
		if stop.After(start) {
			total += stop.Sub(start)
		}
	}
	return roundMinutes(total.Minutes())
}

func sampleTimes(samples []domain.MetricSample) []time.Time {
	times := make([]time.Time, len(samples))
	for index, sample := range samples {
		times[index] = sample.Timestamp
	}
	return times
}

// readingAt is a reading of the sample at index. A network rate is taken
// from the sample before it, so the first sample has none.
func readingAt(name string, samples []domain.MetricSample, index int) (float64, bool) {
	switch name {
	case "network_rx_rate", "network_tx_rate":
		if index == 0 {
			return 0, false
		}
		rate, ok := domain.RateBetween(samples[index-1], samples[index])
		if name == "network_tx_rate" {
			return rate.Tx, ok
		}
		return rate.Rx, ok
	}
	return samples[index].Value(name)
}

// overRun is a run of consecutive samples that all met a rule's condition,
// from the first to the last of them.
type overRun struct {
	from, to time.Time
	worst    float64
}

// breaches are the runs of a rule's condition that lasted at least the rule's
// duration: a breach as the inspection rules mean one. The judgement sheet
// reads them from here too, so a sheet and the daily summary never disagree
// about what counts.
func breaches(rule domain.AlertRule, samples []domain.MetricSample) []overRun {
	hold, _ := time.ParseDuration(rule.Duration)
	held := []overRun{}
	for _, run := range overRuns(rule, samples) {
		if run.to.Sub(run.from) >= hold {
			held = append(held, run)
		}
	}
	return held
}

// overRuns finds where a rule's condition held without a break. A run is
// broken by a sample that does not meet it, by one that lacks the reading,
// and by a collection gap: across a gap nothing says the value stayed over.
func overRuns(rule domain.AlertRule, samples []domain.MetricSample) []overRun {
	runs := []overRun{}
	var run *overRun
	worse := func(value, than float64) bool {
		if strings.HasPrefix(rule.Operator, "<") {
			return value < than
		}
		return value > than
	}
	for index, sample := range samples {
		if run != nil && sample.Timestamp.Sub(run.to) > collectionGap {
			runs, run = append(runs, *run), nil
		}
		value, ok := readingAt(rule.Metric, samples, index)
		if !ok || !compareMetric(value, rule.Operator, rule.Threshold) {
			if run != nil {
				runs, run = append(runs, *run), nil
			}
			continue
		}
		if run == nil {
			run = &overRun{from: sample.Timestamp, worst: value}
		}
		run.to = sample.Timestamp
		if worse(value, run.worst) {
			run.worst = value
		}
	}
	if run != nil {
		runs = append(runs, *run)
	}
	return runs
}
