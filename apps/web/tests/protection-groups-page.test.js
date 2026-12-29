import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { ko } from "../src/i18n.js";

// The criteria profiles as /api/v1/criteria-profiles sends them, cut to the
// rows these tests read: the finance tiers with a figure the regulation gives,
// a public-sector tier whose recovery point the annex names without a number,
// and the customer's own policy, which has no tiers at all.
const profiles = () => [
  {
    id: "finance",
    version: 1,
    name: "Finance (전자금융감독규정)",
    document: "전자금융감독규정",
    severity: "requirement",
    rtoRequired: true,
    recoverySiteSource: { document: "전자금융감독규정", article: "제23조제8항" },
    tierSource: { document: "전자금융감독규정", article: "제23조제9항" },
    tiers: [
      {
        name: "core",
        label: "Core business function",
        forCoreBusiness: true,
        rto: {
          minutes: 180,
          maxMinutes: 180,
          text: "3시간 이내",
          source: { document: "전자금융감독규정", article: "제23조제9항" },
        },
        rpo: { text: "정한 바 없음", source: { document: "전자금융감독규정" } },
      },
      {
        name: "insurance-core",
        label: "Core business function of an insurance company",
        forCoreBusiness: true,
        rto: {
          minutes: 1440,
          maxMinutes: 1440,
          text: "24시간 이내",
          source: { document: "전자금융감독규정", article: "제23조제9항" },
        },
        rpo: { text: "정한 바 없음", source: { document: "전자금융감독규정" } },
      },
      {
        name: "other",
        label: "Other business",
        rto: {
          text: "업무별 복구목표시간",
          source: { document: "전자금융감독규정", article: "제23조제9항" },
        },
        rpo: { text: "정한 바 없음", source: { document: "전자금융감독규정" } },
      },
    ],
  },
  {
    id: "general",
    version: 1,
    name: "General recommended values (행정안전부고시)",
    document: "행정기관 및 공공기관 정보시스템 안정성 고시",
    severity: "suggestion",
    tierSource: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
    tiers: [
      {
        name: "a1",
        label: "A1",
        approach: "Active-Active",
        rto: {
          minutes: 60,
          maxMinutes: 60,
          text: "실시간~1시간 內",
          source: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
        },
        rpo: {
          minutes: 0,
          maxMinutes: 0,
          text: "0(실시간)",
          source: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
        },
      },
      {
        name: "a2",
        label: "A2",
        approach: "Active-Standby",
        rto: {
          minutes: 180,
          minMinutes: 180,
          maxMinutes: 720,
          text: "3~12시간 內",
          source: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
        },
        // 수 분: the annex names minutes without saying how many.
        rpo: {
          text: "수 분",
          source: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
        },
      },
    ],
  },
  { id: "custom", version: 1, name: "Customer policy", document: "The customer's own continuity policy", severity: "none", tiers: [] },
];

// A group as /api/v1/protection-groups sends it. Everything a person typed
// carries markup here, because a group is written down by people.
const group = (over = {}) => ({
  id: "pg1",
  name: "Core banking<b>",
  description: "the ledger <img src=x>",
  primarySiteId: "s1",
  recoverySiteId: "s2",
  profileId: "finance",
  profileVersion: 1,
  tier: "core",
  rtoMinutes: 180,
  rpoMinutes: 0,
  coreBusinessFunction: true,
  owner: { kind: "user", id: "u1" },
  declarers: [{ kind: "team", id: "t1" }],
  sources: [
    {
      id: "ps1",
      kind: "pgbackrest",
      nodeId: "n1",
      name: "ledger<b>",
      paths: ["/var/lib/postgresql<b>"],
      database: "ledger",
      retentionDays: 28,
      note: "nightly <img src=x>",
    },
  ],
  tags: { env: "prod" },
  createdAt: "2026-12-01T00:00:00Z",
  updatedAt: "2026-12-29T05:27:03Z",
  members: [{ nodeId: "n1", service: "postgresql.service<b>", startOrder: 1 }],
  hiddenMembers: 0,
  hiddenSources: 0,
  findings: [],
  profileKnown: true,
  profileLatestVersion: 1,
  ...over,
});

