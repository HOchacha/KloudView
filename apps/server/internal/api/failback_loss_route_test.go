package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The way home, from the plan to the record. Every one of them has to give the
// figure of the copy the group is coming home to.
func TestTheWayHomeCarriesOneLossFigureFromThePlanToTheRecord(t *testing.T) {
	f := newDRFixture(t)
	f.wayHome()
	age := int64(41_000)
	f.putReportFor(drPrimaryNode, "agent-pri", f.standbyReport(&age, true))
	f.servingFromBusan(9_000_000)
	is41 := func(where string, loss domain.ExpectedLoss) {
		t.Helper()
		if !loss.Known || loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 41 || loss.Side != domain.LossSideOriginal {
			t.Fatalf("%s: %+v", where, loss)
		}
	}
	is41("the plan", f.plan(drDeclarer, domain.PlanFailback).Loss)

	declared := f.declareAs(drDeclarer, domain.EventComeHome, false)
	is41("the declaration", declared.Loss)
	if got := f.approveAs(drApprover, declared.ID, `{"why":"I agree","acknowledgedLossSeconds":-1}`); got.Code != http.StatusConflict {
		t.Fatalf("approving a loss that is known as one that is not = %d %s", got.Code, got.Body.String())
	}
	approved := f.approved(declared)
	started := f.startAs(drApprover, approved.ID, domain.PlanFailback, "")
	if started.Code != http.StatusCreated {
		t.Fatalf("starting it = %d %s", started.Code, started.Body.String())
	}
	run := f.liveRun(decodeRunView(t, started.Body.Bytes()).ID)

	ctx, now := context.Background(), time.Now().UTC()
	step := func(operation string) *domain.RunbookRunStep {
		for index := range run.Procedure {
			if run.Procedure[index].Operation == operation {
				return &run.Steps[index]
			}
		}
		t.Fatalf("no %s step", operation)
		return nil
	}
	recheck := step(domain.ServerStepEvidenceRecheck)
	f.server.evidenceRecheckStep(ctx, &run, recheck, now)
	if recheck.Status != domain.RunStepSucceeded {
		t.Fatalf("the evidence reads as moved: %s", recheck.Error)
	}
	position := step(domain.ServerStepStandbyPosition)
	f.server.standbyPositionStep(ctx, &run, position, run.Procedure[position.Index], now)
	if position.Status != domain.RunStepSucceeded || position.BehindSeconds == nil || *position.BehindSeconds != 41 {
		t.Fatalf("the step: %+v", position)
	}
	saysAll(t, "the step", position.Evidence, "the original side", "9000000 bytes")

	stored := f.stored(approved.ID)
	record := domain.BuildFailoverRecord(domain.RecordInput{Run: run, Declaration: &stored, Group: f.group, Kind: run.Kind, Now: now})
	is41("the record", record.Loss)
	if record.MeasuredLoss == nil || *record.MeasuredLoss != 41 {
		t.Fatalf("the record's own figure: %v, %s", record.MeasuredLoss, record.MeasuredLossWords)
	}
	// A copy further behind than the objective stops the step and asks a
	// person. The figure it stopped on is still the figure.
	position.Status = domain.RunStepUnknown
	record = domain.BuildFailoverRecord(domain.RecordInput{Run: run, Declaration: &stored, Group: f.group, Kind: run.Kind, Now: now})
	if record.MeasuredLoss == nil || *record.MeasuredLoss != 41 {
		t.Fatalf("a figure the step read is not on the record: %s", record.MeasuredLossWords)
	}
}

// The side being left has said nothing, so the approver is asked to accept that
// nobody knows, and the step before the promote asks a person.
func TestAWayHomeNobodyCanMeasureIsNotKnownAndNotNought(t *testing.T) {
	f := newDRFixture(t)
	f.wayHome()
	f.standbyBehind(0)
	declared := f.declareAs(drDeclarer, domain.EventComeHome, false)
	if declared.Loss.Known {
		t.Fatalf("no host reports the primary being left, and the loss reads %+v", declared.Loss)
	}
	if got := f.approveAs(drApprover, declared.ID, `{"why":"I agree","acknowledgedLossSeconds":0}`); got.Code != http.StatusConflict {
		t.Fatalf("an unknown loss approved as none = %d %s", got.Code, got.Body.String())
	}
}
