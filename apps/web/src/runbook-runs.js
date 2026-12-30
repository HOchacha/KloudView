// The console view of a runbook run: a written procedure being carried out,
// step by step, read by whoever is on duty while it happens.
//
// A run is an ordered list of steps and a cursor into them. Every word this
// view shows about a state is a lookup in one of the tables below, so a state
// the server adds later reads as itself rather than as a colour with no word,
// and so one reader of this file sees the whole vocabulary at once.
//
// Every function here is pure: it takes the record the server sent and returns
// HTML. Nothing reads console state, so a run reads the same whether it was
// drawn by the page, by the poll that keeps it live, or by a test.
//
// One convention holds the Korean together: a bare <span> always holds a word
// from the dictionary, and anything carrying somebody's text is classed or
// marked data-i18n-skip. The sometimes-redundant inner <span> around a word is
// there for that reason, and a test reads every bare span back out of these
// views and fails when one of them has no Korean.
import { card, icon, pageHead } from "./components.js";
import { formatDateTime, formatSpan, formatWhen } from "./i18n.js";
import { fenceAttestationCards } from "./power-fencing.js";
import { escapeHTML } from "./ui.js";

// A run's own state. Only the four classes styles.css gives a glyph may be
// used: a state told apart by colour alone is not told apart at all.
export const RUN_STATUS_TONES = {
  awaiting_approval: "warn",
  running: "info",
  waiting: "warn",
  needs_person: "critical",
  succeeded: "ok",
  failed: "critical",
  stopped: "unknown",
};
export const RUN_STATUS_TEXT = {
  awaiting_approval: "Waiting for approval",
  running: "Running",
  waiting: "Waiting",
  needs_person: "Needs a person",
  succeeded: "Succeeded",
  failed: "Failed",
  stopped: "Stopped",
};

// Where one step was left. "No answer" is the honest reading of `unknown`: the
// step was sent and nothing came back, which is not the same as it failing.
export const STEP_STATUS_TONES = {
  pending: "unknown",
  running: "info",
  dispatched: "info",
  succeeded: "ok",
  failed: "critical",
  skipped: "unknown",
  unknown: "warn",
  undone: "warn",
  stopped: "unknown",
};
export const STEP_STATUS_TEXT = {
  pending: "Not started",
  running: "Running",
  dispatched: "Sent to the agent",
  succeeded: "Succeeded",
  failed: "Failed",
  skipped: "Skipped",
  unknown: "No answer",
  undone: "Undone",
  stopped: "Stopped",
};

// What a step is, in the words the procedure was written in.
export const STEP_KIND_TEXT = {
  action: "Action",
  wait: "Wait",
  verify: "Check",
  approval: "Approval",
  branch: "Branch",
  notify: "Notify",
};

// What happens if the step goes wrong. Shown on the step that is running,
// because that is the question asked while it runs.
export const FAILURE_POLICY_TEXT = {
  handover: "Stop and hand over to a person",
  // Not "Stop the run": that is what the button says, and a consequence and a
  // command must not share a dictionary key.
  stop: "Stop the run and do nothing else",
  undo: "Undo the steps already done",
};
// The server's documented default for a step that names no policy.
const DEFAULT_FAILURE_POLICY = "handover";

// The three things a step can be to the person reading the list.
export const STEP_MARKS = {
  now: "Happening now",
  next: "Next",
  person: "Needs you",
};

// A check resting until a reading taken after the action before it lands. The
// engine reports such a step as running, which is the one thing it is not: no
// request is out to the host, nothing has failed, and nobody need act. Shown
// in the same class as running, because nothing is wrong.
export const WAITING_FOR_READING_TEXT = "Waiting for a new reading";

// The three ways out of a run the engine handed over, in the order a person
// reads them. The button says the act; the line under it says what reaches
// the host, because "again" really does run the action a second time and must
// not be read as asking the engine to look again.
export const OBSERVE_CHOICE_TEXT = {
  continue: "Carry on from the next step",
  again: "Run this step on the host again",
  stop: "Record this and stop the run",
};
export const OBSERVE_CHOICE_CONSEQUENCE = {
  continue:
    "The step did take effect. Nothing more is sent to the host for it, and the run carries on from the next step.",
  again:
    "The step did not take effect. The action is sent to the host a second time, under a new key, so it really does run again.",
  // The same sentence the stop button is written with: one consequence, one
  // way of saying it, whichever control reaches it.
  stop: "This stops the run where it is. Steps already done are not undone, and the run cannot be restarted.",
};

// A run is live while the procedure can still do something. The stop button
// belongs on exactly these states and on no others.
const LIVE_STATUSES = ["awaiting_approval", "running", "waiting", "needs_person"];
export const runIsLive = (run) => LIVE_STATUSES.includes(run?.status || "");

// Statuses that mean a person has to act before anything else happens.
const PERSON_STATUSES = ["awaiting_approval", "needs_person"];

// Whether the run is already out of its total time, which is the only state
// the server takes an extension in. Read from the run's own deadline against
// this machine's clock; the server's clock has the last word and says so by
// refusing with run_past_deadline.
export const runPastDeadline = (run, now = Date.now()) => {
  const at = Date.parse(run?.deadlineAt ?? "");
  return Number.isFinite(at) && at <= now;
};

const steps = (run) => (run?.steps || []);

// Which step is happening now, as a position in the list, or -1.
//
// What a step says about itself outranks the cursor: a step reporting running
// or dispatched is the one the fleet is working on. The cursor answers for a
// live run whose current step has not started reporting yet, which is what a
// run waiting on approval or on a person looks like.
export function currentStepIndex(run) {
  const list = steps(run);
  const underway = list.findIndex((s) => s.status === "running" || s.status === "dispatched");
  if (underway >= 0) return underway;
  if (!runIsLive(run)) return -1;
  const cursor = Number(run?.cursor ?? -1);
  return cursor >= 0 && cursor < list.length ? cursor : -1;
}

// The step that comes after the one happening now: the first one still to be
// started. A finished run has none.
function nextStepIndex(run) {
  const current = currentStepIndex(run);
  if (current < 0) return -1;
  return steps(run).findIndex((s, at) => at > current && s.status === "pending");
}

// Whether the step happening now is waiting on a person rather than on a host.
const needsPerson = (run, step) =>
  PERSON_STATUSES.includes(run?.status || "") || step?.kind === "approval";

// What this step is to the reader right now: one of STEP_MARKS, or nothing.
function stepMark(run, at) {
  const current = currentStepIndex(run);
  if (at === current) return needsPerson(run, steps(run)[at]) ? STEP_MARKS.person : STEP_MARKS.now;
  if (at === nextStepIndex(run)) return STEP_MARKS.next;
  return "";
}

// A state as a word with the glyph its class carries. A state this console has
// no word for is shown as the server sent it rather than as a blank.
const toneMark = (tone, word) =>
  `<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`;
const runStatusMark = (status) =>
  toneMark(RUN_STATUS_TONES[status] || "unknown", RUN_STATUS_TEXT[status] || escapeHTML(status || ""));
const stepStatusMark = (status) =>
  toneMark(STEP_STATUS_TONES[status] || "unknown", STEP_STATUS_TEXT[status] || escapeHTML(status || ""));
const statusCell = (tone, word) => `<td class="${tone}"><i class="dot"></i><span>${word}</span></td>`;

