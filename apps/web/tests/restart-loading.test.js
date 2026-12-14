import assert from "node:assert/strict";
import test from "node:test";

import { setLang, translateLive } from "../src/i18n.js";
import { loadApp } from "./app-harness.js";

const { chart, networkChart, utilizationPage, state } = await loadApp([
  "chart",
  "networkChart",
  "utilizationPage",
  "state",
]);

const LOADING = "Reading the last day back after a restart";
const point = (minute) => ({
  timestamp: `2026-12-14T05:${minute}:00Z`,
  count: 6,
  hosts: 1,
  cpu: 20,
  memory: 40,
  disk: 30,
  networkRxRate: 1000,
  networkTxRate: 500,
});

// Right after a restart the server answers before it has read the last day
// back; until it has, a fleet chart covers minutes and says why.
test("the fleet charts say the day is still loading while the server says so", () => {
  state.liveMetricSeries = [point("10"), point("11")];
  state.metricMinutes = 60;
  state.liveMetricSeriesLoading = true;
  assert.match(chart(), new RegExp(LOADING));
  assert.match(networkChart(), new RegExp(LOADING));
  state.liveMetricSeriesLoading = false;
  assert.doesNotMatch(chart(), new RegExp(LOADING));
  assert.doesNotMatch(networkChart(), new RegExp(LOADING));
});

test("rightsizing says the day is loading rather than that no node is idle", () => {
  const node = { id: "node-1", name: "node-1", type: "node", state: "idle", cpu: 1, memory: 1, disk: 1, network: 0, cores: 8, coresUsed: 0, memoryBytes: 1, memUsedBytes: 0, avgCpu: 0, avgMemory: 0, recommendation: "pending" };
  const fleet = { nodes: 1, coresTotal: 8, coresUsed: 0, cpu: 1, memTotalBytes: 1, memUsedBytes: 0, memory: 1, disk: 1, idle: 0, saturated: 0, reclaim: 0, scale: 0, reclaimCores: 0, reclaimMemBytes: 0 };
  state.utilTab = "rightsizing";
  state.liveUtilization = { fleet, nodes: [node], groups: [], series: [], forecast: [], loading: true };
  const loading = utilizationPage();
  assert.match(loading, new RegExp(LOADING));
  assert.doesNotMatch(loading, /No sustained-idle nodes/);
  state.liveUtilization = { ...state.liveUtilization, loading: false, nodes: [{ ...node, recommendation: "ok" }] };
  assert.match(utilizationPage(), /No sustained-idle nodes/);
});

test("the loading note reads in Korean", () => {
  setLang("ko");
  try {
    assert.notEqual(translateLive(LOADING), LOADING);
  } finally {
    setLang("en");
  }
});
