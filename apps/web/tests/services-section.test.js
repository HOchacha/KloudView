import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { ko } from "../src/i18n.js";

// A service as the node's services endpoint sends it. Every list is an array
// on the wire, including when the agent could not look: "could not look"
// arrives as an unknown verdict and a reason, never as a missing list.
const service = (over = {}) => ({
  name: "fwupd.service",
  kind: "unit",
  state: "active",
  sub: "running",
  containerId: "",
  image: "",
  statefulCandidate: "yes",
  statefulReason: "state-directory",
  database: "",
  databaseDataUnknown: false,
  unreadable: "",
  dataPaths: [{ path: "/var/lib/fwupd", signal: "state-directory" }],
  configPaths: [],
  operatorDataPaths: [],
  dependsOn: [],
  needsMounts: [],
  listenPort: 0,
  confirmed: false,
  confirmedAt: null,
  confirmedBy: "",
  operatorStateful: "",
  operatorNote: "",
  healthCheck: { type: "none", port: 0 },
  missing: false,
  firstSeenAt: null,
  lastSeenAt: "2026-12-29T05:27:03Z",
  ...over,
});

const report = (items, over = {}) => ({
  resourceId: "node-1",
  items,
  observedAt: "2026-12-29T05:27:03Z",
  truncated: false,
  status: "ok",
  ...over,
});

// A service's row answers the three questions a recovery plan is built from:
// what kind of thing it is, whether it is up, and whether it holds data —
// with the path behind each verdict and the signal that found it.
test("a service's row shows its kind, its state, its verdict and each data path with its signal", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({
        name: "mysqld.service",
        dataPaths: [
          { path: "/var/lib/mysql", signal: "database-data-directory" },
          { path: "/var/log/mysql", signal: "logs-directory" },
        ],
        configPaths: [{ path: "/etc/mysql", signal: "configuration-directory" }],
      }),
    ]),
    "node-1",
  );
  assert.match(html, /<span class="mono" data-i18n-skip>mysqld\.service<\/span>/);
  assert.match(html, /<td>Unit<\/td>/);
  assert.match(html, /<td class="ok"><i class="dot"><\/i><span>Active<\/span><\/td>/);
  assert.match(html, /<td class="mono" data-i18n-skip>running<\/td>/);
  assert.match(html, /<span>Holds data<\/span>/);
  assert.match(
    html,
    /<span class="mono" data-i18n-skip>\/var\/lib\/mysql<\/span> <span class="muted">Database data directory<\/span>/,
  );
  assert.match(
    html,
    /<span class="mono" data-i18n-skip>\/var\/log\/mysql<\/span> <span class="muted">Logs directory<\/span>/,
  );
  assert.match(
    html,
    /<span>Configuration<\/span><\/div><div><span class="mono" data-i18n-skip>\/etc\/mysql<\/span> <span class="muted">Configuration directory<\/span>/,
  );
  // The row offers the write that settles the verdict, against this node.
  assert.match(
    html,
    /data-action="confirm-service" data-resource-id="node-1" data-service-name="mysqld\.service"/,
  );
});

// A container's runtime, a path and a signal are all machine text, so any of
// them can carry markup.
test("every field of a service's row is escaped", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({
        name: "evil<b>.service",
        kind: "container",
        image: "registry/<img src=x>:1",
        statefulCandidate: "unknown",
        statefulReason: "<img src=x>",
        dataPaths: [{ path: "/var/<b>lib", signal: "<img src=x>" }],
        operatorStateful: "<img src=x>",
        operatorNote: "<b>why",
      }),
    ]),
    "node-1",
  );
  assert.match(html, /evil&lt;b&gt;\.service/);
  assert.match(html, /registry\/&lt;img src=x&gt;:1/);
  assert.match(html, /\/var\/&lt;b&gt;lib/);
  assert.match(html, /&lt;img src=x&gt;/);
  assert.match(html, /&lt;b&gt;why/);
  // A reason the console has no words for reads as unknown rather than as a no.
  assert.match(html, /<span>Verdict unknown<\/span>/);
  assert.doesNotMatch(html, /<img|<b>/);
});

// A unit that stopped being reported is the one fact on this table nobody went
// looking for, so it is marked rather than dropped.
test("a service that is gone reads as missing and is still listed", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection({}, report([service({ name: "mysqld.service", missing: true })]), "node-1");
  assert.match(
    html,
    /<span class="mono" data-i18n-skip>mysqld\.service<\/span> <span class="status-pill critical">Missing<\/span>/,
  );
  assert.match(html, /1 of 1/);
});

