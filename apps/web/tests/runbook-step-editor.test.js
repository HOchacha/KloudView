// The dialog a procedure is written in, and the one record it posts.
//
// Eight of the twelve actions a procedure may name are carried out on the host
// by a root-owned helper: a start, a fence, an unfence, a promote, an address
// move and the three a restore drill is made of. Every one of them changes a
// bank's node -- a drill writes a copy of its customer data onto one -- the
// server refuses a stored
// step carrying a parameter key its action does not take, and it refuses the
// whole procedure at any risk below high. So what this dialog offers, what it
// shows for each action, and what it sends are each the subject of a test: a
// promote written with a unit name in it is a 400 an operator has to decode,
// and a fence stored as low risk is a procedure that can never run.
import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { ko, setLang, translateLive } from "../src/i18n.js";
import {
  HOST_CHANGING_OPERATIONS,
  RUNBOOK_OPERATION_TEXT,
  RUNBOOK_STEP_PARAMETERS,
  changesTheHost,
  runbookRunPlanView,
  serviceProcedureCopy,
} from "../src/runbook-runs.js";

// The twelve the editor offers, as the server's RunbookActionParameters names
// them. logs.capture is the thirteenth the engine runs and is deliberately not
// one this console writes.
const EVERY_ACTION = [
  "inventory.refresh",
  "service.status",
  "service.restart",
  "service.start",
  "service.fence",
  "service.unfence",
  "postgres.promote",
  "vip.add",
  "vip.remove",
  "drill.start",
  "drill.status",
  "drill.release",
];

// The labels this editor gives the parameters, so a test reads the screen the
// way an operator does rather than by data attribute.
const PARAMETER_LABEL = {
  service: "SERVICE",
  cluster: "CLUSTER",
  systemIdentifier: "SYSTEM IDENTIFIER",
  minReceiveLsn: "LEAST WAL RECEIVED",
  vip: "ADDRESS ENTRY",
  drill: "RESTORE DRILL",
  group: "PROTECTION GROUP",
};

const editor = () => loadApp(["runbookStepFields", "runbookStepParameters", "runbookPayload", "runbookFields"]);

// The inputs one rendered step actually carries, as key and value, read back
// out of the markup the way the browser would.
const parametersOf = (html) =>
  Object.fromEntries(
    [...html.matchAll(/data-step-parameter="([^"]+)" value="([^"]*)"/g)].map((m) => [m[1], m[2]]),
  );

// Stands in for one step row of the open dialog and the three fields above it,
// so the payload is built from the markup the editor just drew rather than
// from a shape a test invented.
function stubDialog(rowsHTML, { name = "Bring it back", risk = "high", description = "" } = {}) {
  const field = (value) => ({ value });
  const rows = rowsHTML.map((html) => {
    const parameters = Object.entries(parametersOf(html)).map(([key, value]) => ({
      dataset: { stepParameter: key },
      value,
    }));
    const operation = /<option value="([^"]+)" selected>/.exec(html)?.[1] || "";
    const stepName = /data-step-name value="([^"]*)"/.exec(html)?.[1] || "";
    return {
      querySelector: (selector) =>
        selector === "[data-step-operation]" ? field(operation) : field(stepName),
      querySelectorAll: () => parameters,
    };
  });
  globalThis.document = {
    querySelector: (selector) =>
      ({ "#runbook-name": field(name), "#runbook-risk": field(risk), "#runbook-description": field(description) })[
        selector
      ] ?? field(""),
    querySelectorAll: () => rows,
  };
  return rows;
}

test("the step editor offers every action a procedure may name", async () => {
  const { runbookStepFields } = await editor();
  const html = runbookStepFields();
  for (const operation of EVERY_ACTION) {
    assert.match(html, new RegExp(`<option value="${operation.replace(".", "\\.")}" `), operation);
  }
  // The engine's own list, so an action added to the server and not here is
  // caught rather than quietly unofferable.
  assert.deepEqual(Object.keys(RUNBOOK_STEP_PARAMETERS).sort(), [...EVERY_ACTION].sort());
});

