import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import {
  formatClock,
  formatDate,
  formatDateTime,
  formatTime,
  formatSpan,
  formatWhen,
  localTimes,
  setLang,
  t,
  translateFragment,
  translateLive,
} from "../src/i18n.js";
import { DECLARATION_EVENT_TEXT } from "../src/dr-failover.js";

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
    "Entries the node's own journal logged at this priority within the rule's duration. Container output is not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.",
    "Failed SSH passwords and failed sudo, su and login authentications within the rule's duration, read from the lines the node streams. Any local user can write such a line with logger, so a count is a lead, not proof. Lines the agent's rate cap dropped are not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.",
    "Kernel lines reporting an I/O error within the rule's duration. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.",
    "Fires when Failed logins within 10m is >= 20",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  assert.equal(ko[6], "10m 동안 로그인 실패이(가) 20 이상이면 발동");
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
});

test("the inspection export dialogs have Korean", () => {
  const strings = [
    "Export history",
    "Export config",
    "Import config",
    "Export coverage",
    "Export outages",
    "Export alert history",
    "Export agent outages",
    "Export agent coverage",
    "Export alert config",
    "Import alert config",
    "EXPECTED HOSTS",
    "Include channel secrets",
    "Only an administrator can include them.",
    "ALERT CONFIG FILE",
    "Check file",
    "Import",
    "Replace",
    "Unchanged",
    "Skip",
    "FROM",
    "TO",
    "FORMAT",
    "Download",
    "Import complete",
    "The alert config changed after you checked the file. Nothing was imported.",
    "Below is the plan against the config now. Review it, then import again.",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
});

test("process, port, and mount rules read in Korean", () => {
  const strings = [
    "Process running",
    "Port listening",
    "Mount present",
    "PORTS",
    "MOUNT PATHS",
    "A process name, such as mysqld, or a command-line pattern between slashes, such as /java .*cloudstack/. Fires when no running process matches on a node. Each process raises its own alert.",
    "A protocol and port, such as tcp/3306 or udp/53, or one address, such as tcp/10.0.0.5:443. Fires when nothing listens there on a node. A socket on 0.0.0.0 or :: counts for every address.",
    "An absolute path, such as /var/lib/mysql. Fires when nothing is mounted there on a node.",
    "Add a target to see when this rule fires.",
    "Manage metric thresholds, watched targets, duration, severity, and hierarchy scope",
    "Watched",
    "Watched targets",
    "Since",
    "Present",
    "Absent",
    "Not reported by this agent",
    "Agent update needed",
    "Ping loss, per target",
    "Ping round trip, per target",
    "PROBE ADDRESS",
    "The IPv4 address to ping, such as 10.0.0.1. Every rule on this target name must give the same address. ping_loss_gw and ping_rtt_gw ping the node's default gateway and take no address. Hostnames and IPv6 are not pinged.",
    "Share of 5 ICMP echoes that got no reply, sent every minute to the rule's probe target, such as ping_loss_core1. A target that answers nothing reads 100. No reading while the node refuses the agent ICMP.",
    "Mean reply time of the echoes that came back, in milliseconds, such as ping_rtt_core1. No reading when none came back.",
    "Waiting for the agent to apply its config",
    "The agent refused its config",
    "Unreadable",
    "No service, process, port, mount, or kernel parameter rule applies to this node",
  ];
  const ko = inLang("ko", () => strings.map(translateLive));
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);

  const live = inLang("ko", () =>
    [
      "Fires when any of tcp/3306, tcp/443 is not listening for 5m",
      "Fires when any of mysqld is not running for 1m",
      "Fires when any of /var/lib/mysql is not mounted for 0s",
      "Fires when any of mysql is not active for 5m",
      "port tcp/10.0.0.5:443 is absent",
      "process /java .*cloudstack/ is absent",
      "mount /var/lib/mysql is present",
    ].map(translateLive),
  );
  assert.deepEqual(live, [
    "tcp/3306, tcp/443 중 하나라도 5m 동안 수신 대기하지 않으면 발동",
    "mysqld 중 하나라도 1m 동안 실행 중이 아니면 발동",
    "/var/lib/mysql 중 하나라도 0s 동안 마운트되어 있지 않으면 발동",
    "mysql 중 하나라도 5m 동안 active가 아니면 발동",
    "포트 tcp/10.0.0.5:443: 없음",
    "프로세스 /java .*cloudstack/: 없음",
    "마운트 /var/lib/mysql: 있음",
  ]);
});

