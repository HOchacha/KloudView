import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { ko, setLang, translateLive } from "../src/i18n.js";
import { actionPermissions } from "../src/policy.js";
import {
  CHECK_CREDENTIAL_RULE_TEXT,
  CHECK_KIND_NOTE,
  CHECK_KIND_TEXT,
  CHECK_OUTCOME_MARKS,
  CHECK_OUTCOME_MEANING,
  CHECK_OUTCOME_SHAPES,
  CHECK_OUTCOME_TEXT,
  CHECK_OUTCOME_TONES,
  CHECK_ROLE_RULE_TEXT,
  CHECK_STANDING_MARKS,
  CHECK_STANDING_SHAPES,
  CHECK_STANDING_TEXT,
  CHECK_TRUST_RULE_TEXT,
  CHECK_TRUST_TEXT,
  MYSQL_NOT_CHECKED_TEXT,
  NOT_PROVEN_RULE_TEXT,
  SWITCHED_OFF_TEXT,
  checkLegendCard,
  checkOutcomeMark,
  checkResultView,
  checkStanding,
  checkStandingMark,
  deleteServiceCheckConfirm,
  serviceCheckFields,
  serviceChecksView,
} from "../src/service-checks.js";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
const styles = readFileSync(new URL("../styles.css", import.meta.url), "utf8");

// A check as the server answers one. Everything on it was typed by an operator,
// so every field can carry markup.
const checkOf = (over = {}) => ({
  id: "sc-1",
  nodeId: "node-r1n10",
  service: "postgresql.service",
  name: "accepts writes",
  kind: "postgresql",
  address: "192.0.2.10",
  port: 5432,
  timeoutSeconds: 10,
  note: "the front-office database; the console reads from the replica",
  database: {
    database: "kloudview",
    credentialRef: "pg-check",
    clientCertificateRef: "pg-check-cert",
    trust: { mode: "ca", caRef: "pg-ca", serverName: "db.example.com" },
  },
  disabled: false,
  credentials: [
    { ref: "pg-check", resolves: true },
    { ref: "pg-check-cert", resolves: true },
    { ref: "pg-ca", resolves: true },
  ],
  groupId: "pg-1",
  createdAt: "2026-12-29T05:00:00Z",
  updatedAt: "2026-12-29T05:00:00Z",
  ...over,
});

const httpCheckOf = (over = {}) =>
  checkOf({
    id: "sc-2",
    name: "answers healthz",
    kind: "http",
    port: 8080,
    database: undefined,
    http: {
      method: "GET",
      path: "/healthz",
      acceptStatus: [200],
      bodyContains: '"status":"ok"',
      trust: { mode: "ca", caRef: "service-ca", serverName: "app.example.com" },
    },
    credentials: [{ ref: "service-ca", resolves: true }],
    ...over,
  });

// One reading, as the server answers it.
const resultOf = (over = {}) => ({
  checkId: "sc-1",
  nodeId: "node-r1n10",
  service: "postgresql.service",
  name: "accepts writes",
  kind: "postgresql",
  target: "192.0.2.10:5432",
  outcome: "answered",
  summary:
    "PostgreSQL 17.2 at 192.0.2.10:5432 answered as a primary whose sessions are not read-only",
  proven: [
    "this server connected to PostgreSQL 17.2 at 192.0.2.10:5432, authenticated, and ran one read",
    "the session it was given is not in recovery and is not read-only",
  ],
  notProven: [
    "no write was attempted, and none will be",
    "nothing is known about the privileges an application writes with",
    "nothing is known about whether replication to a standby is running",
  ],
  readings: [
    { name: "inRecovery", value: "false" },
    { name: "transactionReadOnly", value: "off" },
    { name: "serverVersion", value: "17.2" },
  ],
  startedAt: "2026-12-29T05:00:00Z",
  finishedAt: "2026-12-29T05:00:01Z",
  ...over,
});

