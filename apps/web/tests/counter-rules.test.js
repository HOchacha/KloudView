import assert from "node:assert/strict";
import test from "node:test";

import { setLang, translateLive } from "../src/i18n.js";
import { loadApp } from "./app-harness.js";

const { alertRuleFields, ruleCondition, state } = await loadApp(["alertRuleFields", "ruleCondition", "state"]);

state.metricCatalog = [
  { name: "cpu", unit: "percent", label: "CPU", hint: "" },
  { name: "oom_kills", unit: "count", label: "OOM kills", hint: "", cumulative: true },
];

const increasedOption = (html) => html.match(/<option value="increased"[^>]*>/)[0];

test("the rule form offers 'rose by more than' only on a cumulative reading", () => {
  assert.match(increasedOption(alertRuleFields({ metric: "cpu" })), /hidden disabled/);
  assert.doesNotMatch(increasedOption(alertRuleFields({ metric: "oom_kills", operator: "increased" })), /hidden/);
  assert.match(increasedOption(alertRuleFields({ metric: "oom_kills", operator: "increased" })), /selected/);
});

test("an increased rule reads as a rise in the rules table, in English and Korean", () => {
  const html = ruleCondition({ metric: "oom_kills", operator: "increased", threshold: 0, duration: "0s" });
  assert.match(html, /Δ &gt; 0/);
  const sentence = "Fires when OOM kills rose by more than 0 since the previous sample, for 0s";
  assert.ok(html.includes(sentence), html);
  setLang("ko");
  try {
    assert.equal(translateLive(sentence), "OOM 종료이(가) 직전 샘플보다 0 넘게 늘어난 상태가 0s 동안 이어지면 발동");
    assert.equal(translateLive("Δ rose by more than"), "Δ 증가량 초과");
    assert.equal(translateLive("NIC CRC errors, per NIC"), "NIC별 CRC 오류");
  } finally {
    setLang("en");
  }
});
