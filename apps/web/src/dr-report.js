// The two documents a person responsible for a protection group hands over: the
// report of one drill, and the readiness report of a period.
//
// What is on the page is what is in the file. Both are the one article this
// module builds, with its own styles beside it, so the console shows the
// document and the download is that document with nothing left to fetch: no
// script, no font, no link to this server.
//
// Four rules hold over everything here.
//
// "Not measured", "not known" and nought are three answers. A figure nobody
// took says so and says why; a step that was sent and never answered says that
// nobody can say; and a nought that was measured is written as one. Nothing
// here turns a missing value into a dash.
//
// Every line says what it rests on: the article or the control it is quoted
// from, or that it is this product's own rule.
//
// What a person, a host or this server wrote down is shown as it was recorded
// and is marked as recorded. It is evidence, and a translation of evidence is
// somebody's opinion of it.
//
// And the words are translated as the article is built rather than after it is
// drawn, because a file has nobody to translate it later and because either
// language can be asked for whichever one the console is in.
import { formatDateTimeIn, formatSpan, getLang, translateLive, withLang } from "./i18n.js";
import { escapeHTML } from "./ui.js";

// ---- words ----

const w = (text) => escapeHTML(translateLive(text));
const rec = (value) => `<span class="rec">${escapeHTML(value)}</span>`;

export const PART_TEXT = {
  "two-people": "Declared by one person and approved by another",
  "old-side-stopped": "Stopping the old side from writing",
  "position-read": "Reading how far behind the copy was before the promote",
  promoted: "Promoting the recovery side",
  "traffic-moved": "Moving the group's traffic",
  "service-proven": "Confirming the service from outside its hosts",
  "way-back": "The way home",
  "copy-restored": "Restoring the copy",
  checks: "Checking what came back",
  "at-recovery-site": "Restoring at the recovery site",
  cleanup: "Removing what was restored",
};
export const PART_STATE_TEXT = {
  done: "Carried out",
  attested: "On people's word, not measured",
  failed: "Failed",
  unknown: "Not known: it was sent and never answered",
  "not-run": "Not carried out",
  "not-included": "Not part of this drill",
};
const PART_TONES = { done: "good", attested: "warn", failed: "bad", unknown: "unknown", "not-run": "warn", "not-included": "none" };
export const NEVER_TEXT = {
  people: "Whether people followed the firm's own manual, call tree and staffing plan is not recorded",
  customers: "Whether every customer reached the recovery side is not recorded",
  "authority-report": "Whether the result was reported to an authority is not recorded. That is the firm's to do",
  switchover: "Nothing was switched over to the recovery side",
  traffic: "No address and no traffic was moved",
};
export const KIND_TEXT = { failover: "Failover", "planned-switch": "Planned switch", failback: "Failback" };
export const RUN_STATUS_TEXT = {
  succeeded: "Got to the end",
  failed: "Failed",
  stopped: "Stopped by a person",
  running: "Not finished",
  waiting: "Not finished",
  awaiting_approval: "Not finished",
  needs_person: "Not finished: waiting for a person",
};
export const STEP_STATUS_TEXT = {
  pending: "Never sent",
  running: "Not known",
  dispatched: "Not known",
  succeeded: "Succeeded",
  failed: "Failed",
  skipped: "Skipped",
  unknown: "Not known",
  undone: "Undone",
  stopped: "Stopped before it was sent",
};
const DRILL_STATUS_TEXT = {
  passed: "Passed",
  failed: "Failed",
  refused: "Refused by the host, so nothing was restored",
  running: "Not known: the host never said how it ended",
};
export const FENCE_TEXT = {
  proven: "Reported off by its controller. Nothing read the server itself",
  held: "Proven: held down, and proven on the host",
  attested: "On two people's word. Nothing measured it",
  "": "Nothing settled this server",
};
export const OBLIGATION_TEXT = {
  counts: "KloudView counts this drill as the year's switchover drill",
  "may-include": "The emergency drill may include this one. Whether it did is not recorded here",
  "not-a-drill": "Not counted: this was a real failover and not a planned exercise",
  "not-finished": "Not counted: this drill did not get to the end",
  "not-proven": "Not counted: a server was never settled, or nothing confirmed the service",
  "way-home": "Not counted: this was the way home and not a switch to the recovery side",
  "another-drill": "Not judged: this grade is asked for a different kind of drill, which is not recorded here",
};
export const DAY_TEXT = {
  "not-judged": "Taken, and this group had not been judged yet",
  failed: "The day's sheet failed",
  "not-in-sheet": "Taken, and this group is not in it",
  missing: "No sheet was taken",
  "before-group": "Before this group was recorded",
  "not-yet": "Today's sheet has not been taken yet",
};
const LOSS_UNMEASURED_TEXT = {
  "no-moment": "Not measured: the restored database gave no time for the point it reached",
  "clock-ahead": "Not measured: the point reached is dated after the drill began, so one of the clocks is wrong",
  "not-restored": "Not measured: the copy did not come back",
};
const STAGE_TEXT = {
  prepare: "Preparing the directory",
  restore: "Restoring",
  recover: "Finishing recovery",
  start: "Starting",
  checks: "Checking",
  cleanup: "Removing it again",
  total: "In all",
};
const DUE_TEXT = { "restore-drill": "Restore drill" };

// ---- pieces ----

const pill = (tone, text) => `<span class="mark ${tone}">${w(text)}</span>`;
const known = (table, code) => (Object.hasOwn(table, code) ? w(table[code]) : rec(code || "—"));

