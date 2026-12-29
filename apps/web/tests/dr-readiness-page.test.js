import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { ko } from "../src/i18n.js";

const {
  drReadinessPage,
  drSheetPage,
  drSheetsPage,
  protectionGroupsPage,
  setLang,
  state,
  stepDrSheetConfirm,
  translateLive,
} = await loadApp([
  "drReadinessPage",
  "drSheetPage",
  "drSheetsPage",
  "protectionGroupsPage",
  "setLang",
  "state",
  "stepDrSheetConfirm",
  "translateLive",
]);

// One rule that fired, as /api/v1/dr-readiness sends it. The subject and the
// evidence name real things on a node, so both carry what a person typed.
const finding = (over = {}) => ({
  code: "freshness.over-rpo",
  event: "server-failure",
  item: "freshness",
  verdict: "misses-target",
  subject: "postgresql.service on r1n10",
  reason: "the newest usable copy is 180 minutes old, over the 5 minute recovery point",
  figures: { ageMinutes: 180, rpoMinutes: 5 },
  nextStep: "copy this service's data more often",
  basis: [{ document: "NIST SP 800-209", article: "RA-SS-R6" }],
  evidence: [
    {
      kind: "backup-copy",
      nodeId: "n1",
      name: "pgbackrest main",
      source: "/var/lib/pgbackrest",
      observedAt: "2026-12-29T01:00:00Z",
    },
  ],
  since: "2026-12-20T00:00:00Z",
  ...over,
});

const item = (name, verdict, findings = []) => ({ item: name, verdict, findings });

// The restore test fires on every event of every group in this phase, so every
// fixture carries it: a group without it would be a group this product cannot
// produce.
const restoreTest = (event) =>
  item("restore-test", "needs-work", [
    finding({
      code: "restore-test.not-recorded",
      event,
      item: "restore-test",
      verdict: "needs-work",
      subject: "",
      figures: {},
      basis: [{}, { document: "NIST SP 800-53 Rev. 5", article: "CP-4" }],
      evidence: [{ kind: "none" }],
      since: "2026-12-01T00:00:00Z",
    }),
  ]);

const event = (name, verdict, items = []) => ({
  event: name,
  verdict,
  items: [...items, restoreTest(name)],
});

const unchecked = () => [
  { code: "unchecked.deletion-protection", text: "Whether a copy can be deleted or expired early is not read yet.", basis: [{}] },
  { code: "unchecked.encryption-keys", text: "server text", basis: [{ document: "NIST SP 800-209", article: "RA-SS-R1" }] },
  { code: "unchecked.capacity", text: "server text", basis: [] },
  { code: "unchecked.config-drift", text: "server text", basis: [] },
];

const readiness = (over = {}) => ({
  groupId: "pg1",
  groupName: "Core banking<b>",
  verdict: "needs-work",
  evaluatedAt: "2026-12-29T05:00:00Z",
  since: "2026-12-20T00:00:00Z",
  fullyVisible: true,
  hiddenFindings: 0,
  status: "evaluated",
  events: [
    event("server-failure", "needs-work"),
    event("data-damage", "needs-work"),
    event("site-disaster", "needs-work"),
  ],
  notChecked: unchecked(),
  ...over,
});

const protectionGroup = (over = {}) => ({
  id: "pg1",
  name: "Core banking<b>",
  primarySiteId: "s1",
  recoverySiteId: "s2",
  profileId: "general",
  profileVersion: 1,
  tier: "a1",
  rtoMinutes: 60,
  rpoMinutes: 0,
  sources: [],
  members: [],
  hiddenMembers: 0,
  hiddenSources: 0,
  findings: [],
  profileKnown: true,
  updatedAt: "2026-12-29T05:27:03Z",
  ...over,
});

// A snapshot day as /api/v1/dr-sheets sends it. A sheet is a snapshot and not
// a period, so it carries a date and the moment it was taken, and nothing else.
const day = (over = {}) => ({
  date: "2026-12-28",
  timezone: "Asia/Seoul",
  generatedAt: "2026-12-28T15:05:00Z",
  status: "generated",
  failureReason: "",
  groups: 4,
  counts: { "not-recoverable": 1, unknown: 1, "misses-target": 0, "needs-work": 2, ready: 0 },
  ...over,
});

function seed(over = {}) {
  state.pager = {};
  state.sorts = {};
  state.drReadinessExpanded = new Set();
  state.liveDrReadiness = { items: [readiness()] };
  state.liveDrSheets = [];
  state.drSheetDate = null;
  state.drSheet = null;
  state.liveProtectionGroups = [];
  state.liveCriteriaProfiles = [];
  state.liveSites = [];
  state.liveResources = [];
  state.liveUnprotectedServices = { items: [], total: 0, unknownNodes: 0 };
  state.liveDrills = {};
  Object.assign(state, over);
}

function clear() {
  seed();
  state.liveDrReadiness = { items: [] };
}

const groupRow = (html, id) =>
  new RegExp(`<tr data-dr-group="${id}">(.*?)</tr>`, "s").exec(html)[1];

