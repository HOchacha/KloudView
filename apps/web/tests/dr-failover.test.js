import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import {
  CERTAINTY_MARKS,
  CERTAINTY_SHAPES,
  CERTAINTY_TEXT,
  CERTAINTY_TONES,
  DRILL_MEANING,
  DRILL_SHAPES,
  DRILL_TONES,
  NO_UNDO_MARK,
  approvalFields,
  approvalLoss,
  byHandFilename,
  byHandText,
  certaintyLegendCard,
  certaintyMark,
  declarationCard,
  drillMark,
  failoverPlanView,
  failoverRunView,
  firstNoUndoIndex,
  lossCard,
  lossWords,
  nextStep,
  nextStepCard,
  procedureCard,
  startFailoverConfirm,
  stepCertainty,
  withdrawalFields,
} from "../src/dr-failover.js";
import { ko, setLang, translateLive } from "../src/i18n.js";
import { loadApp } from "./app-harness.js";

// The page as the console itself draws it, rather than the views on their own:
// the plan page is reached by its own address and has to hold together through
// app.js, not only through the module the views live in.
const { failoverPlanPage, failoverStepButton, state, stepFailoverStart } = await loadApp([
  "failoverPlanPage",
  "failoverStepButton",
  "state",
  "stepFailoverStart",
]);

// Queued replies for the calls a step makes, in order, and the requests it
// actually sent. The same shape the DR sheet tests use.
function server(...replies) {
  const sent = [];
  globalThis.fetch = async (path, options) => {
    sent.push({ path, body: options?.body, method: options?.method });
    const [status, payload] = replies.shift();
    return { ok: status < 400, status, json: async () => payload };
  };
  return sent;
}

// A node name and a service name come from a host, and a declarer's words come
// from a person at three in the morning. Every fixture below carries text that
// closes a tag, so a view that forgot to escape one fails rather than passing
// quietly.
const HOSTILE_NODE = `r1n10<img src=x onerror="alert(1)">`;
const HOSTILE_WORDS = `the rack is <script>alert("gone")</script> dark & silent`;

// One group's plan as GET /api/v1/protection-groups/{id}/failover-plan sends it.
const plan = (over = {}) => ({
  groupId: "pg1",
  groupName: HOSTILE_NODE,
  kind: "failover",
  // The plan's own marking, which the server reads off the live declaration
  // before it builds the plan, and the fingerprint the start sends back.
  drill: false,
  drillWords: "REAL",
  planFingerprint: "a1b2c3d4e5f60718",
  // Whether THIS reader may start it, as the plan route answers it. False with
  // no declaration behind the plan, which is the ordinary case.
  mayStart: false,
  startRefusal:
    "nobody has declared a disaster for this group. A failover takes one declaration and one approval, and they are two people",
  fenceable: true,
  notFenceable: "",
  runnable: true,
  primarySiteId: "s1",
  recoverySiteId: "s2",
  primarySideNodes: [HOSTILE_NODE],
  recoverySideNodes: ["r2n10"],
  targetIds: [HOSTILE_NODE, "r2n10"],
  fenceRequired: [HOSTILE_NODE],
  procedure: [
    { name: "Approve this failover", operation: "" },
    { name: "Cut the power to the old primary", operation: "power.fence", targetId: HOSTILE_NODE },
    { name: "Promote the standby", operation: "postgres.promote", targetId: "r2n10" },
    { name: "Start postgresql.service", operation: "service.start", targetId: "r2n10" },
  ],
  states: [
    {
      index: 0,
      name: "Approve this failover",
      after: "nothing has been touched. This group is where it was",
      safe: "anything, including withdrawing the declaration",
      unsafe: "nothing",
      noUndo: false,
    },
    {
      index: 1,
      name: "Cut the power to the old primary",
      after: "the power to this server is off and proven, or it is not and the run has stopped to ask",
      safe: "going on where it is proven",
      unsafe: "promoting anything on an unknown",
      noUndo: false,
    },
    {
      index: 2,
      name: "Promote the standby",
      after: "this cluster is a primary and accepts writes",
      safe: "going on: starting what depends on it",
      unsafe: "any attempt to go back. The way home is a failback, which rebuilds the old side from this one",
      noUndo: true,
    },
    {
      index: 3,
      name: "Start postgresql.service",
      after: "this service is running on the recovery side",
      safe: "going on, or stopping and reading its own log",
      unsafe: "letting the old side's copy of this service start",
      noUndo: true,
    },
  ],
  gaps: [],
  loss: {
    known: true,
    sources: [],
    worstBehindSeconds: 180,
    rpoMinutes: 5,
    overRpo: false,
    unknowns: ["anything written in the last 30 seconds may not be counted"],
    summary: "the newest copy on the recovery side is 180 seconds behind",
    observedAt: "2026-12-29T05:00:00Z",
  },
  dependsOn: [],
  rtoMinutes: 60,
  rpoMinutes: 5,
  byHand: [
    "Failover of a group. REAL. Generated 2026-12-29T05:00:00Z.",
    "This is what KloudView would do. Nothing below may be done out of order.",
    "1. Approve this failover",
    "2. Cut the power to the old primary [power.fence]",
    "3. Promote the standby [postgres.promote] -- past this point there is no simple way back",
  ],
  generatedAt: "2026-12-29T05:00:00Z",
  steps: [],
  ...over,
});

