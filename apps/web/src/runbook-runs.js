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
      }<button class="btn btn-primary" data-action="approve-runbook-run" data-run-id="${escapeHTML(run.id || "")}">Approve this run</button></div>`,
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
// what a pasted link looks like before its fetch lands.
export function runbookRunPage(run, id = "") {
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
  const downloads = `<button class="btn" data-action="export-runbook-run" data-format="json" data-run-id="${escapeHTML(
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
      run.reason ? `<div class="card-body">${fact("Why this run is needed", run.reason)}</div>` : ""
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
    (refusals.length
      ? `<div class="warning-box"><div>Would be refused</div>${refusals
          .map((reason) => `<div class="mono" data-i18n-skip>${escapeHTML(reason)}</div>`)
          .join("")}</div>`
      : `<div class="field-hint">Nothing would be refused.</div>`)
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
    `<div class="form-row"><label>REASON</label><textarea id="run-reason" maxlength="500" placeholder="Why this run is needed"></textarea></div>`
  );
}
