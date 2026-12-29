import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { actionPermissions } from "../src/policy.js";
import { readSources, scan } from "./html-scan.js";
import { loadApp } from "./app-harness.js";
import {
  ALLOW_LIST_TEXT,
  ALLOW_LIST_TONES,
  CONDITION_FACT_TEXT,
  DATABASE_UNKNOWN_TEXT,
  DEPENDENCY_KIND_TEXT,
  DEPENDENCY_STATE_TEXT,
  DIAGNOSIS_TEXT,
  DIAGNOSIS_TONES,
  EVIDENCE_FACT_TEXT,
  EVIDENCE_ORIGIN_TEXT,
  NO_PROCEDURE_TEXT,
  RECOVERY_TIME_TEXT,
  SITE_ROLE_TEXT,
  STEP_PARAMETER_TEXT,
  allowListState,
  measuredTimes,
  recoveryRecordCard,
  recoverySubjectCard,
  serviceRecoveryDialog,
} from "../src/runbook-runs.js";

// The tone classes styles.css gives a glyph of their own. A state shown in any
// other class is colour alone, which a colourblind operator cannot read.
const GLYPH_TONES = new Set(
  [
    ...readFileSync(new URL("../styles.css", import.meta.url), "utf8").matchAll(
      /\.([a-z-]+) > \.dot::before/g,
    ),
  ].map((m) => m[1]),
);

// One fact a verdict rests on, as the server sends it.
const evidenceAt = (over = {}) => ({
  fact: "service_state",
  detail: "nginx.service is inactive (dead)",
  origin: "inventory",
  observedAt: "2026-12-29T01:00:00Z",
  ageSeconds: 30,
  ...over,
});

const diagnosisOf = (over = {}) => ({
  nodeId: "node-01",
  service: "nginx.service",
  verdict: "stopped",
  summary: "nginx.service is stopped and systemd records no failure for its last run.",
  evidence: [
    evidenceAt(),
    evidenceAt({ fact: "service_result", detail: "systemd recorded success for the last run" }),
    evidenceAt({
      fact: "service_inactive_since",
      detail: "systemd says it went inactive at 00:40",
      nodeClock: "2026-12-29T00:40:00Z",
    }),
    evidenceAt({ fact: "agent_last_seen", detail: "the node reported 30s ago", origin: "heartbeat" }),
  ],
  downSince: "2026-12-29T00:40:00Z",
  seenAt: "2026-12-29T01:00:30Z",
  dependencies: [
    { kind: "service", name: "postgresql.service", state: "failed", down: true },
    { kind: "mount", name: "/var/lib/nginx", state: "mounted", down: false },
  ],
  unknowns: [],
  ...over,
});

const procedureOf = (over = {}) => ({
  id: "builtin/service-restart",
  name: "Recover a stopped or failed service",
  version: 1,
  steps: [
    { name: "Approve this recovery", operation: "", kind: "approval", onFailure: "handover" },
    {
      name: "Check the node is reporting",
      operation: "",
      kind: "verify",
      onFailure: "stop",
      condition: { fact: "agent_online" },
    },
    {
      name: "Collect the error log from before the fix",
      operation: "logs.capture",
      parameters: { source: "syslog", priority: "error", since: "2026-12-29T00:30:00Z", lines: "200" },
      onFailure: "handover",
    },
    {
      name: "Restart the service",
      operation: "service.restart",
      parameters: { service: "nginx.service" },
      onFailure: "handover",
    },
    {
      name: "Wait for it to come up",
      operation: "",
      kind: "wait",
      onFailure: "handover",
      timeoutSeconds: 120,
      condition: { fact: "service_state", unit: "nginx.service", expect: "active" },
    },
    {
      name: "Prove it stayed up",
      operation: "",
      kind: "wait",
      onFailure: "handover",
      timeoutSeconds: 180,
      condition: { fact: "service_active_for", unit: "nginx.service", forSeconds: 60 },
    },
  ],
  ...over,
});

const allowedList = (over = {}) => ({
  known: true,
  allowed: true,
  setting: "KLOUDVIEW_ALLOWED_SERVICES",
  current: ["nginx.service"],
  ...over,
});

const databaseOf = (over = {}) => ({
  program: "postgres",
  dataPaths: ["/var/lib/postgresql/16/main"],
  dataDirectoryUnknown: false,
  siteRole: "recovery",
  confirmed: true,
  unknowns: [
    "standby: whether this server is a replica of another one is not read, and restarting a replica can leave it behind",
    "in-recovery: whether this server is replaying its log is not read, and restarting a server mid-recovery can lengthen the outage",
    "protection-group: whether this server is one member of a cluster or protection group is not read, and restarting one member can fail the group over",
  ],
  ...over,
});

const proposalOf = (over = {}) => ({
  nodeId: "node-01",
  service: "nginx.service",
  diagnosis: diagnosisOf(),
  procedure: procedureOf(),
  allowList: allowedList(),
  database: null,
  recoverFirst: "postgresql.service",
  watchSeconds: 60,
  dependenciesLeftOut: 0,
  refusals: [],
  ...over,
});

const ALL_PERMITS = { plan: true, request: true };