const members = [
  { nodeId: "node-r1n10", service: "postgresql.service", nodeName: "r1n10" },
  { nodeId: "node-r1n11", service: "nginx.service", nodeName: "r1n11" },
];

// ---- the three answers, told apart without colour ----

test("answered, not as expected and nothing concluded read differently without colour", () => {
  const outcomes = ["answered", "not-as-expected", "unknown"];
  const marks = outcomes.map(checkOutcomeMark);
  const words = ["It answered", "Not what was asked for", "Nothing was concluded"];
  words.forEach((word, at) => assert.match(marks[at], new RegExp(`<span>${word}</span>`)));
  assert.equal(new Set(words).size, 3);
  const written = ["[IT ANSWERED]", "{NOT AS EXPECTED}", "<NOTHING CONCLUDED>"];
  assert.deepEqual(
    marks.map((mark) => /<b class="fence-mark [a-z-]+">([^<]+)<\/b>/.exec(mark)[1]),
    written.map((text) => text.replaceAll("<", "&lt;").replaceAll(">", "&gt;")),
  );
  assert.equal(new Set(written.map((text) => text[0])).size, 3, "each marker opens differently");
  assert.deepEqual(
    marks.map((mark) => /class="fence-mark ([a-z-]+)"/.exec(mark)[1]),
    ["answered", "not-as-expected", "not-known"],
  );
  // And each carries a tone whose dot is a different glyph: ✓ ✕ ?.
  assert.deepEqual(
    marks.map((mark) => /class="fence-outcome ([a-z]+)"/.exec(mark)[1]),
    ["ok", "critical", "unknown"],
  );
  for (const mark of marks) assert.match(mark, /<i class="dot"><\/i>/);
});

// A declaration that is never asked, and one that is switched off, each get a
// marker of their own as well: a reader skimming a list of checks has to see
// the gaps in it without opening every one.
test("a check that is not asked is told from one that is, without colour", () => {
  const standings = ["asked", "never-checked", "switched-off"];
  const marks = standings.map(checkStandingMark);
  const written = ["[ASKED]", "(NEVER CHECKED)", "/SWITCHED OFF/"];
  assert.deepEqual(
    marks.map((mark) => /<b class="fence-mark [a-z-]+">([^<]+)<\/b>/.exec(mark)[1]),
    written,
  );
  assert.equal(new Set(written.map((text) => text[0])).size, 3, "each marker opens differently");
  assert.deepEqual(
    marks.map((mark) => /class="fence-outcome ([a-z]+)"/.exec(mark)[1]),
    ["ok", "warn", "info"],
  );
  // Switched off is read first: an operator who switched a check off meant it.
  assert.equal(checkStanding(checkOf({ disabled: true, kind: "mysql" })), "switched-off");
  assert.equal(checkStanding(checkOf({ kind: "mysql" })), "never-checked");
  assert.equal(checkStanding(checkOf()), "asked");
});

test("every answer and standing has a border shape of its own in the stylesheet", () => {
  const shapes = [
    ...new Set([...Object.values(CHECK_OUTCOME_SHAPES), ...Object.values(CHECK_STANDING_SHAPES)]),
  ];
  const declared = shapes.map((shape) => {
    const rule = new RegExp(`\\.fence-mark\\.${shape}[^{]*\\{([^}]*)\\}`).exec(styles);
    assert.ok(rule, `styles.css gives .fence-mark.${shape} no rule`);
    return /border-style:\s*([a-z]+)/.exec(rule[1])?.[1];
  });
  for (const [at, style] of declared.entries())
    assert.ok(style, `.fence-mark.${shapes[at]} sets no border-style`);
  assert.equal(new Set(declared).size, declared.length, "two markers share a border shape");
});

