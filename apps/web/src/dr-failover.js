// The console view of a disaster failover: the plan for one group, the
// declaration that authorises it, and the failover while it runs.
//
// This is the screen somebody reads at three in the morning, under more
// pressure than they have ever been under at work. Everything here follows
// from that, and six rules hold over every view in this file.
//
// The first is the one the fencing screens hold to (see power-fencing.js):
// proven, attested and not known are three different answers, and they stay
// three. Each carries its own word, its own bracket shape in mono, its own
// border shape and its own glyph through the tone classes styles.css gives a
// shape to (✓ ! ?). The colour is the last of the four signals and never the
// only one. Not known never reads as fine and never reads as down: it has the
// question mark, the dotted border and the words to say so.
//
// The second is that there is one next step. At every moment this page says
// the single thing to do now -- never a list of options ranked by likelihood.
// nextStep below is the whole of that decision, as one ordered table, so the
// page cannot grow a second opinion about what to do.
//
// The third is that a step there is no way back from is marked before anybody
// could run it, never after. The marker is drawn on the procedure as it is
// read, and the warning sits ahead of the step in the page itself. After the
// promote, nothing here offers an undo or a roll back: the way home is a
// failback, which is a different procedure with its own loss.
//
// The fourth is that a drill says DRILL and a real one says REAL, on every
// screen, in every message and on every record, in the server's own word from
// drillWords. This file never writes either word itself: a console that spelled
// it would be a second place for the one thing nobody may have two answers
// about.
//
// The fifth is that what the server said -- a gap's problem, what a step leaves
// behind, what is safe and unsafe after it, why a group cannot be fenced -- is
// shown in the server's own sentences, marked data-i18n-skip, never paraphrased
// here. A console that rewrote them would be a second opinion on a procedure.
//
// The sixth is the convention the run views already hold to: a bare <span>
// holds a word from the dictionary, and anything carrying somebody's text -- a
// node name, a service name, a declarer's own words -- is escaped and marked.
import { card } from "./components.js";
import { formatDateTime, formatSpan, formatWhen, getLang } from "./i18n.js";
import { escapeHTML } from "./ui.js";

// ---- the four words ----

// What a step established about the thing it acted on. Four answers, and none
// of them stands for another: a fence a controller measured and a fence two people looked
// at are not the same fence, and neither is the same as nothing being known.
// Only the classes styles.css gives a glyph may be used as a tone.
export const CERTAINTY_TONES = { proven: "ok", reported: "info", attested: "warn", unknown: "unknown" };
export const CERTAINTY_TEXT = {
  proven: "Proven",
  reported: "Reported off by its controller",
  attested: "Attested, not proven",
  unknown: "Not known",
};
// The text marker. Each answer has its own brackets as well as its own word, so
// the four are told apart by shape in a black-and-white printout and by
// anybody who reads the marker aloud.
export const CERTAINTY_MARKS = {
  proven: "[PROVEN]",
  reported: "{CONTROLLER SAYS OFF}",
  attested: "(ATTESTED, NOT PROVEN)",
  unknown: "<NOT KNOWN>",
};
// The class that gives each marker its own border shape, for the same reason.
export const CERTAINTY_SHAPES = { proven: "proven", reported: "reported", attested: "attested", unknown: "not-known" };
// What each answer means for the decision in front of the reader. The last is
// the one this vocabulary exists for: not known is its own answer, and it is
// none of the others.
export const CERTAINTY_MEANING = {
  proven:
    "Something measured this and it holds.",
  reported:
    "The management controller reported the power off twice and the server went quiet. Nothing read the server itself. It settles a fence, and a controller can be wrong.",
  attested:
    "People looked and said so, under their own accounts. Nothing measured it, so it is not proof, and it runs out.",
  unknown:
    "Nothing was established either way. A step that was sent and never answered looks exactly like one that was never sent, so this never means it is fine and never means it is down. A person decides what happens next.",
};

// What a step established, from the operation it ran and the answer it got.
// A step nobody has run yet, and a step that answered nothing, are both not
// known; a fence two people attested is attested however well it went; a power
// cut is as good as the controller that reported it; and
// nothing else is proven unless it succeeded. A failed step establishes
// nothing, which is not the same as it being known to have done nothing.
export function stepCertainty(step = {}) {
  if (step.status !== "succeeded") return "unknown";
  return { "fence.attested": "attested", "power.fence": "reported" }[step.operation] || "proven";
}

// The answer, as four signals at once: a glyph, a bracketed marker, a word,
// and -- last of the four -- a colour. An answer this console has no word for
// is shown as the server sent it, under the marker for an answer nobody here
// recognises.
export function certaintyMark(certainty) {
  const known = CERTAINTY_TEXT[certainty] !== undefined;
  const key = known ? certainty : "unknown";
  // The markers carry angle brackets of their own, so they are written into the
  // page as text like any other value. The dictionary keys on what the browser
  // reads back out of the node, which is the marker as it is spelled here.
  return `<span class="fence-outcome ${CERTAINTY_TONES[key]}"><i class="dot"></i><b class="fence-mark ${
    CERTAINTY_SHAPES[key]
  }">${escapeHTML(CERTAINTY_MARKS[key])}</b> <span${known || !certainty ? "" : ' data-i18n-skip'}>${
    known || !certainty ? CERTAINTY_TEXT[key] : escapeHTML(certainty)
  }</span></span>`;
}