test("a step shows the inputs its action takes and no others", async () => {
  const { runbookStepParameters } = await editor();
  for (const [operation, keys] of Object.entries(RUNBOOK_STEP_PARAMETERS)) {
    const html = runbookStepParameters(operation);
    for (const [key, label] of Object.entries(PARAMETER_LABEL)) {
      const shown = new RegExp(`<label>${label}</label>`).test(html);
      assert.equal(shown, keys.includes(key), `${operation} ${key}`);
    }
  }
  // The two that matter most: a promote offers no unit name, and a fence
  // offers no cluster. Writing either would be refused when it was stored.
  assert.doesNotMatch(runbookStepParameters("postgres.promote"), /<label>SERVICE<\/label>/);
  assert.doesNotMatch(runbookStepParameters("service.fence"), /<label>CLUSTER<\/label>/);
});

test("each action says what it does before it is chosen", async () => {
  const { runbookStepParameters } = await editor();
  for (const operation of EVERY_ACTION) {
    assert.match(
      runbookStepParameters(operation),
      new RegExp(RUNBOOK_OPERATION_TEXT[operation].replace(/[().]/g, "\\$&")),
      operation,
    );
  }
  // A fence is the one an operator has to be told about: it is not a stop.
  assert.match(RUNBOOK_OPERATION_TEXT["service.fence"], /holds it down/);
  assert.match(RUNBOOK_OPERATION_TEXT["service.unfence"], /does not start the unit/);
});

test("a stored step opens with its own action chosen and its own values filled", async () => {
  const { runbookStepFields } = await editor();
  const html = runbookStepFields({
    name: "Promote the standby",
    operation: "postgres.promote",
    parameters: { cluster: "main", systemIdentifier: "7891234567890123456", minReceiveLsn: "0/3000000" },
  });
  assert.match(html, /<option value="postgres\.promote" selected>/);
  assert.deepEqual(parametersOf(html), {
    cluster: "main",
    systemIdentifier: "7891234567890123456",
    minReceiveLsn: "0/3000000",
  });
});

// A procedure copied from a built-in recovery holds a log capture, which this
// console does not write. Opening it to rename it must not rewrite that step.
test("an action this editor does not write keeps its step rather than losing it", async () => {
  const { runbookStepFields } = await editor();
  const html = runbookStepFields({
    name: "Keep the evidence",
    operation: "logs.capture",
    parameters: { source: "journal", priority: "error", lines: "500" },
  });
  assert.match(html, /<option value="logs\.capture" selected>/);
  assert.deepEqual(parametersOf(html), { source: "journal", priority: "error", lines: "500" });
  assert.match(html, /This console does not write this action/);
});

test("the payload carries only the keys the chosen action takes", async () => {
  const { runbookStepFields, runbookPayload } = await editor();
  try {
    stubDialog([
      runbookStepFields({ name: "Hold it down", operation: "service.fence", parameters: { service: "pg.service" } }),
      runbookStepFields({
        name: "Promote",
        operation: "postgres.promote",
        parameters: { cluster: "main", systemIdentifier: "7891234567890123456", minReceiveLsn: "" },
      }),
      runbookStepFields({ name: "Take the address", operation: "vip.add", parameters: { vip: "db-primary" } }),
      runbookStepFields({ name: "Read it again", operation: "inventory.refresh" }),
    ]);
    const payload = runbookPayload();
    assert.deepEqual(
      payload.steps.map((step) => [step.operation, Object.keys(step.parameters).sort()]),
      [
        ["service.fence", ["service"]],
        ["postgres.promote", ["cluster", "minReceiveLsn", "systemIdentifier"]],
        ["vip.add", ["vip"]],
        ["inventory.refresh", []],
      ],
    );
    assert.equal(payload.steps[0].parameters.service, "pg.service");
    assert.equal(payload.steps[1].parameters.cluster, "main");
    assert.equal(payload.steps[2].parameters.vip, "db-primary");
  } finally {
    delete globalThis.document;
  }
});