test("an outcome this console has no word for is shown as the server sent it", () => {
  const mark = checkOutcomeMark("half-answered<b>");
  assert.match(mark, /half-answered&lt;b&gt;/);
  assert.match(mark, /&lt;NOTHING CONCLUDED&gt;/);
  assert.doesNotMatch(mark, /<b>/);
  assert.match(checkOutcomeMark(""), /<span>Nothing was concluded<\/span>/);
});

test("the legend says what each answer means, and what a check that did not run means", () => {
  const html = checkLegendCard();
  for (const outcome of Object.keys(CHECK_OUTCOME_TEXT)) {
    assert.ok(html.includes(CHECK_OUTCOME_MEANING[outcome]), outcome);
    assert.ok(
      html.includes(CHECK_OUTCOME_MARKS[outcome].replaceAll("<", "&lt;").replaceAll(">", "&gt;")),
      outcome,
    );
  }
  assert.ok(html.includes(MYSQL_NOT_CHECKED_TEXT));
  assert.ok(html.includes(SWITCHED_OFF_TEXT));
  assert.ok(html.includes(NOT_PROVEN_RULE_TEXT));
});

// ---- what a reading did not prove is beside the answer ----

// The failure this list exists to prevent is a reader who takes "it answered"
// for "the service is well". So what the reading leaves open comes before what
// it proved, above the readings themselves, and nothing on the screen is
// collapsed.
test("what a reading did not prove is beside the answer, not behind a disclosure", () => {
  const html = checkResultView(resultOf());
  assert.match(html, /<span>What this reading did not prove<\/span>/);
  for (const line of resultOf().notProven)
    assert.ok(html.includes(`<li class="mono wrap-any" data-i18n-skip>${line}</li>`), line);
  // Before what it proved, and before the readings.
  assert.ok(html.indexOf("What this reading did not prove") < html.indexOf("What this reading proved"));
  assert.ok(html.indexOf("What this reading did not prove") < html.indexOf("<th>What was read</th>"));
  // And nothing here is collapsed, so nothing here can be missed by a reader
  // who did not open it.
  assert.doesNotMatch(html, /<details|<summary|hidden/);
  assert.ok(html.includes(NOT_PROVEN_RULE_TEXT));
  // The answer itself, and the server's own sentence under it.
  assert.match(html, /\[IT ANSWERED\]/);
  assert.match(html, /PostgreSQL 17\.2 at 192\.0\.2\.10:5432 answered as a primary/);
  assert.match(html, /inRecovery/);
});

test("a reading that came back with no list of what it leaves open says so in a box", () => {
  const html = checkResultView(resultOf({ notProven: [], proven: [] }));
  assert.match(html, /<span>The server sent no list of what this reading leaves open<\/span>/);
  assert.match(html, /<div class="empty">Nothing was proved<\/div>/);
});

test("a reading that concluded nothing never reads as a pass", () => {
  const html = checkResultView(
    resultOf({
      outcome: "unknown",
      summary: "192.0.2.10:5432 was not dialled: i/o timeout",
      proven: [],
      readings: [],
    }),
  );
  assert.match(html, /&lt;NOTHING CONCLUDED&gt;/);
  assert.doesNotMatch(html, /\[IT ANSWERED\]/);
  assert.match(html, /<div class="empty">Nothing was read<\/div>/);
});

// ---- MySQL is declarable and never checked ----

// The kind is kept so an operator who writes down how their MySQL would be
// proved puts the gap on a screen. A procedure that reads it as a service being
// back is reading a check that did not run, so the gap is said in words on the
// declaration and again on every reading.
test("a MySQL check is shown as a gap on the declaration, never as a pass", () => {
  const html = serviceChecksView(
    [checkOf({ kind: "mysql", database: { credentialRef: "my-check", trust: {} } })],
    members,
    "Payments",
    "pg-1",
  );
  assert.match(html, /\(NEVER CHECKED\)/);
  assert.match(html, /<span>Declared and never checked<\/span>/);
  assert.ok(html.includes(MYSQL_NOT_CHECKED_TEXT));
  assert.ok(html.includes(CHECK_KIND_NOTE.mysql));
  // The legend below says what every answer means, so the declarations
  // themselves are what must carry no answer: a MySQL check has never been
  // asked, so nothing above the legend may read as one that was.
  const declarations = html.slice(0, html.indexOf("How to read these answers"));
  assert.doesNotMatch(declarations, /\[IT ANSWERED\]/);
  assert.doesNotMatch(declarations, /\[ASKED\]/);
});

