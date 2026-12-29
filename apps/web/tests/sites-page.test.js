import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { ko } from "../src/i18n.js";

// A site's name and description are typed by whoever created it, so either
// can carry markup; the nodes it holds are named by their agents.
test("the sites page lists each site with its role, its nodes and its actions, escaped", async () => {
  const { sitesPage, state } = await loadApp(["sitesPage", "state"]);
  state.liveResources = [
    { id: "n1", name: "r1n10<b>", type: "node" },
    { id: "n2", name: "r2n01", type: "hypervisor" },
    // A guest is wherever its host is, so it is not offered to a site.
    { id: "v1", name: "web-01", type: "vm" },
  ];
  state.liveSites = [
    {
      id: "s1",
      name: "Seoul DC-1<b>",
      role: "primary",
      description: "rack room <img src=x>",
      nodeIds: ["n1", "n2"],
      updatedAt: "2026-12-29T05:27:03Z",
    },
    { id: "s2", name: "Busan DR", role: "recovery", description: "", nodeIds: [], updatedAt: null },
  ];
  try {
    const html = sitesPage();
    assert.match(html, /Seoul DC-1&lt;b&gt;/);
    assert.match(html, /rack room &lt;img src=x&gt;/);
    assert.match(html, /r1n10&lt;b&gt;, r2n01/);
    // The role is a word, toned, not the raw token.
    assert.match(html, /<td class="ok"><i class="dot"><\/i><span>Primary<\/span><\/td>/);
    assert.match(html, /<td class="warn"><i class="dot"><\/i><span>Recovery<\/span><\/td>/);
    // The delete dialog names the record it is about.
    assert.match(
      html,
      /data-action="delete-site" data-target-name="Seoul DC-1&lt;b&gt;" data-site-id="s1"/,
    );
    assert.match(html, /data-action="edit-site" data-site-id="s2"/);
    assert.doesNotMatch(html, /<img|<b>/);
    assert.doesNotMatch(html, /undefined/);
    // A VM is not a thing a site holds.
    assert.doesNotMatch(html, /web-01/);
  } finally {
    state.liveSites = [];
    state.liveResources = [];
  }
});

test("a console with no sites says so rather than drawing an empty table", async () => {
  const { sitesPage, state } = await loadApp(["sitesPage", "state"]);
  state.liveSites = [];
  const html = sitesPage();
  assert.match(html, /<div class="empty">No sites<\/div>/);
  assert.match(html, /data-action="create-site"/);
});

test("the site form offers exactly the roles the server accepts", async () => {
  const { siteFields } = await loadApp(["siteFields"]);
  const roles = siteFields({ role: "recovery" }).match(/<select id="site-role">.*?<\/select>/)[0];
  assert.deepEqual([...roles.matchAll(/value="(\w+)"/g)].map((m) => m[1]), ["primary", "recovery"]);
  assert.match(roles, /value="recovery" selected>Recovery</);
});

// The server stores a site as it is sent, so whatever the form drops is lost.
test("editing a site keeps its tags and the nodes this page cannot name", async () => {
  const { siteFields, sitePayload, state } = await loadApp(["siteFields", "sitePayload", "state"]);
  state.liveResources = [{ id: "n1", name: "r1n10", type: "node" }];
  const site = { id: "s1", name: "Seoul", role: "primary", nodeIds: ["n1", "n9<b>"], tags: { env: "prod" } };
  const html = siteFields(site);
  assert.match(html, /<option value="n1" selected>r1n10</);
  assert.match(html, /<option value="n9&lt;b&gt;" selected>n9&lt;b&gt;</);
  globalThis.document = { querySelector: () => ({ value: "x", selectedOptions: [] }) };
  assert.deepEqual(sitePayload(site).tags, { env: "prod" });
});

// A reader scoped to part of the fleet is shown the nodes they may name and
// told how many more the site holds. A filtered list with nothing beside it
// reads as the whole of what the site holds, which is the wrong thing to
// believe before a recovery.
test("a site holding nodes the reader cannot see says how many", async () => {
  const { sitesPage, siteFields, state } = await loadApp(["sitesPage", "siteFields", "state"]);
  state.liveResources = [{ id: "n1", name: "r1n10", type: "node" }];
  state.liveSites = [
    { id: "s1", name: "Seoul", role: "primary", description: "", nodeIds: ["n1"], hiddenNodes: 2, updatedAt: null },
    { id: "s2", name: "Busan", role: "recovery", description: "", nodeIds: ["n1"], hiddenNodes: 0, updatedAt: null },
  ];
  try {
    const html = sitesPage();
    assert.match(
      html,
      /<span>Nodes outside your scope<\/span> <span class="mono" data-i18n-skip>2<\/span>/,
    );
    // A site with nothing hidden says nothing.
    assert.equal(html.match(/Nodes outside your scope/g).length, 1);
    // And the form says what saving will do with them, because the list it
    // posts cannot name them.
    assert.match(
      siteFields(state.liveSites[0]),
      /Nodes outside your scope stay in this site when it is saved\./,
    );
    assert.doesNotMatch(siteFields(state.liveSites[1]), /stay in this site/);
  } finally {
    state.liveSites = [];
    state.liveResources = [];
  }
});

// As on the services table: the words the page renders have to be the words
// the dictionary holds.
test("the words this adds render in Korean exactly as they are written", async () => {
  const { siteFields, sitesPage, setLang, state, translateLive } = await loadApp([
    "siteFields",
    "sitesPage",
    "setLang",
    "state",
    "translateLive",
  ]);
  const site = { id: "s1", name: "Seoul", role: "primary", description: "", nodeIds: [], hiddenNodes: 3, updatedAt: null };
  state.liveSites = [site];
  setLang("ko");
  try {
    const rendered = [
      ...sitesPage().matchAll(/<span>([^<]+)<\/span>/g),
      ...siteFields(site).matchAll(/<div class="field-hint">([^<]+)<\/div>/g),
    ].map((m) => m[1]);
    for (const words of [
      "Nodes outside your scope",
      "Nodes outside your scope stay in this site when it is saved.",
    ]) {
      assert.ok(rendered.includes(words), `${words} is not rendered as written`);
      assert.notEqual(translateLive(words), words, words);
    }
  } finally {
    setLang("en");
    state.liveSites = [];
  }
});

test("every word the sites page adds has Korean", () => {
  const strings = [
    "Sites",
    "Site",
    "Group nodes by where they are, and say which site recovers for which",
    "+ Add site",
    "Add site",
    "Create site",
    "Edit site",
    "Delete site",
    "No sites",
    "Primary",
    "Recovery",
    "ROLE",
    "NODES",
    "A node belongs to one site. Assigning one that another site holds is refused, and the refusal names that site.",
    "This removes the site. The nodes it held are not affected, and belong to no site until one is assigned.",
    // Column labels the sortable header writes, and the form labels it reuses.
    "Role",
    "Nodes",
    "Description",
    "Updated",
    "Actions",
    "NAME",
    "DESCRIPTION",
    "Nodes outside your scope",
    "Nodes outside your scope stay in this site when it is saved.",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});