const pills = (html) =>
  [...html.matchAll(/<span class="status-pill[^"]*">([^<]+)<\/span>/g)].map((m) => m[1]);

// A manager reads the list top down and stops at the first row: the worst
// group has to be that row, whatever order the server sent them in.
test("groups are listed worst first", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({ groupId: "pg-work", groupName: "Billing", verdict: "needs-work" }),
        readiness({ groupId: "pg-gone", groupName: "Core banking", verdict: "not-recoverable" }),
        readiness({ groupId: "pg-late", groupName: "Payroll", verdict: "misses-target" }),
        readiness({ groupId: "pg-told", groupName: "Archive", verdict: "unknown" }),
      ],
    },
  });
  try {
    const html = drReadinessPage();
    const order = [...html.matchAll(/<tr data-dr-group="([\w-]+)"/g)].map((m) => m[1]);
    assert.deepEqual(order, ["pg-gone", "pg-told", "pg-late", "pg-work"]);
    // Each row carries its verdict in its own words, never only a colour.
    assert.match(groupRow(html, "pg-gone"), /<span class="status-pill critical">Not recoverable<\/span>/);
    assert.match(groupRow(html, "pg-told"), /<span class="status-pill critical">Cannot tell<\/span>/);
    assert.match(groupRow(html, "pg-late"), /<span class="status-pill warn">Misses the target<\/span>/);
    assert.match(groupRow(html, "pg-work"), /<span class="status-pill warn">Needs work<\/span>/);
  } finally {
    clear();
  }
});

// Every event is on the row, in the one order, so the same group reads the
// same way twice and a reader learns where to look.
test("each group carries one verdict per event in the fixed order", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({
          verdict: "not-recoverable",
          events: [
            event("site-disaster", "unknown"),
            event("server-failure", "needs-work"),
            event("data-damage", "not-recoverable"),
          ],
        }),
      ],
    },
  });
  try {
    const row = groupRow(drReadinessPage(), "pg1");
    assert.deepEqual(pills(row), [
      "Not recoverable",
      "Needs work",
      "Not recoverable",
      "Cannot tell",
    ]);
  } finally {
    clear();
  }
});

// The verdict is the worst thing found, and everything else stays on the page:
// a reader who only sees the worst cannot tell what else has to be fixed.
test("the worst item decides the event and the other items stay visible", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({
          verdict: "not-recoverable",
          events: [
            event("server-failure", "not-recoverable", [
              item("coverage", "not-recoverable", [
                finding({
                  code: "coverage.data-path-uncovered",
                  item: "coverage",
                  verdict: "not-recoverable",
                  figures: {},
                  subject: "/var/lib/postgresql/16/main",
                }),
              ]),
              item("freshness", "misses-target", [finding()]),
              item("integrity", "ready", []),
              item("location", "unknown", [
                finding({
                  code: "location.off-server-unknown",
                  item: "location",
                  verdict: "unknown",
                  figures: {},
                }),
              ]),
            ]),
            event("data-damage", "needs-work"),
            event("site-disaster", "needs-work"),
          ],
        }),
      ],
    },
    drReadinessExpanded: new Set(["pg1"]),
  });
  try {
    const html = drReadinessPage();
    // Every item of the event is named, including the one with nothing wrong.
    for (const label of [
      "What is covered",
      "How recent",
      "Whether the copy is sound",
      "Where the copy is",
      "Restore test",
    ]) {
      assert.match(html, new RegExp(`<label>${label}</label>`), label);
    }
    // The worst finding and the lesser ones are all readable.
    assert.match(html, /Nothing usable protects a place this service keeps its data/);
    assert.match(html, /older than this group allows/);
    assert.match(html, /nothing says a copy is kept anywhere else/);
    // And the item nothing was found on says so rather than going silent.
    assert.match(html, /<label>Whether the copy is sound<\/label><span class="status-pill ok">Ready<\/span>/);
  } finally {
    clear();
  }
});

// A group nobody has read a copy of is not ready, and the page says so in plain
// words -- including, on every screen that shows a drill, what a restore drill
// is not. A bank told its yearly switchover obligation was met when it was not
// is worse off than a bank told nothing.
test("nothing renders as ready, and the restore-test line says why", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  try {
    const html = drReadinessPage();
    assert.match(
      html,
      /<span>A restore drill reads one backup back on a host and measures it<\/span>/,
    );
    assert.match(html, /<span>It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.<\/span>/);
    assert.match(
      html,
      /<span>Nothing has read a copy of this group back, so whether a restore works, and how long it takes, is not known<\/span>/,
    );
    // No group reads as ready overall, however its own items read.
    assert.doesNotMatch(groupRow(html, "pg1"), /status-pill ok">Ready/);
    // And the product says which of these rules are its own.
    assert.match(
      html,
      /<span>These five readiness labels and their order are KloudView's own, not an official standard\.<\/span>/,
    );
  } finally {
    clear();
  }
});

// A rule with no document behind it says so: presenting this product's own
// opinion as a standard is the same lie as a false "ready".
test("a finding with no document says it is this product's own rule", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  try {
    const html = drReadinessPage();
    assert.match(html, /<span>This product's own rule<\/span>/);
    // Beside it, the documents that do oblige the reader, as they write it.
    assert.match(html, /<span class="mono" data-i18n-skip>CP-4<\/span> <span data-i18n-skip>NIST SP 800-53 Rev\. 5<\/span>/);
  } finally {
    clear();
  }
});

