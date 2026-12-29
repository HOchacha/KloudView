import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { actionPermissions } from "../src/policy.js";
import {
  DO_NOT_SEND_AGAIN_TEXT,
  ACCEPTED_NOT_A_SWITCH_TEXT,
  NEVER_SENT_TWICE_TEXT,
  OLD_TTL_RULE_TEXT,
  TRAFFIC_CREDENTIAL_RULE_TEXT,
  TRAFFIC_METHOD_TEXT,
  TRAFFIC_OUTCOME_MARKS,
  TRAFFIC_OUTCOME_MEANING,
  TRAFFIC_OUTCOME_SHAPES,
  TRAFFIC_OUTCOME_TEXT,
  TRAFFIC_OUTCOME_TONES,
  TRAFFIC_RECORD_TYPE_TEXT,
  TRAFFIC_TRUST_RULE_TEXT,
  TRAFFIC_TRUST_TEXT,
  deleteTrafficSwitchConfirm,
  switchTrafficConfirm,
  trafficAttemptView,
  trafficInFlightView,
  trafficLegendCard,
  trafficOutcomeMark,
  trafficSwitchFields,
  trafficSwitchView,
} from "../src/traffic-switch.js";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
const styles = readFileSync(new URL("../styles.css", import.meta.url), "utf8");

// A switch as the server answers one. Everything on it was typed by an operator
// or read back from a resolver, so every field can carry markup.
const switchOf = (over = {}) => ({
  groupId: "pg-1",
  note: "the payments name; the replacement is in dc2",
  updated: { at: "2026-12-29T05:00:00Z", by: "alice" },
  webhook: {
    method: "POST",
    url: "https://lb.example.net/api/failover",
    trustMode: "ca",
    caRef: "lb-ca",
    pin: "",
    serverName: "",
    headers: [{ name: "Authorization", credentialRef: "lb-token", field: "value" }],
    bodyTemplate: '{"site":"dc2"}',
    timeoutSeconds: 10,
  },
  dns: {
    server: "192.0.2.53",
    zone: "example.com.",
    tsigRef: "failover-tsig",
    records: [{ name: "www.example.com.", type: "A", value: "203.0.113.20", ttl: 60 }],
    resolvers: ["192.0.2.54", "192.0.2.55"],
    timeoutSeconds: 5,
  },
  credentials: [
    { ref: "failover-tsig", resolves: true },
    { ref: "lb-token", resolves: true },
  ],
  attempts: [],
  outcomeNames: ["took-effect", "did-not-take-effect", "unknown"],
  ...over,
});

// One name's result, as the server answers it.
const recordOf = (over = {}) => ({
  name: "www.example.com.",
  type: "A",
  value: "203.0.113.20",
  ttl: 60,
  oldValues: ["203.0.113.10"],
  oldTtlKnown: true,
  oldTtlSeconds: 120,
  oldTtlFromZone: true,
  oldTtlSummary:
    "clients may keep the old address for up to 2 minutes: that is the TTL this record carried before the update",
  observations: [
    {
      resolver: "192.0.2.54",
      at: "2026-12-29T05:00:05Z",
      values: ["203.0.113.20"],
      agrees: true,
      problem: "",
      summary: "192.0.2.54 answers with 203.0.113.20",
    },
  ],
  outcome: "took-effect",
  summary: "www.example.com answers with 203.0.113.20 at every resolver that was asked",
  ...over,
});

// One attempt as the server records one.
const attemptOf = (over = {}) => ({
  id: "ts-1",
  groupId: "pg-1",
  startedAt: "2026-12-29T05:00:00Z",
  finishedAt: "2026-12-29T05:00:08Z",
  outcome: "took-effect",
  summary: "www.example.com answers with 203.0.113.20 at every resolver that was asked",
  webhook: {
    method: "POST",
    url: "https://lb.example.net/api/failover",
    statusCode: 200,
    accepted: true,
    problem: "",
    summary: "lb.example.net answered 200, which says it received the request and nothing more",
  },
  dns: {
    server: "192.0.2.53",
    zone: "example.com.",
    accepted: true,
    rcode: "NOERROR",
    problem: "",
    records: [recordOf()],
  },
  settledFromOutside: false,
  startedBy: "alice",
  ...over,
});