const fleetService = (over = {}) => ({
  nodeId: "n2",
  nodeName: "r1n11<b>",
  siteId: "s1",
  siteName: "Seoul DC-1",
  groupId: "",
  groupName: "",
  name: "mysqld.service<b>",
  kind: "unit",
  state: "active",
  statefulCandidate: "yes",
  statefulReason: "database-data-directory",
  database: "mysql",
  dataPaths: [{ path: "/var/lib/mysql<b>", signal: "database-data-directory" }],
  operatorDataPaths: [],
  operatorStateful: "",
  ...over,
});

// The kinds the source row offers, as [value, label]. The form holds several
// other selects, so this reads the kind one alone.
const kindOptions = (html) =>
  [
    .../<select data-source-kind>(.*?)<\/select>/s
      .exec(html)[1]
      .matchAll(/<option value="([^"]+)" ?(?:selected)?>([^<]+)<\/option>/g),
  ].map((m) => [m[1], m[2]]);

// Everything the page reads out of the console's state, so each test says
// only what it is about.
function seed(state, over = {}) {
  state.liveSites = [
    { id: "s1", name: "Seoul DC-1<b>", role: "primary", nodeIds: ["n1"] },
    { id: "s2", name: "Busan DR", role: "recovery", nodeIds: [] },
  ];
  state.liveResources = [
    { id: "n1", name: "r1n10<b>", type: "node" },
    { id: "n2", name: "r1n11<b>", type: "node" },
  ];
  state.liveUsers = [{ id: "u1", username: "jiwon", displayName: "Jiwon Park" }];
  state.liveTeams = [{ id: "t1", name: "Platform" }];
  state.liveCriteriaProfiles = profiles();
  state.liveProtectionGroups = [group()];
  state.liveUnprotectedServices = { items: [], total: 0, unknownNodes: 0 };
  Object.assign(state, over);
}

// Stands in for the dialog the payload builders read, with only the fields a
// test is about; anything else reads as an empty control.
function stubForm(fields) {
  globalThis.document = {
    querySelector: (selector) =>
      fields[selector] ?? { value: "", selectedOptions: [], checked: false },
    querySelectorAll: () => [],
  };
}

function clear(state) {
  state.liveSites = [];
  state.liveResources = [];
  state.liveUsers = [];
  state.liveTeams = [];
  state.liveCriteriaProfiles = [];
  state.liveProtectionGroups = [];
  state.liveUnprotectedServices = { items: [], total: 0, unknownNodes: 0 };
}

test("the list names each group's sites, standard, tier, targets, members and actions, escaped", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state);
  try {
    const html = protectionGroupsPage();
    assert.match(html, /Core banking&lt;b&gt;/);
    assert.match(html, /the ledger &lt;img src=x&gt;/);
    // Where it runs and where it comes back, by site name rather than by id.
    assert.match(html, /Seoul DC-1&lt;b&gt;/);
    assert.match(html, /Busan DR/);
    // The standard and the tier it follows, in the words the API gives them.
    assert.match(html, /Finance \(전자금융감독규정\)/);
    assert.match(html, /Core business function/);
    // 180 minutes is three hours, and a recovery point of 0 is a real answer.
    assert.match(html, /3 hours/);
    assert.match(html, /0 minutes/);
    assert.doesNotMatch(html, /Not set/);
    assert.match(
      html,
      /data-action="delete-protection-group" data-target-name="Core banking&lt;b&gt;" data-group-id="pg1"/,
    );
    assert.match(html, /data-action="edit-protection-group" data-group-id="pg1"/);
    assert.doesNotMatch(html, /<img|<b>/);
    assert.doesNotMatch(html, /undefined/);
  } finally {
    clear(state);
  }
});

test("a console with no protection groups says so rather than drawing an empty table", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, { liveProtectionGroups: [] });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /<div class="empty">No protection groups<\/div>/);
    assert.match(html, /data-action="create-protection-group"/);
  } finally {
    clear(state);
  }
});

// A target with no number is not a target of zero, and zero is not a target
// nobody set: an RPO of 0 is continuous replication.
test("a target of zero reads as zero and a target nobody set reads as not set", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveProtectionGroups: [group({ id: "pg1", rtoMinutes: null, rpoMinutes: 0 })],
  });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /<span>Not set<\/span>/);
    assert.match(html, /0 minutes/);
    assert.equal(html.match(/<span>Not set<\/span>/g).length, 1);
  } finally {
    clear(state);
  }
});

