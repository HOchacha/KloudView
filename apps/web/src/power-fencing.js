// The console view of a server's management controller: what an operator
// recorded about it, what it says about the power, what a fence proved, and
// what two people's word amounts to when nothing could be proved at all.
//
// Everything here is read by somebody under pressure, so three rules hold over
// every view in this file.
//
// The first is the one this whole screen exists for: proven, attested, not
// known and refused have to be four different answers on a printed page, on a
// bad projector and to a reader who sees no colour at all. So each carries its
// own word, its own bracket shape in mono, and its own glyph through the tone
// classes styles.css gives a shape to (✓ ! ? ✕ ▸). The colour is the last of the
// four signals and never the only one.
//
// The second is that what the server proved and did not prove is shown in the
// server's own sentences, marked data-i18n-skip, never paraphrased here. A
// console that rewrote them would be a second opinion on the one thing nobody
// may have two opinions about.
//
// The third is the convention the run views already hold to: a bare <span>
// holds a word from the dictionary, and anything carrying somebody's text --
// an address, a file name, a controller's own answer -- is escaped and marked.
import { card } from "./components.js";
import { formatDateTime, formatSpan, formatWhen } from "./i18n.js";
import { escapeHTML } from "./ui.js";

// ---- what a fence attempt settled ----

// The outcomes, as the server names them. Only the five classes styles.css
// gives a glyph may be used as a tone.
export const FENCE_OUTCOME_TONES = {
  fenced: "ok",
  attested: "warn",
  unknown: "unknown",
  refused: "critical",
  powered_on: "info",
};
export const FENCE_OUTCOME_TEXT = {
  fenced: "Reported off by its controller",
  attested: "Attested by people",
  unknown: "Not known",
  refused: "Refused",
  powered_on: "Powered on",
};
// The text marker. Each outcome has its own brackets as well as its own word,
// so the four are told apart by shape in a black-and-white printout and by
// anybody who reads the marker aloud.
export const FENCE_OUTCOME_MARKS = {
  fenced: "[CONTROLLER SAYS OFF]",
  attested: "(ATTESTED, NOT PROVEN)",
  unknown: "<NOT KNOWN>",
  refused: "{REFUSED}",
  powered_on: "/POWERED ON/",
};
// The class that gives each marker its own border shape, for the same reason.
export const FENCE_OUTCOME_SHAPES = {
  fenced: "proven",
  attested: "attested",
  unknown: "not-known",
  refused: "refused",
  powered_on: "powered-on",
};
// What each answer means for the decision in front of the reader.
export const FENCE_OUTCOME_MEANING = {
  fenced:
    "The controller reported the power off twice and this server went quiet. Nothing read the server itself. This is the only answer a replacement may start on.",
  attested:
    "People looked and said this server is off or cut off. Nothing measured it, so this is not proof, and it runs out.",
  unknown:
    "Nothing was proved either way. A controller that took the request and did nothing looks exactly like this, so a person decides what happens next.",
  refused:
    "Nothing was sent to the controller. The lines under what this did not prove say why, and what to do instead.",
  powered_on:
    "The controller reports this server is on. That is what a failback wants, and what a fence must never end on.",
};

// What the controller was asked to do. The closed list the server holds to: a
// procedure cannot ask a controller for anything else.
export const POWER_ACTION_TEXT = {
  "power.read": "Read the power state",
  "power.off": "Cut the power",
  "power.on": "Switch the server on",
};

// A power state as a controller writes it. Only Off is off: a controller
// reporting PoweringOff is reporting a server that is still running, so
// anything else is shown as the controller wrote it rather than rounded.
export const POWER_STATE_TEXT = { Off: "The power is off", On: "The power is on" };

// ---- the controller record ----

export const CONTROLLER_KIND_TEXT = {
  redfish: "Redfish, acted on",
  ipmi: "IPMI, recorded and never acted on",
};
// What this server can do through each kind. An IPMI controller is written
// down because an operator who has one has a real gap, and a gap nobody wrote
// down is a node that looks as though nobody thought about it.
export const CONTROLLER_KIND_NOTE = {
  redfish: "This server reads and changes the power through this controller.",
  ipmi: "This server never sends anything to this controller. It is recorded so the gap is on a screen.",
};