// The legend. It is on the page rather than in the documentation because the
// person reading it is reading it during an outage, and because a page that can
// be printed has to carry the key to its own markers.
export function certaintyLegendCard() {
  const row = (certainty) =>
    `<tr><td>${certaintyMark(certainty)}</td><td>${CERTAINTY_MEANING[certainty]}</td></tr>`;
  return card(
    "How to read these answers",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Answer</th><th>What it means</th></tr></thead><tbody>${Object.keys(
      CERTAINTY_TEXT,
    )
      .map(row)
      .join("")}</tbody></table></div><div class="card-body"><div class="field-hint">Four answers and they stay four. Each carries a word and a marker of its own, so none of them depends on its colour.</div></div>`,
  );
}

// ---- a drill, or the real thing ----

// The shape and the tone each of the server's two words is drawn with. They are
// keyed on the server's word rather than on the flag, so a console that was
// sent a word it does not know draws it as what it is rather than as the other
// one. Neither key may share a shape, a tone or a glyph with the other: that
// sharing is the whole failure this guards against.
export const DRILL_TONES = { DRILL: "info", REAL: "critical" };
export const DRILL_SHAPES = { DRILL: "drill", REAL: "real" };
export const DRILL_MEANING = {
  DRILL: "This is an exercise. It runs the whole procedure against real hosts, and every record it writes says DRILL.",
  REAL: "This is not an exercise. Services are being moved and data will be lost.",
};

// The mark every screen carries. The word is the server's own, from the
// declaration's drillWords, and this console never writes either word itself.
// A declaration with no word is drawn as a declaration whose word did not
// arrive, which is not the same as either answer.
export function drillMark(declaration = {}) {
  const word = String(declaration.drillWords ?? "");
  const shape = DRILL_SHAPES[word];
  if (!shape) {
    return `<span class="fence-outcome unknown"><i class="dot"></i><b class="fence-mark not-known">${escapeHTML(
      CERTAINTY_MARKS.unknown,
    )}</b> <span>This declaration did not say whether it is a drill</span></span>`;
  }
  return `<span class="fence-outcome ${DRILL_TONES[word]}"><i class="dot"></i><b class="fence-mark ${
    DRILL_SHAPES[word]
  }" data-i18n-skip>${escapeHTML(word)}</b> <span>${DRILL_MEANING[word]}</span></span>`;
}

// The banner at the top of every screen that has a declaration behind it.
export function drillBanner(declaration) {
  if (!declaration) return "";
  return `<div class="dr-drill-banner">${drillMark(declaration)}</div>`;
}

// ---- the one next step ----

// What to do now, as one ordered table. The first rule that matches is the
// answer, and the last matches everything, so there is always exactly one.
//
// This is a table rather than a chain of conditions in a view because the rule
// it enforces is that the page has one answer to "what do I do now". A second
// place that worked it out would be a second answer, and the person reading
// this at three in the morning would have to choose between them.
//
// Nothing here decides whether an action is allowed. The server answers that --
// mayApprove, mayWithdraw, mayStart, each with its refusal -- and these rules
// read those answers rather than keeping a second copy of the rules behind them.
const NEXT_STEP_RULES = [
  {
    code: "cannot-be-fenced",
    when: (plan) => !plan.fenceable,
    // The only gap whose close is worth putting here: with no fence there is no
    // procedure at all, so the close is the whole of what can be done.
    heading: "This group cannot be failed over. Close the fence gap first.",
    detail: (plan) => plan.notFenceable,
    fromServer: true,
  },
  {
    code: "dependency-not-ready",
    when: (plan) => (plan.dependsOn || []).some((group) => group.ready === false),
    heading: "Another group has to move first.",
    detail: (plan) => {
      const first = (plan.dependsOn || []).find((group) => group.ready === false) || {};
      return `${first.groupName || first.groupId || ""}: ${first.reason || first.why || ""}`;
    },
    fromServer: true,
  },
  {
    code: "blocking-gap",
    when: (plan) => blockingGaps(plan).length > 0,
    heading: "Close this before anything else.",
    detail: (plan) => blockingGaps(plan)[0].close,
    fromServer: true,
  },
  {
    code: "declare",
    when: (plan) => !plan.declaration,
    heading: "Declare the disaster. Nothing runs until somebody does, and a second person agrees.",
    action: "declare-disaster",
  },
  {
    code: "approve",
    when: (plan) => plan.declaration?.mayApprove === true,
    heading: "Approve it, naming the loss you are approving.",
    action: "approve-declaration",
  },
  {
    code: "await-approval",
    when: (plan) => plan.declaration?.status === "declared",
    heading: "Wait for the second person. A failover takes one declaration and one approval, and they are two people.",
    detail: (plan) => plan.declaration.approveRefusal,
    fromServer: true,
  },
  {
    // The plan's own mayStart, which answers for THIS reader rather than for the
    // declaration. It is true only where every grant the start needs is held,
    // the power fence and the traffic switch included, which nobody can work out
    // from the outside. The declaration's mayStart is a weaker question -- may
    // this declaration be started by anybody -- and gating on it is how a button
    // comes to look available and be refused.
    code: "start",
    when: (plan) => plan.mayStart === true,
    heading: "Start the failover.",
    action: "start-failover",
  },
  {
    code: "running",
    when: (plan) => plan.declaration?.status === "started",
    heading: "The failover is running. Read the run, and the step it has stopped on.",
    action: "open-failover-run",
  },
  {
    // Everything else the start is refused for, in the server's one sentence:
    // a grant this reader does not hold, a declaration that ran out, one
    // already spent, one for another kind. A reader who cannot start it needs
    // to know who to go and find, so the reason replaces the button rather
    // than the button simply being absent.
    code: "cannot-start",
    when: (plan) => Boolean(plan.startRefusal),
    heading: "This cannot be started by you, now. Read why, and go and find whoever can.",
    detail: (plan) => plan.startRefusal,
    fromServer: true,
  },
  {
    code: "nothing-to-do",
    when: () => true,
    heading: "Nothing to do here now.",
  },
];