function section(title, body) {
  return `<section><h2>${w(title)}</h2>${body}</section>`;
}
// Each cell is markup already built, so every caller escapes what it puts in.
function table(heads, rows, empty) {
  if (!rows.length) return `<p>${w(empty)}</p>`;
  return `<table><thead><tr>${heads.map((head) => `<th>${w(head)}</th>`).join("")}</tr></thead><tbody>${rows
    .map((cells) => `<tr>${cells.map((cell) => `<td>${cell}</td>`).join("")}</tr>`)
    .join("")}</tbody></table>`;
}
function facts(rows) {
  return `<table class="facts"><tbody>${rows.map(([label, value]) => `<tr><th>${w(label)}</th><td>${value}</td></tr>`).join("")}</tbody></table>`;
}
function bullets(items) {
  return `<ul>${items.map((item) => `<li>${item}</li>`).join("")}</ul>`;
}
const span = (seconds) => escapeHTML(formatSpan(seconds));
const minutesSpan = (minutes) => (minutes == null ? w("None set") : span(Number(minutes) * 60));
const VERDICT_TONES = { ready: "good", "needs-work": "warn", "misses-target": "bad", "not-recoverable": "bad", unknown: "unknown" };
const verdictOf = (words, verdict) =>
  `<span class="mark ${VERDICT_TONES[verdict] || "bad"}">${known(words.verdicts, verdict || "unknown")}</span>`;

const own = () => w("KloudView's own rule");
function basisList(basis) {
  const list = basis || [];
  if (!list.length) return own();
  return list
    .map((one) => (one.document ? rec(`${one.document} ${one.article || ""}`.trim()) : own()))
    .join("<br>");
}

const within = (met) => (met == null ? "" : met ? pill("good", "Inside") : pill("bad", "Outside"));

// What the document this group follows says about one figure. A document that
// names no figure, a tier the group never chose and a profile this server no
// longer defines are three different things to be told.
function published(target, limit) {
  if (!target.profileKnown) return w("Not known: this server no longer defines the version of the standard this group follows");
  if (target.profileId === "custom") return w("The firm's own policy, which this product does not hold");
  if (!limit) return w("None: this group names no tier of its standard");
  if (!limit.source?.article) return `${w("The document sets none")}<br>${rec(target.document || "")}`;
  return `${rec(limit.text)}<br>${rec(`${limit.source.document} ${limit.source.article}`)}<br>${
    target.severity === "requirement" ? w("A requirement of that document") : w("A figure that document proposes")
  }`;
}

function targetSection(target, at, live = false) {
  return section(
    "What it is held against",
    table(
      ["Figure", "The group's own target", "The published figure and where it is written"],
      [
        [w("Recovery time"), minutesSpan(target.rtoMinutes), published(target, target.rto)],
        [w("Data loss"), minutesSpan(target.rpoMinutes), published(target, target.rpo)],
      ],
      "",
    ) +
      facts([
        ["Standard followed", target.profileKnown ? rec(target.document) : rec(`${target.profileId} v${target.profileVersion}`)],
        ["Tier", target.tier ? rec(target.tier) : w("None set")],
      ]) +
      (target.frozen
        ? `<p class="note">${w("Frozen. These are the group's figures as they stood at")} ${at(target.recordedAt)}</p>`
        : live
          ? `<p class="note">${w("Can still change. These are the group's figures as they read now")}</p>`
          : `<p class="note">${w("Can still change. No copy of the target was kept with this record, so these are the group's figures as they read now")}</p>`),
  );
}

function dueSection(entries, at, asOf) {
  const rows = entries.map((due) => {
    const when = due.dueAt
      ? `${at(due.dueAt)}<br>${due.overdue ? pill("bad", "Overdue") : pill("good", "Not due yet")}`
      : `${pill("warn", "No date yet")}<br>${w("Nothing on record stands as a proof, so there is no date to count from")}`;
    return [
      Object.hasOwn(DUE_TEXT, due.code) ? w(DUE_TEXT[due.code]) : w("Switchover drill"),
      due.lastAt ? at(due.lastAt) : w("None on record"),
      when,
      `${basisList(due.basis)}<br>${w(due.text)}`,
    ];
  });
  return section(
    "When the next one falls due",
    table(["Kind of drill", "The last that stands", "Next due", "Basis"], rows, "") +
      `<p class="note">${w("Counting a switchover for one year, and a restore drill for 31 days, from the last that stands is KloudView's own rule. Read as of")} ${at(asOf)}</p>`,
  );
}

// Said on every report, at the top. It is the sentence that keeps a document
// this product prints from being taken for one an authority would.
function standing() {
  return `<div class="box"><p>${w("This report is read from the records KloudView keeps and nothing else. It does not show that any law or regulation is met, and it does not replace the report the firm itself makes to its authority")}</p><p>${w("The readiness labels, what stands as a proof and what is overdue are KloudView's own rules and not a published standard. An article is quoted only beside the line it is about")}</p></div>`;
}

function heading(title, subject, zone, at, generatedAt, marks = "") {
  return `<header><h1>${w(title)}</h1><p class="subject">${rec(subject)} ${marks}</p><p class="note">${w("Read at")} ${at(
    generatedAt,
  )} · ${w("Every time here is in the zone")} ${rec(zone)}</p></header>${standing()}`;
}

function partsSection(report) {
  const rows = (report.parts || []).map((part) => [
    known(PART_TEXT, part.code),
    `<span class="mark ${PART_TONES[part.state] || "unknown"}">${known(PART_STATE_TEXT, part.state)}</span>`,
  ]);
  return section(
    "What was rehearsed and what was not",
    table(["Part of a recovery", "In this drill"], rows, "") +
      `<h3>${w("Never shown by a drill recorded here")}</h3>` +
      bullets((report.notRehearsed || []).map((code) => known(NEVER_TEXT, code))) +
      `<p class="note">${w("This list of parts is KloudView's own rule")}</p>`,
  );
}

