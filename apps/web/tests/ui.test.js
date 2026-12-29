import assert from "node:assert/strict";
import test from "node:test";

import {
  pingProbe,
  chartAxis,
  BUSY_PERCENT,
  tinySpark,
  alertPickNoun,
  watchCondition,
  watchTargetLabels,
  pickedForDelete,
  batchProgress,
  bulkOutcome,
  chunked,
  settleEach,
  maintenanceWindows,
  windowFrom,
  chartMarks,
  escapeHTML,
  labelCardCells,
  failureCard,
  fleetVerdict,
  formatBytes,
  resourceFact,
  guestTags,
  networkShares,
  formatLinkSpeed,
  formatUtilisation,
  percentAxisTop,
  percentDelta,
  rateTick,
  uplinkReadings,
  usageTone,
  heatmapTier,
  PAGE_SIZE,
  pageOf,
  hostUsage,
  incidentTitleFor,
  keyValues,
  familyChoices,
  metricReading,
  statusClass,
  terminalDockView,
} from "../src/ui.js";

test("escapeHTML encodes markup and attributes", () => {
  assert.equal(
    escapeHTML(`<img src=x onerror="alert('x')">`),
    "&lt;img src=x onerror=&quot;alert(&#39;x&#39;)&quot;&gt;",
  );
});

test("statusClass maps operational states", () => {
  assert.equal(statusClass("Critical"), "critical");
  assert.equal(statusClass("Degraded"), "warn");
  assert.equal(statusClass("Offline"), "unknown");
  assert.equal(statusClass("Healthy"), "ok");
});

test("formatBytes selects readable units", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(1536), "1.5 KB");
  assert.equal(formatBytes(1024 ** 3), "1.0 GB");
});

test("keyValues parses complete pairs", () => {
  assert.deepEqual(keyValues("environment=production, owner=platform, invalid"), {
    environment: "production",
    owner: "platform",
  });
});

// A node running out of memory fires memory, then swap, then a service that
// could not allocate: three alerts, one outage. The title has to survive
// being read a week later by someone who was not there.
test("an incident title says what fired and how wide it reached", () => {
  const memory = { id: "a1", name: "Memory saturation", resourceId: "node-01", severity: "critical" };
  const swap = { id: "a2", name: "Swap in use", resourceId: "node-01", severity: "warning" };
  const other = { id: "a3", name: "Memory saturation", resourceId: "node-02", severity: "critical" };

  assert.equal(incidentTitleFor([memory]), "Memory saturation on node-01");
  // Several on one machine: the machine is the fact that matters.
  assert.equal(incidentTitleFor([memory, swap]), "2 alerts on node-01");
  // Several machines: the spread is the fact that decides how it is run.
  assert.equal(incidentTitleFor([memory, swap, other]), "3 alerts across 2 resources");
  // Nothing selected leaves the field empty rather than inventing a title.
  assert.equal(incidentTitleFor([]), "");
  assert.equal(incidentTitleFor(undefined), "");
  // An alert with no resource is still nameable.
  assert.equal(
    incidentTitleFor([{ id: "a4", name: "Agent offline" }]),
    "Agent offline on an unnamed resource",
  );
});

test("the docked terminal folds to a bar, and an unknown mode folds with it", () => {
  const collapsed = terminalDockView("collapsed");
  assert.equal(collapsed.showsPane, false);
  assert.equal(collapsed.foldLabel, "Show terminal");
  // The panel sits over the page, so anything the console does not recognise
  // has to land on the one state that covers nothing.
  for (const stored of [undefined, null, "", "maximised", "open "]) {
    assert.equal(terminalDockView(stored).mode, "collapsed");
    assert.equal(terminalDockView(stored).showsPane, false);
  }

  const open = terminalDockView("open");
  assert.equal(open.showsPane, true);
  assert.equal(open.foldLabel, "Collapse terminal");
  assert.equal(open.sizeLabel, "Expand panel");

  const max = terminalDockView("max");
  assert.equal(max.showsPane, true);
  assert.equal(max.sizeLabel, "Restore panel");
  // Expanded and restored must not offer the same control, or the button
  // stops saying which way it goes.
  assert.notEqual(max.sizeGlyph, open.sizeGlyph);
});