// Every gap that makes this plan impossible, in the order the server sent them.
export const blockingGaps = (plan = {}) =>
  (plan.gaps || []).filter((gap) => gap.severity === "blocking");

// The single thing to do now.
export function nextStep(plan = {}) {
  const rule = NEXT_STEP_RULES.find((candidate) => candidate.when(plan));
  const detail = rule.detail ? rule.detail(plan) : "";
  return {
    code: rule.code,
    heading: rule.heading,
    detail: String(detail ?? ""),
    // Whether the detail is the server's own sentence, which is shown as it was
    // written and never translated.
    fromServer: Boolean(rule.fromServer),
    action: rule.action || "",
  };
}

// The next step, as the first thing on the page. One heading, one sentence, and
// at most one button: a reader under pressure gets an instruction, not a menu.
// Every value here is escaped, the heading included. The headings are this
// file's own words and carry no markup, so escaping leaves them exactly as the
// dictionary keys on them; what it buys is that a detail the server wrote can
// never be the one value on this card that reaches the page raw.
export function nextStepCard(plan = {}, button = "") {
  const step = nextStep(plan);
  const detail = step.detail
    ? `<p class="dr-next-detail wrap-any${step.fromServer ? ' mono" data-i18n-skip' : '"'}>${escapeHTML(
        step.detail,
      )}</p>`
    : "";
  return `<div class="card dr-next-step"><div class="card-head"><div class="card-title">What to do now</div></div><div class="card-body"><p class="dr-next-heading">${escapeHTML(
    step.heading,
  )}</p>${detail}${button ? `<div class="dr-next-action">${button}</div>` : ""}</div></div>`;
}

// ---- small pieces every view below is built from ----

// A labelled line whose value is somebody's text.
const fact = (label, value) =>
  `<div class="run-fact"><span>${label}</span><span class="mono wrap-any" data-i18n-skip>${escapeHTML(
    value,
  )}</span></div>`;
// The same, for a value a formatter already wrote in the reader's language.
const factAt = (label, formatted) =>
  `<div class="run-fact"><span>${label}</span><span class="mono">${formatted}</span></div>`;
// The same, for a word from the dictionary.
const factWord = (label, word) =>
  `<div class="run-fact"><span>${label}</span><span>${word}</span></div>`;
// A sentence the server wrote, shown as it was written.
const said = (value) => `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(value)}</div>`;

// What the three procedures are called, in the words a page uses.
export const PLAN_KIND_TEXT = {
  failover: "Failover",
  "planned-switch": "Planned switch",
  failback: "Failback",
};

// What a declaration may name, and what each one means for what runs.
export const DECLARATION_EVENT_TEXT = {
  "server-lost": "The server is gone or unreachable",
  "site-lost": "The whole primary site is gone",
  "planned-switch": "A switch made on purpose, with nothing lost",
  "come-home": "Going back to the side it came from, now rebuilt",
};

// Where a declaration has got to.
export const DECLARATION_STATUS_TONES = {
  declared: "warn",
  approved: "info",
  started: "info",
  withdrawn: "unknown",
  expired: "unknown",
  spent: "unknown",
};
export const DECLARATION_STATUS_TEXT = {
  declared: "Declared, waiting for a second person",
  approved: "Approved, the failover may be started",
  started: "The failover has been started",
  withdrawn: "Withdrawn",
  expired: "Ran out",
  spent: "Spent: its run has finished",
};

// A word with the glyph its tone class carries.
const toneMark = (tone, word) => `<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`;

