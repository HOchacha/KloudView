import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";

const { judgementSheetsPage, judgementSheetPage, setLang, state, stepJudgementConfirm, translateLive } =
  await loadApp([
    "judgementSheetsPage",
    "judgementSheetPage",
    "setLang",
    "state",
    "stepJudgementConfirm",
    "translateLive",
  ]);

// A judged day as the list sends it: the counts are of the rows this reader
// may see, and `confirmation` is absent until somebody signs the day off.
const day = (fields = {}) => ({
  date: "2026-12-23",
  from: "2026-12-22T09:00+09:00",
  to: "2026-12-23T09:00+09:00",
  timezone: "Asia/Seoul",
  generatedAt: "2026-12-23T00:05:00Z",
  status: "generated",
  failureReason: "",
  rows: 12,
  counts: { abnormal: 3, pending: 1, no_status: 3, normal: 5 },
  ...fields,
});

const rule = (fields = {}) => ({
  id: "cpu-high",
  name: "CPU high",
  metric: "cpu",
  operator: ">",
  threshold: 90,
  duration: "5m",
  severity: "warning",
  ...fields,
});

// One resource judged against one check item, with the evidence behind it.
const row = (fields = {}) => ({
  resourceId: "hv-01",
  resource: "hv-01",
  resourceType: "hypervisor",
  check: "cpu-high",
  metric: "cpu",
  unit: "percent",
  rule: rule(),
  verdict: "normal",
  reason: "within_threshold",
  max: 12,
  maxAt: "2026-12-22T11:03+09:00",
  over: [],
  silenced: [],
  gapMinutes: 0,
  coveragePercent: 100,
  collectionFailed: false,
  collectionFailedBefore: false,
  ...fields,
});

function drawDays(days) {
  state.liveJudgementSheets = days;
  state.pager = {};
  state.sorts = {};
  return judgementSheetsPage();
}

function drawSheet(rows, sheetFields = {}, { verdict = "all", expanded = [], fullyVisible } = {}) {
  const sheet = {
    ...day(),
    rows,
    ...sheetFields,
  };
  delete sheet.counts;
  state.judgementSheetDate = sheet.date;
  state.judgementVerdict = verdict;
  state.judgementExpanded = new Set(expanded);
  state.sorts = {};
  state.judgementSheet = {
    sheet,
    counts: (sheetFields.counts ?? null) || {
      abnormal: rows.filter((r) => r.verdict === "abnormal").length,
      pending: rows.filter((r) => r.verdict === "pending").length,
      no_status: rows.filter((r) => r.verdict === "no_status").length,
      normal: rows.filter((r) => r.verdict === "normal").length,
    },
    ...(fullyVisible === undefined ? {} : { fullyVisible }),
    coverageFloorPercent: 90,
  };
  return judgementSheetPage();
}

const dayRow = (html, date) =>
  new RegExp(`<tr data-judgement-date="${date}">(.*?)</tr>`, "s").exec(html)[1];