test("the terminal pane is drawn in exactly one place", async () => {
  // `#terminal-screen` is how the paint path, the size report and the key
  // handler all find the pty's pane. A second element with that id -- the
  // Remote shell page keeping its own copy while the dock draws another --
  // would send the output to one and the keystrokes to the other, with
  // nothing on screen to say which half went where.
  const { readFile } = await import("node:fs/promises");
  const source = await readFile(new URL("../src/app.js", import.meta.url), "utf8");
  const panes = source.match(/id="terminal-screen"/g) || [];
  assert.equal(panes.length, 1);
});

test("a page that fails says so, and says how to get out of it", () => {
  const card = failureCard(new Error("liveAlerts is not iterable"));
  assert.match(card, /This page could not be drawn/);
  assert.match(card, /liveAlerts is not iterable/);
  // The way out matters more than the cause: the shell is still drawn around
  // this card, so the operator can reach a page that works.
  assert.match(card, /sidebar/);

  // The message carries whatever the failing data held, and that data came
  // off the wire.
  const hostile = failureCard(new Error('<img src=x onerror="alert(1)">'));
  assert.ok(!hostile.includes("<img"));
  assert.match(hostile, /&lt;img/);

  // Anything can be thrown, including nothing.
  for (const thrown of [undefined, null, "a string", 7, { nope: true }]) {
    assert.match(failureCard(thrown), /This page could not be drawn/);
  }
});

test("the heatmap opens on a tier that has something in it", () => {
  // The fleet this was found on: a host registered as a hypervisor, running
  // VMs and containers, with no node-typed resource anywhere. The stored
  // default of "node" left the dashboard's heatmap blank on every load.
  const fleet = [
    { type: "node", count: 0 },
    { type: "hypervisor", count: 1 },
    { type: "vm", count: 2 },
    { type: "container", count: 4 },
  ];
  assert.equal(heatmapTier(fleet, "node", false), "hypervisor");
  // A tier that does have cells is left alone.
  assert.equal(heatmapTier(fleet, "container", false), "container");

  // Once asked for by name it stays, empty or not: being moved off the thing
  // you clicked is worse than being shown that it is empty.
  assert.equal(heatmapTier(fleet, "node", true), "node");

  // Nothing anywhere — every tier filtered out, or the payload not in yet.
  const empty = fleet.map((tier) => ({ ...tier, count: 0 }));
  assert.equal(heatmapTier(empty, "vm", false), "vm");
  assert.equal(heatmapTier([], "node", false), "node");
});

test("a bulk delete names what it removes and counts what the filter hides", () => {
  const picked = ["a", "b", "c", "d", "e", "f", "g"].map((id) => ({ id, name: `alert ${id}` }));
  const result = pickedForDelete(picked, ["a", "b", "x"]);
  assert.deepEqual(result.names, ["alert a", "alert b", "alert c", "alert d", "alert e"]);
  assert.equal(result.more, 2);
  assert.equal(result.hidden, 5);
  assert.deepEqual(pickedForDelete([{ id: "z", resourceId: "node-1" }], ["z"]), { names: ["node-1"], more: 0, hidden: 0 });
});

test("the alert selection bar counts one alert as one alert", () => {
  // Declaring a single alert is the ordinary case, and it now goes through
  // the same tick-then-declare path as a group. "1 alerts selected" reads as
  // a bug in the thing about to be trusted with an outage.
  assert.equal(alertPickNoun(1), "alert selected");
  assert.equal(alertPickNoun(2), "alerts selected");
  assert.equal(alertPickNoun(0), "alerts selected");
});