// A run that is about one service, with the diagnosis it was asked on.
const recoveryRun = (over = {}) => ({
  id: "run-1",
  runbookId: "builtin/service-restart",
  runbookName: "Recover a stopped or failed service",
  runbookVersion: 1,
  status: "succeeded",
  cursor: 5,
  targetIds: ["node-01"],
  reason: "Payments are down",
  requestedBy: "alice",
  stoppedBy: "",
  stopReason: "",
  createdAt: "2026-12-29T01:01:00Z",
  updatedAt: "2026-12-29T01:06:00Z",
  startedAt: "2026-12-29T01:01:00Z",
  finishedAt: "2026-12-29T01:06:00Z",
  deadlineAt: "2026-12-29T02:01:00Z",
  steps: [],
  approval: null,
  partial: false,
  hiddenTargets: 0,
  subject: {
    nodeId: "node-01",
    service: "nginx.service",
    diagnosis: diagnosisOf(),
    allowList: allowedList(),
    database: null,
    watchSeconds: 60,
  },
  ...over,
});

const recordOf = (over = {}) => ({
  run: {
    id: "run-1",
    runbookId: "builtin/service-restart",
    runbookName: "Recover a stopped or failed service",
    version: 1,
    status: "succeeded",
    requestedBy: "alice",
    reason: "Payments are down",
    approvals: [
      { approvedBy: "bob", reason: "the standby is not in play", decidedAt: "2026-12-29T01:02:00Z" },
    ],
    stoppedBy: "",
    stopReason: "",
  },
  subject: recoveryRun().subject,
  times: {
    failureSeen: "2026-12-29T01:00:30Z",
    downSince: "2026-12-29T00:40:00Z",
    requested: "2026-12-29T01:01:00Z",
    approved: "2026-12-29T01:02:00Z",
    firstAction: "2026-12-29T01:02:10Z",
    provenRecovery: "2026-12-29T01:06:00Z",
    measured: [
      "requested",
      "failureSeen",
      "downSince, on the node's own clock",
      "approved",
      "firstAction",
      "provenRecovery",
    ],
    unknown: {
      failureBegan:
        "the product reads a node's services about every five minutes, so the failure began somewhere between two readings.",
    },
  },
  steps: [
    {
      index: 0,
      name: "Approve this recovery",
      kind: "approval",
      status: "succeeded",
      decision: "approved by bob",
      startedAt: "2026-12-29T01:01:00Z",
      finishedAt: "2026-12-29T01:02:00Z",
    },
    {
      index: 1,
      name: "Restart the service",
      kind: "action",
      operation: "service.restart",
      status: "succeeded",
      evidence: "nginx.service was restarted",
      startedAt: "2026-12-29T01:02:10Z",
      finishedAt: "2026-12-29T01:02:12Z",
    },
  ],
  timeline: [],
  ...over,
});

// ---- the verdict, in a word ----

test("every verdict renders a word and a glyph class, never colour alone", () => {
  assert.deepEqual(Object.keys(DIAGNOSIS_TEXT).sort(), Object.keys(DIAGNOSIS_TONES).sort());
  assert.equal(Object.keys(DIAGNOSIS_TEXT).length, 7);
  for (const [verdict, word] of Object.entries(DIAGNOSIS_TEXT)) {
    const tone = DIAGNOSIS_TONES[verdict];
    assert.ok(GLYPH_TONES.has(tone), `verdict ${verdict} is shown in .${tone}, which has no glyph`);
    const html = serviceRecoveryDialog(
      proposalOf({ diagnosis: diagnosisOf({ verdict }) }),
      ALL_PERMITS,
    );
    assert.match(
      html,
      new RegExp(`<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`),
      `verdict ${verdict} does not render "${word}" in .${tone}`,
    );
  }
  // A verdict this console has no word for is shown as the server sent it.
  const odd = serviceRecoveryDialog(proposalOf({ diagnosis: diagnosisOf({ verdict: "melting<b>" }) }), ALL_PERMITS);
  assert.match(odd, /<span class="unknown"><i class="dot"><\/i><span>melting&lt;b&gt;<\/span><\/span>/);
  assert.doesNotMatch(odd, /<b>/);
});

test("every verdict reads in Korean", () => {
  for (const word of Object.values(DIAGNOSIS_TEXT)) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
  setLang("ko");
  try {
    assert.equal(translateLive(DIAGNOSIS_TEXT["crash-loop"]), ko[DIAGNOSIS_TEXT["crash-loop"]]);
  } finally {
    setLang("en");
  }
});

// ---- the evidence ----