const statusMark = (status) =>
  DECLARATION_STATUS_TEXT[status]
    ? toneMark(DECLARATION_STATUS_TONES[status], DECLARATION_STATUS_TEXT[status])
    : `<span class="unknown"><i class="dot"></i><span class="mono" data-i18n-skip>${escapeHTML(
        status || "",
      )}</span></span>`;

// ---- what is lost ----

// The figure an approver is shown, and everything it does not cover. The
// sentence with the number in it is the server's own: a sentence with a figure
// in it cannot be translated whole, which is why the API writes it.
export function lossCard(loss = {}) {
  const known = loss.known === true && loss.worstBehindSeconds !== undefined && loss.worstBehindSeconds !== null;
  const figure = known
    ? `<div class="dr-loss-figure ${loss.overRpo ? "critical" : "warn"}"><i class="dot"></i><span class="mono">${formatSpan(
        loss.worstBehindSeconds,
      )}</span></div>`
    : `<div class="dr-loss-figure unknown"><i class="dot"></i><b class="fence-mark not-known">${escapeHTML(
        CERTAINTY_MARKS.unknown,
      )}</b> <span>How much would be lost cannot be read from this group's evidence</span></div>`;
  const target =
    loss.rpoMinutes === undefined || loss.rpoMinutes === null
      ? factWord("The target", "This group has no recovery point target written down")
      : factAt("The target", formatSpan(Number(loss.rpoMinutes) * 60));
  const over = known && loss.overRpo ? factWord("Against the target", "Already outside it") : "";
  const unknowns = (loss.unknowns || [])
    .map((sentence) => `<li class="wrap-any" data-i18n-skip>${escapeHTML(sentence)}</li>`)
    .join("");
  return card(
    "What would be lost",
    `<div class="card-body">${figure}${
      lossWords(loss) ? said(lossWords(loss)) : ""
    }<div class="dr-facts">${target}${over}${
      loss.observedAt ? factAt("Read at", formatDateTime(loss.observedAt)) : ""
    }</div>${
      unknowns
        ? `<div class="section-label"><span>What this figure does not cover</span></div><ul class="fence-sentences">${unknowns}</ul>`
        : ""
    }</div>`,
  );
}

// ---- the gaps ----

export const GAP_SEVERITY_TONES = { blocking: "critical", warning: "warn" };
export const GAP_SEVERITY_TEXT = {
  blocking: "Stops this plan",
  warning: "Should be closed",
};

