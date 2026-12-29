package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A recovery is judged on what the node says after the action, never before it.
// Everything below drives the real routes: the agent reports as an agent, the
// engine reads what the store holds, and the only clock either side compares is
// the server's own.

// beat is one heartbeat from the node's agent, as the agent reads the answer.
type nodeBeat struct {
	FactsToken       string `json:"factsToken"`
	CollectInventory bool   `json:"collectInventory"`
}

// agentCall sends one request as the node's agent. The credential derived from
// the agent id is what an agent presents on a server with no credential key,
// which is how the engine fixture is built.
func (f *engineFixture) agentCall(method, path, body, token string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+f.server.agentCredential("agent-01"))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("X-KloudView-Facts-Token", token)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

// beat heartbeats as the node's agent and answers with what the server told it.
func (f *engineFixture) beat() nodeBeat {
	f.t.Helper()
	recorder := f.agentCall(http.MethodPost, "/api/v1/agents/agent-01/heartbeat",
		`{"nodeId":"`+engineNode+`","hostname":"`+engineNode+`","version":"0.1.0","protocolVersion":"1","capabilities":["inventory","metrics","services","runbook","runbook_safe"]}`, "")
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("heartbeat -> %d %s", recorder.Code, recorder.Body.String())
	}
	var answer nodeBeat
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		f.t.Fatal(err)
	}
	return answer
}

// stepOf reads one step of a run as the console is given it, so a test asserts
// the record on the wire rather than a Go field.
func (f *engineFixture) stepOf(runID string, index int) map[string]any {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+runID, "alice", "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("reading %s -> %d: %s", runID, code, raw)
	}
	var body struct {
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		f.t.Fatal(err)
	}
	if index >= len(body.Steps) {
		f.t.Fatalf("the run has %d steps", len(body.Steps))
	}
	return body.Steps[index]
}

// waitingForReading is what the step tells the console while it waits.
func (f *engineFixture) waitingForReading(runID string, index int) bool {
	f.t.Helper()
	waiting, _ := f.stepOf(runID, index)["waitingForNewReading"].(bool)
	return waiting
}

// reportServices posts an inventory listing one unit, under the facts token the
// agent held when it collected it.
func (f *engineFixture) reportServices(token, unit, active string) {
	f.t.Helper()
	body := fmt.Sprintf(`{"hostname":%q,"services":[{"name":%q,"load":"loaded","active":%q,"sub":"running","kind":"unit"}]}`,
		engineNode, unit, active)
	if recorder := f.agentCall(http.MethodPost, "/api/v1/agents/agent-01/inventory", body, token); recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory -> %d %s", recorder.Code, recorder.Body.String())
	}
}

// reportMetric posts one metric sample, timestamped by the node's own clock,
// under the facts token the agent held when it took the reading.
func (f *engineFixture) reportMetric(token string, at time.Time, body string) {
	f.t.Helper()
	payload := fmt.Sprintf(`{"resourceId":%q,"timestamp":%q,%s}`, engineNode, at.UTC().Format(time.RFC3339Nano), body)
	if recorder := f.agentCall(http.MethodPost, "/api/v1/agents/agent-01/metrics", payload, token); recorder.Code != http.StatusAccepted {
		f.t.Fatalf("metrics -> %d %s", recorder.Code, recorder.Body.String())
	}
}

// restartThen is a procedure that restarts a unit and then checks it, which is
// the shape every recovery has.
func (f *engineFixture) restartThen(check string) string {
	f.t.Helper()
	return f.procedure("high",
		`{"name":"Restart it","operation":"service.restart","parameters":{"service":"sshd"}}`,
		check)
}

const checkActive = `{"name":"Confirm it is up","kind":"verify","condition":{"fact":"service_state","unit":"sshd","expect":"active"}}`

// ---- a check after an action reads only what was collected after it ----

