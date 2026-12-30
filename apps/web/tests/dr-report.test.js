import assert from "node:assert/strict";
import test from "node:test";

import { detailSections } from "../src/navigation.js";
import { loadApp } from "./app-harness.js";
import { dayStretches, reportArticle, reportFile, reportFilename, reportPath } from "../src/dr-report.js";
import { getLang, ko, withLang } from "../src/i18n.js";

const { reportWords, drReportPage, closeOpenRecord, state } = await loadApp(["reportWords", "drReportPage", "closeOpenRecord", "state"]);
const words = reportWords();

const FINANCE = "전자금융감독규정 (금융위원회고시 제2026-56호, 시행 2026. 12. 17.)";
const target = (over = {}) => ({
  groupName: "Ledger",
  profileId: "finance",
  profileVersion: 1,
  tier: "core",
  rtoMinutes: 120,
  rpoMinutes: 5,
  recordedAt: "2026-11-02T01:00:00Z",
  frozen: true,
  profileKnown: true,
  document: FINANCE,
  severity: "requirement",
  rto: { minutes: 180, maxMinutes: 180, text: "3시간 이내", source: { document: FINANCE, article: "제23조제9항" } },
  rpo: { text: "정한 바 없음", source: { document: FINANCE } },
  ...over,
});
const due = (over = {}) => ({
  code: "failover-drill",
  every: "year",
  text: "Switch over to the recovery centre for real at least once a year.",
  lastAt: "2026-11-02T01:00:00Z",
  dueAt: "2027-11-02T01:00:00Z",
  overdue: false,
  daysLeft: 300,
  basis: [{ document: FINANCE, article: "제23조제10항" }],
  ...over,
});
const PARTS = ["two-people", "old-side-stopped", "position-read", "promoted", "traffic-moved", "service-proven", "way-back"];
const switchReport = (over = {}, states = {}) => ({
  runId: "run-1",
  groupId: "g1",
  groupName: "Ledger",
  timezone: "Asia/Seoul",
  drill: true,
  drillWords: "DRILL",
  kind: "failover",
  status: "succeeded",
  declarationId: "decl-1",
  declaredBy: "han",
  observed: "the drill plan",
  why: "yearly drill",
  approvedBy: "seo",
  approvalWhy: "agreed",
  startedBy: "seo",
  twoPeople: true,
  timing: {
    declaredAt: "2026-11-02T01:00:00Z",
    approvedAt: "2026-11-02T01:04:00Z",
    startedAt: "2026-11-02T01:05:00Z",
    firstFenceAt: "2026-11-02T01:06:00Z",
    promotedAt: "2026-11-02T01:07:00Z",
    provenAt: "2026-11-02T01:20:00Z",
    seconds: 1200,
    withinRto: true,
  },
  fences: [
    { nodeId: "n1", name: "db-1", how: "proven", at: "2026-11-02T01:06:00Z", evidence: "chassis off" },
    { nodeId: "n2", name: "db-2", how: "attested", at: "2026-11-02T01:06:30Z" },
  ],
  proven: 1,
  attested: 1,
  unsettled: [],
  loss: { sources: [{ name: "ledger", known: true, behindSeconds: 0, synchronous: false, observedAt: "2026-11-02T00:59:00Z" }] },
  measuredLossSeconds: 0,
  withinRpo: true,
  steps: [
    { index: 0, name: "Promote ledger", kind: "action", operation: "postgres.promote", status: "succeeded", startedAt: "2026-11-02T01:06:40Z", finishedAt: "2026-11-02T01:07:00Z", seconds: 20, unanswered: false },
  ],
  obligations: [
    { code: "failover-drill", text: "Switch over to the recovery centre for real at least once a year.", document: FINANCE, article: "제23조제10항", counts: true, reasonCode: "counts" },
    { code: "emergency-drill", text: "Run an emergency response drill once a year and report the result to the Financial Services Commission.", document: FINANCE, article: "제24조제1항", counts: false, reasonCode: "may-include" },
  ],
  ceiling: { text: "3시간 이내", met: true, objectiveAllowed: true },
  pointCeiling: null,
  target: target(),
  parts: PARTS.map((code) => ({ code, state: states[code] || "done" })),
  notRehearsed: ["people", "customers", "authority-report"],
  nextDue: due(),
  finishedAt: "2026-11-02T01:21:00Z",
  generatedAt: "2026-12-30T00:00:00Z",
  ...over,
});
const restoreReport = (over = {}, drill = {}) => ({
  timezone: "Asia/Seoul",
  passed: true,
  target: target(),
  drill: {
    id: "drill-1",
    nodeName: "db-3",
    siteName: "Busan",
    onRecoverySite: true,
    drill: "ledger",
    tool: "pgbackrest",
    source: "main",
    copy: "20261220F",
    requestedBy: "han",
    approvedBy: "seo",
    runId: "run-9",
    customerDataBasis: "verification under 제7호",
    startedAt: "2026-12-20T01:00:00Z",
    finishedAt: "2026-12-20T01:12:00Z",
    receivedAt: "2026-12-20T01:12:01Z",
    status: "passed",
    seconds: { restore: 600, recover: 0, checks: 10 },
    dataBytes: 1000,
    pointAt: "2026-12-20T00:58:00Z",
    checks: [{ check: "restore-succeeded", target: "ledger", passed: true, detail: "the files are there" }],
    cleanup: "removed",
    cleanupProof: "read back and holds nothing",
    ...drill,
  },
  parts: ["copy-restored", "checks", "at-recovery-site", "cleanup"].map((code) => ({ code, state: "done" })),
  notRehearsed: ["switchover", "traffic", "people", "customers", "authority-report"],
  restoreSeconds: 600,
  recoverTimed: true,
  overRto: false,
  overCeiling: false,
  pointBehindSeconds: 120,
  withinRpo: true,
  nextDue: due({ code: "restore-drill", text: "Restore a backup of this group and check it, at least monthly.", basis: [{ document: "NIST SP 800-209", article: "DP-SS-R3(b)" }, { productRule: true }] }),
  note: "A restore drill is not a switchover drill.",
  noteKorean: "복구 시험은 재해복구전환훈련이 아닙니다.",
  generatedAt: "2026-12-30T00:00:00Z",
  ...over,
});
const eventVerdicts = (verdict) => ["server-failure", "data-damage", "site-disaster"].map((event) => ({ event, verdict }));
const finding = (event) => ({
  code: "restore-test.not-recorded",
  event,
  item: "restore-test",
  verdict: "unknown",
  subject: "Ledger",
  reason: "nothing records a restore drill of Ledger",
  nextStep: "run one",
  basis: [{ document: "NIST SP 800-209", article: "RA-SS-R8" }, { productRule: true }],
  evidence: [{ kind: "none", name: "Ledger", detail: "no drill" }, { kind: "backup-copy", name: "main", observedAt: "2026-12-28T00:00:00Z" }],
  since: "2026-12-01T00:00:00Z",
});
const groupReport = (over = {}) => ({
  groupId: "g1",
  groupName: "Ledger",
  from: "2026-12-01",
  to: "2026-12-05",
  timezone: "Asia/Seoul",
  closed: true,
  asOf: "2026-12-05T15:00:00Z",
  target: target(),
  targetChanges: [],
  readinessFrom: "sheet",
  readinessDate: "2026-12-04",
  readinessTakenAt: "2026-12-04T00:01:00Z",
  readiness: {
    status: "evaluated",
    verdict: "unknown",
    fullyVisible: true,
    hiddenFindings: 0,
    events: ["server-failure", "data-damage", "site-disaster"].map((event) => ({
      event,
      verdict: "unknown",
      items: [{ item: "coverage", verdict: "ready", findings: [] }, { item: "restore-test", verdict: "unknown", findings: [finding(event)] }],
    })),
    notChecked: [{ code: "unchecked.capacity", text: "capacity", basis: [{ productRule: true }] }],
  },
  days: [
    { date: "2026-12-01", state: "judged", verdict: "ready", events: eventVerdicts("ready") },
    { date: "2026-12-02", state: "judged", verdict: "ready", events: eventVerdicts("ready"), confirmation: { by: "kim", at: "2026-12-02T03:00:00Z" } },
    { date: "2026-12-03", state: "missing" },
    { date: "2026-12-04", state: "judged", verdict: "unknown", events: eventVerdicts("unknown") },
    { date: "2026-12-05", state: "failed", reason: "the recovery verdicts could not be read" },
  ],
  changes: { before: { at: "2026-11-20T00:00:00Z", verdict: "ready", events: eventVerdicts("ready") }, items: [{ at: "2026-12-03T05:00:00Z", verdict: "unknown", events: eventVerdicts("unknown") }], otherMoves: 0, complete: true },
  switches: [],
  hiddenSwitches: 0,
  restoreDrills: [],
  hiddenDrills: 0,
  due: [due({ lastAt: undefined, dueAt: undefined, overdue: true }), due({ code: "restore-drill" })],
  notRecorded: [{ code: "emergency-drill", every: "year", text: "Run an emergency response drill once a year and report the result to the Financial Services Commission.", source: { document: FINANCE, article: "제24조제1항" } }],
  generatedAt: "2026-12-30T00:00:00Z",
  ...over,
});

