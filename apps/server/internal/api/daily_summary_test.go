package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type summaryBody struct {
	From  string        `json:"from"`
	To    string        `json:"to"`
	Items []nodeSummary `json:"items"`
}

func getSummary(t *testing.T, handler http.Handler, query string) (int, summaryBody, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/daily-summary?"+query, nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var body summaryBody
	if recorder.Code == http.StatusOK && !strings.Contains(query, "format=csv") {
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("summary is not JSON: %v: %s", err, recorder.Body.String())
		}
	}
	return recorder.Code, body, recorder.Body.String()
}

func summaryNode(t *testing.T, body summaryBody, id string) nodeSummary {
	t.Helper()
	for _, item := range body.Items {
		if item.NodeID == id {
			return item
		}
	}
	t.Fatalf("node %s missing from %+v", id, body.Items)
	return nodeSummary{}
}

func summaryMetric(t *testing.T, node nodeSummary, name string) metricSummary {
	t.Helper()
	for _, metric := range node.Metrics {
		if metric.Metric == name {
			return metric
		}
	}
	t.Fatalf("metric %s missing from %s", name, node.NodeID)
	return metricSummary{}
}

// The inspection day of a sheet: a node's peaks, the runs over a rule that
// lasted the rule's duration, and the stretches nothing was collected, read
// from the samples and rollups the server stored.
func TestDailySummaryJudgesEachNodesDay(t *testing.T) {
	ctx := context.Background()
	databaseURL := pgtest.Fresh(t)
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	// The sheet before the last: wholly in the past and rolled up.
	local := time.Now().In(seoul)
	defaultTo := time.Date(local.Year(), local.Month(), local.Day(), 9, 0, 0, 0, seoul)
	if defaultTo.After(local) {
		defaultTo = defaultTo.AddDate(0, 0, -1)
	}
	to := defaultTo.AddDate(0, 0, -1)
	from := to.AddDate(0, 0, -1)
	at := func(offset time.Duration) string { return from.Add(offset).In(seoul).Format("2006-01-02T15:04Z07:00") }

	type sample struct {
		node   string
		at     time.Time
		cpu    float64
		rx     int64
		values string
	}
	samples := []sample{
		// Either side of the period, and over everything: neither counts.
		{"hv-01", from.Add(-30 * time.Second), 99, 0, `{"swap": 99}`},
		{"hv-01", to, 99, 0, `{"swap": 99}`},
		// node-02 reported once, at noon.
		{"node-02", from.Add(3 * time.Hour), 40, 0, `{"swap": 1}`},
	}
	for offset := time.Duration(0); offset < 24*time.Hour; offset += 30 * time.Second {
		// Ten minutes with nothing collected.
		if offset > 3*time.Hour && offset < 3*time.Hour+10*time.Minute {
			continue
		}
		cpu := 20.0
		switch {
		case offset >= time.Hour && offset <= time.Hour+4*time.Minute:
			cpu = 92 // four minutes over: shorter than the rule's five
		case offset >= 2*time.Hour && offset <= 2*time.Hour+6*time.Minute:
			cpu = 91
			if offset == 2*time.Hour+3*time.Minute {
				cpu = 95
			}
		}
		mysql := 50.0
		if offset >= 5*time.Hour && offset <= 5*time.Hour+10*time.Minute {
			mysql = 85
		}
		values, _ := json.Marshal(map[string]float64{"swap": 3, "fs_var_lib_mysql": mysql})
		samples = append(samples, sample{"hv-01", from.Add(offset), cpu, int64(offset/time.Second) * 1000, string(values)})
	}
	rows := make([][]any, len(samples))
	for index, s := range samples {
		rows[index] = []any{s.node, s.at, s.cpu, 10.0, 10.0, s.rx, int64(0), s.values, "node"}
	}
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.CopyFrom(ctx, pgx.Identifier{"metric_samples"}, []string{"resource_id", "sampled_at", "cpu", "memory", "disk", "network_rx", "network_tx", "values", "kind"}, pgx.CopyFromRows(rows))
	conn.Close(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}

	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "hv-01", Name: "hv-01", Type: domain.ResourceHypervisor, Tags: map[string]string{"role": "hv"}})
	memory.UpsertResource(domain.Resource{ID: "node-02", Name: "node-02", Type: domain.ResourceNode})
	memory.UpsertResource(domain.Resource{ID: "vm-01", Name: "vm-01", Type: domain.ResourceVM})
	memory.PutAlertRule(domain.AlertRule{ID: "cpu-high", Name: "CPU high", Metric: "cpu", Operator: ">", Threshold: 90, Duration: "5m", Severity: "warning", Selector: map[string]string{"role": "hv"}, Enabled: true})
	memory.PutAlertRule(domain.AlertRule{ID: "mysql-full", Name: "MySQL volume", Metric: "fs_var_lib_mysql", Operator: ">=", Threshold: 80, Duration: "5m", Severity: "critical", Selector: map[string]string{"role": "hv"}, Enabled: true})
	handler := New(memory, "test-token", "").WithPeriodMetrics(database.PeriodMetrics).Handler()

	period := "tz=Asia/Seoul&from=" + from.UTC().Format(time.RFC3339) + "&to=" + to.UTC().Format(time.RFC3339)
	code, body, raw := getSummary(t, handler, period)
	if code != http.StatusOK {
		t.Fatalf("summary -> %d: %s", code, raw)
	}
	if len(body.Items) != 2 {
		t.Fatalf("summary covers %d resources, want the two nodes: %s", len(body.Items), raw)
	}

	hv := summaryNode(t, body, "hv-01")
	cpu := summaryMetric(t, hv, "cpu")
	if cpu.Max == nil || *cpu.Max != 95 || cpu.MaxAt != at(2*time.Hour+3*time.Minute) {
		t.Errorf("cpu peak = %v at %s, want 95 at %s", cpu.Max, cpu.MaxAt, at(2*time.Hour+3*time.Minute))
	}
	wantOver := []overInterval{{summaryInterval{at(2 * time.Hour), at(2*time.Hour + 6*time.Minute), 6}, 95}}
	if len(cpu.Rules) != 1 || cpu.Rules[0].RuleID != "cpu-high" || !reflect.DeepEqual(cpu.Rules[0].Over, wantOver) {
		t.Errorf("cpu over = %+v, want only the six minutes %+v", cpu.Rules, wantOver)
	}
	mysql := summaryMetric(t, hv, "fs_var_lib_mysql")
	wantOver = []overInterval{{summaryInterval{at(5 * time.Hour), at(5*time.Hour + 10*time.Minute), 10}, 85}}
	if len(mysql.Rules) != 1 || mysql.Rules[0].Severity != "critical" || !reflect.DeepEqual(mysql.Rules[0].Over, wantOver) {
		t.Errorf("fs_var_lib_mysql over = %+v, want %+v", mysql.Rules, wantOver)
	}
	if swap := summaryMetric(t, hv, "swap"); swap.Max == nil || *swap.Max != 3 || len(swap.Rules) != 0 {
		t.Errorf("swap = %+v, want a peak of 3 and no rules", swap)
	}
	if rx := summaryMetric(t, hv, "network_rx_rate"); rx.Max == nil || *rx.Max != 1000 {
		t.Errorf("network_rx_rate peak = %v, want 1000 bytes per 30 s", rx.Max)
	}
	wantGaps := []summaryInterval{{at(3 * time.Hour), at(3*time.Hour + 10*time.Minute), 10}}
	if !hv.CollectionGap || hv.GapMinutes != 10 || !reflect.DeepEqual(hv.Gaps, wantGaps) {
		t.Errorf("hv-01 gaps = %v %v %+v, want %+v", hv.CollectionGap, hv.GapMinutes, hv.Gaps, wantGaps)
	}

	// No rule applies to node-02: its readings have peaks only. Its one
	// sample leaves the rest of the day uncollected.
	quiet := summaryNode(t, body, "node-02")
	if cpu := summaryMetric(t, quiet, "cpu"); cpu.Max == nil || *cpu.Max != 40 || len(cpu.Rules) != 0 {
		t.Errorf("node-02 cpu = %+v, want a peak of 40 and no rules", cpu)
	}
	wantGaps = []summaryInterval{{at(0), at(3 * time.Hour), 180}, {at(3 * time.Hour), at(24 * time.Hour), 1260}}
	if !reflect.DeepEqual(quiet.Gaps, wantGaps) || quiet.Samples != 1 {
		t.Errorf("node-02 gaps = %+v (%d samples), want %+v", quiet.Gaps, quiet.Samples, wantGaps)
	}

	// Over two days each node says per day whether collection had gaps, so
	// a sheet can find days in a row.
	twoDays := "tz=Asia/Seoul&from=" + from.UTC().Format(time.RFC3339) + "&to=" + to.AddDate(0, 0, 1).UTC().Format(time.RFC3339)
	_, body, _ = getSummary(t, handler, twoDays)
	wantDays := []daySummary{{at(0), at(24 * time.Hour), 1, true, 1440}, {at(24 * time.Hour), at(48 * time.Hour), 0, true, 1440}}
	if days := summaryNode(t, body, "node-02").Days; !reflect.DeepEqual(days, wantDays) {
		t.Errorf("node-02 days = %+v, want %+v", days, wantDays)
	}
	wantDays = []daySummary{{at(0), at(24 * time.Hour), 2861, true, 10}, {at(24 * time.Hour), at(48 * time.Hour), 1, true, 1440}}
	if days := summaryNode(t, body, "hv-01").Days; !reflect.DeepEqual(days, wantDays) {
		t.Errorf("hv-01 days = %+v, want %+v", days, wantDays)
	}

	// A run the period's start cuts short counts only what is inside it.
	cut := "tz=Asia/Seoul&from=" + from.Add(2*time.Hour+2*time.Minute).UTC().Format(time.RFC3339) + "&to=" + from.Add(4*time.Hour).UTC().Format(time.RFC3339)
	if _, body, raw = getSummary(t, handler, cut); len(summaryMetric(t, summaryNode(t, body, "hv-01"), "cpu").Rules[0].Over) != 0 {
		t.Errorf("four minutes inside the period counted as five: %s", raw)
	}

	// The sheet's CSV has a line per reading and rule.
	code, _, raw = getSummary(t, handler, period+"&format=csv")
	lines, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if code != http.StatusOK || err != nil {
		t.Fatalf("csv -> %d %v: %s", code, err, raw)
	}
	found := false
	for _, line := range lines {
		if line[0] == "hv-01" && line[3] == "cpu" {
			found = true
			if line[7] != "cpu-high" || line[13] != "1" || line[14] != "6" || line[15] != at(2*time.Hour)+"/"+at(2*time.Hour+6*time.Minute) || line[17] != "yes" {
				t.Errorf("hv-01 cpu line = %q", line)
			}
		}
	}
	if !found || !reflect.DeepEqual(lines[0], summaryRowColumns) {
		t.Errorf("csv lacks hv-01's cpu line or its header: %q", lines)
	}

	// Without from and to, the last day from 09:00 to 09:00.
	if code, body, raw = getSummary(t, handler, "tz=Asia/Seoul"); code != http.StatusOK || body.From != defaultTo.AddDate(0, 0, -1).Format("2006-01-02T15:04Z07:00") || body.To != defaultTo.Format("2006-01-02T15:04Z07:00") {
		t.Errorf("default period = %d %s to %s: %s", code, body.From, body.To, raw)
	}
	// Raw samples are kept 30 days; a period before them is refused rather
	// than reported as a month of gaps.
	old := "from=" + time.Now().AddDate(0, 0, -40).UTC().Format(time.RFC3339) + "&to=" + time.Now().AddDate(0, 0, -39).UTC().Format(time.RFC3339)
	if code, _, raw = getSummary(t, handler, old); code != http.StatusBadRequest {
		t.Errorf("a period past the raw window -> %d: %s", code, raw)
	}
}