test("every fact a verdict rests on is a row with its time and where it came from", () => {
  const html = serviceRecoveryDialog(proposalOf(), ALL_PERMITS);
  assert.match(html, new RegExp(`<td>${EVIDENCE_FACT_TEXT.service_state}</td>`));
  assert.match(html, /nginx\.service is inactive \(dead\)/);
  assert.match(html, new RegExp(`<td>${EVIDENCE_ORIGIN_TEXT.inventory}</td>`));
  assert.match(html, new RegExp(`<td>${EVIDENCE_ORIGIN_TEXT.heartbeat}</td>`));
  assert.match(html, /2026/);
  // A time the node's own clock said is labelled as the node's, because it is
  // not the server's and nothing here compares the two.
  assert.match(html, /<span>The node's own clock<\/span>/);
  // Every fact key the server may send has a word, and reads in Korean.
  assert.equal(Object.keys(EVIDENCE_FACT_TEXT).length, 17);
  for (const word of [...Object.values(EVIDENCE_FACT_TEXT), ...Object.values(EVIDENCE_ORIGIN_TEXT)]) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
  // A fact key this console has no word for is shown as the server sent it.
  const odd = serviceRecoveryDialog(
    proposalOf({ diagnosis: diagnosisOf({ evidence: [evidenceAt({ fact: "moon_phase<b>" })] }) }),
    ALL_PERMITS,
  );
  assert.match(odd, /moon_phase&lt;b&gt;/);
  assert.doesNotMatch(odd, /<b>/);
});

test("a verdict with no evidence says so rather than showing an empty table", () => {
  const html = serviceRecoveryDialog(
    proposalOf({ diagnosis: diagnosisOf({ evidence: [] }) }),
    ALL_PERMITS,
  );
  assert.match(html, /<div class="empty">No fact was recorded for this verdict<\/div>/);
});

// ---- the dependencies ----

test("each dependency says what it was last seen doing, and which to recover first", () => {
  const html = serviceRecoveryDialog(proposalOf(), ALL_PERMITS);
  assert.match(html, /postgresql\.service/);
  assert.match(html, new RegExp(`<span>${DEPENDENCY_STATE_TEXT.failed}</span>`));
  assert.match(html, new RegExp(`<span>${DEPENDENCY_STATE_TEXT.mounted}</span>`));
  assert.match(html, new RegExp(`<td>${DEPENDENCY_KIND_TEXT.mount}</td>`));
  assert.match(html, /<span>Recover this one first<\/span>/);
  // Said about exactly one dependency: the first one that is not up.
  assert.equal(html.match(/Recover this one first/g).length, 1);
  for (const word of [...Object.values(DEPENDENCY_KIND_TEXT), ...Object.values(DEPENDENCY_STATE_TEXT)]) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

test("dependencies the procedure left out are counted on screen", () => {
  const html = serviceRecoveryDialog(proposalOf({ dependenciesLeftOut: 3 }), ALL_PERMITS);
  assert.match(
    html,
    /<span>Dependencies this procedure does not check<\/span><span class="mono" data-i18n-skip>3<\/span>/,
  );
  assert.match(html, /This procedure checks the first four/);
  // A procedure that checks all of them says nothing about any being left out.
  assert.doesNotMatch(
    serviceRecoveryDialog(proposalOf(), ALL_PERMITS),
    /Dependencies this procedure does not check/,
  );
});

// ---- the allow list: three answers, and unknown is not "no" ----

test("the allow list answers allowed, not allowed, or not reported", () => {
  assert.deepEqual(Object.keys(ALLOW_LIST_TEXT).sort(), ["allowed", "not-allowed", "unknown"]);
  assert.equal(allowListState(allowedList()), "allowed");
  assert.equal(allowListState(allowedList({ allowed: false })), "not-allowed");
  assert.equal(allowListState({ known: false, allowed: false, setting: "", current: [] }), "unknown");
  assert.equal(allowListState(undefined), "unknown");
  for (const [key, word] of Object.entries(ALLOW_LIST_TEXT)) {
    const tone = ALLOW_LIST_TONES[key];
    assert.ok(GLYPH_TONES.has(tone), `the ${key} answer is shown in .${tone}, which has no glyph`);
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
  // Unknown is not "no", and the screen says so in those words.
  const unknown = serviceRecoveryDialog(
    proposalOf({ allowList: { known: false, allowed: false, setting: "KLOUDVIEW_ALLOWED_SERVICES", current: [] } }),
    ALL_PERMITS,
  );
  assert.match(unknown, new RegExp(`<span>${ALLOW_LIST_TEXT.unknown}</span>`));
  assert.match(unknown, /which is not the same as no/);
  assert.doesNotMatch(unknown, /PUT THIS LINE IN THE AGENT'S ENVIRONMENT FILE/);
});

test("a service this host does not allow shows the exact line to put in the agent's file", () => {
  const change = "KLOUDVIEW_ALLOWED_SERVICES=nginx.service,postgresql.service";
  const html = serviceRecoveryDialog(
    proposalOf({
      allowList: allowedList({
        allowed: false,
        current: ["postgresql.service"],
        change,
      }),
    }),
    ALL_PERMITS,
  );
  assert.match(html, new RegExp(`<span>${ALLOW_LIST_TEXT["not-allowed"]}</span>`));
  assert.match(html, /<label>PUT THIS LINE IN THE AGENT'S ENVIRONMENT FILE<\/label>/);
  assert.match(html, new RegExp(`<code data-i18n-skip>${change.replace(/\./g, "\\.")}</code>`));
  assert.match(html, new RegExp(`data-copy="${change.replace(/\./g, "\\.")}"`));
  // The setting the agent reads, and what it holds today, named beside it.
  assert.match(html, /KLOUDVIEW_ALLOWED_SERVICES/);
  assert.match(html, /postgresql\.service/);
  // A service that is allowed needs no line to change.
  assert.doesNotMatch(serviceRecoveryDialog(proposalOf(), ALL_PERMITS), /PUT THIS LINE IN THE AGENT'S ENVIRONMENT FILE/);
});

// ---- the database warning ----

test("a database service warns, lists what is known, and names what cannot be read", () => {
  const html = serviceRecoveryDialog(proposalOf({ database: databaseOf() }), ALL_PERMITS);
  assert.match(html, /<div>Restarting a database needs a second look<\/div>/);
  assert.match(html, /postgres/);
  assert.match(html, /\/var\/lib\/postgresql\/16\/main/);
  assert.match(html, new RegExp(`<span>${SITE_ROLE_TEXT.recovery}</span>`));
  assert.match(html, /<div>What this product cannot read about this database<\/div>/);
  for (const [key, sentence] of Object.entries(DATABASE_UNKNOWN_TEXT)) {
    assert.match(html, new RegExp(sentence.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")), key);
    assert.ok(ko[sentence], key);
    assert.notEqual(ko[sentence], sentence, key);
  }
  assert.deepEqual(Object.keys(DATABASE_UNKNOWN_TEXT).sort(), [
    "in-recovery",
    "protection-group",
    "standby",
  ]);
  // A service that runs no database warns about none.
  assert.doesNotMatch(serviceRecoveryDialog(proposalOf(), ALL_PERMITS), /Restarting a database needs a second look/);
});

test("a database whose data directory was not found says that, and an unknown this console has no words for is shown as sent", () => {
  const html = serviceRecoveryDialog(
    proposalOf({
      database: databaseOf({
        dataPaths: [],
        dataDirectoryUnknown: true,
        siteRole: "",
        confirmed: false,
        unknowns: ["hyperspace<b>: nobody knows"],
      }),
    }),
    ALL_PERMITS,
  );
  assert.match(html, /<div>The data directory of this database was not found<\/div>/);
  assert.match(html, /hyperspace&lt;b&gt;: nobody knows/);
  assert.doesNotMatch(html, /<b>/);
});

// ---- refusals ----

test("everything that would refuse this recovery is on screen before it is asked for", () => {
  const html = serviceRecoveryDialog(
    proposalOf({
      refusals: [
        { limit: "service_not_allowed", reason: "nginx.service is not on this host's allow list<b>" },
        { limit: "run_concurrency", reason: "another run is already working on node-01" },
      ],
    }),
    ALL_PERMITS,
  );
  assert.match(html, /<div>Would be refused<\/div>/);
  assert.match(html, /nginx\.service is not on this host&#39;s allow list&lt;b&gt;/);
  assert.match(html, /another run is already working on node-01/);
  assert.match(html, /service_not_allowed/);
  assert.doesNotMatch(html, /<b>/);
  assert.match(serviceRecoveryDialog(proposalOf(), ALL_PERMITS), /Nothing would be refused\./);
});

// ---- the procedure, in full ----

test("the whole procedure is readable before anybody approves any of it", () => {
  const html = serviceRecoveryDialog(proposalOf(), ALL_PERMITS);
  for (const step of procedureOf().steps) assert.match(html, new RegExp(step.name), step.name);
  // Every step says what it is, and a step with no kind is an action.
  assert.match(html, /<span class="status-pill">Approval<\/span>/);
  assert.match(html, /<span class="status-pill">Action<\/span>/);
  assert.match(html, /<span class="status-pill">Check<\/span>/);
  assert.match(html, /<span class="status-pill">Wait<\/span>/);
  // What a check reads, as a word with the thing it is about beside it.
  assert.match(
    html,
    new RegExp(
      `<span>${CONDITION_FACT_TEXT.service_active_for}</span><span class="mono" data-i18n-skip>nginx\\.service, 60s</span>`,
    ),
  );
  assert.match(html, new RegExp(`<span>${CONDITION_FACT_TEXT.agent_online}</span>`));
  assert.match(
    html,
    new RegExp(
      `<span>${CONDITION_FACT_TEXT.service_state}</span><span class="mono" data-i18n-skip>nginx\\.service = active</span>`,
    ),
  );
  // What the action is told to do, in the words the step carries.
  assert.match(
    html,
    new RegExp(`<span>${STEP_PARAMETER_TEXT.service}</span><span class="mono" data-i18n-skip>nginx\\.service</span>`),
  );
  assert.match(html, new RegExp(`<span>${STEP_PARAMETER_TEXT.priority}</span>`));
  // The window a log capture covers is a time, so it is read as one.
  assert.match(html, new RegExp(`<span>${STEP_PARAMETER_TEXT.since}</span><span class="mono">[^<]*2026[^<]*</span>`));
  // And what happens if a step fails, on every step rather than only the live one.
  assert.match(html, /<span>If this step fails<\/span><span>Stop the run and do nothing else<\/span>/);
  for (const word of [...Object.values(CONDITION_FACT_TEXT), ...Object.values(STEP_PARAMETER_TEXT)]) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

test("a check read the other way round says so", () => {
  const html = serviceRecoveryDialog(
    proposalOf({
      procedure: procedureOf({
        steps: [
          {
            name: "Check the port is free",
            kind: "verify",
            operation: "",
            onFailure: "stop",
            condition: { fact: "port_listening", port: 8080, negate: true },
          },
        ],
      }),
    }),
    ALL_PERMITS,
  );
  assert.match(html, /<span>How this check is read<\/span><span>The opposite of what it names<\/span>/);
  assert.doesNotMatch(serviceRecoveryDialog(proposalOf(), ALL_PERMITS), /How this check is read/);
});

test("a verdict with no built-in procedure says why, and offers nothing to press", () => {
  for (const verdict of ["running", "unknown"]) {
    const html = serviceRecoveryDialog(
      proposalOf({ procedure: null, diagnosis: diagnosisOf({ verdict }) }),
      ALL_PERMITS,
    );
    assert.match(html, new RegExp(NO_PROCEDURE_TEXT[verdict]), verdict);
    assert.doesNotMatch(html, /data-action="request-service-recovery"/, verdict);
    assert.doesNotMatch(html, /data-action="plan-service-recovery"/, verdict);
  }
  // A verdict that should have had one, but did not, still says something.
  const odd = serviceRecoveryDialog(
    proposalOf({ procedure: null, diagnosis: diagnosisOf({ verdict: "failed" }) }),
    ALL_PERMITS,
  );
  assert.match(odd, new RegExp(NO_PROCEDURE_TEXT.none));
  for (const word of Object.values(NO_PROCEDURE_TEXT)) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

// ---- the three things a person may press ----

test("the proposal offers a dry run, the request and the copy, and starts nothing by itself", () => {
  const html = serviceRecoveryDialog(proposalOf(), ALL_PERMITS);
  for (const action of ["plan-service-recovery", "request-service-recovery"]) {
    assert.match(
      html,
      new RegExp(`data-action="${action}" data-resource-id="node-01" data-service-name="nginx\\.service"`),
      action,
    );
  }
  // The request names the built-in it would run, so the handler needs nothing
  // the screen did not show.
  assert.match(html, /data-runbook-id="builtin\/service-restart"/);
  assert.match(html, /id="recovery-reason"/);
  assert.match(html, /Opening this screen starts nothing/);
});

// The copy posts the steps the person just read to POST /api/v1/runbooks. That
// was refused for every built-in until the server's allowlist carried
// logs.capture, since each one captures the service's logs before touching it.
// The server side is pinned by TestEveryBuiltinCanBeStoredAsARunbookOfYourOwn,
// which runs the real validator over all five. Copying is what the design asked
// for -- a procedure an operator can read in full, copy and adapt -- so the
// button being here is the requirement, and its absence was the stopgap.
test("a procedure can be copied, and the copy needs the grant to create one", () => {
  const html = serviceRecoveryDialog(proposalOf(), ALL_PERMITS);
  assert.match(html, /data-action="copy-service-procedure"/);
  assert.match(html, /Copy as an editable procedure/);
  // It writes, so it is held to the grant that writes, not to the read.
  assert.deepEqual(actionPermissions["copy-service-procedure"], ["runbooks", "create"]);
});

// What the copy actually posts. Every field here is one the server either
// refuses or accepts wrongly without complaint, and the markup test above only
// says the button is there.
test("the copy stores the steps that were read, at the risk those steps need", async () => {
  const { serviceProcedureCopy } = await import("../src/runbook-runs.js");
  const procedure = proposalOf().procedure;
  const copy = serviceProcedureCopy(procedure, "nginx.service");
  assert.deepEqual(copy.steps, procedure.steps, "the copy must carry the steps on screen");
  assert.match(copy.name, /nginx\.service$/);
  assert.match(copy.description, new RegExp(`${procedure.id} version ${procedure.version}`));
  // A restart step may only be stored at high risk, so a copy carrying one must
  // ask for it; the server refuses it otherwise and the copy would always fail.
  assert.equal(copy.risk, "high");
  // And a procedure that only reads is not stored as a dangerous one.
  const reads = serviceProcedureCopy(
    { id: "builtin/service-crash-loop", name: "Collect the evidence", version: 1, steps: [{ operation: "logs.capture" }] },
    "nginx.service",
  );
  assert.equal(reads.risk, "low");
  // The server holds a name to 128 characters, so a long unit name is cut
  // rather than making the copy fail.
  const long = serviceProcedureCopy({ name: "x".repeat(120), steps: [] }, "y".repeat(120));
  assert.equal(long.name.length, 128);
});

test("a control this identity may not press is disabled rather than failing on submit", () => {
  const html = serviceRecoveryDialog(proposalOf(), { plan: false, request: false, copy: false });
  for (const action of ["plan-service-recovery", "request-service-recovery", "copy-service-procedure"]) {
    assert.match(html, new RegExp(`data-action="${action}"[^>]*disabled`), action);
  }
  assert.doesNotMatch(serviceRecoveryDialog(proposalOf(), ALL_PERMITS), /disabled/);
});

// ---- the run's own page: what it was about ----

test("a recovery run says what was wrong when it was asked for, and that it is not read again", async () => {
  const { runbookRunPage } = await import("../src/runbook-runs.js");
  const html = runbookRunPage(recoveryRun(), "run-1");
  assert.match(html, /class="card-title">What this recovery is about</);
  assert.match(html, new RegExp(`<span>${DIAGNOSIS_TEXT.stopped}</span>`));
  assert.match(html, /nginx\.service/);
  assert.match(html, /systemd records no failure for its last run/);
  assert.match(
    html,
    /This is what the product read when this recovery was asked for\. It is not read again, so it is not what the service is doing now\./,
  );
  // A run that is about no one service has no such card.
  assert.doesNotMatch(runbookRunPage(recoveryRun({ subject: null }), "run-1"), /What this recovery is about/);
  assert.equal(recoverySubjectCard({}), "");
});

test("a recovery run with no recorded down time says systemd reported none", () => {
  const html = recoverySubjectCard(
    recoveryRun({ subject: { ...recoveryRun().subject, diagnosis: diagnosisOf({ downSince: null }) } }),
  );
  assert.match(html, /<span>systemd reports no time for this<\/span>/);
  assert.doesNotMatch(html, /<label>Down since, by the node's own clock<\/label><span class="mono">—<\/span>/);
});

// ---- the record ----

test("the record says which times were measured and which cannot be known, and why", () => {
  const html = recoveryRecordCard(recordOf(), "run-1");
  assert.match(html, /class="card-title">Recovery record</);
  for (const [key, label] of Object.entries(RECOVERY_TIME_TEXT)) {
    assert.match(html, new RegExp(`<td>${label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`), key);
  }
  // Six of the seven were measured here; the seventh cannot be known at all.
  assert.match(html, /<span>Measured<\/span>/);
  assert.match(html, /<span>Cannot be known<\/span>/);
  assert.match(html, /the failure began somewhere between two readings/);
  assert.equal(html.match(/<span>Cannot be known<\/span>/g).length, 1);
  assert.equal(html.match(/<span>Measured<\/span>/g).length, 6);
  // The node's clock is labelled wherever it appears, because it is not ours.
  assert.match(html, /<span>The node's own clock<\/span>/);
  for (const word of Object.values(RECOVERY_TIME_TEXT)) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

test("a time nobody measured is marked as such beside the reason the server gave", () => {
  const record = recordOf();
  const html = recoveryRecordCard(
    {
      ...record,
      times: {
        ...record.times,
        approved: null,
        provenRecovery: null,
        measured: ["requested", "failureSeen"],
        unknown: {
          ...record.times.unknown,
          approved: "nobody has approved this recovery yet.<b>",
          provenRecovery: "this recovery did not finish with every check passing.",
        },
      },
    },
    "run-1",
  );
  assert.equal(html.match(/<span>Cannot be known<\/span>/g).length, 3);
  assert.match(html, /nobody has approved this recovery yet\.&lt;b&gt;/);
  assert.doesNotMatch(html, /<b>/);
});

test("the measured list names the times it names, however the server spells them", () => {
  const measured = measuredTimes({
    measured: ["requested", "downSince, on the node's own clock", "failureSeen"],
  });
  assert.equal(measured.has("requested"), true);
  assert.equal(measured.has("downSince"), true);
  assert.equal(measured.has("failureSeen"), true);
  assert.equal(measured.has("approved"), false);
  assert.deepEqual([...measuredTimes({})], []);
});

test("the record carries every step with what it recorded, and who approved", () => {
  const html = recoveryRecordCard(recordOf(), "run-1");
  assert.match(html, /Restart the unit|Restart the service/);
  assert.match(html, /nginx\.service was restarted/);
  assert.match(html, /approved by bob/);
  assert.match(html, /<span>Approved by<\/span><span class="mono" data-i18n-skip>bob<\/span>/);
  assert.match(html, /the standby is not in play/);
  // A record with no step is still a record.
  assert.match(
    recoveryRecordCard(recordOf({ steps: [] }), "run-1"),
    /<div class="empty">This procedure has no steps<\/div>/,
  );
});

test("the record downloads as JSON and as CSV", () => {
  const html = recoveryRecordCard(recordOf(), "run-1");
  assert.match(html, /data-action="export-runbook-record" data-format="json" data-run-id="run-1"/);
  assert.match(html, /data-action="export-runbook-record" data-format="csv" data-run-id="run-1"/);
  assert.equal(recoveryRecordCard(null, "run-1"), "");
});

test("the run page draws the record it was given and nothing else", async () => {
  const { runbookRunPage } = await import("../src/runbook-runs.js");
  assert.match(runbookRunPage(recoveryRun(), "run-1", recordOf()), /class="card-title">Recovery record</);
  assert.doesNotMatch(runbookRunPage(recoveryRun(), "run-1"), /Recovery record/);
  // A record belonging to another run is not drawn on this one.
  assert.doesNotMatch(
    runbookRunPage(recoveryRun(), "run-1", recordOf({ run: { ...recordOf().run, id: "run-2" } })),
    /Recovery record/,
  );
});

// ---- escaping: every one of these values comes off a host ----

test("a hostile service name and a hostile reading stay text everywhere they are shown", () => {
  const service = 'evil" onmouseover="alert(1)<img src=x>.service';
  const proposal = proposalOf({
    service,
    diagnosis: diagnosisOf({
      service,
      summary: "evil<script>alert(1)</script>.service is stopped",
      evidence: [evidenceAt({ detail: '<img src=x onerror="alert(1)">' })],
      dependencies: [{ kind: "service", name: "<b>dep</b>.service", state: "failed", down: true }],
    }),
    allowList: allowedList({
      allowed: false,
      setting: 'KLOUDVIEW_ALLOWED_SERVICES" onload="alert(1)',
      current: ['<img src=x>'],
      change: 'KLOUDVIEW_ALLOWED_SERVICES=<img src=x>,evil".service',
    }),
    procedure: procedureOf({
      name: "Recover<b>",
      steps: [
        {
          name: "Restart the service<img src=x>",
          operation: "service.restart<b>",
          parameters: { service },
          onFailure: "handover",
        },
      ],
    }),
    database: databaseOf({ program: "postgres<b>", dataPaths: ['<img src=x>'] }),
    recoverFirst: "<b>dep</b>.service",
  });
  for (const html of [
    serviceRecoveryDialog(proposal, ALL_PERMITS),
    recoverySubjectCard(recoveryRun({ subject: { ...recoveryRun().subject, service, diagnosis: proposal.diagnosis, allowList: proposal.allowList, database: proposal.database } })),
  ]) {
    // The escaped text still reads "onerror=" as text; what must never appear
    // is a tag or an attribute the host opened, which the scan below checks.
    assert.doesNotMatch(html, /<img|<b>|<script/);
    assert.match(html, /&lt;img src=x&gt;/);
  }
  // Nothing a host wrote may close an attribute the console opened.
  const html = serviceRecoveryDialog(proposal, ALL_PERMITS);
  assert.deepEqual(
    [...html.matchAll(/<[a-zA-Z][\w-]*((?:[^>"']|"[^"]*")*)>/g)].flatMap(([, body]) =>
      [...body.matchAll(/([^\s"'=<>/]+)(\s*=\s*"[^"]*")?/g)].filter(([, name]) => /^on/i.test(name)),
    ),
    [],
  );
});

test("a hostile reading stays text in the record too", () => {
  const html = recoveryRecordCard(
    recordOf({
      steps: [
        {
          index: 0,
          name: "Restart<img src=x>",
          kind: "action",
          operation: "service.restart",
          status: "failed",
          evidence: '<img src=x onerror="alert(1)">',
          error: "<b>boom</b>",
        },
      ],
      run: { ...recordOf().run, approvals: [{ approvedBy: "<b>bob</b>", reason: "<img src=x>" }] },
    }),
    'run-1" onclick="alert(1)',
  );
  assert.doesNotMatch(html, /<img|<b>|<script/);
  assert.match(html, /&lt;img src=x&gt;/);
  assert.match(html, /data-run-id="run-1&quot; onclick=&quot;alert\(1\)"/);
});

test("the escaping scan still passes over the console's sources", () => {
  assert.ok(Object.keys(readSources()).includes("runbook-runs.js"));
  const hits = scan();
  assert.equal(hits.length, 0, `interpolate these through escapeHTML:\n${hits.join("\n")}`);
});

// ---- Korean: every word these screens add ----

const DICTIONARY_WORDS = (html) => [
  ...[...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<th[^>]*>([^<]+)<\/th>/g)].map((m) => m[1]),
  ...[...html.matchAll(/class="card-title">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="empty">([^<]+)</g)].map((m) => m[1]),
];

const EVERY_RECOVERY_VIEW = () =>
  [
    ...Object.keys(DIAGNOSIS_TEXT).map((verdict) =>
      serviceRecoveryDialog(proposalOf({ diagnosis: diagnosisOf({ verdict }) }), ALL_PERMITS),
    ),
    ...Object.keys(DIAGNOSIS_TEXT).map((verdict) =>
      serviceRecoveryDialog(proposalOf({ procedure: null, diagnosis: diagnosisOf({ verdict }) }), ALL_PERMITS),
    ),
    serviceRecoveryDialog(proposalOf({ database: databaseOf(), dependenciesLeftOut: 2 }), ALL_PERMITS),
    serviceRecoveryDialog(
      proposalOf({
        allowList: allowedList({ allowed: false, change: "KLOUDVIEW_ALLOWED_SERVICES=nginx.service" }),
        refusals: [{ limit: "service_not_allowed", reason: "not allowed" }],
      }),
      ALL_PERMITS,
    ),
    serviceRecoveryDialog(
      proposalOf({ allowList: { known: false, allowed: false, setting: "", current: [] } }),
      { plan: false, request: false },
    ),
    serviceRecoveryDialog(
      proposalOf({
        database: databaseOf({ dataPaths: [], dataDirectoryUnknown: true, confirmed: false, siteRole: "primary" }),
        diagnosis: diagnosisOf({ evidence: [], dependencies: [] }),
      }),
      ALL_PERMITS,
    ),
    recoverySubjectCard(recoveryRun()),
    recoverySubjectCard(
      recoveryRun({
        subject: { ...recoveryRun().subject, database: databaseOf(), diagnosis: diagnosisOf({ downSince: null }) },
      }),
    ),
    recoveryRecordCard(recordOf(), "run-1"),
    recoveryRecordCard(
      recordOf({
        times: { ...recordOf().times, approved: null, measured: ["requested"], unknown: { approved: "not yet." } },
        steps: [],
      }),
      "run-1",
    ),
  ].join("\n");

test("every word these recovery views add has Korean", () => {
  const words = new Set(DICTIONARY_WORDS(EVERY_RECOVERY_VIEW()));
  assert.ok(words.size > 30, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("the controls and headings these recovery views add have Korean", () => {
  const strings = [
    "Recover this service",
    "What this recovery is about",
    "Recovery record",
    "Request this recovery",
    "What is wrong",
    "In one sentence",
    "What was read",
    "What it said",
    "Where it came from",
    "When it was read",
    "What this service needs",
    "Restarting this service on this host",
    "The agent's own setting",
    "Allowed on this host today",
    "What this product cannot read about this database",
    "Restarting a database needs a second look",
    "The data directory of this database was not found",
    "Confirmed by an operator",
    "The site this node is in",
    "Opening this screen starts nothing. Nothing reaches the host until the recovery is requested and approved.",
    "This procedure checks the first four. The rest are listed above, and each can be recovered on its own.",
    "Why this recovery is needed",
    "Download the record",
    "Is it known?",
    "Recovery proposal failed",
    "Say why this recovery is needed",
    "A recovery is a written procedure and a reason. Say why before asking for one.",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});

// ---- where the action is offered ----

test("a service that is not running offers a recovery, and one that is does not", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const service = (over = {}) => ({
    name: "nginx.service",
    kind: "unit",
    state: "inactive",
    sub: "dead",
    statefulCandidate: "no",
    statefulReason: "",
    dataPaths: [],
    configPaths: [],
    operatorDataPaths: [],
    healthCheck: { type: "none", port: 0 },
    missing: false,
    ...over,
  });
  const report = (items) => ({ resourceId: "node-1", items, observedAt: null, truncated: false, status: "ok" });
  const stopped = servicesSection({}, report([service()]), "node-1");
  assert.match(
    stopped,
    /data-action="recover-service" data-resource-id="node-1" data-service-name="nginx\.service"/,
  );
  assert.match(stopped, />Recover this service</);
  const running = servicesSection({}, report([service({ state: "active", sub: "running" })]), "node-1");
  assert.doesNotMatch(running, /data-action="recover-service"/);
  // A hostile unit name stays inside its attribute.
  const hostile = servicesSection({}, report([service({ name: 'evil" onclick="alert(1)' })]), "node-1");
  assert.match(hostile, /data-service-name="evil&quot; onclick=&quot;alert\(1\)"/);
});

test("a service alert offers the same recovery, and an alert about anything else does not", async () => {
  const { alertsPage, state } = await loadApp(["alertsPage", "state"]);
  const alert = (over = {}) => ({
    id: "alert-1",
    ruleId: "rule-1",
    name: "Core service down",
    severity: "critical",
    status: "firing",
    resourceId: "node-01",
    summary: "nginx.service is failed",
    unit: "nginx.service",
    startedAt: "2026-12-29T01:00:00Z",
    updatedAt: "2026-12-29T01:00:00Z",
    ...over,
  });
  const before = [state.liveAlerts, state.liveAlertRules, state.alertsPicked, state.permissions];
  try {
    state.alertsPicked = [];
    state.permissions = {};
    state.liveAlertRules = [
      { id: "rule-1", name: "Core service down", kind: "service" },
      { id: "rule-2", name: "Disk full", kind: "metric" },
    ];
    state.liveAlerts = [alert()];
    assert.match(
      alertsPage(),
      /data-action="recover-service" data-resource-id="node-01" data-service-name="nginx\.service"/,
    );
    // A metric alert names no unit, and a port or mount alert names one that is
    // not a service, so neither offers a service recovery.
    state.liveAlerts = [alert({ ruleId: "rule-2", unit: "" })];
    assert.doesNotMatch(alertsPage(), /data-action="recover-service"/);
    state.liveAlerts = [alert({ ruleId: "rule-2", unit: "tcp/3306" })];
    assert.doesNotMatch(alertsPage(), /data-action="recover-service"/);
    // A resolved alert is history; there is nothing to recover from it.
    state.liveAlerts = [alert({ status: "resolved" })];
    assert.doesNotMatch(alertsPage(), /data-action="recover-service"/);
  } finally {
    [state.liveAlerts, state.liveAlertRules, state.alertsPicked, state.permissions] = before;
  }
});

test("each new control is gated by the permission its request needs", () => {
  assert.deepEqual(actionPermissions["recover-service"], ["services", "read"]);
  assert.deepEqual(actionPermissions["plan-service-recovery"], ["runbook-runs", "read"]);
  assert.deepEqual(actionPermissions["request-service-recovery"], ["runbook-runs", "create"]);
  assert.deepEqual(actionPermissions["export-runbook-record"], ["runbook-runs", "read"]);
  // Asking for a recovery is asking for a run, and the console must not gate it
  // any more loosely than it gates asking for one by hand.
  assert.deepEqual(
    actionPermissions["request-service-recovery"],
    actionPermissions["create-runbook-run"],
  );
});

// ---- reading the record beside the run ----

// Stands in for the server: answers each request with the next reply in turn
// and records what was asked for.
function server(reply) {
  const asked = [];
  globalThis.fetch = async (path) => {
    asked.push(path);
    return { ok: true, status: 200, json: async () => reply(path) };
  };
  return asked;
}

test("a recovery run's record is read beside it and unwrapped from the export envelope", async () => {
  const { loadRunbookRun, state } = await loadApp(["loadRunbookRun", "state"]);
  try {
    // The record is answered through the same export machinery every download
    // uses, so a console that read the body as the record would show none.
    const asked = server((path) =>
      path.endsWith("/record")
        ? { generatedAt: "2026-12-29T01:10:00Z", timezone: "Asia/Seoul", items: [recordOf()] }
        : recoveryRun(),
    );
    await loadRunbookRun("run-1");
    assert.deepEqual(asked, ["/api/v1/runbook-runs/run-1", "/api/v1/runbook-runs/run-1/record"]);
    assert.equal(state.selectedRunbookRecord.run.id, "run-1");
    assert.equal(state.selectedRunbookRecord.times.downSince, "2026-12-29T00:40:00Z");
    // Read once per move of the run, not once per refresh.
    asked.length = 0;
    await loadRunbookRun("run-1");
    assert.deepEqual(asked, ["/api/v1/runbook-runs/run-1"]);
    // A run that is about no one service has no record to read, and the record
    // of the run read a moment ago is dropped rather than drawn against it.
    asked.length = 0;
    server(() => recoveryRun({ id: "run-2", subject: null }));
    await loadRunbookRun("run-2");
    assert.equal(state.selectedRunbookRecord, null);
  } finally {
    state.selectedRunbookRun = null;
    state.selectedRunbookRecord = null;
  }
});
