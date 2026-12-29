package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// drSheetFixture is a site that keeps DR sheets: a protection group, a day the
// snapshots can be written to, and the site's own zone.
type drSheetFixture struct {
	*protectionFixture
	group string
	today string
}

func newDRSheetFixture(t *testing.T) *drSheetFixture {
	t.Helper()
	database, err := store.OpenPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	f := &drSheetFixture{protectionFixture: newProtectionFixture(t)}
	f.server.WithSiteTimezone(seoul).WithDRSheets(database.DRSheets())
	f.group = f.create(f.coreGroup()).ID
	f.today = f.server.drSheetDate(time.Now().UTC())
	return f
}

// take asks for today's snapshot and returns the day as the server answered.
func (f *drSheetFixture) take(subject string) drSheetVisibility {
	f.t.Helper()
	got := f.as(subject, http.MethodPost, "/api/v1/dr-sheets", `{"date":"`+f.today+`"}`)
	if got.Code != http.StatusCreated {
		f.t.Fatalf("taking today's sheet = %d %s", got.Code, got.Body.String())
	}
	return decodeDRSheet(f.t, got.Body.Bytes())
}

// drSheetVisibility is a day as one reader sees it, with the answer to "is this
// the whole day" the confirm button is drawn from.
type drSheetVisibility struct {
	Sheet        drSheetBody    `json:"sheet"`
	Counts       map[string]int `json:"counts"`
	FullyVisible bool           `json:"fullyVisible"`
}

func decodeDRSheet(t *testing.T, body []byte) drSheetVisibility {
	t.Helper()
	var day drSheetVisibility
	if err := json.Unmarshal(body, &day); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return day
}

// The day is a record: once the person on duty has signed it, nothing rewrites
// it, and what they signed is what it says a year later.
func TestADRSheetIsTheRecordOfThatDayOnceConfirmed(t *testing.T) {
	f := newDRSheetFixture(t)
	f.judge()
	taken := f.take("admin")
	if taken.Sheet.Date != f.today || len(taken.Sheet.Groups) != 1 {
		t.Fatalf("today's sheet = %+v", taken.Sheet)
	}
	if taken.Sheet.Confirmation != nil {
		t.Fatalf("a day just taken is already confirmed: %+v", taken.Sheet.Confirmation)
	}
	verdict := taken.Sheet.Groups[0].Verdict
	if taken.Counts[string(verdict)] != 1 {
		t.Fatalf("the counts are %v, want one group at %s", taken.Counts, verdict)
	}

	confirm := f.as("admin", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm",
		`{"generatedAt":"`+taken.Sheet.GeneratedAt.Format(time.RFC3339Nano)+`","note":"확인했습니다"}`)
	if confirm.Code != http.StatusOK {
		t.Fatalf("confirming the day = %d %s", confirm.Code, confirm.Body.String())
	}
	signed := decodeDRSheet(t, confirm.Body.Bytes())
	if signed.Sheet.Confirmation == nil || signed.Sheet.Confirmation.By != "admin" || signed.Sheet.Confirmation.Note != "확인했습니다" {
		t.Fatalf("the confirmation reads %+v", signed.Sheet.Confirmation)
	}

	// Taking it again is refused, and the day still reads as it was signed.
	again := f.as("admin", http.MethodPost, "/api/v1/dr-sheets", `{"date":"`+f.today+`"}`)
	if again.Code != http.StatusConflict || !strings.Contains(again.Body.String(), "dr_sheet_confirmed") {
		t.Fatalf("taking a confirmed day again = %d %s", again.Code, again.Body.String())
	}
	twice := f.as("admin", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm",
		`{"generatedAt":"`+taken.Sheet.GeneratedAt.Format(time.RFC3339Nano)+`"}`)
	if twice.Code != http.StatusConflict || !strings.Contains(twice.Body.String(), "dr_sheet_confirmed") {
		t.Fatalf("confirming twice = %d %s", twice.Code, twice.Body.String())
	}
	read := decodeDRSheet(t, f.as("admin", http.MethodGet, "/api/v1/dr-sheets/"+f.today, "").Body.Bytes())
	if !read.Sheet.GeneratedAt.Equal(taken.Sheet.GeneratedAt) || read.Sheet.Groups[0].Verdict != verdict {
		t.Fatalf("the confirmed day now reads %+v", read.Sheet)
	}
}

