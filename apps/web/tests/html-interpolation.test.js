import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { readSources, scan, templates } from "./html-scan.js";
import { setLang, translateLive } from "../src/i18n.js";

// Ids, statuses and names come from agents and API clients, so any of them
// can carry a quote that closes the attribute it is written into.
test("every value the console writes into HTML is escaped or provably safe", () => {
  const hits = scan();
  assert.equal(hits.length, 0, `interpolate these through escapeHTML:\n${hits.join("\n")}`);
});

const scanOne = (code) => scan({ "app.js": code }).map((hit) => hit.replace(/^app\.js:\d+: /, ""));

test("the scan finds a record's field written raw, however it gets there", () => {
  assert.deepEqual(scanOne('const row = (r) => `<td class="mono">${r.agentId || "—"}</td>`;'), ["r.agentId"]);
  assert.deepEqual(scanOne("function row(r) { const id = r.id; return `<tr data-id=\"${id}\">`; }"), ["r.id"]);
  assert.deepEqual(
    scanOne("function cell(text) { return `<td>${text}</td>`; }\nconst a = cell(r.name);\nconst b = cell(\"fixed\");"),
    ["r.name"],
  );
  assert.deepEqual(scanOne("const tags = r.tags;\nconst list = `<ul>${tags.map((x) => `<li>${x}</li>`).join(\"\")}</ul>`;"), ["r.tags"]);
  assert.deepEqual(scanOne("const s = `<b>${t(r.status)}</b>`;"), ["r.status"]);
});

test("the scan passes escaped values, numbers, fixed text and fixed maps", () => {
  assert.deepEqual(
    scanOne(
      [
        "const TONES = { ok: \"ok\" };",
        "const label = (s) => ({ ok: \"Healthy\" })[s] || \"Unknown\";",
        "function row(r, items) {",
        "  const count = items.length;",
        "  return `<tr data-id=\"${escapeHTML(r.id)}\" class=\"${TONES[r.health]}\"><td>${count} of ${r.total * 1}</td>` +",
        "    `<td>${t(\"Name\")}</td><td>${label(r.status)}</td><td>${formatDateTime(r.updatedAt)}</td><td>${r.cpu.toFixed(1)}</td></tr>`;",
        "}",
      ].join("\n"),
    ),
    [],
  );
});