// Every gap, each with the one thing to do about it. The server gives every gap
// a close, including the ones whose close is that nothing here can close them:
// a gap with no next step is a screen that tells somebody off.
export function gapsCard(plan = {}) {
  const gaps = plan.gaps || [];
  if (!gaps.length) {
    return card(
      "What stands in the way",
      `<div class="card-body"><p class="muted">Nothing is open against this plan.</p></div>`,
    );
  }
  const row = (gap) =>
    `<tr><td>${
      GAP_SEVERITY_TEXT[gap.severity]
        ? toneMark(GAP_SEVERITY_TONES[gap.severity], GAP_SEVERITY_TEXT[gap.severity])
        : `<span class="unknown"><i class="dot"></i><span class="mono" data-i18n-skip>${escapeHTML(
            gap.severity || "",
          )}</span></span>`
    }<div class="muted mono" data-i18n-skip>${escapeHTML(gap.code || "")}</div></td><td class="wrap-any mono" data-i18n-skip>${escapeHTML(
      gap.subject || "—",
    )}</td><td class="wrap-any" data-i18n-skip>${escapeHTML(
      gap.problem || "",
    )}</td><td class="wrap-any dr-gap-close" data-i18n-skip>${escapeHTML(gap.close || "")}</td></tr>`;
  return card(
    "What stands in the way",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>How bad</th><th>What it is about</th><th>The problem</th><th>What to do about it</th></tr></thead><tbody>${gaps
      .map(row)
      .join("")}</tbody></table></div>`,
  );
}

// ---- the procedure ----

// The marker on a step there is no way back from. It is drawn wherever the
// procedure is drawn, which is before anybody could have run it, and it says
// what it means rather than only marking it.
export const NO_UNDO_MARK = "[NO WAY BACK AFTER THIS]";
export const NO_UNDO_WARNING =
  "After this step there is no undo. The recovery side will have accepted writes, and the way home is a failback: a different procedure, with its own data loss. Read the whole plan before you start it.";

const noUndoMark = () =>
  `<span class="fence-outcome critical dr-no-undo"><i class="dot"></i><b class="fence-mark no-way-back">${escapeHTML(
    NO_UNDO_MARK,
  )}</b></span>`;

// The index of the first step there is no way back from, or -1. The procedure
// is drawn with the warning ahead of that step, never beside it and never
// after: a reader who meets the warning has not yet read the step it is about.
export const firstNoUndoIndex = (plan = {}) =>
  (plan.states || []).findIndex((state) => state.noUndo === true);

// The whole procedure, readable in full, with what each step leaves behind and
// what is safe and unsafe from there. A plan is read before it is run, so every
// step carries its state from the start rather than growing one as it goes.
export function procedureCard(plan = {}, steps = []) {
  const states = plan.states || [];
  const warnAt = firstNoUndoIndex(plan);
  const rows = (plan.procedure || []).map((step, index) => {
    const state = states[index] || {};
    const planned = steps[index] || {};
    const certainty = planned.status ? stepCertainty({ ...planned, operation: step.operation }) : "";
    const warning =
      index === warnAt
        ? `<tr class="dr-no-undo-row"><td colspan="3"><div class="dr-no-undo-warning">${noUndoMark()}<p>${NO_UNDO_WARNING}</p></div></td></tr>`
        : "";
    return `${warning}<tr${state.noUndo ? ' class="dr-past-no-undo"' : ""}><td class="mono">${
      Number(index) + 1
    }</td><td><div class="wrap-any" data-i18n-skip>${escapeHTML(step.name || "")}</div>${
      step.operation ? `<div class="muted mono" data-i18n-skip>${escapeHTML(step.operation)}</div>` : ""
    }${step.targetId ? `<div class="muted mono" data-i18n-skip>${escapeHTML(step.targetId)}</div>` : ""}${
      state.noUndo ? noUndoMark() : ""
    }${certainty ? certaintyMark(certainty) : ""}${
      planned.refusal ? said(planned.refusal) : ""
    }</td><td><div class="section-label"><span>If it stops here</span></div>${said(state.after || "")}<div class="section-label"><span>Safe from here</span></div>${said(
      state.safe || "",
    )}<div class="section-label"><span>Not safe from here</span></div>${said(state.unsafe || "")}</td></tr>`;
  });
  return card(
    "The whole procedure",
    `<div class="table-wrap"><table class="table compact dr-procedure"><thead><tr><th>#</th><th>The step</th><th>Where this leaves the group</th></tr></thead><tbody>${rows.join(
      "",
    )}</tbody></table></div><div class="card-body"><div class="field-hint">Nothing here may be done out of order: the fence comes before the promote, every time.</div></div>`,
  );
}

// ---- the paper copy ----

// This plan as numbered instructions somebody can follow with no KloudView at
// all, because KloudView may be on the site that was lost.
//
// Every line is the server's, unchanged. The server reads the live declaration
// before it builds the plan, so its own title line already carries the right
// word, and a plan read with no declaration behind it says REAL -- the safe way
// round. This console adds nothing and rewrites nothing: a paper copy that
// disagreed with the screen, in either direction, is worse than no paper copy.
export function byHandText(plan = {}) {
  return (plan.byHand || []).join("\n");
}

// What the file is called. The drill word is in the name so that a sheet
// printed at a rack is not mistaken for the other kind before it is read. It is
// the plan's own drillWords, which is the word inside the file as well, so the
// name and the first line cannot drift apart.
export function byHandFilename(plan = {}) {
  return `${String(plan.drillWords ?? "")}-${plan.kind || "failover"}-${plan.groupId || "group"}.txt`;
}

// ---- the plan page ----

// A group that cannot be fenced gets no procedure, because there is none. What
// it gets is why, in the server's own words, and the one thing to do about it.
function notFenceableCard(plan = {}) {
  return card(
    "There is no plan for this group",
    `<div class="card-body"><p class="dr-no-plan"><span class="critical"><i class="dot"></i><span>Every server that could still be writing this group's data has to be stoppable before there is a failover to run.</span></span></p>${said(
      plan.notFenceable || "",
    )}<div class="field-hint">Nothing below offers a procedure. A plan that fenced nothing would promote behind a server that is still writing, and two servers writing to one set of data is worse than one server down.</div></div>`,
  );
}

// What this plan is about, before any of it is read.
function planHeadCard(plan = {}) {
  const nodes = (names) =>
    names && names.length
      ? `<span class="mono wrap-any" data-i18n-skip>${escapeHTML(names.join(", "))}</span>`
      : `<span>None</span>`;
  return card(
    "This plan",
    `<div class="card-body"><div class="dr-facts">${fact(
      "The group",
      plan.groupName || plan.groupId || "",
    )}${factWord("What this is", PLAN_KIND_TEXT[plan.kind] || "")}${
      PLAN_KIND_TEXT[plan.kind] ? "" : fact("What this is", plan.kind || "")
    }${fact("The site it is leaving", plan.primarySiteId || "—")}${fact(
      "The site it is going to",
      plan.recoverySiteId || "—",
    )}<div class="run-fact"><span>Stopped on the old side</span>${nodes(
      plan.primarySideNodes,
    )}</div><div class="run-fact"><span>Started on the new side</span>${nodes(
      plan.recoverySideNodes,
    )}</div><div class="run-fact"><span>Has to be fenced first</span>${nodes(
      plan.fenceRequired,
    )}</div>${
      plan.rtoMinutes === undefined || plan.rtoMinutes === null
        ? ""
        : factAt("Recovery time target", formatSpan(Number(plan.rtoMinutes) * 60))
    }${factAt("Read at", formatDateTime(plan.generatedAt))}</div></div>`,
  );
}

// Another group this one needs first. One way round: a shared base goes first.
function dependenciesCard(plan = {}) {
  const groups = plan.dependsOn || [];
  if (!groups.length) return "";
  const row = (group) =>
    `<tr><td class="wrap-any" data-i18n-skip>${escapeHTML(
      group.groupName || group.groupId || "",
    )}</td><td>${
      group.ready === true
        ? toneMark("ok", "Ready")
        : toneMark("critical", "Not where it needs to be")
    }</td><td class="wrap-any" data-i18n-skip>${escapeHTML(
      group.why || "",
    )}</td><td class="wrap-any" data-i18n-skip>${escapeHTML(group.reason || "")}</td></tr>`;
  return card(
    "Groups that have to move first",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>The group</th><th>Where it is</th><th>Why this one needs it</th><th>What is not ready</th></tr></thead><tbody>${groups
      .map(row)
      .join("")}</tbody></table></div>`,
  );
}