function frozenSection(lines) {
  return section(
    "What is frozen and what can still change",
    table(["Part", "", "Why"], lines.map(([part, frozen, why]) => [w(part), frozen ? w("Frozen") : w("Can still change"), w(why)]), ""),
  );
}

// ---- a switchover drill ----

const partState = (report, code) => (report.parts || []).find((part) => part.code === code)?.state;

// A moment one step sets. An empty one never reads as "never": what it says is
// what became of the step.
function moment(at, value, state) {
  if (value) return at(value);
  return known(PART_STATE_TEXT, state || "not-run");
}

function recoveryTime(report) {
  const timing = report.timing || {};
  if (timing.seconds != null) return span(timing.seconds);
  if (!timing.declaredAt) return w("Not measured: nothing on record declared this, so the clock has no start");
  if ((timing.cannotPlace || []).includes("proven"))
    return pill("unknown", "Not known: the check that would have ended the measurement was sent and never answered");
  if (timing.proofNotAsked)
    return w("Not measured: this run had no step that asks the service, because no service check was written for the side it came up on");
  return w("Not measured: nothing confirmed the service afterwards, so the clock has no end");
}

function measuredLoss(report) {
  if (report.measuredLossSeconds != null) return span(report.measuredLossSeconds);
  const state = partState(report, "position-read");
  if (state === "unknown") return pill("unknown", "Not known: the position check was sent and never answered");
  if (state === "done") return w("Not measured: the position check ran and gave no figure");
  if (state === "not-included") return w("Not measured: this run had no position check");
  return w("Not measured: the position check was not carried out");
}

const heldTo = (target, limit, ceiling, met) =>
  `${target == null ? w("No target of its own") : `${w("Own target")} ${minutesSpan(target)} ${within(met)}`}<br>${
    ceiling ? `${w("Published")} ${rec(ceiling.text)} ${within(ceiling.met)}` : w("No published figure to hold it to")
  }`;

function lossSources(loss, at) {
  return (loss?.sources || []).map((source) => [
    rec(source.name),
    source.known && source.behindSeconds != null ? span(source.behindSeconds) : w("Not known"),
    source.synchronous == null
      ? w("Not known whether the primary waited for this copy")
      : source.synchronous
        ? w("The primary waited for this copy before it answered")
        : w("The primary did not wait for this copy, so a write it had already acknowledged may be missing"),
    source.observedAt ? at(source.observedAt) : w("Not recorded"),
  ]);
}

function switchCannotSay(report) {
  const said = [];
  const timing = report.timing || {};
  for (const id of report.unsettled || []) {
    const fence = (report.fences || []).find((each) => each.nodeId === id);
    said.push(`${w("Nothing settled this server, so two servers may have been writing")}: ${rec(fence?.name || id)}`);
  }
  if ((report.fences || []).some((fence) => fence.how === "proven"))
    said.push(w("Whether a server whose controller reported it off was really off: nothing read the server itself"));
  if (report.attested > 0) said.push(w("Some servers were stopped on people's word, which nothing measured"));
  if (timing.seconds == null) said.push(recoveryTime(report));
  if (report.measuredLossSeconds == null) said.push(measuredLoss(report));
  if (!report.twoPeople) said.push(w("The record does not show two different people behind this"));
  said.push(w("What the old side had and never sent is in no figure here, and cannot be until that server is read directly"));
  return bullets(said);
}