// A finding is the console's own sentence, built from the code and the figures
// beside it. The citation is shown as the document writes it.
test("a requirement reads as a breach and quotes its article", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveProtectionGroups: [
      group({
        rtoMinutes: 1440,
        findings: [
          {
            code: "rto_over_limit",
            severity: "requirement",
            field: "rto",
            message: "a recovery time of 24h is looser than the 3h that 제23조제9항 gives (3시간 이내)",
            limitMinutes: 180,
            source: { document: "전자금융감독규정", article: "제23조제9항" },
          },
        ],
      }),
    ],
  });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /<span>Does not meet a requirement<\/span>/);
    assert.match(html, /<span>The recovery time is longer than this standard allows<\/span>/);
    // The limit the article gives, beside the sentence.
    assert.match(html, /<span>Limit<\/span> <span class="mono">3 hours<\/span>/);
    assert.match(html, /<span class="mono" data-i18n-skip>제23조제9항<\/span>/);
    assert.match(html, /data-i18n-skip>전자금융감독규정</);
    // The server's English sentence is not shown: it cannot be translated.
    assert.doesNotMatch(html, /is looser than/);
    assert.doesNotMatch(html, /<span>Differs from the chosen tier<\/span>/);
  } finally {
    clear(state);
  }
});

test("a suggestion reads as a difference from the chosen tier, not as a breach", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveProtectionGroups: [
      group({
        rpoMinutes: null,
        findings: [
          {
            code: "rpo_required",
            severity: "suggestion",
            field: "rpo",
            message: "this group has no recovery point objective",
            source: { document: "행정기관 및 공공기관 정보시스템 안정성 고시", article: "별표 10" },
          },
        ],
      }),
    ],
  });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /<span>Differs from the chosen tier<\/span>/);
    assert.match(html, /<span>No recovery point is set<\/span>/);
    assert.doesNotMatch(html, /<span>Does not meet a requirement<\/span>/);
    // Toned apart, not only worded apart.
    assert.match(html, /class="finding warn"/);
    assert.doesNotMatch(html, /class="finding critical"/);
  } finally {
    clear(state);
  }
});

test("a group pinned to a standard this server no longer defines says nothing is judged", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveProtectionGroups: [
      group({ profileKnown: false, profileVersion: 9, profileLatestVersion: 1, findings: [] }),
      group({ id: "pg2", name: "Billing" }),
    ],
  });
  try {
    const html = protectionGroupsPage();
    assert.match(
      html,
      /<span>This group follows a version of its standard this server no longer defines, so nothing is judged\.<\/span>/,
    );
    // Only the group it is about says it.
    assert.equal(html.match(/so nothing is judged/g).length, 1);
  } finally {
    clear(state);
  }
});

// A filtered list with nothing beside it reads as the whole of what the group
// protects, which is the wrong thing to believe before a recovery.
test("a group holding services and sources the reader cannot see says how many", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveProtectionGroups: [
      group({ hiddenMembers: 2, hiddenSources: 1 }),
      group({ id: "pg2", name: "Billing", hiddenMembers: 0, hiddenSources: 0 }),
    ],
  });
  try {
    const html = protectionGroupsPage();
    assert.match(
      html,
      /<span>Services outside your scope<\/span> <span class="mono" data-i18n-skip>2<\/span>/,
    );
    assert.match(
      html,
      /<span>Protection sources outside your scope<\/span> <span class="mono" data-i18n-skip>1<\/span>/,
    );
    // A group with nothing hidden says nothing.
    assert.equal(html.match(/Services outside your scope/g).length, 1);
    assert.equal(html.match(/Protection sources outside your scope/g).length, 1);
  } finally {
    clear(state);
  }
});

// The first thing a customer has to see: data nothing is protecting.
test("the unprotected card lists what holds data and is in no group, escaped", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveUnprotectedServices: { items: [fleetService()], total: 1, unknownNodes: 0 },
  });
  try {
    const html = protectionGroupsPage();
    assert.match(html, /Services holding data in no protection group/);
    assert.match(html, /mysqld.service&lt;b&gt;/);
    assert.match(html, /r1n11&lt;b&gt;/);
    assert.match(html, /\/var\/lib\/mysql&lt;b&gt;/);
    assert.match(html, /data-action="protect-service" data-node-id="n2"/);
    assert.doesNotMatch(html, /<img|<b>/);
  } finally {
    clear(state);
  }
});

