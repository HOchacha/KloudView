import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { actionPermissions } from "../src/policy.js";
import { nav } from "../src/navigation.js";
import { loadApp } from "./app-harness.js";
import {
  ATTESTED_NOT_PROVEN_TEXT,
  ATTEST_METHOD_TEXT,
  ATTEST_STATE_TEXT,
  CONTROLLER_KIND_NOTE,
  CONTROLLER_KIND_TEXT,
  CREDENTIAL_RULE_TEXT,
  CREDENTIAL_TEXT,
  DECLARER_STANDING_TEXT,
  FENCE_OUTCOME_MARKS,
  FENCE_OUTCOME_MEANING,
  FENCE_OUTCOME_SHAPES,
  FENCE_OUTCOME_TEXT,
  FENCE_OUTCOME_TONES,
  NO_SELF_ADDITION_TEXT,
  POWER_ACTION_TEXT,
  PRINCIPAL_KIND_TEXT,
  VERIFY_HINT,
  VERIFY_RULE_TEXT,
  VERIFY_TEXT,
  attestFields,
  controllerFields,
  declarersView,
  deleteControllerConfirm,
  fenceAttemptView,
  fenceAttemptsView,
  fenceAttestationCard,
  fenceAttestationCards,
  fenceLegendCard,
  fenceOutcomeMark,
  fencePowerConfirm,
  powerFencingPage,
  powerOnConfirm,
  powerReadView,
} from "../src/power-fencing.js";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
const styles = readFileSync(new URL("../styles.css", import.meta.url), "utf8");

// A controller as the server answers one. Everything on it was typed by an
// operator or read from the controller, so every field can carry markup.
const controllerOf = (over = {}) => ({
  nodeId: "node-01",
  nodeName: "r1n10",
  kind: "redfish",
  address: "10.0.0.41",
  systemId: "",
  verify: "ca",
  caRef: "dc1-controller-ca",
  pin: "",
  serverName: "",
  credentialRef: "r1n10-bmc",
  note: "Rack 1, outlet 4",
  updatedBy: "alice",
  updatedAt: "2026-12-29T05:00:00Z",
  cutsPower: true,
  whyNoPower: "",
  credential: { ref: "r1n10-bmc", resolves: true },
  authority: { ref: "dc1-controller-ca", resolves: true },
  ...over,
});

// One attempt as the server records one.
const attemptOf = (over = {}) => ({
  id: "fence-1",
  nodeId: "node-01",
  runId: "",
  action: "power.off",
  outcome: "fenced",
  identity: {
    proven: true,
    matched: "001b2199e5f1",
    evidence: "the controller reports 00:1b:21:99:e5:f1, which r1n10 has also reported",
  },
  reads: [
    { at: "2026-12-29T05:00:01Z", state: "Off", error: "" },
    { at: "2026-12-29T05:00:11Z", state: "Off", error: "" },
  ],
  proven: [
    "the controller belongs to this server: the controller reports 00:1b:21:99:e5:f1, which r1n10 has also reported",
    "the controller reported the power off twice, the last of them 10s after the request",
  ],
  unproven: [],
  requestedBy: "alice",
  reason: "Primary is down and payments have to move",
  startedAt: "2026-12-29T05:00:00Z",
  finishedAt: "2026-12-29T05:00:12Z",
  ...over,
});

// Where one server stands on people's word, as the API answers it.
const wordsOf = (over = {}) => ({
  runId: "run-1",
  nodeId: "node-01",
  nodeName: "r1n10",
  attested: true,
  proven: false,
  words:
    "attested by 2 people, which is not proven: alice says it is off, checked at-the-rack (PDU 3 outlet 4 dark)",
  by: ["alice", "bob"],
  expired: [],
  expiresAt: "2026-12-29T05:30:00Z",
  attestations: [
    {
      id: "attest-1",
      runId: "run-1",
      nodeId: "node-01",
      state: "off",
      method: "at-the-rack",
      checked: "PDU 3 outlet 4 dark",
      by: "alice",
      at: "2026-12-29T05:00:00Z",
      expiresAt: "2026-12-29T05:30:00Z",
    },
  ],
  validitySeconds: 1800,
  wanted: 2,
  ...over,
});

// ---- the four answers, told apart without colour ----

