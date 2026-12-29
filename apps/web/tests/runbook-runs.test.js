import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { readSources, scan } from "./html-scan.js";
import { loadApp } from "./app-harness.js";
import {
  FAILURE_POLICY_TEXT,
  OBSERVE_CHOICE_TEXT,
  RUN_STATUS_TEXT,
  RUN_STATUS_TONES,
  STEP_KIND_TEXT,
  STEP_MARKS,
  STEP_STATUS_TEXT,
  STEP_STATUS_TONES,
  WAITING_FOR_READING_TEXT,
  CUSTOMER_DATA_RULE,
  CUSTOMER_DATA_RULE_KOREAN,
  approveRunConfirm,
  currentStepIndex,
  customerDataBasisFact,
  procedureStartsADrill,
  observeRunConfirm,
  requestRunFields,
  runPastDeadline,
  runbookRunPage,
  runbookRunPlanView,
  runbookRunsPage,
  stopRunConfirm,
} from "../src/runbook-runs.js";

// A step as the server sends one, with only what each test cares about set.
const stepAt = (index, over = {}) => ({
  index,
  name: `Step ${index}`,
  kind: "action",
  operation: "service.status",
  status: "pending",
  evidence: "",
  error: "",
  decision: "",
  attempts: 0,
  startedAt: null,
  finishedAt: null,
  deadlineAt: null,
  approvalId: "",
  ...over,
});

// A run mid-procedure: one step done, one running, one still to come.
const runOf = (over = {}) => ({
  id: "run-1",
  runbookId: "runbook-1",
  runbookName: "Bring the payment gateway back",
  runbookVersion: 3,
  status: "running",
  cursor: 1,
  targetIds: ["node-01"],
  reason: "Payments are down",
  requestedBy: "alice",
  stoppedBy: "",
  stopReason: "",
  createdAt: "2026-12-29T01:00:00Z",
  updatedAt: "2026-12-29T01:05:00Z",
  startedAt: "2026-12-29T01:01:00Z",
  finishedAt: null,
  deadlineAt: "2026-12-29T02:00:00Z",
  steps: [
    stepAt(0, {
      name: "Check the unit",
      status: "succeeded",
      evidence: "sshd.service on node-01 is active",
      attempts: 1,
      startedAt: "2026-12-29T01:01:00Z",
      finishedAt: "2026-12-29T01:02:00Z",
    }),
    stepAt(1, { name: "Restart the unit", status: "running", onFailure: "handover" }),
    stepAt(2, { name: "Confirm it answers", kind: "verify" }),
  ],
  approval: null,
  partial: false,
  hiddenTargets: 0,
  ...over,
});

// The tone classes styles.css gives a glyph of their own. A state shown in any
// other class is colour alone, which a colourblind operator cannot read.
const GLYPH_TONES = new Set(
  [...readFileSync(new URL("../styles.css", import.meta.url), "utf8").matchAll(
    /\.([a-z-]+) > \.dot::before/g,
  )].map((m) => m[1]),
);

test("styles.css is read for the classes that carry a glyph", () => {
  for (const tone of ["ok", "warn", "critical", "unknown"])
    assert.ok(GLYPH_TONES.has(tone), `${tone} has no glyph rule`);
});

test("every run status renders a word and a glyph class, never colour alone", () => {
  for (const [status, word] of Object.entries(RUN_STATUS_TEXT)) {
    const tone = RUN_STATUS_TONES[status];
    assert.ok(GLYPH_TONES.has(tone), `run status ${status} is shown in .${tone}, which has no glyph`);
    const html = runbookRunPage(runOf({ status }), "run-1");
    assert.match(
      html,
      new RegExp(`<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`),
      `run status ${status} does not render "${word}" in .${tone}`,
    );
  }
  // A status this console has no word for is shown as the server sent it,
  // rather than as a blank cell.
  const odd = runbookRunPage(runOf({ status: "annealing<b>" }), "run-1");
  assert.match(odd, /<span class="unknown"><i class="dot"><\/i><span>annealing&lt;b&gt;<\/span><\/span>/);
});

test("every step status renders a word and a glyph class, never colour alone", () => {
  for (const [status, word] of Object.entries(STEP_STATUS_TEXT)) {
    const tone = STEP_STATUS_TONES[status];
    assert.ok(GLYPH_TONES.has(tone), `step status ${status} is shown in .${tone}, which has no glyph`);
    const run = runOf({ steps: [stepAt(0, { name: "Check the unit", status })] });
    assert.match(
      runbookRunPage(run, "run-1"),
      new RegExp(`<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`),
      `step status ${status} does not render "${word}" in .${tone}`,
    );
  }
});