// How a controller's certificate is checked. There are two ways and there is
// no third: nothing in this product records a controller whose certificate is
// not checked, and this screen must not read as though it could.
export const VERIFY_TEXT = {
  ca: "Checked against a named authority",
  pin: "One pinned certificate and no other",
};
export const VERIFY_HINT = {
  ca: "The certificate is checked against the authority named below, and the name is checked against the certificate.",
  pin: "Exactly one certificate is accepted. A controller's certificate is usually self-signed and carries a name nobody reaches it by, which is what a pin is for.",
};
// Said on the form and on the page, because the absence of a third option is
// itself the thing to know.
export const VERIFY_RULE_TEXT =
  "Every controller's certificate is checked. There is no way to record one that is not, and nothing on this screen turns the check off.";

// What this console may say about a credential: its name, and whether this
// server can read the file. Never a byte of what the file holds.
export const CREDENTIAL_TEXT = {
  resolves: "This server can read this file",
  missing: "This server cannot read this file",
};
export const CREDENTIAL_RULE_TEXT =
  "These are file names in the credential directory on the KloudView server's own host. The login itself never passes through this screen, this console, or the server's answers.";

// ---- a person's word ----

// What a person may say. Both mean the same thing -- this server cannot write
// -- by two different checks, and the record keeps which was made.
export const ATTEST_STATE_TEXT = {
  off: "Its power is off",
  isolated: "It can reach neither its storage nor its network",
};
// How they know. The closed list the server holds a word to.
export const ATTEST_METHOD_TEXT = {
  "at-the-rack": "At the rack, by looking at the server",
  pdu: "At the power strip",
  "switch-port": "At the switch port",
  "storage-fabric": "At the storage fabric",
  "controller-console": "At the controller's own console",
};
// Written on every screen that shows a word, because this is the one place a
// recovery rests on a person rather than on a reading.
export const ATTESTED_NOT_PROVEN_TEXT =
  "This is people's word and not proof. Nothing here measured whether this server can write, and the word runs out.";

// ---- who may declare ----

export const PRINCIPAL_KIND_TEXT = { user: "Person", team: "Team" };
export const DECLARER_STANDING_TEXT = {
  may: "Could declare now",
  "may-not": "Could not declare now",
};
// Why the list cannot be added to by the person it would let declare. The
// server refuses it; the screen says so before anybody tries.
export const NO_SELF_ADDITION_TEXT =
  "Nobody can add themselves to this list, through a team or any other way. Ask somebody else who holds the grant below to add you, so that \"add yourself and declare alone\" has no first step.";

// ---- small pieces every view below is built from ----

// A word with the glyph its tone class carries.
const toneMark = (tone, word) =>
  `<span class="${tone}"><i class="dot"></i><span>${word}</span></span>`;
// A labelled line whose value is somebody's text.
const fact = (label, value) =>
  `<div class="run-fact"><span>${label}</span><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
// The same, for a value a formatter already wrote in the reader's language.
const factAt = (label, formatted) =>
  `<div class="run-fact"><span>${label}</span><span class="mono">${formatted}</span></div>`;
// The same, for a word from the dictionary.
const factWord = (label, word) =>
  `<div class="run-fact"><span>${label}</span><span>${word}</span></div>`;
const spec = (label, value) =>
  `<div class="spec"><label>${label}</label><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
const specAt = (label, formatted) =>
  `<div class="spec"><label>${label}</label><span class="mono">${formatted}</span></div>`;
const specMark = (label, markup) =>
  `<div class="spec"><label>${label}</label><span>${markup}</span></div>`;

// The answer, as four signals at once: a glyph, a bracketed marker, a word, and
// -- last of the four -- a colour. An outcome this console has no word for is
// shown as the server sent it rather than as a blank, under the marker for an
// answer nobody here recognises.
export function fenceOutcomeMark(outcome) {
  const known = FENCE_OUTCOME_TEXT[outcome] !== undefined;
  const key = known ? outcome : "unknown";
  // The markers carry angle brackets of their own, so they are written into the
  // page as text like any other value. The dictionary keys on what the browser
  // reads back out of the node, which is the marker as it is spelled here.
  return `<span class="fence-outcome ${FENCE_OUTCOME_TONES[key]}"><i class="dot"></i><b class="fence-mark ${
    FENCE_OUTCOME_SHAPES[key]
  }">${escapeHTML(FENCE_OUTCOME_MARKS[key])}</b> <span${
    known || !outcome ? "" : ' data-i18n-skip'
  }>${
    // An answer with no word at all would be a marker with nothing in it, which
    // reads as decoration rather than as an answer. A missing outcome is
    // reachable whenever a body leaves the field out, so it falls back to the
    // words for the answer nobody can give rather than to an empty span.
    known || !outcome ? FENCE_OUTCOME_TEXT[key] : escapeHTML(outcome)
  }</span></span>`;
}