// Only "ok" is an answer. Each other status says which kind of non-answer it
// is, falls back to the units the last inventory holds, and drops the
// discovery columns rather than drawing them empty.
test("each report status that is not an answer says which kind of non-answer it is", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const inventory = { services: [{ name: "sshd.service", active: "active", sub: "running" }] };
  const cases = [
    ["not-reported", "Not reported by this agent"],
    ["unreadable", "The agent could not read this node's services"],
    ["stale", "This report is out of date"],
  ];
  for (const [status, words] of cases) {
    const html = servicesSection(inventory, report([], { status }), "node-1");
    assert.match(
      html,
      new RegExp(`<span>Service discovery</span> · <span>${words.replace(/'/g, "'")}</span>`),
      status,
    );
    // The units the node last reported are still listed, and nothing claims a
    // verdict about them.
    assert.match(html, /<span class="mono" data-i18n-skip>sshd\.service<\/span>/, status);
    assert.doesNotMatch(html, /Stateful candidate|Candidate paths|confirm-service/, status);
    // None of these is a node that holds nothing, and none may read as one.
    assert.doesNotMatch(html, /This node runs no service/, status);
    assert.doesNotMatch(html, /No data path found/, status);
    assert.doesNotMatch(html, /holds no data/i, status);
  }
});

// The one case where an empty table is the answer, and the only place the
// console may say a node runs nothing.
test("an answered report with nothing in it says this node runs no service", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection({}, report([]), "node-1");
  assert.match(html, /<div class="empty">This node runs no service<\/div>/);
  assert.doesNotMatch(html, /No service matches the current filters/);
});

// A container whose runtime listed it without saying what it is doing is an
// absence of information, so it reads as unknown and keeps a quiet tone.
test("a container whose runtime did not say what it is doing reads as unknown", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([service({ name: "redis", kind: "container", state: "unknown", sub: "" })]),
    "node-1",
  );
  assert.match(html, /<td class="muted"><i class="dot"><\/i><span>Unknown<\/span><\/td>/);
  assert.doesNotMatch(html, /class="critical"><i class="dot"><\/i><span>Unknown/);
});

// The dialog asks for a health-check port, so it shows the port the agent
// already saw rather than making the operator guess at it.
test("the confirm dialog shows the port the agent saw and offers it as the health-check port", async () => {
  const { serviceCorrectionFields } = await loadApp(["serviceCorrectionFields"]);
  const html = serviceCorrectionFields(
    service({ name: "ssh.service", listenPort: 22, healthCheck: { type: "none", port: 0 } }),
  );
  assert.match(html, /<span>Listening on port<\/span> <span class="mono" data-i18n-skip>22<\/span>/);
  assert.match(html, /id="service-health-port"[^>]*value="22"/);
});

// A cut list is not an answer. A service whose only data path was dropped for
// being over-long reads as unknown, never as a service that holds no data:
// that mistake would hide exactly the data this page exists to find.
test("a service whose path list was cut reads as unknown, not as holding no data", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({
        name: "postgres.service",
        statefulCandidate: "unknown",
        statefulReason: "truncated",
        dataPaths: [],
      }),
    ]),
    "node-1",
  );
  assert.match(html, /<td class="unknown"><i class="dot"><\/i><span>Path list truncated<\/span>/);
  assert.doesNotMatch(html, /No data path found/);
  // Still a service somebody has to answer for.
  assert.match(html, /data-service-name="postgres\.service"/);
});

// Same refusal one level up: a node whose service list itself was cut must not
// read as a node that runs nothing stateful.
test("a service list the agent cut says so, beside when it was observed", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([service({ name: "mysqld.service" })], { truncated: true }),
    "node-1",
  );
  assert.match(
    html,
    /<span class="muted">Only part of this node's services is shown<\/span> · <span class="muted">Observed /,
  );
  assert.doesNotMatch(html, /holds no data/i);
});