test("the step that is running is marked as the current one", () => {
  const run = runOf();
  assert.equal(currentStepIndex(run), 1);
  const html = runbookRunPage(run, "run-1");
  const steps = [...html.matchAll(/<li class="step run-step([^"]*)"[^>]*>([\s\S]*?)<\/li>/g)];
  assert.equal(steps.length, 3);
  // Exactly one step is the current one, and it is the one that is running.
  assert.deepEqual(
    steps.map((s) => s.classes ?? s[1].trim()),
    ["", "current", ""],
  );
  assert.match(steps[1][2], /Restart the unit/);
  assert.match(steps[1][2], new RegExp(`<span>${STEP_MARKS.now}</span>`));
  // And what is next is named too, so the operator reads ahead.
  assert.match(steps[2][2], new RegExp(`<span>${STEP_MARKS.next}</span>`));
  assert.equal(steps.filter((s) => s[2].includes(STEP_MARKS.now)).length, 1);
  // The step that needs the operator is marked as theirs, not as in progress.
  const blocked = runbookRunPage(runOf({ status: "needs_person" }), "run-1");
  assert.match(blocked, new RegExp(`<span>${STEP_MARKS.person}</span>`));
  assert.doesNotMatch(blocked, new RegExp(`<span>${STEP_MARKS.now}</span>`));
});

// What will happen if the running step goes wrong is the question an operator
// asks before they decide whether to let it run.
test("the step that is running shows its failure policy", () => {
  assert.match(
    runbookRunPage(runOf(), "run-1"),
    new RegExp(`<span>If this step fails</span><span>${FAILURE_POLICY_TEXT.handover}</span>`),
  );
  const undoing = runOf();
  undoing.steps[1].onFailure = "undo";
  const html = runbookRunPage(undoing, "run-1");
  assert.match(html, new RegExp(`<span>${FAILURE_POLICY_TEXT.undo}</span>`));
  // Only the step that is running says it: a finished step's policy is history.
  assert.equal(html.match(/<span>If this step fails<\/span>/g).length, 1);
});

test("the stop button is present while the run is live and gone once it is finished", () => {
  for (const status of ["awaiting_approval", "running", "waiting", "needs_person"]) {
    const html = runbookRunPage(runOf({ status }), "run-1");
    assert.match(
      html,
      /data-action="stop-runbook-run" data-target-name="Bring the payment gateway back" data-run-id="run-1"/,
      `a ${status} run offers no stop button`,
    );
  }
  for (const status of ["succeeded", "failed", "stopped"]) {
    const html = runbookRunPage(runOf({ status, finishedAt: "2026-12-29T01:30:00Z" }), "run-1");
    assert.doesNotMatch(html, /data-action="stop-runbook-run"/, `a ${status} run still offers a stop button`);
  }
});

// Stopping is written before it is pressed, and names the run it is about.
test("the stop dialog names the run and says what stopping leaves behind", () => {
  const body = stopRunConfirm(runOf({ runbookName: "Bring it back<b>" }));
  assert.match(body, /<p class="confirm-target"><strong>Bring it back&lt;b&gt;<\/strong><\/p>/);
  assert.match(body, /Steps already done are not undone/);
  assert.match(body, /id="run-stop-reason"/);
});

test("a stopped run says who stopped it, why, and what each step was left at", () => {
  const run = runOf({
    status: "stopped",
    stoppedBy: "bob<b>",
    stopReason: "The database had not come back<img src=x>",
    finishedAt: "2026-12-29T01:30:00Z",
    steps: [
      stepAt(0, { name: "Check the unit", status: "succeeded", evidence: "sshd.service on node-01 is active" }),
      stepAt(1, { name: "Restart the unit", status: "stopped", evidence: "Stopped before the restart was sent" }),
      stepAt(2, { name: "Confirm it answers", status: "pending" }),
    ],
  });
  const html = runbookRunPage(run, "run-1");
  assert.match(html, /<span>Stopped by<\/span><span class="mono" data-i18n-skip>bob&lt;b&gt;<\/span>/);
  assert.match(html, /The database had not come back&lt;img src=x&gt;/);
  // Each step says where it was left, with the evidence it left behind.
  assert.match(html, /<span>Evidence<\/span><span class="mono" data-i18n-skip>sshd\.service on node-01 is active<\/span>/);
  assert.match(html, /<span>Evidence<\/span><span class="mono" data-i18n-skip>Stopped before the restart was sent<\/span>/);
  assert.match(html, new RegExp(`<span>${STEP_STATUS_TEXT.stopped}</span>`));
  assert.match(html, new RegExp(`<span>${STEP_STATUS_TEXT.pending}</span>`));
  assert.doesNotMatch(html, /<img|<b>/);
  // A stopped run is finished, so nothing here is presented as still to come.
  assert.doesNotMatch(html, new RegExp(`<span>${STEP_MARKS.now}</span>`));
  assert.doesNotMatch(html, new RegExp(`<span>${STEP_MARKS.next}</span>`));
});