// The legend. It is on the page rather than in the documentation because the
// person reading it is reading it during an outage, and because a page that
// can be printed has to carry the key to its own markers.
export function fenceLegendCard() {
  const row = (outcome) =>
    `<tr><td>${fenceOutcomeMark(outcome)}</td><td>${FENCE_OUTCOME_MEANING[outcome]}</td></tr>`;
  return card(
    "How to read these answers",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Answer</th><th>What it means</th></tr></thead><tbody>${Object.keys(
      FENCE_OUTCOME_TEXT,
    )
      .map(row)
      .join("")}</tbody></table></div><div class="card-body"><div class="field-hint">Every answer carries a word and a marker of its own, so none of them depends on its colour.</div></div>`,
  );
}

// ---- the controllers themselves ----

// Whether this server can act through a controller at all. The server answers
// it; a record written before the field existed is read by its kind, which is
// the same answer.
const cutsPower = (controller) =>
  controller.cutsPower === undefined ? controller.kind === "redfish" : controller.cutsPower === true;

// What is recorded about a credential: the name of the file and whether this
// server can read it. The day a controller is recorded is the day a typo in it
// is cheap; the day a server has to be switched off is not.
function credentialLine(label, state) {
  if (!state) return "";
  const resolves = state.resolves === true;
  return (
    `<div class="run-fact"><span>${label}</span><span class="mono" data-i18n-skip>${escapeHTML(
      state.ref || "—",
    )}</span></div>` +
    `<div class="muted">${toneMark(
      resolves ? "ok" : "critical",
      resolves ? CREDENTIAL_TEXT.resolves : CREDENTIAL_TEXT.missing,
    )}</div>` +
    (resolves || !state.problem
      ? ""
      : `<div class="muted mono wrap-any" data-i18n-skip>${escapeHTML(state.problem)}</div>`)
  );
}

// How this controller's certificate is checked, written out: the way, and the
// name or the digest it is checked against.
function certificateCell(controller) {
  const way = VERIFY_TEXT[controller.verify];
  const detail =
    controller.verify === "ca"
      ? fact("Authority file", controller.caRef || "—") +
        (controller.serverName ? fact("Name on the certificate", controller.serverName) : "")
      : controller.verify === "pin"
        ? fact("Pinned certificate", controller.pin || "—")
        : "";
  return `<div>${
    way ? `<span>${way}</span>` : `<span class="mono" data-i18n-skip>${escapeHTML(controller.verify || "—")}</span>`
  }</div>${detail}`;
}

// The buttons on one row. A controller this server cannot act through is
// offered none of the three, and says why instead: a disabled button with no
// reason beside it is a screen that has been read as broken.
function controllerActions(controller) {
  const node = escapeHTML(controller.nodeId || "");
  const name = escapeHTML(controller.nodeName || controller.nodeId || "");
  const carries = `data-node-id="${node}" data-target-name="${name}"`;
  const power = cutsPower(controller)
    ? `<button class="btn btn-sm" data-action="check-power-state" ${carries}>Read the power state</button> ` +
      `<button class="btn btn-sm btn-danger" data-action="fence-power" ${carries}>Cut the power</button> ` +
      `<button class="btn btn-sm" data-action="power-on-node" ${carries}>Switch it back on</button> `
    : "";
  return (
    power +
    `<button class="btn btn-sm" data-action="power-fence-attempts" ${carries}>History</button> ` +
    `<button class="btn btn-sm" data-action="edit-power-controller" ${carries}>Edit</button> ` +
    `<button class="btn btn-sm btn-danger" data-action="delete-power-controller" ${carries}>Delete</button>`
  );
}

// One controller, as the table holds it.
function controllerRow(controller) {
  const kind = CONTROLLER_KIND_TEXT[controller.kind];
  const acts = cutsPower(controller);
  return `<tr><td class="row-head"><div class="resource"><span class="resource-icon">PC</span><div><span data-i18n-skip>${escapeHTML(
    controller.nodeName || controller.nodeId || "",
  )}</span><div class="muted mono" data-i18n-skip>${escapeHTML(controller.nodeId || "")}</div></div></div></td><td class="${
    acts ? "ok" : "warn"
  }"><i class="dot"></i><span${kind ? "" : ' data-i18n-skip'}>${
    kind || escapeHTML(controller.kind || "")
  }</span><div class="muted">${
    CONTROLLER_KIND_NOTE[controller.kind] ? `<span>${CONTROLLER_KIND_NOTE[controller.kind]}</span>` : ""
  }</div>${
    acts || !controller.whyNoPower
      ? ""
      : `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(controller.whyNoPower)}</div>`
  }</td><td>${fact("Address", controller.address || "—")}${
    controller.systemId ? fact("System", controller.systemId) : ""
  }</td><td>${certificateCell(controller)}</td><td>${credentialLine(
    "Credential file",
    controller.credential,
  )}${credentialLine("Authority file", controller.authority)}</td><td class="muted wrap-any" data-i18n-skip>${escapeHTML(
    controller.note || "—",
  )}</td><td class="mono muted">${formatWhen(controller.updatedAt)}<div class="muted mono" data-i18n-skip>${escapeHTML(
    controller.updatedBy || "",
  )}</div></td><td>${controllerActions(controller)}</td></tr>`;
}

// The servers nobody has recorded a controller for. It is a card of its own
// rather than a filter, because a server whose power cannot be cut is the thing
// a recovery finds out about on the worst possible day.
function unrecordedCard(nodes) {
  const row = (node) =>
    `<tr><td class="row-head"><span data-i18n-skip>${escapeHTML(
      node.name || node.id || "",
    )}</span><div class="muted mono" data-i18n-skip>${escapeHTML(node.id || "")}</div></td><td><button class="btn btn-sm" data-action="create-power-controller" data-node-id="${escapeHTML(
      node.id || "",
    )}" data-target-name="${escapeHTML(node.name || node.id || "")}">Record a controller</button></td></tr>`;
  return card(
    "Servers with no management controller recorded",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Server</th><th>Actions</th></tr></thead><tbody>${
      nodes.length
        ? nodes.map(row).join("")
        : `<tr><td colspan="2"><div class="empty">Every server this console can see has one recorded</div></td></tr>`
    }</tbody></table></div><div class="card-body"><div class="field-hint">A server with no controller recorded cannot have its power cut from here. What is left for it is two people going to look, which is recorded as attested and never as proven.</div></div>`,
  );
}

// The page. `controllers` is what the server answered; `unrecorded` is the
// servers this console can see that are not among them.
export function powerFencingPage(controllers = [], unrecorded = []) {
  return (
    `<div class="page-head"><div><h1 class="page-title">Power fencing</h1><div class="page-sub">Each server's management controller: read its power, cut it when a recovery needs it, and say honestly what that proved</div></div><div class="head-actions"><button class="btn btn-primary" data-action="create-power-controller">+ Record a controller</button></div></div>` +
    `<div class="warning-box"><span>Cutting a server's power is the one action here that cannot be taken back</span> <span>A fence is proven only when the controller belongs to this server, it reported the power off twice, and the server itself has stopped reporting. Anything short of that is not known.</span></div>` +
    `<div style="height:12px"></div>` +
    card(
      "Management controllers",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Server</th><th>Kind</th><th>Where it is</th><th>Certificate</th><th>Files it names</th><th>Note</th><th>Updated</th><th class="col-actions">Actions</th></tr></thead><tbody>${
        controllers.length
          ? controllers.map(controllerRow).join("")
          : `<tr><td colspan="8"><div class="empty">No management controller is recorded</div></td></tr>`
      }</tbody></table></div><div class="card-body"><div class="field-hint">${CREDENTIAL_RULE_TEXT}</div><div class="field-hint">${VERIFY_RULE_TEXT}</div></div>`,
    ) +
    `<div style="height:12px"></div>` +
    fenceLegendCard() +
    `<div style="height:12px"></div>` +
    unrecordedCard(unrecorded)
  );
}

// The form. A controller record never holds a secret, so this form has no
// field that could carry one: every reference on it is the name of a file on
// the KloudView server's own host, and there is no password input anywhere in
// this console's fencing screens.
export function controllerFields(controller = {}, nodes = []) {
  const existing = Boolean(controller.nodeId);
  const kind = controller.kind || "redfish";
  const verify = controller.verify || "ca";
  const option = (value, label, chosen, skip = false) =>
    `<option value="${escapeHTML(value)}" ${chosen === value ? "selected" : ""}${
      skip ? " data-i18n-skip" : ""
    }>${label}</option>`;
  const nodeRow = existing
    ? `<div class="form-row"><label>SERVER</label><div class="mono" data-i18n-skip>${escapeHTML(
        controller.nodeName || controller.nodeId,
      )}</div><input id="controller-node" type="hidden" value="${escapeHTML(controller.nodeId)}"></div>`
    : `<div class="form-row"><label>SERVER</label><select id="controller-node">${nodes
        .map((node) =>
          option(node.id || "", escapeHTML(node.name || node.id || ""), controller.nodeId || "", true),
        )
        .join("")}</select><div class="field-hint">A controller is recorded against the one server it sits beside. A controller that answers on the server's own address is the server, and cutting its power through itself is not fencing.</div></div>`;
  return (
    nodeRow +
    `<div class="form-row"><label>KIND</label><select id="controller-kind">${Object.entries(
      CONTROLLER_KIND_TEXT,
    )
      .map(([value, label]) => option(value, label, kind))
      .join("")}</select><div class="field-hint">${CONTROLLER_KIND_NOTE.redfish}</div><div class="field-hint">${
      CONTROLLER_KIND_NOTE.ipmi
    }</div></div>` +
    `<div class="form-row"><label>ADDRESS</label><input id="controller-address" value="${escapeHTML(
      controller.address || "",
    )}" placeholder="10.0.0.41 or 10.0.0.41:443" autocomplete="off"><div class="field-hint">The controller's own host or address, with an optional port and nothing else. A scheme, a path or a space is refused.</div></div>` +
    `<div class="form-row"><label>SYSTEM</label><input id="controller-system" value="${escapeHTML(
      controller.systemId || "",
    )}" placeholder="" autocomplete="off"><div class="field-hint">Which system of this controller's to act on. Leave it empty for a controller with exactly one, which is every rack server.</div></div>` +
    `<div class="form-row"><label>HOW THE CERTIFICATE IS CHECKED</label><select id="controller-verify">${Object.entries(
      VERIFY_TEXT,
    )
      .map(([value, label]) => option(value, label, verify))
      .join("")}</select><div class="field-hint">${VERIFY_HINT.ca}</div><div class="field-hint">${
      VERIFY_HINT.pin
    }</div><div class="field-hint">${VERIFY_RULE_TEXT}</div></div>` +
    `<div class="form-row"><label>AUTHORITY FILE</label><input id="controller-ca" value="${escapeHTML(
      controller.caRef || "",
    )}" placeholder="dc1-controller-ca" autocomplete="off"><div class="field-hint">The name of the authority's certificate in the credential directory, for a controller checked against a named authority.</div></div>` +
    `<div class="form-row"><label>NAME ON THE CERTIFICATE</label><input id="controller-server-name" value="${escapeHTML(
      controller.serverName || "",
    )}" placeholder="r1n10-bmc.example.net" autocomplete="off"><div class="field-hint">Only where the name on the certificate is not the address above.</div></div>` +
    `<div class="form-row"><label>PINNED CERTIFICATE</label><input id="controller-pin" value="${escapeHTML(
      controller.pin || "",
    )}" placeholder="sha256:1f2e…" autocomplete="off"><div class="field-hint">The digest of the one certificate accepted, for a pinned controller. A digest is public: it is not a secret and nothing here asks for one.</div></div>` +
    `<div class="form-row"><label>CREDENTIAL FILE</label><input id="controller-credential" value="${escapeHTML(
      controller.credentialRef || "",
    )}" placeholder="r1n10-bmc" autocomplete="off"><div class="field-hint">${CREDENTIAL_RULE_TEXT}</div></div>` +
    `<div class="form-row"><label>NOTE</label><input id="controller-note" value="${escapeHTML(
      controller.note || "",
    )}" placeholder="Rack 1, outlet 4" autocomplete="off"></div>`
  );
}

// What a delete is about to remove, named, as every destructive dialog here
// names the record it is offered from one row among many for.
export function deleteControllerConfirm(controller = {}) {
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(
      controller.nodeName || controller.nodeId || "",
    )}</strong></p>` +
    `<p>This removes what is recorded about this server's management controller. Its power can no longer be read or cut from here until one is recorded again. Nothing is sent to the controller and nothing about the server changes.</p>` +
    `<div class="spec-grid">${spec("Address", controller.address || "—")}${specMark(
      "Kind",
      CONTROLLER_KIND_TEXT[controller.kind] || escapeHTML(controller.kind || ""),
    )}</div>`
  );
}

