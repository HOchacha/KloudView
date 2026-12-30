package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

func aFenceAttempt(id, action string, at time.Time) domain.FenceAttempt {
	return domain.FenceAttempt{ID: id, NodeID: "node-01", Action: action, Outcome: domain.FenceUnknown,
		RequestedBy: "alice", Reason: "node-01 does not answer", StartedAt: at, FinishedAt: at}
}

// The case the table is for: this server recorded that a cut was going out and
// stopped before it recorded anything else. Another server on the same
// database reads an attempt that may have been carried out.
func TestACutWithNoOutcomeReadsAsSentAfterARestart(t *testing.T) {
	ctx, url := context.Background(), pgtest.Fresh(t)
	before, err := OpenPostgres(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	attempt := aFenceAttempt("fence-1", domain.PowerActionOff, at)
	attempt.FinishedAt, attempt.StepKey = time.Time{}, "step-key"
	if err := before.FenceAttempts().SaveFenceAttempt(ctx, attempt.Sending(at)); err != nil {
		t.Fatal(err)
	}
	before.Close()

	after, err := OpenPostgres(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(after.Close)
	held, found, err := after.FenceAttempts().FenceAttemptForStep(ctx, "step-key")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if held.Outcome != domain.FenceUnknown || held.SentAt.IsZero() || !held.FinishedAt.IsZero() {
		t.Fatalf("a cut nobody heard the answer to reads as %+v", held)
	}
	if words := strings.Join(held.Unproven, " "); !strings.Contains(words, "may have carried it out") {
		t.Fatalf("it does not say the controller may have acted: %q", words)
	}
}

func TestAnOutcomeReplacesTheRecordOfTheRequestAndAStepHasOneAttempt(t *testing.T) {
	ctx := context.Background()
	database, err := OpenPostgres(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	for name, attempts := range map[string]interface {
		SaveFenceAttempt(context.Context, domain.FenceAttempt) error
		FenceAttempts(context.Context, string) ([]domain.FenceAttempt, error)
	}{"postgres": database.FenceAttempts(), "memory": NewMemoryFenceAttempts()} {
		t.Run(name, func(t *testing.T) {
			at := time.Now().UTC()
			attempt := aFenceAttempt("fence-1", domain.PowerActionOff, at)
			attempt.StepKey = "step-key"
			if err := attempts.SaveFenceAttempt(ctx, attempt.Sending(at)); err != nil {
				t.Fatal(err)
			}
			attempt.Outcome = domain.FenceProven
			if err := attempts.SaveFenceAttempt(ctx, attempt); err != nil {
				t.Fatal(err)
			}
			second := aFenceAttempt("fence-2", domain.PowerActionOff, at)
			second.StepKey = "step-key"
			if err := attempts.SaveFenceAttempt(ctx, second); !errors.Is(err, ErrFenceAttemptExists) {
				t.Fatalf("one step made a second attempt: %v", err)
			}
			held, err := attempts.FenceAttempts(ctx, "node-01")
			if err != nil || len(held) != 1 || held[0].Outcome != domain.FenceProven {
				t.Fatalf("held %+v err=%v", held, err)
			}
		})
	}
}

// The history is bounded, and three things outlive the bound: what a run refers
// to, the newest reading, and the newest of the rest.
func TestOldAttemptsAreDroppedAndTheOnesSomebodyNeedsAreNot(t *testing.T) {
	ctx := context.Background()
	database, err := OpenPostgres(ctx, pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	start := time.Now().UTC().Add(-time.Hour)
	run := domain.RunbookRun{ID: "run-1", RunbookID: "rb-1", RunbookName: "Recover", Status: domain.RunSucceeded,
		TargetIDs: []string{"node-01"}, RequestedBy: "alice", Reason: "x", CreatedAt: start, UpdatedAt: start,
		Procedure: []domain.RunbookStep{{Name: "Cut", Kind: domain.RunStepServer, Operation: domain.ServerStepPowerFence}},
		Steps:     []domain.RunbookRunStep{{Name: "Cut", Kind: domain.RunStepServer, Status: domain.RunStepSucceeded, IdempotencyKey: "k"}}}
	if err := database.Runs().CreateRun(ctx, run, nil, nil); err != nil {
		t.Fatal(err)
	}
	attempts := database.FenceAttempts()
	save := func(attempt domain.FenceAttempt) {
		t.Helper()
		if err := attempts.SaveFenceAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
	}
	ofRun := aFenceAttempt("fence-of-run", domain.PowerActionOff, start)
	ofRun.RunID = run.ID
	save(ofRun)
	invented := aFenceAttempt("fence-invented-run", domain.PowerActionOff, start)
	invented.RunID = "run-nobody-made"
	save(invented)
	save(aFenceAttempt("read-old", domain.PowerActionRead, start))
	save(aFenceAttempt("read-new", domain.PowerActionRead, start.Add(time.Second)))
	save(aFenceAttempt("on-only", domain.PowerActionOn, start.Add(time.Second)))
	for index := range 30 {
		save(aFenceAttempt(fmt.Sprintf("off-%02d", index), domain.PowerActionOff, start.Add(time.Duration(index+2)*time.Second)))
	}
	if err := attempts.PruneFenceAttempts(ctx, "node-01"); err != nil {
		t.Fatal(err)
	}
	held, err := attempts.FenceAttempts(ctx, "node-01")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, attempt := range held {
		ids = append(ids, attempt.ID)
	}
	for _, want := range []string{"off-29", "off-10", "fence-of-run", "read-new", "on-only"} {
		if !slices.Contains(ids, want) {
			t.Errorf("%s was dropped: %v", want, ids)
		}
	}
	for _, gone := range []string{"off-09", "read-old", "fence-invented-run"} {
		if slices.Contains(ids, gone) {
			t.Errorf("%s was kept: %v", gone, ids)
		}
	}
	if ids[0] != "off-29" {
		t.Errorf("the newest is not first: %v", ids)
	}
}