// One summary reads at a time. Another asked for meanwhile is refused at
// once and told when to come back, rather than adding a second long read.
func TestDailySummaryReadsOneAtATime(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode})
	entered, release := make(chan struct{}, 3), make(chan struct{})
	handler := New(memory, "test-token", "").WithPeriodMetrics(func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error) {
		entered <- struct{}{}
		<-release
		return map[string]store.PeriodMetrics{}, nil
	}).Handler()
	summary := func() <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/daily-summary?tz=Asia/Seoul", nil)
			authorize(request)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			done <- recorder
		}()
		return done
	}

	first := summary()
	<-entered
	select {
	case second := <-summary():
		if second.Code != http.StatusTooManyRequests || second.Header().Get("Retry-After") != "30" {
			t.Errorf("second summary -> %d, Retry-After %q: %s", second.Code, second.Header().Get("Retry-After"), second.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Error("a second summary waited on the first instead of being refused")
	}
	close(release)
	if recorder := <-first; recorder.Code != http.StatusOK {
		t.Errorf("first summary -> %d", recorder.Code)
	}
	if code, _, raw := getSummary(t, handler, "tz=Asia/Seoul"); code != http.StatusOK {
		t.Errorf("summary after the first finished -> %d: %s", code, raw)
	}
}

// A read cut off by its timeout is a 504 the caller can act on by asking
// for a shorter period, not the 502 of a database that could not be read.
func TestDailySummaryTimeoutIsAGatewayTimeout(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode})
	handler := New(memory, "test-token", "").WithPeriodMetrics(func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error) {
		return nil, fmt.Errorf("%w: canceling statement due to statement timeout", store.ErrPeriodMetricsTimeout)
	}).Handler()
	if code, _, raw := getSummary(t, handler, "tz=Asia/Seoul"); code != http.StatusGatewayTimeout || !strings.Contains(raw, "summary_timeout") {
		t.Errorf("timed-out summary -> %d: %s", code, raw)
	}
}