test("chart marks land where the samples they explain are drawn", () => {
  const first = "2026-09-20T06:00:00Z";
  const last = "2026-09-20T07:00:00Z";
  const marks = chartMarks(
    [
      { at: "2026-09-20T06:30:00Z", kind: "shell", label: "halfway" },
      { at: "2026-09-20T06:00:00Z", kind: "alert", label: "at the start" },
      { at: "2026-09-20T07:00:00Z", kind: "alert-clear", label: "at the end" },
    ],
    first,
    last,
  );
  // Same 0-800 viewBox the plot is drawn in, so a mark sits above its point.
  assert.deepEqual(
    marks.map((mark) => [mark.label, mark.x]),
    [
      ["at the start", 0],
      ["halfway", 400],
      ["at the end", 800],
    ],
  );

  // Outside the window is dropped, not pinned to an edge: a restart from
  // yesterday drawn at x=0 would claim to explain the first sample.
  const outside = chartMarks(
    [
      { at: "2026-09-19T23:00:00Z", label: "yesterday" },
      { at: "2026-09-20T09:00:00Z", label: "later" },
      { at: "not a time", label: "unparseable" },
      { at: undefined, label: "missing" },
    ],
    first,
    last,
  );
  assert.deepEqual(outside, []);

  // A window that is a point, or backwards, has nowhere to put anything.
  assert.deepEqual(chartMarks([{ at: first }], first, first), []);
  assert.deepEqual(chartMarks([{ at: first }], last, first), []);
  assert.deepEqual(chartMarks(undefined, first, last), []);
});

test("batchProgress counts each target state and the share that is done", () => {
  const progress = batchProgress({
    targets: [
      { status: "succeeded" }, { status: "failed" }, { status: "running" },
      { status: "pending" }, { status: "queued" }, { status: "canceled" },
    ],
  });
  assert.deepEqual(progress, { queued: 1, inFlight: 2, succeeded: 1, failed: 1, canceled: 1, total: 6, percent: 50 });
  assert.equal(batchProgress({}).percent, 0);
  // The server's count covers hosts the caller cannot see; it wins over the
  // targets listed.
  const partial = batchProgress({
    targets: [{ status: "succeeded" }],
    progress: { total: 4, queued: 1, inFlight: 1, succeeded: 1, failed: 1, canceled: 0 },
  });
  assert.deepEqual(partial, { queued: 1, inFlight: 1, succeeded: 1, failed: 1, canceled: 0, total: 4, percent: 50 });
});

test("settleEach counts 404 as done and keeps other refusals", async () => {
  const result = await settleEach(["a", "b", "c"], async (id) => {
    if (id === "b") throw Object.assign(new Error("gone"), { status: 404 });
    if (id === "c") throw Object.assign(new Error("denied"), { status: 403 });
  }, 2);
  assert.deepEqual(result.done.sort(), ["a", "b"]);
  assert.equal(result.failed[0].id, "c");
});

test("chunked and bulkOutcome", () => {
  assert.deepEqual(chunked([1, 2, 3, 4, 5], 2), [[1, 2], [3, 4], [5]]);
  assert.equal(bulkOutcome(3, []), "3 updated");
  assert.equal(bulkOutcome(2, [{ id: "x", error: "resource scope is not assigned" }]), "2 updated, 1 failed: resource scope is not assigned");
});

test("maintenanceWindows lists only active windows that name the resource", () => {
  const now = Date.parse("2026-11-11T12:00:00Z");
  const silences = [
    { id: "named", resourceIds: ["node-1"], startsAt: "2026-11-11T11:00:00Z", endsAt: "2026-11-11T13:00:00Z" },
    { id: "other", resourceIds: ["node-2"], startsAt: "2026-11-11T11:00:00Z", endsAt: "2026-11-11T13:00:00Z" },
    { id: "scope", scopePath: "/dc", startsAt: "2026-11-11T11:00:00Z", endsAt: "2026-11-11T13:00:00Z" },
    { id: "later", resourceIds: ["node-1"], startsAt: "2026-11-11T14:00:00Z", endsAt: "2026-11-11T15:00:00Z" },
    { id: "over", resourceIds: ["node-1"], startsAt: "2026-11-11T09:00:00Z", endsAt: "2026-11-11T10:00:00Z" },
  ];
  assert.deepEqual(maintenanceWindows(silences, "node-1", now).map((s) => s.id), ["named"]);
  assert.deepEqual(windowFrom(now, 4), { startsAt: "2026-11-11T12:00:00.000Z", endsAt: "2026-11-11T16:00:00.000Z" });
});

