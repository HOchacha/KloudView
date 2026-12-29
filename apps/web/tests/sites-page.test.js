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
    { id: "s2", name: "Busan DR", role: "secondary", description: "", nodeIds: [], updatedAt: null },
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
  const roles = siteFields({ role: "secondary" }).match(/<select id="site-role">.*?<\/select>/)[0];
  assert.deepEqual([...roles.matchAll(/value="(\w+)"/g)].map((m) => m[1]), ["primary", "secondary", "witness"]);
  assert.match(roles, /value="secondary" selected>Recovery</);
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
    "Witness",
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
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});
