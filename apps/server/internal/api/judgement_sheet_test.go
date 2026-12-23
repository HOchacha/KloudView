package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type sheetBody struct {
	Sheet  domain.JudgementSheet  `json:"sheet"`
	Counts map[string]int         `json:"counts"`
	Error  map[string]string      `json:"error"`
	Extra  map[string]json.Number `json:"-"`
}

// postSheet asks the server to judge a day.
func postSheet(t *testing.T, handler http.Handler, date string) (int, domain.JudgementSheet, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/judgement-sheets", strings.NewReader(`{"date":"`+date+`"}`))
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var body sheetBody
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	return recorder.Code, body.Sheet, recorder.Body.String()
}

func getSheet(t *testing.T, handler http.Handler, date, query string) (int, domain.JudgementSheet, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/judgement-sheets/"+date+"?"+query, nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var body sheetBody
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	return recorder.Code, body.Sheet, recorder.Body.String()
}

// sheetFind is one resource's row for one check item.
func sheetFind(t *testing.T, sheet domain.JudgementSheet, resourceID, check string) domain.JudgementRow {
	t.Helper()
	for _, row := range sheet.Rows {
		if row.ResourceID == resourceID && row.Check == check {
			return row
		}
	}
	t.Fatalf("no row for %s %s in %d rows", resourceID, check, len(sheet.Rows))
	return domain.JudgementRow{}
}

func wantVerdict(t *testing.T, row domain.JudgementRow, verdict domain.Verdict, reason string) {
	t.Helper()
	if row.Verdict != verdict || row.Reason != reason {
		t.Errorf("%s %s = %s (%s), want %s (%s)", row.ResourceID, row.Check, row.Verdict, row.Reason, verdict, reason)
	}
}

// judgementFixture is a site with a day of samples behind it: a hypervisor
// that breached a rule, a node that barely reported, and a node whose breach
// was under a silence.
type judgementFixture struct {
	server   *Server
	handler  http.Handler
	memory   *store.Memory
	sheet    string // the date of the last period to have ended
	previous string // the date before it
	seoul    *time.Location
	from     time.Time // the start of the sheet day's period
}