test("networkShares names the host, its busiest guests, and folds the rest", () => {
  const node = { hostOwn: { rx: 10, tx: 0 } };
  const guests = [
    { name: "a", rx: 1, tx: 0 },
    { name: "b", rx: 50, tx: 50 },
    { name: "c", rx: 5, tx: 0 },
    { name: "d", rx: 0, tx: 0 },
  ];
  assert.deepEqual(networkShares(node, guests, 2), [
    { label: "Host itself", value: 10, kind: "host" },
    { label: "b", value: 100, kind: "guest-0" },
    { label: "c", value: 5, kind: "guest-1" },
    { label: "2 more", value: 1, kind: "rest" },
  ]);
  assert.deepEqual(networkShares({}, []), []);
});

test("uplinkReadings pairs each NIC's readings, busiest first", () => {
  assert.deepEqual(
    uplinkReadings({ cpu_pressure: 3, net_rx_eno1: 100, net_tx_eno1: 50, net_rx_eno2: 900, net_tx_eno2: 1 }),
    [
      { name: "eno2", rx: 900, tx: 1, speed: null, utilisation: null },
      { name: "eno1", rx: 100, tx: 50, speed: null, utilisation: null },
    ],
  );
  assert.deepEqual(uplinkReadings(undefined), []);
});

// A NIC is read against its own link. Unknown stays null, so the page can show
// a dash instead of claiming an unmeasured 0%, and a NIC idle on a link the
// agent did read says a measured 0.
test("uplinkReadings carry each NIC's link speed and the share of it in use", () => {
  assert.deepEqual(
    uplinkReadings({
      net_rx_eno1: 100, net_tx_eno1: 50, link_speed_eno1: 125_000_000, net_util_eno1: 0,
      net_rx_eno2: 900, net_tx_eno2: 1,
      // A speed with no throughput behind it names no uplink of its own.
      link_speed_eno9: 125_000_000, net_util_eno9: 7,
    }),
    [
      { name: "eno2", rx: 900, tx: 1, speed: null, utilisation: null },
      { name: "eno1", rx: 100, tx: 50, speed: 125_000_000, utilisation: 0 },
    ],
  );
});

// An operator reads a port as the 1 Gb/s it was ordered as, not as 119.2 MB/s.
test("a link speed reads in bits, the way the NIC is sold", () => {
  assert.equal(formatLinkSpeed(125_000_000), "1 Gb/s");
  assert.equal(formatLinkSpeed(1_250_000_000), "10 Gb/s");
  assert.equal(formatLinkSpeed(12_500_000), "100 Mb/s");
  assert.equal(formatLinkSpeed(312_500_000), "2.5 Gb/s");
  // An agent that reported no speed measured nothing.
  for (const unknown of [null, undefined, 0, -1]) assert.equal(formatLinkSpeed(unknown), "—");
  assert.equal(formatUtilisation(null), "—");
  assert.equal(formatUtilisation(0), "0.0%");
  assert.equal(formatUtilisation(83.25), "83.3%");
});

// A slice of the server's catalog, in its shape.
const catalog = [
  { name: "cpu", unit: "percent", label: "CPU" },
  { name: "link_down", unit: "count", label: "NICs without link" },
  { name: "fs_max", unit: "percent", label: "Fullest filesystem" },
  { name: "fs_", family: true, unit: "percent", label: "Filesystem used, per mount" },
  { name: "link_", family: true, unit: "bool", label: "NIC link, per NIC" },
  { name: "net_rx_", family: true, unit: "rate", label: "Inbound throughput, per NIC" },
  // Listed after link_, as the server lists it: the longer prefix still wins.
  { name: "link_speed_", family: true, unit: "rate", label: "Link speed, per NIC" },
];