function switchReport(report) {
  const zone = report.timezone;
  const at = (value) => escapeHTML(formatDateTimeIn(value, zone));
  const timing = report.timing || {};
  const target = report.target || {};
  const steps = report.steps || [];
  const unanswered = steps.filter((step) => step.unanswered);
  const recorded = (value) => (value ? rec(value) : w("Nothing recorded"));
  const drill = report.drill ? "DRILL" : "REAL";
  const stepRow = (step) => [
    escapeHTML(Number(step.index) + 1),
    `${rec(step.name)}${step.targetId ? `<br>${rec(step.targetId)}` : ""}`,
    step.unanswered ? pill("unknown", "Not known") : known(STEP_STATUS_TEXT, step.status),
    `${step.startedAt ? at(step.startedAt) : w("Never sent")}<br>${
      step.seconds != null ? `${w("Took")} ${span(step.seconds)}` : step.startedAt ? w("Length not known") : ""
    }${step.waitedSeconds != null ? `<br>${w("Then waited for a person")} ${span(step.waitedSeconds)}` : ""}`,
    [
      step.evidence && rec(step.evidence),
      step.error && rec(step.error),
      step.decision && rec(step.decision),
      step.observation && `${rec(step.observedBy)}: ${rec(step.observation)}`,
      step.reruns > 0 && `${w("Sent again by a person, times")}: ${escapeHTML(Number(step.reruns))}`,
    ]
      .filter(Boolean)
      .join("<br>") || w("Nothing recorded"),
  ];
  return (
    heading(
      report.drill ? "Switchover drill report" : "Failover report",
      report.groupName,
      zone,
      at,
      report.generatedAt,
      `<b class="mark ${report.drill ? "none" : "bad"}">${escapeHTML(drill)}</b>`,
    ) +
    section(
      "What this was",
      facts([
        ["Procedure", known(KIND_TEXT, report.kind)],
        ["Outcome", known(RUN_STATUS_TEXT, report.status)],
        ["Ended", report.finishedAt ? at(report.finishedAt) : w("It has not ended")],
        ["Run", rec(report.runId)],
        ["Declaration of disaster", report.declarationId ? rec(report.declarationId) : w("None on record")],
      ]),
    ) +
    targetSection(target, at) +
    section(
      "What was measured",
      table(
        ["Figure", "As measured", "Held against"],
        [
          [
            `${w("Recovery time, as measured")}<br><small>${w("From the declaration to the service being confirmed from outside")}</small>`,
            recoveryTime(report),
            heldTo(target.rtoMinutes, target.rto, report.ceiling, timing.withinRto),
          ],
          [
            `${w("Data loss")}<br><small>${w("How far behind the copy was when it was read, just before the promote")}</small>`,
            measuredLoss(report),
            heldTo(target.rpoMinutes, target.rpo, report.pointCeiling, report.withinRpo),
          ],
        ],
        "",
      ) +
        ([report.ceiling, report.pointCeiling].some((ceiling) => ceiling?.objectiveAllowed === false)
          ? `<p class="box">${w("The group's own target is looser than the published figure, so meeting the target would not meet that figure")}</p>`
          : "") +
        facts([
          ["Declared", timing.declaredAt ? at(timing.declaredAt) : w("Nothing on record declared this")],
          ["Approved", timing.approvedAt ? at(timing.approvedAt) : w("No approval on record")],
          ["Started", timing.startedAt ? at(timing.startedAt) : w("Not recorded")],
          ["First server stopped", moment(at, timing.firstFenceAt, partState(report, "old-side-stopped"))],
          ["Recovery side promoted", moment(at, timing.promotedAt, partState(report, "promoted"))],
          ["Service confirmed", moment(at, timing.provenAt, partState(report, "service-proven"))],
        ]) +
        `<p class="note">${w("Where the clock starts and stops is quoted from")} ${rec("행정기관 및 공공기관 정보시스템 안정성 고시 제18조제4항")}. ${
          target.profileId === "general"
            ? w("This group follows that document")
            : w("It is quoted as the definition of the measurement. It is not the rule that binds this group")
        }</p>` +
        `<h3>${w("What the approver was shown before it started")}</h3>` +
        table(["The copy", "Behind", "What that leaves out", "Read at"], lossSources(report.loss, at), "No copy was listed with the declaration"),
    ) +
    section(
      "Who declared, approved and acted",
      facts([
        ["Declared by", recorded(report.declaredBy)],
        ["What they saw", recorded(report.observed)],
        ["Why", recorded(report.why)],
        ["Approved by", recorded(report.approvedBy)],
        ["Why they approved", recorded(report.approvalWhy)],
        ["Started by", recorded(report.startedBy)],
        ["Two different people", report.twoPeople ? pill("good", "Yes") : pill("bad", "The record does not show it")],
      ]),
    ) +
    partsSection(report) +
    section(
      "The servers that could have been writing",
      table(
        ["Server", "How it was stopped", "When", "Recorded evidence"],
        (report.fences || []).map((fence) => [
          rec(fence.name || fence.nodeId),
          `<span class="mark ${{ proven: "warn", held: "good", attested: "warn" }[fence.how] || "bad"}">${known(FENCE_TEXT, fence.how || "")}</span>`,
          fence.at ? at(fence.at) : w("No time to give"),
          fence.evidence ? rec(fence.evidence) : w("Nothing recorded"),
        ]),
        "This run named no server that had to be stopped",
      ) +
        `<p class="note">${w("Proven and attested are kept apart, and an attested server is never counted as proven. That is KloudView's own rule")}</p>`,
    ) +
    section(
      "Steps that ended without an answer",
      unanswered.length
        ? `<p>${w("Each of these was sent and nothing ever said what it did. It may have taken effect. Read the host")}</p>` +
            table(["Step", "", "", "When", "As recorded"], unanswered.map(stepRow), "")
        : `<p>${w("None. Every step that was sent was answered")}</p>`,
    ) +
    section(
      "The yearly drills this group's standard asks for",
      table(
        ["Basis", "What it requires", "This drill"],
        (report.obligations || []).map((each) => [rec(`${each.document} ${each.article}`), w(each.text), known(OBLIGATION_TEXT, each.reasonCode)]),
        "The standard this group follows names no yearly drill",
      ) + `<p class="note">${w("Whether a drill counts is KloudView's own reading. The firm decides what it reports")}</p>`,
    ) +
    dueSection([report.nextDue], at, report.generatedAt) +
    section("Every step", table(["Step", "", "Outcome", "When", "As recorded"], steps.map(stepRow), "This run has no steps")) +
    section("What this report cannot say", switchCannotSay(report)) +
    frozenSection([
      ["The run, its steps and its evidence", true, "A run that has ended is not rewritten"],
      ["The declaration and the approval", true, "They are closed when the run ends"],
      target.frozen
        ? ["The target it is held against", true, "It was copied onto the run when the run was created"]
        : ["The target it is held against", false, "This run is from before the copy was kept, so an edit to the group changes it"],
      ["The way home", false, "It is read from the group's later runs"],
      ["Overdue or not", false, "The due date is fixed by the drills up to this one, and today moves past it"],
      ["Server names", false, "They are what each server is called now"],
    ])
  );
}

// ---- a restore drill ----

// The restore alone is a floor under a recovery. Past the limit it settles the
// question; under it, it settles nothing, and it says that rather than "met".
const alone = (over) =>
  over == null
    ? ""
    : over
      ? pill("bad", "Outside, by the restore alone")
      : `<span class="mark none">${w("The restore alone is inside. That does not show a whole recovery would be")}</span>`;

function restoreTimeCell(report) {
  if (report.restoreSeconds == null) return w("Not measured: no restore that worked was timed");
  return `${span(report.restoreSeconds)}${report.recoverTimed ? "" : `<br><small>${w("The restore only. The database recovery after it was not timed")}</small>`}`;
}

