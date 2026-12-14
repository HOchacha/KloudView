import assert from "node:assert/strict";
import test from "node:test";

import { setLang, translateLive } from "../src/i18n.js";
import { METRIC_HELP } from "../src/metric-help.js";
import { loadApp } from "./app-harness.js";

const { chart, networkChart, resourceTrend, liveResourceKpis, state } = await loadApp([
  "chart",
  "networkChart",
  "resourceTrend",
  "liveResourceKpis",
  "state",
]);

const point = (minute, hosts) => ({
  timestamp: `2026-12-14T05:${minute}:00Z`,
  count: hosts * 6,
  hosts,
  cpu: 20,
  memory: 40,
  disk: 30,
  networkRxRate: 1000,
  networkTxRate: 500,
});

test("the fleet charts say how many hosts and what bucket the newest point is", () => {
  state.liveMetricSeries = [point("10", 43), point("11", 43)];
  state.metricMinutes = 60;
  assert.match(chart(), /43 hosts · 1-minute average/);
  assert.doesNotMatch(chart(), /samples in bucket/);
  assert.match(networkChart(), /43 hosts · 1-minute average · peak /);
  state.metricMinutes = 360;
  assert.match(chart(), /43 hosts · 5-minute average/);
});

test("each metric card opens its explanation from a ?", () => {
  state.liveMetricSeries = [point("10", 43), point("11", 43)];
  state.liveMetrics = { count: 43, cpuAvg: 20, cpuMax: 60, memoryAvg: 40, memoryMax: 70, diskAvg: 30, diskMax: 80, networkRxRate: 1, networkTxRate: 1 };
  state.metricHelpOpen = "";
  const kpis = liveResourceKpis();
  assert.match(kpis, /data-action="toggle-metric-help" data-help="live"/);
  assert.doesNotMatch(kpis, /How the live tiles are computed/);
  state.metricHelpOpen = "live";
  assert.match(liveResourceKpis(), /How the live tiles are computed/);
  state.metricHelpOpen = "";
});

test("a VM's trend draws no disk line, a node's does", () => {
  const samples = [
    { timestamp: "2026-12-14T05:10:00Z", cpu: 10, memory: 20, disk: 0, networkRx: 0, networkTx: 0 },
    { timestamp: "2026-12-14T05:10:10Z", cpu: 12, memory: 21, disk: 0, networkRx: 100, networkTx: 100 },
  ];
  const disk = /<i style="background:#f2b84b"><\/i>Disk/;
  assert.doesNotMatch(resourceTrend(samples, { id: "vm-1", type: "vm" }), disk);
  assert.doesNotMatch(resourceTrend(samples, { id: "ctr-1", type: "container" }), disk);
  const node = resourceTrend(samples, { id: "node-1", type: "node" });
  assert.match(node, disk);
  assert.match(node, /data-help="trend"/);
});

test("every metric explanation and caption reads in Korean", () => {
  const strings = Object.values(METRIC_HELP).flatMap((help) => [help.title, ...help.points]);
  strings.push("How is this computed?");
  setLang("ko");
  try {
    for (const text of strings) assert.notEqual(translateLive(text), text, text);
    assert.equal(translateLive("43 hosts · 1-minute average"), "호스트 43개 · 1분 평균");
    assert.equal(translateLive("43 hosts · 5-minute average · peak 1.2 MB/s"), "호스트 43개 · 5분 평균 · 최대 1.2 MB/s");
    assert.equal(translateLive("1-minute average · peak 3 KB/s"), "1분 평균 · 최대 3 KB/s");
  } finally {
    setLang("en");
  }
});