test("the unprotected card says plainly when it is empty and when it is partial", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state);
  try {
    assert.match(
      protectionGroupsPage(),
      /<div class="empty">Every service that holds data is in a group<\/div>/,
    );
    state.liveUnprotectedServices = { items: [fleetService()], total: 1, unknownNodes: 2 };
    const partial = protectionGroupsPage();
    assert.match(
      partial,
      /<span>Some nodes could not answer, so services they hold may be missing from this list\.<\/span>/,
    );
    assert.match(partial, /<span class="mono" data-i18n-skip>2<\/span>/);
  } finally {
    clear(state);
  }
});

test("the form offers exactly the standards and the tiers the API defines", async () => {
  const { protectionGroupFields, state } = await loadApp(["protectionGroupFields", "state"]);
  seed(state);
  try {
    const html = protectionGroupFields(group());
    const standards = html.match(/<select id="pg-profile".*?<\/select>/)[0];
    assert.deepEqual(
      [...standards.matchAll(/value="([\w-]+)"/g)].map((m) => m[1]),
      ["finance", "general", "custom"],
    );
    assert.match(standards, /value="finance" data-version="1" data-latest="1" selected>/);
    const tiers = html.match(/<select id="pg-tier".*?<\/select>/)[0];
    assert.deepEqual(
      [...tiers.matchAll(/value="([\w-]*)"/g)].map((m) => m[1]),
      ["core", "insurance-core", "other"],
    );
    assert.match(tiers, /value="core" selected>/);
  } finally {
    clear(state);
  }
});

// Choosing a tier is choosing its figures, so the form fills them in and says
// which article each came from.
test("a tier fills the targets with its own figures and names the article", async () => {
  const { protectionTierFill, protectionGroupFields, state } = await loadApp([
    "protectionTierFill",
    "protectionGroupFields",
    "state",
  ]);
  seed(state);
  try {
    assert.deepEqual(protectionTierFill(profiles(), "finance", 1, "core"), {
      rtoMinutes: 180,
      rpoMinutes: null,
      rtoText: "3시간 이내",
      rpoText: "정한 바 없음",
      rtoArticle: "제23조제9항",
      rpoArticle: "",
    });
    assert.deepEqual(protectionTierFill(profiles(), "general", 1, "a1"), {
      rtoMinutes: 60,
      rpoMinutes: 0,
      rtoText: "실시간~1시간 內",
      rpoText: "0(실시간)",
      rtoArticle: "별표 10",
      rpoArticle: "별표 10",
    });
    // A tier the profile does not define fills nothing in.
    assert.equal(protectionTierFill(profiles(), "custom", 1, ""), null);

    const html = protectionGroupFields(group());
    assert.match(html, /<input id="pg-rto" type="number"[^>]*value="180"/);
    assert.match(html, /<span class="mono" data-i18n-skip>3시간 이내<\/span>/);
    assert.match(html, /<span class="mono" data-i18n-skip>제23조제9항<\/span>/);
  } finally {
    clear(state);
  }
});

// 수 분: the annex asks for a recovery point without naming one, so the field
// stays empty and the form says whose decision it is.
test("a tier whose source names no number leaves the field empty and says so", async () => {
  const { protectionGroupFields, state } = await loadApp(["protectionGroupFields", "state"]);
  seed(state);
  try {
    const html = protectionGroupFields(
      group({ profileId: "general", tier: "a2", rtoMinutes: 180, rpoMinutes: null }),
    );
    assert.match(html, /<input id="pg-rpo" type="number"[^>]*value=""/);
    assert.match(
      html,
      /<span>This standard names no number here, so this one is yours to choose\.<\/span>/,
    );
  } finally {
    clear(state);
  }
});

// A second version of one standard, as a later edition of a document gives it:
// the same tier, a tighter figure, a different article.
const twoVersions = () => {
  const [finance] = profiles();
  return [
    finance,
    {
      ...finance,
      version: 2,
      tiers: [
        {
          name: "core",
          label: "Core business function",
          forCoreBusiness: true,
          rto: {
            minutes: 120,
            maxMinutes: 120,
            text: "2시간 이내",
            source: { document: "전자금융감독규정", article: "제23조제9항의2" },
          },
          rpo: { text: "정한 바 없음", source: { document: "전자금융감독규정" } },
        },
      ],
    },
  ];
};