// Cutting the power asks why, because the reason goes on the record an examiner
// reads a year later, and because nobody does this by accident.
export function fencePowerConfirm(controller = {}) {
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(
      controller.nodeName || controller.nodeId || "",
    )}</strong></p>` +
    `<p>This asks the controller to switch this server off hard, as if its power had been pulled. Anything the server was writing stops where it is. It cannot be taken back from here.</p>` +
    `<div class="spec-grid">${spec("Address", controller.address || "—")}${specAt(
      "Recorded",
      formatDateTime(controller.updatedAt),
    )}</div>` +
    `<div class="card-body"><div class="field-hint">Afterwards the power state is read twice and this server's own reports are checked. Only all of that together is a proven fence; anything less reads as not known.</div></div>` +
    `<div class="form-row"><label>WHY THIS SERVER'S POWER IS BEING CUT</label><textarea id="fence-reason" maxlength="500" placeholder="Say why this server's power is being cut"></textarea><div class="field-hint">It goes on the record with who asked, when, and what was taken as proof.</div></div>`
  );
}

// Switching a server back on is a decision of its own and never the other half
// of a fence, so it asks its own question and carries its own grant.
export function powerOnConfirm(controller = {}) {
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(
      controller.nodeName || controller.nodeId || "",
    )}</strong></p>` +
    `<p>This asks the controller to switch this server on. It is a failback and never part of a fence: a server coming back while a replacement is running is how two of them write at once.</p>` +
    `<div class="spec-grid">${spec("Address", controller.address || "—")}</div>` +
    `<div class="form-row"><label>WHY THIS SERVER IS BEING SWITCHED ON</label><textarea id="power-on-reason" maxlength="500" placeholder="Say why this server is being switched on"></textarea></div>`
  );
}

// Every power state the controller answered with, in the order they were read.
// A reading that failed says so: a controller that shares its server's power
// supply goes quiet when the server does, which looks exactly like a server
// that is off and is not the same thing.
function readingsTable(reads = []) {
  const row = (read, at) =>
    `<tr><td class="mono" data-i18n-skip>${Number(at) + 1}</td><td>${
      read.state
        ? `<span class="${read.state === "Off" ? "ok" : "info"}"><i class="dot"></i><span${
            POWER_STATE_TEXT[read.state] ? "" : ' data-i18n-skip'
          }>${POWER_STATE_TEXT[read.state] || escapeHTML(read.state)}</span></span>`
        : toneMark("unknown", "The controller did not answer")
    }</td><td class="mono">${formatDateTime(read.at)}</td><td class="muted wrap-any" data-i18n-skip>${escapeHTML(
      read.error || "",
    )}</td></tr>`;
  return `<div class="table-wrap"><table class="table compact"><thead><tr><th>Which reading</th><th>What the controller said</th><th>When</th><th>What went wrong</th></tr></thead><tbody>${
    reads.length
      ? reads.map(row).join("")
      : `<tr><td colspan="4"><div class="empty">The power state was never read</div></td></tr>`
  }</tbody></table></div>`;
}

// What was proven and what was not, as two lists, in the sentences the server
// supplied. They are marked data-i18n-skip because they are the server's own
// words with its own figures in them, and a console that rewrote them would be
// offering a second opinion on the one thing nobody may have two of.
function provenLists(attempt) {
  const list = (sentences) =>
    `<ul class="fence-sentences">${sentences
      .map((sentence) => `<li class="mono wrap-any" data-i18n-skip>${escapeHTML(sentence)}</li>`)
      .join("")}</ul>`;
  const proven = attempt.proven || [];
  const unproven = attempt.unproven || [];
  return (
    `<div class="section-label"><span>What this proved</span></div>` +
    (proven.length ? list(proven) : `<div class="empty">Nothing was proved</div>`) +
    `<div class="section-label"><span>What this did not prove</span></div>` +
    (unproven.length
      ? list(unproven)
      : `<div class="empty">Nothing was left unproven</div>`)
  );
}

// One attempt in full: the answer, what was asked, who asked and why, what tied
// the controller to the server, every reading, and both lists.
export function fenceAttemptView(attempt = {}) {
  const identity = attempt.identity || {};
  return (
    `<div class="spec-grid">${specMark("What this settled", fenceOutcomeMark(attempt.outcome))}${specMark(
      "What was asked",
      POWER_ACTION_TEXT[attempt.action] || escapeHTML(attempt.action || ""),
    )}${spec("Server", attempt.nodeId || "—")}${spec("Asked by", attempt.requestedBy || "—")}${specAt(
      "Started",
      formatDateTime(attempt.startedAt),
    )}${attempt.finishedAt
      ? specAt("Finished", formatDateTime(attempt.finishedAt))
      : specMark("Finished", toneMark("unknown", "No outcome is recorded"))
    }${
      attempt.runId ? spec("Part of the run", attempt.runId) : ""
    }</div>` +
    `<div class="card-body">${attempt.reason ? fact("Why this was done", attempt.reason) : ""}${factWord(
      "Does this controller belong to this server?",
      toneMark(
        identity.proven ? "ok" : "critical",
        identity.proven ? "Proven to be this server's" : "Not proven to be this server's",
      ),
    )}${
      identity.evidence
        ? `<div class="muted mono wrap-any" data-i18n-skip>${escapeHTML(identity.evidence)}</div>`
        : ""
    }${readingsTable(attempt.reads)}${provenLists(attempt)}</div>`
  );
}

// What a check is, said on the dialog it opens: one reading, changing nothing.
// A screen that showed "Off" after a check would be read as a fence, which is
// exactly the mistake that starts a replacement beside a server still writing.
export function powerReadView(attempt = {}) {
  return (
    `<div class="field-hint">A check reads the power state and changes nothing. One reading is never a fence: nothing asked for the power to be cut, nothing read the state a second time, and nothing checked that the server has stopped reporting.</div>` +
    fenceAttemptView(attempt)
  );
}

// Every attempt made on one server, newest first, each with the whole of its
// evidence. A reading is not among them: it changed nothing, and a history of
// readings would bury the three or four attempts that matter.
export function fenceAttemptsView(attempts = [], nodeName = "") {
  const newestFirst = [...attempts].sort((a, b) =>
    String(b.startedAt || "").localeCompare(String(a.startedAt || "")),
  );
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(nodeName)}</strong></p>` +
    `<div class="field-hint">Every time this server's power was changed, or a change was refused, newest first, with the latest reading of the power state. A restart of KloudView does not lose them.</div>` +
    (newestFirst.length
      ? newestFirst
          .map(
            (attempt) =>
              `<div class="finding ${FENCE_OUTCOME_TONES[attempt.outcome] || "unknown"}">${fenceAttemptView(
                attempt,
              )}</div>`,
          )
          .join("")
      : `<div class="empty">Nothing has been asked of this controller</div>`)
  );
}

