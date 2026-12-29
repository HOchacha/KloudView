package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// asSubject is a request from one person over one scope, as the console's
// proxy makes it: the subject it authenticated and the scope it is reading.
func asSubject(method, path, subject, scope, body string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("X-KloudView-Subject", subject)
	if scope != "" {
		request.Header.Set("X-KloudView-Scope", scope)
	}
	return request
}

func send(handler http.Handler, request *http.Request) (int, string) {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// sheetVisibility is the sheet read as one reader sees it, with the answer to
// "is this the whole day" the confirm button is drawn from.
type sheetVisibility struct {
	Sheet        domain.JudgementSheet `json:"sheet"`
	FullyVisible bool                  `json:"fullyVisible"`
}

func readSheetAs(t *testing.T, handler http.Handler, date, subject, scope string) sheetVisibility {
	t.Helper()
	code, raw := send(handler, asSubject(http.MethodGet, "/api/v1/judgement-sheets/"+date, subject, scope, ""))
	if code != http.StatusOK {
		t.Fatalf("reading %s as %s -> %d: %s", date, subject, code, raw)
	}
	var body sheetVisibility
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// confirmBody is what the console sends to sign a day off: the note, and the
// version of the day it had on screen when the note was written.
func confirmBody(t *testing.T, generatedAt time.Time, note string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"generatedAt": generatedAt, "note": note})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func confirmSheet(handler http.Handler, date, body string) (int, string) {
	return send(handler, asSubject(http.MethodPost, "/api/v1/judgement-sheets/"+date+"/confirm", "admin", "", body))
}

// A sheet is regenerated until somebody signs it off, so a confirmation is of
// one version of a day rather than of the date. A day judged again while it was
// being read must not be signed by a reader who read the version before it.
func TestConfirmingSignsTheVersionThatWasRead(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	read := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "").Sheet
	// The day is judged again while the first version is on somebody's screen.
	code, regenerated, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("judging the day again -> %d: %s", code, raw)
	}
	if regenerated.GeneratedAt.Equal(read.GeneratedAt) {
		t.Fatalf("both judgements report %s, so the test proves nothing", read.GeneratedAt)
	}

	code, raw = confirmSheet(fixture.handler, fixture.sheet, confirmBody(t, read.GeneratedAt, "야간 점검 확인"))
	if code != http.StatusConflict || !strings.Contains(raw, "sheet_changed") {
		t.Fatalf("confirming the version that was read, after it was replaced -> %d: %s", code, raw)
	}
	if sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "").Sheet; sheet.Confirmation != nil {
		t.Fatalf("the refused confirmation was recorded anyway: %+v", sheet.Confirmation)
	}

	// The version the reader is shown now signs, exactly as the judgement that
	// produced it reported it.
	code, raw = confirmSheet(fixture.handler, fixture.sheet, confirmBody(t, regenerated.GeneratedAt, "다시 읽고 확인"))
	if code != http.StatusOK {
		t.Fatalf("confirming the version now on screen -> %d: %s", code, raw)
	}
	sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "").Sheet
	if sheet.Confirmation == nil || sheet.Confirmation.Note != "다시 읽고 확인" {
		t.Fatalf("the day was not signed off: %+v", sheet.Confirmation)
	}
	if !sheet.GeneratedAt.Equal(regenerated.GeneratedAt) {
		t.Errorf("the signed day reports %s, want the version that was signed, %s", sheet.GeneratedAt, regenerated.GeneratedAt)
	}

	// The audit log alone says which judgement was signed: one confirmation
	// event, and it names the version that was signed, not the one refused.
	var signed []domain.AuditEvent
	for _, event := range fixture.memory.Audit() {
		if event.Action == domain.AuditJudgementSheet && event.Metadata["change"] == "confirmed" {
			signed = append(signed, event)
		}
	}
	if len(signed) != 1 {
		t.Fatalf("%d confirmation events, want 1: %+v", len(signed), signed)
	}
	version, err := time.Parse(time.RFC3339Nano, signed[0].Metadata["generatedAt"])
	if err != nil || !version.Equal(regenerated.GeneratedAt) {
		t.Errorf("the confirmation event names version %q, want %s", signed[0].Metadata["generatedAt"], regenerated.GeneratedAt)
	}
}

// Without the version there is nothing to sign: a confirmation that named no
// version would stand behind whatever the day held when the write landed.
func TestConfirmingWithoutAVersionIsRefused(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	for _, body := range []string{"", "{}", `{"note":"야간 점검 확인"}`, `{"generatedAt":null,"note":"ok"}`} {
		code, raw := confirmSheet(fixture.handler, fixture.sheet, body)
		if code != http.StatusBadRequest || !strings.Contains(raw, "generated_at_required") {
			t.Errorf("confirming with %q -> %d: %s", body, code, raw)
		}
	}
	if sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "").Sheet; sheet.Confirmation != nil {
		t.Fatalf("a confirmation that named no version was recorded: %+v", sheet.Confirmation)
	}
}