// What the operator answered sits beside what the agent found, labelled as
// theirs: a correction read as a discovery would send a recovery plan after
// the wrong paths.
test("an operator's correction is shown as theirs, apart from the discovered verdict", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({
        statefulCandidate: "no",
        statefulReason: "",
        dataPaths: [],
        operatorStateful: "yes",
        operatorDataPaths: ["/srv/mysql"],
        operatorNote: "the data lives on the SAN",
        confirmed: true,
        confirmedBy: "kim",
        confirmedAt: "2026-12-29T05:27:03Z",
      }),
    ]),
    "node-1",
  );
  assert.match(html, /<span>No data path found<\/span>/);
  assert.match(
    html,
    /<span class="status-pill warn">Corrected by operator<\/span> <span>Holds data<\/span>/,
  );
  assert.match(
    html,
    /<span>Operator paths<\/span><\/div><div><span class="mono" data-i18n-skip>\/srv\/mysql<\/span>/,
  );
  assert.match(html, /<span>Confirmed by<\/span> <span class="mono" data-i18n-skip>kim<\/span>/);
  assert.match(html, /<div class="muted" data-i18n-skip>the data lives on the SAN<\/div>/);
});

// The question the page exists to answer: which of these holds data. A
// correction counts, so a service the operator called stateful is in.
test("the stateful chip narrows the table to the services that hold data", async () => {
  const { servicesSection, state } = await loadApp(["servicesSection", "state"]);
  const items = [
    service({ name: "mysqld.service" }),
    service({ name: "fwupd.service", statefulCandidate: "no", statefulReason: "", dataPaths: [] }),
    service({
      name: "nginx.service",
      statefulCandidate: "no",
      statefulReason: "",
      dataPaths: [],
      operatorStateful: "yes",
    }),
  ];
  assert.match(servicesSection({}, report(items), "node-1"), /data-service-filter="stateful">Stateful 2/);
  state.serviceFilter = "stateful";
  try {
    const html = servicesSection({}, report(items), "node-1");
    assert.match(html, /mysqld\.service/);
    assert.match(html, /nginx\.service/);
    assert.doesNotMatch(html, /fwupd\.service/);
    assert.match(html, /2 of 3/);
  } finally {
    state.serviceFilter = "all";
  }
});

// The verdict says why it is unknown without touching the state beside it: an
// undescribed service is still running. A missing one is said to be missing
// once, by its pill.
test("a service that lost its description keeps its state, and a missing one says so once", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const lost = (over) => report([service({ statefulCandidate: "unknown", dataPaths: [], ...over })]);
  const undescribed = servicesSection({}, lost({ statefulReason: "not-described" }), "node-1");
  assert.match(undescribed, /<td class="ok"><i class="dot"><\/i><span>Active<\/span><\/td>/);
  assert.match(undescribed, /<span>No longer described<\/span>/);
  assert.doesNotMatch(undescribed, /Missing/);

  const gone = servicesSection({}, lost({ statefulReason: "missing", missing: true, state: "absent", sub: "" }), "node-1");
  assert.match(gone, /<span>Verdict unknown<\/span>/);
  assert.equal(gone.match(/missing/gi).length, 1);

  // An unknown verdict with no reason given is a plain unknown, never missing:
  // the envelope's status is what says why, and the pill is what says missing.
  const bare = servicesSection({}, lost({ statefulReason: "" }), "node-1");
  assert.match(bare, /<span>Verdict unknown<\/span>/);
  assert.doesNotMatch(bare, /Missing/);
});

test("a confirmed service no report ever placed shows no kind and who confirmed it", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({ kind: "", firstSeenAt: null, lastSeenAt: null, confirmed: true, confirmedBy: "kim", confirmedAt: "2026-12-01T05:27:03Z" }),
    ]),
    "node-1",
  );
  assert.match(html, /<td>Unknown kind<\/td>/);
  assert.match(html, /<span>Confirmed by<\/span> <span class="mono" data-i18n-skip>kim<\/span> <span class="mono">12\/1, /);
  assert.doesNotMatch(html, /null|Invalid/);
});

// An operator reads the chip counts, so what nobody reported is not counted as
// stopped.
test("the inactive chip counts only services known to be inactive", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const items = ["active", "inactive", "unknown", "absent", "failed"].map((state) => service({ name: `${state}.service`, state, sub: "" }));
  const html = servicesSection({}, report(items), "node-1");
  assert.match(html, />Inactive 1</);
  assert.match(html, />All 5</);
});

