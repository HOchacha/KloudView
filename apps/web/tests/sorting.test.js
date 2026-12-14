import assert from "node:assert/strict";
import test from "node:test";

import { compareValues, durationSeconds, healthRank, nextSort, sortHead, sortRows } from "../src/sorting.js";

const GiB = 1024 ** 3;
const MiB = 1024 ** 2;
const rows = [
  { name: "web-10", cpu: 12.5, bytes: 2 * GiB, seq: 1 },
  { name: "web-9", cpu: null, bytes: 512 * MiB, seq: 2 },
  { name: "db", cpu: 80, bytes: undefined, seq: 3 },
  { name: "cache", cpu: 12.5, bytes: "—", seq: 4 },
  { name: "Alpha", cpu: 3, bytes: 0, seq: 5 },
];
const columns = [
  { key: "name", label: "Name", value: (r) => r.name },
  { key: "cpu", label: "CPU", value: (r) => r.cpu, num: true },
  { key: "bytes", label: "Memory used", value: (r) => r.bytes, num: true },
  { key: "actions", label: "Actions" },
];
const order = (sort, field = "seq") => sortRows(rows, sort, columns).map((r) => r[field]);

test("a header click goes ascending, descending, then back to the table's order", () => {
  let sort = null;
  const clicks = [];
  for (let i = 0; i < 3; i++) {
    sort = nextSort(sort, "cpu");
    clicks.push(sort);
  }
  assert.deepEqual(clicks, [{ key: "cpu", dir: "asc" }, { key: "cpu", dir: "desc" }, null]);
  assert.deepEqual(nextSort({ key: "cpu", dir: "desc" }, "name"), { key: "name", dir: "asc" });
});

test("missing values sort last in both directions", () => {
  assert.deepEqual(order({ key: "cpu", dir: "asc" }), [5, 1, 4, 3, 2]);
  assert.deepEqual(order({ key: "cpu", dir: "desc" }), [3, 1, 4, 5, 2]);
  // undefined and the dash both mean no reading; zero is a reading.
  assert.deepEqual(order({ key: "bytes", dir: "desc" }), [1, 2, 5, 3, 4]);
  assert.deepEqual(order({ key: "bytes", dir: "asc" }), [5, 2, 1, 3, 4]);
});

test("numbers sort by value and sizes by bytes, not by their text", () => {
  assert.ok(compareValues(9, 10) < 0);
  assert.ok(compareValues(512 * MiB, 2 * GiB) < 0);
  assert.ok(compareValues(512 * MiB, 2 * GiB, "desc") > 0);
});

test("names sort case-blind and with their numbers in number order", () => {
  assert.deepEqual(order({ key: "name", dir: "asc" }, "name"), ["Alpha", "cache", "db", "web-9", "web-10"]);
  assert.deepEqual(order({ key: "name", dir: "desc" }, "name"), ["web-10", "web-9", "db", "cache", "Alpha"]);
});

test("ties keep the order the rows came in", () => {
  const tied = order({ key: "cpu", dir: "asc" }).filter((seq) => seq === 1 || seq === 4);
  assert.deepEqual(tied, [1, 4]);
  assert.deepEqual(order({ key: "cpu", dir: "desc" }).filter((seq) => seq === 1 || seq === 4), [1, 4]);
});

test("no sort, or a column that does not sort, leaves the rows alone", () => {
  assert.deepEqual(order(null), [1, 2, 3, 4, 5]);
  assert.deepEqual(order({ key: "actions", dir: "asc" }), [1, 2, 3, 4, 5]);
  assert.deepEqual(order({ key: "gone", dir: "asc" }), [1, 2, 3, 4, 5]);
});

test("a sortable header is a button with aria-sort and an arrow for its direction", () => {
  const head = sortHead("workloads", { key: "cpu", dir: "desc" }, columns);
  assert.match(head, /<th aria-sort="none"><button type="button" class="sort-head" data-sort-table="workloads" data-sort-key="name">Name<span class="sort-arrow" aria-hidden="true">↕<\/span><\/button><\/th>/);
  assert.match(head, /<th class="num" aria-sort="descending"><button type="button" class="sort-head sorted" data-sort-table="workloads" data-sort-key="cpu">CPU<span[^>]*>▼<\/span>/);
  assert.match(head, /<th>Actions<\/th>/);
  assert.match(sortHead("t", { key: "name", dir: "asc" }, columns), /aria-sort="ascending".*▲/);
  // A list the server sorts has no value to read, only the header to click.
  assert.match(sortHead("resources", null, [{ key: "name", label: "Resource", sorts: true }]), /data-sort-key="name"/);
});

test("a header's label and keys are escaped", () => {
  const head = sortHead('x"><b>', null, [{ key: "k", label: "<img src=x>", value: () => 1 }]);
  assert.doesNotMatch(head, /<img|<b>/);
});

test("durations sort by length and health by how bad it is", () => {
  assert.deepEqual(["5m", "90s", "1h", "1h30m", "soon"].map(durationSeconds), [300, 90, 3600, 5400, null]);
  const rows = ["critical", "unknown", "healthy", "warning", "maintenance"].map((health) => ({ health }));
  const byHealth = [{ key: "health", label: "Health", value: (r) => healthRank(r.health) }];
  assert.deepEqual(sortRows(rows, { key: "health", dir: "desc" }, byHealth).map((r) => r.health), ["critical", "warning", "maintenance", "healthy", "unknown"]);
});