func newJudgementFixture(t *testing.T) judgementFixture {
	t.Helper()
	ctx := context.Background()
	databaseURL := pgtest.Fresh(t)
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)

	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	local := time.Now().In(seoul)
	end := time.Date(local.Year(), local.Month(), local.Day(), 9, 0, 0, 0, seoul)
	if end.After(local) {
		end = end.AddDate(0, 0, -1)
	}
	from := end.AddDate(0, 0, -1)

	type sample struct {
		node   string
		at     time.Time
		cpu    float64
		values string
	}
	samples := []sample{}
	// Two days of samples, so the day before the sheet's day is judged too.
	for offset := -24 * time.Hour; offset < 24*time.Hour; offset += 30 * time.Second {
		cpu := 20.0
		// Six minutes over the rule's 90, three hours into the sheet's day.
		if offset >= 2*time.Hour && offset <= 2*time.Hour+6*time.Minute {
			cpu = 95
		}
		values, _ := json.Marshal(map[string]float64{"swap": 3})
		samples = append(samples, sample{"hv-01", from.Add(offset), cpu, string(values)})
		samples = append(samples, sample{"node-03", from.Add(offset), cpu, string(values)})
		// node-02 reports only the first hour of each day: far under the
		// coverage floor, so each of its days is a collection failure.
		if offset < -23*time.Hour || (offset >= 0 && offset < time.Hour) {
			samples = append(samples, sample{"node-02", from.Add(offset), 20, string(values)})
		}
	}
	rows := make([][]any, len(samples))
	for index, s := range samples {
		rows[index] = []any{s.node, s.at, s.cpu, 10.0, 10.0, int64(0), int64(0), s.values, "node"}
	}
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.CopyFrom(ctx, pgx.Identifier{"metric_samples"},
		[]string{"resource_id", "sampled_at", "cpu", "memory", "disk", "network_rx", "network_tx", "values", "kind"},
		pgx.CopyFromRows(rows))
	conn.Close(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SweepRollups(ctx); err != nil {
		t.Fatal(err)
	}

	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "hv-01", Name: "hv-01", Type: domain.ResourceHypervisor})
	memory.UpsertResource(domain.Resource{ID: "node-02", Name: "node-02", Type: domain.ResourceNode})
	memory.UpsertResource(domain.Resource{ID: "node-03", Name: "node-03", Type: domain.ResourceNode})
	memory.PutAlertRule(domain.AlertRule{ID: "cpu-high", Name: "CPU high", Metric: "cpu", Operator: ">", Threshold: 90, Duration: "5m", Severity: "warning", Enabled: true})
	memory.PutAlertRule(domain.AlertRule{ID: "swap-high", Name: "Swap high", Metric: "swap", Operator: ">", Threshold: 80, Duration: "5m", Severity: "warning", Enabled: true})
	// Nothing reports this reading: every node is 상태 없음 for it.
	memory.PutAlertRule(domain.AlertRule{ID: "mysql-full", Name: "MySQL volume", Metric: "fs_var_lib_mysql", Operator: ">=", Threshold: 80, Duration: "5m", Severity: "critical", Enabled: true})
	// node-03's breach happened entirely under planned work.
	memory.PutAlertSilence(domain.AlertSilence{
		ID: "silence-1", Name: "disk swap", ResourceIDs: []string{"node-03"},
		StartsAt: from.Add(time.Hour).UTC(), EndsAt: from.Add(4 * time.Hour).UTC(), CreatedBy: "ops",
	})
	server := New(memory, "test-token", "").
		WithSiteTimezone(seoul).
		WithPeriodMetrics(database.PeriodMetrics).
		WithJudgementSheets(database.Sheets())
	return judgementFixture{server: server, handler: server.Handler(), memory: memory, sheet: end.Format("2006-01-02"), previous: from.Format("2006-01-02"), seoul: seoul, from: from.UTC()}
}