// Switching a step from a restart to a promote is the way a stray unit name
// would reach the server: the restart's SERVICE must not survive into the
// promote, and the promote's cluster must not survive back into a fence.
test("changing a step's action drops the values the new action does not take", async () => {
  const { runbookStepParameters, runbookPayload } = await editor();
  try {
    stubDialog([runbookStepParameters("postgres.promote", { service: "pg.service", cluster: "main" })]);
    const promote = runbookPayload().steps[0];
    assert.deepEqual(Object.keys(promote.parameters).sort(), ["cluster", "minReceiveLsn", "systemIdentifier"]);
    assert.equal(promote.parameters.cluster, "main");

    stubDialog([runbookStepParameters("service.fence", { service: "pg.service", cluster: "main" })]);
    const fence = runbookPayload().steps[0];
    assert.deepEqual(Object.keys(fence.parameters), ["service"]);
    // A unit name typed for a restart is the same unit name for a fence, so it
    // is kept rather than made the operator type again.
    assert.equal(fence.parameters.service, "pg.service");
  } finally {
    delete globalThis.document;
  }
});

test("the risk field carries the note that explains why it is held at high", async () => {
  const { runbookFields } = await editor();
  assert.match(runbookFields(), /<div class="field-hint" data-runbook-risk-note><\/div>/);
  const note =
    "This procedure changes the host, so it is high risk and needs an approval. The server refuses it at any lower risk.";
  assert.ok(ko[note], note);
  assert.notEqual(ko[note], note);
});

// What the console derives risk from. The server refuses every one of these at
// any risk below high, so the two must not be able to disagree.
test("every action that reaches the host counts as changing it", () => {
  assert.deepEqual(
    [...HOST_CHANGING_OPERATIONS].sort(),
    [
      "drill.release",
      "drill.start",
      "drill.status",
      "postgres.promote",
      "service.fence",
      "service.restart",
      "service.start",
      "service.unfence",
      "vip.add",
      "vip.remove",
    ],
  );
  assert.equal(changesTheHost([{ operation: "service.status" }]), false);
  assert.equal(changesTheHost([{ operation: "service.fence" }]), true);
  // A step's undo reaches the host too, and the server holds it to the same
  // risk as the step itself.
  assert.equal(changesTheHost([{ operation: "service.status", undoOperation: "vip.remove" }]), true);
});

test("a copied procedure is stored at the risk its steps need, not the restart's alone", () => {
  const copy = (steps) => serviceProcedureCopy({ id: "builtin/x", name: "n", version: 1, steps }, "pg.service");
  for (const operation of [...HOST_CHANGING_OPERATIONS]) {
    assert.equal(copy([{ operation: "logs.capture" }, { operation }]).risk, "high", operation);
  }
  assert.equal(copy([{ operation: "logs.capture" }, { operation: "service.status" }]).risk, "low");
  // An undo that fences is a fence, whatever the step above it does.
  assert.equal(copy([{ operation: "service.status", undoOperation: "service.fence" }]).risk, "high");
});

// A node whose agent reports no privileged helper refuses the run before it
// starts, and the refusal is the only place an operator is told what to do
// about it. Read as a bare string it printed as [object Object].
test("the dry run says which host has no actuator and what to install", () => {
  const html = runbookRunPlanView({
    steps: [],
    refusals: [
      {
        limit: "actuator_missing",
        reason:
          "r1n10 has no KloudView actuator, so it cannot carry out service.fence, postgres.promote. reinstall the agent with --actuator (docs/actuator.md)",
      },
    ],
  });
  assert.doesNotMatch(html, /\[object Object\]/);
  assert.match(html, /actuator_missing/);
  assert.match(html, /r1n10 has no KloudView actuator/);
  assert.match(html, /service\.fence, postgres\.promote/);
  assert.match(html, /reinstall the agent with --actuator \(docs\/actuator\.md\)/);
  assert.match(html, /<div>Would be refused<\/div>/);
});

test("a refusal naming a host is escaped where the plan writes it", () => {
  const html = runbookRunPlanView({
    steps: [],
    refusals: [{ limit: "actuator_missing<b>", reason: "r1n10<img src=x> has no KloudView actuator" }],
  });
  assert.match(html, /actuator_missing&lt;b&gt;/);
  assert.match(html, /r1n10&lt;img src=x&gt; has no KloudView actuator/);
  assert.doesNotMatch(html, /<img|<b>/);
});