// A signature stands behind one snapshot of a day. A day taken again since the
// reader read it is a snapshot they never saw.
func TestADRSheetConfirmationIsBoundToTheSnapshotThatWasShown(t *testing.T) {
	f := newDRSheetFixture(t)
	f.judge()
	first := f.take("admin")
	// The day taken again: the same date, a later snapshot.
	second := f.take("admin")
	if second.Sheet.GeneratedAt.Equal(first.Sheet.GeneratedAt) {
		t.Fatal("taking the day again did not move generatedAt, so this test proves nothing")
	}

	stale := f.as("admin", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm",
		`{"generatedAt":"`+first.Sheet.GeneratedAt.Format(time.RFC3339Nano)+`"}`)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "sheet_changed") {
		t.Fatalf("confirming the snapshot that moved = %d %s", stale.Code, stale.Body.String())
	}
	if read := decodeDRSheet(t, f.as("admin", http.MethodGet, "/api/v1/dr-sheets/"+f.today, "").Body.Bytes()); read.Sheet.Confirmation != nil {
		t.Fatalf("a refused confirmation was written anyway: %+v", read.Sheet.Confirmation)
	}
	// And without a version there is nothing to sign.
	bare := f.as("admin", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm", `{"note":"ok"}`)
	if bare.Code != http.StatusBadRequest || !strings.Contains(bare.Body.String(), "generated_at_required") {
		t.Fatalf("confirming without a version = %d %s", bare.Code, bare.Body.String())
	}
	good := f.as("admin", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm",
		`{"generatedAt":"`+second.Sheet.GeneratedAt.Format(time.RFC3339Nano)+`"}`)
	if good.Code != http.StatusOK {
		t.Fatalf("confirming the snapshot that was read = %d %s", good.Code, good.Body.String())
	}
}

// The day downloads as a spreadsheet an auditor reads without the console, with
// the byte order mark Excel needs to read Korean.
func TestTheDRSheetDownloadsAsACSVWithItsByteOrderMark(t *testing.T) {
	f := newDRSheetFixture(t)
	f.judge()
	taken := f.take("admin")

	got := f.as("admin", http.MethodGet, "/api/v1/dr-sheets/"+f.today+"?format=csv", "")
	if got.Code != http.StatusOK {
		t.Fatalf("the CSV = %d %s", got.Code, got.Body.String())
	}
	body := got.Body.String()
	if !strings.HasPrefix(body, "\xef\xbb\xbf") {
		t.Fatalf("the CSV has no byte order mark: %q", body[:min(16, len(body))])
	}
	if got.Header().Get("Content-Type") != "text/csv; charset=utf-8" {
		t.Fatalf("the CSV is served as %q", got.Header().Get("Content-Type"))
	}
	if !strings.Contains(got.Header().Get("Content-Disposition"), "kloudview-dr-readiness-"+f.today+".csv") {
		t.Fatalf("the CSV is named %q", got.Header().Get("Content-Disposition"))
	}
	lines := strings.Split(strings.TrimSpace(strings.TrimPrefix(body, "\xef\xbb\xbf")), "\n")
	if lines[0] != strings.Join(drSheetRowColumns, ",") {
		t.Fatalf("the CSV columns are %q", lines[0])
	}
	if len(lines) < 2 {
		t.Fatalf("the CSV carries no rows: %q", body)
	}
	// Every line names the day, the group and the verdict, so a line stands on
	// its own in a spreadsheet somebody sorted.
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, f.today+",Core banking,"+f.group+",") {
			t.Fatalf("a CSV line does not name its day and group: %q", line)
		}
	}
	if !strings.Contains(body, "restore-test.not-recorded") || !strings.Contains(body, "KloudView's own rule") {
		t.Fatalf("the CSV carries no findings with their basis: %q", body)
	}
	_ = taken
}