test("an approval shows the procedure version, the targets and the expiry", () => {
  const run = runOf({
    status: "awaiting_approval",
    cursor: 0,
    targetIds: ["node-01", "node-02"],
    steps: [stepAt(0, { name: "Check the unit", kind: "approval" })],
    approval: {
      id: "approval-1",
      status: "pending",
      requestedBy: "alice",
      approvedBy: "",
      reason: "",
      expiresAt: "2026-12-29T01:15:00Z",
    },
  });
  const html = runbookRunPage(run, "run-1");
  assert.match(html, /<label>Procedure version<\/label><span class="mono" data-i18n-skip>3<\/span>/);
  assert.match(html, /<label>Targets<\/label><span class="mono" data-i18n-skip>node-01, node-02<\/span>/);
  assert.match(html, /<label>Approval expires<\/label><span class="mono">[^<]*2026[^<]*<\/span>/);
  assert.match(html, /data-action="approve-runbook-run" data-run-id="run-1"/);
  // The same three facts are in the dialog, so what is approved is on screen
  // at the moment of approving rather than behind it.
  const dialog = approveRunConfirm(run);
  assert.match(dialog, /<span class="mono" data-i18n-skip>3<\/span>/);
  assert.match(dialog, /node-01, node-02/);
  assert.match(dialog, /id="run-approve-reason"/);
  // A run nobody is waiting on offers no approval.
  assert.doesNotMatch(runbookRunPage(runOf(), "run-1"), /data-action="approve-runbook-run"/);
});

test("partial: true shows that parts are hidden and how many", () => {
  const html = runbookRunPage(runOf({ partial: true, hiddenTargets: 2 }), "run-1");
  assert.match(html, /<span>Targets outside your scope<\/span><span class="mono" data-i18n-skip>2<\/span>/);
  assert.match(html, /Parts of this record are hidden from you/);
  // A run the reader has full scope on says nothing about hidden parts.
  assert.doesNotMatch(runbookRunPage(runOf(), "run-1"), /Targets outside your scope/);
  // And the list marks such a run too, so it is not read as the whole record.
  assert.match(runbookRunsPage([runOf({ partial: true, hiddenTargets: 2 })]), /Parts hidden/);
});

test("the dry-run plan lists each step, its targets, what would be checked, and each refusal", () => {
  const plan = {
    steps: [
      {
        index: 0,
        name: "Check the unit<b>",
        kind: "action",
        operation: "service.status",
        targetIds: ["node-01", "node-02"],
        checks: "sshd.service is active<img src=x>",
        onFailure: "handover",
        timeoutSeconds: 300,
        refusal: "",
      },
      {
        index: 1,
        name: "Restart the unit",
        kind: "action",
        operation: "service.restart",
        targetIds: ["node-01"],
        checks: "the unit comes back active",
        onFailure: "undo",
        timeoutSeconds: 600,
        refusal: "node-01 is in a maintenance window",
      },
    ],
    // The shape the server sends: every refusal is the limit it hit and the
    // sentence that explains it, the same record the recovery dialog is given.
    refusals: [{ limit: "target", reason: "node-03 is outside your scope<b>" }],
  };
  const html = runbookRunPlanView(plan);
  assert.match(html, /Check the unit&lt;b&gt;/);
  assert.match(html, /sshd\.service is active&lt;img src=x&gt;/);
  assert.match(html, /node-01, node-02/);
  assert.match(html, new RegExp(`<span>${FAILURE_POLICY_TEXT.undo}</span>`));
  assert.match(html, /node-01 is in a maintenance window/);
  assert.match(html, /node-03 is outside your scope&lt;b&gt;/);
  assert.match(html, /Nothing has been started/);
  assert.doesNotMatch(html, /<img|<b>/);
  // A plan with nothing refused says so rather than leaving an empty heading.
  assert.match(runbookRunPlanView({ steps: [], refusals: [] }), /<div class="empty">This procedure has no steps<\/div>/);
});

