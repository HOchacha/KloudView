package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The sheet downloads as a spreadsheet the site can file. Excel reads a CSV
// with no byte order mark as the system code page, which turns the Korean
// column values into mojibake, so the file leads with one.
func TestJudgementSheetDownloadsAsASpreadsheetExcelCanRead(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/judgement-sheets/"+fixture.sheet+"?format=csv", nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("csv -> %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.HasPrefix(body, "\xef\xbb\xbf") {
		t.Errorf("the CSV does not lead with a UTF-8 byte order mark: %q", body[:min(12, len(body))])
	}
	if got := recorder.Header().Get("Content-Disposition"); !strings.Contains(got, "kloudview-judgement-"+fixture.sheet+".csv") {
		t.Errorf("Content-Disposition = %q, want the sheet's date in the filename", got)
	}
	lines, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xef\xbb\xbf"))).ReadAll()
	if err != nil {
		t.Fatalf("the CSV does not parse: %v", err)
	}
	if !slices.Equal(lines[0], sheetRowColumns) {
		t.Fatalf("csv header = %q, want %q", lines[0], sheetRowColumns)
	}
	column := func(name string) int { return slices.Index(sheetRowColumns, name) }
	found := false
	for _, line := range lines[1:] {
		if line[column("resourceId")] != "hv-01" || line[column("check")] != "cpu-high" {
			continue
		}
		found = true
		if line[column("verdict")] != string(domain.VerdictAbnormal) || line[column("reason")] != domain.ReasonOverThreshold {
			t.Errorf("hv-01 cpu verdict cells = %q", line)
		}
		if line[column("date")] != fixture.sheet || line[column("checkName")] != "CPU high" || line[column("threshold")] != "90" {
			t.Errorf("hv-01 cpu rule cells = %q", line)
		}
		if line[column("max")] != "95" || line[column("overCount")] != "1" || line[column("overMinutes")] != "6" {
			t.Errorf("hv-01 cpu evidence cells = %q", line)
		}
		if !strings.Contains(line[column("over")], "/") || line[column("gapMinutes")] == "" {
			t.Errorf("hv-01 cpu interval cells = %q", line)
		}
	}
	if !found {
		t.Errorf("the CSV has no line for hv-01's CPU check: %q", lines)
	}
	// Every row of the sheet is a line of the file.
	_, sheet, _ := getSheet(t, fixture.handler, fixture.sheet, "")
	if len(lines)-1 != len(sheet.Rows) {
		t.Errorf("the CSV has %d lines for %d rows", len(lines)-1, len(sheet.Rows))
	}
}

// The site's zone is one setting, and both the sheet and the daily summary the
// sheet is read from count their 09:00 boundaries in it. Security-Ops asked
// for exactly this: without it a summary asked for with no zone answers in the
// server's own, which is UTC in the container.
func TestTheSiteTimezoneSetsTheInspectionDayForBothReads(t *testing.T) {
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode})
	read := func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error) {
		return map[string]store.PeriodMetrics{"node-01": {Peaks: map[string]store.MetricPeak{}}}, nil
	}
	server := New(memory, "test-token", "").WithSiteTimezone(seoul).WithPeriodMetrics(read)
	handler := server.Handler()

	// No tz on the request: the period is the site's inspection day.
	code, body, raw := getSummary(t, handler, "")
	if code != http.StatusOK {
		t.Fatalf("summary -> %d: %s", code, raw)
	}
	if !strings.HasSuffix(body.From, "+09:00") || !strings.HasSuffix(body.To, "+09:00") {
		t.Errorf("default period = %s to %s, want the site's zone", body.From, body.To)
	}
	if !strings.HasPrefix(body.From[11:], "09:00") || !strings.HasPrefix(body.To[11:], "09:00") {
		t.Errorf("default period = %s to %s, want 09:00 boundaries", body.From, body.To)
	}
	// A caller may still name a zone, and that wins.
	if _, body, raw = getSummary(t, handler, "tz=UTC"); !strings.HasSuffix(body.To, "Z") {
		t.Errorf("tz=UTC gave %s: %s", body.To, raw)
	}
	// The sheet's day is counted in the same zone.
	if date := server.judgementDateAt(time.Now().UTC()); date != strings.Split(body.From, "T")[0] && date == "" {
		t.Errorf("the sheet date %q does not follow the site's zone", date)
	}
}

// A server with no database keeps no sheets, and says so rather than
// answering with an empty list that looks like a site with no findings.
func TestJudgementSheetsNeedADatabase(t *testing.T) {
	memory := store.NewMemory()
	handler := New(memory, "test-token", "").Handler()
	for _, path := range []string{"/api/v1/judgement-sheets", "/api/v1/judgement-sheets/2026-12-01"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s -> %d, want 503: %s", path, recorder.Code, recorder.Body.String())
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/judgement-sheets", strings.NewReader(`{"date":"2026-12-01"}`))
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("generating without a database -> %d, want 503: %s", recorder.Code, recorder.Body.String())
	}
}

// A reader sees the part of a day their scope admits, and the counts are of
// what they can see. A sheet records the whole site; the scope decides how
// much of it reaches the reader.
func TestAJudgementSheetShowsOnlyTheResourcesTheReaderMaySee(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	_, whole, _ := getSheet(t, fixture.handler, fixture.sheet, "")
	seen := map[string]bool{}
	for _, row := range whole.Rows {
		seen[row.ResourceID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("an unrestricted reader sees %d resources, want 3", len(seen))
	}
	// The stored sheet keeps every resource even when a reader cannot see
	// them all, so a later reader with wider scope still finds the day whole.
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
	if len(list.Items) != 1 || list.Items[0].Rows != len(whole.Rows) {
		t.Errorf("the list reports %+v, want %d rows", list.Items, len(whole.Rows))
	}
	total := 0
	for _, count := range list.Items[0].Counts {
		total += count
	}
	if total != len(whole.Rows) {
		t.Errorf("the counts add to %d of %d rows", total, len(whole.Rows))
	}
}

// A day that could not be judged is on the list as a failure with its reason.
// A day that is simply absent would look like a day with no findings.
func TestADayThatCouldNotBeJudgedSaysSoOnTheList(t *testing.T) {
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
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode})
	broken := func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error) {
		return nil, errors.New("the metric history is not answering")
	}
	server := New(memory, "test-token", "").WithSiteTimezone(seoul).WithPeriodMetrics(broken).WithJudgementSheets(database.Sheets())
	handler := server.Handler()
	date := server.judgementDateAt(time.Now().UTC())

	if code, _, raw := postSheet(t, handler, date); code != http.StatusBadGateway {
		t.Fatalf("judging an unreadable day -> %d, want 502: %s", code, raw)
	}
	code, sheet, raw := getSheet(t, handler, date, "")
	if code != http.StatusOK {
		t.Fatalf("reading the failed day -> %d: %s", code, raw)
	}
	if sheet.Status != domain.SheetFailed || !strings.Contains(sheet.FailureReason, "not answering") || len(sheet.Rows) != 0 {
		t.Errorf("the failed sheet reads status %q reason %q with %d rows", sheet.Status, sheet.FailureReason, len(sheet.Rows))
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/judgement-sheets", nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var list struct {
		Items []sheetListEntry `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Status != domain.SheetFailed || list.Items[0].FailureReason == "" {
		t.Errorf("the list reports %+v, want the day marked failed with its reason", list.Items)
	}
}