// ---- the three answers, told apart without colour ----

// The one thing the verdict markers exist for. A reader who sees no colour, a
// printed page and a bad projector all have to tell traffic that moved from
// traffic that did not and from an answer nobody can give, so each carries a
// word, a bracket shape and a glyph of its own, and the colour is the last of
// the four signals.
test("moved, did not move and not known read differently without colour", () => {
  const outcomes = ["took-effect", "did-not-take-effect", "unknown"];
  const marks = outcomes.map(trafficOutcomeMark);
  const words = ["Traffic moved", "Traffic did not move", "Not known"];
  words.forEach((word, at) => assert.match(marks[at], new RegExp(`<span>${word}</span>`)));
  assert.equal(new Set(words).size, 3);
  const written = ["[TRAFFIC MOVED]", "{TRAFFIC DID NOT MOVE}", "<NOT KNOWN>"];
  assert.deepEqual(
    marks.map((mark) => /<b class="fence-mark [a-z-]+">([^<]+)<\/b>/.exec(mark)[1]),
    written.map((text) => text.replaceAll("<", "&lt;").replaceAll(">", "&gt;")),
  );
  assert.equal(new Set(written.map((text) => text[0])).size, 3, "each marker opens differently");
  assert.deepEqual(
    marks.map((mark) => /class="fence-mark ([a-z-]+)"/.exec(mark)[1]),
    ["moved", "did-not-move", "not-known"],
  );
  // And each carries a tone whose dot is a different glyph: ✓ ✕ ?.
  assert.deepEqual(
    marks.map((mark) => /class="fence-outcome ([a-z]+)"/.exec(mark)[1]),
    ["ok", "critical", "unknown"],
  );
  for (const mark of marks) assert.match(mark, /<i class="dot"><\/i>/);
});

test("each answer's marker has a border shape of its own in the stylesheet", () => {
  const shapes = Object.values(TRAFFIC_OUTCOME_SHAPES);
  const declared = shapes.map((shape) => {
    const rule = new RegExp(`\\.fence-mark\\.${shape}[^{]*\\{([^}]*)\\}`).exec(styles);
    assert.ok(rule, `styles.css gives .fence-mark.${shape} no rule`);
    return /border-style:\s*([a-z]+)/.exec(rule[1])?.[1];
  });
  for (const [at, style] of declared.entries())
    assert.ok(style, `.fence-mark.${shapes[at]} sets no border-style`);
  assert.equal(new Set(declared).size, declared.length, "two answers share a border shape");
});

test("an outcome this console has no word for is shown as the server sent it", () => {
  const mark = trafficOutcomeMark("half-moved<b>");
  assert.match(mark, /half-moved&lt;b&gt;/);
  assert.match(mark, /&lt;NOT KNOWN&gt;/);
  assert.doesNotMatch(mark, /<b>/);
  assert.match(trafficOutcomeMark(""), /<span>Not known<\/span>/);
});

test("the legend says what each answer means for the decision in front of you", () => {
  const html = trafficLegendCard();
  for (const outcome of Object.keys(TRAFFIC_OUTCOME_TEXT)) {
    assert.ok(html.includes(TRAFFIC_OUTCOME_MEANING[outcome]), outcome);
    assert.ok(
      html.includes(TRAFFIC_OUTCOME_MARKS[outcome].replaceAll("<", "&lt;").replaceAll(">", "&gt;")),
      outcome,
    );
  }
  assert.ok(html.includes(ACCEPTED_NOT_A_SWITCH_TEXT));
});

// ---- an accepted request is never a switch ----