// A group is read against the version it pinned for the rest of its life, so
// an edit about anything else must not move it to a newer one.
test("an edit of a group pinned to an older version posts that version", async () => {
  const { protectionGroupFields, protectionGroupPayload, state } = await loadApp([
    "protectionGroupFields",
    "protectionGroupPayload",
    "state",
  ]);
  seed(state, { liveCriteriaProfiles: twoVersions() });
  const pinned = group({ profileVersion: 1, profileLatestVersion: 2 });
  try {
    const html = protectionGroupFields(pinned);
    // The option for the group's own standard carries the version it pinned
    // and, apart from it, the newest there is.
    assert.match(html, /value="finance" data-version="1" data-latest="2" selected>/);
    // The figures shown are the pinned version's, not the newest version's.
    assert.match(html, /<span class="mono" data-i18n-skip>3시간 이내<\/span>/);
    assert.doesNotMatch(html, /2시간 이내/);
    // And the form says the group is behind, with one control that moves it.
    assert.match(
      html,
      /<span>This group follows an older version of this standard, and its figures are read against that version\.<\/span>/,
    );
    assert.match(
      html,
      /<input id="pg-profile-move" type="checkbox" > <span>Move this group to the newest version of this standard<\/span>/,
    );

    const option = { value: "finance", dataset: { version: "1", latest: "2" } };
    stubForm({
      "#pg-profile": { value: "finance", selectedOptions: [option] },
      "#pg-profile-move": { checked: false },
    });
    assert.equal(protectionGroupPayload(pinned).profileVersion, 1);
    // The version the form opened on goes back, so a save over somebody
    // else's is refused.
    const opened = { ...pinned, updatedAt: "2026-12-30T01:02:03.000004Z" };
    assert.equal(protectionGroupPayload(opened).updatedAt, opened.updatedAt);
    // Ticking the box is what moves it, and nothing else does.
    stubForm({
      "#pg-profile": { value: "finance", selectedOptions: [option] },
      "#pg-profile-move": { checked: true },
    });
    assert.equal(protectionGroupPayload(pinned).profileVersion, 2);
  } finally {
    delete globalThis.document;
    clear(state);
  }
});

// A group pinned to a version that is gone cannot be saved against it, so the
// form opens with the move ticked rather than refusing on submit.
test("a group pinned to a version this server lost opens with the move ticked", async () => {
  const { protectionGroupFields, state } = await loadApp(["protectionGroupFields", "state"]);
  seed(state, { liveCriteriaProfiles: twoVersions() });
  try {
    const html = protectionGroupFields(
      group({ profileKnown: false, profileVersion: 9, profileLatestVersion: 2 }),
    );
    assert.match(html, /<input id="pg-profile-move" type="checkbox" checked>/);
    assert.match(html, /so nothing is judged\./);
  } finally {
    clear(state);
  }
});

// The server answers one page of services. On this list the number left out
// is the news: it is read to find out what nothing protects.
test("the unprotected card says how many it is leaving out", async () => {
  const { protectionGroupsPage, state } = await loadApp(["protectionGroupsPage", "state"]);
  seed(state, {
    liveUnprotectedServices: { items: [fleetService()], total: 300, unknownNodes: 0 },
  });
  try {
    const html = protectionGroupsPage();
    assert.match(
      html,
      /<span>More services hold data and are in no group than this table lists\.<\/span>/,
    );
    assert.match(html, /<span class="mono">Showing 1 of 300<\/span>/);
    // A list the server sent whole says nothing of the sort.
    state.liveUnprotectedServices = { items: [fleetService()], total: 1, unknownNodes: 0 };
    assert.doesNotMatch(protectionGroupsPage(), /than this table lists/);
  } finally {
    clear(state);
  }
});

// The server stores a group as it is sent, so whatever the form drops is lost.
test("editing a group keeps its tags and the services this page cannot name", async () => {
  const { protectionGroupFields, protectionGroupPayload, state } = await loadApp([
    "protectionGroupFields",
    "protectionGroupPayload",
    "state",
  ]);
  seed(state);
  const edited = group({ hiddenMembers: 4 });
  try {
    const html = protectionGroupFields(edited);
    // The form says what saving will do with what it could not list.
    assert.match(
      html,
      /<div class="field-hint">Services outside your scope stay in this group when it is saved\.<\/div>/,
    );
    stubForm({});
    const payload = protectionGroupPayload(edited);
    assert.deepEqual(payload.tags, { env: "prod" });
    assert.equal(payload.id, "pg1");
  } finally {
    delete globalThis.document;
    clear(state);
  }
});