// Every clause of the inspection rules, read off one day of a real fleet: a
// breach nobody silenced is 이상, one under planned work is 판정 대기, a
// reading the host never sends is 상태 없음, and the rest is 정상. Collection
// that failed on the day alone is 판정 대기 and on two days running is 이상.
func TestJudgementSheetJudgesEveryCheckItemOfADay(t *testing.T) {
	fixture := newJudgementFixture(t)

	// The day before the sheet's day: node-02's collection failed for the
	// first time, so it waits for a person rather than being called abnormal.
	code, previous, raw := postSheet(t, fixture.handler, fixture.previous)
	if code != http.StatusCreated {
		t.Fatalf("generating %s -> %d: %s", fixture.previous, code, raw)
	}
	wantVerdict(t, sheetFind(t, previous, "node-02", domain.CollectionCheck), domain.VerdictPending, domain.ReasonCollectionFailed)
	if row := sheetFind(t, previous, "node-02", domain.CollectionCheck); row.CollectionFailedBefore {
		t.Errorf("the first failed day claims a failed day before it: %+v", row)
	}

	code, sheet, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("generating %s -> %d: %s", fixture.sheet, code, raw)
	}
	if len(sheet.Rows) != 12 {
		t.Fatalf("sheet has %d rows, want three resources by four check items: %s", len(sheet.Rows), raw)
	}

	// 이상: six minutes over 90, longer than the rule's five, silenced by
	// nothing.
	cpu := sheetFind(t, sheet, "hv-01", "cpu-high")
	wantVerdict(t, cpu, domain.VerdictAbnormal, domain.ReasonOverThreshold)
	at := func(offset time.Duration) string {
		return fixture.from.Add(offset).In(fixture.seoul).Format("2006-01-02T15:04Z07:00")
	}
	wantOver := []domain.JudgementInterval{{From: at(2 * time.Hour), To: at(2*time.Hour + 6*time.Minute), Minutes: 6}}
	if len(cpu.Over) != 1 || cpu.Over[0] != wantOver[0] || len(cpu.Silenced) != 0 {
		t.Errorf("hv-01 cpu evidence = %+v / silenced %+v, want %+v", cpu.Over, cpu.Silenced, wantOver)
	}
	if cpu.Max == nil || *cpu.Max != 95 || cpu.MaxAt == "" {
		t.Errorf("hv-01 cpu peak = %v at %q, want 95 with a time", cpu.Max, cpu.MaxAt)
	}

	// 판정 대기: the same breach, wholly inside a silence window. It does not
	// count as abnormal and it does not vanish either.
	silenced := sheetFind(t, sheet, "node-03", "cpu-high")
	wantVerdict(t, silenced, domain.VerdictPending, domain.ReasonSilencedBreach)
	if len(silenced.Over) != 1 || len(silenced.Silenced) != 1 || silenced.Silenced[0] != wantOver[0] {
		t.Errorf("node-03 cpu = over %+v silenced %+v, want the breach kept and marked silenced", silenced.Over, silenced.Silenced)
	}

	// 상태 없음: no host reports this reading at all.
	wantVerdict(t, sheetFind(t, sheet, "hv-01", "mysql-full"), domain.VerdictNoStatus, domain.ReasonNeverReported)
	// 정상: swap arrived all day and stayed at 3.
	wantVerdict(t, sheetFind(t, sheet, "hv-01", "swap-high"), domain.VerdictNormal, domain.ReasonWithinThreshold)
	wantVerdict(t, sheetFind(t, sheet, "hv-01", domain.CollectionCheck), domain.VerdictNormal, domain.ReasonWithinThreshold)

	// 이상 by collection: two days running under the coverage floor.
	failed := sheetFind(t, sheet, "node-02", domain.CollectionCheck)
	wantVerdict(t, failed, domain.VerdictAbnormal, domain.ReasonCollectionFailedTwice)
	if !failed.CollectionFailed || !failed.CollectionFailedBefore {
		t.Errorf("node-02 collection = %+v, want both days marked failed", failed)
	}
	if failed.GapMinutes < 1380 || failed.CoveragePercent > 10 {
		t.Errorf("node-02 collection = %v gap minutes, %v%% covered, want nearly the whole day missing", failed.GapMinutes, failed.CoveragePercent)
	}

	// Gap minutes are evidence on every row, whatever the verdict.
	for _, row := range sheet.Rows {
		if row.ResourceID == "node-02" && row.GapMinutes < 1380 {
			t.Errorf("%s %s carries no gap evidence: %+v", row.ResourceID, row.Check, row)
		}
	}

	// What needs attention is first.
	if sheet.Rows[0].Verdict != domain.VerdictAbnormal {
		t.Errorf("the sheet opens with %s, want the abnormal rows first", sheet.Rows[0].Verdict)
	}
}

// A sheet is the record of a past day, so editing a rule afterwards must not
// rewrite what that day was judged against.
func TestJudgementSheetKeepsTheRuleItJudgedAgainst(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	fixture.memory.PutAlertRule(domain.AlertRule{ID: "cpu-high", Name: "CPU very high", Metric: "cpu", Operator: ">", Threshold: 99, Duration: "30m", Severity: "critical", Enabled: true})

	code, sheet, raw := getSheet(t, fixture.handler, fixture.sheet, "")
	if code != http.StatusOK {
		t.Fatalf("reading the sheet -> %d: %s", code, raw)
	}
	row := sheetFind(t, sheet, "hv-01", "cpu-high")
	if row.Rule == nil || row.Rule.Threshold != 90 || row.Rule.Name != "CPU high" || row.Rule.Duration != "5m" || row.Rule.Severity != "warning" {
		t.Errorf("the stored sheet reports %+v, want the rule as it stood when the day was judged", row.Rule)
	}
	wantVerdict(t, row, domain.VerdictAbnormal, domain.ReasonOverThreshold)
}