// A reader must be able to check a verdict from the page alone: the reason, the
// figures the sentence is about, the evidence with its time and origin, the
// next step, and since when.
test("a finding shows its reason, figures, evidence, next step and since when", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  state.liveDrReadiness = {
    items: [
      readiness({
        events: [
          event("server-failure", "misses-target", [item("freshness", "misses-target", [finding()])]),
          event("data-damage", "needs-work"),
          event("site-disaster", "needs-work"),
        ],
      }),
    ],
  };
  try {
    const html = drReadinessPage();
    assert.match(html, /<span>What it is about<\/span> <span class="mono" data-i18n-skip>postgresql\.service on r1n10<\/span>/);
    assert.match(html, /<span>Age of the newest recovery point<\/span> <span class="mono">3 hours<\/span>/);
    assert.match(html, /<span>Recovery point objective<\/span> <span class="mono">5 minutes<\/span>/);
    assert.match(html, /<span>Backup copy<\/span>/);
    assert.match(html, /pgbackrest main/);
    assert.match(html, /\/var\/lib\/pgbackrest/);
    assert.match(html, /<span>Next step<\/span> <span>Copy this service's data more often, or loosen the group's recovery point to what is actually met\.<\/span>/);
    assert.match(html, /<span>Since when<\/span>/);
    // Times are the console's own, never the browser's locale default.
    assert.match(html, /2026/);
    // The server's own English sentence is not shown: it carries a number and
    // cannot be translated whole.
    assert.doesNotMatch(html, /the newest usable copy is 180 minutes old/);
  } finally {
    clear();
  }
});

// MySQL and MariaDB measure how far a replica is behind in transactions,
// because nothing in either engine says how many bytes lie between two global
// transaction identifiers. A console that converted one unit into the other,
// or that labelled transactions as bytes, would be showing a number no engine
// gave it -- and this table used to send every figure it had no rule for
// through the minutes formatter, so a byte count read as a length of time.
test("a replica's distance is shown in the unit its engine measured it in", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  state.liveDrReadiness = {
    items: [
      readiness({
        events: [
          event("server-failure", "unknown", [
            item("freshness", "unknown", [
              finding({
                code: "replica.point-unknown",
                verdict: "unknown",
                figures: { behindTransactions: 2 },
              }),
              finding({
                code: "replica.point-unknown",
                verdict: "unknown",
                figures: { behindBytes: 1536 },
              }),
            ]),
          ]),
          event("data-damage", "needs-work"),
          event("site-disaster", "needs-work"),
        ],
      }),
    ],
  };
  try {
    const html = drReadinessPage();
    assert.match(
      html,
      /<span>Distance behind its source<\/span> <span class="mono">2 transactions<\/span>/,
    );
    assert.match(
      html,
      /<span>Distance behind its primary<\/span> <span class="mono">1\.5 KB<\/span>/,
    );
    // The transaction count is never dressed as a size or as a length of time.
    assert.doesNotMatch(
      html,
      /<span>Distance behind its source<\/span> <span class="mono">[^<]*(?: B| KB| MB| GB| TB|minute|hour|day)/,
    );
  } finally {
    clear();
  }
});

// A deliberate delay is seconds, and sync_binlog is neither a quantity nor a
// duration but a value somebody set. Both travel as plain integers beside a
// reason, so the unit each is written in has to be the one it was measured in.
test("a replica's delay and a server's own settings are shown in their own units", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  state.liveDrReadiness = {
    items: [
      readiness({
        events: [
          event("server-failure", "needs-work", [
            item("freshness", "needs-work", [
              finding({
                code: "freshness.commit-not-durable",
                verdict: "needs-work",
                figures: { syncBinlog: 0, innodbFlushLogAtTrxCommit: 2 },
              }),
            ]),
          ]),
          event("data-damage", "not-recoverable", [
            item("coverage", "not-recoverable", [
              finding({
                code: "coverage.replica-delayed-only",
                event: "data-damage",
                item: "coverage",
                verdict: "not-recoverable",
                figures: { delaySeconds: 900 },
              }),
            ]),
          ]),
          event("site-disaster", "needs-work"),
        ],
      }),
    ],
  };
  try {
    const html = drReadinessPage();
    assert.match(
      html,
      /<span>Deliberate delay of this replica<\/span> <span class="mono">15m<\/span>/,
    );
    // A setting worth nought is the finding: it has to survive the filter and
    // be shown as the 0 it is.
    assert.match(
      html,
      /<span class="mono" data-i18n-skip>sync_binlog<\/span> <span class="mono">0<\/span>/,
    );
    assert.match(
      html,
      /<span class="mono" data-i18n-skip>innodb_flush_log_at_trx_commit<\/span> <span class="mono">2<\/span>/,
    );
    // The console writes its own sentence for each, never the server's.
    assert.match(html, /<span>This database acknowledges commits it has not yet written to disk/);
    assert.match(html, /<span>Only a deliberately delayed replica covers this service/);
  } finally {
    clear();
  }
});

