import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";

const { alertsPage, state } = await loadApp(["alertsPage", "state"]);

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