// What a reader sees, one cell or paragraph to a line, with what was recorded
// taken out when asked: a recorded sentence is evidence and stays as it was.
const read = (html, { recorded = true } = {}) =>
  (recorded ? html : html.replace(/<span class="rec">[^<]*<\/span>/g, "·"))
    .replace(/<style>[\s\S]*?<\/style>/g, "")
    .replace(/<\/(td|th|p|li|h1|h2|h3|small)>|<br>/g, "\n")
    .replace(/<[^>]+>/g, "")
    .replace(/&#39;|&#039;/g, "'")
    .replace(/[ \t]+/g, " ");
const row = (html, label) => {
  const found = [...html.matchAll(/<tr>([\s\S]*?)<\/tr>/g)].map((m) => read(m[1])).find((text) => text.startsWith(label));
  assert.ok(found, `no row starts with ${label}`);
  return found.replace(/\n+/g, " | ");
};

test("a nought that was measured, a figure nobody took and one nobody can say are three answers", () => {
  const zero = reportArticle("switch", switchReport(), words);
  const lossRow = (html) => read(html).split("just before the promote\n")[1].split("\n").find((line) => line.trim());
  assert.equal(lossRow(zero).trim(), "0s");
  const none = reportArticle("switch", switchReport({ measuredLossSeconds: undefined }, { "position-read": "not-included" }), words);
  assert.match(lossRow(none), /^Not measured: this run had no position check/);
  const unknown = reportArticle("switch", switchReport({ measuredLossSeconds: undefined }, { "position-read": "unknown" }), words);
  assert.match(lossRow(unknown), /^Not known: the position check was sent and never answered/);
});

test("a step nobody answered never reads as one that did not happen", () => {
  const report = switchReport(
    {
      status: "failed",
      timing: { declaredAt: "2026-11-02T01:00:00Z", cannotPlace: ["promoted", "proven"] },
      steps: [{ index: 3, name: "Promote ledger", status: "unknown", startedAt: "2026-11-02T01:06:40Z", unanswered: true, error: "no answer" }],
    },
    { promoted: "unknown", "service-proven": "unknown" },
  );
  const html = reportArticle("switch", report, words);
  assert.match(row(html, "Recovery side promoted"), /Not known: it was sent and never answered/);
  assert.match(row(html, "Service confirmed"), /Not known/);
  assert.match(read(html), /Not known: the check that would have ended the measurement was sent and never answered/);
  assert.match(read(html), /It may have taken effect\. Read the host/);
  assert.doesNotMatch(read(html), /\bnever happened\b|\(never\)/);
});

// A controller's report is not a reading of the server, and a run that never
// asked the service is not one whose service stayed down.
test("the report claims no more than the run read, in both languages", () => {
  const html = read(reportArticle("switch", switchReport({
    timing: { declaredAt: "2026-11-02T01:00:00Z", proofNotAsked: true },
  }), words));
  for (const want of [
    "Reported off by its controller. Nothing read the server itself",
    "Whether a server whose controller reported it off was really off: nothing read the server itself",
    "Not measured: this run had no step that asks the service, because no service check was written for the side it came up on",
  ]) {
    assert.ok(html.includes(want), want);
    assert.ok(ko[want], `no Korean for ${want}`);
  }
});

test("an attested server is told apart from a proven one", () => {
  const html = reportArticle("switch", switchReport({}, { "old-side-stopped": "attested" }), words);
  assert.match(row(html, "db-1"), /Reported off by its controller\. Nothing read the server itself/);
  assert.match(row(html, "db-2"), /On two people's word\. Nothing measured it/);
  assert.match(row(html, "Stopping the old side"), /On people's word, not measured/);
});

test("a restore inside the target is not reported as a recovery inside it", () => {
  const html = read(reportArticle("restore", restoreReport(), words));
  assert.match(html, /The restore alone is inside\. That does not show a whole recovery would be/);
  assert.match(html, /A restore drill is not a switchover drill/);
  const past = read(reportArticle("restore", restoreReport({ overRto: true }), words));
  assert.match(past, /Outside, by the restore alone/);
});

test("a stage nobody timed is not a stage that took no time", () => {
  const html = reportArticle("restore", restoreReport(), words);
  assert.match(row(html, "Finishing recovery"), /0s/);
  assert.match(row(html, "Preparing the directory"), /Not timed/);
});

test("the readiness report names the days it has no judgement for", () => {
  const html = read(reportArticle("group", groupReport(), words));
  assert.match(html, /Days of this period with no judgement of this group: 2\n2026-12-03, 2026-12-05/);
  assert.match(html, /The last day of the period holds no judgement of this group/);
  assert.match(html, /None on record in this period/);
  assert.match(html, /there is no date to count from/);
  assert.deepEqual(
    dayStretches(groupReport().days).map((each) => [each.from, each.to, each.count, each.signed]),
    [["2026-12-01", "2026-12-02", 2, 1], ["2026-12-03", "2026-12-03", 1, 0], ["2026-12-04", "2026-12-04", 1, 0], ["2026-12-05", "2026-12-05", 1, 0]],
  );
});

test("a period with no judgement gives no verdict", () => {
  const html = read(reportArticle("group", groupReport({ readinessFrom: "none", readiness: { status: "awaiting-evaluation", verdict: "unknown", events: [], notChecked: [] } }), words));
  assert.match(html, /this report gives no verdict/);
  assert.doesNotMatch(html, /Nothing was found against this group/);
});

test("a history that may have been cut says so, and hidden records are counted", () => {
  const cut = groupReport({ changes: { items: [], otherMoves: 0, complete: false, missingBefore: "2026-12-04T00:00:00Z" }, hiddenSwitches: 2, hiddenDrills: 1 });
  const html = read(reportArticle("group", cut, words));
  assert.match(html, /This list is not whole/);
  assert.match(html, /Left out because they are outside your scope: 2/);
  assert.match(html, /Left out because they are outside your scope: 1/);
});

test("one finding is told once with every event it bears on, its basis and its next step", () => {
  const html = reportArticle("group", groupReport(), words);
  assert.equal(html.split('<div class="finding">').length - 1, 1);
  assert.match(row(html, "Bears on"), /Server failure, Data damage or deletion, Site disaster/);
  assert.match(row(html, "Rule it rests on"), /NIST SP 800-209 RA-SS-R8 \| KloudView's own rule/);
  assert.match(row(html, "Next step"), /Run a restore drill/);
});

test("every report says what it is not, in both languages", () => {
  for (const [kind, report] of [["switch", switchReport()], ["restore", restoreReport()], ["group", groupReport()]]) {
    assert.match(read(reportArticle(kind, report, words)), /does not show that any law or regulation is met, and it does not replace the report/);
    assert.match(read(reportFile(kind, report, words, "ko")), /법령이나 규정을 지켰다는 증명이 아니며/);
  }
});

// Whatever this product says is in Korean; only what somebody recorded is not.
test("the Korean file holds no English of this product's own", () => {
  const variants = [
    ["switch", switchReport()],
    ["switch", switchReport({ drill: false, status: "stopped", declaredBy: "", twoPeople: false, unsettled: ["n1"], fences: [{ nodeId: "n1", name: "db-1", how: "" }], timing: {}, measuredLossSeconds: undefined, target: target({ frozen: false, tier: "", rto: undefined, rpo: undefined, rtoMinutes: null }), ceiling: { text: "3시간 이내", objectiveAllowed: false }, obligations: ["not-a-drill", "not-finished", "not-proven", "way-home", "another-drill"].map((reasonCode) => ({ document: FINANCE, article: "제23조", text: "", reasonCode })), nextDue: due({ code: "own-rule.switchover-drill", text: "Switch this group over for real at least once a year. No document this group follows asks it of this group.", basis: [{ productRule: true }], dueAt: undefined, lastAt: undefined }) }, Object.fromEntries(PARTS.map((code, i) => [code, ["attested", "failed", "unknown", "not-run", "not-included"][i % 5]])))],
    ["restore", restoreReport()],
    ["restore", restoreReport({ passed: false, restoreSeconds: undefined, pointBehindSeconds: undefined, lossUnmeasured: "no-moment", overRto: undefined, target: target({ profileKnown: false }) }, { status: "running", cleanup: "pending", customerDataBasis: "", customerDataBasisRequired: true, checks: [], runId: "", finishedAt: undefined, siteName: "", seconds: {}, pointAt: undefined, dataBytes: 0 })],
    ["group", groupReport()],
    ["group", groupReport({ closed: false, target: target({ frozen: false }), readinessFrom: "live", readiness: { ...groupReport().readiness, evaluatedAt: "2026-12-30T00:00:00Z", fullyVisible: false, hiddenFindings: 1 }, targetChanges: [{ date: "2026-12-04", target: target() }], changes: { items: [], otherMoves: 3, complete: false }, days: ["not-judged", "not-in-sheet", "before-group", "not-yet"].map((state) => ({ date: "2026-12-01", state })), switches: [{ ...switchReport(), declaredAt: "2026-12-02T00:00:00Z", stands: true, unansweredSteps: ["Promote"], wayBack: { succeeded: true } }, { ...switchReport(), declaredAt: "2026-12-02T00:00:00Z", notFinished: true }], restoreDrills: [restoreReport(), restoreReport({ passed: false, restoreSeconds: undefined, pointBehindSeconds: undefined, lossUnmeasured: "not-restored" }, { onRecoverySite: false })] })],
  ];
  for (const [kind, report] of variants) {
    const text = read(reportFile(kind, report, words, "ko"), { recorded: false }).replace(/<title>.*?<\/title>/, "");
    const english = text
      .split("\n")
      .filter((line) => /[A-Za-z]{3,}/.test(line.replace(/KloudView|DRILL|REAL|NIST|Ledger|Asia\/Seoul/g, "")));
    assert.deepEqual(english, [], kind);
  }
  assert.equal(getLang(), "en");
});

test("the file opens with no network and runs nothing", () => {
  for (const [kind, report] of [["switch", switchReport()], ["restore", restoreReport()], ["group", groupReport()]]) {
    const file = reportFile(kind, report, words, "ko");
    assert.match(file, /^<!DOCTYPE html>\n<html lang="ko">/);
    assert.match(file, /default-src 'none'; style-src 'unsafe-inline'/);
    assert.doesNotMatch(file, /<script|<link|<img|<iframe|\ssrc=|\shref=|url\(|@import/i);
    assert.match(file, /@page\{size:A4/);
  }
});

test("times are in the zone the report names, whoever reads it", () => {
  const html = reportArticle("switch", switchReport(), words);
  assert.match(row(html, "Declared"), /11\/02\/2026, 10:00:00/);
  assert.match(withLang("ko", () => read(reportArticle("switch", switchReport(), words))), /2026\. 11\. 02\. 10:00:00/);
});

test("nothing a person, a host or a name carries becomes markup", () => {
  const evil = `<img src=x onerror=alert(1)>"'`;
  const reports = [
    ["switch", switchReport({ groupName: evil, runId: evil, declaredBy: evil, observed: evil, why: evil, status: evil, kind: evil, timezone: "Asia/Seoul", fences: [{ nodeId: evil, name: evil, how: evil, evidence: evil }], steps: [{ index: 0, name: evil, status: evil, targetId: evil, evidence: evil, error: evil, decision: evil, observation: evil, observedBy: evil, reruns: 2 }], target: target({ tier: evil, document: evil, rto: { text: evil, source: { document: evil, article: evil } } }) })],
    ["restore", restoreReport({ note: evil }, { id: evil, reason: evil, nodeName: evil, tool: evil, status: evil, cleanup: evil, cleanupProof: evil, customerDataBasis: evil, checks: [{ check: evil, target: evil, detail: evil }] })],
    ["group", groupReport({ groupName: evil, readinessDate: evil, readiness: { ...groupReport().readiness, verdict: evil, notChecked: [{ code: evil, text: evil }], events: [{ event: evil, verdict: evil, items: [{ item: evil, verdict: evil, findings: [{ ...finding(evil), code: evil, reason: evil, subject: evil, nextStep: evil, evidence: [{ kind: evil, name: evil }] }] }] }] }, days: [{ date: "2026-12-01", state: evil, reason: evil }] })],
  ];
  for (const [kind, report] of reports) assert.doesNotMatch(reportFile(kind, report, words, "en"), /<img/, kind);
});

test("the address, the audit query and the file name say what was taken", () => {
  assert.equal(reportPath({ kind: "switch", id: "run/1" }), "/api/v1/runbook-runs/run%2F1/failover-record");
  assert.equal(
    reportPath({ kind: "group", id: "g1", from: "2026-12-01", to: "2026-12-05" }, "ko"),
    "/api/v1/protection-groups/g1/readiness-report?from=2026-12-01&to=2026-12-05&file=ko",
  );
  assert.equal(reportFilename("switch", "run/1", switchReport(), "ko"), "kloudview-dr-report-drill-switchover-run_1-ko.html");
  assert.equal(reportFilename("group", "g1", groupReport(), "en"), "kloudview-dr-report-readiness-g1-2026-12-01-2026-12-05-en.html");
});

test("the console page shows the document and offers it in both languages", () => {
  state.drReport = { kind: "group", id: "g1" };
  state.drReportBody = groupReport();
  const html = drReportPage();
  assert.match(html, /<article class="dr-report"/);
  assert.match(html, /data-action="export-dr-report" data-lang="ko"/);
  assert.match(html, /data-action="export-dr-report" data-lang="en"/);
  assert.match(html, /id="dr-report-from" value="2026-12-01"/);
  state.drReportBody = null;
  assert.match(drReportPage(), /Reading this report…/);
  state.drReport = null;
});

test("going to another page closes whichever record is open", () => {
  for (const [key] of detailSections) state[key] = "open";
  closeOpenRecord();
  assert.deepEqual(
    detailSections.filter(([key]) => state[key]),
    [],
  );
});
