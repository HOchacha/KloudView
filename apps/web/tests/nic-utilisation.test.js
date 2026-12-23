import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
const { liveResourceDetailPage, networkTab, setLang, state, translateLive } = await loadApp([
  "liveResourceDetailPage",
  "networkTab",
  "setLang",
  "state",
  "translateLive",
]);

// eno1 moves the most bytes and is on a 10 Gb/s link; eno2 is quieter and is
// the port closest to full. eno3's agent reported no speed at all.
const host = {
  id: "hv-1",
  name: "hv-1",
  type: "hypervisor",
  groupIds: [],
  rx: 300_000_000,
  tx: 2000,
  guests: { rx: 0, tx: 0 },
  guestCount: 0,
  hostOwn: { rx: 0, tx: 0 },
  local: { rx: 0, tx: 0 },
  peakUtilisation: 80,
  uplinks: [
    { name: "eno1", rx: 200_000_000, tx: 1000, speed: 1_250_000_000, utilisation: 16 },
    { name: "eno2", rx: 100_000_000, tx: 1000, speed: 125_000_000, utilisation: 80 },
    { name: "eno3", rx: 10, tx: 10 },
  ],
};

function drawNetwork(nodes, focus = "hv-1") {
  state.netGroup = "";
  state.netFocus = focus;
  state.liveNetwork = { groups: [], nodes, topGuests: [], guests: [], focus, at: Date.now() };
  return networkTab();
}

// The console's only network figure was rx+tx, which on a full-duplex link
// reads up to twice the load the switch port carries. A NIC is now shown
// against its own link.
test("each uplink shows its link speed and the share of it in use", () => {
  const html = drawNetwork([host]);
  const rows = [...html.matchAll(/<tr><td class="mono" data-i18n-skip>(eno\d)<\/td>(.*?)<\/tr>/g)];
  assert.equal(rows.length, 3);
  const [eno1, eno2, eno3] = rows.map((row) => row[2]);
  assert.match(eno1, /10 Gb\/s/);
  assert.match(eno1, /16\.0%/);
  assert.match(eno2, /1 Gb\/s/);
  assert.match(eno2, /80\.0%/);
  // 80% of a port is worth noticing; 16% is not.
  assert.match(eno2, /class="mono num warn"/);
  assert.match(eno1, /class="mono num ok"/);
});

// An agent too old to read the link, or a NIC with no carrier, measured no
// capacity. Showing 0% there would promise headroom nobody saw.
test("a NIC whose agent reports no speed reads as a dash, not 0%", () => {
  const html = drawNetwork([host]);
  const eno3 = /<tr><td class="mono" data-i18n-skip>eno3<\/td>(.*?)<\/tr>/.exec(html)[1];
  assert.equal((eno3.match(/—/g) || []).length, 2);
  assert.doesNotMatch(eno3, />0\.0%</);

  // A whole fleet of older agents shows no utilisation anywhere, not zeros.
  const older = { ...host, peakUtilisation: undefined, uplinks: [{ name: "eno3", rx: 10, tx: 10 }] };
  assert.doesNotMatch(drawNetwork([older]), />0\.0%</);
  // A NIC idle on a link the agent did read is a measured zero, and says so.
  const idle = { ...host, peakUtilisation: 0, uplinks: [{ name: "eno3", rx: 0, tx: 0, speed: 125_000_000, utilisation: 0 }] };
  assert.match(drawNetwork([idle]), />0\.0%</);
});

// The port closest to full is not always the one moving the most bytes: a
// quiet 1 Gb/s uplink fills before a busy 10 Gb/s one.
test("the hosts table ranks throughput and names the fullest link separately", () => {
  const html = drawNetwork([host], "");
  const row = /data-net-node="hv-1">(.*?)<\/tr>/.exec(html)[1];
  assert.match(row, /eno1 · /); // busiest NIC, by bytes
  assert.match(row, /80\.0%/); // fullest link, which is eno2's
  assert.match(html, /<th class="num">Fullest link<\/th>/);
});

test("the link columns and their note read in Korean", () => {
  const html = drawNetwork([host]);
  setLang("ko");
  try {
    assert.equal(translateLive("Link speed"), "링크 속도");
    assert.equal(translateLive("Link used"), "링크 사용률");
    assert.equal(translateLive("Fullest link"), "가장 포화된 링크");
    const note = /<div class="muted" style="margin-top:8px">(Link used[^<]*)</.exec(html)[1];
    assert.notEqual(translateLive(note.replaceAll("&#39;", "'")), note);
  } finally {
    setLang("en");
  }
});

function drawNode(values, samples = 2) {
  state.selectedResource = { id: "hv-1", name: "hv-1", type: "hypervisor", attributes: {} };
  state.liveResources = [state.selectedResource];
  state.liveRelations = [];
  state.liveOverview = { cells: [] };
  state.resourceMetrics = [
    { timestamp: "2026-12-23T00:00:00Z", values: {} },
    { timestamp: "2026-12-23T00:00:10Z", networkRx: 10, networkTx: 10, values },
  ].slice(2 - samples);
  return liveResourceDetailPage();
}

// The same reading on the node's own page: its NICs against their own links.
test("a node's uplink card shows each NIC against its own link", () => {
  const html = drawNode({
    net_rx_eno1: 100, net_tx_eno1: 50, link_speed_eno1: 125_000_000, net_util_eno1: 40,
    net_rx_eno2: 10, net_tx_eno2: 10,
  });
  const card = /Uplinks(.*?)<\/table>/.exec(html)[1];
  assert.match(card, /<th class="num">Link speed<\/th><th class="num">Link used<\/th>/);
  assert.match(card, /1 Gb\/s<\/td><td class="mono num ok" data-i18n-skip>40\.0%/);
  // eno2's agent reported no link, so the page says so rather than 0%.
  assert.match(card, /eno2<\/td>.*?>—<\/td><td class="mono num " data-i18n-skip>—/);
});

// The node KPI adds both directions when it has only one sample to go on. It
// now says so, so nobody reads it as load against the NIC's capacity.
test("a single network figure says it is both directions added", () => {
  assert.match(drawNode({}, 1), /Throughput \(RX\+TX\)/);
  assert.match(drawNode({}, 2), /Receive \/ transmit/);
});
