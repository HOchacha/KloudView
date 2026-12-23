import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";

const { alertsPage, fleetPage, state } = await loadApp(["alertsPage", "fleetPage", "state"]);

const alert = (id) => ({ id, name: `Alert ${id}`, resourceId: "node-01", severity: "warning", status: "firing", updatedAt: "2026-12-23T00:00:00Z" });

// The header of the pick column is a checkbox, not its markup printed as text.
test("the alerts table header carries a working select-all checkbox", () => {
  state.liveAlerts = [alert("a1"), alert("a2")];
  state.liveAlertRules = [];
  state.alertsPicked = ["a1"];
  const head = alertsPage().match(/<thead>(.*?)<\/thead>/s)[1];
  assert.match(head, /<th class="pick-col"><input type="checkbox" data-alert-pick-all [^>]*data-indeterminate/);
  assert.doesNotMatch(head, /&lt;input/);
  // Still one header cell per body cell.
  assert.equal(head.match(/<th[ >]/g).length, 7);
});

const agent = (id, status) => ({ id, hostname: id, status, version: "1.0.0" });
const firstRow = (html) => html.match(/<tbody>\s*<tr[^>]*>(.*?)<\/tr>/s)[1];

test("the agents table header carries a working select-offline checkbox", () => {
  state.liveInventories = [];
  state.liveAgents = [agent("node-01", "offline"), agent("node-02", "online")];
  state.agentsPicked = [];
  const html = fleetPage();
  const head = html.match(/<thead>(.*?)<\/thead>/s)[1];
  assert.match(head, /<th class="pick-col"><input type="checkbox" data-agent-pick-offline /);
  assert.doesNotMatch(head, /&lt;input/);
  assert.equal(head.match(/<th[ >]/g).length, firstRow(html).match(/<td[ >]/g).length);
});

test("with no offline agent the pick header is empty and the columns still line up", () => {
  state.liveInventories = [];
  state.liveAgents = [agent("node-02", "online")];
  state.agentsPicked = [];
  const html = fleetPage();
  const head = html.match(/<thead>(.*?)<\/thead>/s)[1];
  assert.match(head, /<th class="pick-col"><\/th>/);
  assert.equal(head.match(/<th[ >]/g).length, firstRow(html).match(/<td[ >]/g).length);
});