// A labelled line. The label is a word from the dictionary; the value is
// whoever's text it is, escaped and left in the language it was typed in.
const fact = (label, value) =>
  `<div class="run-fact"><span>${label}</span><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
// The same, for a value a formatter wrote, which is already in the reader's
// language and must not be escaped twice.
const factAt = (label, formatted) =>
  `<div class="run-fact"><span>${label}</span><span class="mono">${formatted}</span></div>`;
const spec = (label, value) =>
  `<div class="spec"><label>${label}</label><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
const specAt = (label, formatted) =>
  `<div class="spec"><label>${label}</label><span class="mono">${formatted}</span></div>`;
const specMark = (label, markup) =>
  `<div class="spec"><label>${label}</label><span>${markup}</span></div>`;

const targetLabel = (run) => (run?.targetIds || []).join(", ") || "—";

// Which parts of the record this reader is not allowed to see. A filtered
// record with nothing beside it reads as the whole record, which is the wrong
// thing to believe while deciding whether to stop a run.
const hiddenNotice = (run) =>
  run?.partial
    ? `<div class="warning-box"><div>Parts of this record are hidden from you, so what is below is not the whole run.</div>${
        Number(run.hiddenTargets || 0)
          ? `<div class="run-fact"><span>Targets outside your scope</span><span class="mono" data-i18n-skip>${Number(run.hiddenTargets)}</span></div>`
          : ""
      }</div>`
    : "";

// The bar that stays on screen while the run is live: what state it is in,
// which step that is, and the way to stop it. Sticky, because the answer to
// "how do I stop this" must not be somewhere the operator has to scroll to.
function liveBar(run) {
  if (!runIsLive(run)) return "";
  const at = currentStepIndex(run);
  const step = steps(run)[at];
  const mark = stepMark(run, at);
  return `<div class="run-live-bar">${runStatusMark(run.status)}<div class="run-live-step">${
    step
      ? `<span>${mark}</span><b data-i18n-skip>${escapeHTML(step.name || "")}</b>`
      : `<span>Steps</span><b data-i18n-skip>${steps(run).length}</b>`
  }</div><button class="btn btn-danger" data-action="stop-runbook-run" data-target-name="${escapeHTML(run.runbookName || "")}" data-run-id="${escapeHTML(run.id || "")}">Stop the run</button></div>`;
}

// One step: what it is, where it was left, and the evidence it left behind.
// The step happening now carries its failure policy, because that is what will
// happen next if it goes wrong.
function stepBlock(run, step, at) {
  const mark = stepMark(run, at);
  const current = at === currentStepIndex(run);
  // A step resting on a reading nobody has taken yet. Its evidence is what it
  // is waiting for rather than what it found, so the line is labelled as that.
  const waiting = step.waitingForNewReading === true;
  const policy = current
    ? `<div class="run-fact"><span>If this step fails</span><span>${
        FAILURE_POLICY_TEXT[step.onFailure || DEFAULT_FAILURE_POLICY] ||
        escapeHTML(step.onFailure || "")
      }</span></div>`
    : "";
  const facts = [
    step.evidence ? fact(waiting ? "Waiting for" : "Evidence", step.evidence) : "",
    step.error ? fact("Error", step.error) : "",
    step.decision ? fact("Decision", step.decision) : "",
    // What the person wrote, in their own words, under the decision this
    // product made from it. A choice of three buttons cannot say why somebody
    // made it, and the words are the answer to the question anybody reading a
    // switchover asks first.
    step.observation
      ? fact(
          "In their own words",
          `${step.observation}${step.observedBy ? ` \u2014 ${step.observedBy}` : ""}`,
        )
      : "",
    Number(step.attempts || 0) > 1 ? fact("Attempts", String(Number(step.attempts))) : "",
    step.startedAt ? factAt("Started", formatWhen(step.startedAt)) : "",
    step.finishedAt ? factAt("Finished", formatWhen(step.finishedAt)) : "",
    current && step.deadlineAt ? factAt("Deadline", formatDateTime(step.deadlineAt)) : "",
    policy,
  ].join("");
  return `<li class="step run-step${current ? " current" : ""}"><div class="step-head"><span class="run-step-no mono" data-i18n-skip>${Number(at) + 1}</span>${
    mark ? `<span class="run-step-mark"><span>${mark}</span></span>` : ""
  }<b data-i18n-skip>${escapeHTML(step.name || "")}</b><span class="status-pill">${
    STEP_KIND_TEXT[step.kind] || escapeHTML(step.kind || "")
  }</span><span class="mono muted" data-i18n-skip>${escapeHTML(step.operation || "")}</span><span style="margin-left:auto">${
    waiting ? toneMark("info", WAITING_FOR_READING_TEXT) : stepStatusMark(step.status)
  }</span></div>${facts ? `<div class="step-result">${facts}</div>` : ""}</li>`;
}

// What a run is waiting for approval on: the version of the procedure, the
// hosts it would touch, and how long the approval stays good for.
function approvalCard(run) {
  const approval = run.approval;
  if (run.status !== "awaiting_approval" || !approval) return "";
  return (
    card(
      "Approval",
      `<div class="spec-grid">${spec("Procedure version", String(Number(run.runbookVersion || 0)))}${spec(
        "Targets",
        targetLabel(run),
      )}${specAt("Approval expires", formatDateTime(approval.expiresAt))}${spec(
        "Requested by",
        approval.requestedBy || run.requestedBy || "—",
      )}</div><div class="card-body">${
        run.reason ? fact("Why this run is needed", run.reason) : ""
      }${customerDataBasisFact(run)}<button class="btn btn-primary" data-action="approve-runbook-run" data-run-id="${escapeHTML(run.id || "")}">Approve this run</button></div>`,
    ) + `<div style="height:12px"></div>`
  );
}

// The reading the engine stopped on: the step it was carrying out, what it
// reported, and when it was last heard from. Shared by the card and the
// dialog, because a choice made from the page behind a dialog is a choice made
// from memory.
function lastKnown(run) {
  const step = steps(run)[currentStepIndex(run)];
  const reading =
    (step?.error ? fact("Error", step.error) : "") + (step?.evidence ? fact("Evidence", step.evidence) : "");
  return {
    step,
    // A step that came back unknown often carries neither, which is itself the
    // thing to know: the engine has nothing to offer and the host must be
    // looked at.
    reading:
      reading ||
      `<div class="field-hint">The engine recorded nothing about how this step ended.</div>`,
  };
}

// A run the engine handed over, because it could not tell whether the host was
// touched. Led by the last thing it knew, with the three choices beside that
// reading: a choice is only as good as the evidence it was made from.
function needsPersonCard(run) {
  if (run.status !== "needs_person") return "";
  const { step, reading } = lastKnown(run);
  const choice = (key) =>
    `<div class="run-choice"><button class="btn ${
      key === "continue" ? "btn-primary" : "btn-danger"
    }" data-action="observe-runbook-run" data-choice="${key}" data-run-id="${escapeHTML(
      run.id || "",
    )}">${OBSERVE_CHOICE_TEXT[key]}</button><div class="field-hint">${
      OBSERVE_CHOICE_CONSEQUENCE[key]
    }</div></div>`;
  return (
    card(
      "A person has to decide",
      `<div class="spec-grid">${specMark("Status", stepStatusMark(step?.status))}${spec(
        "Step",
        step?.name || "—",
      )}${specAt("Last seen", formatDateTime(step?.finishedAt))}</div><div class="card-body">${reading}<div class="run-choices">${Object.keys(
        OBSERVE_CHOICE_TEXT,
      )
        .map(choice)
        .join("")}</div></div>`,
    ) + `<div style="height:12px"></div>`
  );
}

