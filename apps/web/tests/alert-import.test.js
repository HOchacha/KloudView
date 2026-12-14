import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";

const { stepAlertImport, alertImportPreview } = await loadApp(["stepAlertImport", "alertImportPreview"]);

// Stands in for the server: answers each request with the next reply in
// turn and records what was sent.
function server(...replies) {
  const sent = [];
  globalThis.fetch = async (path, options) => {
    sent.push({ path, body: options.body });
    const [status, payload] = replies.shift();
    return { ok: status < 400, status, json: async () => payload };
  };
  return sent;
}

const preview = (plan, name) => ({
  dryRun: true,
  plan,
  created: 1,
  updated: 0,
  unchanged: 0,
  skipped: 0,
  items: [{ kind: "rule", id: "r1", name, action: "create" }],
});
const FILE = '{"kind":"kloudview-alert-config","version":1}';

test("an import applies with the plan its check returned", async () => {
  const sent = server([200, preview("digest-1", "CPU")], [200, { dryRun: false, plan: "digest-1" }]);
  const checked = await stepAlertImport(FILE);
  assert.equal(checked.applied, undefined);
  const applied = await stepAlertImport(FILE, checked.preview.plan);
  assert.equal(applied.applied, true);
  assert.deepEqual(
    sent.map((r) => r.path),
    ["/api/v1/alert-config/import?dryRun=true", "/api/v1/alert-config/import?plan=digest-1"],
  );
  assert.equal(sent[1].body, FILE);
});

test("a config changed since the check is checked again and shown, not applied", async () => {
  const sent = server(
    [409, { error: { code: "import_changed", message: "the alert config changed after the file was checked" } }],
    [200, preview("digest-2", "CPU <b>hot</b>")],
  );
  const step = await stepAlertImport(FILE, "digest-1");
  assert.equal(step.applied, undefined);
  assert.equal(step.changed, true);
  assert.equal(step.preview.plan, "digest-2");
  assert.deepEqual(
    sent.map((r) => r.path),
    ["/api/v1/alert-config/import?plan=digest-1", "/api/v1/alert-config/import?dryRun=true"],
  );
  const html = alertImportPreview(step.preview, step.changed);
  assert.match(html, /The alert config changed after you checked the file\. Nothing was imported\./);
  assert.match(html, /CPU &lt;b&gt;hot&lt;\/b&gt;/);
  assert.doesNotMatch(alertImportPreview(step.preview, false), /changed after you checked/);
});

test("any other refusal of an apply reaches the operator", async () => {
  server([403, { error: { code: "forbidden", message: "not allowed" } }]);
  await assert.rejects(stepAlertImport(FILE, "digest-1"), /not allowed/);
});