test("a reading of a MySQL check says nothing was checked, beside the answer", () => {
  const html = checkResultView(
    resultOf({
      kind: "mysql",
      outcome: "unknown",
      summary:
        "MySQL was not checked: this server cannot speak to MySQL yet, so nothing was asked of 192.0.2.10:3306",
      proven: [],
      readings: [],
      notProven: [
        "nothing: this check did not run, so nothing is known about the database at this address",
      ],
    }),
  );
  assert.match(html, /&lt;NOTHING CONCLUDED&gt;/);
  assert.doesNotMatch(html, /\[IT ANSWERED\]/);
  assert.ok(html.includes(MYSQL_NOT_CHECKED_TEXT));
  assert.match(html, /MySQL was not checked: this server cannot speak to MySQL yet/);
  assert.match(html, /<span>MySQL or MariaDB, declared and never asked<\/span>/);
});

test("a switched-off check is shown as switched off, never as a pass", () => {
  const html = serviceChecksView([checkOf({ disabled: true })], members, "Payments", "pg-1");
  assert.match(html, /\/SWITCHED OFF\//);
  assert.match(html, /<span>Switched off, so it is not asked<\/span>/);
  assert.ok(html.includes(SWITCHED_OFF_TEXT));
  assert.doesNotMatch(html.slice(0, html.indexOf("How to read these answers")), /\[ASKED\]/);
});

// ---- the declarations ----

test("a service with no check at all says so rather than reading as a service with no gap", () => {
  const html = serviceChecksView([checkOf()], members, "Payments", "pg-1");
  // The member that has one is drawn with its check.
  assert.match(html, /accepts writes/);
  // The one that has none says what that means.
  assert.match(html, /<span>Nothing says how this service can be proved to answer<\/span>/);
  assert.match(
    html,
    /data-action="create-service-check" data-node-id="node-r1n11" data-service-name="nginx.service"/,
  );
  assert.match(html, /nginx\.service/);
});

test("a group that protects no service says so", () => {
  const html = serviceChecksView([], [], "Payments", "pg-1");
  assert.match(
    html,
    /<div class="empty">This group protects no services, so there is nothing to prove<\/div>/,
  );
});

test("a check's record is shown with every value escaped", () => {
  const html = serviceChecksView(
    [
      checkOf({
        name: "accepts writes<b>",
        address: "192.0.2.10<img src=x>",
        note: "ledger <script>",
        credentials: [
          { ref: "pg<b>", resolves: false, problem: "credential pg<b> is not in /etc/kv" },
        ],
      }),
    ],
    [{ nodeId: "node-r1n10", service: "postgresql.service", nodeName: "r1n10<b>" }],
    "Payments<b>",
    "pg-1",
  );
  assert.match(html, /Payments&lt;b&gt;/);
  assert.match(html, /accepts writes&lt;b&gt;/);
  assert.match(html, /192\.0\.2\.10&lt;img src=x&gt;/);
  assert.match(html, /ledger &lt;script&gt;/);
  assert.match(html, /r1n10&lt;b&gt;/);
  assert.doesNotMatch(html, /<img|<b>|<script>/);
  assert.doesNotMatch(html, /undefined/);
  assert.match(html, /<span>This server cannot read this file<\/span>/);
});

test("an http check with nothing to look for in the body says what that costs", () => {
  const html = serviceChecksView(
    [httpCheckOf({ http: { ...httpCheckOf().http, bodyContains: "" } })],
    [{ nodeId: "node-r1n10", service: "postgresql.service", nodeName: "r1n10" }],
    "Payments",
    "pg-1",
  );
  assert.match(html, /<span>Nothing, so the body is not fetched at all<\/span>/);
});

test("a reading is offered for every check, and so are correcting and removing it", () => {
  const html = serviceChecksView([checkOf()], members, "Payments", "pg-1");
  assert.match(html, /data-action="run-service-check" data-check-id="sc-1"/);
  assert.match(html, /data-action="edit-service-check" data-check-id="sc-1"/);
  assert.match(html, /data-action="delete-service-check" data-check-id="sc-1"/);
});

// ---- nothing on these screens can carry a secret ----

// The user name and any password live in a file on the server's own host and
// are named by reference. A field that could carry one would be a field that
// puts a bank's database login into a browser, a request body and an audit
// record.
test("no service-check screen offers a field that could carry a secret", () => {
  const screens = [
    serviceCheckFields(),
    serviceCheckFields(checkOf(), members),
    serviceCheckFields(httpCheckOf(), members),
    deleteServiceCheckConfirm(checkOf()),
    serviceChecksView([checkOf(), httpCheckOf()], members, "Payments", "pg-1"),
    checkResultView(resultOf()),
  ].join("\n");
  assert.doesNotMatch(screens, /type="password"/i);
  assert.doesNotMatch(screens, /id="[^"]*(password|passwd|secret|token|login)[^"]*"/i);
  assert.doesNotMatch(screens, /autocomplete="(current|new)-password"/i);
  // And the form says where the login actually lives, so nobody looks for a
  // field to type it into.
  assert.ok(serviceCheckFields().includes(CHECK_CREDENTIAL_RULE_TEXT));
  assert.ok(serviceCheckFields().includes(CHECK_ROLE_RULE_TEXT));
});

test("the form offers the three ways a certificate is checked and implies no fourth", () => {
  const html = serviceCheckFields(checkOf(), members);
  const ways = /<select id="check-trust">(.*?)<\/select>/s.exec(html)[1];
  assert.deepEqual(
    [...ways.matchAll(/value="([a-z]*)"/g)].map((m) => m[1]),
    ["", "ca", "pin", "system"],
  );
  assert.match(ways, /value="ca" selected>Checked against a named authority</);
  const words = html.replaceAll("data-i18n-skip", "");
  assert.doesNotMatch(words, /skip|insecure|no verification|do not verify|unverified/i);
  assert.ok(html.includes(CHECK_TRUST_RULE_TEXT));
});

test("the form offers only the kinds the server stores, and says what each proves", () => {
  const kinds = /<select id="check-kind">(.*?)<\/select>/s.exec(serviceCheckFields())[1];
  assert.deepEqual(
    [...kinds.matchAll(/value="([a-z]+)"/g)].map((m) => m[1]),
    ["postgresql", "mysql", "http", "tcp"],
  );
  const html = serviceCheckFields();
  for (const note of Object.values(CHECK_KIND_NOTE)) assert.ok(html.includes(note), note);
});

test("the form asks with GET or HEAD and offers no way to write into a service", () => {
  const methods = /<select id="check-method">(.*?)<\/select>/s.exec(serviceCheckFields())[1];
  assert.deepEqual(
    [...methods.matchAll(/value="([A-Z]+)"/g)].map((m) => m[1]),
    ["GET", "HEAD"],
  );
  assert.doesNotMatch(methods, /POST|PUT|DELETE|PATCH/);
});

test("editing a check keeps the service it is declared against", () => {
  const html = serviceCheckFields(checkOf(), members);
  assert.match(
    html,
    /<input id="check-member" type="hidden" value="node-r1n10\|postgresql\.service">/,
  );
  assert.doesNotMatch(html, /<select id="check-member">/);
  assert.match(html, /value="192\.0\.2\.10"/);
  assert.match(html, /value="pg-check"/);
  assert.match(html, /value="pg-check-cert"/);
});

test("adding a check from a service's own card opens the form on that service", () => {
  const options = /<select id="check-member">(.*?)<\/select>/s.exec(
    serviceCheckFields({ nodeId: "node-r1n11", service: "nginx.service" }, members),
  )[1];
  assert.match(options, /value="node-r1n11\|nginx\.service" selected/);
  assert.doesNotMatch(options, /value="node-r1n10\|postgresql\.service" selected/);
});

// A block that belongs to another kind is refused by the server rather than
// ignored, because a block that is ignored is an expectation the operator
// believes is being checked. So the form shows only the block the kind asks
// for, and sends only that one.
test("the form shows and sends only the block the chosen kind asks for", () => {
  const html = serviceCheckFields();
  assert.match(html, /data-check-block="http"/);
  assert.match(html, /data-check-block="database"/);
  assert.match(html, /data-check-block="postgresql"/);
  const blocks = source.slice(
    source.indexOf("function bindCheckKindBlocks()"),
    source.indexOf("function serviceCheckForm("),
  );
  // postgresql takes the database block and the database name; mysql takes the
  // block and no name; http takes the http block; tcp takes neither.
  assert.match(blocks, /\["database", "postgresql"\]/);
  assert.match(blocks, /\["http"\]/);
  assert.match(blocks, /\[\]/);
  assert.match(blocks, /if \(kind === "http"\) \{\s*body\.http/);
  assert.match(blocks, /kind === "mysql" \? "" : \$\("#check-database"\)/);
});

// ---- each action carries its own grant ----

test("seeing a check, taking a reading and writing one each carry their own grant", () => {
  assert.deepEqual(actionPermissions["group-service-checks"], ["protection-groups", "read"]);
  // Taking a reading is a read: a reader can only ask for an address somebody
  // with update already wrote down.
  assert.deepEqual(actionPermissions["run-service-check"], ["protection-groups", "read"]);
  for (const action of ["create-service-check", "edit-service-check", "delete-service-check"])
    assert.deepEqual(actionPermissions[action], ["protection-groups", "update"]);
});

test("the console reaches this screen from the group it belongs to", () => {
  assert.match(source, /data-action="group-service-checks" data-group-id="/);
  assert.match(source, /a === "group-service-checks"/);
  const opener = source.slice(
    source.indexOf("async function openServiceChecks"),
    source.indexOf("function bindCheckKindBlocks"),
  );
  assert.match(opener, /service-checks\?groupId=/);
  assert.match(opener, /bindDialogActions\(\);/);
});

// ---- the page is in both languages ----

const DICTIONARY_WORDS = (html) => [
  ...[...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<label>([^<]+)<\/label>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<th[^>]*>([^<]+)<\/th>/g)].map((m) => m[1]),
  ...[...html.matchAll(/class="empty">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="field-hint">([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/class="section-label"><span>([^<]+)</g)].map((m) => m[1]),
  ...[...html.matchAll(/<p>([^<]+)<\/p>/g)].map((m) => m[1]),
  ...[...html.matchAll(/<button[^>]*>([^<]+)<\/button>/g)].map((m) => m[1]),
];

const EVERY_VIEW = () =>
  [
    serviceChecksView([checkOf(), httpCheckOf()], members, "Payments", "pg-1"),
    serviceChecksView([], members, "Payments", "pg-1"),
    serviceChecksView([], [], "Payments", "pg-1"),
    serviceChecksView(
      [
        checkOf({ disabled: true }),
        checkOf({ id: "sc-3", name: "mysql", kind: "mysql", database: { credentialRef: "my", trust: {} } }),
        checkOf({ id: "sc-4", name: "port", kind: "tcp", database: undefined, credentials: [] }),
        httpCheckOf({ id: "sc-5", http: { ...httpCheckOf().http, bodyContains: "", trust: {} } }),
        checkOf({ id: "sc-6", name: "no note", note: "", database: { credentialRef: "x", trust: {} } }),
      ],
      members,
      "Payments",
      "pg-1",
    ),
    checkLegendCard(),
    serviceCheckFields(),
    serviceCheckFields(checkOf(), members),
    serviceCheckFields(httpCheckOf(), members),
    serviceCheckFields(checkOf({ disabled: true }), members),
    deleteServiceCheckConfirm(checkOf()),
    deleteServiceCheckConfirm(checkOf({ kind: "tcp" })),
    ...Object.keys(CHECK_OUTCOME_TEXT).map((outcome) => checkResultView(resultOf({ outcome }))),
    ...Object.keys(CHECK_KIND_TEXT).map((kind) => checkResultView(resultOf({ kind }))),
    checkResultView(resultOf({ proven: [], notProven: [], readings: [] })),
  ].join("\n");

test("every word these screens add has Korean", () => {
  const words = new Set(DICTIONARY_WORDS(EVERY_VIEW()));
  assert.ok(words.size > 40, `found only ${words.size} words to check`);
  const missing = [...words].filter((word) => !ko[word] || ko[word] === word);
  assert.deepEqual(missing, [], "add Korean for these");
});

test("every answer, standing, kind and way this module names has Korean", () => {
  const words = [
    ...Object.values(CHECK_OUTCOME_TEXT),
    ...Object.values(CHECK_OUTCOME_MARKS),
    ...Object.values(CHECK_OUTCOME_MEANING),
    ...Object.values(CHECK_STANDING_TEXT),
    ...Object.values(CHECK_STANDING_MARKS),
    ...Object.values(CHECK_KIND_TEXT),
    ...Object.values(CHECK_KIND_NOTE),
    ...Object.values(CHECK_TRUST_TEXT),
    MYSQL_NOT_CHECKED_TEXT,
    SWITCHED_OFF_TEXT,
    NOT_PROVEN_RULE_TEXT,
    CHECK_TRUST_RULE_TEXT,
    CHECK_CREDENTIAL_RULE_TEXT,
    CHECK_ROLE_RULE_TEXT,
  ];
  for (const word of words) {
    assert.ok(ko[word], word);
    assert.notEqual(ko[word], word, word);
  }
});

test("every dialog and toast these actions raise has Korean", () => {
  const region = source.slice(
    source.indexOf('a === "group-service-checks"'),
    source.indexOf('a === "confirm-service"'),
  );
  const sentences = [...new Set([...region.matchAll(/"([A-Z][a-z][^"]*)"/g)].map((m) => m[1]))];
  assert.ok(sentences.length > 5, `found only ${sentences.length} strings to check`);
  const missing = sentences.filter((text) => !ko[text]);
  assert.deepEqual(missing, [], "add Korean for these");
});

// The three answers have to be three different words in Korean too, and each
// keeps its own brackets, so the shape difference survives the translation.
// The Korean words are the ones the server's own documentation names.
test("the three answers read differently in Korean, brackets and all", () => {
  setLang("ko");
  try {
    const outcomes = ["answered", "not-as-expected", "unknown"];
    const written = outcomes.map((outcome) => translateLive(CHECK_OUTCOME_MARKS[outcome]));
    assert.equal(new Set(written).size, 3);
    for (const text of written) assert.match(text, /[가-힣]/);
    assert.deepEqual(
      written.map((text) => text[0]),
      ["[", "{", "<"],
    );
    assert.deepEqual(
      outcomes.map((outcome) => translateLive(CHECK_OUTCOME_TEXT[outcome])),
      ["응답함", "기대와 다름", "확인 불가"],
    );
    // And the gap a MySQL check is keeps its own Korean word.
    assert.equal(translateLive(CHECK_STANDING_TEXT["never-checked"]), "점검 안 함");
  } finally {
    setLang("en");
  }
});