// What one choice is about to do, written at the moment of choosing it. The
// extension is asked for only where the run is already out of time, because
// that is the only state the server takes one in.
export function observeRunConfirm(run, choice, extendable = false) {
  const { step, reading } = lastKnown(run);
  return (
    `<p class="confirm-target"><strong>${escapeHTML(run?.runbookName || run?.id || "")}</strong></p>` +
    `<p>${OBSERVE_CHOICE_CONSEQUENCE[choice] || ""}</p>` +
    `<div class="spec-grid">${spec("Step", step?.name || "—")}${specAt(
      "Last seen",
      formatDateTime(step?.finishedAt),
    )}</div><div class="card-body">${reading}</div>` +
    `<div class="form-row"><label>WHAT YOU FOUND</label><textarea id="run-observation" maxlength="500" placeholder="Say what you found on the host"></textarea></div>` +
    (extendable
      ? `<div class="form-row"><label>EXTEND BY (SECONDS)</label><input id="run-extend-seconds" type="number" min="1" step="1"><div class="field-hint">This run has passed its time limit, so it needs more time before it can go on. No run may go past four hours from when it started.</div></div>`
      : "")
  );
}

// After a stop: who stopped it and why. What it left behind is the step list
// below, where every step carries the state it was left in.
function stoppedCard(run) {
  if (run.status !== "stopped") return "";
  return (
    card(
      "Stopped",
      `<div class="card-body">${fact("Stopped by", run.stoppedBy || "—")}${fact(
        "Reason",
        run.stopReason || "—",
      )}${factAt("Finished", formatDateTime(run.finishedAt))}<div class="field-hint">Steps already done were not undone. Each step below says where it was left.</div></div>`,
    ) + `<div style="height:12px"></div>`
  );
}

// One run on its own page. `run` is null until the record arrives, which is
// what a pasted link looks like before its fetch lands. `record` is the
// recovery record, which only a run that says what it was about has; it is
// drawn only when it belongs to this run, so a record left over from the run
// read a moment ago is never shown against this one.
//
// `fenceWords` is where each server this run touches stands on two people's
// word that it is off, for a procedure with a step that rests on one. It is
// filtered to this run for the same reason the record is.
export function runbookRunPage(run, id = "", record = null, fenceWords = []) {
  const crumb = `<div class="breadcrumb"><button class="link" data-page="runbook-runs">Runs</button> / <span data-i18n-skip>${escapeHTML(
    run?.id || id,
  )}</span></div>`;
  if (!run)
    return (
      crumb +
      pageHead(escapeHTML(id), "Reading this run…", "", true) +
      card("Steps", `<div class="card-body"><div class="empty">Reading this run…</div></div>`)
    );
  const at = currentStepIndex(run);
  const next = nextStepIndex(run);
  const list = steps(run);
  const report = run.groupId
    ? `<button class="btn" data-dr-report="switch" data-report-id="${escapeHTML(run.id || "")}">Report</button>`
    : "";
  const downloads = `${report}<button class="btn" data-action="export-runbook-run" data-format="json" data-run-id="${escapeHTML(
    run.id || "",
  )}">${icon("download")}Download JSON</button><button class="btn" data-action="export-runbook-run" data-format="csv" data-run-id="${escapeHTML(
    run.id || "",
  )}">${icon("download")}Download CSV</button>`;
  const standing = card(
    "Where this run stands",
    `<div class="spec-grid">${specMark("Status", runStatusMark(run.status))}${spec(
      "Procedure version",
      String(Number(run.runbookVersion || 0)),
    )}${spec("Targets", targetLabel(run))}${spec("Requested by", run.requestedBy || "—")}${specAt(
      "Started",
      formatDateTime(run.startedAt),
    )}${specAt("Deadline", formatDateTime(run.deadlineAt))}${
      at >= 0 && list[at] ? spec(stepMark(run, at), list[at].name || "") : ""
    }${next >= 0 && list[next] ? spec(STEP_MARKS.next, list[next].name || "") : ""}</div>${
      run.reason || run.customerDataBasis
        ? `<div class="card-body">${run.reason ? fact("Why this run is needed", run.reason) : ""}${customerDataBasisFact(run)}</div>`
        : ""
    }`,
  );
  return (
    crumb +
    pageHead(
      escapeHTML(run.runbookName || run.runbookId || ""),
      `<span data-i18n-skip>${escapeHTML(run.runbookId || "")}</span>`,
      downloads,
      true,
    ) +
    liveBar(run) +
    hiddenNotice(run) +
    standing +
    `<div style="height:12px"></div>` +
    needsPersonCard(run) +
    approvalCard(run) +
    stoppedCard(run) +
    recoverySubjectCard(run) +
    (record && record.run?.id === run.id
      ? recoveryRecordCard(record, run.id) + `<div style="height:12px"></div>`
      : "") +
    fenceAttestationCards(fenceWords, run.id) +
    card(
      "Steps",
      list.length
        ? `<div class="card-body"><ol class="run-steps">${list
            .map((step, index) => stepBlock(run, step, index))
            .join("")}</ol></div>`
        : `<div class="card-body"><div class="empty">This procedure has no steps</div></div>`,
    )
  );
}