// A reader who cannot see every member is shown the group's real verdict: a
// verdict computed over what they happen to be allowed to see is a verdict of
// a group that does not exist.
test("a group the reader sees only part of keeps its real verdict and names no hidden node", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({
          verdict: "not-recoverable",
          fullyVisible: false,
          hiddenFindings: 2,
          events: [
            event("server-failure", "not-recoverable", []),
            event("data-damage", "needs-work"),
            event("site-disaster", "needs-work"),
          ],
        }),
        readiness({ groupId: "pg2", groupName: "Billing", fullyVisible: true, hiddenFindings: 0 }),
      ],
    },
    drReadinessExpanded: new Set(["pg1", "pg2"]),
  });
  try {
    const html = drReadinessPage();
    assert.match(groupRow(html, "pg1"), /<span class="status-pill critical">Not recoverable<\/span>/);
    assert.match(
      html,
      /<span>Part of the reason for this verdict is outside your scope<\/span>/,
    );
    assert.match(
      html,
      /<span>Findings outside your scope<\/span> <span class="mono" data-i18n-skip>2<\/span>/,
    );
    // A group with nothing hidden says nothing of the sort.
    assert.equal(html.match(/Part of the reason for this verdict is outside your scope/g).length, 1);
    // Nothing about a node this reader may not see reaches the page.
    assert.doesNotMatch(html, /r1n99|n9-hidden/);
  } finally {
    clear();
  }
});

// A group the job has not reached yet is not a group with nothing wrong.
test("a group awaiting evaluation is never shown as ready", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({ status: "awaiting-evaluation", verdict: "ready", events: [], notChecked: [] }),
      ],
    },
  });
  try {
    const row = groupRow(drReadinessPage(), "pg1");
    assert.doesNotMatch(row, /Ready/);
    assert.match(row, /<span class="status-pill critical">Cannot tell<\/span>/);
    assert.match(row, /<span class="status-pill warn">Not judged yet<\/span>/);
  } finally {
    clear();
  }
});

// A check nobody runs that reads as a pass is the one thing this product must
// never do, so what it cannot answer is listed on every group.
test("the not-checked list renders on every group and never reads as passed", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  try {
    const html = drReadinessPage();
    assert.match(html, /<span>Not checked yet<\/span>/);
    for (const line of [
      "Whether a copy can be deleted or expired early is not read yet.",
      "Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet.",
      "Whether the recovery site has the capacity to run these services is not read yet.",
      "Whether the recovery side's configuration still matches the primary's is not read yet.",
    ]) {
      assert.ok(html.includes(line), line);
    }
    // Nothing in the list carries a pass of any kind.
    const at = html.indexOf('data-dr-unchecked');
    assert.ok(at > 0, "the not-checked list is its own block");
    assert.doesNotMatch(html.slice(at), /status-pill ok|>Ready</);
  } finally {
    clear();
  }
});

// A group that is ready still has to know when its next real switchover drill
// is. It is the only thing on this page about a date in the future, so it is
// the only thing a reader can mistake for a judgement about now.
test("the next real switchover drill is shown with its date and its clause", () => {
  seed({
    drReadinessExpanded: new Set(["pg1"]),
    liveDrReadiness: {
      items: [
        readiness({
          due: [
            {
              code: "failover-drill",
              every: "year",
              text: "Switch over to the recovery centre for real at least once a year.",
              lastAt: "2026-06-01T00:00:00Z",
              dueAt: "2027-06-01T00:00:00Z",
              daysLeft: 154,
              overdue: false,
              basis: [{ document: "전자금융감독규정", article: "제23조제10항" }],
            },
          ],
        }),
      ],
    },
  });
  try {
    const html = drReadinessPage();
    assert.match(html, /data-dr-due="failover-drill"/);
    assert.match(html, /<span>Next real switchover drill due<\/span>/);
    assert.ok(html.includes("154"), "the days left are not shown");
    assert.match(html, /<span>days left<\/span>/);
    assert.ok(html.includes("제23조제10항"), "the clause the obligation rests on is not shown");
    // A date in the future, not a warning: this group is not late.
    assert.doesNotMatch(html.slice(html.indexOf("data-dr-due")), /^[^<]*warning-box/);
  } finally {
    clear();
  }
});

// And a group that has never had one is open rather than late on a date
// somebody made up: there is nothing to count a year from.
test("a group that has never been switched over is overdue with no date", () => {
  seed({
    drReadinessExpanded: new Set(["pg1"]),
    liveDrReadiness: {
      items: [
        readiness({
          due: [
            {
              code: "failover-drill",
              every: "year",
              text: "Switch over to the recovery centre for real at least once a year.",
              overdue: true,
              basis: [{ document: "전자금융감독규정", article: "제23조제10항" }],
            },
          ],
        }),
      ],
    },
  });
  try {
    const html = drReadinessPage();
    assert.match(html, /<span>A real switchover drill is due now<\/span>/);
    assert.ok(
      html.includes("No switchover drill has ever been recorded, so there is no date to count a year from"),
      "a group with no switch was not told why it has no date",
    );
  } finally {
    clear();
  }
});

// A group whose own profile asks for no real switch gets no block at all,
// rather than an empty one: 행정안전부고시 제20조제1항 asks an A3 or A4 system
// for a tabletop instead, and this product records no tabletops.
test("a group no document asks this of is shown no due date", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  try {
    assert.doesNotMatch(drReadinessPage(), /data-dr-due/);
  } finally {
    clear();
  }
});