test("a selector built from a value escapes it with CSS.escape", () => {
  const raw = [];
  for (const [file, src] of Object.entries(readSources())) {
    for (const tpl of templates(src)) {
      tpl.exprs.forEach((x, i) => {
        if (/\[[\w-]+=["']$/.test(tpl.quasis[i]) && !/^CSS\.escape\(/.test(x.text)) raw.push(`${file}: ${x.text}`);
      });
    }
  }
  assert.deepEqual(raw, []);
});

// Every attribute of every tag, read the way a browser tokenises a tag.
function attributesOf(html) {
  const out = [];
  for (const [, body] of html.matchAll(/<[a-zA-Z][\w-]*((?:[^>"']|"[^"]*"|'[^']*')*)>/g)) {
    for (const [, name, , value = ""] of body.matchAll(/([^\s"'=<>/]+)(\s*=\s*"([^"]*)"|\s*=\s*'[^']*'|\s*=\s*[^\s"'>]+)?/g)) {
      out.push({ name, value });
    }
  }
  return out;
}

const decode = (value) =>
  value.replaceAll("&quot;", '"').replaceAll("&#39;", "'").replaceAll("&lt;", "<").replaceAll("&gt;", ">").replaceAll("&amp;", "&");

test("a resource id that closes its attribute stays inside it in the resources table", async () => {
  const { liveResourceTable, state } = await loadApp(["liveResourceTable", "state"]);
  state.liveOverview = { cells: [] };
  const id = 'x" onmouseover="alert(1)';
  const html = liveResourceTable(
    [{ id, name: "web-01", type: "vm", agentId: 'agent" onfocus="alert(2)', health: 'healthy" onclick="alert(3)' }],
    "resources",
    true,
  );
  const attributes = attributesOf(html);
  assert.deepEqual(attributes.filter((a) => /^on/i.test(a.name)), []);
  // The row and its buttons carry the id whole, so a click reads it back.
  for (const name of ["data-live-resource", "data-resource-id", "data-resource-pick"]) {
    const carried = attributes.filter((a) => a.name === name);
    assert.ok(carried.length, `the row writes ${name}`);
    for (const a of carried) assert.equal(decode(a.value), id);
  }
  assert.match(html, /agent&quot; onfocus=&quot;alert\(2\)/);
});

// A metric rule whose reading is for a mount the agent cannot read is listed
// on the node as Unreadable, in Korean 읽을 수 없음, with the mount and the
// reading the agent reported written as text.
test("a rule on a mount the agent cannot read reads Unreadable on the node", async () => {
  const { watchesCard } = await loadApp(["watchesCard"]);
  const html = watchesCard({
    items: [
      { ruleName: "Home NFS full", kind: "metric", metric: "nfs_<b>home", target: "/home<img src=x>", state: "unreadable", healthy: false, firing: false },
    ],
    observedAt: null,
  });
  assert.match(html, /<td class="unknown"><i class="dot"><\/i><span>Unreadable<\/span><\/td>/);
  assert.match(html, /\/home&lt;img src=x&gt;/);
  assert.match(html, /nfs_&lt;b&gt;home/);
  assert.doesNotMatch(html, /<img|<b>/);
  setLang("ko");
  try {
    assert.equal(translateLive("Unreadable"), "읽을 수 없음");
  } finally {
    setLang("en");
  }
});

// A kernel parameter's row shows its key, the value the rule expects and the
// one the node holds, each written as text.
test("a kernel parameter reads its expected and actual value on the node", async () => {
  const { watchesCard } = await loadApp(["watchesCard"]);
  const html = watchesCard({
    items: [
      { ruleName: "Kernel tuning", kind: "sysctl", target: "vm.swappiness", state: "mismatch", healthy: false, firing: true, expected: "10<b>", actual: "60<img src=x>" },
      { ruleName: "Kernel tuning", kind: "sysctl", target: "net.ipv4.ip_forward", state: "unknown", healthy: false, firing: false, expected: "0" },
    ],
    observedAt: null,
  });
  assert.match(html, /vm\.swappiness<\/span><div class="muted"><span>Expected<\/span> <span class="mono" data-i18n-skip>10&lt;b&gt;<\/span> · <span>Actual<\/span> <span class="mono" data-i18n-skip>60&lt;img src=x&gt;<\/span>/);
  assert.match(html, /<span>Mismatch<\/span> <span class="status-pill critical">firing<\/span>/);
  assert.match(html, /<span>Actual<\/span> <span class="mono" data-i18n-skip>—<\/span>/);
  assert.match(html, /<span>Not reported by this agent<\/span>/);
  assert.doesNotMatch(html, /<img|<b>/);
});

// A key the agent never sent says why: the agent is too old to be told what
// to collect, has not applied it yet, or refused it, with the agent's reason.
test("a target the agent was not sent says why", async () => {
  const { watchesCard } = await loadApp(["watchesCard"]);
  const row = (reason, summary = "") => ({ ruleName: "Kernel tuning", kind: "sysctl", target: "vm.swappiness", state: "unknown", healthy: false, firing: false, expected: "10", reason, summary });
  const html = watchesCard({
    items: [row("agent-update"), row("config-pending"), row("config-rejected", "sysctl vm.swappiness: the agent rejected its collection config: config is 30000 bytes<b>")],
    observedAt: null,
  });
  assert.match(html, /<span>Agent update needed<\/span>/);
  assert.match(html, /<span>Waiting for the agent to apply its config<\/span>/);
  assert.match(html, /<span>The agent refused its config<\/span><div class="muted mono" data-i18n-skip>sysctl vm\.swappiness: the agent rejected its collection config: config is 30000 bytes&lt;b&gt;<\/div>/);
  assert.doesNotMatch(html, /<b>/);
});

// A rule's change history reads who changed it, each field before and after,
// and why, with every recorded value written as text. Its labels read in
// Korean.
test("a rule's change history shows who, before and after, and why", async () => {
  const { ruleHistoryTable } = await loadApp(["ruleHistoryTable"]);
  const html = ruleHistoryTable([
    {
      at: "2026-12-14T05:17:29Z",
      actor: "kim<b>",
      change: "updated",
      reason: "스토리지 증설 <img src=x>",
      fields: [
        { field: "threshold", from: 80, to: 90 },
        { field: "operator", from: ">", to: ">=" },
      ],
    },
    { at: "2026-12-13T05:17:29Z", actor: "lee", change: "created", reason: "", fields: [{ field: "severity", to: "warning" }] },
  ]);
  assert.match(html, /threshold<\/span> <span class="mono muted" data-i18n-skip>80 → 90</);
  assert.match(html, /operator<\/span> <span class="mono muted" data-i18n-skip>&gt; → &gt;=</);
  assert.match(html, /severity<\/span> <span class="mono muted" data-i18n-skip>— → warning</);
  assert.match(html, /kim&lt;b&gt;/);
  assert.match(html, /스토리지 증설 &lt;img src=x&gt;/);
  assert.match(html, /<td>Updated<\/td>.*<td>Created<\/td>/s);
  assert.doesNotMatch(html, /<img|<b>/);
  setLang("ko");
  try {
    assert.deepEqual(
      ["Change history · Disk full", "REASON FOR CHANGE", "Export rule changes", "Before → after", "Deleted", "No recorded changes"].map(translateLive),
      ["변경 이력 · Disk full", "변경 사유", "규칙 변경 이력 내보내기", "변경 전 → 후", "삭제됨", "기록된 변경이 없습니다"],
    );
  } finally {
    setLang("en");
  }
});