// The one thing this whole screen exists for. A reader who sees no colour, a
// printed page and a bad projector all have to tell a proven fence from an
// attested one, so each answer carries a word, a bracket shape and a glyph of
// its own, and the colour is the last of the four signals.
test("proven, attested, not known and refused read differently without colour", () => {
  const marks = ["fenced", "attested", "unknown", "refused"].map(fenceOutcomeMark);
  // Each carries its own word.
  const words = ["Reported off by its controller", "Attested by people", "Not known", "Refused"];
  words.forEach((word, at) => assert.match(marks[at], new RegExp(`<span>${word}</span>`)));
  assert.equal(new Set(words).size, 4);
  // Each carries its own text marker, in its own brackets, so the difference
  // survives a black-and-white printout and can be read aloud.
  const written = ["[CONTROLLER SAYS OFF]", "(ATTESTED, NOT PROVEN)", "<NOT KNOWN>", "{REFUSED}"];
  assert.deepEqual(
    marks.map((mark) => /<b class="fence-mark [a-z-]+">([^<]+)<\/b>/.exec(mark)[1]),
    written.map((text) => text.replaceAll("<", "&lt;").replaceAll(">", "&gt;")),
  );
  assert.equal(new Set(written.map((text) => text[0])).size, 4, "each marker opens differently");
  // Each carries its own shape class, which styles.css gives its own border to.
  assert.deepEqual(
    marks.map((mark) => /class="fence-mark ([a-z-]+)"/.exec(mark)[1]),
    ["proven", "attested", "not-known", "refused"],
  );
  // And each carries a tone whose dot is a different glyph: ✓ ! ? ✕.
  assert.deepEqual(
    marks.map((mark) => /class="fence-outcome ([a-z]+)"/.exec(mark)[1]),
    ["ok", "warn", "unknown", "critical"],
  );
  for (const mark of marks) assert.match(mark, /<i class="dot"><\/i>/);
});

test("each answer's marker has a border shape of its own in the stylesheet", () => {
  // The glyph and the word already differ; the marker's own outline is the
  // third signal, and a class with no rule behind it is a signal that is not
  // there. Each shape is also a different border-style, not only a colour.
  const shapes = Object.values(FENCE_OUTCOME_SHAPES);
  const declared = shapes.map((shape) => {
    const rule = new RegExp(`\\.fence-mark\\.${shape}\\s*\\{([^}]*)\\}`).exec(styles);
    assert.ok(rule, `styles.css gives .fence-mark.${shape} no rule`);
    return /border-style:\s*([a-z]+)/.exec(rule[1])?.[1];
  });
  for (const [at, style] of declared.entries())
    assert.ok(style, `.fence-mark.${shapes[at]} sets no border-style`);
  assert.equal(new Set(declared).size, declared.length, "two answers share a border shape");
});

test("an outcome this console has no word for is shown as the server sent it", () => {
  const mark = fenceOutcomeMark("half-fenced<b>");
  assert.match(mark, /half-fenced&lt;b&gt;/);
  assert.match(mark, /&lt;NOT KNOWN&gt;/);
  assert.doesNotMatch(mark, /<b>/);
  // And an answer with no word at all is read as the one nobody can answer for.
  assert.match(fenceOutcomeMark(""), /<span>Not known<\/span>/);
});

test("the legend says what each answer means for the decision in front of you", () => {
  const html = fenceLegendCard();
  for (const outcome of Object.keys(FENCE_OUTCOME_TEXT)) {
    assert.ok(html.includes(FENCE_OUTCOME_MEANING[outcome]), outcome);
    assert.ok(html.includes(FENCE_OUTCOME_MARKS[outcome].replaceAll("<", "&lt;").replaceAll(">", "&gt;")), outcome);
  }
  assert.match(html, /Only this answer a replacement may start on|only answer a replacement may start on/);
});

// ---- the controller record ----