// The list a person lands on. Live runs lead: a run that still needs somebody
// matters more than one that finished yesterday, whatever their timestamps say.
export function runbookRunsPage(runs = []) {
  const ordered = [...runs].sort(
    (a, b) =>
      Number(runIsLive(b)) - Number(runIsLive(a)) ||
      String(b.updatedAt || "").localeCompare(String(a.updatedAt || "")),
  );
  const row = (run) => {
    const at = currentStepIndex(run);
    const step = steps(run)[at];
    return `<tr data-runbook-run="${escapeHTML(run.id || "")}"><td><div class="resource"><span class="resource-icon">RN</span><div><span data-i18n-skip>${escapeHTML(
      run.runbookName || run.runbookId || "",
    )}</span><div class="muted mono" data-i18n-skip>${escapeHTML(run.id || "")}</div></div></div></td>${statusCell(
      RUN_STATUS_TONES[run.status] || "unknown",
      RUN_STATUS_TEXT[run.status] || escapeHTML(run.status || ""),
    )}<td>${
      step
        ? `<span class="muted">${stepMark(run, at)}</span> <span data-i18n-skip>${escapeHTML(step.name || "")}</span>`
        : '<span class="muted">—</span>'
    }</td><td class="mono" data-i18n-skip>${escapeHTML(targetLabel(run))}</td><td data-i18n-skip>${escapeHTML(
      run.requestedBy || "—",
    )}</td><td class="mono muted">${formatWhen(run.updatedAt || run.createdAt)}</td><td>${
      run.partial ? `<span class="status-pill warn"><span>Parts hidden</span></span> ` : ""
    }<button class="btn btn-sm" data-runbook-run="${escapeHTML(run.id || "")}">Open</button></td></tr>`;
  };
  return (
    pageHead(
      "Runs",
      "Procedures carried out step by step, with a stop button on every live run",
      `<button class="btn" data-action="plan-runbook-run">Dry run</button><button class="btn btn-primary" data-action="create-runbook-run">+ Request a run</button>`,
    ) +
    card(
      "Runs",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Procedure</th><th>Status</th><th>Happening now</th><th>Targets</th><th>Requested by</th><th>Updated</th><th>Actions</th></tr></thead><tbody>${
        ordered.length
          ? ordered.map(row).join("")
          : '<tr><td colspan="7"><div class="empty">No runs</div></td></tr>'
      }</tbody></table></div>`,
    )
  );
}

// The dry run: what each step would do, what it would check, and what would be
// refused, with nothing started.
export function runbookRunPlanView(plan) {
  const list = plan?.steps || [];
  const refusals = plan?.refusals || [];
  const block = (step, at) =>
    `<li class="step run-step"><div class="step-head"><span class="run-step-no mono" data-i18n-skip>${
      Number(at) + 1
    }</span><b data-i18n-skip>${escapeHTML(step.name || "")}</b><span class="status-pill">${
      STEP_KIND_TEXT[step.kind] || escapeHTML(step.kind || "")
    }</span><span class="mono muted" data-i18n-skip>${escapeHTML(step.operation || "")}</span></div><div class="step-result">${
      fact("Targets", (step.targetIds || []).join(", ") || "—") +
      (step.checks ? fact("What would be checked", step.checks) : "") +
      // A check the engine will not read off a fact collected before the step
      // in front of it. Said here so an operator reading the plan knows the
      // run will rest on it rather than pass on what it already holds.
      (step.waitsForNewReading
        ? `<div class="run-fact"><span>What this check waits for</span><span>A reading taken after the step before it</span></div>`
        : "") +
      `<div class="run-fact"><span>If this step fails</span><span>${
        FAILURE_POLICY_TEXT[step.onFailure || DEFAULT_FAILURE_POLICY] ||
        escapeHTML(step.onFailure || "")
      }</span></div>` +
      factAt("Deadline", formatSpan(Number(step.timeoutSeconds || 0))) +
      (step.refusal
        ? `<div class="run-fact"><span>Would be refused</span><span class="critical" data-i18n-skip>${escapeHTML(step.refusal)}</span></div>`
        : "")
    }</div></li>`;
  return (
    `<p>Nothing has been started. Request the run to carry it out.</p>` +
    (list.length
      ? `<ol class="run-steps">${list.map(block).join("")}</ol>`
      : `<div class="empty">This procedure has no steps</div>`) +
    // The same block the recovery dialog shows, because it is the same answer
    // from the same function on the server: each refusal is a limit and the
    // sentence that names the host, what it cannot do and what to do about it.
    // Read as a bare string, every one of them printed as [object Object], so
    // a node without the privileged helper refused a run for no stated reason.
    refusalsBlock(refusals)
  );
}

// The confirmation a stop is written into. Led by the name of the run, as the
// console's other destructive dialogs are.
export function stopRunConfirm(run) {
  return (
    `<p class="confirm-target"><strong>${escapeHTML(run?.runbookName || run?.id || "")}</strong></p>` +
    `<p>This stops the run where it is. Steps already done are not undone, and the run cannot be restarted.</p>` +
    `<div class="spec-grid">${specMark("Status", runStatusMark(run?.status))}${spec(
      "Targets",
      targetLabel(run),
    )}</div>` +
    `<div class="form-row"><label>REASON</label><textarea id="run-stop-reason" maxlength="500" placeholder="Say why this run is being stopped"></textarea></div>`
  );
}

// What is being approved, shown at the moment of approving it rather than on
// the page behind the dialog.
export function approveRunConfirm(run) {
  return (
    `<p class="confirm-target"><strong>${escapeHTML(run?.runbookName || run?.id || "")}</strong></p>` +
    `<div class="spec-grid">${spec(
      "Procedure version",
      String(Number(run?.runbookVersion || 0)),
    )}${spec("Targets", targetLabel(run))}${specAt(
      "Approval expires",
      formatDateTime(run?.approval?.expiresAt),
    )}${spec("Requested by", run?.approval?.requestedBy || run?.requestedBy || "—")}</div>` +
    (run?.reason ? `<div class="card-body">${fact("Why this run is needed", run.reason)}</div>` : "") +
    `<div class="form-row"><label>REASON</label><textarea id="run-approve-reason" maxlength="500" placeholder="Say why this run is approved"></textarea></div>`
  );
}

// What the person who asked for a drill recorded about restoring a copy of
// real customer data, shown wherever the approver and the reader of the record
// see why the run was asked for. It is somebody's own words about a rule this
// product does not interpret, so it is escaped, marked and shown as given.
export const customerDataBasisFact = (run) =>
  run?.customerDataBasis
    ? fact("Basis for restoring customer data (제13조제1항제8호)", run.customerDataBasis)
    : "";

// Whether a procedure starts a restore drill, read off the steps the server
// sent. A drill is the one action that writes a copy of real customer data
// onto a host, and the form asks a question about that before it is asked for.
export const procedureStartsADrill = (runbook) =>
  (runbook?.steps || []).some((step) => step?.operation === "drill.start");

// What 전자금융감독규정 제13조제1항제8호 says, in the words the server refuses a
// drill with, and the question this product asks instead of answering it.
//
// The rule is shown here rather than linked, because the point of asking is
// that it is read. Both languages are written out: the Korean is not a
// translation of the English made at render time, it is the rule in the
// language its own readers are held to it in, and the dictionary carries
// neither -- i18n.js would have to hold a paragraph.
export const CUSTOMER_DATA_RULE =
  "전자금융감독규정 제13조제1항제8호 forbids using customer information in a test, allowing it only for a corporate " +
  "customer who has consented as the 금융감독원장 prescribes, or where the use is unavoidable and the information is " +
  "converted before use and deleted the moment the test ends. A restore drill restores real customer data, " +
  "unconverted, and deletes it when the drill finishes. 제13조제1항제7호 of the same article obliges this institution " +
  "to verify its important backup data periodically, which is what a drill does. " +
  "Whether a restore drill is a test under 제8호 is for this institution and its regulator to decide, and KloudView " +
  "does not decide it. Record below, in your own words, on what basis this drill is allowed. " +
  "What you write is kept on the run, on the drill record and in the audit log, and nothing here reads it.";

export const CUSTOMER_DATA_RULE_KOREAN =
  "전자금융감독규정 제13조제1항제8호는 테스트 시 이용자 정보 사용을 금지하며, 법인인 이용자가 금융감독원장이 정하는 바에 따라 동의한 경우와, " +
  "사용이 불가피하여 이용자 정보를 변환해 쓰고 테스트 종료 즉시 삭제하는 경우만 예외로 둡니다. 복원 훈련은 실제 이용자 정보를 변환 없이 " +
  "복원하고 훈련이 끝나면 삭제합니다. 제13조제1항제7호는 주요 백업 전산자료를 정기적으로 검증하도록 의무화하며, 복원 훈련이 하는 일이 그것입니다. " +
  "복원 훈련이 제8호의 테스트에 해당하는지는 해당 금융회사와 감독기관이 판단할 사항이며 KloudView는 판단하지 않습니다. " +
  "이 훈련이 어떤 근거로 허용되는지 아래에 직접 적어 주십시오. 적어 주신 내용은 실행 기록·훈련 기록·감사 로그에 그대로 남으며, " +
  "이 제품은 그 내용을 읽거나 평가하지 않습니다.";

// The block the request form carries when the procedure starts a drill. It is
// hidden rather than absent for a procedure that does not, so the one listener
// the dialog wires can show it without rebuilding the form.
export const customerDataFields = (hidden) =>
  `<div class="form-row" id="run-customer-data" ${hidden ? "hidden" : ""}>` +
  `<label>CUSTOMER DATA</label>` +
  `<div class="warning-box"><div>This restores a copy of real customer data</div>` +
  `<div class="run-fact"><span data-i18n-skip>${escapeHTML(CUSTOMER_DATA_RULE)}</span></div>` +
  `<div class="run-fact"><span data-i18n-skip>${escapeHTML(CUSTOMER_DATA_RULE_KOREAN)}</span></div></div>` +
  `<textarea id="run-customer-data-basis" maxlength="1000" placeholder="On what basis is this drill allowed?"></textarea>` +
  `</div>`;

// The form a run is asked for with, shared by the request and the dry run.
export function requestRunFields(runbooks = [], targets = []) {
  const options = (items) =>
    items
      .map(
        (item) =>
          `<option value="${escapeHTML(item.id || "")}">${escapeHTML(item.name || item.id || "")}</option>`,
      )
      .join("");
  return (
    `<div class="form-row"><label>PROCEDURE</label><select id="run-runbook">${options(runbooks)}</select></div>` +
    `<div class="form-row"><label>TARGETS</label><select id="run-targets" multiple size="6">${options(
      targets,
    )}</select></div>` +
    `<div class="form-row"><label>REASON</label><textarea id="run-reason" maxlength="500" placeholder="Why this run is needed"></textarea></div>` +
    customerDataFields(!procedureStartsADrill(runbooks[0]))
  );
}

// ---------------------------------------------------------------------------
// Service recovery: the proposal an operator approves, and what the run leaves
// behind.
//
// The same three rules hold here as above. Every state is a word from one of
// the tables below, so a verdict or a state the server adds later reads as
// itself rather than as a colour with no word. Every value that came off a
// host -- a unit name, a reading, the allow-list line, a refusal -- is escaped
// and marked, because a node that is compromised writes those strings. And a
// time the node's own clock said is labelled as the node's, because nothing
// here compares it with the server's.
//
// One more rule is this feature's own: silence is never an answer. What the
// product could not read is named in words, so nobody reads a quiet screen as
// "everything else was fine".

// The verdict, in a word. Only the four classes styles.css gives a glyph may
// be used.
export const DIAGNOSIS_TONES = {
  running: "ok",
  stopped: "warn",
  failed: "critical",
  "crash-loop": "critical",
  "dependency-down": "warn",
  "resource-exhausted": "critical",
  unknown: "unknown",
};
export const DIAGNOSIS_TEXT = {
  running: "Running",
  stopped: "Stopped",
  failed: "Failed",
  "crash-loop": "Restarting over and over",
  "dependency-down": "Something it needs is down",
  "resource-exhausted": "The node is out of disk or memory",
  unknown: "Not known",
};

// What each fact a verdict rests on was a reading of. One key per thing the
// product reads, so a row of the evidence table is one word and one reading.
export const EVIDENCE_FACT_TEXT = {
  service_state: "What systemd says it is doing",
  service_result: "What systemd recorded for the last run",
  service_restarts: "How many times systemd restarted it",
  service_active_since: "Since when it has been up",
  service_inactive_since: "Since when it has been down",
  unit_file_state: "Whether the unit is enabled",
  dependency_state: "A service it needs",
  dependency_mount: "A mount it needs",
  disk_space: "Disk space",
  disk_inodes: "Disk inodes",
  memory: "Memory",
  inventory_age: "How old this node's service list is",
  agent_last_seen: "When this node last reported",
  service_missing: "A service that was here and is gone",
  service_absent: "This node does not list this service",
  container_detail: "What a container row cannot say",
  operator_confirmed: "An operator confirmed this service",
};

// Whose reading it was. The heartbeat is the server's own observation; the
// rest are the node's or a person's.
export const EVIDENCE_ORIGIN_TEXT = {
  inventory: "This node's service list",
  metrics: "A reading from this node",
  heartbeat: "The server's own observation",
  operator: "Somebody confirmed it",
};

// A time the node's own clock said. Labelled wherever it is shown, because the
// product never compares it with the server's clock to decide anything.
export const NODE_CLOCK_TEXT = "The node's own clock";
// systemd releases the recorded state of a cleanly stopped unit nothing
// references, and a unit that never ran has none, so this is a common answer
// and not an error. It is said in words rather than left looking like a zero.
export const NO_NODE_TIME_TEXT = "systemd reports no time for this";

// What one thing a service needs is, and what it was last seen doing.
export const DEPENDENCY_KIND_TEXT = { service: "Service", mount: "Mount" };
export const DEPENDENCY_STATE_TEXT = {
  active: "Active",
  inactive: "Inactive",
  failed: "Failed",
  absent: "Absent",
  unknown: "Unknown",
  mounted: "Mounted",
  "not-mounted": "Not mounted",
};
export const DEPENDENCY_STATE_TONES = {
  active: "ok",
  mounted: "ok",
  inactive: "warn",
  absent: "warn",
  failed: "critical",
  "not-mounted": "critical",
  unknown: "unknown",
};

// The three answers the host's own allow list can give. Unknown is not "no":
// an agent too old to report its list has not refused anything, and a screen
// that read silence as a refusal would send an operator looking for a setting
// that is already right.
export const ALLOW_LIST_TEXT = {
  allowed: "This host allows this service to be restarted",
  "not-allowed": "This host does not allow this service to be restarted",
  unknown: "This agent did not say which services it allows, which is not the same as no",
};
export const ALLOW_LIST_TONES = { allowed: "ok", "not-allowed": "critical", unknown: "unknown" };
export const allowListState = (allowList) =>
  !allowList?.known ? "unknown" : allowList.allowed ? "allowed" : "not-allowed";

// What the product cannot read about a database, keyed by the name the server
// sends in front of each sentence. Restarting a standby, a server replaying its
// log, or one member of a protection group can make an outage worse, and none
// of the three is anything this product reads.
export const DATABASE_UNKNOWN_TEXT = {
  standby:
    "Whether this server is a replica of another one is not read, and restarting a replica can leave it behind.",
  "in-recovery":
    "Whether this server is replaying its log is not read, and restarting a server mid-recovery can lengthen the outage.",
  "protection-group":
    "Whether this server is one member of a cluster or protection group is not read, and restarting one member can fail the group over.",
};

// The role of the site this node is in. A node in a recovery site is where
// services are meant to come back, which is a reason to look harder.
export const SITE_ROLE_TEXT = { primary: "Primary site", recovery: "Recovery site" };

// Why no procedure is offered. A verdict with nothing to run says so rather
// than showing an empty step list.
export const NO_PROCEDURE_TEXT = {
  running: "This service is running, so there is nothing to recover.",
  unknown:
    "What this node reports is missing or too old to act on, so nothing is offered. Nothing may be done about a service nobody can see.",
  none: "No built-in procedure fits this verdict, so nothing is offered.",
};

// What a check in the procedure reads, as a word, with the thing it is about
// beside it. The engine reads these five facts and nothing else.
export const CONDITION_FACT_TEXT = {
  service_state: "The service's state must be",
  service_active_for: "It must have stayed up for",
  port_listening: "Something must be listening on port",
  metric_threshold: "A reading must be",
  agent_online: "This node must be reporting",
};

// What an action is told to do. A log capture names the window it covers, which
// is a time, so it is read as one.
export const STEP_PARAMETER_TEXT = {
  service: "Service",
  source: "Log source",
  priority: "Priority",
  since: "Logs from",
  lines: "Lines at most",
  cluster: "Cluster",
  systemIdentifier: "Cluster system identifier",
  minReceiveLsn: "Least write-ahead log it must have received",
  vip: "Address entry",
};

// Every parameter key each action takes, in the order a person fills them in.
// It mirrors RunbookActionParameters in the server's engine: the server refuses
// a stored procedure carrying any key the action does not take, so the editor
// offers exactly these and sends nothing else.
//
// logs.capture is deliberately absent. It is an action the engine runs and a
// stored procedure may hold one, but this console does not write one, so a step
// that already names it is carried through rather than edited.
export const RUNBOOK_STEP_PARAMETERS = {
  "inventory.refresh": [],
  "service.status": ["service"],
  "service.restart": ["service"],
  "service.start": ["service"],
  "service.fence": ["service"],
  "service.unfence": ["service"],
  "postgres.promote": ["cluster", "systemIdentifier", "minReceiveLsn"],
  "vip.add": ["vip"],
  "vip.remove": ["vip"],
  "drill.start": ["drill", "systemIdentifier", "group"],
  "drill.status": ["drill", "group"],
  "drill.release": ["drill", "group"],
};

// The actions the host carries out through its privileged helper. Every one of
// them changes the host, so the server refuses a procedure holding one at any
// risk below high -- risk is what the console shows an approver above the
// steps, and a procedure that holds a bank's database down must not be stored
// as a low-risk one. It mirrors the engine's own actuatorActions.
export const HOST_CHANGING_OPERATIONS = new Set([
  "service.restart",
  "service.start",
  "service.fence",
  "service.unfence",
  "postgres.promote",
  "vip.add",
  "vip.remove",
  // A drill writes a copy of real customer data onto the host, which is more
  // than any of the others does. It is also the only action the server holds
  // to carrying an approval step before it: risk is what an approver reads,
  // and only an approval step stops and waits for one.
  "drill.start",
  "drill.status",
  "drill.release",
]);

// Whether a procedure's steps, or any undo they declare, reach the host. A
// procedure of these steps may only be stored at high risk.
export const changesTheHost = (steps = []) =>
  steps.some(
    (step) =>
      HOST_CHANGING_OPERATIONS.has(step?.operation) ||
      HOST_CHANGING_OPERATIONS.has(step?.undoOperation),
  );

// What each action does, in the words a person on duty reads before choosing
// it. A verb alone does not say what a fence or an unfence leaves behind, and
// the step editor shows nothing else about the action it is about to write.
export const RUNBOOK_OPERATION_TEXT = {
  "inventory.refresh": "Reads this node's inventory again. It changes nothing.",
  "service.status": "Reads what systemd says about one unit. It changes nothing.",
  "service.restart": "Restarts the unit on the host.",
  "service.start": "Starts the unit on the host.",
  "service.fence": "Stops the unit and holds it down, so nothing on the host brings it back.",
  "service.unfence": "Releases the hold. It does not start the unit.",
  "postgres.promote":
    "Promotes the standby this entry names. A cluster that has accepted writes cannot be put back, so this has no undo.",
  "vip.add": "Brings up the address this entry names, on the interface the host's own file gives it.",
  "vip.remove": "Takes down the address this entry names.",
  "drill.start":
    "Restores the backup this entry names into its own directory on the host, starts the database from it, checks the data came back, measures how long it took and removes it. It writes a copy of real customer data onto the host, so a person has to approve it first. It is not a recovery switchover drill.",
  "drill.status": "Reads what the drill came to, from the host's own record. It changes nothing.",
  "drill.release":
    "Ends the drill and removes what it restored, whatever state it is in. This is what undoes starting one.",
};

// The instants a recovery is measured by, in the order they happen.
export const RECOVERY_TIME_TEXT = {
  failureBegan: "When the failure began",
  downSince: "Down since",
  failureSeen: "Failure seen",
  requested: "Recovery requested",
  approved: "Approved",
  firstAction: "First action sent to the host",
  provenRecovery: "Recovery proven",
};
const RECOVERY_TIME_ORDER = Object.keys(RECOVERY_TIME_TEXT);
// The one of them the node's clock said, rather than the server's.
const NODE_CLOCK_TIMES = ["downSince"];
// Whether a time is known, in three words rather than two: a time the record
// says nothing about is not a time nobody can know.
export const TIME_KNOWN_TEXT = {
  measured: "Measured",
  unknown: "Cannot be known",
  "not-said": "The record does not say",
};
const TIME_KNOWN_TONES = { measured: "ok", unknown: "unknown", "not-said": "unknown" };

// Which times the record says were measured. The server names one of them with
// a note about whose clock it was, so the name is read off the front.
export function measuredTimes(times) {
  return new Set((times?.measured || []).map((name) => String(name).split(",")[0].trim()));
}

// A label and a word from the dictionary, which is the pair the step and fact
// lines above are already built from.
const factWord = (label, word) =>
  `<div class="run-fact"><span>${label}</span><span>${word}</span></div>`;

const diagnosisMark = (verdict) =>
  toneMark(
    DIAGNOSIS_TONES[verdict] || "unknown",
    DIAGNOSIS_TEXT[verdict] || escapeHTML(verdict || ""),
  );

const dependencyMark = (dependency) =>
  toneMark(
    DEPENDENCY_STATE_TONES[dependency.state] || "unknown",
    DEPENDENCY_STATE_TEXT[dependency.state] || escapeHTML(dependency.state || ""),
  );

// A time the node's clock said, or the words that say systemd reported none.
const nodeTime = (value) =>
  value ? `<span class="mono">${formatDateTime(value)}</span>` : `<span>${NO_NODE_TIME_TEXT}</span>`;

// Every fact the verdict rests on, each with its reading, where it came from,
// and when. A verdict with no evidence is a bug in the server, so the table
// says it is empty rather than being left out.
function evidenceTable(evidence = []) {
  const row = (item) =>
    `<tr><td>${EVIDENCE_FACT_TEXT[item.fact] || escapeHTML(item.fact || "")}</td><td class="mono" data-i18n-skip>${escapeHTML(
      item.detail || "—",
    )}</td><td>${EVIDENCE_ORIGIN_TEXT[item.origin] || escapeHTML(item.origin || "")}</td><td class="mono">${formatDateTime(
      item.observedAt,
    )}${
      item.nodeClock
        ? `<div class="muted"><span>${NODE_CLOCK_TEXT}</span> <span class="mono">${formatDateTime(item.nodeClock)}</span></div>`
        : ""
    }</td></tr>`;
  return `<div class="table-wrap"><table class="table compact"><thead><tr><th>What was read</th><th>What it said</th><th>Where it came from</th><th>When it was read</th></tr></thead><tbody>${
    evidence.length
      ? evidence.map(row).join("")
      : `<tr><td colspan="4"><div class="empty">No fact was recorded for this verdict</div></td></tr>`
  }</tbody></table></div>`;
}

// What the service needs and what each was last seen doing, with the one to
// recover first named. The first thing that is not up is the order to start in.
function dependencyTable(dependencies = [], recoverFirst = "") {
  if (!dependencies.length) return "";
  const row = (dependency) =>
    `<tr><td class="mono" data-i18n-skip>${escapeHTML(dependency.name || "—")}</td><td>${
      DEPENDENCY_KIND_TEXT[dependency.kind] || escapeHTML(dependency.kind || "")
    }</td><td>${dependencyMark(dependency)}</td><td>${
      recoverFirst && dependency.name === recoverFirst
        ? `<span>Recover this one first</span>`
        : `<span class="muted">—</span>`
    }</td></tr>`;
  return `<div class="table-wrap"><table class="table compact"><thead><tr><th>What it needs</th><th>Kind</th><th>Last seen</th><th>Where to start</th></tr></thead><tbody>${dependencies
    .map(row)
    .join("")}</tbody></table></div>`;
}

// What this host's own agent says about restarting this service, and, where it
// says no, the exact line that changes the answer. The product never writes an
// agent's allow list, so the line is for a person to put on the host.
function allowListBlock(allowList) {
  const state = allowListState(allowList);
  const change = allowList?.change || "";
  return (
    `<div class="spec-grid">${specMark("Restarting this service on this host", toneMark(ALLOW_LIST_TONES[state], ALLOW_LIST_TEXT[state]))}${spec(
      "The agent's own setting",
      allowList?.setting || "—",
    )}${spec("Allowed on this host today", (allowList?.current || []).join(", ") || "—")}</div>` +
    (change
      ? `<div class="form-row"><label>PUT THIS LINE IN THE AGENT'S ENVIRONMENT FILE</label><div class="copy-field wrap"><code data-i18n-skip>${escapeHTML(
          change,
        )}</code><button class="btn btn-sm" data-copy="${escapeHTML(
          change,
        )}">Copy</button></div><div class="field-hint">Put it on the host, restart the agent, and ask again. Nothing in this console can widen a host's allow list.</div></div>`
      : "")
  );
}

