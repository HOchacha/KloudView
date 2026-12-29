// Drives the console the way an operator meets it: sign in, open every page,
// then take one alert from the threshold that fires it to the incident declared
// from it. Anything the browser reports along the way - a console error, an
// exception, a request that failed or answered 4xx - fails the run, because a
// page that renders while its own scripts are erroring is not working.
import { createRequire } from "module";
const require = createRequire(process.env.KLOUDVIEW_WEB_PACKAGE || "/web/package.json");
const { chromium } = require("playwright");

const BASE = process.env.KLOUDVIEW_E2E_BASE || "http://127.0.0.1:8099";
const PASSWORD = process.env.KLOUDVIEW_E2E_PASSWORD || "e2e-admin";
const SHOTS = process.env.KLOUDVIEW_E2E_SHOTS || "";

// Every entry the sidebar offers, and the tabs the multi-page sections hide
// behind them. A page nobody opens in a test is a page nobody knows renders.
const PAGES = [
  "overview", "dr-readiness", "dr-sheets", "alerts", "incidents", "judgement-sheets",
  "infra-map", "infrastructure", "sites", "protection-groups", "utilization", "logs", "fleet",
  "terminal", "runbooks", "jobs",
  "users", "teams", "roles", "scopes", "bindings",
  "groups", "dynamic-groups", "tags",
  "unmanaged", "alert-rules", "notification-routing", "audit",
];