// A group name is typed by a person, and a subject, a reason and an evidence
// source all name things on a node: every one of them reaches the page as text.
test("names, subjects, reasons and evidence sources are written as text", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({
          groupName: 'Core "banking" <script>alert(1)</script>',
          events: [
            event("server-failure", "needs-work", [
              item("coverage", "needs-work", [
                finding({
                  code: "coverage.source-other",
                  item: "coverage",
                  verdict: "needs-work",
                  figures: {},
                  subject: '<script>alert(2)</script>" onload="x',
                  reason: '<script>alert(3)</script>',
                  nextStep: '<script>alert(4)</script>',
                  evidence: [
                    {
                      kind: "backup-copy",
                      name: '<script>alert(5)</script>"',
                      source: '/var/"<script>alert(6)</script>',
                      detail: '<script>alert(7)</script>',
                    },
                  ],
                  basis: [{ document: '<script>alert(8)</script>', article: '"<script>alert(9)</script>' }],
                }),
              ]),
            ]),
            event("data-damage", "needs-work"),
            event("site-disaster", "needs-work"),
          ],
        }),
      ],
    },
    drReadinessExpanded: new Set(["pg1"]),
  });
  try {
    const html = drReadinessPage();
    assert.doesNotMatch(html, /<script|onload="x/);
    assert.match(html, /Core &quot;banking&quot; &lt;script&gt;/);
    assert.match(html, /&lt;script&gt;alert\(2\)&lt;\/script&gt;&quot; onload=&quot;x/);
    assert.match(html, /&lt;script&gt;alert\(5\)&lt;\/script&gt;&quot;/);
    assert.match(html, /\/var\/&quot;&lt;script&gt;alert\(6\)&lt;\/script&gt;/);
    assert.match(html, /&lt;script&gt;alert\(7\)&lt;\/script&gt;/);
    assert.match(html, /&lt;script&gt;alert\(8\)&lt;\/script&gt;/);
    assert.doesNotMatch(html, /undefined/);
  } finally {
    clear();
  }
});

// The first thing a customer has to see is data nothing is protecting, so it
// is on this page too rather than one page away.
test("the services that hold data and are in no group are on this page", () => {
  seed({
    liveUnprotectedServices: {
      items: [
        {
          nodeId: "n2",
          nodeName: "r1n11<b>",
          name: "mysqld.service<b>",
          kind: "unit",
          database: "mysql",
          dataPaths: [{ path: "/var/lib/mysql<b>", signal: "database-data-directory" }],
        },
      ],
      total: 1,
      unknownNodes: 0,
    },
  });
  try {
    const html = drReadinessPage();
    assert.match(html, /Services holding data in no protection group/);
    assert.match(html, /mysqld.service&lt;b&gt;/);
    assert.doesNotMatch(html, /<img|<b>/);
  } finally {
    clear();
  }
});

test("a console with nothing judged says so rather than drawing an empty table", () => {
  seed({ liveDrReadiness: { items: [] } });
  try {
    assert.match(
      drReadinessPage(),
      /<div class="empty">No protection group has been judged yet<\/div>/,
    );
  } finally {
    clear();
  }
});

// The protection group list answers "can we recover this" beside the targets it
// is judged against, and the answer links to the page that explains it.
test("the protection group page carries a readiness column that links to this page", () => {
  seed({
    liveProtectionGroups: [protectionGroup(), protectionGroup({ id: "pg2", name: "Billing" })],
    liveDrReadiness: { items: [readiness({ verdict: "not-recoverable" })] },
  });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /<th[^>]*><button[^>]*data-sort-key="readiness">Readiness/);
    assert.match(html, /<button class="link" data-page="dr-readiness"><span class="status-pill critical">Not recoverable<\/span><\/button>/);
    // A group nothing has judged yet is not a group with nothing wrong.
    assert.match(html, /<span class="status-pill warn">Not judged yet<\/span>/);
  } finally {
    clear();
  }
});

