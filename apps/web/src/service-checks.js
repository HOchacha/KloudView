// The console view of a service check: how an operator wrote down that a
// service can be proved to answer, and what the KloudView server learnt by
// going and asking it from outside the node.
//
// A port being open is not a service answering, and that distinction is the
// whole of why these screens exist. So four rules hold over every view here.
//
// The first is that the three answers have to read differently on a printed
// page, on a bad projector and to a reader who sees no colour at all. Each
// carries its own word, its own bracket shape in mono, its own border shape and
// its own glyph through the tone classes styles.css gives a shape to (✓ ✕ ? !
// ▸). The colour is the last of the four signals and never the only one.
//
// The second is that a check that did not run is never drawn as a pass. A
// switched-off check and a MySQL check -- which this server declares and never
// asks -- carry markers of their own on the declaration as well as on the
// reading, because a gap an operator cannot see is a gap a procedure walks past.
//
// The third is that what a reading proved and did not prove is shown in the
// server's own sentences, marked data-i18n-skip, never paraphrased here. What
// it did not prove is beside the answer and never behind a disclosure: a reader
// who takes "it answered" for "the service is well" is the exact failure that
// list exists to prevent.
//
// The fourth is the convention the fencing screens already hold to: a bare
// <span> holds a word from the dictionary, and anything carrying somebody's
// text -- an address, a file name, a database's own answer -- is escaped and
// marked.
import { card } from "./components.js";
import { formatDateTime, formatSpan } from "./i18n.js";
import { escapeHTML } from "./ui.js";

// ---- what one reading concluded ----

// The outcomes, as the server names them. Only the five classes styles.css
// gives a glyph may be used as a tone.
export const CHECK_OUTCOME_TONES = {
  answered: "ok",
  "not-as-expected": "critical",
  unknown: "unknown",
};
export const CHECK_OUTCOME_TEXT = {
  answered: "It answered",
  "not-as-expected": "Not what was asked for",
  unknown: "Nothing was concluded",
};
// The text marker. Each answer opens with a different character as well as
// carrying a different word, so the three are told apart by shape in a
// black-and-white printout and by anybody who reads the marker aloud.
export const CHECK_OUTCOME_MARKS = {
  answered: "[IT ANSWERED]",
  "not-as-expected": "{NOT AS EXPECTED}",
  unknown: "<NOTHING CONCLUDED>",
};
// The class that gives each marker its own border shape, for the same reason.
export const CHECK_OUTCOME_SHAPES = {
  answered: "answered",
  "not-as-expected": "not-as-expected",
  unknown: "not-known",
};
// What each answer means for the decision in front of the reader.
export const CHECK_OUTCOME_MEANING = {
  answered:
    "Something answered this server at this address, at this moment, and it answered what the declaration asked for. It does not say the service is well; what it leaves open is listed beside it every time.",
  "not-as-expected":
    "An answer came back and it is not the one asked for: the wrong status, the text missing, a database in recovery or read-only, or a connection refused outright by a host that is up.",
  unknown:
    "Nothing was concluded. A timeout, a certificate that is not the expected one, a credential that would not resolve, or a check that did not run all look exactly like this, and none of them is a pass.",
};

// Two things a declaration can say before any reading is taken, each with its
// own word, marker and border shape, because neither is a pass and a reader
// skimming a list of checks has to see that at a glance.
export const CHECK_STANDING_TEXT = {
  asked: "This server asks this question",
  "never-checked": "Declared and never checked",
  "switched-off": "Switched off, so it is not asked",
};
export const CHECK_STANDING_MARKS = {
  asked: "[ASKED]",
  "never-checked": "(NEVER CHECKED)",
  "switched-off": "/SWITCHED OFF/",
};
export const CHECK_STANDING_SHAPES = {
  asked: "answered",
  "never-checked": "never-checked",
  "switched-off": "switched-off",
};
export const CHECK_STANDING_TONES = {
  asked: "ok",
  "never-checked": "warn",
  "switched-off": "info",
};

// ---- what a person may write down ----