// What is known about the database, and what is not. The unknowns are the
// point: an operator reading silence as safety is the failure this card exists
// to prevent.
function databaseBlock(database) {
  if (!database) return "";
  const unknown = (entry) => {
    const key = String(entry).split(":")[0].trim();
    return `<li>${DATABASE_UNKNOWN_TEXT[key] || `<span data-i18n-skip>${escapeHTML(entry)}</span>`}</li>`;
  };
  return `<div class="warning-box"><div>Restarting a database needs a second look</div>${fact(
    "Database",
    database.program || "—",
  )}${
    (database.dataPaths || []).length
      ? fact("Where its data is", (database.dataPaths || []).join(", "))
      : ""
  }${
    database.dataDirectoryUnknown
      ? `<div>The data directory of this database was not found</div>`
      : ""
  }${
    database.siteRole
      ? factWord(
          "The site this node is in",
          SITE_ROLE_TEXT[database.siteRole] || escapeHTML(database.siteRole),
        )
      : ""
  }${
    database.confirmed ? factWord("Confirmed by an operator", "Yes") : ""
  }<div>What this product cannot read about this database</div><ul>${(database.unknowns || [])
    .map(unknown)
    .join("")}</ul></div>`;
}

// What would stop this recovery, said before anybody presses anything. It is
// the server's own answer for this procedure on this node.
const refusalsBlock = (refusals = []) =>
  refusals.length
    ? `<div class="warning-box"><div>Would be refused</div>${refusals
        .map(
          (refusal) =>
            `<div class="run-fact"><span class="mono" data-i18n-skip>${escapeHTML(
              refusal.limit || "",
            )}</span><span class="mono" data-i18n-skip>${escapeHTML(refusal.reason || "")}</span></div>`,
        )
        .join("")}</div>`
    : `<div class="field-hint">Nothing would be refused.</div>`;