const drillOutcome = (drill, passed) =>
  drill.status === "passed" && !passed
    ? pill("bad", "Not counted as passed: a check failed or the restored data was not proven removed")
    : `<span class="mark ${passed ? "good" : drill.status === "running" ? "unknown" : "bad"}">${known(DRILL_STATUS_TEXT, drill.status)}</span>`;

function restoreReport(report) {
  const zone = report.timezone;
  const at = (value) => escapeHTML(formatDateTimeIn(value, zone));
  const { drill, target } = report;
  const recorded = (value) => (value ? rec(value) : w("Nothing recorded"));
  return (
    heading("Restore drill report", target.groupName, zone, at, report.generatedAt) +
    `<p class="box">${escapeHTML(getLang() === "ko" ? report.noteKorean : report.note)}</p>` +
    section(
      "What this was",
      facts([
        ["Outcome", drillOutcome(drill, report.passed)],
        ["Why it ended so", recorded(drill.reason)],
        ["Host", `${rec(drill.nodeName || drill.nodeId)} ${drill.siteName ? rec(drill.siteName) : w("Its site is not recorded")}`],
        ["Tool and source", rec(`${drill.tool} ${drill.source || ""}`)],
        ["Copy restored", recorded(drill.copy)],
        ["Started", at(drill.startedAt)],
        ["Ended", drill.finishedAt ? at(drill.finishedAt) : w("Not known: the host never said how it ended")],
        ["Received by this server", at(drill.receivedAt)],
        ["Record", rec(drill.id)],
      ]),
    ) +
    targetSection(target, at) +
    section(
      "What was measured",
      table(
        ["Figure", "As measured", "Held against"],
        [
          [
            `${w("Restore time")}<br><small>${w("Restoring the copy and finishing its recovery. Noticing, deciding, approving and moving traffic are not in it")}</small>`,
            restoreTimeCell(report),
            `${target.rtoMinutes == null ? w("No target of its own") : `${w("Own target")} ${minutesSpan(target.rtoMinutes)}`} ${alone(report.overRto)}<br>${
              target.rto?.maxMinutes != null ? `${w("Published")} ${rec(target.rto.text)} ${alone(report.overCeiling)}` : w("No published figure to hold it to")
            }`,
          ],
          [
            `${w("Data loss")}<br><small>${w("From the moment the copy reached back to, up to the start of the drill. Reading it this way is KloudView's own rule")}</small>`,
            report.pointBehindSeconds != null ? span(report.pointBehindSeconds) : known(LOSS_UNMEASURED_TEXT, report.lossUnmeasured),
            `${target.rpoMinutes == null ? w("No target of its own") : `${w("Own target")} ${minutesSpan(target.rpoMinutes)} ${within(report.withinRpo)}`}<br>${
              target.rpo?.maxMinutes != null
                ? `${w("Published")} ${rec(target.rpo.text)} ${within(report.withinPointCeiling)}`
                : w("No published figure to hold it to")
            }`,
          ],
        ],
        "",
      ) +
        facts([
          ["Restored up to", drill.pointAt ? at(drill.pointAt) : w("Not measured")],
          ["Data restored", drill.dataBytes > 0 ? `${escapeHTML(Number(drill.dataBytes))} ${w("bytes")}` : w("Not recorded")],
          ...Object.keys(STAGE_TEXT).map((stage) => [
            STAGE_TEXT[stage],
            drill.seconds?.[stage] == null ? w("Not timed") : span(Math.round(drill.seconds[stage])),
          ]),
        ]),
    ) +
    section(
      "Who asked for it and who approved it",
      facts([
        ["Asked for by", recorded(drill.requestedBy)],
        ["Approved by", recorded(drill.approvedBy)],
        ["Run", drill.runId ? rec(drill.runId) : w("None: it was started on the host itself")],
        [
          "Basis for restoring customer data (제13조제1항제8호)",
          drill.customerDataBasis
            ? rec(drill.customerDataBasis)
            : drill.customerDataBasisRequired
              ? pill("bad", "None was recorded, and this group's standard asks for one")
              : w("Not asked of this group"),
        ],
      ]),
    ) +
    partsSection(report) +
    section(
      "What was checked",
      table(
        ["The check", "Its result", "What it shows, as the host recorded it"],
        (drill.checks || []).map((check) => [
          rec(`${check.check} ${check.target || ""}`),
          check.passed ? pill("good", "Passed") : pill("bad", "Failed"),
          rec(check.detail),
        ]),
        "No check was recorded",
      ),
    ) +
    section(
      "What it left behind",
      `<p>${{ removed: pill("good", "Removed, and read back as gone"), failed: pill("bad", "Still on the host") }[drill.cleanup] || pill("unknown", "Not known")}</p>${
        drill.cleanupProof ? `<p>${rec(drill.cleanupProof)}</p>` : ""
      }`,
    ) +
    dueSection([report.nextDue], at, report.generatedAt) +
    frozenSection([
      ["The drill's own record", false, "The host can send it again, for example after a later clean-up"],
      target.frozen
        ? ["The target it is held against", true, "It was copied onto the drill when the drill was first reported"]
        : ["The target it is held against", false, "This drill is from before the copy was kept, so an edit to the group changes it"],
      ["Overdue or not", false, "The due date is fixed by the drills up to this one, and today moves past it"],
    ])
  );
}

// ---- a period ----

// Consecutive days that say the same thing, as one row, so a year reads as the
// handful of stretches it was.
export function dayStretches(days) {
  const same = (a, b) =>
    a.state === b.state &&
    a.verdict === b.verdict &&
    a.reason === b.reason &&
    JSON.stringify(a.events || []) === JSON.stringify(b.events || []);
  const stretches = [];
  for (const day of days || []) {
    const last = stretches.at(-1);
    if (last && same(last.day, day)) {
      last.to = day.date;
      last.count += 1;
      last.signed += day.confirmation ? 1 : 0;
    } else stretches.push({ day, from: day.date, to: day.date, count: 1, signed: day.confirmation ? 1 : 0 });
  }
  return stretches;
}