test("a kernel parameter rule and its alerts read in Korean", () => {
  const strings = ["Kernel parameter", "KERNEL PARAMETERS", "Matches", "Mismatch", "Expected", "Actual"];
  const ko = inLang("ko", () => strings.map(translateLive));
  for (const [i, text] of strings.entries()) assert.notEqual(ko[i], text, text);
  const live = inLang("ko", () =>
    [
      "Fires when any of vm.swappiness, net.ipv4.ip_forward does not hold its expected value for 5m",
      "sysctl vm.swappiness is 60, expected 10",
      "sysctl net.ipv4.tcp_rmem is 4096 87380 6291456, expected 4096 131072 6291456",
      "sysctl net.bridge.bridge-nf-call-iptables is not in this kernel, expected 1",
    ].map(translateLive),
  );
  assert.deepEqual(live, [
    "vm.swappiness, net.ipv4.ip_forward 중 하나라도 5m 동안 기대값과 다르면 발동",
    "커널 파라미터 vm.swappiness: 현재값 60, 기대값 10",
    "커널 파라미터 net.ipv4.tcp_rmem: 현재값 4096 87380 6291456, 기대값 4096 131072 6291456",
    "커널 파라미터 net.bridge.bridge-nf-call-iptables: 커널에 이 키가 없음 (기대값 1)",
  ]);
});

test("a length of time reads in the console language", () => {
  assert.deepEqual(inLang("en", () => [formatSpan(82938.757), formatSpan(90061), formatSpan(59), formatSpan(0)]), ["23h 2m", "1d 1h", "59s", "0s"]);
  assert.deepEqual(inLang("ko", () => [formatSpan(82938.757), formatSpan(3600)]), ["23시간 2분", "1시간"]);
});

test("a vm-state rule and its alerts have Korean", () => {
  const ko = inLang("ko", () =>
    [
      "VM stopped by its host",
      "Fires when a VM is crashed, or shut off or paused by a host fault, for 10m",
      "web-01 is shut off (crashed)",
      "nfs-hung is paused (ioerror)",
    ].map(translateLive),
  );
  assert.deepEqual(ko, [
    "호스트로 인한 VM 중지",
    "VM이 10m 동안 크래시 상태이거나 호스트 장애로 꺼짐·일시정지 상태이면 발동",
    "web-01: 꺼짐 (crashed)",
    "nfs-hung: 일시정지 (ioerror)",
  ]);
});

test("a silence's reason, notice and alerts have Korean", () => {
  const ko = inLang("ko", () =>
    ["NOTICE NO.", "Notice no.", "Enter why alerts are being silenced", "Alerts during · Rack 8", "No alert was open during this window"].map(translateLive),
  );
  assert.deepEqual(ko, ["공지 번호", "공지 번호", "알림을 무음 처리하는 사유를 입력하세요", "무음 기간의 알림 · Rack 8", "이 기간에 열려 있던 알림이 없습니다"]);
});

// A sortable header's label is a text node inside its button, translated by
// the same dictionary as every other header.
test("every sortable column header and its cell notes read in Korean", () => {
  const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");
  const labels = [
    ...source.matchAll(/\{ key: "[^"]+", label: "([^"]+)", (?:num: true, )?value:/g),
  ].map((match) => match[1]);
  assert.ok(labels.length > 50, `found only ${labels.length} sortable columns`);
  // Acronyms read the same in both.
  const untranslated = [...new Set(labels)].filter((label) => label !== "CPU" && inLang("ko", () => t(label)) === label);
  assert.deepEqual(untranslated, []);
  assert.equal(
    inLang("ko", () => translateLive("Read 1.2 GiB · written 300 MiB since start")),
    "시작 이후 읽기 1.2 GiB · 쓰기 300 MiB",
  );
  assert.equal(inLang("ko", () => translateLive("RX 1.0 KiB/s · TX 2.0 MiB/s")), "수신 1.0 KiB/s · 송신 2.0 MiB/s");
});

// Every event somebody can declare reads in Korean, including the way home.
// Read from the map the console actually offers rather than a list written
// here, so an event added to the product with no Korean fails this test
// instead of appearing in English on the one screen where the words decide
// whether a bank's core system moves.
test("every declarable event, and the way home among them, reads in Korean", () => {
  const events = Object.entries(DECLARATION_EVENT_TEXT);
  assert.ok(events.length >= 4, "the console offers fewer events than the product declares");
  const missing = inLang("ko", () =>
    events.filter(([, english]) => {
      const korean = translateLive(english);
      return !korean || korean === english || /[A-Za-z]{4,}/.test(korean);
    }),
  );
  assert.deepEqual(missing, [], `these events have no Korean: ${missing.map(([code]) => code).join(", ")}`);
  assert.equal(
    inLang("ko", () => translateLive(DECLARATION_EVENT_TEXT["come-home"])),
    "원래 있던 쪽으로 되돌아갑니다. 그쪽은 다시 구성되어 있습니다",
  );
});