// ---- two people's word ----

// One person's word: who, what they say, how they checked it, and what they
// actually looked at, which is the part an examiner reads.
function attestationRow(item) {
  return `<tr><td data-i18n-skip>${escapeHTML(item.by || "—")}</td><td><span${
    ATTEST_STATE_TEXT[item.state] ? "" : ' data-i18n-skip'
  }>${ATTEST_STATE_TEXT[item.state] || escapeHTML(item.state || "")}</span></td><td><span${
    ATTEST_METHOD_TEXT[item.method] ? "" : ' data-i18n-skip'
  }>${
    ATTEST_METHOD_TEXT[item.method] || escapeHTML(item.method || "")
  }</span></td><td class="wrap-any" data-i18n-skip>${escapeHTML(
    item.checked || "",
  )}</td><td class="mono">${formatDateTime(item.at)}</td><td class="mono">${formatDateTime(
    item.expiresAt,
  )}</td></tr>`;
}

// Where one server stands on people's word, in one run.
//
// It is never drawn with the proven marker, whatever it says: a pair of people
// is attested, and the whole value of this card is that attested and proven
// never read the same.
export function fenceAttestationCard(body = {}, nodeName = "") {
  const wanted = Number(body.wanted || 0);
  const by = body.by || [];
  const expired = body.expired || [];
  const items = body.attestations || [];
  const standing = body.attested
    ? fenceOutcomeMark("attested")
    : toneMark("unknown", "Not attested yet");
  return (
    card(
      "Two people's word that this server is off",
      `<div class="spec-grid">${specMark("Where this stands", standing)}${spec(
        "Server",
        nodeName || body.nodeId || "—",
      )}${specMark(
        "Proven by this product?",
        toneMark("critical", "No, and it never becomes proven"),
      )}${spec("People it takes", String(wanted))}${specAt(
        "One person's word counts for",
        formatSpan(Number(body.validitySeconds || 0)),
      )}${
        body.attested
          ? specAt("This pair runs out at", formatDateTime(body.expiresAt))
          : ""
      }</div>` +
        `<div class="card-body"><div class="warning-box"><span>${ATTESTED_NOT_PROVEN_TEXT}</span></div>${
          body.words
            ? `<div class="run-fact"><span>What the record says</span><span class="mono wrap-any" data-i18n-skip>${escapeHTML(
                body.words,
              )}</span></div>`
            : ""
        }${
          by.length
            ? fact("Who has given their word", by.join(", "))
            : factWord("Who has given their word", "Nobody yet")
        }${
          expired.length
            ? `<div class="section-label"><span>Whose word has run out</span></div><ul class="fence-sentences">${expired
                .map(
                  (sentence) =>
                    `<li class="mono wrap-any" data-i18n-skip>${escapeHTML(sentence)}</li>`,
                )
                .join("")}</ul>`
            : ""
        }<div class="table-wrap"><table class="table compact"><thead><tr><th>Who said it</th><th>What they say</th><th>How they checked</th><th>What they checked</th><th>When</th><th>Runs out</th></tr></thead><tbody>${
          items.length
            ? items.map(attestationRow).join("")
            : `<tr><td colspan="6"><div class="empty">Nobody has looked at this server and said what they found</div></td></tr>`
        }</tbody></table></div><button class="btn btn-primary" data-action="attest-fence" data-node-id="${escapeHTML(
          body.nodeId || "",
        )}" data-run-id="${escapeHTML(body.runId || "")}" data-target-name="${escapeHTML(
          nodeName || body.nodeId || "",
        )}">Say what you found</button></div>`,
    ) + `<div style="height:12px"></div>`
  );
}