// Each finding once, with every event it bears on, worst first. The same fact
// under three events is one thing to put right.
function findingsOf(group, words) {
  const byKey = new Map();
  for (const event of group.events || [])
    for (const item of event.items || [])
      for (const finding of item.findings || []) {
        const key = [finding.code, finding.subject, finding.reason].join("\u001f");
        const seen = byKey.get(key);
        if (seen) seen.events.push(event.event);
        else byKey.set(key, { ...finding, events: [event.event] });
      }
  const rank = (finding) => words.order.indexOf(finding.verdict);
  return [...byKey.values()].sort((a, b) => rank(a) - rank(b));
}

function findingBlock(finding, words, at) {
  const evidence = (finding.evidence || []).map((piece) => {
    const read = piece.observedAt || piece.receivedAt;
    return `${known(words.evidence, piece.kind)} ${rec([piece.name, piece.source, piece.detail].filter(Boolean).join(" · "))} ${
      read ? `${piece.observedAt ? w("Observed") : w("Received")} ${at(read)}` : `<small>${w("No time was recorded with this")}</small>`
    }`;
  });
  return `<div class="finding"><p>${verdictOf(words, finding.verdict)} <b>${
    Object.hasOwn(words.reasons, finding.code) ? w(words.reasons[finding.code]) : rec(finding.reason)
  }</b></p>${facts([
    ["About", finding.subject ? rec(finding.subject) : w("The group")],
    ["Bears on", finding.events.map((event) => known(words.events, event)).join(", ")],
    ["As recorded", rec(finding.reason)],
    ["Evidence", evidence.join("<br>") || w("Nothing recorded")],
    ["Rule it rests on", basisList(finding.basis)],
    ["Next step", Object.hasOwn(words.nextSteps, finding.code) ? w(words.nextSteps[finding.code]) : rec(finding.nextStep)],
    ["Since when", finding.since ? at(finding.since) : w("Not recorded")],
  ])}</div>`;
}

function verdictSection(report, words, at) {
  const group = report.readiness;
  const source =
    report.readinessFrom === "sheet"
      ? `${w("Frozen. From the sheet of")} ${rec(report.readinessDate)}, ${w("taken at")} ${at(report.readinessTakenAt)}`
      : report.readinessFrom === "live"
        ? `${w("Can still change. As it stands now, judged at")} ${at(group.evaluatedAt)}`
        : "";
  if (!source)
    return section("Can it be recovered", `<p>${pill("unknown", "Not known")} ${w("No day of this period holds a judgement of this group, so this report gives no verdict")}</p>`);
  const events = words.eventOrder.map((name) => {
    const found = (group.events || []).find((event) => event.event === name);
    return [
      known(words.events, name),
      verdictOf(words, found?.verdict),
      (found?.items || []).map((item) => `${known(words.items, item.item)}: ${known(words.verdicts, item.verdict)}`).join("<br>") || w("Nothing recorded"),
    ];
  });
  const findings = findingsOf(group, words);
  const late = report.readinessFrom === "sheet" && report.readinessDate !== report.to;
  return section(
    "Can it be recovered",
    `<p class="answer">${verdictOf(words, group.verdict)}</p><p class="note">${source}</p>` +
      (late ? `<p class="box">${w("The last day of the period holds no judgement of this group, so this is the last day that does")}</p>` : "") +
      table(["If this happens", "Verdict", "What was judged"], events, "") +
      `<p class="note">${w("These five labels and their order are KloudView's own rules, not an official standard")}</p>` +
      (group.fullyVisible === false
        ? `<p class="box">${w("Findings about servers outside your scope are left out. The verdicts still count them. Left out")}: ${escapeHTML(Number(group.hiddenFindings))}</p>`
        : "") +
      `<h3>${w("What was found, and what to do next")}</h3>` +
      (findings.map((finding) => findingBlock(finding, words, at)).join("") || `<p>${w("Nothing was found against this group")}</p>`),
  );
}

function daysSection(report, words) {
  const rows = dayStretches(report.days).map((stretch) => [
    rec(stretch.from === stretch.to ? stretch.from : `${stretch.from} – ${stretch.to}`),
    escapeHTML(stretch.count),
    stretch.day.state === "judged"
      ? verdictOf(words, stretch.day.verdict)
      : `<span class="mark ${stretch.day.state === "before-group" || stretch.day.state === "not-yet" ? "none" : "warn"}">${known(DAY_TEXT, stretch.day.state)}</span>${
          stretch.day.reason ? `<br>${rec(stretch.day.reason)}` : ""
        }`,
    stretch.day.state === "judged"
      ? words.eventOrder
          .map((name) => `${known(words.events, name)}: ${known(words.verdicts, (stretch.day.events || []).find((event) => event.event === name)?.verdict || "unknown")}`)
          .join("<br>")
      : "",
    escapeHTML(stretch.signed),
  ]);
  const gaps = (report.days || []).filter((day) => ["missing", "failed", "not-judged", "not-in-sheet"].includes(day.state));
  const changes = report.changes || { items: [] };
  const at = (value) => escapeHTML(formatDateTimeIn(value, report.timezone));
  return section(
    "How the verdict changed",
    `<h3>${w("Day by day, from the daily sheets")}</h3>` +
      table(["Days", "How many", "Verdict", "By event", "Days signed off"], rows, "") +
      `<p>${w("Days of this period with no judgement of this group")}: ${escapeHTML(gaps.length)}${
        gaps.length ? `<br>${rec(gaps.map((day) => day.date).join(", "))}` : ""
      }</p>` +
      `<h3>${w("The moments a verdict moved")}</h3>` +
      table(
        ["When", "Became", "By event"],
        [...(changes.before ? [{ ...changes.before, before: true }] : []), ...(changes.items || [])].map((change) => [
          `${at(change.at)}${change.before ? `<br><small>${w("Already so when the period began")}</small>` : ""}`,
          verdictOf(words, change.verdict),
          (change.events || []).map((event) => `${known(words.events, event.event)}: ${known(words.verdicts, event.verdict)}`).join("<br>"),
        ]),
        "No change is kept from this period",
      ) +
      `<p class="note">${w("Changes in what was found that moved no verdict")}: ${escapeHTML(Number(changes.otherMoves || 0))}</p>` +
      (changes.complete === false
        ? `<p class="box">${w("This list is not whole. Only a group's newest changes are kept, and older ones of this period may be gone")}. ${
            changes.missingBefore ? `${w("Kept from")} ${at(changes.missingBefore)}` : ""
          }</p>`
        : ""),
  );
}