// The plan for one group, as the page somebody reads at three in the morning.
//
// The order is the order it is read in: what to do now, then what authorises
// it, then what would be lost, then the whole procedure, then what stands in
// the way. A group that cannot be fenced gets why instead of a procedure.
export function failoverPlanView(plan = {}, steps = [], tools = "") {
  const declaration = plan.declaration || null;
  return (
    drillBanner(declaration) +
    nextStepCard(plan, tools) +
    (declaration ? declarationCard(declaration) : "") +
    planHeadCard(plan) +
    (plan.fenceable ? lossCard(plan.loss) : "") +
    (plan.fenceable ? "" : notFenceableCard(plan)) +
    dependenciesCard(plan) +
    (plan.fenceable ? procedureCard(plan, steps) : "") +
    gapsCard(plan) +
    certaintyLegendCard()
  );
}

// ---- the declaration ----

// The live declaration, if there is one: who declared it, what they saw, why,
// and how long it stands. Their words are their own and are shown as they typed
// them.
export function declarationCard(declaration = {}) {
  return card(
    "What authorises this",
    `<div class="card-body"><div class="dr-facts">${factWord(
      "Where this has got to",
      statusMark(declaration.status),
    )}${factWord("Drill or real", drillMark(declaration))}${factWord(
      "What was declared",
      DECLARATION_EVENT_TEXT[declaration.event] || "",
    )}${
      DECLARATION_EVENT_TEXT[declaration.event] ? "" : fact("What was declared", declaration.event || "")
    }${fact("Declared by", declaration.declaredBy || "")}${factAt(
      "Declared at",
      formatDateTime(declaration.declaredAt),
    )}${
      declaration.approvedBy ? fact("Approved by", declaration.approvedBy) : ""
    }${declaration.approvedAt ? factAt("Approved at", formatDateTime(declaration.approvedAt)) : ""}${
      Number(declaration.secondsLeft) > 0
        ? factAt("This runs out in", formatSpan(declaration.secondsLeft))
        : factWord("This runs out in", "It has run out")
    }</div><div class="section-label"><span>What they saw</span></div>${said(
      declaration.observed || "",
    )}<div class="section-label"><span>Why they declared it</span></div>${said(declaration.why || "")}${
      declaration.approvalWhy
        ? `<div class="section-label"><span>Why the second person agreed</span></div>${said(declaration.approvalWhy)}`
        : ""
    }${
      declaration.withdrawnBy
        ? `<div class="section-label"><span>Withdrawn</span></div>${said(
            declaration.withdrawnWhy || "",
          )}<div class="dr-facts">${fact("Withdrawn by", declaration.withdrawnBy)}</div>`
        : ""
    }${evidenceChanges(declaration)}</div>`,
  );
}

// What has moved since this was approved. A word that changed is a decision to
// make again, which is why the server answers in words rather than figures.
function evidenceChanges(declaration = {}) {
  const changes = declaration.evidenceChanges || [];
  if (!changes.length) return "";
  const row = (change) =>
    `<tr><td class="wrap-any mono" data-i18n-skip>${escapeHTML(
      change.subject || "",
    )}</td><td class="mono" data-i18n-skip>${escapeHTML(change.name || "")}</td><td class="mono" data-i18n-skip>${escapeHTML(
      change.was || "",
    )}</td><td class="mono" data-i18n-skip>${escapeHTML(change.now || "")}</td></tr>`;
  return `<div class="section-label"><span>What has changed since it was approved</span></div><div class="table-wrap"><table class="table compact"><thead><tr><th>What it is about</th><th>Which fact</th><th>It was</th><th>It is now</th></tr></thead><tbody>${changes
    .map(row)
    .join("")}</tbody></table></div>`;
}

