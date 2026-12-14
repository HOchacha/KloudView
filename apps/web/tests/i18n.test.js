import assert from "node:assert/strict";
import test from "node:test";

import {
  formatClock,
  formatDate,
  formatDateTime,
  formatTime,
  formatWhen,
  localTimes,
  setLang,
  translateFragment,
  translateLive,
} from "../src/i18n.js";

// Times are read in the browser's zone; pin one so the expected text is fixed.
process.env.TZ = "Asia/Seoul";

const AT = "2026-12-14T05:17:29Z"; // 14:17:29 in Seoul

function inLang(lang, fn) {
  setLang(lang);
  try {
    return fn();
  } finally {
    setLang("en");
  }
}

test("times follow the console language, on a 24-hour clock", () => {
  const all = () => [formatDateTime(AT), formatDate(AT), formatTime(AT), formatClock(AT)];
  assert.deepEqual(inLang("en", all), ["12/14/2026, 14:17:29", "12/14/2026", "14:17:29", "14:17"]);
  assert.deepEqual(inLang("ko", all), ["2026. 12. 14. 14:17:29", "2026. 12. 14.", "14:17:29", "14:17"]);
});

test("the hour after midnight is 00, not 24", () => {
  assert.equal(formatTime("2026-12-13T15:05:00Z"), "00:05:00");
});

test("a missing or unreadable time reads as a dash", () => {
  for (const value of [null, undefined, "", "not a time"]) {
    assert.equal(formatDateTime(value), "—");
    assert.equal(formatWhen(value), "—");
  }
});

test("a list entry shows the time alone only when it is today", () => {
  const now = new Date();
  assert.equal(formatWhen(now.toISOString()), formatTime(now));
  assert.equal(formatWhen("2026-11-12T10:03:34Z"), "11/12, 19:03");
  assert.equal(inLang("ko", () => formatWhen("2026-11-12T10:03:34Z")), "11. 12. 19:03");
});

test("an alert's UTC timestamp is shown local and still translates", () => {
  const summary =
    "last seen 2026-11-12T10:03:34Z, final cpu 1.0% memory 2.0% disk 3.0%; no other node went silent — suspect this host";
  assert.equal(
    localTimes(summary),
    "last seen 11/12/2026, 19:03:34, final cpu 1.0% memory 2.0% disk 3.0%; no other node went silent — suspect this host",
  );
  assert.equal(
    inLang("ko", () => translateLive(localTimes(summary))),
    "마지막 수신 2026. 11. 12. 19:03:34, 최종 CPU 1.0% 메모리 2.0% 디스크 3.0%; 동시에 중단된 노드 없음 — 이 호스트 자체 문제로 추정",
  );
});

test("sentences that embed a formatted time translate in Korean", () => {
  const rows = inLang("ko", () => {
    const at = formatDateTime(AT);
    return [
      `Only logins and kernel activity stream in as lines. The counts beside the list are every entry the node logged in this window — read the rest from the node. Held since ${at}.`,
      `Last update ${formatTime(AT)}`,
      `Observed ${at}`,
      `Expires ${at}`,
      `to ${at}`,
    ].map(translateLive);
  });
  assert.deepEqual(rows, [
    "로그인과 커널 활동만 줄 단위로 들어옵니다. 목록 옆의 개수는 이 구간에 노드가 기록한 모든 항목이며, 나머지는 노드에서 읽어 오세요. 2026. 12. 14. 14:17:29부터 보관 중입니다.",
    "최종 갱신 14:17:29",
    "수집 시각 2026. 12. 14. 14:17:29",
    "만료 2026. 12. 14. 14:17:29",
    "~ 2026. 12. 14. 14:17:29",
  ]);
});

test("the pager, topbar, and missing-page view have Korean", () => {
  const strings = [
    "Page 1 of 7045",
    "LIVE",
    "Theme",
    "Language",
    "Page not found",
    "This view is unavailable",
    "This view is unavailable. Use the sidebar to navigate.",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  assert.equal(ko[0], "1 / 7045 페이지");
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
});

// The walker translates title and aria-label as well as text; a title that
// embeds a time ("Last update 14:17:29") needs the same patterns text gets.
test("attributes translate through patterns, not only exact entries", () => {
  const attrs = { title: "Last update 14:17:29", "aria-label": "Theme" };
  const el = {
    getAttribute: (name) => attrs[name] ?? null,
    setAttribute: (name, value) => {
      attrs[name] = value;
    },
  };
  setLang("ko");
  globalThis.NodeFilter = { SHOW_TEXT: 4 };
  globalThis.document = { createTreeWalker: () => ({ nextNode: () => false }) };
  try {
    translateFragment({ querySelectorAll: () => [el] });
  } finally {
    delete globalThis.document;
    delete globalThis.NodeFilter;
    setLang("en");
  }
  assert.deepEqual(attrs, { title: "최종 갱신 14:17:29", "aria-label": "테마" });
});

test("the log page's history controls have Korean", () => {
  const strings = [
    "Last 7 days",
    "Last 14 days",
    "Custom range",
    "From",
    "To",
    "The log history cannot be read right now. Showing what this server has held in memory since it started.",
    "Only logins and kernel activity stream in as lines. The counts beside the list are every entry the node logged in this window — read the rest from the node. Kept for 14 days.",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  assert.equal(ko[1], "최근 14일");
  assert.match(ko[6], /14일 동안 보관합니다\.$/);
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
});

test("the log count readings and their rule preview have Korean", () => {
  const strings = [
    "Journal: error",
    "Failed logins",
    "Kernel I/O errors",
    "Entries the node's own journal logged at this priority within the rule's duration. Container output is not counted.",
    "Failed SSH passwords and failed sudo, su and login authentications within the rule's duration, read from the access lines the node streams.",
    "Kernel lines reporting an I/O error within the rule's duration.",
    "Fires when Failed logins within 10m is >= 20",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  assert.equal(ko[6], "10m 동안 로그인 실패이(가) 20 이상이면 발동");
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
});

test("a silence's reason, notice and alerts have Korean", () => {
  const ko = inLang("ko", () =>
    ["NOTICE NO.", "Notice no.", "Enter why alerts are being silenced", "Alerts during · Rack 8", "No alert was open during this window"].map(translateLive),
  );
  assert.deepEqual(ko, ["공지 번호", "공지 번호", "알림을 무음 처리하는 사유를 입력하세요", "무음 기간의 알림 · Rack 8", "이 기간에 열려 있던 알림이 없습니다"]);
});