// What one check in the procedure reads, as a word and the thing it is about.
// Built here rather than taken from the dry run, because the whole procedure
// has to be readable before anybody runs anything at all.
function conditionRows(condition) {
  if (!condition) return "";
  const target = {
    service_state: () => `${condition.unit || ""} = ${condition.expect || ""}`,
    service_active_for: () => `${condition.unit || ""}, ${Number(condition.forSeconds || 0)}s`,
    port_listening: () => String(Number(condition.port || 0)),
    metric_threshold: () =>
      `${condition.metric || ""} ${condition.compare || ""} ${Number(condition.threshold || 0)}`,
    agent_online: () => "",
  }[condition.fact];
  const words = CONDITION_FACT_TEXT[condition.fact] || escapeHTML(condition.fact || "");
  const value = target ? target() : "";
  return (
    `<div class="run-fact"><span>${words}</span>${
      value ? `<span class="mono" data-i18n-skip>${escapeHTML(value)}</span>` : ""
    }</div>` +
    (condition.negate ? factWord("How this check is read", "The opposite of what it names") : "")
  );
}

// What an action is told to do, in the words the step carries. The capture
// window is a time, so it is read as one.
const parameterRows = (parameters = {}) =>
  Object.entries(parameters)
    .map(([key, value]) =>
      key === "since"
        ? factAt(STEP_PARAMETER_TEXT.since, formatDateTime(value))
        : `<div class="run-fact"><span>${
            STEP_PARAMETER_TEXT[key] || escapeHTML(key)
          }</span><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`,
    )
    .join("");