// The run list is what an operator lands on; its rows carry text the server
// and whoever wrote the procedure typed.
test("the run list names each run, its state, and the step it is on, escaped", () => {
  const html = runbookRunsPage([
    runOf({ runbookName: "Bring it back<b>", requestedBy: "alice<img src=x>" }),
    runOf({ id: "run-2", status: "succeeded", finishedAt: "2026-12-29T01:30:00Z" }),
  ]);
  assert.match(html, /Bring it back&lt;b&gt;/);
  assert.match(html, /alice&lt;img src=x&gt;/);
  assert.match(html, /data-runbook-run="run-1"/);
  assert.match(html, /Restart the unit/);
  assert.doesNotMatch(html, /<img|<b>/);
  assert.doesNotMatch(html, /undefined/);
  assert.match(runbookRunsPage([]), /<div class="empty">No runs<\/div>/);
  assert.match(runbookRunsPage([]), /data-action="create-runbook-run"/);
  assert.match(runbookRunsPage([]), /data-action="plan-runbook-run"/);
});

// The run's record is a file, in both the shapes a bank's reviewer asks for.
test("a run's record downloads as JSON and as CSV", () => {
  const html = runbookRunPage(runOf(), "run-1");
  assert.match(html, /data-action="export-runbook-run" data-format="json" data-run-id="run-1"/);
  assert.match(html, /data-action="export-runbook-run" data-format="csv" data-run-id="run-1"/);
});

// A link to a run arrives before the run does.
test("a run that has not arrived yet says it is being read, not that it is empty", () => {
  const html = runbookRunPage(null, "run-9<b>");
  assert.match(html, /Reading this run…/);
  assert.match(html, /run-9&lt;b&gt;/);
  assert.doesNotMatch(html, /No runs|data-action="stop-runbook-run"/);
});

// A run the engine handed over: it sent the restart, nothing came back, and
// nobody knows whether the host was touched. The step is where the engine
// stopped, and its error and evidence are the last reading it had.
const handedOver = (over = {}) =>
  runOf({
    status: "needs_person",
    cursor: 1,
    steps: [
      stepAt(0, { name: "Check the unit", status: "succeeded", finishedAt: "2026-12-29T01:02:00Z" }),
      stepAt(1, {
        name: "Restart the unit",
        status: "unknown",
        error: "the agent stopped answering mid-restart",
        evidence: "sshd.service was active when the restart was sent",
        startedAt: "2026-12-29T01:03:00Z",
        finishedAt: "2026-12-29T01:04:00Z",
      }),
      stepAt(2, { name: "Confirm it answers", kind: "verify" }),
    ],
    ...over,
  });

// A verify resting until a reading taken after the restart lands. The engine
// calls this running; it is not the host being worked on.
const waitingForReading = () =>
  runOf({
    cursor: 1,
    steps: [
      stepAt(0, { name: "Restart the unit", status: "succeeded", finishedAt: "2026-12-29T01:02:00Z" }),
      stepAt(1, {
        name: "Confirm it answers",
        kind: "verify",
        status: "running",
        waitingForNewReading: true,
        evidence: "the service state collected after the restart",
      }),
    ],
  });

// The engine stopped because it could not tell whether the host was touched.
// What it last knew is what the decision rests on, so it leads the card.
test("a run the engine handed over leads with the last thing it knew", () => {
  const html = runbookRunPage(handedOver(), "run-1");
  assert.match(html, /class="card-title">A person has to decide</);
  assert.match(html, /<label>Step<\/label><span class="mono" data-i18n-skip>Restart the unit<\/span>/);
  assert.match(
    html,
    /<span>Error<\/span><span class="mono" data-i18n-skip>the agent stopped answering mid-restart<\/span>/,
  );
  assert.match(
    html,
    /<span>Evidence<\/span><span class="mono" data-i18n-skip>sshd\.service was active when the restart was sent<\/span>/,
  );
  assert.match(html, /<label>Last seen<\/label><span class="mono">[^<]*2026[^<]*<\/span>/);
  // No other state offers any of this: a run nobody is waiting on is not a
  // run a person may mark done.
  for (const status of ["running", "waiting", "awaiting_approval", "succeeded", "failed", "stopped"])
    assert.doesNotMatch(
      runbookRunPage(runOf({ status }), "run-1"),
      /data-action="observe-runbook-run"/,
      `a ${status} run offers a person's choices`,
    );
  // Where the engine knew nothing, the card says so rather than showing a
  // blank where the reading should be.
  const blank = handedOver();
  blank.steps[1] = { ...blank.steps[1], error: "", evidence: "" };
  assert.match(
    runbookRunPage(blank, "run-1"),
    /The engine recorded nothing about how this step ended\./,
  );
});

