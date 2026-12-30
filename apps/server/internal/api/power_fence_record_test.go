package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// restart is this server stopped and started again: everything it held in
// memory about attempts is gone and what the database holds is not.
func (f *serverStepFixture) restart() {
	f.t.Helper()
	old := f.server
	f.server = NewWithAccess(f.memory, old.access, "test-token", "").
		WithRunbookRuns(f.database.Runs()).WithFenceAttempts(f.database.FenceAttempts())
	f.server.outbound, f.server.fenceSettle, f.server.credentials = old.outbound, old.fenceSettle, old.credentials
	f.handler = f.server.Handler()
}

func (f *serverStepFixture) attempts() []domain.FenceAttempt {
	f.t.Helper()
	attempts, err := f.database.FenceAttempts().FenceAttempts(context.Background(), engineNode)
	if err != nil {
		f.t.Fatal(err)
	}
	return attempts
}

func (f *serverStepFixture) power(path string) (int, string) {
	f.t.Helper()
	return send(f.handler, asSubject(http.MethodPost, "/api/v1/power-controllers/"+engineNode+"/"+path, "alice", "",
		`{"reason":"node-01 does not answer"}`))
}

// losesSaves is a store that stops taking writes after a number of them, which
// is a database going away part way through a fence.
type losesSaves struct {
	fenceAttemptStore
	left int
}

func (l *losesSaves) SaveFenceAttempt(ctx context.Context, attempt domain.FenceAttempt) error {
	if l.left == 0 {
		return errors.New("the connection was closed")
	}
	l.left--
	return l.fenceAttemptStore.SaveFenceAttempt(ctx, attempt)
}

func TestAControllerIsStillProvenAfterARestart(t *testing.T) {
	f := newServerStepFixture(t)
	if code, raw := f.power("check"); code != http.StatusOK {
		t.Fatalf("check = %d %s", code, raw)
	}
	f.restart()
	if standing := f.server.controllerStanding(context.Background(), engineNode); !standing.Proven {
		t.Fatalf("a controller proven before the restart reads %+v", standing)
	}
}

func TestWhatACutProvedIsStillOnRecordAfterARestart(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	if code, raw := f.power("fence"); code != http.StatusOK || !strings.Contains(raw, domain.FenceProven) {
		t.Fatalf("fence = %d %s", code, raw)
	}
	f.restart()
	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/power-controllers/"+engineNode+"/attempts", "alice", "", ""))
	if !strings.Contains(raw, `"outcome":"fenced"`) {
		t.Fatalf("the restart lost the cut: %s", raw)
	}
}

// The server stops after the cut went out and before the run was saved. The
// step is still pending in the database, so it runs again, and it must settle
// from the record rather than cut a server somebody may have brought back.
func TestAStepWhoseCutWentOutBeforeARestartIsNotSentAgain(t *testing.T) {
	for _, row := range []struct {
		what, step, words string
		finish            func(*domain.FenceAttempt)
	}{
		{"nobody recorded the outcome", domain.RunStepUnknown, "may have carried it out", nil},
		{"the outcome was recorded", domain.RunStepSucceeded, "cannot write", func(attempt *domain.FenceAttempt) {
			attempt.Outcome, attempt.Proven, attempt.Unproven = domain.FenceProven, []string{"this server cannot write"}, nil
			attempt.FinishedAt = time.Now().UTC()
		}},
	} {
		t.Run(row.what, func(t *testing.T) {
			f := newServerStepFixture(t)
			f.silent(2 * time.Minute)
			run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
			stored, _, err := f.runs.Run(context.Background(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			attempt := domain.FenceAttempt{ID: "fence-before", NodeID: engineNode, RunID: run.ID, Action: domain.PowerActionOff,
				StepKey: stored.Steps[1].IdempotencyKey, RequestedBy: "alice", StartedAt: now}.Sending(now)
			if row.finish != nil {
				row.finish(&attempt)
			}
			if err := f.database.FenceAttempts().SaveFenceAttempt(context.Background(), attempt); err != nil {
				t.Fatal(err)
			}
			f.restart()
			f.approve(run.ID)
			step := f.read(run.ID).Steps[1]
			if resets := f.fake.sawResets(); len(resets) != 0 {
				t.Fatalf("the cut was sent again: %v", resets)
			}
			if step.Status != row.step || !strings.Contains(step.Evidence, row.words) {
				t.Fatalf("step = %s, evidence %q", step.Status, step.Evidence)
			}
		})
	}
}

// A cut that cannot be written down first does not go out, and the person is
// told the way that needs no database.
func TestACutThatCannotBeRecordedFirstIsNotSent(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	f.server.fenceAttempts = &losesSaves{fenceAttemptStore: f.server.fenceAttempts}
	code, raw := f.power("fence")
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("a cut nobody could account for was sent: %v", resets)
	}
	if code != http.StatusConflict {
		t.Fatalf("fence = %d %s", code, raw)
	}
	for _, want := range []string{`"outcome":"refused"`, "nothing was sent", "at the rack"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the refusal does not say %q: %s", want, raw)
		}
	}
}