// The form. The event is a closed list, because each one means something
// different for what a failover does, and both free-text fields are required:
// a declaration with no words is a button press.
export function declarationFields(group = {}) {
  const option = (value) =>
    `<option value="${escapeHTML(value)}">${DECLARATION_EVENT_TEXT[value]}</option>`;
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(
      group.name || group.id || "",
    )}</strong></p>` +
    `<div class="form-row"><label>WHAT HAS HAPPENED</label><select id="declaration-event">${Object.keys(
      DECLARATION_EVENT_TEXT,
    )
      .map(option)
      .join("")}</select></div>` +
    `<div class="form-row"><label>WHAT YOU SAW</label><textarea id="declaration-observed" rows="4"></textarea><div class="field-hint">What you looked at, and what it said. Not what you concluded from it.</div></div>` +
    `<div class="form-row"><label>WHY YOU ARE DECLARING IT</label><textarea id="declaration-why" rows="4"></textarea><div class="field-hint">Why this is a disaster and not something to wait out. A second person reads this before they agree.</div></div>` +
    `<div class="form-row"><label><input type="checkbox" id="declaration-drill"> This is a drill</label><div class="field-hint">A drill runs the whole procedure against real hosts. It is marked on every screen, in every message and on every record, and it is never a way to try the real thing out.</div></div>`
  );
}

// The second person's word. The loss is shown as a figure and they are made to
// name it: an approval that does not name the loss is not an approval of it.
// The form never fills the figure in behind them -- the server checks that what
// comes back is what this page showed, and refuses the approval where it is not.
export function approvalFields(declaration = {}) {
  const loss = declaration.loss || {};
  const known = loss.known === true && loss.worstBehindSeconds !== undefined && loss.worstBehindSeconds !== null;
  const figure = known
    ? `<div class="dr-loss-figure ${loss.overRpo ? "critical" : "warn"}"><i class="dot"></i><span class="mono">${formatSpan(
        loss.worstBehindSeconds,
      )}</span></div>`
    : `<div class="dr-loss-figure unknown"><i class="dot"></i><b class="fence-mark not-known">${escapeHTML(
        CERTAINTY_MARKS.unknown,
      )}</b> <span>How much would be lost cannot be read from this group's evidence</span></div>`;
  // The two answers are two radios with nothing chosen, so that approving a
  // known loss and approving that it cannot be known are two different things a
  // person does on purpose. Neither is pre-selected.
  const choice = known
    ? `<label class="dr-ack-choice"><input type="radio" name="loss-ack" id="loss-ack-figure" value="figure"> <span>I have read this figure and I am approving this much loss:</span> <span class="mono" data-i18n-skip>${escapeHTML(
        String(loss.worstBehindSeconds),
      )}</span> <span>seconds</span></label>`
    : `<label class="dr-ack-choice"><input type="radio" name="loss-ack" id="loss-ack-unknown" value="unknown"> <span>I have read that how much would be lost cannot be known, and I am approving that</span></label>`;
  return (
    `<p class="confirm-target">${drillMark(declaration)}</p>` +
    `<div class="card-body">${figure}${lossWords(loss) ? said(lossWords(loss)) : ""}${
      (loss.unknowns || []).length
        ? `<div class="section-label"><span>What this figure does not cover</span></div><ul class="fence-sentences">${(
            loss.unknowns || []
          )
            .map((sentence) => `<li class="wrap-any" data-i18n-skip>${escapeHTML(sentence)}</li>`)
            .join("")}</ul>`
        : ""
    }</div>` +
    `<div class="section-label"><span>What was declared</span></div>${said(declaration.observed || "")}${said(
      declaration.why || "",
    )}` +
    consequences(declaration) +
    `<div class="form-row">${choice}</div>` +
    `<div class="form-row"><label>WHY YOU AGREE</label><textarea id="approval-why" rows="4"></textarea><div class="field-hint">An approval with no words is a second button press and not a second judgement.</div></div>`
  );
}

// What approving this means, in the server's own words, before the person
// agrees to it.
//
// The sentences come from the server and this console writes none of them. The
// one thing that must never differ between two screens is what somebody is
// agreeing to, and a console that wrote its own list would be a second list --
// which, on the screen where a bank's ledger is switched off, is how a line
// comes to be left out or softened.
//
// For a drill the server sends two sentences a real declaration does not: that
// the interruption is real, and that what is written at the recovery site has
// to be brought back by hand. They are above the loss figure deliberately,
// because they are the two that should make somebody stop.
// lossWords is the loss sentence in the reader's language. The server builds it
// twice, because a sentence with a figure in it cannot go through a dictionary,
// and this console showed the English one whatever the language was set to.
export function lossWords(loss = {}) {
  const korean = loss.summaryKorean || "";
  return getLang() === "ko" && korean ? korean : loss.summary || "";
}

export function consequences(declaration = {}) {
  // The server sends both languages, line for line, because these sentences
  // carry names and counts and cannot be translated by a dictionary of whole
  // strings. A Korean console with no Korean list falls back to the English
  // one rather than showing nothing: a reader handed the wrong language can
  // still act on it, and a reader handed an empty box cannot.
  const korean = declaration.consequencesKorean || [];
  const lines = getLang() === "ko" && korean.length > 0 ? korean : declaration.consequences || [];
  if (lines.length === 0) return "";
  return (
    `<div class="section-label"><span>What you are approving</span></div>` +
    `<ul class="fence-sentences" data-dr-consequences>${lines
      .map((line) => `<li class="wrap-any" data-i18n-skip>${escapeHTML(line)}</li>`)
      .join("")}</ul>`
  );
}

