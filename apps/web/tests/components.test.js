import assert from "node:assert/strict";
import test from "node:test";

import { readFileSync } from "node:fs";

import { auditEventsQuery, auditFilterBar, card, checkPicker, kpi, pageHead, pager, pickerRowShown, renderShell } from "../src/components.js";

const shellState = {
  mobileSidebarOpen: false,
  page: "resources",
  query: "node",
  // The box shows what is being typed, so that is the field that has to be
  // escaped on the way back out.
  searchDraft: `"><script>alert(1)</script>`,
  scopePath: "production",
  sidebarCollapsed: false,
  subject: "admin",
};

test("renderShell marks the active page and escapes search input", () => {
  const html = renderShell("<p>content</p>", shellState, [
    { label: "Infrastructure" },
    { page: "resources", icon: "infra", name: "Resources" },
    { page: "utilization", icon: "activity", name: "Utilization" },
  ]);
  assert.match(html, /class="nav-item active" data-page="resources"/);
  assert.match(html, /data-page="utilization"/);
  assert.match(html, /&lt;script&gt;alert\(1\)&lt;\/script&gt;/);
  assert.doesNotMatch(html, /<script>alert\(1\)<\/script>/);
});

test("renderShell marks the section a detail view belongs to, however it was reached", () => {
  const sections = [
    { page: "overview", icon: "overview", name: "Dashboard" },
    { page: "incidents", icon: "incidents", name: "Incidents" },
    { page: "infrastructure", icon: "inventory", name: "Resources" },
    { page: "fleet", icon: "fleet", name: "Agents" },
  ];
  const active = (route) =>
    [...renderShell("", { ...shellState, ...route }, sections).matchAll(
      /class="nav-item active" data-page="([^"]+)"/g,
    )].map((match) => match[1]);
  // A reload of /resources/{id} starts from the dashboard's page key.
  assert.deepEqual(active({ page: "overview", selectedResourceId: "r1" }), ["infrastructure"]);
  assert.deepEqual(active({ page: "overview", selectedAgentId: "a1" }), ["fleet"]);
  assert.deepEqual(active({ page: "infrastructure", selectedIncidentId: "i1" }), ["incidents"]);
  assert.deepEqual(active({ page: "overview" }), ["overview"]);
});

test("shared components preserve content slots", () => {
  assert.match(pageHead("Title", "Subtitle", "Action"), /Title.*Subtitle.*Action/);
  assert.match(kpi("CPU", "42%", "Average", "info"), /CPU.*42%.*Average/);
  assert.match(card("Health", "Body", "Tools", "wide"), /Health.*Tools.*Body/);
});

test("checkPicker lists ticked rows first, chips only kinds present, and escapes", () => {
  const html = checkPicker(
    "incident-resources",
    [
      { value: "r1", title: "r1n10", sub: "Node · r1n10", kind: "node", checked: false },
      { value: "c1", title: "<b>web</b>", sub: "Container", kind: "container", checked: true },
      { value: "n2", title: "r1n11", kind: "node" },
    ],
    [
      ["node", "Node"],
      ["vm", "VM"],
      ["container", "Container"],
    ],
  );
  assert.ok(html.indexOf('value="c1"') < html.indexOf('value="r1"'));
  assert.match(html, /data-picker-kind="node">Node 2</);
  assert.match(html, /data-picker-kind="container">Container 1</);
  assert.doesNotMatch(html, /data-picker-kind="vm"/);
  assert.match(html, /All 3/);
  assert.match(html, /value="c1" checked/);
  assert.doesNotMatch(html, /<b>web<\/b>/);
  assert.match(html, /data-text="r1n10"/);
});

test("checkPicker without items says why, and one kind needs no chips", () => {
  assert.match(checkPicker("x", [], [], { empty: "No open alerts" }), /No open alerts/);
  const single = checkPicker("x", [{ value: "a", title: "a", kind: "node" }], [["node", "Node"]]);
  assert.doesNotMatch(single, /data-picker-kind/);
  assert.match(single, /data-picker-only/);
});

test("checkPicker chip labels and count all have a Korean form", async () => {
  const { setLang, translateLive } = await import("../src/i18n.js");
  const kinds = [
    ["node", "Node"],
    ["hypervisor", "Hypervisor"],
    ["vm", "VM"],
    ["container", "Container"],
    ["process", "Process"],
    ["gone", "Gone"],
    ["firing", "Firing"],
    ["acknowledged", "Acknowledged"],
    ["silenced", "Silenced"],
    ["resolved", "Resolved"],
  ];
  const html = checkPicker(
    "x",
    kinds.map(([kind]) => ({ value: kind, title: kind, kind })),
    kinds,
  );
  const labels = [...html.matchAll(/<button type="button" class="filter-chip[^"]*"[^>]*>([^<]*)<\/button>/g)]
    .map((m) => m[1])
    // VM reads the same in Korean.
    .filter((label) => !label.startsWith("VM "));
  assert.equal(labels.length, kinds.length + 1);
  setLang("ko");
  try {
    for (const label of [...labels, "3 shown · 1 selected"])
      assert.notEqual(translateLive(label), label, label);
  } finally {
    setLang("en");
  }
});

test("pager jumps to the first, previous, next, and last page of a long list", () => {
  const html = pager("resources", 50, 7045);
  const targets = Object.fromEntries(
    [...html.matchAll(/data-page-to="(\d+)" aria-label="([^"]+)"[^>]*?( disabled)?>/g)].map(
      (m) => [m[2], [Number(m[1]), !!m[3]]],
    ),
  );
  assert.deepEqual(targets, {
    "First page": [0, false],
    "Previous page": [25, false],
    "Next page": [75, false],
    "Last page": [7025, false],
  });
  assert.match(html, /value="3" data-pager-input="resources" data-total="7045"/);
  assert.match(html, /\/ 282</);
  assert.match(html, />51–75 of 7045</);
  // One field and four steps, however many pages there are.
  assert.equal(html.match(/<button/g).length, 4);
});

