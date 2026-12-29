import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { readSources, scan } from "./html-scan.js";
import { loadApp } from "./app-harness.js";
import {
  FAILURE_POLICY_TEXT,
  RUN_STATUS_TEXT,
  RUN_STATUS_TONES,
  STEP_KIND_TEXT,
  STEP_MARKS,
  STEP_STATUS_TEXT,
  STEP_STATUS_TONES,
  approveRunConfirm,
  currentStepIndex,
  requestRunFields,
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
    refusals: ["node-03 is outside your scope<b>"],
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
    runbookRunPage(null, "run-1"),
    runbookRunPlanView({
      steps: [{ index: 0, name: "Check", kind: "action", operation: "service.status", targetIds: ["node-01"], checks: "it is active", onFailure: "stop", timeoutSeconds: 60, refusal: "no" }],
      refusals: ["node-03 is outside your scope"],
    }),
    stopRunConfirm(runOf()),
    approveRunConfirm(approving),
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