// What the approval sends: the loss the person named, in seconds, or -1 where
// this page told them it could not be known. Null where they named neither,
// which the caller refuses rather than guessing at.
export function approvalLoss(declaration = {}, chose = "") {
  const loss = declaration.loss || {};
  const known = loss.known === true && loss.worstBehindSeconds !== undefined && loss.worstBehindSeconds !== null;
  if (chose === "unknown" && !known) return -1;
  if (chose === "figure" && known) return Number(loss.worstBehindSeconds);
  return null;
}

// Taking a declaration back, which is one request until the first host is
// touched and refused for ever afterwards.
export function withdrawalFields(declaration = {}) {
  return (
    `<p class="confirm-target">${drillMark(declaration)}</p>` +
    `<div class="section-label"><span>What was declared</span></div>${said(declaration.observed || "")}` +
    `<div class="form-row"><label>WHY YOU ARE TAKING IT BACK</label><textarea id="withdrawal-why" rows="4"></textarea></div>` +
    `<div class="field-hint">A declaration can be withdrawn until the first change is made to a host. After that there is nothing to withdraw: the change is on the host, and the way back is a procedure of its own.</div>`
  );
}

// Starting it. The last screen before the procedure runs, so it carries the
// whole of what is about to happen: the drill word, the loss, and the step
// there is no way back from -- which is read here, before anybody has pressed
// anything, and never for the first time afterwards.
export function startFailoverConfirm(plan = {}, declaration = {}) {
  const warnAt = firstNoUndoIndex(plan);
  const step = warnAt >= 0 ? (plan.procedure || [])[warnAt] || {} : null;
  return (
    `<p class="confirm-target">${drillMark(declaration)}</p>` +
    `<div class="card-body"><div class="dr-facts">${fact(
      "The group",
      plan.groupName || "",
    )}${factWord("What this is", PLAN_KIND_TEXT[plan.kind] || "")}${fact(
      "Under declaration",
      declaration.id || "",
    )}${fact("Declared by", declaration.declaredBy || "")}${fact(
      "Approved by",
      declaration.approvedBy || "",
    )}</div></div>` +
    (step
      ? `<div class="dr-no-undo-warning">${noUndoMark()}<p>${NO_UNDO_WARNING}</p><div class="dr-facts">${factAt(
          "The step it happens at",
          `${Number(warnAt) + 1}`,
        )}${fact("Which is", step.name || "")}</div></div>`
      : "") +
    lossCard(plan.loss)
  );
}

// ---- the failover while it runs ----

// Where the group is now, and what is safe next. One step is the one in front
// of the person: the first that has not finished. Everything else is context.
export function runningStepIndex(steps = []) {
  const at = steps.findIndex((step) => !["succeeded", "skipped"].includes(step.status));
  return at;
}

// The failover while it runs: for each step what is proven, what is not, and
// where the group is if it stops there. The step there is no way back from is
// marked the same way it was marked on the plan, because it is the same fact
// and a reader who learnt it there has learnt it here.
export function failoverRunView(plan = {}, run = {}, declaration = null) {
  const steps = run.steps || [];
  const at = runningStepIndex(steps);
  const states = plan.states || [];
  const current = at >= 0 ? steps[at] : null;
  const state = at >= 0 ? states[at] || {} : {};
  const passed = states.slice(0, Math.max(at, 0)).some((each) => each.noUndo === true);
  return (
    drillBanner(declaration) +
    (current
      ? `<div class="card dr-next-step"><div class="card-head"><div class="card-title">What to do now</div></div><div class="card-body"><p class="dr-next-heading">Read step ${
          Number(at) + 1
        } and what it has answered.</p><div class="wrap-any" data-i18n-skip>${escapeHTML(
          current.name || "",
        )}</div>${certaintyMark(
          stepCertainty(current),
        )}<div class="section-label"><span>If it stops here</span></div>${said(
          state.after || "",
        )}<div class="section-label"><span>Safe from here</span></div>${said(
          state.safe || "",
        )}<div class="section-label"><span>Not safe from here</span></div>${said(state.unsafe || "")}</div></div>`
      : `<div class="card dr-next-step"><div class="card-head"><div class="card-title">What to do now</div></div><div class="card-body"><p class="dr-next-heading">Every step has finished. Tell the people waiting what is proven and what is not, in those words.</p></div></div>`) +
    (passed
      ? `<div class="dr-no-undo-warning">${noUndoMark()}<p>This failover is past the step there is no way back from. The way home is a failback, which rebuilds the old side from this one and has its own data loss. It is a different procedure and it is not started here.</p></div>`
      : "") +
    procedureCard(plan, steps) +
    certaintyLegendCard()
  );
}