test("metricReading reads a name the way the server does", () => {
  assert.equal(metricReading(catalog, "cpu").unit, "percent");
  assert.equal(metricReading(catalog, "fs_var_lib_mysql").name, "fs_");
  assert.equal(metricReading(catalog, "net_rx_eth0").unit, "rate");
  // A fixed name wins over the family it also starts with.
  assert.equal(metricReading(catalog, "link_down").unit, "count");
  assert.equal(metricReading(catalog, "link_eth0").unit, "bool");
  // The longest family prefix wins, whatever order the catalog lists them in:
  // link_speed_eth0 is a rate, not the carrier of a NIC called "speed_eth0".
  assert.equal(metricReading(catalog, "link_speed_eth0").name, "link_speed_");
  // A bare prefix names no mount or NIC, its own family included.
  assert.equal(metricReading(catalog, "fs_"), undefined);
  assert.equal(metricReading(catalog, "link_speed_"), undefined);
  assert.equal(metricReading(catalog, "foo"), undefined);
});

test("familyChoices offers reported per-mount and per-NIC names under their family", () => {
  const groups = familyChoices(
    catalog,
    ["link_eth0", "fs_var", "cpu", "fs_root", "fs_max", "unknown_x"],
    "net_rx_bond0",
  );
  assert.deepEqual(
    groups.map(({ reading, names }) => [reading.name, names]),
    [
      ["fs_", ["fs_root", "fs_var"]],
      ["link_", ["link_eth0"]],
      // The rule being edited keeps its name even when no node reports it now.
      ["net_rx_", ["net_rx_bond0"]],
    ],
  );
  assert.deepEqual(familyChoices(catalog, [], "cpu"), []);
});

test("guestTags counts a node's guests as separate tags", () => {
  const html = guestTags([
    { type: "vm" },
    { type: "container" },
    { type: "vm" },
    { type: "process" },
  ]);
  assert.match(html, /^<div class="map-node-kids">/);
  // One tag per kind, each its own text node so translation sees it whole.
  assert.deepEqual(
    [...html.matchAll(/<span class="map-kid-tag">([^<]*)<\/span>/g)].map((m) => m[1]),
    ["2 VM", "1 CT"],
  );
  assert.equal(guestTags([{ type: "container" }]).match(/map-kid-tag/g).length, 1);
  assert.equal(guestTags([]), "");
  assert.equal(guestTags(undefined), "");
});

test("pageOf places an offset on a page and keeps every jump inside the list", () => {
  const p = pageOf(50, 7045, 25);
  assert.equal(p.page, 3);
  assert.equal(p.pages, 282);
  assert.equal(p.offset, 50);
  assert.equal(p.first, 51);
  assert.equal(p.last, 75);
  assert.equal(p.at(1), 0);
  assert.equal(p.at(282), 7025);
  assert.equal(p.at(9999), 7025);
  assert.equal(p.at(0), 0);
  assert.equal(p.at(-3), 0);
  assert.equal(p.at(NaN), 0);
  assert.equal(p.at(2.7), 25);
});

test("pageOf moves an offset past the end onto the last page", () => {
  // The list shrank under the pager: page 5 of 10 rows is gone.
  const p = pageOf(100, 30, 25);
  assert.equal(p.page, 2);
  assert.equal(p.offset, 25);
  assert.equal(p.first, 26);
  assert.equal(p.last, 30);
});

test("pageOf reads an empty list as one empty page", () => {
  const p = pageOf(0, 0, 25);
  assert.deepEqual([p.page, p.pages, p.offset, p.first, p.last], [1, 1, 0, 0, 0]);
});

test("PAGE_SIZE is the size pageOf uses when none is given", () => {
  assert.equal(pageOf(PAGE_SIZE, PAGE_SIZE * 3).page, 2);
  assert.equal(pageOf(0, PAGE_SIZE + 1).pages, 2);
});

test("a rate on an axis says it is per second", () => {
  assert.equal(rateTick(361.1 * 1024 * 1024), "361.1MB/s");
  assert.equal(rateTick(0), "0B/s");
});