// The cut went out and proved itself, and the proof could not be stored. The
// run must not promote on a proof no record holds.
func TestAProofThatCouldNotBeStoredProvesNothing(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	f.server.fenceAttempts = &losesSaves{fenceAttemptStore: f.server.fenceAttempts, left: 1}
	run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
	f.approve(run.ID)
	step := f.read(run.ID).Steps[1]
	if step.Status != domain.RunStepUnknown || !strings.Contains(step.Error, "could not be stored") {
		t.Fatalf("step = %s, error %q", step.Status, step.Error)
	}
	if held := f.attempts(); len(held) != 1 || held[0].Outcome != domain.FenceUnknown || held[0].SentAt.IsZero() {
		t.Fatalf("the record reads %+v, and a cut went out", held)
	}
}

// leavesOnceSent is a caller who goes away as soon as the request is recorded.
type leavesOnceSent struct {
	fenceAttemptStore
	leave context.CancelFunc
}

func (l leavesOnceSent) SaveFenceAttempt(ctx context.Context, attempt domain.FenceAttempt) error {
	defer l.leave()
	return l.fenceAttemptStore.SaveFenceAttempt(ctx, attempt)
}

// The outcome is kept even where the person who asked has gone. A console tab
// closed during the settle wait must not leave a cut with no outcome.
func TestTheOutcomeIsRecordedAfterTheCallerHasGone(t *testing.T) {
	f := newServerStepFixture(t)
	ctx, leave := context.WithCancel(context.Background())
	f.server.fenceAttempts = leavesOnceSent{f.server.fenceAttempts, leave}
	node, _ := f.memory.Resource(engineNode)
	controller, _ := f.memory.PowerController(engineNode)
	f.server.powerAttempt(ctx, node, controller, domain.FenceAttempt{Action: domain.PowerActionOff, RequestedBy: "alice"})
	if held := f.attempts(); len(held) != 1 || held[0].SentAt.IsZero() || held[0].FinishedAt.IsZero() {
		t.Fatalf("the outcome was lost with the caller: %+v", held)
	}
}

func TestNoLoginReachesTheAttemptsTable(t *testing.T) {
	f := newServerStepFixture(t)
	f.silent(2 * time.Minute)
	for _, unauthorised := range []bool{false, true} {
		f.fake.set(func(fake *redfishFake) { fake.unauthorised = unauthorised })
		f.power("check")
		f.power("fence")
	}
	held := f.attempts()
	if len(held) < 3 {
		t.Fatalf("%d attempts were kept", len(held))
	}
	stored := fmt.Sprintf("%s %+v", plainJSON(held), held)
	for _, secret := range []string{controllerPassword, "kloudview-fence", "bmc-seoul"} {
		if strings.Contains(stored, secret) {
			t.Errorf("the table carries %q: %s", secret, stored)
		}
	}
}

// ---- a server that came back ----

// A fence is true of the moment it was read. A run can wait an hour for a
// person after it, and somebody at the rack can switch the server back on.
func TestAServerHeardFromAfterItsFenceStopsTheWrite(t *testing.T) {
	for _, row := range []struct {
		what    string
		between func(*serverStepFixture)
		refused string
	}{
		{"it stayed silent", func(*serverStepFixture) {}, ""},
		{"its agent reported again", func(f *serverStepFixture) { f.silent(0) }, "has reported since"},
		{"KloudView has only just started", func(f *serverStepFixture) { f.server.startedAt = time.Now().UTC() }, "started again after"},
	} {
		t.Run(row.what, func(t *testing.T) {
			f := newServerStepFixture(t)
			f.server.startedAt = time.Now().UTC().Add(-time.Hour)
			f.silent(2 * time.Minute)
			run := f.start(f.procedure("high", stepApprove, stepPowerFence), "alice")
			f.approve(run.ID)
			f.server.advanceRun(t.Context(), run.ID)
			stored, _, err := f.runs.Run(t.Context(), run.ID)
			if err != nil || stored.Steps[1].Status != domain.RunStepSucceeded {
				t.Fatalf("the fence did not settle: %+v, %v", stored.Steps[1], err)
			}
			row.between(f)
			stored.TargetIDs = append(stored.TargetIDs, ownershipStandby)
			stored.Procedure[1].TargetID = engineNode
			stored.Procedure = append(stored.Procedure, domain.RunbookStep{Name: "Promote", TargetID: ownershipStandby,
				Operation: "postgres.promote", Parameters: map[string]string{"cluster": "ledger", "systemIdentifier": ledgerIdentity}})
			refusal := f.server.writeRefused(t.Context(), stored, 2)
			if (refusal == "") != (row.refused == "") || !strings.Contains(refusal, row.refused) {
				t.Fatalf("refusal = %q, want %q", refusal, row.refused)
			}
		})
	}
}