const failures = [];
const problems = [];
let current = "startup";
const check = (ok, what) => {
  console.log(`${ok ? "ok  " : "FAIL"}  ${what}`);
  if (!ok) failures.push(what);
};
const shot = async (page, name) => {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` }).catch(() => {});
};
// A dialog left open covers the sidebar, and the next navigation waits on a
// click that can never land.
const dismissOverlays = async (page) => {
  for (let i = 0; i < 3; i++) {
    const open = page.locator("dialog[open], [role=dialog], .modal").first();
    if (!(await open.count())) return;
    await page.keyboard.press("Escape");
    await page.waitForTimeout(400);
  }
};

const browser = await chromium.launch();
const page = await (await browser.newContext({ viewport: { width: 1600, height: 1000 } })).newPage();
// The id the dead-link step asks for. Its 404 is the thing under test, so the
// collectors below let it through and flag every other failure.
const DEAD_ID = "gone-for-good";
// The last step drops its session on purpose; the 401s that follow are expected.
let expectUnauthorized = false;
// Chromium's console line for a failed request may omit the URL, so the step
// asking for a missing record flags its own 404s.
let expectNotFound = false;
const deliberate = (text) =>
  text.includes(DEAD_ID) ||
  (expectNotFound && /404/.test(text)) ||
  (expectUnauthorized && /401/.test(text));
page.on("console", (m) => { if (m.type() === "error" && !deliberate(m.text())) problems.push(`${current}: console ${m.text().slice(0, 200)}`); });
page.on("pageerror", (e) => problems.push(`${current}: pageerror ${String(e).slice(0, 200)}`));
page.on("requestfailed", (r) => problems.push(`${current}: requestfailed ${r.method()} ${r.url()}`));
page.on("response", (r) => {
  if (r.status() < 400) return;
  if (deliberate(r.url()) || (expectUnauthorized && r.status() === 401)) return;
  problems.push(`${current}: http ${r.status()} ${r.request().method()} ${r.url()}`);
});

try {
  current = "login";
  await page.goto(BASE, { waitUntil: "networkidle", timeout: 30000 });
  await page.waitForSelector("#login-form", { timeout: 15000 });
  // Fields named by their labels, where a screen reader starts.
  check(
    await page.evaluate(() =>
      [...document.querySelectorAll("#login-form input")].every((el) => el.labels?.length)),
    "every sign-in field is named by its label",
  );
  await page.fill("#login-username", "admin");
  await page.fill("#login-password", PASSWORD);
  await page.click("#login-form button");
  await page.waitForSelector("#login-form", { state: "detached", timeout: 20000 });
  check(true, "sign in");
  await shot(page, "dashboard");

  for (const name of PAGES) {
    current = name;
    const link = page.locator(`[data-page="${name}"]`).first();
    if (!(await link.count())) { check(false, `${name}: no nav entry`); continue; }
    await link.click();
    await page.waitForTimeout(1200);
    // A shell with nothing in it is not a rendered page.
    const body = (await page.locator("body").innerText()).trim();
    check(body.length > 200, `${name} renders`);
    await shot(page, name);
  }

  // What the fleet is running, on the page someone opens to ask that. The run
  // names no target, so the banner is absent rather than wrong.
  current = "fleet rollout";
  await page.click('[data-page="fleet"]');
  await page.waitForTimeout(1500);
  const fleetText = await page.locator("body").innerText();
  check(/REGISTERED/i.test(fleetText), "agents page lists the fleet");
  check(!/have not taken/i.test(fleetText), "no stalled rollout is claimed without a target");
  // Two hosts, two agents: one node answers questions a fleet does not.
  check(/e2e-node-a/.test(fleetText) && /e2e-node-b/.test(fleetText), "both agents are listed, each under its own name");

  current = "resources across nodes";
  await page.click('[data-page="infrastructure"]');
  await page.waitForTimeout(1500);
  const resourceText = await page.locator("body").innerText();
  check(/e2e-node-a/.test(resourceText) && /e2e-node-b/.test(resourceText),
    "both nodes appear as resources rather than merging into one");

  // Taking an agent off a host is a command an operator has to be able to find.
  current = "uninstall command";
  await page.click('[data-page="fleet"]');
  await page.waitForTimeout(1200);
  const uninstall = page.locator('button:has-text("Uninstall agent")').first();
  check((await uninstall.count()) > 0, "the agents page offers the command that removes one");
  if (await uninstall.count()) {
    await uninstall.click();
    await page.waitForTimeout(800);
    const dialog = await page.locator("body").innerText();
    check(/agent-uninstall\.sh \| sudo sh/.test(dialog), "the dialog carries the removal command");
    check(/stops and removes the service/.test(dialog), "the dialog says what it takes off the host");
    await dismissOverlays(page);
  }

  // The chain the product exists for: a threshold, the alert it raises, and the
  // incident an operator declares from it.
  current = "alert rule";
  await page.click("text=Alerting");
  await page.waitForTimeout(1200);
  await page.click('button:has-text("New rule")');
  await page.waitForTimeout(1000);
  await page.fill("#rule-name", "e2e memory floor");
  await page.selectOption("#rule-metric", "memory");
  await page.selectOption("#rule-operator", ">");
  await page.fill("#rule-threshold", "1");
  await page.fill("#rule-duration", "0s");
  await page.selectOption("#rule-severity", "critical");
  await page.selectOption("#rule-scope", "*");
  await page.selectOption("#rule-enabled", "true");
  await page.locator("dialog button, .modal button").filter({ hasText: /Create|Save|Add|Confirm/ }).last().click();
  await page.waitForTimeout(1500);
  check((await page.locator("body").innerText()).includes("e2e memory floor"), "alert rule created");

  current = "alert fires";
  let fired = false;
  for (let i = 0; i < 12 && !fired; i++) {
    await page.click('[data-page="alerts"]');
    await page.waitForTimeout(2500);
    fired = /e2e memory floor/.test(await page.locator("body").innerText());
  }
  check(fired, "alert fires on a real reading");
  await shot(page, "alerts-firing");

  if (fired) {
    current = "declare incident";
    await page.locator("table input[type=checkbox]").first().check();
    await page.waitForTimeout(600);
    const declare = page.locator("button").filter({ hasText: /Declare/i }).first();
    check((await declare.count()) > 0, "declare control appears once an alert is ticked");
    await declare.click();
    await page.waitForTimeout(1000);
    await page.locator("dialog button, .modal button").filter({ hasText: /Declare|Create|Confirm/i }).last().click();
    await page.waitForTimeout(2500);

    current = "incident";
    await page.click('[data-page="incidents"]');
    await page.waitForTimeout(2000);
    check(/e2e memory floor/i.test(await page.locator("body").innerText()), "incident carries the alert it came from");
    await page.locator("table tbody tr").first().click();
    await page.waitForTimeout(2000);
    const detail = await page.locator("body").innerText();
    check(/timeline/i.test(detail), "incident has a timeline");
    check(/e2e memory floor/i.test(detail), "incident links the alert");
    await shot(page, "incident-detail");
  }

  // A silence is the answer to an alert an operator already knows about, so it
  // has to be creatable from the page that raised it.
  current = "silence window";
  await page.click("text=Alerting");
  await page.waitForTimeout(1200);
  await page.click('button:has-text("Silence window")');
  await page.waitForTimeout(1000);
  await page.fill("#silence-name", "e2e quiet hours");
  await page.fill("#silence-reason", "e2e walkthrough");
  const now = new Date();
  const stamp = (offsetMinutes) =>
    new Date(now.getTime() + offsetMinutes * 60000).toISOString().slice(0, 16);
  await page.fill("#silence-start", stamp(-5));
  await page.fill("#silence-end", stamp(60));
  await page.locator("dialog button, .modal button").filter({ hasText: /Create|Save|Add|Confirm/ }).last().click();
  await page.waitForTimeout(1500);
  check((await page.locator("body").innerText()).includes("e2e quiet hours"), "silence window is created and listed");

  // A silence suppresses paging, not the condition; the verdict says so.
  await dismissOverlays(page);
  await page.click('[data-page="overview"]');
  await page.waitForTimeout(2500);
  const verdict = (await page.locator("main").innerText()).replace(/\s+/g, " ");
  const anySilenced = await page.evaluate(async () =>
    ((await (await fetch("/api/v1/alerts?limit=500")).json()).items || []).some((a) => a.status === "silenced"));
  if (anySilenced) {
    check(!/All systems operational/.test(verdict),
      "the dashboard does not call a muted alert all-clear");
    check(/silenced/.test(verdict), "and says how many are suppressed");
  }

  // An automation that cannot be run is a document. This one is run, and the
  // run has to show up where an operator looks for what happened.
  current = "runbook";
  await page.click('[data-page="runbooks"]');
  await page.waitForTimeout(1200);
  const newRunbook = page.locator("button").filter({ hasText: /New runbook|New automation|Create/i }).first();
  if (!(await newRunbook.count())) {
    check(false, "no control to create an automation");
  } else {
    await newRunbook.click();
    await page.waitForTimeout(1000);
    await page.fill("#runbook-name", "e2e inventory refresh");
    await page.selectOption("#runbook-risk", "low");
    // A step without a name is refused, and the default step arrives blank.
    await page.locator("[data-step-name]").first().fill("refresh inventory");
    await page.locator("[data-step-operation]").first().selectOption("inventory.refresh");
    await page.locator("dialog button, .modal button").filter({ hasText: /Create|Save|Add|Confirm/ }).last().click();
    await page.waitForTimeout(1500);
    const listed = (await page.locator("body").innerText()).includes("e2e inventory refresh");
    check(listed, "automation is created and listed");
    if (listed) {
      await page.locator('[data-action="execute-runbook"]').first().click();
      await page.waitForTimeout(1200);
      for (const select of await page.locator("dialog select, .modal select").all()) {
        if ((await select.locator("option").count()) > 1) await select.selectOption({ index: 1 });
      }
      const confirm = page.locator("dialog button, .modal button").filter({ hasText: /Run|Execute|Confirm/i }).last();
      if (await confirm.count()) await confirm.click();
      await page.waitForTimeout(2500);
      check(/e2e inventory refresh/i.test(await page.locator("body").innerText()),
        "the run is recorded against the automation");
      // Running one opens a panel over the page; the sidebar is behind it.
      await dismissOverlays(page);
      await page.click('[data-page="jobs"]');
      await page.waitForTimeout(2000);
      check((await page.locator("body").innerText()).length > 200, "task history renders the run");
      await shot(page, "task-history");
    }
  }

  // An audited shell is only audited if the recording is there afterwards.
  current = "terminal recording";
  // One account drives this run, and self-approval is granted by name.
  await page.evaluate(async () => {
    const post = (path, body) =>
      fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
    const role = await (await post("/api/v1/roles", {
      name: "e2e solo operator",
      permissions: [{ resource: "terminal", action: "approve-self" }],
    })).json();
    await post("/api/v1/role-bindings", { subjectId: "admin", roleId: role.id, scopeId: "scope-global" });
  });
  await page.waitForTimeout(1200);
  await dismissOverlays(page);
  await page.click('[data-page="terminal"]');
  await page.waitForTimeout(1200);
  await page.click("text=Request session");
  await page.waitForTimeout(1000);
  for (const select of await page.locator("dialog select, .modal select, select").all()) {
    if ((await select.locator("option").count()) > 1) await select.selectOption({ index: 1 });
  }
  const why = page.locator("dialog input[type=text], dialog textarea, .modal input[type=text], .modal textarea").first();
  if (await why.count()) await why.fill("e2e recording");
  await page.locator("dialog button, .modal button").filter({ hasText: /Request|Submit/ }).last().click();
  await page.waitForTimeout(1500);
  await page.locator('table button:has-text("Approve")').first().click();
  await page.waitForTimeout(800);
  await page.locator("dialog, [role=dialog], .modal").filter({ hasText: "Approve Terminal Session" }).first()
    .locator('button:has-text("Approve")').click();
  await page.waitForTimeout(3000);
  const surface = page.locator('.terminal, .xterm, [class*="console"], [class*="screen"], pre').first();
  await surface.click().catch(() => {});
  await page.keyboard.type("echo E2E_RECORDED");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(3000);
  check((await page.locator("body").innerText()).includes("E2E_RECORDED"), "the shell runs a command and answers");
  const recording = page.locator('button:has-text("Recording")').first();
  if (await recording.count()) {
    await recording.click();
    await page.waitForTimeout(2000);
    check(/E2E_RECORDED/.test(await page.locator("body").innerText()), "the recording keeps what was typed");
    await shot(page, "recording");
    await page.keyboard.press("Escape");
  } else {
    check(false, "no recording to open for a session that ran a command");
  }

  // A meter's sub-line must decompose the percentage above it.
  current = "meters agree with themselves";
  await dismissOverlays(page);
  await page.click('[data-page="infrastructure"]');
  await page.waitForTimeout(2000);
  const firstNode = await page.evaluate(() =>
    document.querySelector("main tbody tr[data-live-resource]")?.dataset.liveResource || null);
  if (!firstNode) {
    check(false, "no node to open");
  } else {
    await page.click(`tr[data-live-resource="${firstNode}"]`);
    await page.waitForTimeout(2500);
    const meters = (await page.locator("main").innerText()).replace(/\s+/g, " ");
    const cpu = meters.match(/CPU ([\d.]+)% ([\d.]+) \/ ([\d.]+) cores/);
    if (!cpu) {
      check(false, `no CPU meter on the node page: ${meters.slice(0, 120)}`);
    } else {
      const implied = (Number(cpu[2]) / Number(cpu[3])) * 100;
      check(Math.abs(Number(cpu[1]) - implied) <= 1.5,
        `the CPU meter's cores match its percentage (${cpu[1]}% vs ${implied.toFixed(1)}%)`);
    }
  }

  // A delete dialog names the row it came from.
  current = "delete names its target";
  await dismissOverlays(page);
  await page.click("text=Alerting");
  await page.waitForTimeout(1500);
  const ruleDelete = page.locator('[data-action="delete-alert-rule"]').first();
  if (!(await ruleDelete.count())) {
    check(false, "no rule to delete");
  } else {
    await ruleDelete.click();
    await page.waitForTimeout(800);
    const confirm = (await page.locator(".modal").innerText()).replace(/\s+/g, " ");
    check(/e2e memory floor/.test(confirm), "the delete dialog names what it is about to remove");
    await dismissOverlays(page);
  }

  // Every view has its own URL, so back and forward must retrace the same trail.
  current = "browser history";
  await dismissOverlays(page);
  await page.click('[data-page="utilization"]');
  await page.waitForTimeout(900);
  await page.click('[data-page="logs"]');
  await page.waitForTimeout(900);
  const here = () => new URL(page.url()).pathname;
  check(here() === "/logs", "a page click is a history entry");
  await page.goBack();
  await page.waitForTimeout(900);
  const back = here();
  await page.goForward();
  await page.waitForTimeout(900);
  check(back === "/utilization" && here() === "/logs",
    `back then forward returns where it started (back ${back}, forward ${here()})`);

  // A link to a record that is gone says so rather than redirecting in silence.
  current = "dead link";
  expectNotFound = true;
  for (const [url, what] of [[`/resources/${DEAD_ID}`, "resource"], [`/incidents/${DEAD_ID}`, "incident"]]) {
    await page.goto(`${BASE}${url}`);
    await page.waitForTimeout(1600);
    const shell = (await page.locator("body").innerText()).replace(/\s+/g, " ");
    check(/not found/i.test(shell) && /no longer exists/i.test(shell),
      `a link to a ${what} that is gone says so`);
  }
  expectNotFound = false;
  await dismissOverlays(page);

  // The console ships in two languages, and a page half-translated is worse
  // than one not translated at all: a sentence broken across an inline tag
  // comes back with one clause in each.
  current = "korean";
  await dismissOverlays(page);
  // Typed but not submitted, and kept across a redraw.
  await page.fill("#global-search", "node");
  await page.waitForTimeout(600);
  await page.click('[data-action="toggle-lang"]');
  await page.waitForTimeout(1200);
  const korean = await page.locator("body").innerText();
  check(/에이전트|대시보드|리소스/.test(korean), "the console switches to Korean");
  check((await page.locator("#global-search").inputValue()) === "node",
    "and keeps a search that was typed but not yet submitted");
  await page.fill("#global-search", "");
  check(!/\b(Dashboard|Resources|Install agent|Uninstall agent)\b/.test(korean),
    "no English label is left beside the Korean ones");
  await shot(page, "korean");
  await page.click('[data-action="toggle-lang"]');
  await page.waitForTimeout(1200);
  check(/Dashboard|Agents/.test(await page.locator("body").innerText()), "and back to English");

  // Everything above was somebody doing something, and an audit log that does
  // not have it is not an audit log.
  current = "audit log";
  await dismissOverlays(page);
  await page.click('[data-page="audit"]');
  await page.waitForTimeout(2000);
  const audit = await page.locator("body").innerText();
  check(/admin/i.test(audit), "the audit log names who acted");
  check(/terminal|alert|runbook|silence/i.test(audit), "the audit log carries what was done");
  await shot(page, "audit");

  // Last, because it ends the session it needs: an expired session returns to
  // sign-in rather than reading as an outage.
  current = "session ends";
  expectUnauthorized = true;
  await dismissOverlays(page);
  await page.context().clearCookies();
  await page.click('[data-page="fleet"]').catch(() => {});
  const returnedToLogin = await page
    .waitForSelector("#login-form", { timeout: 20000 })
    .then(() => true)
    .catch(() => false);
  check(returnedToLogin, "an ended session returns to the sign-in screen");
  const ended = await page.locator("body").innerText();
  check(/session has ended|세션이 종료/.test(ended), "and says the session ended rather than reporting an outage");
  check(!/OFFLINE/.test(ended), "no outage is claimed for a session that simply ran out");
  await shot(page, "session-ended");

} catch (err) {
  failures.push(`${current}: threw ${String(err).split("\n")[0]}`);
  console.log(`FAIL  ${current}: threw ${String(err).split("\n")[0]}`);
}

await browser.close();

if (problems.length) {
  console.log(`\n${problems.length} browser problem(s):`);
  for (const p of problems.slice(0, 40)) console.log("  " + p);
}
if (failures.length || problems.length) {
  console.log(`\nFAILED: ${failures.length} check(s), ${problems.length} browser problem(s)`);
  process.exit(1);
}
console.log("\nAll checks passed with a clean console.");