// The reading that mattered was taken before the restart. The engine must not
// answer "recovered" from it: the state it describes is the state the restart
// was meant to change.
func TestACheckDoesNotPassOnAReadingTakenBeforeTheAction(t *testing.T) {
	f := newEngineFixture(t)
	token := f.beat().FactsToken
	f.reportServices(token, "sshd.service", "active")

	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")

	after := f.read(run.ID)
	if after.Status == domain.RunSucceeded {
		t.Fatalf("the engine reported a recovery from a reading taken before the restart: step %s, evidence %q",
			after.Steps[1].Status, after.Steps[1].Evidence)
	}
	if after.Steps[1].Status != domain.RunStepRunning || !f.waitingForReading(run.ID, 1) {
		t.Fatalf("the check is %s (waiting for a new reading: %v), want it waiting for one",
			after.Steps[1].Status, f.waitingForReading(run.ID, 1))
	}
	if !strings.Contains(after.Steps[1].Evidence, "after") {
		t.Errorf("the record does not say what it is waiting for: %q", after.Steps[1].Evidence)
	}
}

// The same check passes the moment the node reports a reading it took after the
// restart, and not before.
func TestACheckPassesOnTheFirstReadingTakenAfterTheAction(t *testing.T) {
	f := newEngineFixture(t)
	f.reportServices(f.beat().FactsToken, "sshd.service", "active")
	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")

	// A reading collected after the action: a fresh token, then the report.
	f.reportServices(f.beat().FactsToken, "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)

	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepSucceeded || after.Status != domain.RunSucceeded {
		t.Fatalf("a check on a reading taken after the restart left step %s and run %s: %q",
			after.Steps[1].Status, after.Status, after.Steps[1].Evidence)
	}
}

// A reading the node began collecting before the action finished, and sent
// afterwards, is not a reading from after the action however late it arrives.
func TestAReadingCollectedDuringTheActionIsNotAReadingFromAfterIt(t *testing.T) {
	f := newEngineFixture(t)
	// The token the agent is holding while the action runs.
	during := f.beat().FactsToken
	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")
	// Collected under that token, so collected before the action finished, and
	// posted now, so it arrives after it.
	f.reportServices(during, "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)

	if after := f.read(run.ID); after.Status == domain.RunSucceeded {
		t.Fatalf("a reading collected during the action passed the check: %q", after.Steps[1].Evidence)
	}
	// And the next reading, collected after it, settles the check.
	f.reportServices(f.beat().FactsToken, "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)
	if after := f.read(run.ID); after.Status != domain.RunSucceeded {
		t.Fatalf("the reading taken after the action left the run %s: %q", after.Status, after.Steps[1].Evidence)
	}
}

// An inventory carrying no token at all proves nothing about when it was
// collected, which is what every agent built before this contract sends.
func TestAReadingWithNoTokenProvesNothingAboutWhenItWasCollected(t *testing.T) {
	f := newEngineFixture(t)
	f.reportServices("", "sshd.service", "active")
	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")
	// A second untagged reading, arriving after the action and saying the same
	// thing. Arriving late is not the same as having been collected late.
	f.reportServices("", "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)

	if after := f.read(run.ID); after.Status == domain.RunSucceeded {
		t.Fatalf("an untagged reading passed the check: %q", after.Steps[1].Evidence)
	}
}

// Nobody's reading ever arrives. The check waits out its own time limit and
// then does what the step says it does, which is hand the node to a person. It
// neither fails at once nor passes.
func TestACheckWithNoReadingWaitsOutItsLimitAndThenHandsOver(t *testing.T) {
	f := newEngineFixture(t)
	f.reportServices(f.beat().FactsToken, "sshd.service", "active")
	run := f.start(f.restartThen(`{"name":"Confirm it is up","kind":"verify","timeoutSeconds":1,`+
		`"condition":{"fact":"service_state","unit":"sshd","expect":"active"}}`), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")

	waiting := f.read(run.ID)
	if waiting.Steps[1].Status == domain.RunStepFailed {
		t.Fatalf("the check failed at once instead of waiting: %q", waiting.Steps[1].Error)
	}
	if waiting.Status != domain.RunWaiting {
		t.Fatalf("the run is %s while the check waits, want %s", waiting.Status, domain.RunWaiting)
	}

	time.Sleep(1100 * time.Millisecond)
	f.server.advanceRun(t.Context(), run.ID)
	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepFailed || after.Status != domain.RunNeedsPerson {
		t.Fatalf("after its limit the check is %s and the run %s, want %s and %s",
			after.Steps[1].Status, after.Status, domain.RunStepFailed, domain.RunNeedsPerson)
	}
	if f.waitingForReading(run.ID, 1) {
		t.Errorf("a check that has given up still says it is waiting for a reading")
	}
}

// A reading that is fresh enough but says the service is not up fails the check
// at once. Waiting is only ever for a reading nobody has taken yet.
func TestACheckThatReadsFalseOnAFreshReadingFailsAtOnce(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")
	f.reportServices(f.beat().FactsToken, "sshd.service", "failed")
	f.server.advanceRun(t.Context(), run.ID)

	after := f.read(run.ID)
	if after.Steps[1].Status != domain.RunStepFailed || after.Status != domain.RunNeedsPerson {
		t.Fatalf("a check that read false left step %s and run %s", after.Steps[1].Status, after.Status)
	}
}

// ---- the node's clock does not decide anything ----

// A node whose clock is minutes behind the server's, and one whose clock is
// minutes ahead, are judged by exactly the same rule: whether the reading was
// collected after the action, which the token settles and no clock does.
func TestTheNodesClockDoesNotDecideWhetherAReadingIsFresh(t *testing.T) {
	check := `{"name":"Load has settled","kind":"verify","condition":{"fact":"metric_threshold","metric":"cpu","compare":"below","threshold":90}}`
	for _, offset := range []time.Duration{-4 * time.Minute, 4 * time.Minute} {
		t.Run(offset.String(), func(t *testing.T) {
			f := newEngineFixture(t)
			stale := f.beat().FactsToken
			run := f.start(f.restartThen(check), "alice")
			f.answer(run, 0, "succeeded", "Active: active (running)", "")

			// Taken before the action, stamped by a clock that disagrees with
			// the server's. Neither the stamp nor the arrival makes it fresh.
			f.reportMetric(stale, time.Now().UTC().Add(offset), `"cpu":5,"memory":5,"disk":5`)
			f.server.advanceRun(t.Context(), run.ID)
			if after := f.read(run.ID); after.Status == domain.RunSucceeded {
				t.Fatalf("a reading from a skewed clock passed the check: %q", after.Steps[1].Evidence)
			}

			// Taken after the action, by the same disagreeing clock.
			f.reportMetric(f.beat().FactsToken, time.Now().UTC().Add(offset), `"cpu":5,"memory":5,"disk":5`)
			f.server.advanceRun(t.Context(), run.ID)
			if after := f.read(run.ID); after.Status != domain.RunSucceeded {
				t.Fatalf("a reading taken after the action left the run %s: %q", after.Status, after.Steps[1].Evidence)
			}
		})
	}
}

// A reading stamped in the future beyond the tolerance the engine names is a
// reading nobody can place in time. It is unknown, not true and not false.
//
// A sample loaded from the history after a restart is the one reading whose
// only time is the node's own stamp: the server did not take it in itself, so
// it has no note of when it arrived. That is the reading this rule is for.
func TestAReadingDatedInTheFutureIsUnknown(t *testing.T) {
	f := newEngineFixture(t)
	// Four minutes ahead, which is inside the window a sample is accepted in
	// and far outside anything a recovery could call "now".
	f.memory.AddMetric(domain.MetricSample{ResourceID: engineNode, Timestamp: time.Now().UTC().Add(4 * time.Minute), CPU: 5})
	id := f.procedure("low", `{"name":"Load has settled","kind":"verify","condition":{"fact":"metric_threshold","metric":"cpu","compare":"below","threshold":90}}`)
	run := f.start(id, "alice")

	after := f.read(run.ID)
	if after.Steps[0].Status != domain.RunStepFailed || after.Status != domain.RunNeedsPerson {
		t.Fatalf("a reading from the future left step %s and run %s", after.Steps[0].Status, after.Status)
	}
	if !strings.Contains(after.Steps[0].Evidence, "future") {
		t.Errorf("the record does not say the reading is dated in the future: %q", after.Steps[0].Evidence)
	}
}

// ---- a reading the node did not send is not a reading of zero ----

// cpu, memory and disk have a field each, and a field nobody sent holds Go's
// zero, which is a real reading. The engine reads what was not sent as unknown.
func TestAMetricTheNodeDidNotSendIsUnknownRatherThanZero(t *testing.T) {
	f := newEngineFixture(t)
	// A report carrying only memory. Read as zero, cpu would be below every
	// threshold a procedure could name.
	f.reportMetric(f.beat().FactsToken, time.Now().UTC(), `"memory":40`)
	id := f.procedure("low", `{"name":"Load has settled","kind":"verify","condition":{"fact":"metric_threshold","metric":"cpu","compare":"below","threshold":90}}`)
	run := f.start(id, "alice")

	after := f.read(run.ID)
	if after.Steps[0].Status == domain.RunStepSucceeded {
		t.Fatalf("a cpu reading nobody sent passed as zero: %q", after.Steps[0].Evidence)
	}
	if !strings.Contains(after.Steps[0].Evidence, "no reading") {
		t.Errorf("the record does not say the reading is missing: %q", after.Steps[0].Evidence)
	}
	// The same report settles a condition on the reading it did carry. The node
	// is let go first: one node carries out one procedure at a time.
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/stop", "alice", "", `{"reason":"done with it"}`)); code != http.StatusOK {
		t.Fatalf("stopping -> %d %s", code, raw)
	}
	memory := f.procedure("low", `{"name":"Memory has settled","kind":"verify","condition":{"fact":"metric_threshold","metric":"memory","compare":"below","threshold":90}}`)
	if got := f.read(f.start(memory, "alice").ID); got.Status != domain.RunSucceeded {
		t.Fatalf("a condition on the reading the node did send is %s: %q", got.Status, got.Steps[0].Evidence)
	}
}

// ---- asking for the reading rather than waiting out the cadence ----

// A node sends its inventory every five minutes, which is no use to a recovery.
// The server asks for one as soon as an action has touched the host, and stops
// asking once it has a reading from after it.
func TestTheServerAsksTheNodeForAReadingAfterAnAction(t *testing.T) {
	f := newEngineFixture(t)
	stale := f.beat().FactsToken
	f.reportServices(stale, "sshd.service", "active")
	if f.beat().CollectInventory {
		t.Fatalf("the server asked for an inventory with no procedure under way")
	}
	run := f.start(f.restartThen(checkActive), "alice")
	f.answer(run, 0, "succeeded", "Active: active (running)", "")

	asked := f.beat()
	if !asked.CollectInventory {
		t.Fatalf("the server did not ask the node for a reading after the action")
	}
	// A reading that was already on its way when the action finished does not
	// answer the ask: it describes the host before the action, and a node that
	// stops being asked after sending one waits out the five-minute cadence
	// for the reading the recovery is actually waiting on.
	f.reportServices(stale, "sshd.service", "active")
	if !f.beat().CollectInventory {
		t.Fatalf("a reading collected before the action stopped the server asking for one after it")
	}
	f.reportServices(asked.FactsToken, "sshd.service", "active")
	f.server.advanceRun(t.Context(), run.ID)
	if f.beat().CollectInventory {
		t.Errorf("the server is still asking for a reading it already has")
	}
}

// ---- what a person is told before anything runs ----

// The dry run says which checks wait for a reading taken after the step before
// them, because the wait is time the operator is spending.
func TestTheDryRunSaysAChecksWaitsForANewReading(t *testing.T) {
	f := newEngineFixture(t)
	id := f.restartThen(checkActive)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/plan", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q]}`, id, engineNode)))
	if code != http.StatusOK {
		t.Fatalf("the dry run -> %d %s", code, raw)
	}
	var plan struct {
		Steps []struct {
			Name               string `json:"name"`
			Checks             string `json:"checks"`
			WaitsForNewReading bool   `json:"waitsForNewReading"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("the dry run shows %d steps", len(plan.Steps))
	}
	if !plan.Steps[1].WaitsForNewReading {
		t.Errorf("the dry run does not say the check waits for a new reading: %+v", plan.Steps[1])
	}
	if plan.Steps[0].WaitsForNewReading {
		t.Errorf("the dry run says an action waits for a reading: %+v", plan.Steps[0])
	}
}

// ---- both sides of the contract ----

// An agent that does not report that it records a step before it runs it, and
// tags what it collects, cannot be asked to carry out a procedure. It is
// refused before anything starts and the host is named, rather than part way
// through a recovery.
func TestARunIsRefusedOnAnAgentThatPredatesTheContract(t *testing.T) {
	f := newEngineFixture(t, "inventory", "metrics", "services", domain.RunbookCapability)
	id := f.procedure("low", stepStatus)
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"the gateway is down"}`, id, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("starting a run on an agent that predates the contract -> %d %s", code, raw)
	}
	if !strings.Contains(raw, engineNode) {
		t.Errorf("the refusal does not name the host: %s", raw)
	}
}