// Judging the same day twice gives the same sheet: a job that restarts mid-way
// and runs again leaves one judgement of the day, not two.
func TestRegeneratingADayGivesTheSameSheet(t *testing.T) {
	fixture := newJudgementFixture(t)
	code, first, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	code, second, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("regenerating -> %d: %s", code, raw)
	}
	if len(first.Rows) != len(second.Rows) {
		t.Fatalf("regenerating gave %d rows, was %d", len(second.Rows), len(first.Rows))
	}
	for index := range first.Rows {
		if first.Rows[index].ResourceID != second.Rows[index].ResourceID ||
			first.Rows[index].Check != second.Rows[index].Check ||
			first.Rows[index].Verdict != second.Rows[index].Verdict {
			t.Errorf("row %d changed: %+v then %+v", index, first.Rows[index], second.Rows[index])
		}
	}
	// And one sheet for the day, not two.
	request := httptest.NewRequest(http.MethodGet, "/api/v1/judgement-sheets", nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, request)
	var list struct {
		Items []sheetListEntry `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Date != fixture.sheet {
		t.Errorf("the list holds %+v, want one entry for %s", list.Items, fixture.sheet)
	}
	if list.Items[0].Counts[domain.VerdictAbnormal] == 0 {
		t.Errorf("the list reports no abnormal rows for a day that has one: %+v", list.Items[0])
	}
}

// Once the person on duty has signed a day off it is evidence, and the job
// that rebuilds days must not overwrite it.
func TestAConfirmedSheetIsNeverRegenerated(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	confirm := func() (int, string) {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/judgement-sheets/"+fixture.sheet+"/confirm", strings.NewReader(`{"note":"야간 점검 확인"}`))
		authorize(request)
		recorder := httptest.NewRecorder()
		fixture.handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	code, raw := confirm()
	if code != http.StatusOK {
		t.Fatalf("confirming -> %d: %s", code, raw)
	}
	code, sheet, raw := getSheet(t, fixture.handler, fixture.sheet, "")
	if code != http.StatusOK || sheet.Confirmation == nil || sheet.Confirmation.Note != "야간 점검 확인" || sheet.Confirmation.By == "" {
		t.Fatalf("the confirmed sheet reads %d %+v: %s", code, sheet.Confirmation, raw)
	}
	if code, raw := confirm(); code != http.StatusConflict {
		t.Errorf("confirming twice -> %d, want 409: %s", code, raw)
	}
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusConflict {
		t.Errorf("regenerating a confirmed day -> %d, want 409: %s", code, raw)
	}
}

// A day whose period has not ended cannot be judged, and one that was never
// judged is not a sheet.
func TestJudgementSheetsRefuseADayThatHasNotEnded(t *testing.T) {
	fixture := newJudgementFixture(t)
	tomorrow := time.Now().In(fixture.seoul).AddDate(0, 0, 2).Format("2006-01-02")
	if code, _, raw := postSheet(t, fixture.handler, tomorrow); code != http.StatusBadRequest {
		t.Errorf("judging a day that has not ended -> %d, want 400: %s", code, raw)
	}
	if code, _, raw := postSheet(t, fixture.handler, "not-a-date"); code != http.StatusBadRequest {
		t.Errorf("judging %q -> %d, want 400: %s", "not-a-date", code, raw)
	}
	if code, _, raw := getSheet(t, fixture.handler, fixture.previous, ""); code != http.StatusNotFound {
		t.Errorf("reading a day never judged -> %d, want 404: %s", code, raw)
	}
	// A date older than the raw samples are kept is the request being wrong
	// about which day to judge, not a day that failed to be judged. It is
	// refused, and it leaves no failed sheet behind for a date somebody
	// mistyped.
	old := time.Now().In(fixture.seoul).AddDate(0, 0, -40).Format("2006-01-02")
	if code, _, raw := postSheet(t, fixture.handler, old); code != http.StatusBadRequest {
		t.Errorf("judging a day past the raw window -> %d, want 400: %s", code, raw)
	}
	if code, _, raw := getSheet(t, fixture.handler, old, ""); code != http.StatusNotFound {
		t.Errorf("a mistyped old date left a sheet behind: %d %s", code, raw)
	}
}