// regeneratingSheets judges the day again inside the confirming write, where a
// regeneration that lands between the reader's read and that write does. The
// hook fires once and runs before the write, so the race is deterministic and
// needs no sleep.
type regeneratingSheets struct {
	judgementSheets
	regenerate func()
	once       sync.Once
}

func (s *regeneratingSheets) ConfirmJudgementSheet(ctx context.Context, date string, generatedAt time.Time, confirmation domain.JudgementConfirmation) error {
	s.once.Do(s.regenerate)
	return s.judgementSheets.ConfirmJudgementSheet(ctx, date, generatedAt, confirmation)
}

// The version is read before the write and bound into the write itself, so a
// regeneration landing between the two is refused rather than signed by a
// reader who never saw it.
func TestADayJudgedAgainDuringTheWriteIsNotSigned(t *testing.T) {
	fixture := newJudgementFixture(t)
	code, read, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	kept := fixture.server.sheets
	fixture.server.WithJudgementSheets(&regeneratingSheets{judgementSheets: kept, regenerate: func() {
		sheet, found, err := kept.JudgementSheet(context.Background(), fixture.sheet)
		if err != nil || !found {
			t.Errorf("the day to judge again could not be read: %v", err)
			return
		}
		sheet.GeneratedAt = sheet.GeneratedAt.Add(time.Second)
		if err := kept.SaveJudgementSheet(context.Background(), sheet); err != nil {
			t.Errorf("the day could not be judged again: %v", err)
		}
	}})

	code, raw = confirmSheet(fixture.handler, fixture.sheet, confirmBody(t, read.GeneratedAt, "야간 점검 확인"))
	if code != http.StatusConflict || !strings.Contains(raw, "sheet_changed") {
		t.Fatalf("confirming a day judged again during the write -> %d: %s", code, raw)
	}
	sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "").Sheet
	if sheet.Confirmation != nil {
		t.Fatalf("a version nobody read was signed off: %+v", sheet.Confirmation)
	}
	if sheet.GeneratedAt.Equal(read.GeneratedAt) {
		t.Fatal("the day was never judged again, so the test proves nothing")
	}
}

// Confirmation stands behind every row of the stored day, not just the rows
// the person signing it off happens to see. A reader whose scope covers one
// rack would otherwise sign off the whole site's inspection day, sight unseen.
func TestConfirmingADayNeedsEveryRowInScope(t *testing.T) {
	fixture := newJudgementFixture(t)
	if code, _, raw := postSheet(t, fixture.handler, fixture.sheet); code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	// hv-01 is in production and the two nodes are in no group, so a reader
	// bound to production reads hv-01's rows and no others.
	fixture.memory.PutGroup(domain.Group{ID: "production", Name: "Production", Type: "environment", Path: "production"})
	fixture.memory.PutMembership(domain.GroupMembership{ID: "member-hv-01", GroupID: "production", ResourceID: "hv-01"})
	fixture.server.access.PutRole(access.Role{ID: "role-duty", Name: "On duty", Permissions: []access.Permission{
		{Resource: "metrics", Action: "read"},
		{Resource: "judgement-sheets", Action: "confirm"},
	}})
	fixture.server.access.PutBinding(access.Binding{
		ID: "binding-duty", SubjectID: "duty-production", RoleID: "role-duty", ScopeID: "scope-production",
	})

	// The day says it is only part of itself, so the console can say why the
	// reader cannot sign it off.
	partial := readSheetAs(t, fixture.handler, fixture.sheet, "duty-production", "production")
	if partial.FullyVisible {
		t.Errorf("a reader who sees %d rows is told the day is whole", len(partial.Sheet.Rows))
	}
	for _, row := range partial.Sheet.Rows {
		if row.ResourceID != "hv-01" {
			t.Fatalf("the production reader sees %s, which is outside production", row.ResourceID)
		}
	}
	if len(partial.Sheet.Rows) == 0 {
		t.Fatal("the production reader sees no rows at all, so the test proves nothing")
	}

	// Signing off a day they can only partly see is refused, and named.
	code, raw := send(fixture.handler, asSubject(http.MethodPost,
		"/api/v1/judgement-sheets/"+fixture.sheet+"/confirm", "duty-production", "production",
		confirmBody(t, partial.Sheet.GeneratedAt, "내 랙만 확인")))
	if code != http.StatusForbidden || !strings.Contains(raw, "sheet_not_fully_visible") {
		t.Fatalf("confirming a part of a day -> %d: %s", code, raw)
	}
	// And it left the day unsigned.
	if sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", ""); sheet.Sheet.Confirmation != nil {
		t.Fatalf("the refused confirmation was recorded anyway: %+v", sheet.Sheet.Confirmation)
	}

	// A reader who sees the whole day signs it off.
	whole := readSheetAs(t, fixture.handler, fixture.sheet, "admin", "")
	if !whole.FullyVisible {
		t.Errorf("an unrestricted reader is told the day is only part of itself")
	}
	code, raw = send(fixture.handler, asSubject(http.MethodPost,
		"/api/v1/judgement-sheets/"+fixture.sheet+"/confirm", "admin", "",
		confirmBody(t, whole.Sheet.GeneratedAt, "전체 확인")))
	if code != http.StatusOK {
		t.Fatalf("confirming the whole day -> %d: %s", code, raw)
	}
	if sheet := readSheetAs(t, fixture.handler, fixture.sheet, "admin", ""); sheet.Sheet.Confirmation == nil {
		t.Fatal("the day was not signed off")
	}
}