// The rule this whole feature rests on. A DNS server that answers NOERROR and
// goes on serving the old address has accepted and changed nothing, and on a
// bank's failover day that is the failure nobody notices until the customers
// do. So what the call answered is drawn under its own label, never with an
// outcome marker, and the verdict comes only from what a resolver answered.
test("a request that was accepted and settled nothing is never shown as traffic that moved", () => {
  const html = trafficAttemptView(
    attemptOf({
      outcome: "unknown",
      summary:
        "the update for www.example.com was accepted and whether it took effect is unknown: 192.0.2.54 did not answer",
      dns: {
        server: "192.0.2.53",
        zone: "example.com.",
        accepted: true,
        rcode: "NOERROR",
        problem: "",
        records: [
          recordOf({
            outcome: "unknown",
            observations: [
              {
                resolver: "192.0.2.54",
                at: "2026-12-29T05:00:05Z",
                values: [],
                agrees: false,
                problem: "i/o timeout",
                summary: "192.0.2.54 did not answer within 5 seconds",
              },
            ],
            summary:
              "the update for www.example.com was accepted and whether it took effect is unknown: 192.0.2.54 did not answer within 5 seconds",
          }),
        ],
      },
    }),
  );
  // Two accepted answers on the screen, and not one moved marker anywhere.
  assert.doesNotMatch(html, /\[TRAFFIC MOVED\]/);
  assert.match(html, /&lt;NOT KNOWN&gt;/);
  // The far end's own answer, under its own label and with no outcome marker.
  assert.equal(html.match(/<span>It accepted the request, which settles nothing<\/span>/g).length, 2);
  assert.match(html, /<span>What the far end answered<\/span>/);
  assert.ok(html.includes(ACCEPTED_NOT_A_SWITCH_TEXT));
  // NOERROR is shown as the server's own word, not translated into a verdict.
  assert.match(html, /NOERROR/);
});

test("a refused request is shown as refused and the record keeps its own answer", () => {
  const html = trafficAttemptView(
    attemptOf({
      outcome: "did-not-take-effect",
      webhook: {
        method: "POST",
        url: "https://lb.example.net/api/failover<b>",
        statusCode: 503,
        accepted: false,
        problem: "lb.example.net answered 503<b>",
        summary: "lb.example.net refused the request with 503",
      },
      dns: {
        server: "192.0.2.53",
        zone: "example.com.",
        accepted: false,
        rcode: "REFUSED",
        problem: "192.0.2.53 refused the update with REFUSED",
        records: [
          recordOf({
            outcome: "did-not-take-effect",
            observations: [
              {
                resolver: "192.0.2.54",
                at: "2026-12-29T05:00:05Z",
                values: ["203.0.113.10"],
                agrees: false,
                problem: "",
                summary: "www.example.com answers with 203.0.113.10, not 203.0.113.20",
              },
            ],
            summary: "www.example.com answers with 203.0.113.10, not 203.0.113.20",
          }),
        ],
      },
    }),
  );
  assert.match(html, /\{TRAFFIC DID NOT MOVE\}/);
  assert.doesNotMatch(html, /\[TRAFFIC MOVED\]/);
  assert.equal(html.match(/<span>It refused the request<\/span>/g).length, 2);
  assert.match(html, /lb\.example\.net answered 503&lt;b&gt;/);
  assert.doesNotMatch(html, /<b>/);
  assert.match(html, /<span>It answers something else<\/span>/);
});

// ---- how long clients keep the old address ----