// A live declaration as the API answers it. drillWords is the server's own word
// and is the only place either word comes from.
const declaration = (over = {}) => ({
  id: "dec1",
  groupId: "pg1",
  groupName: HOSTILE_NODE,
  drill: false,
  drillWords: "REAL",
  event: "server-lost",
  observed: HOSTILE_WORDS,
  why: HOSTILE_WORDS,
  status: "declared",
  evidence: {},
  loss: {
    known: true,
    worstBehindSeconds: 180,
    rpoMinutes: 5,
    overRpo: false,
    unknowns: [],
    summary: "180 seconds behind",
  },
  evidenceChanges: [],
  fenceRequired: [HOSTILE_NODE],
  targetIds: [HOSTILE_NODE],
  declaredBy: HOSTILE_WORDS,
  declaredAt: "2026-12-29T05:00:00Z",
  expiresAt: "2026-12-29T05:30:00Z",
  secondsLeft: 1800,
  mayApprove: false,
  mayWithdraw: true,
  mayStart: false,
  startRefusal: "",
  ...over,
});

const gap = (over = {}) => ({
  code: "controller-unproven",
  severity: "blocking",
  subject: HOSTILE_NODE,
  problem: "this server's controller has never been proven to answer",
  close: "check the controller from the power fencing screen",
  ...over,
});

// Where the marker is in the page, so a test can say one thing comes before
// another rather than only that both are present.
const at = (html, needle) => html.indexOf(needle);

const inKo = (fn) => {
  setLang("ko");
  try {
    return fn();
  } finally {
    setLang("en");
  }
};

// ---- a drill is never the real thing ----

// The whole of this feature's worst failure is a drill mistaken for a real
// failover, or a real one mistaken for a drill. So no screen may draw them the
// same way, and every signal a reader could be going by has to differ: the
// word, the border shape, the tone class, the glyph, and the sentence.
test("a drill and a real failover are drawn differently by every signal", () => {
  const drill = drillMark(declaration({ drill: true, drillWords: "DRILL" }));
  const real = drillMark(declaration({ drill: false, drillWords: "REAL" }));
  assert.notEqual(drill, real);
  // The word itself, which is the server's and not this console's.
  assert.match(drill, /DRILL/);
  assert.match(real, /REAL/);
  assert.doesNotMatch(drill, /REAL/);
  assert.doesNotMatch(real, /DRILL/);
  // The border shape, which is what a monochrome printout is read by.
  assert.notEqual(DRILL_SHAPES.DRILL, DRILL_SHAPES.REAL);
  assert.match(drill, new RegExp(`fence-mark ${DRILL_SHAPES.DRILL}`));
  assert.match(real, new RegExp(`fence-mark ${DRILL_SHAPES.REAL}`));
  // The tone, which carries the glyph.
  assert.notEqual(DRILL_TONES.DRILL, DRILL_TONES.REAL);
  // And the sentence, so a reader who reads only the prose still learns which
  // of the two this is.
  assert.notEqual(DRILL_MEANING.DRILL, DRILL_MEANING.REAL);
  assert.match(drill, /exercise/);
  assert.match(real, /not an exercise/);
});

// Every screen, not only the banner: the plan page, the approval, the
// withdrawal and the start all carry a declaration, and a reader meeting any
// one of them alone has to be told which kind it is.
test("no screen that shows a declaration can show a drill and a real one the same way", () => {
  const screens = {
    plan: (d) => failoverPlanView(plan({ declaration: d }), [], ""),
    declaration: (d) => declarationCard(d),
    approval: (d) => approvalFields(d),
    withdrawal: (d) => withdrawalFields(d),
    start: (d) => startFailoverConfirm(plan(), d),
    run: (d) => failoverRunView(plan(), { steps: [] }, d),
  };
  for (const [name, screen] of Object.entries(screens)) {
    const drill = screen(declaration({ drill: true, drillWords: "DRILL" }));
    const real = screen(declaration({ drill: false, drillWords: "REAL" }));
    assert.notEqual(drill, real, `${name} draws a drill and a real one identically`);
    assert.match(drill, /DRILL/, `${name} does not say DRILL on a drill`);
    assert.match(real, /REAL/, `${name} does not say REAL on a real one`);
    assert.doesNotMatch(drill, /\bREAL\b/, `${name} says REAL on a drill`);
  }
});