// What kind of question a check asks, strongest evidence first.
export const CHECK_KIND_TEXT = {
  postgresql: "PostgreSQL, asked whether it would take a write",
  mysql: "MySQL or MariaDB, declared and never asked",
  http: "HTTP, asked for a page",
  tcp: "TCP, a connection and nothing else",
};
// What each kind proves, and what it cannot. Written on the form and on the
// page, because the difference between them is the difference between evidence
// and a socket.
export const CHECK_KIND_NOTE = {
  postgresql:
    "This server connects, authenticates, and reads whether the session it was given is in recovery or read-only. It never writes.",
  mysql:
    "This server has no MySQL client, so a check of this kind is stored and never asked. Every reading of it concludes nothing and says so.",
  http: "This server asks for one page and reads the status, and the body only where a string to look for was written down.",
  tcp: "This server opens a connection and reads nothing but whether it stayed open. It is the weakest check there is.",
};

// The sentence that keeps a MySQL check from reading as a service with no gap.
export const MYSQL_NOT_CHECKED_TEXT =
  "MySQL is declared here and never checked. The kind is kept so that an operator who writes down how their MySQL would be proved puts the gap on a screen, rather than the service looking as though nobody thought about it. A procedure that reads this as a service being back is reading a check that did not run.";

// The sentence that keeps a switched-off check from reading as a pass.
export const SWITCHED_OFF_TEXT =
  "A check kept but not asked. A gap an operator has recorded is better on a screen than deleted, and a reading of a switched-off check concludes nothing and is never a pass.";

// Why what a reading did not prove is on the screen beside the answer.
export const NOT_PROVEN_RULE_TEXT =
  "No check this server can make says a service is well. What a reading leaves open is therefore never empty and never behind a disclosure: it is the half of the answer a person deciding whether to start a replacement server has to read.";

// How a service's certificate is checked. Three ways, and no fourth: a service
// reached over TLS is checked one of these ways, and a service reached over
// plain HTTP has no certificate for a mode to apply to.
export const CHECK_TRUST_TEXT = {
  ca: "Checked against a named authority",
  pin: "One pinned certificate and no other",
  system: "Checked against this host's own authorities",
};
export const CHECK_TRUST_RULE_TEXT =
  "A service reached over TLS has its certificate checked one of these three ways. There is no fourth way and nothing on this screen turns the check off. A check with no mode reaches the service over plain HTTP, which is allowed because a bank's internal service often answers that way, and every reading taken that way says in so many words that nothing authenticated who answered.";

// What this console may say about a credential: its name, and whether this
// server can read the file. Never a byte of what the file holds.
export const CHECK_CREDENTIAL_RULE_TEXT =
  "These are file names in the credential directory on the KloudView server's own host. The user name and, where a database asks for one, the password are read there when the check runs, and never pass through this screen, this console, or the server's answers.";

// What a check connects as, said on the form, because the smallest credential
// that works is the one worth asking for.
export const CHECK_ROLE_RULE_TEXT =
  "The role a database check connects as needs nothing beyond the right to connect: every reading it takes is a server setting, not a table. Prefer a credential with no password at all and let the database decide by its own host-based rules, or name a client certificate.";

// ---- small pieces every view below is built from ----

const toneMark = (tone, word) =>
  `<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`;
const fact = (label, value) =>
  `<div class="run-fact"><span>${label}</span><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
const factAt = (label, formatted) =>
  `<div class="run-fact"><span>${label}</span><span class="mono">${formatted}</span></div>`;
const factWord = (label, markup) =>
  `<div class="run-fact"><span>${label}</span><span>${markup}</span></div>`;
const spec = (label, value) =>
  `<div class="spec"><label>${label}</label><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
const specAt = (label, formatted) =>
  `<div class="spec"><label>${label}</label><span class="mono">${formatted}</span></div>`;
const specMark = (label, markup) =>
  `<div class="spec"><label>${label}</label><span>${markup}</span></div>`;
const sentences = (list) =>
  `<ul class="fence-sentences">${list
    .map((text) => `<li class="mono wrap-any" data-i18n-skip>${escapeHTML(text)}</li>`)
    .join("")}</ul>`;