test("a controller's record is shown with every value escaped", () => {
  const html = powerFencingPage(
    [
      controllerOf({
        nodeName: "r1n10<b>",
        address: "10.0.0.41<img src=x>",
        note: "Rack 1 <script>",
        caRef: "dc1<b>",
        credentialRef: "r1n10<b>",
        credential: { ref: "r1n10<b>", resolves: false, problem: "credential r1n10<b> is not in /etc/kv" },
        authority: { ref: "dc1<b>", resolves: true },
        updatedBy: "alice<b>",
      }),
    ],
    [],
  );
  assert.match(html, /r1n10&lt;b&gt;/);
  assert.match(html, /10\.0\.0\.41&lt;img src=x&gt;/);
  assert.match(html, /Rack 1 &lt;script&gt;/);
  assert.match(html, /credential r1n10&lt;b&gt; is not in \/etc\/kv/);
  assert.doesNotMatch(html, /<img|<b>|<script>/);
  assert.doesNotMatch(html, /undefined/);
  // The file names are shown with whether this server can read them, because
  // the day a record is written is the cheap day to find a typo in it.
  assert.match(html, /<span>Credential file<\/span>/);
  assert.match(html, /<span>Authority file<\/span>/);
  assert.match(html, /<span>This server cannot read this file<\/span>/);
  assert.match(html, /<span>This server can read this file<\/span>/);
});

test("an IPMI controller is recorded, is never acted on, and the page says so", () => {
  const html = powerFencingPage(
    [
      controllerOf({
        nodeId: "node-02",
        nodeName: "r1n11",
        kind: "ipmi",
        cutsPower: false,
        whyNoPower: "this server does not cut power over IPMI. Reaching an IPMI controller means running ipmitool",
      }),
    ],
    [],
  );
  assert.match(html, /<span>IPMI, recorded and never acted on<\/span>/);
  assert.ok(html.includes(CONTROLLER_KIND_NOTE.ipmi));
  // The server's own reason, in its words.
  assert.match(html, /this server does not cut power over IPMI/);
  // None of the three power buttons is offered for it: a disabled button with
  // no reason beside it reads as a console that is broken.
  for (const action of ["check-power-state", "fence-power", "power-on-node"])
    assert.doesNotMatch(html, new RegExp(`data-action="${action}"`));
  // What is recorded about it can still be read, corrected and removed.
  assert.match(html, /data-action="power-fence-attempts" data-node-id="node-02"/);
  assert.match(html, /data-action="edit-power-controller" data-node-id="node-02"/);
  assert.match(html, /data-action="delete-power-controller" data-node-id="node-02"/);
});

test("a Redfish controller offers each power action as its own button", () => {
  const html = powerFencingPage([controllerOf()], []);
  assert.match(html, /data-action="check-power-state" data-node-id="node-01"/);
  assert.match(html, /data-action="fence-power" data-node-id="node-01"/);
  assert.match(html, /data-action="power-on-node" data-node-id="node-01"/);
});

test("the page says which servers have no controller recorded at all", async () => {
  const { controllerlessNodes, state } = await loadApp(["controllerlessNodes", "state"]);
  state.liveResources = [
    { id: "node-01", name: "r1n10", type: "node" },
    { id: "node-02", name: "r1n11<b>", type: "hypervisor" },
    // A guest is wherever its host is, so it has no controller of its own.
    { id: "vm-1", name: "web-01", type: "vm" },
  ];
  state.livePowerControllers = [controllerOf()];
  try {
    const bare = controllerlessNodes();
    assert.deepEqual(
      bare.map((node) => node.id),
      ["node-02"],
    );
    const html = powerFencingPage(state.livePowerControllers, bare);
    assert.match(html, /r1n11&lt;b&gt;/);
    assert.match(html, /data-action="create-power-controller" data-node-id="node-02"/);
    assert.doesNotMatch(html, /web-01/);
    // With every server recorded the card says so rather than reading as a
    // list nobody has filled in.
    assert.match(
      powerFencingPage(state.livePowerControllers, []),
      /<div class="empty">Every server this console can see has one recorded<\/div>/,
    );
  } finally {
    state.liveResources = [];
    state.livePowerControllers = [];
  }
});

test("a console with no controller recorded says so rather than drawing an empty table", () => {
  const html = powerFencingPage([], []);
  assert.match(html, /<div class="empty">No management controller is recorded<\/div>/);
  assert.match(html, /data-action="create-power-controller"/);
});

// ---- nothing on these screens can carry a secret ----

// A controller's login lives in a file on the server's own host and is named by
// reference. A field that could carry one would be a field that puts a password
// that cuts a bank's power into a browser, a request body and an audit record.
test("no fencing screen offers a field that could carry a secret", () => {
  const screens = [
    controllerFields(),
    controllerFields(controllerOf(), []),
    attestFields("r1n10"),
    fencePowerConfirm(controllerOf()),
    powerOnConfirm(controllerOf()),
    deleteControllerConfirm(controllerOf()),
    powerFencingPage([controllerOf()], [{ id: "node-02", name: "r1n11" }]),
  ].join("\n");
  assert.doesNotMatch(screens, /type="password"/i);
  assert.doesNotMatch(screens, /id="[^"]*(password|passwd|secret|token|login)[^"]*"/i);
  assert.doesNotMatch(screens, /autocomplete="(current|new)-password"/i);
  // And the form says where the login actually lives, so nobody looks for a
  // field to type it into.
  assert.ok(controllerFields().includes(CREDENTIAL_RULE_TEXT));
});