// The word is the server's. A console that spelled it would be a second place
// for the one thing nobody may have two answers about, so a word this console
// does not know is drawn as neither of the two rather than guessed at.
test("a declaration whose word did not arrive is drawn as neither kind", () => {
  for (const drillWords of ["", undefined, "TEST", "drill"]) {
    const html = drillMark(declaration({ drillWords }));
    assert.match(html, /did not say whether it is a drill/);
    assert.doesNotMatch(html, new RegExp(`fence-mark (${DRILL_SHAPES.DRILL}|${DRILL_SHAPES.REAL})`));
  }
});

// A drill's record says so too. The by-hand sheet is a record, and it is the
// one a person carries to a rack where there is no console to check against.
//
// The server reads the live declaration before it builds the plan, so the word
// is already in its own text. This console passes that text through untouched,
// which is what this test is really about: the sheet says DRILL because the
// server said it, not because the console patched it afterwards.
test("a drill's by-hand download never says REAL", () => {
  const drillPlan = plan({
    drill: true,
    drillWords: "DRILL",
    byHand: [
      "Failover of a group. DRILL. Generated 2026-12-29T05:00:00Z.",
      "This is what KloudView would do. Nothing below may be done out of order.",
      "1. Approve this failover",
    ],
  });
  const text = byHandText(drillPlan);
  assert.match(text, /DRILL/);
  assert.doesNotMatch(text, /\bREAL\b/);
  // Nothing added and nothing rewritten: a paper copy that disagreed with the
  // screen, in either direction, is worse than no paper copy.
  assert.equal(text, drillPlan.byHand.join("\n"));
  assert.equal(byHandText(plan()), plan().byHand.join("\n"));
});

// The name on the file and the word inside it come from one field, so the two
// cannot drift apart. A sheet printed at a rack is told apart before it is
// opened, and it still says the same thing once it is.
test("the download's first line and its filename carry the plan's own word", () => {
  for (const word of ["DRILL", "REAL"]) {
    const body = plan({
      drill: word === "DRILL",
      drillWords: word,
      byHand: [`Failover of a group. ${word}. Generated 2026-12-29T05:00:00Z.`, "1. Approve this failover"],
    });
    const first = byHandText(body).split("\n")[0];
    assert.ok(first.includes(body.drillWords), `the first line does not carry ${word}`);
    assert.equal(byHandFilename(body), `${word}-failover-pg1.txt`);
    // And the name is the word that is inside the file, not a second opinion.
    assert.ok(byHandFilename(body).startsWith(`${first.match(/\b(DRILL|REAL)\b/)[1]}-`));
  }
});

// ---- everything a person or a host typed is escaped ----