// One step of a procedure nobody has started: what it is, what it would read or
// do, how long it may take, and what happens if it goes wrong. Every step says
// the last of those, not only the one that is running, because the whole point
// of this list is that it is read before any of it runs.
function proposedStep(step, at) {
  const kind = step.kind || "action";
  return `<li class="step run-step"><div class="step-head"><span class="run-step-no mono" data-i18n-skip>${
    Number(at) + 1
  }</span><b data-i18n-skip>${escapeHTML(step.name || "")}</b><span class="status-pill">${
    STEP_KIND_TEXT[kind] || escapeHTML(kind)
  }</span><span class="mono muted" data-i18n-skip>${escapeHTML(step.operation || "")}</span></div><div class="step-result">${
    conditionRows(step.condition) +
    parameterRows(step.parameters) +
    (Number(step.timeoutSeconds || 0) > 0
      ? factAt("Deadline", formatSpan(Number(step.timeoutSeconds)))
      : "") +
    `<div class="run-fact"><span>If this step fails</span><span>${
      FAILURE_POLICY_TEXT[step.onFailure || DEFAULT_FAILURE_POLICY] || escapeHTML(step.onFailure || "")
    }</span></div>`
  }</div></li>`;
}

// What was wrong with the service, from a diagnosis: the verdict, the one
// sentence, the facts under it, and what it needs. Shared by the proposal and
// by the run's own page, because a record that says something different from
// the screen it was approved on is not a record.
function diagnosisBlock(diagnosis, recoverFirst = "") {
  return (
    `<div class="spec-grid">${specMark("What is wrong", diagnosisMark(diagnosis?.verdict))}${spec(
      "Service",
      diagnosis?.service || "—",
    )}${spec("Node", diagnosis?.nodeId || "—")}${specAt(
      "Failure seen",
      formatDateTime(diagnosis?.seenAt),
    )}${specMark("Down since, by the node's own clock", nodeTime(diagnosis?.downSince))}</div>` +
    `<div class="card-body">${fact("In one sentence", diagnosis?.summary || "—")}${evidenceTable(
      diagnosis?.evidence,
    )}${(diagnosis?.unknowns || [])
      .map((unknown) => fact("What could not be read", unknown))
      .join("")}${dependencyTable(diagnosis?.dependencies, recoverFirst)}</div>`
  );
}

// The proposal: everything an operator reads before approving a recovery, with
// nothing started. The three buttons are in the body rather than on the dialog
// frame, because each says what it does and none is the one thing to press.
//
// The copy posts the steps the person just read to /api/v1/runbooks. That was
// refused until the server's allowlist carried logs.capture: every built-in
// captures the service's logs before it touches anything, so all five were
// refused with "unsupported operation", and the only way to store one was to
// drop the capture -- which would hand somebody a procedure that restarts a
// service without first keeping the evidence of why it failed. The control was
// withheld rather than shipped broken or weakened. The server now stores a log
// capture, so it is back.
// The runbook a copy stores: the steps the person read, under a name that says
// which service it was for. It is here rather than in the click handler so the
// body can be checked without a browser, because every field in it is one the
// server will refuse or silently accept wrongly.
//
// Risk follows the steps rather than the built-in's own declaration, for the
// same reason the server derives it: the validator refuses any step that
// reaches the host at a risk below high, so the two must not be able to
// disagree. It is the whole set and not the restart alone: a copy holding a
// fence, a promote or an address move would otherwise be stored as low risk and
// refused on save. A procedure that only reads is stored at low risk and needs
// no further approval to edit.
export function serviceProcedureCopy(procedure, serviceName = "") {
  const steps = procedure?.steps || [];
  return {
    // The server holds a runbook's name to 128 characters and a unit name may
    // be 128 of its own, so the name is cut here rather than refused there.
    name: [procedure?.name || "", serviceName].join(" \u00b7 ").slice(0, 128),
    description: "Copied from " + (procedure?.id || "") + " version " + Number(procedure?.version || 0),
    risk: changesTheHost(steps) ? "high" : "low",
    steps,
  };
}