// The answer, as four signals at once: a glyph, a bracketed marker, a word,
// and -- last of the four -- a colour. An outcome this console has no word for
// is shown as the server sent it rather than as a blank, under the marker for
// an answer nobody here recognises.
export function checkOutcomeMark(outcome) {
  const known = CHECK_OUTCOME_TEXT[outcome] !== undefined;
  const key = known ? outcome : "unknown";
  return `<span class="fence-outcome ${CHECK_OUTCOME_TONES[key]}"><i class="dot"></i><b class="fence-mark ${
    CHECK_OUTCOME_SHAPES[key]
  }">${escapeHTML(CHECK_OUTCOME_MARKS[key])}</b> <span${
    known || !outcome ? "" : ' data-i18n-skip'
  }>${known || !outcome ? CHECK_OUTCOME_TEXT[key] : escapeHTML(outcome)}</span></span>`;
}

// Where a declaration stands before anybody runs it, drawn with the same four
// signals, so a list of checks shows the gaps in it without a reader having to
// open each one.
export function checkStandingMark(standing) {
  const key = CHECK_STANDING_TEXT[standing] !== undefined ? standing : "asked";
  return `<span class="fence-outcome ${CHECK_STANDING_TONES[key]}"><i class="dot"></i><b class="fence-mark ${
    CHECK_STANDING_SHAPES[key]
  }">${escapeHTML(CHECK_STANDING_MARKS[key])}</b> <span>${CHECK_STANDING_TEXT[key]}</span></span>`;
}

// Where one check stands: switched off first, because an operator who switched
// it off meant it, then the kind this server cannot ask.
export const checkStanding = (check) =>
  check.disabled === true
    ? "switched-off"
    : check.kind === "mysql"
      ? "never-checked"
      : "asked";