// The single most load-bearing sentence on this screen: a switch that worked
// still looks broken for as long as the old TTL, and an operator who does not
// read this starts a second replacement. So it sits directly under the answer,
// in the server's own words, never further down and never behind a disclosure.
test("how long clients may keep the old address is beside the answer, not behind a disclosure", () => {
  const html = trafficAttemptView(attemptOf());
  const summary = recordOf().oldTtlSummary;
  // It is on the screen, in the server's own sentence, twice: once for the
  // attempt as a whole and once beside the name it belongs to.
  assert.equal(html.match(/clients may keep the old address for up to 2 minutes/g).length, 2);
  assert.ok(html.includes(`<li class="mono wrap-any" data-i18n-skip>${summary}</li>`));
  assert.match(html, /<span>How long clients may keep the old address<\/span>/);
  // Nothing on this screen is collapsed, so nothing on it can be missed by a
  // reader who did not open it.
  assert.doesNotMatch(html, /<details|<summary|hidden/);
  // And it is above the resolvers' table rather than below it.
  assert.ok(
    html.indexOf("How long clients may keep the old address") < html.indexOf("<th>Resolver</th>"),
  );
  // It comes with where the number came from, because a resolver's cache is a
  // lower bound and the zone's own server is the real one.
  assert.match(
    html,
    /<span>The server that holds the zone, so it is the longest a client may hold it<\/span>/,
  );
});