function drillsSection(report, at) {
  const switches = (report.switches || []).map((each) => [
    `<b>${escapeHTML(each.drill ? "DRILL" : "REAL")}</b> ${known(KIND_TEXT, each.kind)}<br>${rec(each.runId)}`,
    at(each.declaredAt),
    each.notFinished
      ? pill("unknown", "It had not ended when this report was read as of")
      : `${known(RUN_STATUS_TEXT, each.status)}<br>${each.stands ? pill("good", "Stands as a proof") : pill("warn", "Does not stand as a proof")}`,
    each.notFinished
      ? ""
      : `${w("Recovery time, as measured")}: ${recoveryTime(each)} ${within(each.timing?.withinRto)}${
          each.ceiling ? ` ${w("Published")} ${rec(each.ceiling.text)} ${within(each.ceiling.met)}` : ""
        }<br>${w("Data loss")}: ${measuredLoss(each)} ${within(each.withinRpo)}`,
    each.notFinished
      ? ""
      : `${w("Proven")}: ${escapeHTML(Number(each.proven))} · ${w("On people's word")}: ${escapeHTML(Number(each.attested))} · ${w("Not settled")}: ${escapeHTML((each.unsettled || []).length)}<br>${w("Steps without an answer")}: ${escapeHTML((each.unansweredSteps || []).length)}${
          (each.unansweredSteps || []).length ? `<br>${rec(each.unansweredSteps.join(", "))}` : ""
        }<br>${w("The way home")}: ${
          each.kind === "failback" ? w("This is the way home") : each.wayBack ? (each.wayBack.succeeded ? w("Proven") : w("Failed")) : w("Not on record by then")
        }`,
  ]);
  const restores = (report.restoreDrills || []).map((each) => [
    `${rec(each.drill.drill)}<br>${rec(each.drill.nodeName || each.drill.nodeId)}<br>${rec(each.drill.id)}`,
    at(each.drill.startedAt),
    drillOutcome(each.drill, each.passed),
    `${w("Restore time")}: ${restoreTimeCell(each)} ${alone(each.overRto)}<br>${w("Data loss")}: ${
      each.pointBehindSeconds == null ? known(LOSS_UNMEASURED_TEXT, each.lossUnmeasured) : span(each.pointBehindSeconds)
    } ${within(each.withinRpo)}`,
    each.drill.onRecoverySite ? w("At the recovery site") : w("Not at the recovery site"),
  ]);
  const hidden = (count) => (count > 0 ? `<p class="box">${w("Left out because they are outside your scope")}: ${escapeHTML(Number(count))}</p>` : "");
  return section(
    "The drills held",
    `<h3>${w("Switches")}</h3>` +
      table(["Which", "Declared", "Outcome", "As measured", "Servers, steps and the way home"], switches, "None on record in this period") +
      hidden(report.hiddenSwitches) +
      `<h3>${w("Restore drills")}</h3>` +
      table(["Which", "Started", "Outcome", "As measured", "Where"], restores, "None on record in this period") +
      hidden(report.hiddenDrills) +
      `<p class="note">${w("A drill belongs to the period it was declared or started in, and is held against the target the group had then. That is KloudView's own rule")}</p>`,
  );
}

function notCheckedSection(report, words) {
  const listed = [
    ...(report.readiness?.notChecked || []).map((each) => [
      Object.hasOwn(words.unchecked, each.code) ? w(words.unchecked[each.code]) : rec(each.text),
      basisList(each.basis),
    ]),
    ...(report.notRecorded || []).map((each) => [
      `${w("Asked every year and not recorded by KloudView, so whether it was done is not known here")}: ${w(each.text)}`,
      rec(`${each.source.document} ${each.source.article}`),
    ]),
    ...NOT_IN_PERIOD.map((text) => [w(text), own()]),
  ];
  return section("What was not checked", `<p>${w("None of these is counted as passing")}</p>${table(["Question", "Basis"], listed, "")}`);
}
const NOT_IN_PERIOD = [
  "Whether a verdict moved and moved back between two evaluations is not seen",
  "Whether people followed the firm's own manual, call tree and staffing plan is not recorded",
];