export function serviceRecoveryDialog(proposal, permits = {}) {
  const diagnosis = proposal?.diagnosis || {};
  const procedure = proposal?.procedure || null;
  const node = escapeHTML(proposal?.nodeId || "");
  const unit = escapeHTML(proposal?.service || "");
  const carries = `data-resource-id="${node}" data-service-name="${unit}"`;
  const button = (action, label, allowed, extra = "", primary = false) =>
    `<button class="btn${primary ? " btn-primary" : ""}" data-action="${action}" ${carries}${extra}${
      allowed ? "" : " disabled"
    }>${label}</button>`;
  const leftOut = Number(proposal?.dependenciesLeftOut || 0);
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${unit}</strong></p>` +
    diagnosisBlock(diagnosis, proposal?.recoverFirst || "") +
    `<div class="card-body">${
      leftOut
        ? fact("Dependencies this procedure does not check", String(leftOut)) +
          `<div class="field-hint">This procedure checks the first four. The rest are listed above, and each can be recovered on its own.</div>`
        : ""
    }${allowListBlock(proposal?.allowList)}${databaseBlock(proposal?.database)}${refusalsBlock(
      proposal?.refusals,
    )}</div>` +
    (procedure
      ? `<div class="spec-grid">${spec("Procedure", procedure.name || "")}${spec(
          "Procedure version",
          String(Number(procedure.version || 0)),
        )}${specAt("It must stay up for", formatSpan(Number(proposal?.watchSeconds || 0)))}</div>` +
        `<div class="card-body"><ol class="run-steps">${(procedure.steps || [])
          .map(proposedStep)
          .join("")}</ol></div>` +
        `<div class="form-row"><label>WHY THIS RECOVERY IS NEEDED</label><textarea id="recovery-reason" maxlength="500" placeholder="Why this recovery is needed"></textarea></div>` +
        `<div class="run-choices">${button(
          "plan-service-recovery",
          "Dry run",
          permits.plan !== false,
          ` data-runbook-id="${escapeHTML(procedure.id || "")}"`,
        )}${button(
          "request-service-recovery",
          "Request this recovery",
          permits.request !== false,
          ` data-runbook-id="${escapeHTML(procedure.id || "")}"`,
          true,
        )}${button(
          "copy-service-procedure",
          "Copy as an editable procedure",
          permits.copy !== false,
        )}</div><div class="field-hint">Opening this screen starts nothing. Nothing reaches the host until the recovery is requested and approved.</div>`
      : `<div class="warning-box"><div>${
          NO_PROCEDURE_TEXT[diagnosis.verdict] || NO_PROCEDURE_TEXT.none
        }</div></div>`)
  );
}

// The first thing the service needs that was not up, which is the order to
// recover in. The proposal carries the server's own answer; a run carries the
// dependencies it was approved on, so the same rule is read off those.
const firstDown = (diagnosis) =>
  (diagnosis?.dependencies || []).find((dependency) => dependency.down)?.name || "";

// What the run was about, on the run's own page. Read from the run rather than
// asked for again: a run outlives the reading it was started from, and a record
// that cannot say what was wrong is not a record.
export function recoverySubjectCard(run) {
  const subject = run?.subject;
  if (!subject) return "";
  return (
    card(
      "What this recovery is about",
      diagnosisBlock(subject.diagnosis, firstDown(subject.diagnosis)) +
        `<div class="card-body"><div class="field-hint">This is what the product read when this recovery was asked for. It is not read again, so it is not what the service is doing now.</div>${allowListBlock(
          subject.allowList,
        )}${databaseBlock(subject.database)}</div>`,
    ) + `<div style="height:12px"></div>`
  );
}

// The record: the times a recovery is measured by, which of them were measured,
// which cannot be known and why, what each step recorded, and the file a
// reviewer takes away.
export function recoveryRecordCard(record, runId = "") {
  if (!record) return "";
  const times = record.times || {};
  const measured = measuredTimes(times);
  const unknown = times.unknown || {};
  const id = escapeHTML(runId);
  const timeRow = (key) => {
    const state = measured.has(key) ? "measured" : key in unknown ? "unknown" : "not-said";
    const value = times[key];
    return `<tr><td>${RECOVERY_TIME_TEXT[key]}${
      NODE_CLOCK_TIMES.includes(key) ? `<div class="muted"><span>${NODE_CLOCK_TEXT}</span></div>` : ""
    }</td><td class="mono">${value ? formatDateTime(value) : "—"}</td><td class="${
      TIME_KNOWN_TONES[state]
    }"><i class="dot"></i><span>${TIME_KNOWN_TEXT[state]}</span>${
      unknown[key] ? `<div class="muted" data-i18n-skip>${escapeHTML(unknown[key])}</div>` : ""
    }</td></tr>`;
  };
  const stepRow = (step) =>
    `<tr><td class="mono" data-i18n-skip>${Number(step.index || 0) + 1}</td><td data-i18n-skip>${escapeHTML(
      step.name || "",
    )}</td>${statusCell(
      STEP_STATUS_TONES[step.status] || "unknown",
      STEP_STATUS_TEXT[step.status] || escapeHTML(step.status || ""),
    )}<td>${
      [
        step.evidence ? fact("Evidence", step.evidence) : "",
        step.error ? fact("Error", step.error) : "",
        step.decision ? fact("Decision", step.decision) : "",
        step.observation
          ? fact(
              "In their own words",
              `${step.observation}${step.observedBy ? ` \u2014 ${step.observedBy}` : ""}`,
            )
          : "",
        step.finishedAt ? factAt("Finished", formatDateTime(step.finishedAt)) : "",
      ].join("") || '<span class="muted">—</span>'
    }</td></tr>`;
  const downloads = `<span>Download the record</span><button class="btn btn-sm" data-action="export-runbook-record" data-format="json" data-run-id="${id}">${icon(
    "download",
  )}Download JSON</button><button class="btn btn-sm" data-action="export-runbook-record" data-format="csv" data-run-id="${id}">${icon(
    "download",
  )}Download CSV</button>`;
  return card(
    "Recovery record",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Time</th><th>When</th><th>Is it known?</th></tr></thead><tbody>${RECOVERY_TIME_ORDER.map(
      timeRow,
    ).join("")}</tbody></table></div><div class="card-body">${(record.run?.approvals || [])
      .map(
        (approval) =>
          fact("Approved by", approval.approvedBy || "—") +
          (approval.reason ? fact("Why it was approved", approval.reason) : ""),
      )
      .join("")}</div><div class="table-wrap"><table class="table compact"><thead><tr><th>Step</th><th>What it was</th><th>State</th><th>What it recorded</th></tr></thead><tbody>${
      (record.steps || []).length
        ? record.steps.map(stepRow).join("")
        : `<tr><td colspan="4"><div class="empty">This procedure has no steps</div></td></tr>`
    }</tbody></table></div>`,
    downloads,
  );
}
