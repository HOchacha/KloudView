package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Nobody has to ask for yesterday's sheet. The server judges the day shortly
// after the inspection period ends, and a day it missed while it was down is
// judged when it comes back.
func TestTheServerJudgesAMissedDayWithoutBeingAsked(t *testing.T) {
	fixture := newJudgementFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go fixture.server.BuildJudgementSheets(ctx, 10*time.Millisecond)

	var sheet domain.JudgementSheet
	for deadline := time.Now().Add(20 * time.Second); sheet.Date == ""; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the server never judged %s on its own", fixture.sheet)
		}
		_, sheet, _ = getSheet(t, fixture.handler, fixture.sheet, "")
	}
	if sheet.Status != domain.SheetGenerated || len(sheet.Rows) == 0 {
		t.Fatalf("the sheet the server built reads %+v", sheet)
	}
	wantVerdict(t, sheetFind(t, sheet, "hv-01", "cpu-high"), domain.VerdictAbnormal, domain.ReasonOverThreshold)

	// The day before it is judged too, and in order, so the day after can see
	// that collection failed on both.
	_, previous, raw := getSheet(t, fixture.handler, fixture.previous, "")
	if previous.Date != fixture.previous {
		t.Fatalf("the day before was not judged: %s", raw)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, sheet, _ = getSheet(t, fixture.handler, fixture.sheet, "")
		if row := sheetFind(t, sheet, "node-02", domain.CollectionCheck); row.CollectionFailedBefore {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the chain never reached the day before: %+v", sheetFind(t, sheet, "node-02", domain.CollectionCheck))
		}
	}
}

// A sheet the person on duty signed off is the record of that day. The job
// runs on, finds the day judged, and leaves it exactly as it was.
func TestTheJobLeavesAConfirmedDayAlone(t *testing.T) {
	fixture := newJudgementFixture(t)
	now := time.Now().UTC()
	code, judged, raw := postSheet(t, fixture.handler, fixture.sheet)
	if code != http.StatusCreated {
		t.Fatalf("generating -> %d: %s", code, raw)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/judgement-sheets/"+fixture.sheet+"/confirm",
		strings.NewReader(confirmBody(t, judged.GeneratedAt, "ok")))
	authorize(request)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("confirming -> %d: %s", recorder.Code, recorder.Body.String())
	}
	_, before, _ := getSheet(t, fixture.handler, fixture.sheet, "")

	// A pass of the job, with every day in the window to judge.
	fixture.server.buildMissingSheets(context.Background(), now)

	_, after, _ := getSheet(t, fixture.handler, fixture.sheet, "")
	if after.Confirmation == nil || after.GeneratedAt != before.GeneratedAt {
		t.Errorf("the job rewrote a confirmed sheet: %+v then %+v", before.Confirmation, after.Confirmation)
	}
	if len(after.Rows) != len(before.Rows) {
		t.Errorf("the confirmed sheet has %d rows, had %d", len(after.Rows), len(before.Rows))
	}
}