test("the form offers the two ways a certificate is checked and implies no third", () => {
  const html = controllerFields(controllerOf({ verify: "pin", pin: "sha256:1f" }), []);
  const ways = /<select id="controller-verify">(.*?)<\/select>/s.exec(html)[1];
  assert.deepEqual(
    [...ways.matchAll(/value="([a-z]+)"/g)].map((m) => m[1]),
    ["ca", "pin"],
  );
  assert.match(ways, /value="pin" selected>One pinned certificate and no other</);
  // There is no way to record a controller whose certificate is not checked,
  // and the screen must not read as though there were. (The i18n marker is the
  // console's own attribute, not a word on the screen.)
  const words = html.replaceAll("data-i18n-skip", "");
  assert.doesNotMatch(words, /skip|insecure|no verification|do not verify|unverified/i);
  assert.ok(html.includes(VERIFY_RULE_TEXT));
});

test("the form offers only the kinds the server stores, and says what each means", () => {
  const kinds = /<select id="controller-kind">(.*?)<\/select>/s.exec(controllerFields())[1];
  assert.deepEqual(
    [...kinds.matchAll(/value="([a-z]+)"/g)].map((m) => m[1]),
    ["redfish", "ipmi"],
  );
  const html = controllerFields();
  assert.ok(html.includes(CONTROLLER_KIND_NOTE.redfish));
  assert.ok(html.includes(CONTROLLER_KIND_NOTE.ipmi));
});

test("editing a controller keeps the server it is recorded against", () => {
  const html = controllerFields(controllerOf(), [{ id: "node-09", name: "r9n99" }]);
  assert.match(html, /<input id="controller-node" type="hidden" value="node-01">/);
  // The server it sits beside is not a thing an edit re-chooses.
  assert.doesNotMatch(html, /<select id="controller-node">/);
  assert.match(html, /value="10\.0\.0\.41"/);
  assert.match(html, /value="dc1-controller-ca"/);
  assert.match(html, /value="r1n10-bmc"/);
});

// ---- each action carries its own grant ----

test("reading, fencing, switching on and recording each carry their own grant", () => {
  assert.deepEqual(actionPermissions["check-power-state"], ["power-fencing", "read"]);
  assert.deepEqual(actionPermissions["power-fence-attempts"], ["power-fencing", "read"]);
  assert.deepEqual(actionPermissions["fence-power"], ["power-fencing", "fence"]);
  assert.deepEqual(actionPermissions["power-on-node"], ["power-fencing", "power-on"]);
  assert.deepEqual(actionPermissions["attest-fence"], ["power-fencing", "attest"]);
  // Changing what a controller is needs the grant that guards who may declare a
  // disaster, because somebody who can repoint a controller can decide which
  // server gets switched off.
  for (const action of [
    "create-power-controller",
    "edit-power-controller",
    "delete-power-controller",
  ])
    assert.deepEqual(actionPermissions[action], ["protection-groups", "declare-authority"]);
  assert.deepEqual(actionPermissions["group-declarers"], ["protection-groups", "read"]);
  // Four different trusts, so four different keys.
  assert.equal(
    new Set(
      ["check-power-state", "fence-power", "power-on-node", "attest-fence"].map((action) =>
        actionPermissions[action].join(":"),
      ),
    ).size,
    4,
  );
});