test("a name that did not resolve first says the old TTL is not known rather than offering the new one", () => {
  const html = trafficAttemptView(
    attemptOf({
      outcome: "unknown",
      dns: {
        server: "192.0.2.53",
        zone: "example.com.",
        accepted: true,
        rcode: "NOERROR",
        problem: "",
        records: [
          recordOf({
            oldValues: [],
            oldTtlKnown: false,
            oldTtlSeconds: 0,
            oldTtlFromZone: false,
            oldTtlSummary:
              "how long clients may keep the old address is unknown: this name did not resolve before the update, so there was no TTL to read",
            outcome: "unknown",
          }),
        ],
      },
    }),
  );
  assert.match(html, /this name did not resolve before the update, so there was no TTL to read/);
  assert.match(
    html,
    /<span>Nowhere: this name did not resolve before the update<\/span>/,
  );
  assert.match(html, /<span>Nothing: it did not resolve<\/span>/);
  // The new TTL is never offered as the answer to how long the old one lasts.
  assert.doesNotMatch(html, /<label>The old record's TTL<\/label>\s*<span class="mono">1 minute/);
});

test("a number read from a resolver's cache is marked as the lower bound it is", () => {
  const html = trafficAttemptView(
    attemptOf({
      dns: {
        ...attemptOf().dns,
        records: [recordOf({ oldTtlFromZone: false })],
      },
    }),
  );
  assert.match(
    html,
    /<span>A resolver's own cache, so it is a lower bound and the real one may be longer<\/span>/,
  );
});

// ---- an update is never sent twice ----

// An attempt that was started and never heard an answer may already have
// changed the zone. What settles it is looking from outside, which sends
// nothing. Offering "try again" here is the one mistake that would send a
// bank's traffic somewhere twice.
test("a switch still in flight offers a look from outside and never another send", () => {
  const html = trafficInFlightView(
    { id: "ts-1<b>", startedAt: "2026-12-29T05:00:00Z", startedBy: "alice", summary: "lost" },
    "pg-1",
  );
  assert.match(html, /data-action="observe-traffic-switch" data-group-id="pg-1"/);
  assert.doesNotMatch(html, /data-action="switch-traffic-now"/);
  assert.doesNotMatch(html, /try again|retry|send it again|Move the traffic/i);
  assert.ok(html.includes(NEVER_SENT_TWICE_TEXT));
  assert.match(html, /ts-1&lt;b&gt;/);
  assert.doesNotMatch(html, /<b>/);
});

test("a switch with an attempt still open offers no way to send it again", () => {
  const open = { id: "ts-1", startedAt: "2026-12-29T05:00:00Z", startedBy: "alice", summary: "lost" };
  const html = trafficSwitchView(switchOf({ openAttempt: open }), "Payments", "pg-1");
  assert.doesNotMatch(html, /data-action="switch-traffic-now"/);
  assert.match(html, /data-action="observe-traffic-switch"/);
  // And with nothing open it is offered, so the absence above is the open
  // attempt and not a button nobody ever wired.
  const settled = trafficSwitchView(switchOf(), "Payments", "pg-1");
  assert.match(settled, /data-action="switch-traffic-now" data-group-id="pg-1"/);
  assert.match(settled, /data-action="observe-traffic-switch" data-group-id="pg-1"/);
});

// The console must not send the update twice either, so the dialog that sends
// it answers in place and its second press closes rather than re-sends.
test("the console sends one update per dialog, whatever the second press is", () => {
  const branch = source.slice(
    source.indexOf("async function switchTrafficNow"),
    source.indexOf("// ---- How a protection group's services"),
  );
  assert.match(branch, /if \(answered\) \{\s*closeModal\(\);\s*return true;/);
  assert.match(branch, /traffic_switch_in_flight/);
  assert.match(branch, /trafficInFlightView\(/);
});

// ---- the switch as it was written down ----

test("a switch's record is shown with every value escaped", () => {
  const html = trafficSwitchView(
    switchOf({
      note: "payments <script>",
      webhook: {
        ...switchOf().webhook,
        url: "https://lb.example.net/<img src=x>",
        headers: [{ name: "Authorization<b>", credentialRef: "lb<b>", field: "value<b>" }],
        bodyTemplate: '{"site":"<b>"}',
      },
      dns: {
        ...switchOf().dns,
        server: "192.0.2.53<b>",
        zone: "example.com.<b>",
        records: [{ name: "www<b>.example.com.", type: "A", value: "203.0.113.20<b>", ttl: 60 }],
        resolvers: ["192.0.2.54<b>"],
      },
      credentials: [{ ref: "lb<b>", resolves: false, problem: "credential lb<b> is not in /etc/kv" }],
    }),
    "Payments<b>",
    "pg-1",
  );
  assert.match(html, /Payments&lt;b&gt;/);
  assert.match(html, /192\.0\.2\.53&lt;b&gt;/);
  assert.match(html, /www&lt;b&gt;\.example\.com\./);
  assert.match(html, /payments &lt;script&gt;/);
  assert.match(html, /credential lb&lt;b&gt; is not in \/etc\/kv/);
  assert.doesNotMatch(html, /<img|<b>|<script>/);
  assert.doesNotMatch(html, /undefined/);
  assert.match(html, /<span>This server cannot read this file<\/span>/);
});

test("a group with nothing written down says so rather than drawing an empty plan", () => {
  const html = trafficSwitchView(null, "Payments", "pg-1");
  assert.match(html, /<span>This group has no traffic switch written down<\/span>/);
  assert.match(html, /data-action="write-traffic-switch" data-group-id="pg-1"/);
  assert.doesNotMatch(html, /data-action="switch-traffic-now"/);
});

test("a switch that has never been carried out says so", () => {
  const html = trafficSwitchView(switchOf(), "Payments", "pg-1");
  assert.match(
    html,
    /<div class="empty">This switch has never been carried out or looked at<\/div>/,
  );
  assert.match(html, /<span>A, an IPv4 address<\/span>/);
  assert.match(html, /<span>POST, which changes something at the far end<\/span>/);
  assert.match(html, /<span>Checked against a named authority<\/span>/);
  assert.ok(html.includes(OLD_TTL_RULE_TEXT));
});

// ---- nothing on these screens can carry a secret ----

// The TSIG key and every header value live in files on the server's own host
// and are named by reference. A field that could carry one would be a field
// that puts the key that moves a bank's traffic into a browser, a request body
// and an audit record.
test("no traffic screen offers a field that could carry a secret", () => {
  const screens = [
    trafficSwitchFields(),
    trafficSwitchFields(switchOf()),
    switchTrafficConfirm(switchOf(), "Payments"),
    deleteTrafficSwitchConfirm("Payments"),
    trafficSwitchView(switchOf(), "Payments", "pg-1"),
    trafficSwitchView(null, "Payments", "pg-1"),
    trafficAttemptView(attemptOf()),
  ].join("\n");
  assert.doesNotMatch(screens, /type="password"/i);
  assert.doesNotMatch(screens, /id="[^"]*(password|passwd|secret|token|login)[^"]*"/i);
  assert.doesNotMatch(screens, /autocomplete="(current|new)-password"/i);
  assert.ok(trafficSwitchFields().includes(TRAFFIC_CREDENTIAL_RULE_TEXT));
});

test("the form offers the three ways a certificate is checked and implies no fourth", () => {
  const html = trafficSwitchFields(switchOf());
  const ways = /<select id="traffic-trust">(.*?)<\/select>/s.exec(html)[1];
  assert.deepEqual(
    [...ways.matchAll(/value="([a-z]*)"/g)].map((m) => m[1]),
    ["", "ca", "pin", "system"],
  );
  // The empty option is a URL with no TLS at all, which is a different thing
  // from a certificate nobody checked, and the screen must not read as though
  // there were a way to turn the check off.
  const words = html.replaceAll("data-i18n-skip", "");
  assert.doesNotMatch(words, /skip|insecure|no verification|do not verify|unverified/i);
  assert.ok(html.includes(TRAFFIC_TRUST_RULE_TEXT));
});

test("the form offers only the ways the server will send a switch", () => {
  const methods = /<select id="traffic-method">(.*?)<\/select>/s.exec(trafficSwitchFields())[1];
  assert.deepEqual(
    [...methods.matchAll(/value="([A-Z]*)"/g)].map((m) => m[1]),
    ["", "POST", "PUT"],
  );
  assert.doesNotMatch(methods, /value="GET"/);
});

test("editing a switch reads its records and resolvers back one to a line", () => {
  const html = trafficSwitchFields(switchOf());
  assert.match(html, /<textarea id="traffic-records"[^>]*>www\.example\.com\. A 203\.0\.113\.20 60</);
  assert.match(html, /<textarea id="traffic-resolvers"[^>]*>192\.0\.2\.54\n192\.0\.2\.55</);
  assert.match(html, /<textarea id="traffic-headers"[^>]*>Authorization lb-token value</);
  assert.match(html, /value="https:\/\/lb\.example\.net\/api\/failover"/);
});

// The lines the form reads back are the lines the payload sends, and either
// half may be left out rather than sent as an empty object.
test("the console sends only the half of a switch the form was filled in for", () => {
  const payload = source.slice(
    source.indexOf("function trafficPayload()"),
    source.indexOf("const trafficPath ="),
  );
  assert.match(payload, /if \(method\) \{/);
  assert.match(payload, /if \(server\) \{/);
});

// ---- each action carries its own grant ----

test("reading, writing, moving and looking each carry their own grant", () => {
  assert.deepEqual(actionPermissions["group-traffic-switch"], ["protection-groups", "read"]);
  for (const action of ["write-traffic-switch", "edit-traffic-switch", "delete-traffic-switch"])
    assert.deepEqual(actionPermissions[action], ["protection-groups", "declare-authority"]);
  assert.deepEqual(actionPermissions["switch-traffic-now"], ["protection-groups", "switch-traffic"]);
  assert.deepEqual(
    actionPermissions["observe-traffic-switch"],
    ["protection-groups", "switch-traffic"],
  );
  // Three different trusts, so three different keys.
  assert.equal(
    new Set(
      ["group-traffic-switch", "edit-traffic-switch", "switch-traffic-now"].map((action) =>
        actionPermissions[action].join(":"),
      ),
    ).size,
    3,
  );
});

test("the console reaches this screen from the group it belongs to", () => {
  assert.match(source, /data-action="group-traffic-switch" data-group-id="/);
  assert.match(source, /a === "group-traffic-switch"/);
  // A dialog is drawn after bind() has walked the page, so the buttons it
  // offers are wired by the dialog itself or they do nothing at all.
  assert.match(source, /function bindDialogActions\(\)/);
  const opener = source.slice(
    source.indexOf("async function openTrafficSwitch"),
    source.indexOf("async function switchTrafficNow"),
  );
  assert.match(opener, /bindDialogActions\(\);/);
});

// ---- the page is in both languages ----

const DICTIONARY_WORDS = (html) => [
  ...[...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<th[^>]*>([^<]+)<\/th>/g)].map((m) => m[1]),
  ...[...html.matchAll(/class="card-title">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="empty">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="field-hint">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="section-label"><span>([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/<p>([^<]+)<\/p>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<button[^>]*>([^<]+)<\/button>/g)].map((m) => m[1]),
];

const EVERY_VIEW = () =>
  [
    trafficSwitchView(switchOf(), "Payments", "pg-1"),
    trafficSwitchView(switchOf({ webhook: null }), "Payments", "pg-1"),
    trafficSwitchView(switchOf({ dns: null, credentials: [] }), "Payments", "pg-1"),
    trafficSwitchView(
      switchOf({
        webhook: { ...switchOf().webhook, headers: [], bodyTemplate: "", trustMode: "pin", pin: "sha256:1f", caRef: "" },
        dns: { ...switchOf().dns, records: [], resolvers: [] },
        openAttempt: { id: "ts-9", startedAt: "2026-12-29T05:00:00Z", startedBy: "alice", summary: "lost" },
        attempts: [attemptOf()],
      }),
      "Payments",
      "pg-1",
    ),
    trafficSwitchView(null, "Payments", "pg-1"),
    trafficLegendCard(),
    trafficSwitchFields(),
    trafficSwitchFields(switchOf()),
    switchTrafficConfirm(switchOf(), "Payments"),
    switchTrafficConfirm({}, "Payments"),
    deleteTrafficSwitchConfirm("Payments"),
    trafficInFlightView({ id: "ts-1", startedAt: "2026-12-29T05:00:00Z" }, "pg-1"),
    ...Object.keys(TRAFFIC_OUTCOME_TEXT).map((outcome) => trafficAttemptView(attemptOf({ outcome }))),
    trafficAttemptView(attemptOf({ webhook: null })),
    trafficAttemptView(attemptOf({ dns: null })),
    trafficAttemptView(attemptOf({ finishedAt: null, settledFromOutside: true })),
    trafficAttemptView(
      attemptOf({
        webhook: { ...attemptOf().webhook, accepted: false, statusCode: 0, problem: "no answer" },
        dns: {
          ...attemptOf().dns,
          accepted: false,
          records: [
            recordOf({ oldTtlKnown: false, oldValues: [], outcome: "unknown" }),
            recordOf({ oldTtlFromZone: false, outcome: "did-not-take-effect" }),
            recordOf({ observations: [] }),
            recordOf({
              observations: [
                { resolver: "192.0.2.54", at: "2026-12-29T05:00:05Z", values: [], agrees: false, problem: "timeout", summary: "no answer" },
              ],
            }),
          ],
        },
      }),
    ),
  ].join("\n");

test("every word these screens add has Korean", () => {
  const words = new Set(DICTIONARY_WORDS(EVERY_VIEW()));
  assert.ok(words.size > 40, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("every answer, method, way and type this module names has Korean", () => {
  const words = [
    ...Object.values(TRAFFIC_OUTCOME_TEXT),
    ...Object.values(TRAFFIC_OUTCOME_MARKS),
    ...Object.values(TRAFFIC_OUTCOME_MEANING),
    ...Object.values(TRAFFIC_METHOD_TEXT),
    ...Object.values(TRAFFIC_TRUST_TEXT),
    ...Object.values(TRAFFIC_RECORD_TYPE_TEXT),
    ACCEPTED_NOT_A_SWITCH_TEXT,
    NEVER_SENT_TWICE_TEXT,
    OLD_TTL_RULE_TEXT,
    TRAFFIC_TRUST_RULE_TEXT,
    TRAFFIC_CREDENTIAL_RULE_TEXT,
  ];
  for (const word of words) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

test("every dialog and toast these actions raise has Korean", () => {
  const region = source.slice(
    source.indexOf('a === "group-traffic-switch"'),
    source.indexOf('a === "confirm-service"'),
  );
  const sentences = [...new Set([...region.matchAll(/"([A-Z][a-z][^"]*)"/g)].map((m) => m[1]))];
  assert.ok(sentences.length > 8, `found only ${sentences.length} strings to check`);
  const missing = sentences.filter((text) => !ko[text]);
  assert.deepEqual(missing, [], "add Korean for these");
});

// The three answers have to be three different words in Korean too, and each
// keeps its own brackets, so the shape difference survives the translation.
test("the three answers read differently in Korean, brackets and all", () => {
  setLang("ko");
  try {
    const outcomes = ["took-effect", "did-not-take-effect", "unknown"];
    const written = outcomes.map((outcome) => translateLive(TRAFFIC_OUTCOME_MARKS[outcome]));
    assert.equal(new Set(written).size, 3);
    for (const text of written) assert.match(text, /[가-힣]/);
    assert.deepEqual(
      written.map((text) => text[0]),
      ["[", "{", "<"],
    );
    const words = outcomes.map((outcome) => translateLive(TRAFFIC_OUTCOME_TEXT[outcome]));
    assert.equal(new Set(words).size, 3);
    // "Accepted" is not among them, in either language.
    assert.notEqual(words[0], words[2]);
  } finally {
    setLang("en");
  }
});

// A request that left this server and was never answered is not a refusal. The
// far end may have received it and moved the traffic, so a screen that draws it
// as "it refused the request" is a screen that tells a person nothing happened
// and invites the second switch this whole design exists to prevent.
test("a lost answer reads as nobody knowing, never as a refusal", () => {
  const html = trafficAttemptView({
    id: "tsa-1",
    outcome: "unknown",
    summary:
      "the webhook at https://lb-api.example.com/failover was sent and never answered: the far end may have received it and acted on it",
    sentAt: "2026-12-29T05:00:00Z",
    webhook: {
      method: "POST",
      url: "https://lb-api.example.com/failover",
      accepted: false,
      answerLost: true,
      problem: "context deadline exceeded",
      summary: "the far end may have received it and acted on it",
    },
  });
  assert.doesNotMatch(html, /It refused the request/);
  assert.match(html, /It was sent and never answered, so the far end may have acted on it/);
  assert.match(html, /Do not send this switch again/);
  // And it is drawn as the answer nobody can give, not as a failure.
  assert.match(html, /class="unknown"/);
});

// A far end that genuinely said no still reads as a refusal: the two must not
// collapse into one another, or "unknown" becomes the word for everything and
// stops meaning anything.
test("a refused request still reads as a refusal", () => {
  const html = trafficAttemptView({
    id: "tsa-2",
    outcome: "did-not-take-effect",
    sentAt: "2026-12-29T05:00:00Z",
    webhook: { method: "POST", url: "https://lb-api.example.com/failover", accepted: false, answerLost: false, statusCode: 500 },
  });
  assert.match(html, /It refused the request/);
  assert.doesNotMatch(html, /Do not send this switch again/);
});

// The same three answers for the DNS half, which carries the same field.
test("a lost DNS answer reads the same way as a lost webhook answer", () => {
  const html = trafficAttemptView({
    id: "tsa-3",
    outcome: "unknown",
    sentAt: "2026-12-29T05:00:00Z",
    dns: { server: "192.0.2.53", zone: "example.com.", accepted: false, answerLost: true, problem: "EOF" },
  });
  assert.doesNotMatch(html, /It refused the request/);
  assert.match(html, /It was sent and never answered/);
  assert.match(html, /Do not send this switch again/);
});

// Korean, because the person reading this at 3am is reading Korean.
test("the lost-answer words have Korean", () => {
  for (const word of [
    "It was sent and never answered, so the far end may have acted on it",
    DO_NOT_SEND_AGAIN_TEXT,
  ]) {
    assert.ok(ko[word], `no Korean for ${JSON.stringify(word).slice(0, 60)}`);
  }
  assert.match(ko[DO_NOT_SEND_AGAIN_TEXT], /다시 보내지 마세요/);
});