// The list answers "which day needs looking at, and has anybody signed it off"
// before the reader opens anything.
test("the day list shows a day's verdict counts and its confirmation state", () => {
  const html = drawDays([
    day({ confirmation: { by: "admin", at: "2026-12-23T01:00:00Z", note: "확인" } }),
    day({ date: "2026-12-22" }),
  ]);
  const confirmed = dayRow(html, "2026-12-23");
  // Abnormal, pending, no status, normal, then the rows judged.
  assert.deepEqual(
    [...confirmed.matchAll(/<td class="num[^"]*">(\d+)<\/td>/g)].map((m) => m[1]),
    ["3", "1", "3", "5", "12"],
  );
  // A count worth acting on carries its tone; a zero stays dim.
  assert.match(confirmed, /<td class="num critical">3<\/td>/);
  assert.match(
    drawDays([day({ counts: { abnormal: 0, pending: 0, no_status: 0, normal: 9 } })]),
    /<td class="num muted">0<\/td>/,
  );
  assert.match(confirmed, /<span class="status-pill ok">Confirmed<\/span>/);
  assert.match(confirmed, /admin/);
  // The day nobody has signed off says so, rather than saying nothing.
  assert.match(dayRow(html, "2026-12-22"), /<span class="status-pill warn">Awaiting confirmation<\/span>/);
  assert.doesNotMatch(dayRow(html, "2026-12-22"), /Confirmed</);
});

// A day that could not be judged has to be visible as such: absent, it reads
// as a day nothing was wrong on.
test("a failed day is on the list with the reason it failed", () => {
  const html = drawDays([
    day({ date: "2026-12-21", status: "failed", failureReason: "metric history unavailable", rows: 0, counts: { abnormal: 0, pending: 0, no_status: 0, normal: 0 } }),
  ]);
  const failed = dayRow(html, "2026-12-21");
  assert.match(failed, /<span class="status-pill critical">Generation failed<\/span>/);
  assert.match(failed, /metric history unavailable/);
});

const verdictCells = (html) =>
  [...html.matchAll(/<td class="(?:critical|warn|unknown|ok)"><i class="dot"><\/i>([^<]+)</g)].map((m) => m[1]);

// 이상 and 판정 대기 are the rows a person has to act on, so they lead whatever
// order the resources came back in.
test("the sheet puts abnormal and pending rows first", () => {
  const html = drawSheet([
    row({ check: "normal-check", verdict: "normal", reason: "within_threshold" }),
    row({ check: "no-status-check", verdict: "no_status", reason: "never_reported", max: null, maxAt: "" }),
    row({ check: "pending-check", verdict: "pending", reason: "silenced_breach" }),
    row({ check: "cpu-high", verdict: "abnormal", reason: "over_threshold" }),
  ]);
  assert.deepEqual(verdictCells(html), ["Abnormal", "Pending judgement", "No status", "Normal"]);
  setLang("ko");
  try {
    assert.deepEqual(
      ["Abnormal", "Pending judgement", "No status", "Normal"].map(translateLive),
      ["이상", "판정 대기", "상태 없음", "정상"],
    );
  } finally {
    setLang("en");
  }
});

test("the verdict filter narrows the sheet to the rows holding it", () => {
  const rows = [
    row({ check: "cpu-high", verdict: "abnormal", reason: "over_threshold" }),
    row({ check: "normal-check", verdict: "normal", reason: "within_threshold" }),
    row({ check: "pending-check", verdict: "pending", reason: "silenced_breach" }),
  ];
  assert.equal(verdictCells(drawSheet(rows)).length, 3);
  const narrowed = drawSheet(rows, {}, { verdict: "abnormal" });
  assert.deepEqual(verdictCells(narrowed), ["Abnormal"]);
  // The chip that is lit says what is being shown, and the counts stay whole.
  assert.match(narrowed, /<button class="filter-chip active" data-judgement-verdict="abnormal">/);
  assert.match(narrowed, /data-judgement-verdict="normal">Normal <span class="count-badge">1<\/span>/);
  // A verdict no row holds is a narrowed view, not an empty day.
  assert.match(drawSheet(rows, {}, { verdict: "no_status" }), /No row holds this verdict/);
});

// A reader must be able to explain a verdict from the row alone, so the
// evidence the judgement was read from unfolds under it.
test("a row unfolds to the evidence its verdict was read from", () => {
  const judged = row({
    verdict: "abnormal",
    reason: "over_threshold",
    max: 95,
    over: [{ from: "2026-12-22T11:00+09:00", to: "2026-12-22T11:06+09:00", minutes: 6 }],
    gapMinutes: 10,
    coveragePercent: 99.3,
  });
  const folded = drawSheet([judged]);
  assert.match(folded, /data-judgement-row="hv-01\|cpu-high"[^>]*aria-expanded="false"/);
  assert.doesNotMatch(folded, /2026-12-22 11:00/);

  const open = drawSheet([judged], {}, { expanded: ["hv-01|cpu-high"] });
  assert.match(open, /aria-expanded="true"/);
  // The stretch the condition held, written in the sheet's own zone.
  assert.match(open, /2026-12-22 11:00 → 2026-12-22 11:06 · 6m/);
  // The rule as it stood on the day, and how much of the period went missing.
  assert.match(open, /cpu &gt; 90% · 5m · warning/);
  assert.match(open, /<label>Uncollected<\/label><span class="mono" data-i18n-skip>10m</);
  assert.match(open, /<label>Collected<\/label><span class="mono" data-i18n-skip>99\.3%</);
});

// The sheet is the signed record of a day, so a confirmed one names who stands
// behind it and offers no way to sign it again.
test("a confirmed sheet names who confirmed it and drops the confirm button", () => {
  const rows = [row({ verdict: "abnormal", reason: "over_threshold" })];
  assert.match(drawSheet(rows), /data-action="confirm-judgement-sheet"/);

  const confirmed = drawSheet(rows, {
    confirmation: { by: "admin", at: "2026-12-23T01:00:00Z", note: "야간 점검 완료" },
  });
  assert.doesNotMatch(confirmed, /data-action="confirm-judgement-sheet"/);
  assert.match(confirmed, /<label>Confirmed by<\/label><span data-i18n-skip>admin<\/span>/);
  assert.match(confirmed, /야간 점검 완료/);
  // The spreadsheet of the day stays available after it is signed off.
  assert.match(confirmed, /data-action="export-judgement-sheet"/);
});

// Signing a day off stands behind every row the sheet holds, including the
// rows this reader's scope keeps off their screen. The server refuses such a
// confirmation, so the console says why rather than offering a button that
// fails when it is pressed.
test("a day the reader sees only part of cannot be confirmed from the console", () => {
  const rows = [row({ verdict: "abnormal", reason: "over_threshold" })];
  const reason = "This day judges resources outside your scope, so it cannot be signed off here";
  const partial = drawSheet(rows, {}, { fullyVisible: false });
  assert.doesNotMatch(partial, /data-action="confirm-judgement-sheet"/);
  assert.match(partial, new RegExp(`<button class="btn" disabled title="${reason}">Confirm sheet</button>`));
  // And the confirmation card gives the reason, not just a dead button.
  assert.match(partial, new RegExp(`<div class="field-hint">${reason}</div>`));
  // A reader who sees the whole day signs it off as before.
  const whole = drawSheet(rows, {}, { fullyVisible: true });
  assert.match(whole, /data-action="confirm-judgement-sheet"/);
  assert.doesNotMatch(whole, /disabled/);
  setLang("ko");
  try {
    assert.equal(
      translateLive(reason),
      "이 날짜에는 권한 범위 밖의 리소스가 포함되어 있어 여기서 확인할 수 없습니다",
    );
  } finally {
    setLang("en");
  }
});

// A day that could not be judged holds no judgement to stand behind, and the
// server refuses to sign one off: signing it would freeze the day unjudged.
test("a failed day offers no way to confirm it", () => {
  const failed = drawSheet([], { status: "failed", failureReason: "the metric history could not be read" });
  assert.doesNotMatch(failed, /data-action="confirm-judgement-sheet"/);
  assert.match(failed, /disabled title="This day could not be judged, so there is nothing to sign off"/);
  setLang("ko");
  try {
    assert.equal(
      translateLive("This day could not be judged, so there is nothing to sign off"),
      "이 날짜는 판정하지 못해 확인할 내용이 없습니다",
    );
  } finally {
    setLang("en");
  }
});

// A failed day reports the class of its failure, which the console reads in
// either language. The error behind it never leaves the server's log.
test("a failed day's reason is written as text the console can translate", () => {
  const html = drawDays([
    day({ status: "failed", failureReason: "the metric history could not be read", rows: 0, counts: { abnormal: 0, pending: 0, no_status: 0, normal: 0 } }),
  ]);
  assert.match(dayRow(html, "2026-12-23"), /<div class="muted">the metric history could not be read<\/div>/);
  setLang("ko");
  try {
    assert.equal(translateLive("the metric history could not be read"), "메트릭 이력을 읽지 못했습니다");
    assert.equal(translateLive("the day took too long to read"), "점검 기간을 읽는 데 시간이 너무 오래 걸렸습니다");
    assert.equal(translateLive("the day could not be judged"), "이 날짜를 판정하지 못했습니다");
  } finally {
    setLang("en");
  }
});

// Stands in for the server: answers each request with the next reply in turn
// and records what was sent.
function server(...replies) {
  const sent = [];
  globalThis.fetch = async (path, options) => {
    sent.push({ path, body: options?.body });
    const [status, payload] = replies.shift();
    return { ok: status < 400, status, json: async () => payload };
  };
  return sent;
}

// A confirmation stands behind one judgement of a day, so the console sends the
// version it had on screen rather than signing whatever the day holds now.
test("confirming sends the version of the day the console read", async () => {
  const sheet = { ...day(), rows: [row()] };
  const sent = server([200, { sheet, counts: {}, fullyVisible: true }]);
  const step = await stepJudgementConfirm("2026-12-23", sheet.generatedAt, "야간 점검 확인");
  assert.equal(step.changed, undefined);
  assert.equal(step.confirmed.sheet.date, "2026-12-23");
  assert.equal(sent[0].path, "/api/v1/judgement-sheets/2026-12-23/confirm");
  assert.deepEqual(JSON.parse(sent[0].body), {
    generatedAt: "2026-12-23T00:05:00Z",
    note: "야간 점검 확인",
  });
});

// A day judged again while it was open holds rows this reader never checked.
// The server refuses it, and the console reads the day again so that what is on
// screen is what a second press would sign.
test("a day judged again since it was read is read again, not signed", async () => {
  const judgedAgain = { ...day(), generatedAt: "2026-12-23T02:30:00Z", rows: [row()] };
  const sent = server(
    [409, { error: { code: "sheet_changed", message: "the sheet changed; read it again and confirm" } }],
    [200, { sheet: judgedAgain, counts: {}, fullyVisible: true }],
  );
  state.judgementSheetDate = "2026-12-23";
  const step = await stepJudgementConfirm("2026-12-23", "2026-12-23T00:05:00Z", "야간 점검 확인");
  assert.equal(step.changed, true);
  assert.equal(step.confirmed, undefined);
  assert.deepEqual(
    sent.map((request) => request.path),
    ["/api/v1/judgement-sheets/2026-12-23/confirm", "/api/v1/judgement-sheets/2026-12-23"],
  );
  // The version now on screen is the one that was judged again.
  assert.equal(state.judgementSheet.sheet.generatedAt, "2026-12-23T02:30:00Z");
  // And the reader is told, in either language, what happened and what to do.
  const title = "The sheet changed";
  const detail =
    "This day was judged again while it was open. The sheet has been read again; read it and confirm.";
  setLang("ko");
  try {
    assert.equal(translateLive(title), "판정표가 변경되었습니다");
    assert.equal(
      translateLive(detail),
      "이 날짜는 열려 있는 동안 다시 판정되었습니다. 판정표를 다시 불러왔으니 내용을 읽고 다시 확인하세요.",
    );
  } finally {
    setLang("en");
  }
});

// Any other refusal is the reader's to see, not something to swallow as a
// version that moved.
test("a confirmation refused for another reason is raised", async () => {
  server([409, { error: { code: "sheet_confirmed", message: "the sheet for 2026-12-23 is already confirmed" } }]);
  await assert.rejects(
    stepJudgementConfirm("2026-12-23", "2026-12-23T00:05:00Z", ""),
    /already confirmed/,
  );
});

// A resource names itself to the agent, a rule is named by an operator and the
// note is typed by whoever signed the day off: all three reach the page as
// text, never as markup.
test("names, rule names and the confirmation note are written as text", () => {
  const html = drawSheet(
    [
      row({
        resource: "<img src=x>hv",
        resourceId: "<img src=x>hv",
        verdict: "abnormal",
        reason: "over_threshold",
        rule: rule({ name: "<b>CPU high" }),
        over: [{ from: "2026-12-22T11:00+09:00", to: "2026-12-22T11:06+09:00", minutes: 6 }],
      }),
    ],
    { confirmation: { by: "<b>admin", at: "2026-12-23T01:00:00Z", note: "<img src=x>ok" } },
    { expanded: ["<img src=x>hv|cpu-high"] },
  );
  assert.doesNotMatch(html, /<img|<b>/);
  assert.match(html, /&lt;img src=x&gt;hv/);
  assert.match(html, /&lt;b&gt;CPU high/);
  assert.match(html, /&lt;b&gt;admin/);
  assert.match(html, /&lt;img src=x&gt;ok/);

  // The same three on the list screen.
  const list = drawDays([
    day({ status: "failed", failureReason: "<img src=x>broken", confirmation: { by: "<b>admin", at: "2026-12-23T01:00:00Z", note: "<img src=x>ok" } }),
  ]);
  assert.doesNotMatch(list, /<img|<b>/);
  assert.match(list, /&lt;img src=x&gt;broken/);
});