// A fence is not something anybody does by accident, and the reason is the
// record of why a server was switched off.
test("cutting the power asks why, and sends nothing without it", () => {
  const html = fencePowerConfirm(controllerOf());
  assert.match(html, /<textarea id="fence-reason" maxlength="500"/);
  assert.match(html, /WHY THIS SERVER'S POWER IS BEING CUT/);
  assert.match(html, /r1n10/);
  const branch = source.slice(source.indexOf('a === "fence-power"'), source.indexOf('a === "power-on-node"'));
  assert.match(branch, /field: "#fence-reason"/);
  const guard = source.slice(source.indexOf("async function powerChange"));
  assert.match(guard, /if \(!reason\) \{\s*toast\(opts\.missing\[0\], opts\.missing\[1\]\);\s*return true;/);
});

test("switching a server back on is its own decision and asks its own question", () => {
  const html = powerOnConfirm(controllerOf());
  assert.match(html, /<textarea id="power-on-reason"/);
  assert.match(html, /never part of a fence/);
});

// ---- what an attempt proved ----

test("an attempt shows what was proven and what was not, in the server's words", () => {
  const html = fenceAttemptView(attemptOf());
  assert.match(html, /<span>What this proved<\/span>/);
  assert.match(html, /<span>What this did not prove<\/span>/);
  // The sentences are the server's own, with its own figures in them, so they
  // are shown as sent and never paraphrased or translated in the browser.
  for (const sentence of attemptOf().proven)
    assert.ok(
      html.includes(`<li class="mono wrap-any" data-i18n-skip>${sentence}</li>`),
      sentence,
    );
  assert.match(html, /<div class="empty">Nothing was left unproven<\/div>/);
  // Every reading, in the order they were taken.
  assert.match(html, /<th>Which reading<\/th>/);
  assert.equal(html.match(/<span>The power is off<\/span>/g).length, 2);
  assert.match(html, /\[CONTROLLER SAYS OFF\]/);
  assert.match(html, /<span>Cut the power<\/span>/);
  assert.match(html, /Primary is down and payments have to move/);
});

test("a refused fence shows what it refused on and never reads as proven", () => {
  const html = fenceAttemptView(
    attemptOf({
      outcome: "refused",
      identity: {
        proven: false,
        evidence: "the controller reports 00:11:22:33:44:55<b>, and r1n10 has reported none of them",
      },
      reads: [],
      proven: [],
      unproven: [
        "the controller was not proven to belong to this server, so nothing was sent to it",
      ],
    }),
  );
  assert.match(html, /\{REFUSED\}/);
  assert.doesNotMatch(html, /\[CONTROLLER SAYS OFF\]/);
  assert.match(html, /<span>Not proven to be this server's<\/span>/);
  assert.match(html, /00:11:22:33:44:55&lt;b&gt;/);
  assert.doesNotMatch(html, /<b>/);
  assert.match(html, /<div class="empty">Nothing was proved<\/div>/);
  assert.match(html, /<div class="empty">The power state was never read<\/div>/);
});

test("a reading the controller never answered says so rather than reading as off", () => {
  const html = fenceAttemptView(
    attemptOf({
      outcome: "unknown",
      reads: [
        { at: "2026-12-29T05:00:01Z", state: "Off", error: "" },
        { at: "2026-12-29T05:00:11Z", state: "", error: "dial tcp 10.0.0.41:443: i/o timeout" },
      ],
      proven: ["the controller took the request to switch the server off hard"],
      unproven: ["reading 2: the controller stopped answering (dial tcp 10.0.0.41:443: i/o timeout)"],
    }),
  );
  assert.match(html, /<span>The controller did not answer<\/span>/);
  assert.match(html, /dial tcp 10\.0\.0\.41:443: i\/o timeout/);
  assert.match(html, /&lt;NOT KNOWN&gt;/);
});

test("a check says in words that one reading is not a fence", () => {
  const html = powerReadView(attemptOf({ action: "power.read", outcome: "powered_on", reads: [{ at: "2026-12-29T05:00:01Z", state: "On", error: "" }] }));
  assert.match(html, /One reading is never a fence/);
  assert.match(html, /\/POWERED ON\//);
  assert.match(html, /<span>Read the power state<\/span>/);
});

test("the history of a node's attempts reads newest first", () => {
  const html = fenceAttemptsView(
    [
      attemptOf({ id: "fence-1", startedAt: "2026-12-28T05:00:00Z", reason: "the older one" }),
      attemptOf({ id: "fence-2", startedAt: "2026-12-29T05:00:00Z", reason: "the newer one" }),
    ],
    "r1n10<b>",
  );
  assert.ok(html.indexOf("the newer one") < html.indexOf("the older one"));
  assert.match(html, /r1n10&lt;b&gt;/);
  assert.match(
    fenceAttemptsView([], "r1n10"),
    /<div class="empty">Nothing has been asked of this controller<\/div>/,
  );
});

// ---- two people's word ----

// The rule the whole attestation feature rests on: a server two people say is
// off is attested, and attested is a different word from proven on every screen
// that carries it.
test("two people's word is never shown as a proven fence", () => {
  const attested = fenceAttestationCard(wordsOf(), "r1n10");
  assert.doesNotMatch(attested, /\[CONTROLLER SAYS OFF\]/);
  assert.match(attested, /\(ATTESTED, NOT PROVEN\)/);
  assert.match(attested, /<span>No, and it never becomes proven<\/span>/);
  assert.ok(attested.includes(ATTESTED_NOT_PROVEN_TEXT));
  // The server's own sentence, as sent.
  assert.ok(attested.includes(wordsOf().words.replaceAll("<", "&lt;")));
});

test("the attestation card says who has given their word, whose has run out, and when the pair expires", () => {
  const html = fenceAttestationCard(
    wordsOf({
      by: ["alice", "bob"],
      expired: ["carol looked at 2026-12-29T04:00:00Z and that word ran out at 2026-12-29T04:30:00Z"],
    }),
    "r1n10",
  );
  assert.match(html, /<span>Who has given their word<\/span>/);
  assert.match(html, /alice, bob/);
  assert.match(html, /<span>Whose word has run out<\/span>/);
  assert.match(html, /carol looked at 2026-12-29T04:00:00Z/);
  assert.match(html, /<label>This pair runs out at<\/label>/);
  assert.match(html, /<label>People it takes<\/label>/);
  assert.match(html, /<label>One person's word counts for<\/label>/);
  // What each person checked, which is the part an examiner reads.
  assert.match(html, /<th>What they checked<\/th>/);
  assert.match(html, /<th>Who said it<\/th>/);
  assert.match(html, /PDU 3 outlet 4 dark/);
  assert.match(html, /<span>Its power is off<\/span>/);
  assert.match(html, /<span>At the rack, by looking at the server<\/span>/);
  assert.match(html, /data-action="attest-fence" data-node-id="node-01" data-run-id="run-1"/);
});

test("a server nobody has looked at says so, and carries no expiry", () => {
  const html = fenceAttestationCard(
    wordsOf({
      attested: false,
      by: [],
      attestations: [],
      expiresAt: "0001-01-01T00:00:00Z",
      words: "nobody has looked at this server and said what they found; 2 different people have to",
    }),
    "r1n10",
  );
  assert.match(html, /<span>Not attested yet<\/span>/);
  assert.match(html, /<span>Nobody yet<\/span>/);
  assert.doesNotMatch(html, /This pair runs out at/);
  assert.match(
    html,
    /<div class="empty">Nobody has looked at this server and said what they found<\/div>/,
  );
});

test("a word is about one server, and every value on the card is escaped", () => {
  const html = fenceAttestationCards(
    [
      wordsOf({ runId: "run-1", nodeId: "node-01", nodeName: "r1n10<b>" }),
      wordsOf({ runId: "run-2", nodeId: "node-02", nodeName: "r1n11" }),
    ],
    "run-1",
  );
  assert.match(html, /r1n10&lt;b&gt;/);
  assert.doesNotMatch(html, /r1n11/);
  assert.doesNotMatch(html, /<b>/);
  const typed = fenceAttestationCard(
    wordsOf({
      attestations: [
        { ...wordsOf().attestations[0], by: "mallory<b>", checked: "outlet <img src=x>" },
      ],
    }),
    "r1n10",
  );
  assert.match(typed, /mallory&lt;b&gt;/);
  assert.match(typed, /outlet &lt;img src=x&gt;/);
  assert.doesNotMatch(typed, /<img|<b>/);
});

test("the attest form offers exactly the states and methods the server accepts", () => {
  const html = attestFields("r1n10");
  assert.deepEqual(
    [...(/<select id="attest-state">(.*?)<\/select>/s.exec(html)[1].matchAll(/value="([a-z-]+)"/g))].map((m) => m[1]),
    ["off", "isolated"],
  );
  assert.deepEqual(
    [...(/<select id="attest-method">(.*?)<\/select>/s.exec(html)[1].matchAll(/value="([a-z-]+)"/g))].map((m) => m[1]),
    ["at-the-rack", "pdu", "switch-port", "storage-fabric", "controller-console"],
  );
  // What was checked is required, and the form says why.
  assert.match(html, /<textarea id="attest-checked" maxlength="500"/);
  assert.ok(html.includes(ATTESTED_NOT_PROVEN_TEXT));
  const branch = source.slice(source.indexOf('a === "attest-fence"'));
  assert.match(branch, /if \(!checked\) \{/);
});

// ---- who may declare ----

test("who may declare is listed with each person's standing now", () => {
  const html = declarersView({
    groupId: "pg-1",
    groupName: "Payments<b>",
    authority: "declare-authority",
    nobody: false,
    declarers: [
      { kind: "user", id: "alice", name: "Alice", mayDeclare: true },
      {
        kind: "user",
        id: "bob",
        name: "Bob<b>",
        mayDeclare: false,
        reason: "this account is disabled, so Bob<b> cannot declare until it is enabled again",
      },
      { kind: "team", id: "team-1", name: "Duty", mayDeclare: true, members: ["carol"] },
    ],
  });
  assert.match(html, /Payments&lt;b&gt;/);
  assert.match(html, /Bob&lt;b&gt;/);
  assert.match(html, /this account is disabled, so Bob&lt;b&gt; cannot declare/);
  assert.doesNotMatch(html, /<b>/);
  assert.equal(html.match(/<span>Could declare now<\/span>/g).length, 2);
  assert.match(html, /<span>Could not declare now<\/span>/);
  assert.match(html, /<span>Person<\/span>/);
  assert.match(html, /<span>Team<\/span>/);
  assert.match(html, /carol/);
  // The grant these changes need, and why nobody can add themselves.
  assert.match(html, /protection-groups:declare-authority/);
  assert.ok(html.includes(NO_SELF_ADDITION_TEXT));
});

test("a group nobody could declare for today says so in a box nobody can miss", () => {
  const html = declarersView({ groupId: "pg-1", groupName: "Payments", nobody: true, declarers: [] });
  assert.match(html, /<span>Nobody on this list could declare a disaster today<\/span>/);
  assert.match(
    html,
    /<div class="empty">Nobody may declare a disaster for this group<\/div>/,
  );
});

// ---- the page is reachable, and its words are in both languages ----

test("the console offers the fencing page in its navigation and routes to it", () => {
  assert.ok(
    nav.some((item) => item.page === "power-fencing"),
    "the sidebar has no power-fencing page",
  );
  assert.match(source, /state\.page === "power-fencing"\s*\?\s*powerFencingPage\(/);
});

// Every bare span, label, header, title and hint these views draw, so the list
// below is the list of words these screens can show.
const DICTIONARY_WORDS = (html) => [
  ...[...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<th[^>]*>([^<]+)<\/th>/g)].map((m) => m[1]),
  ...[...html.matchAll(/class="card-title">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="empty">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="field-hint">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="page-title">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="page-sub">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/<p>([^<]+)<\/p>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<button[^>]*>([^<]+)<\/button>/g)].map((m) => m[1]),
];

const EVERY_VIEW = () =>
  [
    powerFencingPage(
      [
        controllerOf(),
        controllerOf({ nodeId: "node-02", kind: "ipmi", cutsPower: false, whyNoPower: "no IPMI" }),
        controllerOf({
          nodeId: "node-03",
          verify: "pin",
          pin: "sha256:1f",
          caRef: "",
          authority: null,
          credential: { ref: "x", resolves: false, problem: "not there" },
        }),
      ],
      [{ id: "node-09", name: "r9n99" }],
    ),
    powerFencingPage([], []),
    fenceLegendCard(),
    controllerFields(),
    controllerFields(controllerOf(), []),
    deleteControllerConfirm(controllerOf()),
    fencePowerConfirm(controllerOf()),
    powerOnConfirm(controllerOf()),
    ...Object.keys(FENCE_OUTCOME_TEXT).map((outcome) => fenceAttemptView(attemptOf({ outcome }))),
    fenceAttemptView(attemptOf({ reads: [], proven: [], unproven: [] })),
    fenceAttemptView(
      attemptOf({ reads: [{ at: "2026-12-29T05:00:01Z", state: "", error: "timeout" }] }),
    ),
    ...Object.keys(POWER_ACTION_TEXT).map((action) => fenceAttemptView(attemptOf({ action }))),
    powerReadView(attemptOf({ action: "power.read" })),
    fenceAttemptsView([attemptOf()], "r1n10"),
    fenceAttemptsView([], "r1n10"),
    fenceAttestationCard(wordsOf({ expired: ["carol's word ran out"] }), "r1n10"),
    fenceAttestationCard(wordsOf({ attested: false, by: [], attestations: [] }), "r1n10"),
    ...Object.keys(ATTEST_STATE_TEXT).flatMap((state) =>
      Object.keys(ATTEST_METHOD_TEXT).map((method) =>
        fenceAttestationCard(
          wordsOf({ attestations: [{ ...wordsOf().attestations[0], state, method }] }),
          "r1n10",
        ),
      ),
    ),
    attestFields("r1n10"),
    declarersView({
      groupId: "pg-1",
      groupName: "Payments",
      authority: "declare-authority",
      nobody: true,
      declarers: [
        { kind: "user", id: "alice", name: "Alice", mayDeclare: true },
        { kind: "team", id: "t1", name: "Duty", mayDeclare: false, reason: "gone" },
      ],
    }),
    declarersView({ groupId: "pg-1", groupName: "Payments", declarers: [] }),
  ].join("\n");

test("every word these screens add has Korean", () => {
  const words = new Set(DICTIONARY_WORDS(EVERY_VIEW()));
  assert.ok(words.size > 40, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("every answer, kind, way, state and method this module names has Korean", () => {
  const words = [
    ...Object.values(FENCE_OUTCOME_TEXT),
    ...Object.values(FENCE_OUTCOME_MARKS),
    ...Object.values(FENCE_OUTCOME_MEANING),
    ...Object.values(POWER_ACTION_TEXT),
    ...Object.values(CONTROLLER_KIND_TEXT),
    ...Object.values(CONTROLLER_KIND_NOTE),
    ...Object.values(VERIFY_TEXT),
    ...Object.values(VERIFY_HINT),
    ...Object.values(CREDENTIAL_TEXT),
    ...Object.values(ATTEST_STATE_TEXT),
    ...Object.values(ATTEST_METHOD_TEXT),
    ...Object.values(PRINCIPAL_KIND_TEXT),
    ...Object.values(DECLARER_STANDING_TEXT),
    VERIFY_RULE_TEXT,
    CREDENTIAL_RULE_TEXT,
    ATTESTED_NOT_PROVEN_TEXT,
    NO_SELF_ADDITION_TEXT,
  ];
  for (const word of words) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

// The dialogs and toasts these actions raise are written in app.js rather than
// in the views above, so they are read straight out of the source: a title or a
// toast nobody translated is a Korean console falling back to English at the
// worst moment.
test("every dialog and toast these actions raise has Korean", () => {
  const region = source.slice(
    source.indexOf('a === "create-power-controller"'),
    source.indexOf('a === "confirm-service"'),
  );
  const sentences = [...new Set([...region.matchAll(/"([A-Z][a-z][^"]*)"/g)].map((m) => m[1]))];
  assert.ok(sentences.length > 15, `found only ${sentences.length} strings to check`);
  const missing = sentences.filter((text) => !ko[text]);
  assert.deepEqual(missing, [], "add Korean for these");
});

// The four answers have to be four different words in Korean too, and each
// keeps its own brackets, so the shape difference survives the translation.
test("the four answers read differently in Korean, brackets and all", () => {
  setLang("ko");
  try {
    const written = ["fenced", "attested", "unknown", "refused"].map((outcome) =>
      translateLive(FENCE_OUTCOME_MARKS[outcome]),
    );
    assert.equal(new Set(written).size, 4);
    for (const text of written) assert.match(text, /[가-힣]/);
    assert.deepEqual(
      written.map((text) => text[0]),
      ["[", "(", "<", "{"],
    );
    const words = ["fenced", "attested", "unknown", "refused"].map((outcome) =>
      translateLive(FENCE_OUTCOME_TEXT[outcome]),
    );
    assert.equal(new Set(words).size, 4);
    // "Attested" never reads as proof, in either language.
    assert.notEqual(words[1], words[0]);
  } finally {
    setLang("en");
  }
});

// A cut this server sent and never heard the end of, which is what a restart in
// the middle of one leaves behind. It has no finish time, and a blank or a dash
// there would read as a detail nobody filled in.
test("a cut with no recorded outcome says so, in both languages", () => {
  const view = fenceAttemptView(attemptOf({ outcome: "unknown", finishedAt: undefined, proven: [] }));
  assert.match(view, /No outcome is recorded/);
  assert.doesNotMatch(fenceAttemptView(attemptOf()), /No outcome is recorded/);
  assert.ok(ko["No outcome is recorded"]);
});