// Every word the editor puts on screen, read back out of the markup the way
// the walker reads it: the dictionary is keyed on the parsed text node, so a
// hint carrying an apostrophe is looked up unescaped.
const EDITOR_WORDS = (html) =>
  [
    ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
    ...[...html.matchAll(/<div class="field-hint">([^<]+)<\/div>/g)].map((m) => m[1]),
  ].map((text) => text.replaceAll("&#39;", "'").replaceAll("&amp;", "&").trim());

test("every word the step editor adds has Korean", async () => {
  const { runbookStepFields, runbookFields } = await editor();
  const html = [
    runbookFields(),
    ...EVERY_ACTION.map((operation) => runbookStepFields({ operation })),
    runbookStepFields({ operation: "logs.capture", parameters: { source: "journal" } }),
  ].join("\n");
  const words = new Set(EDITOR_WORDS(html));
  assert.ok(words.size > 15, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("the words a privileged step is read by render in Korean as they are written", async () => {
  const { runbookStepFields } = await editor();
  setLang("ko");
  try {
    const rendered = EDITOR_WORDS(
      EVERY_ACTION.map((operation) => runbookStepFields({ operation })).join("\n"),
    );
    for (const word of [
      "CLUSTER",
      "SYSTEM IDENTIFIER",
      "LEAST WAL RECEIVED",
      "ADDRESS ENTRY",
      RUNBOOK_OPERATION_TEXT["service.fence"],
      RUNBOOK_OPERATION_TEXT["postgres.promote"],
    ]) {
      assert.ok(rendered.includes(word), `${word} is not rendered as written`);
      assert.notEqual(translateLive(word), word, word);
    }
  } finally {
    setLang("en");
  }
});

// The words a run and a recovery proposal read a privileged step's parameters
// by. An approver reads a promote there, not in the editor.
test("every parameter a privileged action takes is named in Korean where a step is read", async () => {
  const { STEP_PARAMETER_TEXT } = await import("../src/runbook-runs.js");
  for (const key of ["cluster", "systemIdentifier", "minReceiveLsn", "vip"]) {
    const word = STEP_PARAMETER_TEXT[key];
    assert.ok(word, key);
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

// The agents table shows what each agent was granted as one comma-separated
// cell. A name the dictionary does not hold leaves the whole cell in English.
test("an agent's capabilities read in Korean, the privileged helper included", () => {
  setLang("ko");
  try {
    const korean = translateLive("inventory, metrics, services, protection, runbook, runbook_safe, actuator");
    assert.doesNotMatch(korean, /inventory|metrics|services|protection|runbook|actuator/);
    assert.equal(korean.split(", ").length, 7);
    assert.notEqual(translateLive("actuator"), "actuator");
  } finally {
    setLang("en");
  }
});

// The new actions change the host, so a job that ran one belongs on the charts
// of the node it ran on. Nothing was added to READ_ONLY_OPERATIONS for them;
// this pins the fall-through that makes an action the console has not heard of
// count as changing something.
test("a privileged action leaves a mark on the node's charts", async () => {
  const { resourceMarks, state } = await loadApp(["resourceMarks", "state"]);
  const resource = { id: "node-1", agentId: "agent-1" };
  try {
    state.liveAgents = [{ id: "agent-1", nodeId: "node-1" }];
    state.liveOperations = [
      ...["service.fence", "service.unfence", "service.start", "postgres.promote", "vip.add", "vip.remove"].map(
        (type) => ({ type, status: "succeeded", targetIds: ["node-1"], finishedAt: "2026-12-29T01:00:00Z", requestedBy: "alice" }),
      ),
      { type: "service.status", status: "succeeded", targetIds: ["node-1"], finishedAt: "2026-12-29T01:00:00Z", requestedBy: "alice" },
    ];
    const marks = resourceMarks(resource).filter((mark) => mark.kind === "job");
    assert.deepEqual(
      marks.map((mark) => mark.label.split(" ")[0]),
      ["service.fence", "service.unfence", "service.start", "postgres.promote", "vip.add", "vip.remove"],
    );
  } finally {
    state.liveAgents = [];
    state.liveOperations = [];
  }
});