test("a hostile node name cannot close a tag on any screen", () => {
  const body = plan({
    declaration: declaration(),
    gaps: [gap({ severity: "warning" })],
    dependsOn: [{ groupId: "pg2", groupName: HOSTILE_NODE, why: HOSTILE_WORDS, ready: false, reason: HOSTILE_WORDS }],
  });
  const screens = [
    failoverPlanView(body, [], ""),
    procedureCard(body, []),
    startFailoverConfirm(body, declaration()),
    failoverRunView(body, { steps: [{ name: HOSTILE_NODE, status: "succeeded" }] }, declaration()),
  ];
  for (const html of screens) {
    // The name is on the page, and it is on it as text.
    assert.match(html, /r1n10&lt;img/);
    assert.doesNotMatch(html, /<img/);
    assert.doesNotMatch(html, /onerror="alert/);
  }
});

test("a declarer's own words are escaped wherever they are shown", () => {
  const live = declaration();
  for (const html of [
    declarationCard(live),
    approvalFields(live),
    withdrawalFields(live),
    failoverPlanView(plan({ declaration: live }), [], ""),
  ]) {
    assert.match(html, /&lt;script&gt;/);
    assert.doesNotMatch(html, /<script>/);
    // The ampersand they typed is their ampersand and not the start of an entity.
    assert.match(html, /dark &amp; silent/);
  }
});

// A gap's text names a node and quotes what a host said, so it is escaped too,
// and it is marked as the server's own sentence rather than translated.
test("a gap's subject and sentences are escaped and left in the server's words", () => {
  const html = failoverPlanView(plan({ gaps: [gap()], runnable: false }), [], "");
  assert.match(html, /r1n10&lt;img/);
  assert.doesNotMatch(html, /<img/);
  assert.match(html, /data-i18n-skip/);
});

// ---- the step there is no way back from ----

// The marking is the point of this screen, and the whole of it is that it
// happens before. A reader who meets the warning has not yet read the promote.
test("the no-undo warning is marked before the promote, never after", () => {
  const body = plan();
  assert.equal(firstNoUndoIndex(body), 2);
  const html = procedureCard(body, []);
  const warning = at(html, "dr-no-undo-warning");
  const promote = at(html, "postgres.promote");
  assert.ok(warning > -1, "the procedure carries no no-undo warning");
  assert.ok(promote > -1, "the procedure does not name the promote");
  assert.ok(warning < promote, "the warning is drawn after the promote it is about");
  // And the marker itself is on the step, so the row is unmistakable on its own.
  assert.match(html, new RegExp(NO_UNDO_MARK.replace(/[[\]]/g, "\\$&")));
});

// The same fact, on the last screen before anybody could press anything. This
// is the screen the marking exists for: it is read before the start, not after.
test("the start confirmation names the step there is no way back from", () => {
  const html = startFailoverConfirm(plan(), declaration({ status: "approved", mayStart: true }));
  assert.match(html, /dr-no-undo-warning/);
  assert.match(html, /Promote the standby/);
  assert.match(html, /there is no undo/);
  // It names the way home by its own name, so nobody reads "no undo" as "stuck".
  assert.match(html, /failback/);
});

// A plan whose promote has already run is past it, and from there the word is
// failback. Nothing on these screens offers an undo or a roll back, because
// neither exists: demoting a cluster that has accepted writes is a second
// decision with its own data loss, not an undo of the first.
test("after the promote the way back is a failback, and nothing offers an undo", () => {
  const run = {
    steps: [
      { name: "Approve this failover", status: "succeeded" },
      { name: "Cut the power", status: "succeeded", operation: "power.fence" },
      { name: "Promote the standby", status: "succeeded", operation: "postgres.promote" },
      { name: "Start postgresql.service", status: "pending", operation: "service.start" },
    ],
  };
  const html = failoverRunView(plan(), run, declaration({ status: "started", drillWords: "REAL" }));
  assert.match(html, /failback/i);
  // No button, action or offer of an undo. The phrase "there is no undo" is a
  // statement that none exists, so what is checked is that nothing is offered.
  assert.doesNotMatch(html, /data-action="[^"]*undo/i);
  assert.doesNotMatch(html, /data-action="[^"]*roll-?back/i);
  assert.doesNotMatch(html, /roll back/i);
  assert.doesNotMatch(html, />\s*Undo\s*</);
});

// ---- a group that cannot be fenced ----

// The honest answer to a group whose old primary cannot be stopped from
// writing: there is no failover, and the page says why instead of offering a
// procedure that would promote behind a server that is still writing.
test("a group that cannot be fenced shows why, and no plan at all", () => {
  const why =
    "r1n10 has no management controller recorded and no second way to stop it writing, so nothing here can prove it has stopped";
  const body = plan({
    fenceable: false,
    notFenceable: why,
    runnable: false,
    procedure: [],
    states: [],
    gaps: [gap({ code: "cannot-fence", close: "record a controller for this server" })],
    byHand: ["Failover of a group. REAL. Generated 2026-12-29T05:00:00Z.", "THERE IS NO PLAN FOR THIS GROUP: " + why],
  });
  const html = failoverPlanView(body, [], "");
  // The reason, in the server's own words.
  assert.match(html, /There is no plan for this group/);
  assert.ok(html.includes(why.replace(/&/g, "&amp;")), "the page does not say why it cannot be fenced");
  // And no procedure: not an empty table, not a disabled button, nothing.
  assert.doesNotMatch(html, /The whole procedure/);
  assert.doesNotMatch(html, /dr-procedure/);
  assert.doesNotMatch(html, /data-action="start-failover"/);
  // The gap that would close it still carries its one next step.
  assert.match(html, /record a controller for this server/);
});

// The by-hand copy of a group with no plan is the one somebody prints and
// carries, so it says there is no plan rather than running out of steps.
test("the by-hand copy of a group with no plan says so", () => {
  const body = plan({
    fenceable: false,
    notFenceable: "nothing can stop r1n10 writing",
    byHand: ["Failover of a group. REAL. Generated now.", "THERE IS NO PLAN FOR THIS GROUP: nothing can stop r1n10 writing"],
  });
  assert.match(byHandText(body), /THERE IS NO PLAN FOR THIS GROUP/);
});

// ---- one next step, and only one ----

test("the page says exactly one thing to do, whatever else is open", () => {
  // Three blocking gaps and a dependency: still one instruction.
  const body = plan({
    runnable: false,
    gaps: [gap(), gap({ code: "standby-behind", close: "let the standby catch up" }), gap({ code: "no-declarers" })],
  });
  const html = failoverPlanView(body, [], "");
  assert.equal(html.split("dr-next-step").length - 1, 1, "more than one next step on the page");
  const step = nextStep(body);
  assert.equal(step.code, "blocking-gap");
  assert.equal(step.detail, "check the controller from the power fencing screen");
  // The other two closes are on the page as the full picture, but only the
  // first is the instruction.
  assert.match(nextStepCard(body), /check the controller from the power fencing screen/);
  assert.doesNotMatch(nextStepCard(body), /let the standby catch up/);
});