// The services a group may take are the ones that hold data, each row saying
// which node runs it, with an order a recovery would start it in.
test("the form picks members from the services that hold data, with a start order each", async () => {
  const { protectionGroupFields, state } = await loadApp(["protectionGroupFields", "state"]);
  seed(state, {
    liveUnprotectedServices: { items: [fleetService()], total: 1, unknownNodes: 0 },
  });
  try {
    const html = protectionGroupFields(group());
    assert.match(html, /data-picker="pg-members"/);
    // The service the group already holds is ticked, by node and service name.
    assert.match(html, /value="n1\|postgresql.service&lt;b&gt;" checked/);
    assert.match(html, /value="n2\|mysqld.service&lt;b&gt;" /);
    assert.match(html, /data-picker-order[^>]*value="1"/);
    assert.doesNotMatch(html, /<img|<b>/);
  } finally {
    clear(state);
  }
});

// What protects the data is a list of rows an operator adds to, not a
// free-text box: each row names a node, a kind and what it covers.
test("the form builds one row per protection source and offers a button for another", async () => {
  const { protectionGroupFields, state } = await loadApp(["protectionGroupFields", "state"]);
  seed(state);
  try {
    const html = protectionGroupFields(group());
    assert.equal(html.match(/data-protection-source\b/g).length, 1);
    assert.match(html, /data-add-protection-source/);
    assert.match(html, /data-source-name value="ledger&lt;b&gt;"/);
    assert.match(html, /data-source-paths value="\/var\/lib\/postgresql&lt;b&gt;"/);
    assert.match(html, /data-source-retention[^>]*value="28"/);
    assert.match(html, /value="pgbackrest" selected/);
    assert.doesNotMatch(html, /<img|<b>/);
    // The kinds the server stores, in the order it offers them. One kind
    // covers each pair of forks, so the row names both tools: an operator
    // should not have to know which fork answers to the other one's name.
    assert.deepEqual(kindOptions(html), [
      ["postgresql-replication", "PostgreSQL replication"],
      ["mysql-replication", "MySQL or MariaDB replication"],
      ["pgbackrest", "pgBackRest"],
      ["xtrabackup", "XtraBackup or mariabackup"],
      ["restic", "restic"],
      ["result-file", "Result file"],
      ["other", "Outside KloudView"],
    ]);
    // A source the operator already declared keeps its kind, rather than
    // reading back as whichever kind happens to be first in the list.
    assert.match(
      protectionGroupFields(group({ sources: [{ id: "src1", kind: "mysql-replication", name: "ledger" }] })),
      /value="mysql-replication" selected/,
    );
    // A group with no source at all still opens with one empty row to fill in.
    assert.equal(
      protectionGroupFields(group({ sources: [] })).match(/data-protection-source\b/g).length,
      1,
    );
  } finally {
    clear(state);
  }
});

// As on the sites page: the words the page renders have to be the words the
// dictionary holds.
test("the words this adds render in Korean exactly as they are written", async () => {
  const { protectionGroupFields, protectionGroupsPage, setLang, state, translateLive } =
    await loadApp([
      "protectionGroupFields",
      "protectionGroupsPage",
      "setLang",
      "state",
      "translateLive",
    ]);
  seed(state, {
    liveProtectionGroups: [
      group({
        hiddenMembers: 3,
        hiddenSources: 1,
        rtoMinutes: null,
        findings: [
          {
            code: "rto_required",
            severity: "requirement",
            field: "rto",
            message: "this group has no recovery time objective",
            source: { document: "전자금융감독규정", article: "제23조제9항" },
          },
        ],
      }),
    ],
    liveUnprotectedServices: { items: [fleetService()], total: 1, unknownNodes: 2 },
  });
  setLang("ko");
  try {
    const rendered = [
      ...protectionGroupsPage().matchAll(/<span>([^<]+)<\/span>/g),
      ...protectionGroupFields(group({ hiddenMembers: 3 })).matchAll(
        /<div class="field-hint">([^<]+)<\/div>/g,
      ),
    ].map((m) => m[1]);
    for (const words of [
      "Does not meet a requirement",
      "No recovery time is set",
      "Services outside your scope",
      "Protection sources outside your scope",
      "Not set",
      "Some nodes could not answer, so services they hold may be missing from this list.",
      "Services outside your scope stay in this group when it is saved.",
    ]) {
      assert.ok(rendered.includes(words), `${words} is not rendered as written`);
      assert.notEqual(translateLive(words), words, words);
    }
    // A duration carries a number, so it is translated by pattern.
    assert.equal(translateLive("3 hours"), "3시간");
    assert.equal(translateLive("5 minutes"), "5분");
    assert.equal(translateLive("1 day"), "1일");
    assert.equal(translateLive("0 minutes"), "0분");
  } finally {
    setLang("en");
    clear(state);
  }
});