// A person is choosing what reaches the host, so each button says what that
// is. "Again" really does run the action a second time, and must not be read
// as a way of asking the engine to look again.
test("the three choices say what each one does to the host", () => {
  const html = runbookRunPage(handedOver(), "run-1");
  for (const choice of ["continue", "again", "stop"])
    assert.match(
      html,
      new RegExp(`data-action="observe-runbook-run" data-choice="${choice}" data-run-id="run-1"`),
      choice,
    );
  assert.deepEqual(
    [...html.matchAll(/data-choice="(\w+)"/g)].map((m) => m[1]),
    ["continue", "again", "stop"],
  );
  assert.match(html, new RegExp(OBSERVE_CHOICE_TEXT.again));
  assert.match(html, /The action is sent to the host a second time/);
  // And the one that sends nothing says that too.
  assert.match(html, /Nothing more is sent to the host for it/);
});

// The extension is the server's condition for letting a run past its time
// limit go on, so the console asks for it exactly when it applies.
test("the extension is asked for only once the run is past its deadline", () => {
  const run = handedOver();
  const deadline = Date.parse(run.deadlineAt);
  assert.equal(runPastDeadline(run, deadline - 1000), false);
  assert.equal(runPastDeadline(run, deadline + 1000), true);
  assert.equal(runPastDeadline({ ...run, deadlineAt: null }, deadline + 1000), false);
  const late = observeRunConfirm(run, "continue", true);
  assert.match(late, /id="run-extend-seconds"/);
  assert.match(late, /No run may go past four hours from when it started\./);
  assert.doesNotMatch(observeRunConfirm(run, "continue", false), /run-extend-seconds/);
  // Every one of the three asks what was found, and shows the reading the
  // choice is being made from rather than leaving it on the page behind.
  for (const choice of ["continue", "again", "stop"]) {
    const dialog = observeRunConfirm(run, choice, false);
    assert.match(dialog, /id="run-observation"/, choice);
    assert.match(dialog, /the agent stopped answering mid-restart/, choice);
    assert.match(dialog, /<strong>Bring the payment gateway back<\/strong>/, choice);
  }
});

