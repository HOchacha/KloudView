import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
// The page draws with the harness copy of i18n.js, so the language is set there.
const { fleetPage, setLang, state, translateLive } = await loadApp(["fleetPage", "setLang", "state", "translateLive"]);

const agent = (fields) => ({ id: "agent-node-01", hostname: "node-01", status: "online", version: "1.0.0", ...fields });

function inKorean(fn) {
  setLang("ko");
  try {
    return fn();
  } finally {
    setLang("en");
  }
}

// A node whose clock is off has its samples refused or charted at the wrong
// time. The Agents page says so on that node, in either language.
test("an agent whose clock is off says by how much and which way", () => {
  state.liveInventories = [];
  state.liveAgents = [agent({ clockOffsetSeconds: 754, clockSkewed: true })];
  assert.match(fleetPage(), /Clock 12m 34s ahead of the server/);
  state.liveAgents = [agent({ clockOffsetSeconds: -3720, clockSkewed: true })];
  assert.match(fleetPage(), /Clock 1h 2m behind the server/);
  // In Korean the page is drawn with Korean units and the walker that
  // translates it does the rest.
  const note = (html) => html.match(/<div class="warn" title="([^"]*)">([^<]*)<\/div>/).slice(1).map((text) => translateLive(text.replaceAll("&#39;", "'")));
  const [title, text] = inKorean(() => note(fleetPage()));
  assert.equal(text, "시계가 서버보다 1시간 2분 느림");
  assert.equal(title, "서버 시계와 5분 넘게 차이 나는 샘플은 거부되거나 잘못된 시각에 그려집니다. 이 노드의 시간 동기화를 확인하세요.");
});

test("an agent within tolerance shows no clock note", () => {
  state.liveInventories = [];
  state.liveAgents = [agent({ clockOffsetSeconds: 2, clockSkewed: false }), agent({ id: "agent-node-02" })];
  assert.doesNotMatch(fleetPage(), /Clock /);
});