function periodReport(report, words) {
  const at = (value) => escapeHTML(formatDateTimeIn(value, report.timezone));
  const switchDue = report.due || [];
  return (
    heading("Recovery readiness report", report.groupName, report.timezone, at, report.generatedAt) +
    facts([
      ["Period", rec(`${report.from} – ${report.to}`)],
      ["State of the period", report.closed ? w("Over") : w("Still running. It includes today, so this report will read differently later")],
    ]) +
    verdictSection(report, words, at) +
    targetSection(report.target, at, !report.closed) +
    ((report.targetChanges || []).length
      ? `<p class="box">${w("The target changed inside this period, on")}: ${rec(
          report.targetChanges.map((change) => change.date).join(", "),
        )}</p>`
      : "") +
    drillsSection(report, at) +
    dueSection(switchDue, at, report.asOf) +
    daysSection(report, words) +
    notCheckedSection(report, words) +
    frozenSection([
      ["The daily sheets", true, "A day can be taken again only on that day"],
      ["The verdict this report opens with", report.closed, report.closed ? "It is from a daily sheet" : "The period includes today"],
      ["The switches held", report.closed, report.closed ? "What a drill came to after the period is left out" : "The period includes today"],
      ["The restore drills held", false, "The host can send its record again, for example after a later clean-up"],
      ["The moments a verdict moved", false, "Only a group's newest 100 changes are kept, so old ones drop off this list"],
      ["Days signed off", false, "A day can be signed after it is over"],
      ["What you may see", false, "It follows the grants you hold now"],
    ])
  );
}

// ---- the page and the file ----

// The styles are here and not in styles.css so that the file and the page are
// one thing. A page of paper is black on white whatever theme the console is
// in, and no meaning rests on a colour: every mark carries its word.
const REPORT_STYLE = `
.dr-report{background:#fff;color:#111;font:10.5pt/1.5 "Apple SD Gothic Neo","Malgun Gothic","Noto Sans CJK KR","Noto Sans KR",system-ui,sans-serif;max-width:190mm;margin:0 auto;padding:10mm;overflow-wrap:anywhere;word-break:keep-all}
.dr-report h1{font-size:17pt;margin:0 0 1mm}.dr-report h2{font-size:12.5pt;margin:7mm 0 2mm;border-bottom:1.5px solid #111;padding-bottom:1mm;break-after:avoid}
.dr-report h3{font-size:10.5pt;margin:4mm 0 1.5mm;break-after:avoid}.dr-report p{margin:1.5mm 0}.dr-report .subject{font-size:13pt;font-weight:600}
.dr-report table{width:100%;border-collapse:collapse;margin:2mm 0;table-layout:auto;font-size:9.5pt}
.dr-report th,.dr-report td{border:1px solid #999;padding:1.2mm 2mm;text-align:left;vertical-align:top;color:#111;background:none;font-size:9.5pt;text-transform:none;letter-spacing:0;white-space:normal}
.dr-report thead{display:table-header-group}.dr-report thead th{background:#eee;font-weight:600}.dr-report tr{break-inside:avoid}
.dr-report .facts th{width:32%;font-weight:600;background:#f6f6f6}.dr-report ul{margin:1.5mm 0;padding-left:6mm}
.dr-report .note,.dr-report small{color:#444;font-size:9pt}.dr-report .box{border:1px solid #111;padding:2mm 3mm;margin:2mm 0}
.dr-report .mark{border:1px solid #111;padding:0 1.5mm;display:inline-block;font-weight:600}.dr-report .mark.good{border-color:#176b36;color:#176b36}
.dr-report .mark.warn{border-style:dashed;border-color:#8a5a00;color:#8a5a00}.dr-report .mark.bad{border-width:2px;border-color:#a11919;color:#a11919}
.dr-report .mark.unknown{border-style:dotted;border-width:2px;border-color:#444;color:#111}.dr-report .mark.none{border-color:#777;color:#333}
.dr-report .answer{font-size:14pt}.dr-report .finding{margin:3mm 0;break-inside:avoid-page}
@page{size:A4;margin:14mm}@media print{.dr-report{max-width:none;padding:0}}
`;

// The article. `kind` is which of the three was read: "switch", "restore" or
// "group". words are the console's own readiness vocabulary, so a report and
// the readiness page cannot say one finding two ways.
export function reportArticle(kind, report, words) {
  const body =
    kind === "switch" ? switchReport(report) : kind === "restore" ? restoreReport(report) : periodReport(report, words);
  return `<style>${REPORT_STYLE}</style><article class="dr-report" lang="${escapeHTML(getLang())}" data-i18n-skip>${body}</article>`;
}

// The file: the article in one language, whole. The policy in its head is what
// makes "works offline" a fact about the file rather than a hope: nothing in it
// may fetch or run anything.
export function reportFile(kind, report, words, lang) {
  return withLang(lang, () => {
    const title = `${report.groupName || report.target?.groupName || ""} ${translateLive("Recovery report")}`;
    return `<!DOCTYPE html>\n<html lang="${escapeHTML(getLang())}"><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${escapeHTML(title)}</title></head><body style="margin:0;background:#fff">${reportArticle(kind, report, words)}</body></html>\n`;
  });
}

export function reportFilename(kind, id, report, lang) {
  const part = {
    switch: () => `${report.drill ? "drill" : "real"}-switchover-${id}`,
    restore: () => `restore-drill-${id}`,
    group: () => `readiness-${id}-${report.from}-${report.to}`,
  }[kind]();
  return `kloudview-dr-report-${part}-${lang}.html`.replace(/[^\w.-]+/g, "_");
}

// Where a report is read from, for the page and for the file alike.
export function reportPath({ kind, id, from, to }, file = "") {
  const key = encodeURIComponent(id);
  const query = new URLSearchParams();
  if (kind === "group" && from) query.set("from", from);
  if (kind === "group" && to) query.set("to", to);
  // The server writes the query into the audit entry, so this is how that
  // entry says a file was taken and in which language.
  if (file) query.set("file", file);
  const path = {
    switch: `/api/v1/runbook-runs/${key}/failover-record`,
    restore: `/api/v1/dr-drills/${key}/report`,
    group: `/api/v1/protection-groups/${key}/readiness-report`,
  }[kind];
  return query.size ? `${path}?${query}` : path;
}