// The legend, on the screen rather than in the documentation, because the
// person reading it is reading it during an outage.
export function checkLegendCard() {
  const row = (outcome) =>
    `<tr><td>${checkOutcomeMark(outcome)}</td><td>${CHECK_OUTCOME_MEANING[outcome]}</td></tr>`;
  const standing = (key) =>
    `<tr><td>${checkStandingMark(key)}</td><td>${
      key === "never-checked" ? MYSQL_NOT_CHECKED_TEXT : key === "switched-off" ? SWITCHED_OFF_TEXT : CHECK_KIND_NOTE.http
    }</td></tr>`;
  return card(
    "How to read these answers",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Answer</th><th>What it means</th></tr></thead><tbody>${Object.keys(
      CHECK_OUTCOME_TEXT,
    )
      .map(row)
      .join("")}${standing("never-checked")}${standing("switched-off")}</tbody></table></div><div class="card-body"><div class="field-hint">Every answer carries a word and a marker of its own, so none of them depends on its colour.</div><div class="field-hint">${NOT_PROVEN_RULE_TEXT}</div></div>`,
  );
}

// ---- the declarations ----

// Every credential one check names, with whether this server can read it.
function credentialCell(states = []) {
  if (!states.length) return `<span class="muted">—</span>`;
  return states
    .map(
      (state) =>
        `<div class="run-fact"><span class="mono" data-i18n-skip>${escapeHTML(
          state.ref || "—",
        )}</span><span>${toneMark(
          state.resolves === true ? "ok" : "critical",
          state.resolves === true
            ? "This server can read this file"
            : "This server cannot read this file",
        )}</span></div>`,
    )
    .join("");
}

// What one check asks, in the words of the kind it is.
function questionCell(check) {
  if (check.kind === "http" && check.http) {
    const request = check.http;
    return (
      fact("What it asks for", `${request.method || "GET"} ${request.path || "/"}`) +
      fact("Statuses it accepts", (request.acceptStatus || []).join(", ") || "200") +
      (request.bodyContains
        ? fact("Text the body must hold", request.bodyContains)
        : factWord(
            "Text the body must hold",
            toneMark("warn", "Nothing, so the body is not fetched at all"),
          ))
    );
  }
  if (check.database) {
    return (
      (check.database.database ? fact("Database", check.database.database) : "") +
      factWord(
        "How the certificate is checked",
        CHECK_TRUST_TEXT[check.database.trust?.mode] ||
          `<span>No TLS, so nothing authenticated who answered</span>`,
      )
    );
  }
  return `<span class="muted">—</span>`;
}

// One check as the table holds it.
function checkRow(check) {
  const kind = CHECK_KIND_TEXT[check.kind];
  const standing = checkStanding(check);
  const id = escapeHTML(check.id || "");
  const name = escapeHTML(check.name || "");
  return `<tr><td class="row-head"><span data-i18n-skip>${name}</span>${
    check.note ? `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(check.note)}</div>` : ""
  }</td><td><span${kind ? "" : ' data-i18n-skip'}>${
    kind || escapeHTML(check.kind || "")
  }</span><div class="muted">${
    CHECK_KIND_NOTE[check.kind] ? `<span>${CHECK_KIND_NOTE[check.kind]}</span>` : ""
  }</div></td><td>${checkStandingMark(standing)}${
    standing === "never-checked"
      ? `<div class="muted"><span>${MYSQL_NOT_CHECKED_TEXT}</span></div>`
      : standing === "switched-off"
        ? `<div class="muted"><span>${SWITCHED_OFF_TEXT}</span></div>`
        : ""
  }</td><td>${fact("Where this server dials", `${check.address || "—"}:${Number(check.port || 0)}`)}${factAt(
    "How long it is given",
    formatSpan(Number(check.timeoutSeconds || 0)),
  )}</td><td>${questionCell(check)}</td><td>${credentialCell(
    check.credentials || [],
  )}</td><td><button class="btn btn-sm btn-primary" data-action="run-service-check" data-check-id="${id}" data-target-name="${name}">Check it now</button> <button class="btn btn-sm" data-action="edit-service-check" data-check-id="${id}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-service-check" data-check-id="${id}" data-target-name="${name}">Delete</button></td></tr>`;
}

// One member service of the group, with every check declared for it.
//
// A service with no check is a card of its own rather than a row missing from
// a table, because "this service has no way of being proved" is the thing a
// recovery finds out about on the worst possible day.
function memberCard(member, checks) {
  const nodeId = escapeHTML(member.nodeId || "");
  const service = escapeHTML(member.service || "");
  const add = `<button class="btn btn-sm btn-primary" data-action="create-service-check" data-node-id="${nodeId}" data-service-name="${service}">+ Add a check</button>`;
  return card(
    `<span class="mono" data-i18n-skip>${service}</span> <span class="muted mono" data-i18n-skip>${
      escapeHTML(member.nodeName || member.nodeId || "")
    }</span>`,
    checks.length
      ? `<div class="table-wrap"><table class="table compact"><thead><tr><th>Check</th><th>Kind</th><th>Is it asked?</th><th>Where this server dials</th><th>What it asks</th><th>Files it names</th><th class="col-actions">Actions</th></tr></thead><tbody>${checks
          .map(checkRow)
          .join("")}</tbody></table></div><div class="card-body">${add}</div>`
      : `<div class="card-body"><div class="warning-box"><span>Nothing says how this service can be proved to answer</span> <span>The only answer this product has for it is the node's own agent reporting a listening socket, and a socket being open is not a service answering.</span></div>${add}</div>`,
  );
}

// The whole panel: every service the group protects, and every check declared
// for it.
export function serviceChecksView(items = [], members = [], groupName = "", groupId = "") {
  const held = (member) =>
    items.filter(
      (check) => check.nodeId === member.nodeId && check.service === member.service,
    );
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(groupName)}</strong></p>` +
    `<div class="warning-box"><span>A check is this server asking the service, over the network, from outside its node</span> <span>It is not a socket an agent reported. An agent reporting at all means the node it runs on is the node that was supposed to be dead.</span></div>` +
    `<div class="card-body"><button class="btn btn-primary" data-action="create-service-check" data-group-id="${escapeHTML(
      groupId,
    )}">+ Add a check</button></div>` +
    (members.length
      ? members.map((member) => memberCard(member, held(member)) + `<div style="height:12px"></div>`).join("")
      : `<div class="empty">This group protects no services, so there is nothing to prove</div>`) +
    checkLegendCard()
  );
}