test("a usage figure is colored by its own value, not a peak beside it", () => {
  assert.equal(usageTone(0.5), "ok");
  assert.equal(usageTone(59.9), "ok");
  assert.equal(usageTone(60), "warn");
  assert.equal(usageTone(85), "critical");
});

test("a percentage chart's axis fits its data above a floor of 20", () => {
  // A fleet at a few percent is drawn against 0-20, not 0-100.
  assert.equal(percentAxisTop([0.5, 2.0, 8.4]), 20);
  assert.equal(percentAxisTop([8.4, 26.7, 31]), 40);
  assert.equal(percentAxisTop([40]), 40);
  assert.equal(percentAxisTop([99.5]), 100);
  // Bad input does not break the axis.
  assert.equal(percentAxisTop([]), 20);
  assert.equal(percentAxisTop([undefined, "x"]), 20);
  assert.equal(percentAxisTop([150]), 100);
});

test("a change in a percentage is given in percentage points", () => {
  assert.equal(percentDelta(17), "▲ +17.0 pp");
  assert.equal(percentDelta(-3.25), "▼ -3.3 pp");
  assert.equal(percentDelta(0.2), "→ +0.2 pp");
});

test("the fleet figures' labels all have a Korean form", async () => {
  const { setLang, translateLive } = await import("../src/i18n.js");
  setLang("ko");
  try {
    for (const label of [
      "Host utilization",
      "Logged on the node",
      "· 43 hosts reporting · 14:17:29",
      "Of host cores · busiest 50.0%",
      "Of host memory · busiest 80.0%",
      "Mean across hosts · fullest 70.0%",
      "35230 resources monitored",
      "12 of 43 hosts",
      "6 nodes · 37 hypervisors · 120 VMs · 300 containers",
      "37 hosts · CPU 8%",
      percentDelta(17),
      "Change since 14:17:29, in percentage points",
      "Only logins and kernel activity stream in as lines. The counts beside the list are every entry the node logged in this window — read the rest from the node. Held since 2026. 12. 14. 13:18:09.",
    ])
      assert.notEqual(translateLive(label), label, label);
  } finally {
    setLang("en");
  }
});

test("hosts' usage is weighed by their capacity, as the server weighs the fleet", () => {
  // Same hosts as the server's TestFleetFiguresAgreeAcrossEndpoints.
  const usage = hostUsage([
    { cpu: 50, memory: 40, disk: 30, cores: 32, memoryBytes: 64e9 },
    { cpu: 10, memory: 80, disk: 70, cores: 4, memoryBytes: 8e9 },
    { cpu: 99, memory: 99, disk: 99, cores: 64, memoryBytes: 64e9, metricsStale: true },
  ]);
  assert.ok(Math.abs(usage.cpu - (16.4 / 36) * 100) < 1e-9, usage.cpu);
  assert.ok(Math.abs(usage.memory - (32 / 72) * 100) < 1e-9, usage.memory);
  assert.equal(usage.disk, 50);
  // No inventory yet: the plain mean, not zero.
  assert.deepEqual(hostUsage([{ cpu: 20, memory: 20, disk: 20 }, { cpu: 40, memory: 40, disk: 40 }]), { cpu: 30, memory: 30, disk: 30 });
  assert.deepEqual(hostUsage([]), { cpu: 0, memory: 0, disk: 0 });
});

test("fleetVerdict says nothing is healthy before the first load lands", () => {
  const verdict = fleetVerdict(null, [], []);
  assert.equal(verdict.level, "pending");
  assert.equal(verdict.title, "Loading fleet status");
  assert.equal(verdict.target, null);
  // Every figure waits; none reads as a count of zero or a clean 100%.
  assert.deepEqual(
    verdict.stats.map((stat) => stat.value),
    ["—", "—", "—", "—", "—"],
  );
});

test("fleetVerdict tells a loaded empty fleet apart from loading and from healthy", () => {
  const verdict = fleetVerdict({ total: 0 }, [], []);
  assert.equal(verdict.level, "pending");
  assert.equal(verdict.title, "No resources reporting");
  assert.equal(verdict.stats[0].value, "—");
  assert.equal(verdict.stats[3].value, "0/0");
});