test("pager disables the steps that would leave the list", () => {
  const first = pager("alerts", 0, 30);
  assert.match(first, /aria-label="First page" title="First page" disabled/);
  assert.match(first, /aria-label="Previous page" title="Previous page" disabled/);
  assert.doesNotMatch(first, /aria-label="Next page" title="Next page" disabled/);
  const last = pager("alerts", 25, 30);
  assert.match(last, /aria-label="Next page" title="Next page" disabled/);
  assert.match(last, /aria-label="Last page" title="Last page" disabled/);
});

test("the audit filter bar starts on people and says so in Korean", async () => {
  const html = auditFilterBar("people", "");
  const active = [...html.matchAll(/class="filter-chip active" data-([a-z-]+)="([^"]*)">([^<]*)</g)].map((m) => `${m[1]}=${m[2]}:${m[3]}`);
  assert.deepEqual(active, ["audit-actor=people:People", "audit-action=:Any action"]);
  assert.match(auditFilterBar("agent", "DELETE"), /class="filter-chip active" data-audit-actor="agent"/);
  assert.match(auditFilterBar("agent", "DELETE"), /class="filter-chip active" data-audit-action="DELETE"/);

  const { setLang, translateLive } = await import("../src/i18n.js");
  const labels = [...html.matchAll(/<button[^>]*>([^<]*)<\/button>/g)]
    .map((m) => m[1])
    // HTTP methods read the same in Korean.
    .filter((label) => !/^(POST|PUT|DELETE)$/.test(label));
  setLang("ko");
  try {
    for (const label of [...labels, "No events match this filter"])
      assert.notEqual(translateLive(label), label, label);
  } finally {
    setLang("en");
  }
});

// "Selected" is for reviewing what is ticked, so a search or kind chip left
// set from before must not hide a tick: the picker said 0 with items ticked.
test("the picker's Selected chip shows every ticked row and nothing else", () => {
  const rows = [
    { kind: "node", text: "web-01", checked: true },
    { kind: "vm", text: "db-01", checked: true },
    { kind: "node", text: "web-02", checked: false },
  ];
  const shown = (filters) => rows.filter((row) => pickerRowShown(row, filters)).map((row) => row.text);
  assert.deepEqual(shown({ onlyPicked: true, kind: "node", query: "nothing-matches" }), ["web-01", "db-01"]);
  assert.deepEqual(shown({ kind: "node", query: "web" }), ["web-01", "web-02"]);
  assert.deepEqual(shown({ query: "02" }), ["web-02"]);
});

// The audit page fetches what the lit chips say. Each chip's value is what the
// page sends, and no other path into the page builds its own query: the
// periodic refresh once fetched the unfiltered log and wrote it over the
// People view.
test("each audit chip asks the server for what it names", () => {
  const html = auditFilterBar("people", "");
  const chips = Object.fromEntries(
    [...html.matchAll(/data-audit-actor="([^"]*)">([^<]*)</g)].map((m) => [m[2], m[1]]),
  );
  const sent = (actor, action = "") =>
    Object.fromEntries(new URL(auditEventsQuery({ offset: 25, actor, action }), "http://x").searchParams);
  assert.deepEqual(sent(chips.People), { limit: "25", offset: "25", actor: "people" });
  assert.deepEqual(sent(chips.Agents), { limit: "25", offset: "25", actor: "agent" });
  assert.deepEqual(sent(chips.Everyone), { limit: "25", offset: "25" });
  assert.deepEqual(sent(chips.People, "DELETE"), { limit: "25", offset: "25", actor: "people", action: "DELETE" });

  const app = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
  assert.doesNotMatch(app, /audit-events/, "fetch the audit log through auditEventsQuery");
});

// A session that ended is learnt from the reads failing. The permission
// question is a POST, audited when refused, so it waits for the reads.
test("the refresh asks about permissions only after its reads are answered", () => {
  const app = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
  const refresh = app.slice(app.indexOf("async function refresh()"));
  const reads = refresh.slice(refresh.indexOf("await Promise.all(["), refresh.indexOf("]);"));
  assert.doesNotMatch(reads, /permissionDecisions\(/);
  assert.match(refresh.slice(refresh.indexOf("]);")), /await permissionDecisions\(\)/);
});