// newFailedDayFixture is a site whose metric history is not answering, with the
// day it could not judge already on record as a failure.
func newFailedDayFixture(t *testing.T) (http.Handler, string) {
	t.Helper()
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode})
	broken := func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error) {
		return nil, errors.New("dial tcp 10.0.0.11:5432: connect: connection refused")
	}
	server := New(memory, "test-token", "").WithSiteTimezone(seoul).WithPeriodMetrics(broken).WithJudgementSheets(database.Sheets())
	handler := server.Handler()
	date := server.judgementDateAt(time.Now().UTC())
	if code, _, raw := postSheet(t, handler, date); code != http.StatusBadGateway {
		t.Fatalf("judging an unreadable day -> %d, want 502: %s", code, raw)
	}
	return handler, date
}

// A day that could not be judged holds no judgement to stand behind. Signing
// it off would make it immutable, and the day could never be judged again.
func TestAFailedDayCannotBeConfirmed(t *testing.T) {
	handler, date := newFailedDayFixture(t)
	failed := readSheetAs(t, handler, date, "admin", "").Sheet
	code, raw := confirmSheet(handler, date, confirmBody(t, failed.GeneratedAt, "ok"))
	if code != http.StatusConflict || !strings.Contains(raw, "sheet_failed_not_confirmable") {
		t.Fatalf("confirming a failed day -> %d: %s", code, raw)
	}
	// Refused, so the day can still be judged once the history answers again.
	sheet := readSheetAs(t, handler, date, "admin", "")
	if sheet.Sheet.Confirmation != nil {
		t.Fatalf("the failed day was signed off anyway: %+v", sheet.Sheet.Confirmation)
	}
	if sheet.Sheet.Status != domain.SheetFailed {
		t.Fatalf("the day reads %q, want it still marked failed", sheet.Sheet.Status)
	}
}

// The error behind a failed day names hosts and ports, and every reader with
// metrics:read sees a failed sheet. The sheet says which kind of failure it
// was; the error stays in the server's log.
func TestAFailedDayReportsAClassNotTheError(t *testing.T) {
	handler, date := newFailedDayFixture(t)
	sheet := readSheetAs(t, handler, date, "admin", "").Sheet
	if sheet.Status != domain.SheetFailed {
		t.Fatalf("the day reads %q, want failed", sheet.Status)
	}
	// The wording is what a reader is shown, so it is asserted as such: the
	// console keeps a Korean entry for exactly this line.
	if sheet.FailureReason != "the metric history could not be read" {
		t.Errorf("the failed day reads %q, want the class of the failure", sheet.FailureReason)
	}
	if strings.Contains(sheet.FailureReason, "10.0.0.11") || strings.Contains(sheet.FailureReason, "connection refused") {
		t.Errorf("the failed day repeats the error it was given: %q", sheet.FailureReason)
	}
}

// A mistyped day is the request being wrong, not the sheets being unreadable.
// Reaching the database with it answers 502, which reads as an outage.
func TestJudgementSheetsRefuseAMistypedDate(t *testing.T) {
	fixture := newJudgementFixture(t)
	for _, date := range []string{"2026-13-40", "abc", "2026-02-30", "2026-12-23T09:00"} {
		if code, _, raw := getSheet(t, fixture.handler, date, ""); code != http.StatusBadRequest || !strings.Contains(raw, "invalid_date") {
			t.Errorf("reading %q -> %d: %s", date, code, raw)
		}
		code, raw := send(fixture.handler, asSubject(http.MethodPost,
			"/api/v1/judgement-sheets/"+date+"/confirm", "admin", "", `{"note":"ok"}`))
		if code != http.StatusBadRequest || !strings.Contains(raw, "invalid_date") {
			t.Errorf("confirming %q -> %d: %s", date, code, raw)
		}
	}
}