// The order the rules fire in is the order a recovery actually goes in, and the
// first rule that matches is the whole answer.
test("the next step follows the recovery in order", () => {
  const cases = [
    [plan({ fenceable: false, notFenceable: "no fence" }), "cannot-be-fenced"],
    [plan({ dependsOn: [{ groupId: "pg2", groupName: "DNS", ready: false, reason: "not moved" }] }), "dependency-not-ready"],
    [plan({ runnable: false, gaps: [gap()] }), "blocking-gap"],
    [plan(), "declare"],
    [plan({ declaration: declaration({ mayApprove: true }) }), "approve"],
    [plan({ declaration: declaration({ status: "declared" }) }), "await-approval"],
    // The plan's mayStart, not the declaration's: the plan's is the one that
    // has asked whether this reader holds every grant the start needs.
    [plan({ mayStart: true, startRefusal: "", declaration: declaration({ status: "approved" }) }), "start"],
    [plan({ declaration: declaration({ status: "started", runId: "r1" }) }), "running"],
  ];
  for (const [body, code] of cases) assert.equal(nextStep(body).code, code, `wrong next step for ${code}`);
  // A group that cannot be fenced is told that first, even when it also has a
  // blocking gap and no declaration: there is no plan to declare one against.
  assert.equal(
    nextStep(plan({ fenceable: false, notFenceable: "no fence", runnable: false, gaps: [gap()] })).code,
    "cannot-be-fenced",
  );
});

// ---- proven, reported, attested and not known stay four ----

test("no answer collapses into another", () => {
  const words = Object.values(CERTAINTY_TEXT);
  const marks = Object.values(CERTAINTY_MARKS);
  const shapes = Object.values(CERTAINTY_SHAPES);
  const tones = Object.values(CERTAINTY_TONES);
  for (const list of [words, marks, shapes, tones]) assert.equal(new Set(list).size, 4, list.join(" / "));
  // And each is drawn with its own word and its own marker, not only a colour.
  for (const key of Object.keys(CERTAINTY_TEXT)) {
    const html = certaintyMark(key);
    assert.match(html, new RegExp(`fence-mark ${CERTAINTY_SHAPES[key]}`));
    assert.ok(html.includes(CERTAINTY_TEXT[key]), `${key} is drawn without its word`);
  }
  // The legend is on the page, because a page that can be printed has to carry
  // the key to its own markers.
  const legend = certaintyLegendCard();
  for (const word of words) assert.ok(legend.includes(word), `the legend omits ${word}`);
});

// Not known is its own answer. It is the one a reader is most likely to round
// to one of the others, so it reads as neither.
test("not known never reads as fine and never reads as down", () => {
  const html = certaintyMark("unknown");
  assert.equal(CERTAINTY_TONES.unknown, "unknown");
  assert.notEqual(CERTAINTY_TONES.unknown, CERTAINTY_TONES.proven);
  assert.match(html, /NOT KNOWN/);
  assert.match(certaintyLegendCard(), /never means it is fine and never means it is down/);
  // A step nobody has run, and a step that answered nothing, are both not known
  // -- and a fence two people attested is never promoted to proven.
  assert.equal(stepCertainty({ status: "pending" }), "unknown");
  assert.equal(stepCertainty({ status: "unknown" }), "unknown");
  assert.equal(stepCertainty({ status: "failed", operation: "power.fence" }), "unknown");
  assert.equal(stepCertainty({ status: "succeeded", operation: "fence.attested" }), "attested");
  assert.equal(stepCertainty({ status: "succeeded", operation: "power.fence" }), "reported");
  assert.equal(stepCertainty({ status: "succeeded", operation: "service.fence" }), "proven");
});

// ---- the approval names the loss ----

