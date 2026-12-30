package api

import (
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A notify step inside a failover procedure resolves the routes a person named
// and sends nothing to any of them. It used to record "told 3 of 3 routes" and
// a decision of "notified", so the record of a real failover said three sets of
// people had been told a bank's core system had moved sites. Nothing in this
// package had a test for a notify step at all, which is how that survived.
func TestANotifyStepSaysItCheckedTheRoutesAndNotThatItToldAnybody(t *testing.T) {
	f := newWebhookFixture(t)
	now := time.Now().UTC()
	declared := domain.RunbookStep{
		Kind: domain.RunStepNotify, Name: "Tell the duty team",
		NotifyRouteIDs: []string{"route-01", "route-gone"},
		NotifyMessage:  "the ledger has moved to Busan",
	}
	run := &domain.RunbookRun{
		ID: "run-notify", Status: domain.RunRunning,
		Procedure: []domain.RunbookStep{declared},
		Steps:     []domain.RunbookRunStep{{Index: 0, Name: declared.Name, Kind: domain.RunStepNotify}},
	}
	f.server.sendNotify(run, &run.Steps[0], declared, now)
	step := run.Steps[0]

	if strings.Contains(step.Evidence, "told") || strings.Contains(step.Decision, "notified") {
		t.Errorf("the step claims somebody was told: evidence %q, decision %q", step.Evidence, step.Decision)
	}
	for _, want := range []string{"1 of 2 routes exist", "sends nothing", "1 no longer exist"} {
		if !strings.Contains(step.Evidence, want) {
			t.Errorf("the step does not say %q: %q", want, step.Evidence)
		}
	}
	// The message a procedure author wrote is read by nothing, so the step says
	// so rather than leaving them to believe it went out.
	if !strings.Contains(step.Evidence, "not sent anywhere") {
		t.Errorf("the step does not say the message goes nowhere: %q", step.Evidence)
	}
	// And this is why the wording matters: the route and its channel are real,
	// the webhook is listening, and nothing arrives at it.
	if bodies := f.delivered(300 * time.Millisecond); len(bodies) > 0 {
		t.Errorf("a notify step delivered something after all, so the wording is now the wrong fix: %q", bodies)
	}
}