// The day list answers "which day was signed off" before anything is opened.
test("the DR sheet list shows each day's verdict counts and its confirmation", () => {
  seed({
    liveDrSheets: [
      day({ confirmation: { by: "admin", at: "2026-12-28T16:00:00Z", note: "확인" } }),
      day({ date: "2026-12-27" }),
    ],
  });
  try {
    const html = drSheetsPage();
    const row = new RegExp(`<tr data-dr-sheet-date="2026-12-28">(.*?)</tr>`, "s").exec(html)[1];
    assert.deepEqual(
      [...row.matchAll(/<td class="num[^"]*">(\d+)<\/td>/g)].map((m) => m[1]),
      ["1", "1", "0", "2", "0", "4"],
    );
    assert.match(row, /<td class="num critical">1<\/td>/);
    assert.match(row, /<span class="status-pill ok">Confirmed<\/span>/);
    const unsigned = new RegExp(`<tr data-dr-sheet-date="2026-12-27">(.*?)</tr>`, "s").exec(html)[1];
    assert.match(unsigned, /<span class="status-pill warn">Awaiting confirmation<\/span>/);
    assert.doesNotMatch(unsigned, /Confirmed</);
  } finally {
    clear();
  }
});

test("a failed DR sheet day is on the list with the reason it failed", () => {
  seed({
    liveDrSheets: [
      day({
        status: "failed",
        failureReason: "the readiness of every group could not be read",
        groups: 0,
        counts: {},
      }),
    ],
  });
  try {
    const html = drSheetsPage();
    assert.match(html, /<span class="status-pill critical">Generation failed<\/span>/);
    assert.match(html, /the readiness of every group could not be read/);
  } finally {
    clear();
  }
});

function drawSheet(sheetFields = {}, over = {}) {
  seed({
    drSheetDate: "2026-12-28",
    drSheet: {
      sheet: { ...day(), groups: [readiness()], ...sheetFields },
      counts: day().counts,
      ...over,
    },
  });
  return drSheetPage();
}

// One day: the same groups, read the same way, frozen as they stood.
test("one DR sheet day renders its groups and offers the spreadsheet", () => {
  try {
    const html = drawSheet({}, { fullyVisible: true });
    assert.match(html, /data-action="export-dr-sheet"/);
    assert.match(html, /data-action="confirm-dr-sheet"/);
    assert.match(html, /Core banking&lt;b&gt;/);
    assert.match(html, /<span class="status-pill warn">Needs work<\/span>/);
    assert.match(html, /Asia\/Seoul/);
  } finally {
    clear();
  }
});

// A confirmation stands behind every group the day holds, including the ones
// this reader's scope keeps off their screen, so the console says why rather
// than offering a button that fails when it is pressed.
test("a DR sheet day is not confirmable when part of it is outside the reader's scope", () => {
  const reason = "This day covers protection groups outside your scope, so it cannot be signed off here";
  try {
    const partial = drawSheet({}, { fullyVisible: false });
    assert.doesNotMatch(partial, /data-action="confirm-dr-sheet"/);
    assert.match(partial, new RegExp(`<button class="btn" disabled title="${reason}">Confirm sheet</button>`));
    assert.match(partial, new RegExp(`<div class="field-hint">${reason}</div>`));
    setLang("ko");
    assert.notEqual(translateLive(reason), reason);
  } finally {
    setLang("en");
    clear();
  }
});

// A day that could not be taken holds nothing to stand behind, and signing it
// off would freeze it unjudged.
test("a failed DR sheet day offers no way to confirm it", () => {
  try {
    const failed = drawSheet(
      { status: "failed", failureReason: "the day could not be judged", groups: [] },
      { fullyVisible: true },
    );
    assert.doesNotMatch(failed, /data-action="confirm-dr-sheet"/);
    assert.match(
      failed,
      /disabled title="This day could not be judged, so there is nothing to sign off"/,
    );
    assert.match(failed, /the day could not be judged/);
  } finally {
    clear();
  }
});

test("a confirmed DR sheet day names who signed it and drops the button", () => {
  try {
    const confirmed = drawSheet(
      { confirmation: { by: "<b>admin", at: "2026-12-28T16:00:00Z", note: "<img src=x>확인" } },
      { fullyVisible: true },
    );
    assert.doesNotMatch(confirmed, /data-action="confirm-dr-sheet"/);
    assert.match(confirmed, /<label>Confirmed by<\/label><span data-i18n-skip>&lt;b&gt;admin<\/span>/);
    assert.match(confirmed, /&lt;img src=x&gt;확인/);
    assert.doesNotMatch(confirmed, /<img|<b>/);
    assert.match(confirmed, /data-action="export-dr-sheet"/);
  } finally {
    clear();
  }
});

// Stands in for the server: answers each request in turn and records what went.
function server(...replies) {
  const sent = [];
  globalThis.fetch = async (path, options) => {
    sent.push({ path, body: options?.body });
    const [status, payload] = replies.shift();
    return { ok: status < 400, status, json: async () => payload };
  };
  return sent;
}

// A confirmation signs one snapshot of a day, so the console sends the version
// it had on screen rather than signing whatever the day holds now.
test("confirming a DR sheet sends the snapshot the console read", async () => {
  const sheet = { ...day(), groups: [readiness()] };
  const sent = server([200, { sheet, counts: {}, fullyVisible: true }]);
  try {
    const step = await stepDrSheetConfirm("2026-12-28", sheet.generatedAt, "확인");
    assert.equal(step.changed, undefined);
    assert.equal(step.confirmed.sheet.date, "2026-12-28");
    assert.equal(sent[0].path, "/api/v1/dr-sheets/2026-12-28/confirm");
    assert.deepEqual(JSON.parse(sent[0].body), {
      generatedAt: "2026-12-28T15:05:00Z",
      note: "확인",
    });
  } finally {
    clear();
  }
});

test("a DR sheet taken again since it was read is read again, not signed", async () => {
  const again = { ...day(), generatedAt: "2026-12-28T18:00:00Z", groups: [readiness()] };
  const sent = server(
    [409, { error: { code: "sheet_changed", message: "the sheet changed; read it again and confirm" } }],
    [200, { sheet: again, counts: {}, fullyVisible: true }],
  );
  seed({ drSheetDate: "2026-12-28" });
  try {
    const step = await stepDrSheetConfirm("2026-12-28", "2026-12-28T15:05:00Z", "확인");
    assert.equal(step.changed, true);
    assert.equal(step.confirmed, undefined);
    assert.deepEqual(
      sent.map((request) => request.path),
      ["/api/v1/dr-sheets/2026-12-28/confirm", "/api/v1/dr-sheets/2026-12-28"],
    );
    assert.equal(state.drSheet.sheet.generatedAt, "2026-12-28T18:00:00Z");
  } finally {
    clear();
  }
});

// Every verdict, event and item has to read in Korean as well as English: a
// console half in English is a console an operator reads twice.
test("every verdict, event and item label renders in both languages", () => {
  seed({
    liveDrReadiness: {
      items: [
        readiness({
          verdict: "not-recoverable",
          events: [
            event("server-failure", "not-recoverable", [
              item("coverage", "not-recoverable", []),
              item("freshness", "unknown", []),
              item("integrity", "misses-target", []),
              item("location", "needs-work", []),
            ]),
            event("data-damage", "unknown", [item("coverage", "ready", [])]),
            event("site-disaster", "misses-target", [item("location", "ready", [])]),
          ],
        }),
      ],
    },
    drReadinessExpanded: new Set(["pg1"]),
  });
  try {
    const html = drReadinessPage();
    const labels = [
      "Not recoverable",
      "Cannot tell",
      "Misses the target",
      "Needs work",
      "Ready",
      "Server failure",
      "Data damage or deletion",
      "Site disaster",
      "What is covered",
      "How recent",
      "Whether the copy is sound",
      "Where the copy is",
      "Restore test",
    ];
    for (const label of labels) {
      assert.ok(html.includes(`>${label}<`), `${label} is not rendered as written`);
      assert.ok(ko[label], `no Korean for ${label}`);
      assert.notEqual(ko[label], label, label);
    }
    setLang("ko");
    assert.equal(translateLive("Not recoverable"), "복구 불가");
    assert.equal(translateLive("Cannot tell"), "확인 불가");
    assert.equal(translateLive("Misses the target"), "목표 미달");
    assert.equal(translateLive("Needs work"), "보완 필요");
    assert.equal(translateLive("Ready"), "준비됨");
    assert.equal(translateLive("Server failure"), "서버 고장");
    assert.equal(translateLive("Data damage or deletion"), "데이터 손상·삭제");
    assert.equal(translateLive("Site disaster"), "사이트 재해");
    assert.equal(translateLive("What is covered"), "보호 범위");
    assert.equal(translateLive("How recent"), "최신성");
    assert.equal(translateLive("Whether the copy is sound"), "사본 무결성");
    assert.equal(translateLive("Where the copy is"), "사본 위치");
    assert.equal(translateLive("Restore test"), "복구 시험");
    // A figure carries a number, so its unit is translated by pattern. A
    // transaction count stays a transaction count in both languages.
    assert.equal(translateLive("2 transactions"), "트랜잭션 2개");
    assert.equal(translateLive("1 transaction"), "트랜잭션 1개");
  } finally {
    setLang("en");
    clear();
  }
});

// Every sentence this page can show is one of a fixed set, so every one of them
// is in the dictionary: a reason read in English on a Korean console is a
// reason nobody reads.
test("every word the DR readiness page adds has Korean", async () => {
  const { READINESS_REASONS, READINESS_NEXT_STEPS, READINESS_UNCHECKED } = await loadApp([
    "READINESS_REASONS",
    "READINESS_NEXT_STEPS",
    "READINESS_UNCHECKED",
  ]);
  const strings = [
    // The page and its chrome.
    "DR readiness",
    "Daily DR sheets",
    "For each protection group: if it fails now, can we recover it, and within the target",
    "Protection groups, worst first",
    "Click a group to read what its verdict was based on",
    "No protection group has been judged yet",
    "Nothing has been judged for this group yet",
    "Readiness",
    "Overall",
    "Since when",
    "Not judged yet",
    "Not checked yet",
    "What it is about",
    "Next step",
    "This product's own rule",
    "Part of the reason for this verdict is outside your scope",
    "Findings outside your scope",
    "A restore drill reads one backup back on a host and measures it",
    "It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.",
    "These five readiness labels and their order are KloudView's own, not an official standard.",
    // The verdicts, the events and the items.
    "Not recoverable",
    "Cannot tell",
    "Misses the target",
    "Needs work",
    "Ready",
    "Server failure",
    "Data damage or deletion",
    "Site disaster",
    "What is covered",
    "How recent",
    "Whether the copy is sound",
    "Where the copy is",
    "Restore test",
    // The figures a reason is about.
    "Age of the newest recovery point",
    "Recovery point objective",
    "Size of the newest copy",
    "Usual size of the earlier copies",
    "Deliberate delay of this replica",
    "Distance behind its primary",
    "Distance behind its source",
    // What a piece of evidence was.
    "Protection report",
    "Backup copy",
    "Replica",
    "Archive",
    "Declaration",
    "Nothing was read",
    "Read from",
    "Observed",
    // The daily sheet.
    "One snapshot a day of every protection group's recovery readiness",
    "+ Generate DR sheet",
    "Snapshot days",
    "Snapshot day",
    "No day has been snapshotted yet",
    "Groups judged",
    "Click a day to read its sheet",
    "Reading this day's sheet…",
    "Generate DR sheet",
    "Confirm DR sheet",
    "This day covers protection groups outside your scope, so it cannot be signed off here",
    "This day could not be judged, so there is nothing to sign off",
    "This day has not been confirmed yet",
    "A confirmed day is the signed record of that day: it cannot be confirmed or generated again.",
    "DR sheets refresh failed",
    "DR sheet not found",
    "DR sheet lookup failed",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
  // And every sentence the rule tables can print, both halves of each.
  for (const table of [READINESS_REASONS, READINESS_NEXT_STEPS, READINESS_UNCHECKED]) {
    for (const [code, sentence] of Object.entries(table)) {
      assert.ok(ko[sentence], `no Korean for ${code}: ${sentence}`);
      assert.notEqual(ko[sentence], sentence, code);
    }
  }
  // The rules this engine can fire all have a sentence and a next step.
  assert.deepEqual(
    Object.keys(READINESS_REASONS).filter((code) => !READINESS_NEXT_STEPS[code]),
    [],
  );
});

// One drill as /api/v1/dr-drills sends it: the one that worked, with every
// stage it timed and every check it ran.
const drillRecord = (over = {}) => ({
  drill: {
    id: "d1",
    groupId: "pg1",
    nodeId: "r1n10",
    nodeName: "r1n10",
    siteName: "Busan",
    onRecoverySite: true,
    drill: "ledger-restore",
    tool: "pgbackrest",
    source: "ledger",
    copy: "20261229-120000F",
    startedAt: "2026-12-29T01:00:00Z",
    finishedAt: "2026-12-29T01:12:16Z",
    status: "passed",
    seconds: { restore: 600, recover: 120, checks: 10, cleanup: 5, total: 736 },
    dataBytes: 26879201,
    pointAt: "2026-12-29T00:58:00Z",
    checks: [
      { check: "answers-a-query", passed: true, detail: "the restored cluster answered SELECT 1" },
      { check: "table-not-empty", passed: true, detail: "ledger.entries holds rows; it does not say they are the right rows" },
    ],
    cleanup: "removed",
    cleanupProof: "the drill directory was read back and holds nothing",
    ...over,
  },
  passed: over.passed ?? true,
});

// An operator deciding whether this group meets its target reads the numbers a
// drill measured, not a pill. This is the only place the product says how long
// a restore of this group actually took.
test("an opened group shows what its restore drills measured", () => {
  seed({
    drReadinessExpanded: new Set(["pg1"]),
    liveDrills: { pg1: { items: [drillRecord()] } },
  });
  const html = drReadinessPage();
  assert.match(html, /<span class="mono" data-i18n-skip>ledger-restore<\/span>/);
  assert.match(html, /<span>Restoring<\/span> <span class="mono">10m<\/span>/);
  assert.match(html, /<span>In all<\/span> <span class="mono">12m 16s<\/span>/);
  // What the drill left behind is read on its own, never folded into the
  // result: a drill that restored a ledger and left it on the host is the one
  // outcome an operator has to act on today.
  assert.match(html, /<span class="status-pill ok">Removed<\/span>/);
  assert.match(html, /the drill directory was read back and holds nothing/);
  // And every check says what it proves, in the host's own words.
  assert.match(html, /it does not say they are the right rows/);
  assert.match(html, /<span>At the recovery site<\/span>/);
});

// A group whose drills have not been read, or could not be, must not read as a
// group with none: the first is a page still loading and the third is a
// server that failed, and only the second is evidence about the backups.
test("not read, unreadable and none are three different answers", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  assert.match(drReadinessPage(), /<span>Reading this group's restore drills<\/span>/);
  seed({ drReadinessExpanded: new Set(["pg1"]), liveDrills: { pg1: { error: true, items: [] } } });
  assert.match(drReadinessPage(), /<span>This group's restore drills could not be read<\/span>/);
  seed({ drReadinessExpanded: new Set(["pg1"]), liveDrills: { pg1: { items: [] } } });
  assert.match(drReadinessPage(), /<span>No restore drill has been recorded for this group<\/span>/);
});

// A drill the host called passed, whose clean-up failed, is a failure here:
// the server computes the result and the console shows what the server said,
// never the host's own word for it.
test("a drill that left the data behind reads as a failure with what it left", () => {
  seed({
    drReadinessExpanded: new Set(["pg1"]),
    liveDrills: {
      pg1: {
        items: [drillRecord({ cleanup: "failed", cleanupProof: "", passed: false, reason: "the directory still holds 42.2 MiB" })],
      },
    },
  });
  const html = drReadinessPage();
  assert.match(html, /<span class="status-pill bad">Failed<\/span>/);
  assert.match(html, /<span class="status-pill bad">Still on the host<\/span>/);
  assert.match(html, /the directory still holds 42\.2 MiB/);
});

// Every word of it reads in Korean, the stage names included: an operator on
// duty in Seoul reads this table to decide whether a target is met.
test("the drill table reads in Korean", () => {
  seed({
    drReadinessExpanded: new Set(["pg1"]),
    liveDrills: { pg1: { items: [drillRecord()] } },
  });
  setLang("ko");
  try {
    for (const word of [
      "Restore drills",
      "Restoring",
      "In all",
      "What it left behind",
      "At the recovery site",
      "Restored up to",
      "Removed",
    ]) {
      assert.equal(typeof ko[word], "string", word);
      assert.notEqual(translateLive(word), word, word);
    }
  } finally {
    setLang("en");
  }
});

// A group may read as Ready while five questions are not asked at all, which
// is the honest implementation and not a comfortable one -- so the page says
// what Ready means in the same breath as listing them. A manager who reads
// Ready as "this will recover" has been misled by this product.
test("the page says what Ready means beside what it does not check", () => {
  seed({ drReadinessExpanded: new Set(["pg1"]) });
  const html = drReadinessPage();
  assert.match(
    html,
    /<span>Ready means every check this product makes passes\. It does not mean this group will recover: these are not checked at all and are never counted as passing\.<\/span>/,
  );
  // And it reads in Korean, which is the language the operator on duty reads.
  const words =
    "Ready means every check this product makes passes. It does not mean this group will recover: these are not checked at all and are never counted as passing.";
  assert.equal(typeof ko[words], "string");
  setLang("ko");
  try {
    assert.notEqual(translateLive(words), words);
  } finally {
    setLang("en");
  }
});