// An approval that does not name the loss is not an approval of it, so the
// figure is shown and the person picks it. Nothing is chosen for them.
test("the approval shows the loss and fills nothing in behind the approver", () => {
  const live = declaration({ mayApprove: true });
  const html = approvalFields(live);
  assert.match(html, /180/);
  assert.doesNotMatch(html, /checked/);
  // Neither answer until they choose one, and the caller refuses a blank.
  assert.equal(approvalLoss(live, ""), null);
  assert.equal(approvalLoss(live, "figure"), 180);
  // A loss nobody could read is approved as -1, and only as -1.
  const blind = declaration({ loss: { known: false, unknowns: ["nothing places a recovery point"] } });
  assert.equal(approvalLoss(blind, "unknown"), -1);
  assert.equal(approvalLoss(blind, "figure"), null);
  assert.equal(approvalLoss(live, "unknown"), null);
  assert.match(approvalFields(blind), /cannot be read from this group's evidence/);
});

// ---- what the second person is agreeing to ----

// The sentences are the server's and this console writes none of them: the one
// thing that must never differ between two screens is what somebody is agreeing
// to, and a console with its own list would be a second list.
test("the approval says what approving it means, in the server's own words", () => {
  const html = approvalFields(
    declaration({
      mayApprove: true,
      consequences: [
        "The service is interrupted.",
        "1 server is stopped from writing, and stays stopped: node-01.",
      ],
    }),
  );
  assert.match(html, /data-dr-consequences/);
  assert.ok(html.includes("1 server is stopped from writing, and stays stopped: node-01."));
  // In the order the server sent them: the drill sentences come first for a
  // reason, and a console that sorted them would undo it.
  assert.ok(
    html.indexOf("The service is interrupted.") < html.indexOf("1 server is stopped"),
    "the sentences were reordered",
  );
});

// A declaration the server sent no list for shows no empty box.
test("a declaration with no consequences shows no block at all", () => {
  assert.doesNotMatch(approvalFields(declaration({ mayApprove: true })), /data-dr-consequences/);
});

// A server sentence carries a group name and a host name, both typed by a
// person, so both reach the page as text.
test("the consequences reach the page as text", () => {
  const html = approvalFields(
    declaration({ mayApprove: true, consequences: ["<img src=x onerror=alert(1)> of Core<b>"] }),
  );
  assert.doesNotMatch(html, /<img src=x/);
  assert.match(html, /&lt;img src=x/);
});

// ---- Korean ----

test("every word this screen adds reads in Korean", () => {
  const strings = [
    "What to do now",
    "The whole procedure",
    "What would be lost",
    "What stands in the way",
    "There is no plan for this group",
    "Declare a disaster",
    "Approve this declaration",
    "Start the failover",
    "If it stops here",
    "Safe from here",
    "Not safe from here",
    "Proven",
    "Attested, not proven",
    "Not known",
    "[NO WAY BACK AFTER THIS]",
    "Drill or real",
    "This is a drill",
    "Failover",
    "Failback",
  ];
  for (const text of strings) assert.notEqual(ko[text], undefined, `no Korean for ${text}`);
  for (const text of strings) assert.notEqual(inKo(() => translateLive(text)), text, text);
  // The three procedures take the names the Korean guide uses, so the console
  // and the docs do not use different words for the same screen. 페일오버 is the
  // named procedure, which leaves 전환 free to be qualified: 계획 전환, 복귀 전환,
  // and the traffic screen's own 트래픽 전환.
  assert.equal(ko.Failover, "페일오버");
  assert.equal(ko["Planned switch"], "계획 전환");
  assert.equal(ko.Failback, "복귀 전환");
  // Nothing this screen renders may say a bare 전환 for the named procedure. The
  // check is over the strings this file's own views put on the page, read out of
  // the module, so it stays a lever as strings are added and does not reach
  // into entries other screens own.
  const views = readFileSync(new URL("../src/dr-failover.js", import.meta.url), "utf8");
  const mine = Object.entries(ko).filter(
    ([english, korean]) => typeof korean === "string" && views.includes(`"${english}"`),
  );
  assert.ok(mine.length > 40, `only ${mine.length} of this screen's strings were found; the scan has drifted`);
  for (const [english, korean] of mine) {
    assert.doesNotMatch(korean, /(?<![계획복귀트래픽] )전환/u, `${english} → ${korean}`);
  }
  // The step a running failover is stopped on carries its number, so it is
  // matched rather than keyed, and it still reads in Korean.
  assert.equal(inKo(() => translateLive("Read step 3 and what it has answered.")), "3단계와 그 단계가 답한 내용을 읽으세요.");
});

// ---- the page itself ----

// Everything above tests the views. This tests the page: that the console
// reaches them, that a plan opened by its address draws the banner, the one
// next step, the marking and the download, and that the group's name is still
// escaped after it has been through app.js as well.
test("the plan page draws the whole screen through the console", () => {
  state.failoverGroupId = "pg1";
  state.failoverRun = null;
  state.failoverPlan = plan({
    groupName: "Core banking<b>",
    declaration: declaration({ drill: true, drillWords: "DRILL", status: "declared" }),
  });
  try {
    const html = failoverPlanPage();
    assert.match(html, /DRILL/);
    assert.doesNotMatch(html, /\bREAL\b/);
    assert.ok(html.includes("Core banking&lt;b&gt;"), "the group's name is not escaped");
    assert.doesNotMatch(html, /<b>/);
    assert.equal(html.split("dr-next-step").length - 1, 1);
    assert.ok(
      html.indexOf("dr-no-undo-warning") < html.indexOf("postgres.promote"),
      "the no-undo warning is drawn after the promote",
    );
    // The paper copy is offered, because KloudView may be on the site that was
    // lost, and withdrawing is offered because the server said it may be.
    assert.match(html, /data-action="export-failover-plan"/);
    assert.match(html, /data-action="withdraw-declaration"/);
  } finally {
    state.failoverGroupId = null;
    state.failoverPlan = null;
  }
});

// A group with no plan reaches the same page, and gets the reason instead.
test("the plan page of an unfenceable group offers no procedure", () => {
  state.failoverGroupId = "pg1";
  state.failoverRun = null;
  state.failoverPlan = plan({
    fenceable: false,
    notFenceable: "nothing here can stop r1n10 writing",
    runnable: false,
    procedure: [],
    states: [],
    gaps: [gap({ code: "cannot-fence" })],
  });
  try {
    const html = failoverPlanPage();
    assert.match(html, /There is no plan for this group/);
    assert.match(html, /nothing here can stop r1n10 writing/);
    assert.doesNotMatch(html, /dr-procedure/);
    assert.doesNotMatch(html, /data-action="start-failover"/);
  } finally {
    state.failoverGroupId = null;
    state.failoverPlan = null;
  }
});

// ---- who may start it ----

// The start needs more grants than any one of them: runbook-runs:create on the
// group and on every node, plus the grant for every server step the procedure
// carries, the power fence included. No reader can work that out from outside,
// so the server answers it on the plan and the console gates on that answer.
// A button that looks available and is refused is the opposite of one clear
// next step, on the page where that matters most.
test("the start is gated on the plan's own answer, not on one grant", () => {
  const allowed = plan({ mayStart: true, startRefusal: "", declaration: declaration({ status: "approved" }) });
  assert.equal(nextStep(allowed).code, "start");
  assert.match(failoverStepButton(allowed), /data-action="start-failover"/);
  // Holding runbook-runs:create and not the fence grant is exactly the case
  // the console used to get wrong: the old gate would have offered the button.
  const refused = plan({
    mayStart: false,
    startRefusal:
      "starting this failover needs the power-fencing:fence grant on r1n10, which step 2 of this procedure asks for",
    declaration: declaration({ status: "approved" }),
  });
  assert.equal(nextStep(refused).code, "cannot-start");
  assert.equal(failoverStepButton(refused), "", "a reader who cannot start it is still offered the button");
});

// And they are told why, in the server's words, where the button would have
// been. A reader who cannot start it needs to know who to go and find.
test("a reader who cannot start it is given the server's reason, not an absent button", () => {
  const refusals = [
    "starting this failover needs the power-fencing:fence grant on r1n10, which step 2 of this procedure asks for",
    "this declaration was approved at 05:00 and ran out at 05:15 before anybody started it",
    "this declaration already started run-7. One declaration authorises one run",
    "the declaration is for site-lost, which this product carries out as a failover, and this is the failback plan",
  ];
  for (const startRefusal of refusals) {
    const body = plan({ mayStart: false, startRefusal, declaration: declaration({ status: "approved" }) });
    const html = failoverPlanView(body, [], failoverStepButton(body));
    // The sentence is on the page, and it is the server's own, so it is marked
    // as text rather than translated or rewritten here.
    assert.ok(html.includes(startRefusal), `the page does not say why: ${startRefusal}`);
    assert.match(html, /dr-next-detail wrap-any mono" data-i18n-skip/);
    assert.doesNotMatch(html, /data-action="start-failover"/);
    // Still exactly one instruction, and it is this one.
    assert.equal(html.split("dr-next-step").length - 1, 1);
  }
});

// The page can go stale between the read and the press, so the server-side
// refusal still has to work. mayStart is what stops a button being offered; it
// is not a substitute for the 409 the start itself may answer with.
test("the plan's answer does not replace the refusal the start itself may give", async () => {
  const body = plan({ mayStart: true, startRefusal: "", declaration: declaration({ status: "approved" }) });
  const sent = server([
    409,
    { error: { code: "cannot_start", message: "this declaration already started run-7" } },
  ]);
  await assert.rejects(
    () => stepFailoverStart(body, declaration({ status: "approved" })),
    (error) => error.code === "cannot_start",
  );
  assert.equal(sent.length, 1);
});

// ---- starting against the plan that was read ----

// The fingerprint is the server's answer to "is the procedure I am about to run
// the procedure you read", and it only works if the console sends back what the
// plan route gave it. A console that sent nothing would turn the start's
// strongest check into a check that is skipped.
test("the start sends back the fingerprint the plan route gave it", async () => {
  const body = plan({ planFingerprint: "a1b2c3d4e5f60718" });
  const sent = server([201, { id: "run1", status: "running" }]);
  const run = await stepFailoverStart(body, declaration({ status: "approved", mayStart: true }));
  assert.equal(run.id, "run1");
  assert.equal(sent[0].path, "/api/v1/protection-groups/pg1/failover");
  assert.deepEqual(JSON.parse(sent[0].body), {
    declarationId: "dec1",
    kind: "failover",
    planFingerprint: "a1b2c3d4e5f60718",
  });
});

// A plan that has moved since it was read is the one case this route exists to
// refuse. The refusal reaches the person: the plan is read again first, so that
// what is on screen is what a second press would run, and then the error is
// rethrown rather than swallowed. A dialog that closed quietly here would be the
// console deciding on its own that the change did not matter.
test("a start refused for a stale plan is shown to the person, not swallowed", async () => {
  state.failoverGroupId = "pg1";
  state.failoverKind = "failover";
  const moved = plan({ planFingerprint: "99887766aabbccdd" });
  const sent = server(
    [409, { error: { code: "plan_changed", message: "the plan has changed since it was shown to you. Read it again" } }],
    [200, moved],
  );
  try {
    await assert.rejects(
      () => stepFailoverStart(plan(), declaration({ status: "approved", mayStart: true })),
      (error) => {
        assert.equal(error.code, "plan_changed");
        assert.match(error.message, /changed since it was shown to you/);
        return true;
      },
    );
    // It read the plan again before it gave up, so the screen behind the
    // refusal is the procedure as it now stands.
    assert.deepEqual(
      sent.map((request) => request.path),
      ["/api/v1/protection-groups/pg1/failover", "/api/v1/protection-groups/pg1/failover-plan?kind=failover"],
    );
    assert.equal(state.failoverPlan.planFingerprint, "99887766aabbccdd");
  } finally {
    state.failoverGroupId = null;
    state.failoverPlan = null;
    state.failoverRun = null;
  }
});

// Any other refusal is surfaced untouched and reads nothing into it. A start
// refused because the declaration ran out is not a stale plan, and the console
// does not reread anything or dress it up as one.
test("a start refused for any other reason is surfaced as the server gave it", async () => {
  const sent = server([
    409,
    { error: { code: "cannot_start", message: "this declaration was approved at 05:00 and ran out at 05:15" } },
  ]);
  await assert.rejects(
    () => stepFailoverStart(plan(), declaration({ status: "approved" })),
    (error) => {
      assert.equal(error.code, "cannot_start");
      assert.match(error.message, /ran out/);
      return true;
    },
  );
  assert.equal(sent.length, 1, "a refusal that is not a stale plan reread the plan anyway");
});

// DRILL and REAL are the server's words and are the same word in both
// languages, so the one word a reader checks does not change under them.
test("the drill word itself is never translated", () => {
  for (const word of ["DRILL", "REAL"]) {
    assert.equal(ko[word], undefined, `${word} is in the dictionary and would be rewritten`);
    const html = drillMark(declaration({ drillWords: word }));
    assert.match(html, new RegExp(`data-i18n-skip>${word}</b>`));
  }
});

// ---- the loss sentence is the one a Korean reader must get in Korean ----

// The server builds this sentence twice because a figure cannot go through a
// dictionary. This console rendered the English one whatever the language was,
// on both the card and the screen somebody approves a failover from.
const koreanLoss = {
  summary:
    "the recovery side has replayed everything its primary sent it, so nothing that was committed and sent is missing there",
  summaryKorean:
    "복구 쪽은 주 서버가 보낸 것을 모두 재생했으므로, 커밋되어 전송된 것 가운데 그쪽에 없는 것은 없습니다",
};

test("the loss sentence is read in the reader's own language", () => {
  assert.equal(lossWords(koreanLoss), koreanLoss.summary);
  assert.equal(
    inKo(() => lossWords(koreanLoss)),
    koreanLoss.summaryKorean,
  );
});

test("a server too old to send a Korean loss sentence still shows the English one", () => {
  assert.equal(
    inKo(() => lossWords({ summary: koreanLoss.summary })),
    koreanLoss.summary,
  );
  assert.equal(
    inKo(() => lossWords({})),
    "",
  );
});

test("the loss card carries the Korean sentence and not the English one", () => {
  const html = inKo(() => lossCard(koreanLoss));
  assert.ok(html.includes(koreanLoss.summaryKorean), "the card does not carry the Korean sentence");
  assert.ok(!html.includes("the recovery side has replayed"), "the card still carries the English sentence");
});

test("the approval screen carries the Korean sentence and not the English one", () => {
  const html = inKo(() => approvalFields({ mayApprove: true, loss: koreanLoss }));
  assert.ok(html.includes(koreanLoss.summaryKorean), "the approval screen does not carry the Korean sentence");
  assert.ok(!html.includes("the recovery side has replayed"), "the approval screen still carries the English sentence");
});