test("fleetVerdict reads a reporting fleet", () => {
  const agents = [{ status: "online" }, { status: "offline" }];
  const healthy = fleetVerdict({ total: 4, healthy: 4 }, [], agents);
  assert.equal(healthy.level, "ok");
  assert.equal(healthy.title, "All systems operational");
  assert.equal(healthy.sub, "4 resources monitored");
  assert.equal(healthy.stats[0].value, "100%");
  assert.equal(healthy.stats[3].value, "1/2");

  const failing = fleetVerdict(
    { total: 200, healthy: 199, critical: 1, activeIncidents: 1 },
    [{ status: "silenced" }],
    agents,
  );
  assert.equal(failing.level, "critical");
  assert.equal(failing.target, "incidents");
  assert.equal(failing.sub, "1 critical · 1 active incident · 1 alert silenced");
  // One bad resource in two hundred is not rounded up to a clean bill.
  assert.equal(failing.stats[0].value, "99%");

  const muted = fleetVerdict({ total: 3, healthy: 3 }, [{ status: "silenced" }], agents);
  assert.equal(muted.level, "warn");
  assert.equal(muted.title, "Alerts are silenced");
});

test("a watch rule's targets read as the text its alerts name them by, and back", () => {
  const rule = {
    kind: "port",
    ports: [
      { protocol: "tcp", port: 3306 },
      { protocol: "tcp", port: 443, address: "10.0.0.5" },
      { protocol: "udp", port: 53, address: "::1" },
    ],
  };
  const labels = watchTargetLabels(rule);
  assert.deepEqual(labels, ["tcp/3306", "tcp/10.0.0.5:443", "udp/[::1]:53"]);
  assert.deepEqual(watchCondition("port", labels).ports, rule.ports);
  assert.deepEqual(watchCondition("port", ["3306"]).ports, [{ protocol: "tcp", port: 3306 }]);

  const processes = watchCondition("process", ["mysqld", "/java .*cloudstack/", "/"]);
  assert.deepEqual(processes.processes, [{ name: "mysqld" }, { command: "java .*cloudstack" }, { name: "/" }]);
  assert.deepEqual(watchTargetLabels(processes), ["mysqld", "/java .*cloudstack/", "/"]);
  // Switching an edited rule's kind drops the old kind's targets.
  assert.equal(processes.units, undefined);
  assert.equal(processes.ports, undefined);
  assert.deepEqual(watchTargetLabels({ kind: "mount", mounts: ["/data"] }), ["/data"]);
  assert.deepEqual(watchTargetLabels({ kind: "metric", metric: "cpu" }), []);

  // A kernel parameter is key=expected; the value may hold spaces and an =.
  const sysctls = watchCondition("sysctl", ["vm.swappiness=10", " net.ipv4.tcp_rmem = 4096 131072 6291456", "kernel.core_pattern=|/bin/x a=b"]);
  assert.deepEqual(sysctls.sysctls, [
    { key: "vm.swappiness", expected: "10" },
    { key: "net.ipv4.tcp_rmem", expected: "4096 131072 6291456" },
    { key: "kernel.core_pattern", expected: "|/bin/x a=b" },
  ]);
  assert.deepEqual(watchTargetLabels(sysctls), ["vm.swappiness=10", "net.ipv4.tcp_rmem=4096 131072 6291456", "kernel.core_pattern=|/bin/x a=b"]);
  assert.equal(sysctls.mounts, undefined);
});

// The VM facts read "CPU TIME NANOS 82938757031000"; the unit belongs in the value.
test("resource facts carry their unit in the value, not the name", () => {
  assert.deepEqual(resourceFact("cpuTimeNanos", "82938757031000"), ["cpuTime", "23h 2m"]);
  assert.deepEqual(resourceFact("diskWriteBytes", "46315802624"), ["diskWrite", "43.1 GB"]);
  assert.deepEqual(resourceFact("state", "shut off"), ["state", "shut off"]);
  assert.deepEqual(resourceFact("memoryBytes", ""), ["memoryBytes", ""]);
});