// A confirmation stands behind every group the day holds, while a scoped reader
// saw only the groups their scope admits, so the permission to confirm is not
// enough on its own.
func TestAReaderADRSheetIsPartialToCannotSignItOff(t *testing.T) {
	f := newDRSheetFixture(t)
	f.scopedTo()
	// kim may sign days off. The permission is not the question here: what
	// stops her is that this day judges a node she cannot see.
	f.server.access.PutRole(access.Role{ID: "role-dr", Name: "DR sheets", Permissions: []access.Permission{{Resource: "dr-sheets", Action: "*"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-kim-dr", SubjectID: "kim", RoleID: "role-dr", ScopeID: "scope-any"})
	f.judge()
	taken := f.take("admin")

	// kim may read the group, and part of its reason is outside her scope.
	read := decodeDRSheet(t, f.as("kim", http.MethodGet, "/api/v1/dr-sheets/"+f.today, "").Body.Bytes())
	if read.FullyVisible {
		t.Fatalf("kim is told the day is whole: %+v", read)
	}
	if len(read.Sheet.Groups) != 1 || read.Sheet.Groups[0].Verdict != taken.Sheet.Groups[0].Verdict {
		t.Fatalf("kim is shown %+v, want the group's real verdict", read.Sheet.Groups)
	}
	body := f.as("kim", http.MethodGet, "/api/v1/dr-sheets/"+f.today, "").Body.String()
	for _, hidden := range []string{f.nodeB, "node-02", "redis"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("kim's DR sheet names %q, which is outside her scope", hidden)
		}
	}
	refused := f.as("kim", http.MethodPost, "/api/v1/dr-sheets/"+f.today+"/confirm",
		`{"generatedAt":"`+taken.Sheet.GeneratedAt.Format(time.RFC3339Nano)+`"}`)
	if refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), "dr_sheet_not_fully_visible") {
		t.Fatalf("kim confirming a day she cannot read whole = %d %s", refused.Code, refused.Body.String())
	}
}

// The list is the days the site has taken, each counted over the groups the
// reader may see.
func TestTheDRSheetListCountsTheGroupsTheReaderMaySee(t *testing.T) {
	f := newDRSheetFixture(t)
	f.judge()
	taken := f.take("admin")

	got := f.as("admin", http.MethodGet, "/api/v1/dr-sheets?limit=30", "")
	if got.Code != http.StatusOK {
		t.Fatalf("the list = %d %s", got.Code, got.Body.String())
	}
	var list struct {
		Items []drSheetListEntry `json:"items"`
		Limit int                `json:"limit"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Date != f.today || list.Items[0].Groups != 1 {
		t.Fatalf("the list = %+v", list.Items)
	}
	if list.Items[0].Counts[taken.Sheet.Groups[0].Verdict] != 1 {
		t.Fatalf("the day counts %v, want one group at %s", list.Items[0].Counts, taken.Sheet.Groups[0].Verdict)
	}
	if list.Items[0].Confirmation != nil {
		t.Fatalf("an unsigned day carries a confirmation: %+v", list.Items[0].Confirmation)
	}
	if list.Items[0].Status != "generated" || list.Items[0].Timezone != "Asia/Seoul" {
		t.Fatalf("the day reads %+v", list.Items[0])
	}
}

// A snapshot is of now: dating one as another day would record today's evidence
// as that day's, which is the one thing a frozen record may not do.
func TestOnlyTodayCanBeSnapshotted(t *testing.T) {
	f := newDRSheetFixture(t)
	f.judge()
	yesterday := f.as("admin", http.MethodPost, "/api/v1/dr-sheets", `{"date":"2026-01-02"}`)
	if yesterday.Code != http.StatusBadRequest || !strings.Contains(yesterday.Body.String(), "not_today") {
		t.Fatalf("taking a past day = %d %s", yesterday.Code, yesterday.Body.String())
	}
	// An absent date is today, in the site's zone.
	today := f.as("admin", http.MethodPost, "/api/v1/dr-sheets", "")
	if today.Code != http.StatusCreated {
		t.Fatalf("taking the day with no date = %d %s", today.Code, today.Body.String())
	}
	if date := decodeDRSheet(t, today.Body.Bytes()).Sheet.Date; date != f.today {
		t.Fatalf("the day with no date is %s, want today in the site's zone, %s", date, f.today)
	}
}

// A server with no database keeps no DR sheets, and says so rather than
// answering with an empty list that reads as a site nobody has snapshotted.
func TestAServerWithNoDatabaseSaysItKeepsNoDRSheets(t *testing.T) {
	f := newProtectionFixture(t)
	for _, path := range []string{"/api/v1/dr-sheets", "/api/v1/dr-sheets/2026-12-29"} {
		got := f.as("admin", http.MethodGet, path, "")
		if got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), "dr_sheets_unavailable") {
			t.Fatalf("%s on a server with no database = %d %s", path, got.Code, got.Body.String())
		}
	}
}