// ---- one reading ----

// Everything that came back, named the way the engine that produced it names
// it. A bank's examiner asks what was read, not what was concluded from it.
function readingsTable(readings = []) {
  const row = (reading) =>
    `<tr><td class="mono" data-i18n-skip>${escapeHTML(reading.name || "")}</td><td class="mono wrap-any" data-i18n-skip>${escapeHTML(
      reading.value || "",
    )}</td></tr>`;
  return `<div class="table-wrap"><table class="table compact"><thead><tr><th>What was read</th><th>What it said</th></tr></thead><tbody>${
    readings.length
      ? readings.map(row).join("")
      : `<tr><td colspan="2"><div class="empty">Nothing was read</div></td></tr>`
  }</tbody></table></div>`;
}

// One reading in full.
//
// The order is the argument. The answer, then the sentence, then what the
// reading did not prove, then what it did, then the readings themselves. What
// it did not prove comes before what it did because a reader who stops after
// the first green marker is the reader this screen is written for.
export function checkResultView(result = {}) {
  const notProven = result.notProven || [];
  const proven = result.proven || [];
  return (
    `<div class="spec-grid">${specMark("What this reading settled", checkOutcomeMark(result.outcome))}${spec(
      "Check",
      result.name || "—",
    )}${spec("Service", result.service || "—")}${spec("Server", result.nodeId || "—")}${specMark(
      "Kind",
      CHECK_KIND_TEXT[result.kind] || `<span class="mono" data-i18n-skip>${escapeHTML(result.kind || "")}</span>`,
    )}${spec("What was dialled", result.target || "—")}${specAt(
      "Started",
      formatDateTime(result.startedAt),
    )}${specAt("Finished", formatDateTime(result.finishedAt))}</div>` +
    `<div class="card-body">${
      result.kind === "mysql"
        ? `<div class="warning-box"><span>${MYSQL_NOT_CHECKED_TEXT}</span></div>`
        : ""
    }<div class="section-label"><span>What this reading says in one sentence</span></div><div class="muted mono wrap-any" data-i18n-skip>${escapeHTML(
      result.summary || "",
    )}</div>` +
    `<div class="section-label"><span>What this reading did not prove</span></div>${
      notProven.length
        ? sentences(notProven)
        : `<div class="warning-box"><span>The server sent no list of what this reading leaves open</span> <span>${NOT_PROVEN_RULE_TEXT}</span></div>`
    }<div class="field-hint">${NOT_PROVEN_RULE_TEXT}</div>` +
    `<div class="section-label"><span>What this reading proved</span></div>${
      proven.length ? sentences(proven) : `<div class="empty">Nothing was proved</div>`
    }` +
    `<div class="section-label"><span>What came back</span></div>${readingsTable(result.readings)}</div>`
  );
}

// ---- the form ----