// A percentage sits on a 0–100% scale: a flat 9% is drawn near the floor, not
// stretched to fill the box, and a dashed line marks the busy mark.
test("a map sparkline of a percentage is drawn on 0-100% with a busy line", () => {
  const ys = (html) =>
    html.match(/points="([^"]+)"/)[1].split(" ").map((p) => Number(p.split(",")[1]));
  const calm = tinySpark([9, 9, 9], "#000", { label: "CPU", percent: true });
  const pegged = tinySpark([95, 95, 95], "#000", { label: "CPU", percent: true });
  assert.ok(ys(calm)[0] > 15, `9% at y=${ys(calm)[0]}, want near the floor (17)`);
  assert.ok(ys(pegged)[0] < 4, `95% at y=${ys(pegged)[0]}, want near the top`);
  assert.match(calm, /stroke-dasharray/);
  assert.match(calm, new RegExp(`title="CPU last hour 9%–9% · scale 0–100% · dashed line ${BUSY_PERCENT}%"`));
  const rate = tinySpark([1, 4, 2], "#000", { label: "NET↓", format: (v) => `${v} B/s` });
  assert.doesNotMatch(rate, /stroke-dasharray/);
  assert.match(rate, /title="NET↓ last hour 1 B\/s–4 B\/s · scale 0 to peak"/);
  assert.equal(tinySpark([5], "#000", { percent: true }), "");
});

// A minimal table as the parsed page holds it: headers, then rows of cells.
function cardTable(headers, rows) {
  const cell = (colSpan = 1) => ({ colSpan, dataset: {} });
  const body = rows.map((spans) => ({ children: spans.map(cell) }));
  return {
    table: {
      querySelectorAll: (selector) =>
        selector === "thead th" ? headers.map((text) => ({ textContent: ` ${text} ` })) : body,
    },
    body,
  };
}

// On a phone the header row is hidden, so each card value names its column.
test("each cell of a card table carries its column's label", () => {
  const { table, body } = cardTable(["", "Resource", "Health", "Actions"], [[1, 1, 1, 1], [4]]);
  labelCardCells({ querySelectorAll: (selector) => (selector === "table.table-cards" ? [table] : []) });
  assert.deepEqual(
    body[0].children.map((c) => c.dataset.label),
    [undefined, "Resource", "Health", "Actions"],
  );
  assert.equal(body[1].children[0].dataset.label, undefined, "an empty-state row spans the table");
});

// Each axis label sits on the height its value is drawn at (y = 118 - v/top *
// 112 of a 120-high viewBox), which is also where .chart-grid strikes a line.
test("a chart's axis labels sit on the heights their values are drawn at", () => {
  const html = chartAxis(200, (v) => `${v}`);
  const placed = [...html.matchAll(/top:([\d.]+)%">(\d+)</g)].map((m) => [Number(m[2]), Number(m[1])]);
  assert.equal(placed.length, 5);
  for (const [value, top] of placed) {
    const drawnAt = ((118 - (value / 200) * 112) / 120) * 100;
    assert.ok(Math.abs(top - drawnAt) < 0.01, `${value} labelled at ${top}%, drawn at ${drawnAt}%`);
  }
  assert.deepEqual(placed.map(([, top]) => top), [5, 28.33, 51.67, 75, 98.33]);
});

// A ping rule carries its probe: the gateway by name alone, anything else
// with the address typed for it. Other readings carry none.
test("a ping reading's probe comes from its name and the address typed", () => {
  assert.deepEqual(pingProbe("ping_loss_core1", " 10.0.0.1 "), { name: "core1", address: "10.0.0.1" });
  assert.deepEqual(pingProbe("ping_rtt_gw", "10.0.0.1"), { name: "gw", gateway: true });
  assert.equal(pingProbe("cpu", "10.0.0.1"), undefined);
  assert.equal(pingProbe("ping_loss_", "10.0.0.1"), undefined);
});