// The report describes only services worth recovering. A failed oneshot is not
// one, and was on this page before discovery existed.
test("a unit the report does not describe is still listed, with nothing to confirm", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const inventory = {
    services: [
      { name: "backup.service", active: "failed", sub: "failed" },
      { name: "mysqld.service", active: "active", sub: "running" },
    ],
  };
  const html = servicesSection(inventory, report([service({ name: "mysqld.service" })]), "node-1");
  assert.match(html, />All 2</);
  assert.match(html, />Failed 1</);
  assert.match(html, /data-i18n-skip>backup\.service</);
  // There is no verdict to confirm on a row no service report supplied. A
  // recovery is still offered: the unit is failed, and that is read off the
  // node's own inventory rather than off a verdict.
  assert.doesNotMatch(
    html,
    /data-action="confirm-service" data-resource-id="node-1" data-service-name="backup\.service"/,
  );
  assert.match(
    html,
    /data-action="recover-service" data-resource-id="node-1" data-service-name="backup\.service"/,
  );
  assert.match(
    html,
    /data-action="confirm-service" data-resource-id="node-1" data-service-name="mysqld\.service"/,
  );
});

test("an empty list the agent cut does not say the node runs nothing", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection({}, report([], { truncated: true }), "node-1");
  assert.match(html, /Only part of this node's services is shown/);
  assert.doesNotMatch(html, /This node runs no service/);
});

// The dialog offers the discovered port even when no check is chosen, and the
// server refuses a port on a check that does not read one.
test("saving a service sends a port only for a check that reads one", async () => {
  const { servicePayload } = await loadApp(["servicePayload"]);
  const saved = (type) => {
    const fields = { "#service-stateful": "", "#service-paths": "", "#service-note": "", "#service-health": type, "#service-health-port": "22" };
    globalThis.document = { querySelector: (selector) => ({ value: fields[selector] }) };
    return servicePayload().healthCheck;
  };
  assert.deepEqual(["none", "unit-active", "listen-port", "http"].map(saved), [
    { type: "none", port: 0 },
    { type: "unit-active", port: 0 },
    { type: "listen-port", port: 22 },
    { type: "http", port: 22 },
  ]);
});

// The row an operator has to act on: a packaged database whose data directory
// is nowhere in its arguments. It holds data, and the row says the paths
// beside it are not where that data lives, so somebody fills it in.
test("a database whose data directory was not found says so and still holds data", async () => {
  const { servicesSection, serviceCorrectionFields } = await loadApp([
    "servicesSection",
    "serviceCorrectionFields",
  ]);
  const mysqld = service({
    name: "mysqld.service",
    statefulCandidate: "yes",
    statefulReason: "database-data-unknown",
    database: "mysqld",
    databaseDataUnknown: true,
    dataPaths: [],
    configPaths: [{ path: "/etc/mysql", signal: "configuration-directory" }],
  });
  const html = servicesSection({}, report([mysqld]), "node-1");
  assert.match(html, /<span>Holds data<\/span>/);
  assert.match(
    html,
    /<span>Database data directory not found<\/span> <span class="mono" data-i18n-skip>mysqld<\/span>/,
  );
  // Never the words for a service that writes nothing.
  assert.doesNotMatch(html, /No data path found/);
  assert.match(html, /data-service-name="mysqld\.service"/);
  // And the dialog where the operator writes the path says it too.
  assert.match(
    serviceCorrectionFields(mysqld),
    /<span>Database data directory not found<\/span> <span class="mono" data-i18n-skip>mysqld<\/span>/,
  );
  // A database whose directory was found says nothing of the sort.
  const found = servicesSection(
    {},
    report([
      service({
        database: "mysqld",
        databaseDataUnknown: false,
        dataPaths: [{ path: "/var/lib/mysql", signal: "database-data-directory" }],
      }),
    ]),
    "node-1",
  );
  assert.doesNotMatch(found, /Database data directory not found/);
});

// The database's name is machine text, so it can carry markup; and a reading
// that failed is still said once the database settles the verdict.
test("a database name is escaped, and a reading that failed is still shown", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const html = servicesSection(
    {},
    report([
      service({
        name: "redis",
        kind: "container",
        statefulCandidate: "yes",
        statefulReason: "database-data-unknown",
        database: "<img src=x>",
        databaseDataUnknown: true,
        unreadable: "mounts",
        dataPaths: [],
      }),
    ]),
    "node-1",
  );
  assert.match(html, /&lt;img src=x&gt;/);
  assert.doesNotMatch(html, /<img/);
  // The verdict is settled, and why part of it could not be read is not lost.
  assert.match(html, /<span>Holds data<\/span>/);
  assert.match(html, /<span>Container mounts unreadable<\/span>/);
});