// A check resting on a reading nobody has taken yet is not the host being
// worked on, and an operator deciding whether to wait reads the difference.
test("a step waiting for a reading taken after the action says so, not Running", () => {
  const html = runbookRunPage(waitingForReading(), "run-1");
  const blocks = [...html.matchAll(/<li class="step run-step[^"]*">([\s\S]*?)<\/li>/g)].map((m) => m[1]);
  assert.equal(blocks.length, 2);
  assert.match(
    blocks[1],
    new RegExp(`<span class="info"><i class="dot"></i><span>${WAITING_FOR_READING_TEXT}</span></span>`),
  );
  assert.doesNotMatch(blocks[1], new RegExp(`<span>${STEP_STATUS_TEXT.running}</span>`));
  // And what it is waiting for, in the server's own words, beside it.
  assert.match(
    blocks[1],
    /<span>Waiting for<\/span><span class="mono" data-i18n-skip>the service state collected after the restart<\/span>/,
  );
  // A step that really is working on the host still reads as running.
  const working = [...runbookRunPage(runOf(), "run-1").matchAll(/<li class="step run-step[^"]*">([\s\S]*?)<\/li>/g)];
  assert.match(working[1][1], new RegExp(`<span>${STEP_STATUS_TEXT.running}</span>`));
  assert.doesNotMatch(working[1][1], new RegExp(WAITING_FOR_READING_TEXT));
});

// The dry run is read before anybody presses anything, so a check that cannot
// pass on the facts the console holds now says what it will wait for.
test("the dry run says which checks wait for a reading taken after the step before them", () => {
  const html = runbookRunPlanView({
    steps: [
      {
        index: 0,
        name: "Restart the unit",
        kind: "action",
        operation: "service.restart",
        targetIds: ["node-01"],
        checks: "",
        onFailure: "handover",
        timeoutSeconds: 300,
        refusal: "",
      },
      {
        index: 1,
        name: "Confirm it answers",
        kind: "verify",
        operation: "",
        targetIds: ["node-01"],
        checks: "sshd.service is active",
        onFailure: "handover",
        timeoutSeconds: 300,
        refusal: "",
        waitsForNewReading: true,
      },
    ],
    refusals: [],
  });
  assert.match(
    html,
    /<span>What this check waits for<\/span><span>A reading taken after the step before it<\/span>/,
  );
  // Said on the check that waits and on nothing else.
  assert.equal(html.match(/What this check waits for/g).length, 1);
});

// Every plain <span>, <label>, <th> and card title in these views is a word
// from the dictionary; anything carrying somebody's data is marked skipped or
// classed. So the dictionary has to hold every one of them.
const DICTIONARY_WORDS = (html) => [
  ...[...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<th[^>]*>([^<]+)<\/th>/g)].map((m) => m[1]),
  ...[...html.matchAll(/class="card-title">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="empty">([^<]+)</g)].map((m) => m[1]),
];

// Every screen this module draws, so the words below are the words it shows.
const EVERY_VIEW = () => {
  const stopped = runOf({ status: "stopped", stoppedBy: "bob", stopReason: "Database was down", finishedAt: "2026-12-29T01:30:00Z" });
  stopped.steps = stopped.steps.map((s) => ({ ...s, status: "stopped", evidence: "left as it was" }));
  const approving = runOf({
    status: "awaiting_approval",
    partial: true,
    hiddenTargets: 2,
    approval: { id: "a1", status: "pending", requestedBy: "alice", approvedBy: "", reason: "", expiresAt: "2026-12-29T01:15:00Z" },
  });
  return [
    // Every state and every kind the module names, so the words below are
    // every word these views can show.
    ...Object.keys(RUN_STATUS_TEXT).map((status) => runbookRunPage(runOf({ status }), "run-1")),
    runbookRunPage(
      runOf({
        steps: Object.keys(STEP_STATUS_TEXT).map((status, at) => stepAt(at, { status })),
      }),
      "run-1",
    ),
    runbookRunPage(
      runOf({ steps: Object.keys(STEP_KIND_TEXT).map((kind, at) => stepAt(at, { kind })) }),
      "run-1",
    ),
    ...Object.keys(FAILURE_POLICY_TEXT).map((onFailure) =>
      runbookRunPage(runOf({ steps: [stepAt(0, { status: "running", onFailure })] }), "run-1"),
    ),
    runbookRunsPage([runOf(), runOf({ id: "run-2", status: "needs_person", partial: true, hiddenTargets: 1 })]),
    runbookRunsPage([]),
    runbookRunPage(runOf(), "run-1"),
    runbookRunPage(stopped, "run-1"),
    runbookRunPage(approving, "run-1"),
    runbookRunPage(handedOver(), "run-1"),
    runbookRunPage(waitingForReading(), "run-1"),
    runbookRunPage(null, "run-1"),
    runbookRunPlanView({
      steps: [{ index: 0, name: "Check", kind: "action", operation: "service.status", targetIds: ["node-01"], checks: "it is active", onFailure: "stop", timeoutSeconds: 60, refusal: "no", waitsForNewReading: true }],
      refusals: [{ limit: "target", reason: "node-03 is outside your scope" }],
    }),
    stopRunConfirm(runOf()),
    approveRunConfirm(approving),
    ...["continue", "again", "stop"].flatMap((choice) => [
      observeRunConfirm(handedOver(), choice, false),
      observeRunConfirm(handedOver(), choice, true),
    ]),
    requestRunFields([{ id: "runbook-1", name: "Bring it back" }], [{ id: "node-01", name: "r1n10" }]),
  ].join("\n");
};

test("every word these views add has Korean", () => {
  const words = new Set(DICTIONARY_WORDS(EVERY_VIEW()));
  assert.ok(words.size > 20, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("every status, kind, policy and mark word this module names has Korean", () => {
  const words = [
    ...Object.values(RUN_STATUS_TEXT),
    ...Object.values(STEP_STATUS_TEXT),
    ...Object.values(STEP_KIND_TEXT),
    ...Object.values(FAILURE_POLICY_TEXT),
    ...Object.values(STEP_MARKS),
    ...Object.values(OBSERVE_CHOICE_TEXT),
    WAITING_FOR_READING_TEXT,
  ];
  for (const word of words) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

// The buttons, titles and hints the views write outside a plain span.
test("the controls and headings these views add have Korean", () => {
  const strings = [
    "Runs",
    "Procedures carried out step by step, with a stop button on every live run",
    "+ Request a run",
    "Request a run",
    "Dry run",
    "Show the plan",
    "What this run would do",
    "Open",
    "Stop the run",
    "Stop this run",
    "Approve this run",
    "Where this run stands",
    "Steps",
    "Stopped",
    "Approval",
    "This stops the run where it is. Steps already done are not undone, and the run cannot be restarted.",
    "Nothing has been started. Request the run to carry it out.",
    "Parts of this record are hidden from you, so what is below is not the whole run.",
    "Reading this run…",
    "Say why this run is being stopped",
    "Say why this run is approved",
    "Why this run is needed",
    "This procedure has no steps",
    "Nothing would be refused.",
    "Steps already done were not undone. Each step below says where it was left.",
    // What a person reads, and types, when the engine hands a run over.
    "A person has to decide",
    "Record what you found",
    "The engine recorded nothing about how this step ended.",
    "The step did take effect. Nothing more is sent to the host for it, and the run carries on from the next step.",
    "The step did not take effect. The action is sent to the host a second time, under a new key, so it really does run again.",
    "Say what you found on the host",
    "Say what you found before this is recorded",
    "This run has passed its time limit, so it needs more time before it can go on. No run may go past four hours from when it started.",
    // A check resting on a reading nobody has taken yet.
    "A reading taken after the step before it",
    // The toasts the console raises about a run.
    "Nothing to run",
    "No agent is connected to carry a procedure out on.",
    "No procedure has been written for this console to carry out.",
    "Run not found",
    "Run lookup failed",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});

test("the words these views add render in Korean exactly as they are written", () => {
  setLang("ko");
  try {
    const rendered = DICTIONARY_WORDS(EVERY_VIEW());
    for (const words of [
      RUN_STATUS_TEXT.needs_person,
      STEP_STATUS_TEXT.dispatched,
      STEP_MARKS.now,
      STEP_MARKS.next,
      FAILURE_POLICY_TEXT.handover,
      "Stopped by",
      "Targets outside your scope",
      "Procedure version",
      WAITING_FOR_READING_TEXT,
      "Waiting for",
      "What this check waits for",
      "Last seen",
    ]) {
      assert.ok(rendered.includes(words), `${words} is not rendered as written`);
      assert.notEqual(translateLive(words), words, words);
    }
  } finally {
    setLang("en");
  }
});

test("the escaping scan covers the new module and passes", () => {
  assert.ok(
    Object.keys(readSources()).includes("runbook-runs.js"),
    "add runbook-runs.js to html-scan.js's FILES",
  );
  const hits = scan();
  assert.equal(hits.length, 0, `interpolate these through escapeHTML:\n${hits.join("\n")}`);
});

// A live execution has to be a page: a modal freezes it, because the periodic
// refresh is skipped while one is open.
test("the console routes the run list and one run on their own pages", async () => {
  const { pageContent, state } = await loadApp(["pageContent", "state"]);
  try {
    state.page = "runbook-runs";
    state.liveRunbookRuns = [runOf()];
    assert.match(pageContent(), /data-action="create-runbook-run"/);
    state.selectedRunbookRunId = "run-1";
    state.selectedRunbookRun = runOf();
    const detail = pageContent();
    assert.match(detail, /data-action="stop-runbook-run"/);
    assert.match(detail, /Restart the unit/);
  } finally {
    state.page = "overview";
    state.selectedRunbookRunId = null;
    state.selectedRunbookRun = null;
    state.liveRunbookRuns = [];
  }
});

// What the three choices send. The console is the only place a person's
// reading of a half-finished recovery is written down, so the body is checked
// rather than the dialog that collects it.
const { stepRunObservation } = await loadApp(["stepRunObservation"]);

// Stands in for the server: answers each request with the next reply in turn
// and records what was sent.
function server(...replies) {
  const sent = [];
  globalThis.fetch = async (path, options) => {
    sent.push({ path, body: options?.body });
    const [status, payload] = replies.shift();
    return { ok: status < 400, status, json: async () => payload };
  };
  return sent;
}

test("each choice sends the observation and the choice the server takes", async () => {
  for (const choice of ["continue", "again", "stop"]) {
    const sent = server([200, handedOver()]);
    const result = await stepRunObservation("run-1", "  the unit was already back up  ", choice);
    assert.equal(result.observed.id, "run-1");
    assert.equal(sent.length, 1);
    assert.equal(sent[0].path, "/api/v1/runbook-runs/run-1/observe");
    // No extension is sent for a run that has time left: the server takes one
    // only past the deadline, and an unasked-for extension is still an
    // extension in the audit log.
    assert.deepEqual(JSON.parse(sent[0].body), {
      observation: "the unit was already back up",
      choice,
    });
  }
});

test("an extension is sent as whole seconds beside the choice", async () => {
  const sent = server([200, handedOver()]);
  await stepRunObservation("run-1", "the unit never came back", "again", "600");
  assert.deepEqual(JSON.parse(sent[0].body), {
    observation: "the unit never came back",
    choice: "again",
    extendSeconds: 600,
  });
});

// The reading is the record of why a recovery was let through. An empty one is
// refused here, so nothing is sent and the dialog stays open on it.
test("an empty observation is refused before anything is sent", async () => {
  const sent = server([200, handedOver()]);
  await assert.rejects(
    stepRunObservation("run-1", "   ", "continue"),
    /Say what you found before this is recorded/,
  );
  assert.deepEqual(sent, []);
});

// The console reads the deadline off the run with this machine's clock. When
// the server's clock disagrees it refuses, and that must not leave the only
// way out of a handover pressed and failing.
test("a run the server says is out of time is read again, not dead-ended", async () => {
  const sent = server(
    [409, { error: { code: "run_past_deadline", message: "the run is past its deadline" } }],
    [200, handedOver()],
  );
  const result = await stepRunObservation("run-1", "the unit was already back up", "continue");
  assert.equal(result.pastDeadline, true);
  assert.equal(result.observed, undefined);
  assert.deepEqual(
    sent.map((request) => request.path),
    ["/api/v1/runbook-runs/run-1/observe", "/api/v1/runbook-runs/run-1"],
  );
  // Any other refusal is the reader's to see, not something to swallow as a
  // clock that moved.
  server([
    409,
    { error: { code: "self_observation_refused", message: "the person who requested this run cannot observe it" } },
  ]);
  await assert.rejects(
    stepRunObservation("run-1", "the unit was already back up", "continue"),
    /cannot observe it/,
  );
});

// 전자금융감독규정 제13조제1항제8호 forbids using customer information in a test;
// 제13조제1항제7호 of the same article obliges the institution to verify its
// backups, which is what a restore drill does. Which of the two a drill is, is
// that institution's reading of the rule and its regulator's. This console asks
// the question and keeps the answer; it does not answer it, and it does not
// read what was written.
test("a procedure that restores customer data asks on what basis, and says why", () => {
  const drill = {
    id: "drill",
    steps: [{ name: "approve", kind: "approval" }, { name: "restore", operation: "drill.start" }],
  };
  const restart = { id: "restart", steps: [{ name: "restart", operation: "service.restart" }] };
  assert.equal(procedureStartsADrill(drill), true);
  assert.equal(procedureStartsADrill(restart), false);
  assert.equal(procedureStartsADrill(undefined), false);

  // The block is in the form for a drill and hidden for anything else, so the
  // one listener the dialog wires can show it without rebuilding the form.
  const asked = requestRunFields([drill], [{ id: "node-1", name: "node-1" }]);
  assert.match(asked, /id="run-customer-data"/);
  assert.doesNotMatch(asked, /id="run-customer-data" hidden/);
  assert.match(asked, /id="run-customer-data-basis"/);
  const notAsked = requestRunFields([restart], [{ id: "node-1", name: "node-1" }]);
  assert.match(notAsked, /id="run-customer-data" hidden/);

  // The rule is in the form itself, in both languages, rather than behind a
  // link: the point of asking is that it is read.
  for (const phrase of ["제13조제1항제8호", "제13조제1항제7호", "KloudView does not decide it"]) {
    assert.ok(CUSTOMER_DATA_RULE.includes(phrase), `the rule does not say ${phrase}`);
  }
  for (const phrase of ["제13조제1항제8호", "제13조제1항제7호", "KloudView는 판단하지 않습니다"]) {
    assert.ok(CUSTOMER_DATA_RULE_KOREAN.includes(phrase), `the Korean rule does not say ${phrase}`);
  }
  assert.ok(asked.includes("KloudView does not decide it"));

  // What somebody wrote is shown as given, escaped, and marked as nobody's
  // word from the dictionary.
  const shown = customerDataBasisFact({ customerDataBasis: "<board minute>" });
  assert.match(shown, /&lt;board minute&gt;/);
  assert.equal(customerDataBasisFact({}), "");
});