test("every word the protection groups page adds has Korean", () => {
  const strings = [
    "Protection groups",
    "Protection group",
    "Say which services fail over together, how fast they must come back, and what protects their data",
    "+ Add protection group",
    "Add protection group",
    "Create protection group",
    "Edit protection group",
    "Delete protection group",
    "No protection groups",
    "This removes the protection group. The services it held are released and belong to no group until one is assigned.",
    // Column labels the sortable header writes.
    "Group",
    "Sites",
    "Standard and tier",
    "Recovery time",
    "Recovery point",
    "Services",
    "What it does not meet",
    "Updated",
    "Actions",
    // What a cell says.
    "Not set",
    "Not chosen yet",
    "Services outside your scope",
    "Protection sources outside your scope",
    "This group follows a version of its standard this server no longer defines, so nothing is judged.",
    "Does not meet a requirement",
    "Differs from the chosen tier",
    "Limit",
    "No recovery time is set",
    "No recovery point is set",
    "The recovery time is longer than this standard allows",
    "The recovery point is longer than this standard allows",
    "No recovery site is chosen",
    "No tier of this standard is chosen",
    "The core business marking and the tier do not agree",
    "This group does not meet something its standard asks for",
    "Nothing to answer for",
    // The services nothing protects.
    "Services holding data in no protection group",
    "Every service that holds data is in a group",
    "Some nodes could not answer, so services they hold may be missing from this list.",
    "Nodes that could not answer",
    "Node",
    "Service",
    "What holds data",
    "Put in a group",
    "Database",
    "PROTECTION GROUP",
    "No protection group exists yet. Create one and name this service in it.",
    "The service joins in the first start order. Edit the group to say when it starts.",
    // The form.
    "PRIMARY SITE",
    "RECOVERY SITE",
    "STANDARD",
    "TIER",
    "RECOVERY TIME",
    "RECOVERY POINT",
    "CORE BUSINESS FUNCTION",
    "OWNER",
    "WHO MAY DECLARE A DISASTER",
    "SERVICES",
    "PROTECTION SOURCES",
    "COVERED PATHS",
    "DATABASE",
    "RETENTION DAYS",
    "NOTE",
    "KIND",
    "NODE",
    "SOURCE NAME",
    "+ Add protection source",
    "Remove",
    "This group carries a core business function",
    "How long these services may be down before they are back, in minutes.",
    "How much recent data a recovery may lose, in minutes.",
    "This standard names no number here, so this one is yours to choose.",
    "Services outside your scope stay in this group when it is saved.",
    "Services with the same number start together, lowest first.",
    "A service belongs to one protection group. Naming one that another group holds is refused, and the refusal names that group.",
    "Comma-separated absolute paths, such as /var/lib/postgresql.",
    "Something that protects this group's data outside KloudView is recorded here too, so the cover is written down in full.",
    "Choosing a tier fills in the figures that tier's standard gives.",
    "No standard could be read, so saving this group will be refused.",
    "More services hold data and are in no group than this table lists.",
    "This group follows an older version of this standard, and its figures are read against that version.",
    "Move this group to the newest version of this standard",
    "No service that holds data is free to join a group",
    "Filter by service or node…",
    "Start order",
    "No tier",
    // What protects the data, as the server names each kind. The two kinds
    // that cover a pair of forks name both tools, so both rows are words and
    // both need Korean.
    "PostgreSQL replication",
    "MySQL or MariaDB replication",
    "XtraBackup or mariabackup",
    "Result file",
    "Outside KloudView",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});