// A runtime that is installed and will not answer leaves the same empty list
// as a host with no runtime, and this table is where an operator would read
// that as "no containers here".
test("a node whose containers could not be read says so instead of listing none", async () => {
  const { servicesSection } = await loadApp(["servicesSection"]);
  const refused = (items, over = {}) =>
    servicesSection({}, report(items, { containerRuntimesUnreadable: ["docker"], ...over }), "node-1");

  const html = refused([service({ name: "ssh.service" })]);
  assert.match(
    html,
    /<span class="muted"><span>This node's containers could not be read<\/span> <span class="mono" data-i18n-skip>docker<\/span><\/span>/,
  );
  // An empty table on such a node is not a node that runs nothing.
  const empty = refused([]);
  assert.match(empty, /This node's containers could not be read/);
  assert.doesNotMatch(empty, /This node runs no service/);
  // A host with no runtime installed says nothing of the sort.
  assert.doesNotMatch(
    servicesSection({}, report([service()]), "node-1"),
    /containers could not be read/,
  );
  // The runtime's name comes from the node, so it can carry markup.
  const evil = servicesSection(
    {},
    report([], { containerRuntimesUnreadable: ["<img src=x>", "podman"] }),
    "node-1",
  );
  assert.match(evil, /&lt;img src=x&gt;, podman/);
  assert.doesNotMatch(evil, /<img/);
});

// The dictionary is only half the promise: the words the table renders have to
// be the words the dictionary holds, down to the apostrophe, or a Korean
// console shows them in English.
test("the notes this adds render in Korean exactly as they are written", async () => {
  const { servicesSection, setLang, translateLive } = await loadApp([
    "servicesSection",
    "setLang",
    "translateLive",
  ]);
  const html = servicesSection(
    {},
    report(
      [
        service({
          name: "mysqld.service",
          database: "mysqld",
          databaseDataUnknown: true,
          unreadable: "mounts",
          dataPaths: [],
        }),
      ],
      { containerRuntimesUnreadable: ["docker"] },
    ),
    "node-1",
  );
  const rendered = [...html.matchAll(/<span>([^<]+)<\/span>/g)].map((m) => m[1]);
  setLang("ko");
  try {
    for (const words of [
      "Database data directory not found",
      "Container mounts unreadable",
      "This node's containers could not be read",
    ]) {
      assert.ok(rendered.includes(words), `${words} is not rendered as written`);
      assert.notEqual(translateLive(words), words, words);
    }
  } finally {
    setLang("en");
  }
});

test("every word the services section adds has Korean", () => {
  const strings = [
    "Kind",
    "Stateful",
    "Stateful candidate",
    "Candidate paths",
    "Service discovery",
    "Holds data",
    "No data path found",
    "Verdict unknown",
    "Unit properties unreadable",
    "Container mounts unreadable",
    "Path list truncated",
    "No longer described",
    "Unknown kind",
    "The agent could not read this node's services",
    "This report is out of date",
    "This node runs no service",
    "Listening on port",
    "Missing",
    "Corrected by operator",
    "Confirmed by",
    "Operator paths",
    "Configuration",
    "Confirm or correct",
    "Only part of this node's services is shown",
    "State directory",
    "Logs directory",
    "Working directory",
    "Writable path",
    "Bind mount",
    "Volume",
    "Database data directory",
    "Database data directory not found",
    "This node's containers could not be read",
    "Configuration directory",
    "Unit file",
    "Health check",
    "No health check",
    "Listening port",
    "HTTP request",
    "Unit active",
    "DISCOVERED",
    "OPERATOR VERDICT",
    "DATA PATHS",
    "HEALTH CHECK",
    "HEALTH CHECK PORT",
    "Keep the discovered verdict",
    "Keeping the discovered verdict also clears a correction already recorded.",
    "Comma-separated absolute paths, kept apart from the discovered ones. Leave empty to rely on what was discovered.",
    "Recorded for a later phase to run. Nothing probes it yet.",
    "Why this verdict",
    // Already in the dictionary, and the section leans on them.
    "Not reported by this agent",
    "Unit",
    "Container",
    "State",
    "Active",
    "Failed",
    "Inactive",
    "Absent",
    "Unknown",
  ];
  for (const s of strings) {
    assert.ok(ko[s], s);
    assert.notEqual(ko[s], s, s);
  }
});