// The form a check is written down on.
//
// It has no field that could carry a secret. The user name and any password
// live in a file on the KloudView server's own host and are named by reference,
// so there is no password input anywhere on this screen, and the form says
// where the login actually lives so nobody looks for one.
//
// Which block is shown follows the kind, because the server refuses a block
// that belongs to another kind rather than ignoring it: a block that is
// ignored is an expectation the operator believes is being checked.
export function serviceCheckFields(check = {}, members = []) {
  const existing = Boolean(check.id);
  const kind = check.kind || "postgresql";
  const request = check.http || {};
  const connection = check.database || {};
  const trust = (check.kind === "http" ? request.trust : connection.trust) || {};
  const option = (value, label, chosen, skip = false) =>
    `<option value="${escapeHTML(value)}" ${chosen === value ? "selected" : ""}${
      skip ? " data-i18n-skip" : ""
    }>${label}</option>`;
  const serviceRow = existing
    ? `<div class="form-row"><label>SERVICE</label><div class="mono" data-i18n-skip>${escapeHTML(
        check.service || "",
      )}</div><input id="check-member" type="hidden" value="${escapeHTML(
        `${check.nodeId || ""}|${check.service || ""}`,
      )}"></div>`
    : // A row in a member's card names its own service, so the form opens on
      // it; the group's own button opens on the first.
      `<div class="form-row"><label>SERVICE</label><select id="check-member">${members
        .map((member) =>
          option(
            `${member.nodeId || ""}|${member.service || ""}`,
            escapeHTML(`${member.service || ""} · ${member.nodeName || member.nodeId || ""}`),
            `${check.nodeId || ""}|${check.service || ""}`,
            true,
          ),
        )
        .join("")}</select><div class="field-hint">A check belongs to the service on the node, not to the group. How to prove this database answers does not stop being true because somebody reorganised which group that node fails over with.</div></div>`;
  return (
    `<div class="warning-box"><span>${CHECK_CREDENTIAL_RULE_TEXT}</span></div>` +
    serviceRow +
    `<div class="form-row"><label>WHAT THIS CHECK IS CALLED</label><input id="check-name" value="${escapeHTML(
      check.name || "",
    )}" placeholder="accepts writes" autocomplete="off"><div class="field-hint">One service can carry up to four checks, so each needs a name somebody can act on at three in the morning.</div></div>` +
    `<div class="form-row"><label>KIND</label><select id="check-kind">${Object.entries(
      CHECK_KIND_TEXT,
    )
      .map(([value, label]) => option(value, label, kind))
      .join("")}</select>${Object.values(CHECK_KIND_NOTE)
      .map((note) => `<div class="field-hint">${note}</div>`)
      .join("")}</div>` +
    `<div class="form-row"><label>WHERE THIS SERVER DIALS</label><input id="check-address" value="${escapeHTML(
      check.address || "",
    )}" placeholder="192.0.2.10 or db.example.com" autocomplete="off"><div class="field-hint">Written down separately from anything an agent reported, because the whole point is to reach the service without asking the node. A name nothing answers for yet is kept: on a disaster day the name is one of the things that moves.</div></div>` +
    `<div class="form-row"><label>PORT</label><input id="check-port" type="number" min="1" max="65535" value="${Number(
      check.port || 0,
    )}" autocomplete="off"></div>` +
    `<div class="form-row"><label>HOW LONG ONE READING IS GIVEN</label><input id="check-timeout" type="number" min="1" max="30" value="${Number(
      check.timeoutSeconds || 0,
    )}" autocomplete="off"><div class="field-hint">Seconds, 1 to 30, or empty for 5. A check that has not answered in half a minute has told the operator what they need to know.</div></div>` +
    `<div class="form-row" data-check-block="http"><label>WHAT IT ASKS FOR</label><select id="check-method">${["GET", "HEAD"]
      .map((value) => option(value, value, request.method || "GET", true))
      .join("")}</select><div class="field-hint">A check is a read, so it asks with GET or HEAD and nothing else. This server does not POST into a service to find out whether it is up.</div></div>` +
    `<div class="form-row" data-check-block="http"><label>PATH</label><input id="check-path" value="${escapeHTML(
      request.path || "",
    )}" placeholder="/healthz" autocomplete="off"></div>` +
    `<div class="form-row" data-check-block="http"><label>STATUSES IT ACCEPTS</label><input id="check-status" value="${escapeHTML(
      (request.acceptStatus || []).join(", "),
    )}" placeholder="200" autocomplete="off"><div class="field-hint">Up to eight codes, separated by commas, or empty for 200.</div></div>` +
    `<div class="form-row" data-check-block="http"><label>TEXT THE BODY MUST HOLD</label><input id="check-body" value="${escapeHTML(
      request.bodyContains || "",
    )}" placeholder='"status":"ok"' autocomplete="off"><div class="field-hint">Without it the body is not fetched at all, which is what makes a check against a load balancer's canned 200 worth so much less. A HEAD asks for no body, so it cannot be checked for text.</div></div>` +
    `<div class="form-row" data-check-block="postgresql"><label>DATABASE</label><input id="check-database" value="${escapeHTML(
      connection.database || "",
    )}" placeholder="kloudview" autocomplete="off"><div class="field-hint">PostgreSQL needs one, because there is no connection without one. MySQL takes none: it connects to the server and reads the server's own settings.</div></div>` +
    `<div class="form-row" data-check-block="database"><label>CREDENTIAL FILE</label><input id="check-credential" value="${escapeHTML(
      connection.credentialRef || "",
    )}" placeholder="pg-check" autocomplete="off"><div class="field-hint">${CHECK_ROLE_RULE_TEXT}</div></div>` +
    `<div class="form-row" data-check-block="database"><label>CLIENT CERTIFICATE FILE</label><input id="check-client-certificate" value="${escapeHTML(
      connection.clientCertificateRef || "",
    )}" placeholder="pg-check-cert" autocomplete="off"><div class="field-hint">A file holding the certificate and its private key this server presents. With it, and a credential with no password, nothing that can reach the database is a secret this server could leak in an answer.</div></div>` +
    `<div class="form-row"><label>HOW THE CERTIFICATE IS CHECKED</label><select id="check-trust">${[
      option("", "No TLS, because this service answers in the open", trust.mode || ""),
      ...Object.entries(CHECK_TRUST_TEXT).map(([value, label]) =>
        option(value, label, trust.mode || ""),
      ),
    ].join("")}</select><div class="field-hint">${CHECK_TRUST_RULE_TEXT}</div></div>` +
    `<div class="form-row"><label>AUTHORITY FILE</label><input id="check-ca" value="${escapeHTML(
      trust.caRef || "",
    )}" placeholder="service-ca" autocomplete="off"><div class="field-hint">The name of the authority's certificate in the credential directory, for a service checked against a named authority.</div></div>` +
    `<div class="form-row"><label>PINNED CERTIFICATE</label><input id="check-pin" value="${escapeHTML(
      trust.pin || "",
    )}" placeholder="sha256:1f2e…" autocomplete="off"><div class="field-hint">The digest of the one certificate accepted. A digest is public: it is not a secret and nothing here asks for one.</div></div>` +
    `<div class="form-row"><label>NAME ON THE CERTIFICATE</label><input id="check-server-name" value="${escapeHTML(
      trust.serverName || "",
    )}" placeholder="db.example.com" autocomplete="off"><div class="field-hint">Only where the name on the certificate is not the address above, which is the normal case for a service reached by address.</div></div>` +
    `<div class="form-row"><label>IS IT ASKED?</label><select id="check-disabled">${[
      option("no", CHECK_STANDING_TEXT.asked, check.disabled === true ? "yes" : "no"),
      option("yes", CHECK_STANDING_TEXT["switched-off"], check.disabled === true ? "yes" : "no"),
    ].join("")}</select><div class="field-hint">${SWITCHED_OFF_TEXT}</div></div>` +
    `<div class="form-row"><label>WHY THIS IS THE RIGHT QUESTION</label><textarea id="check-note" maxlength="1000" rows="2" placeholder="The front-office database; the console reads from the replica">${escapeHTML(
      check.note || "",
    )}</textarea><div class="field-hint">For whoever reads it on the day, who will not be whoever wrote it.</div></div>`
  );
}

// What a delete is about to remove, named, as every destructive dialog here
// names the record it is offered for.
export function deleteServiceCheckConfirm(check = {}) {
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(check.name || "")}</strong></p>` +
    `<p>This removes one way of proving this service answers. Nothing is sent to the service and nothing about it changes; what goes is the question, so on the day its node fails there is one less thing to ask.</p>` +
    `<div class="spec-grid">${spec("Service", check.service || "—")}${spec(
      "Server",
      check.nodeId || "—",
    )}${specMark(
      "Kind",
      CHECK_KIND_TEXT[check.kind] || `<span class="mono" data-i18n-skip>${escapeHTML(check.kind || "")}</span>`,
    )}</div>` +
    `<div class="card-body"><div class="field-hint">A check nobody can run right now is better switched off than deleted, so the gap stays on the screen.</div></div>`
  );
}