// Every server a run has words about, each on its own card. A word is about one
// server: a person who looked at a rack did not look at every server in it.
//
// `nodeName` is the one field on these bodies the server does not send: the
// console puts the name beside the id as it reads each one, so a card under
// pressure names the server rather than only its id.
export const fenceAttestationCards = (bodies = [], runId = "") =>
  bodies
    .filter((body) => !runId || body.runId === runId)
    .map((body) => fenceAttestationCard(body, body.nodeName || ""))
    .join("");

// The form one person gives their word on. The state and the method are the
// server's closed lists, because a free-form answer here is what makes a record
// nobody can weigh later.
export function attestFields(nodeName = "") {
  const options = (table) =>
    Object.entries(table)
      .map(([value, label]) => `<option value="${escapeHTML(value)}">${label}</option>`)
      .join("");
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(nodeName)}</strong></p>` +
    `<div class="warning-box"><span>${ATTESTED_NOT_PROVEN_TEXT}</span></div>` +
    `<div class="form-row"><label>WHAT YOU FOUND</label><select id="attest-state">${options(
      ATTEST_STATE_TEXT,
    )}</select><div class="field-hint">Either means this server cannot write. The record keeps which of the two you checked.</div></div>` +
    `<div class="form-row"><label>HOW YOU CHECKED IT</label><select id="attest-method">${options(
      ATTEST_METHOD_TEXT,
    )}</select></div>` +
    `<div class="form-row"><label>WHAT YOU ACTUALLY CHECKED</label><textarea id="attest-checked" maxlength="500" placeholder="Which outlet, which port, which reading"></textarea><div class="field-hint">The whole value of this record is that somebody can weigh it afterwards, so it is required and it is kept.</div></div>`
  );
}

// ---- who may declare ----

// One declarer and whether they could declare at this moment. A list is written
// months before the day, so the standing is read now rather than assumed.
function declarerRow(declarer) {
  const may = declarer.mayDeclare === true;
  const kind = PRINCIPAL_KIND_TEXT[declarer.kind];
  return `<tr><td class="row-head"><span data-i18n-skip>${escapeHTML(
    declarer.name || declarer.id || "",
  )}</span><div class="muted mono" data-i18n-skip>${escapeHTML(declarer.id || "")}</div></td><td><span${
    kind ? "" : ' data-i18n-skip'
  }>${kind || escapeHTML(declarer.kind || "")}</span></td><td class="${
    may ? "ok" : "critical"
  }"><i class="dot"></i><span>${
    may ? DECLARER_STANDING_TEXT.may : DECLARER_STANDING_TEXT["may-not"]
  }</span>${
    declarer.reason
      ? `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(declarer.reason)}</div>`
      : ""
  }</td><td class="mono muted" data-i18n-skip>${escapeHTML(
    (declarer.members || []).join(", ") || "—",
  )}</td></tr>`;
}

// Who may declare a disaster for one group, as the dialog shows it: the list,
// each person's standing now, the grant these changes need, and why nobody can
// put themselves on it.
export function declarersView(body = {}) {
  const declarers = body.declarers || [];
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(
      body.groupName || body.groupId || "",
    )}</strong></p>` +
    (body.nobody
      ? `<div class="warning-box"><span>Nobody on this list could declare a disaster today</span> <span>A list nobody on it can act on is the same as no list at all. Put somebody on it who is still working here.</span></div>`
      : "") +
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Name</th><th>Kind</th><th>Standing now</th><th>Who the team could field</th></tr></thead><tbody>${
      declarers.length
        ? declarers.map(declarerRow).join("")
        : `<tr><td colspan="4"><div class="empty">Nobody may declare a disaster for this group</div></td></tr>`
    }</tbody></table></div>` +
    `<div class="card-body">${fact(
      "The grant a change to this list needs",
      `protection-groups:${body.authority || "declare-authority"}`,
    )}<div class="field-hint">It is separate from editing the group, because somebody who may correct a description is not thereby somebody who may decide which server gets switched off.</div><div class="field-hint">${NO_SELF_ADDITION_TEXT}</div></div>`
  );
}
