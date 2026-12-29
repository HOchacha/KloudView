// The console view of a protection group's traffic switch: what an operator
// wrote down beforehand, what carrying it out sent, and what the world outside
// this server says the names answer with now.
//
// It is read by somebody under pressure, so it holds to the three rules the
// fencing screens hold to (see power-fencing.js), and to one more of its own.
//
// The first is that the three answers have to read differently on a printed
// page, on a bad projector and to a reader who sees no colour at all. So each
// carries its own word, its own bracket shape in mono, its own border shape and
// its own glyph through the tone classes styles.css gives a shape to (✓ ✕ ?).
// The colour is the last of the four signals and never the only one.
//
// The second is that what the server said about a switch is shown in the
// server's own sentences, marked data-i18n-skip, never paraphrased here.
//
// The third is that anything carrying somebody's text -- an address, a zone, a
// resolver's answer -- is escaped and marked, and a bare <span> holds a word
// from the dictionary.
//
// The fourth is this file's own, and is the reason the feature exists: an
// accepted request is not a switch. A DNS server that answers NOERROR and goes
// on serving the old address has accepted and changed nothing. So what the call
// returned is drawn as context, under its own label, never with an outcome
// marker, and the only thing drawn with an outcome marker is what a resolver
// outside this server answered.
import { card } from "./components.js";
import { formatDateTime, formatSpan, formatWhen } from "./i18n.js";
import { escapeHTML } from "./ui.js";

// ---- what a switch settled ----

// The outcomes, as the server names them. Only the five classes styles.css
// gives a glyph may be used as a tone.
export const TRAFFIC_OUTCOME_TONES = {
  "took-effect": "ok",
  "did-not-take-effect": "critical",
  unknown: "unknown",
};
export const TRAFFIC_OUTCOME_TEXT = {
  "took-effect": "Traffic moved",
  "did-not-take-effect": "Traffic did not move",
  unknown: "Not known",
};
// The text marker. Each answer opens with a different character as well as
// carrying a different word, so the three are told apart by shape in a
// black-and-white printout and by anybody who reads the marker aloud. "Not
// known" keeps the brackets the fencing screens give it: it is the same answer,
// and a reader who has learnt one marker has learnt both.
export const TRAFFIC_OUTCOME_MARKS = {
  "took-effect": "[TRAFFIC MOVED]",
  "did-not-take-effect": "{TRAFFIC DID NOT MOVE}",
  unknown: "<NOT KNOWN>",
};
// The class that gives each marker its own border shape, for the same reason.
export const TRAFFIC_OUTCOME_SHAPES = {
  "took-effect": "moved",
  "did-not-take-effect": "did-not-move",
  unknown: "not-known",
};
// What each answer means for the decision in front of the reader.
export const TRAFFIC_OUTCOME_MEANING = {
  "took-effect":
    "Every name was resolved at every resolver that was declared, and every one answered the address that was asked for. This is the only answer that says traffic is at the replacement.",
  "did-not-take-effect":
    "The resolvers answered, and what they answered is not what was asked for. The DNS server accepting the update does not soften this.",
  unknown:
    "Nothing was settled. A request that was accepted and changed nothing looks exactly like this, so a person decides what happens next and looks again from outside.",
};

// Said wherever a call's own answer is drawn, because the one mistake this
// screen exists to prevent is reading an accepted request as a switch.
// Said wherever an answer was lost, because the next thing a person reaches for
// is the button that sends it again.
export const DO_NOT_SEND_AGAIN_TEXT =
  "Do not send this switch again. The far end may already have carried it out, and sending it twice is how traffic ends up in two places. Have somebody read the far end's own record, then settle this attempt by looking from outside.";
export const ACCEPTED_NOT_A_SWITCH_TEXT =
  "An accepted request is never traffic that moved. A server that answers NOERROR and goes on serving the old address has accepted and changed nothing, so what the call answered is context here and never the verdict.";

// Why a switch that was started and never heard an answer is settled by
// looking rather than by sending the update again.
export const NEVER_SENT_TWICE_TEXT =
  "This update is never sent a second time. The first one may already have changed the zone, so what settles it is looking from outside, which sends nothing.";

// What the old TTL is, said beside every number of it. It is the one sentence
// on this screen an operator acts on, so it is never behind a disclosure.
export const OLD_TTL_RULE_TEXT =
  "The only honest answer to how long clients keep the old address is the TTL the record carried before the update. The new TTL says nothing about the answers already in caches.";

// ---- what an operator may write down ----

// What a webhook is sent as. Both change something at the far end, which is
// why neither of them is a GET.
export const TRAFFIC_METHOD_TEXT = {
  POST: "POST, which changes something at the far end",
  PUT: "PUT, which changes something at the far end",
};

// How a webhook's certificate is checked. There is no mode that skips the
// check: an https endpoint is checked one of these three ways, and a plain
// http endpoint has no certificate for a mode to apply to.
export const TRAFFIC_TRUST_TEXT = {
  ca: "Checked against a named authority",
  pin: "One pinned certificate and no other",
  system: "Checked against this host's own authorities",
};
export const TRAFFIC_TRUST_RULE_TEXT =
  "An https endpoint's certificate is checked one of these three ways. There is no fourth way and nothing on this screen turns the check off; a plain http URL carries none of them, because there is no certificate to check.";

// What a record answers with. Only the two address types: moving a CNAME or an
// MX is a different conversation with a different way of being checked.
export const TRAFFIC_RECORD_TYPE_TEXT = { A: "A, an IPv4 address", AAAA: "AAAA, an IPv6 address" };

// What this console may say about a credential: its name, and whether this
// server can read the file. Never a byte of what the file holds.
export const TRAFFIC_CREDENTIAL_RULE_TEXT =
  "These are file names in the credential directory on the KloudView server's own host. The TSIG key and every header value are read there when the switch is sent, and never pass through this screen, this console, or the server's answers.";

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
// The same, for a word from the dictionary or a marker built above.
const factWord = (label, markup) =>
  `<div class="run-fact"><span>${label}</span><span>${markup}</span></div>`;
const spec = (label, value) =>
  `<div class="spec"><label>${label}</label><span class="mono" data-i18n-skip>${escapeHTML(value)}</span></div>`;
const specAt = (label, formatted) =>
  `<div class="spec"><label>${label}</label><span class="mono">${formatted}</span></div>`;
const specMark = (label, markup) =>
  `<div class="spec"><label>${label}</label><span>${markup}</span></div>`;
// A sentence the server wrote, shown as it was sent.
const sentence = (text) =>
  `<div class="muted mono wrap-any" data-i18n-skip>${escapeHTML(text)}</div>`;
const sentences = (list) =>
  `<ul class="fence-sentences">${list
    .map((text) => `<li class="mono wrap-any" data-i18n-skip>${escapeHTML(text)}</li>`)
    .join("")}</ul>`;

// The answer, as four signals at once: a glyph, a bracketed marker, a word, and
// -- last of the four -- a colour. An outcome this console has no word for is
// shown as the server sent it rather than as a blank, under the marker for an
// answer nobody here recognises.
export function trafficOutcomeMark(outcome) {
  const known = TRAFFIC_OUTCOME_TEXT[outcome] !== undefined;
  const key = known ? outcome : "unknown";
  // The markers carry angle brackets of their own, so they are written into
  // the page as text like any other value. The dictionary keys on what the
  // browser reads back out of the node, which is the marker as spelled here.
  return `<span class="fence-outcome ${TRAFFIC_OUTCOME_TONES[key]}"><i class="dot"></i><b class="fence-mark ${
    TRAFFIC_OUTCOME_SHAPES[key]
  }">${escapeHTML(TRAFFIC_OUTCOME_MARKS[key])}</b> <span${
    known || !outcome ? "" : ' data-i18n-skip'
  }>${
    known || !outcome ? TRAFFIC_OUTCOME_TEXT[key] : escapeHTML(outcome)
  }</span></span>`;
}

// The legend. It is on the page rather than in the documentation because the
// person reading it is reading it during an outage, and because a page that can
// be printed has to carry the key to its own markers.
export function trafficLegendCard() {
  const row = (outcome) =>
    `<tr><td>${trafficOutcomeMark(outcome)}</td><td>${TRAFFIC_OUTCOME_MEANING[outcome]}</td></tr>`;
  return card(
    "How to read these answers",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>Answer</th><th>What it means</th></tr></thead><tbody>${Object.keys(
      TRAFFIC_OUTCOME_TEXT,
    )
      .map(row)
      .join("")}</tbody></table></div><div class="card-body"><div class="field-hint">Every answer carries a word and a marker of its own, so none of them depends on its colour.</div><div class="field-hint">${ACCEPTED_NOT_A_SWITCH_TEXT}</div></div>`,
  );
}

// ---- the switch as it was written down ----

// What is recorded about a credential: the name of the file and whether this
// server can read it. The day a switch is written down is the cheap day to
// find a typo in a file name; a disaster day is not.
function credentialRow(state) {
  const resolves = state.resolves === true;
  return `<tr><td class="mono" data-i18n-skip>${escapeHTML(state.ref || "—")}</td><td>${toneMark(
    resolves ? "ok" : "critical",
    resolves ? "This server can read this file" : "This server cannot read this file",
  )}${
    resolves || !state.problem ? "" : sentence(state.problem)
  }</td></tr>`;
}

function credentialsCard(states = []) {
  return card(
    "The files this switch names",
    `<div class="table-wrap"><table class="table compact"><thead><tr><th>File</th><th>Can this server read it?</th></tr></thead><tbody>${
      states.length
        ? states.map(credentialRow).join("")
        : `<tr><td colspan="2"><div class="empty">This switch names no files</div></td></tr>`
    }</tbody></table></div><div class="card-body"><div class="field-hint">${TRAFFIC_CREDENTIAL_RULE_TEXT}</div></div>`,
  );
}

// The one fixed request, as it will be sent. Not a request builder: the method,
// the URL, which header carries which file and the body are settled when the
// switch is written down and reviewed, and a switch sends exactly that.
function webhookCard(hook) {
  const way = TRAFFIC_TRUST_TEXT[hook.trustMode];
  const headerRow = (header) =>
    `<tr><td class="mono" data-i18n-skip>${escapeHTML(header.name || "")}</td><td class="mono" data-i18n-skip>${escapeHTML(
      header.credentialRef || "",
    )}</td><td class="mono" data-i18n-skip>${escapeHTML(header.field || "")}</td></tr>`;
  return card(
    "The request this switch sends",
    `<div class="spec-grid">${specMark(
      "How it is sent",
      TRAFFIC_METHOD_TEXT[hook.method] || `<span class="mono" data-i18n-skip>${escapeHTML(hook.method || "—")}</span>`,
    )}${spec("Where it is sent", hook.url || "—")}${specMark(
      "How the certificate is checked",
      way || `<span class="mono" data-i18n-skip>${escapeHTML(hook.trustMode || "No TLS: this URL is plain http")}</span>`,
    )}${hook.caRef ? spec("Authority file", hook.caRef) : ""}${
      hook.pin ? spec("Pinned certificate", hook.pin) : ""
    }${hook.serverName ? spec("Name on the certificate", hook.serverName) : ""}${specAt(
      "How long it is given",
      formatSpan(Number(hook.timeoutSeconds || 0)),
    )}</div>` +
      `<div class="card-body"><div class="table-wrap"><table class="table compact"><thead><tr><th>Header</th><th>File its value comes from</th><th>Field in that file</th></tr></thead><tbody>${
        (hook.headers || []).length
          ? (hook.headers || []).map(headerRow).join("")
          : `<tr><td colspan="3"><div class="empty">This request carries no headers of its own</div></td></tr>`
      }</tbody></table></div>${
        hook.bodyTemplate
          ? `<div class="section-label"><span>The body it sends</span></div><pre class="terminal-screen" style="max-height:20vh" data-i18n-skip>${escapeHTML(
              hook.bodyTemplate,
            )}</pre>`
          : `<div class="field-hint">This request sends no body.</div>`
      }<div class="field-hint">${ACCEPTED_NOT_A_SWITCH_TEXT}</div></div>`,
  );
}

// The DNS update, and where its result will be checked from. The resolvers are
// the point of the whole feature: a server answering its own update only ever
// agrees with itself.
function dnsCard(plan) {
  const recordRow = (record) =>
    `<tr><td class="mono" data-i18n-skip>${escapeHTML(record.name || "")}</td><td><span${
      TRAFFIC_RECORD_TYPE_TEXT[record.type] ? "" : ' data-i18n-skip'
    }>${
      TRAFFIC_RECORD_TYPE_TEXT[record.type] || escapeHTML(record.type || "")
    }</span></td><td class="mono" data-i18n-skip>${escapeHTML(record.value || "")}</td><td class="mono">${formatSpan(
      Number(record.ttl || 0),
    )}</td></tr>`;
  return card(
    "The names this switch moves",
    `<div class="spec-grid">${spec("The server the update is sent to", plan.server || "—")}${spec(
      "Zone",
      plan.zone || "—",
    )}${spec("TSIG key file", plan.tsigRef || "—")}${specAt(
      "How long it is given",
      formatSpan(Number(plan.timeoutSeconds || 0)),
    )}</div>` +
      `<div class="card-body"><div class="table-wrap"><table class="table compact"><thead><tr><th>Name</th><th>Type</th><th>What it must answer with</th><th>TTL after the update</th></tr></thead><tbody>${
        (plan.records || []).length
          ? (plan.records || []).map(recordRow).join("")
          : `<tr><td colspan="4"><div class="empty">This switch moves no names</div></td></tr>`
      }</tbody></table></div>${
        (plan.resolvers || []).length
          ? `<div class="section-label"><span>Where the result is checked from</span></div>${sentences(
              plan.resolvers || [],
            )}`
          : `<div class="empty">No resolver is declared, so nothing could settle this switch</div>`
      }<div class="field-hint">A resolver a customer's clients actually use, never the server the update was sent to: a server answering its own update agrees with itself and proves nothing.</div><div class="field-hint">${OLD_TTL_RULE_TEXT}</div></div>`,
  );
}

// ---- one attempt ----

// One resolver's answer about one name, which is the only evidence in this
// whole screen that traffic moved.
function observationRow(observation) {
  const agrees = observation.agrees === true && !observation.problem;
  return `<tr><td class="mono" data-i18n-skip>${escapeHTML(
    observation.resolver || "",
  )}</td><td>${toneMark(
    observation.problem ? "unknown" : agrees ? "ok" : "critical",
    observation.problem
      ? "This resolver could not be believed"
      : agrees
        ? "It answers what was asked for"
        : "It answers something else",
  )}</td><td class="mono wrap-any" data-i18n-skip>${escapeHTML(
    (observation.values || []).join(", ") || "—",
  )}</td><td class="mono">${formatDateTime(observation.at)}</td><td class="muted wrap-any" data-i18n-skip>${escapeHTML(
    observation.summary || "",
  )}</td></tr>`;
}

// One name: the answer, how long clients may keep the old address, what it used
// to answer with, and every resolver's answer.
//
// The old TTL sits directly under the answer, in the server's own sentence. It
// is the one thing on this screen an operator acts on -- it is how long a
// switch that worked still looks broken -- so it is never a row further down
// and never behind a disclosure.
function recordResultView(result) {
  return (
    `<div class="finding ${TRAFFIC_OUTCOME_TONES[result.outcome] || "unknown"}">` +
    `<div class="spec-grid">${specMark(
      "What this name settled",
      trafficOutcomeMark(result.outcome),
    )}${spec("Name", result.name || "—")}${spec(
      "What was asked for",
      `${result.type || ""} ${result.value || ""}`,
    )}</div>` +
    `<div class="card-body"><div class="section-label"><span>How long clients may keep the old address</span></div>${sentence(
      result.oldTtlSummary || "",
    )}${
      result.oldTtlKnown === true
        ? factAt("The old record's TTL", formatSpan(Number(result.oldTtlSeconds || 0)))
        : factWord("The old record's TTL", toneMark("unknown", "Not known"))
    }${factWord(
      "Where that number came from",
      result.oldTtlKnown !== true
        ? toneMark("unknown", "Nowhere: this name did not resolve before the update")
        : result.oldTtlFromZone === true
          ? toneMark("ok", "The server that holds the zone, so it is the longest a client may hold it")
          : toneMark("warn", "A resolver's own cache, so it is a lower bound and the real one may be longer"),
    )}${
      (result.oldValues || []).length
        ? fact("What it answered before", (result.oldValues || []).join(", "))
        : factWord("What it answered before", "Nothing: it did not resolve")
    }` +
    `<div class="section-label"><span>What this name answers now</span></div>${sentence(
      result.summary || "",
    )}<div class="table-wrap"><table class="table compact"><thead><tr><th>Resolver</th><th>What it settles</th><th>What it answered</th><th>When</th><th>In the server's words</th></tr></thead><tbody>${
      (result.observations || []).length
        ? (result.observations || []).map(observationRow).join("")
        : `<tr><td colspan="5"><div class="empty">No resolver was asked, so nothing was settled</div></td></tr>`
    }</tbody></table></div></div></div>`
  );
}

// What the far end answered, drawn under its own label and never with an
// outcome marker. This is the context, not the verdict.
//
// Three answers, not two. A request that left this server and was never
// answered is NOT a refusal: the far end may have received it and moved the
// traffic, and drawing it as "it refused the request" is how a person reads
// "nothing happened" and sends the switch a second time -- which is the one
// thing this whole design exists to prevent. A refusal is a far end that said
// no, which is a thing somebody can act on; a lost answer is nobody knowing.
function sentCard(title, result, lines, problem) {
  const answer = result.accepted === true
    ? toneMark("info", "It accepted the request, which settles nothing")
    : result.answerLost === true
      ? toneMark("unknown", "It was sent and never answered, so the far end may have acted on it")
      : toneMark("critical", "It refused the request");
  return (
    `<div class="section-label"><span>${title}</span></div>` +
    factWord("What the far end answered", answer) +
    (result.answerLost === true ? `<div class="warning-box">${DO_NOT_SEND_AGAIN_TEXT}</div>` : "") +
    lines +
    (problem ? sentence(problem) : "")
  );
}

// One attempt in full: the answer, the old TTLs, who asked, what was sent, what
// came back, and every resolver's answer for every name.
export function trafficAttemptView(attempt = {}) {
  const dns = attempt.dns || null;
  const hook = attempt.webhook || null;
  // Every name's old TTL, together, directly under the answer. A reader who
  // sees "traffic did not move" two minutes after an update has to read this
  // before deciding anything, so it is the first thing under the marker.
  const oldTTLs = (dns?.records || []).map((record) => record.oldTtlSummary || "").filter(Boolean);
  return (
    `<div class="spec-grid">${specMark("What this settled", trafficOutcomeMark(attempt.outcome))}${spec(
      "Attempt",
      attempt.id || "—",
    )}${spec("Asked by", attempt.startedBy || "—")}${specAt(
      "Started",
      formatDateTime(attempt.startedAt),
    )}${
      attempt.finishedAt
        ? specAt("Finished", formatDateTime(attempt.finishedAt))
        : specMark("Finished", toneMark("unknown", "It never heard an answer"))
    }${specMark(
      "How it was settled",
      attempt.settledFromOutside === true
        ? toneMark("ok", "By resolving the names from outside this server")
        : toneMark("info", "By the call that started it answering"),
    )}</div>` +
    `<div class="card-body"><div class="warning-box"><span>How long clients may keep the old address</span> ${
      oldTTLs.length ? sentences(oldTTLs) : `<span>No name was updated, so no old TTL was read</span>`
    }</div>` +
    `<div class="section-label"><span>What this attempt says in one sentence</span></div>${sentence(
      attempt.summary || "",
    )}` +
    (hook
      ? sentCard(
          "The request that was sent",
          hook,
          fact("Where it was sent", `${hook.method || ""} ${hook.url || ""}`) +
            (hook.statusCode ? factAt("The status it answered with", Number(hook.statusCode)) : "") +
            sentence(hook.summary || ""),
          hook.problem || "",
        )
      : "") +
    (dns
      ? sentCard(
          "The update that was sent",
          dns,
          fact("The server it was sent to", dns.server || "—") +
            fact("Zone", dns.zone || "—") +
            (dns.rcode ? fact("What the server answered", dns.rcode) : ""),
          dns.problem || "",
        )
      : "") +
    `<div class="field-hint">${ACCEPTED_NOT_A_SWITCH_TEXT}</div>` +
    `<div class="section-label"><span>What each name answers, from outside this server</span></div>${
      (dns?.records || []).length
        ? (dns?.records || []).map(recordResultView).join("")
        : `<div class="empty">This switch moves no names, so nothing outside this server could settle it</div>`
    }</div>`
  );
}

// An attempt that was started and never heard an answer. The only thing
// offered is looking from outside: the update may already have changed the
// zone, and sending it again is the one thing that must not happen.
export function trafficInFlightView(attempt = {}, groupId = "") {
  return (
    `<div class="warning-box"><span>A switch was started and never heard an answer</span> <span>${NEVER_SENT_TWICE_TEXT}</span></div>` +
    `<div class="spec-grid">${spec("Attempt", attempt.id || "—")}${specAt(
      "Started",
      formatDateTime(attempt.startedAt),
    )}${spec("Asked by", attempt.startedBy || "—")}</div>` +
    `<div class="card-body">${
      attempt.summary ? sentence(attempt.summary) : ""
    }<button class="btn btn-primary" data-action="observe-traffic-switch" data-group-id="${escapeHTML(
      groupId,
    )}">Look from outside</button><div class="field-hint">Looking sends nothing. It resolves the names at the resolvers this switch declares and says what they answer, which is what settles an attempt whose answer was lost.</div></div>`
  );
}

// ---- the whole screen ----

// Every attempt, newest first, each with the whole of its evidence.
function attemptsCard(attempts = []) {
  return card(
    "What has been asked of this switch",
    `<div class="card-body">${
      attempts.length
        ? attempts
            .map(
              (attempt) =>
                `<div class="finding ${
                  TRAFFIC_OUTCOME_TONES[attempt.outcome] || "unknown"
                }">${trafficAttemptView(attempt)}</div>`,
            )
            .join("")
        : `<div class="empty">This switch has never been carried out or looked at</div>`
    }</div>`,
  );
}

// A group with nothing written down. It is said in words rather than drawn as
// an empty table, because a group whose traffic nobody has written down is the
// thing a recovery finds out about on the worst possible day.
function noSwitchCard(groupId) {
  return card(
    "Nothing is written down for this group",
    `<div class="card-body"><div class="warning-box"><span>This group has no traffic switch written down</span> <span>On the day its primary fails, moving its traffic is something somebody types from memory. Write down the one request and the one update now, while there is time to review them.</span></div><button class="btn btn-primary" data-action="write-traffic-switch" data-group-id="${escapeHTML(
      groupId,
    )}">Write one down</button></div>`,
  );
}

// The whole dialog. `body` is what the server answered, or null for a group
// with nothing written down.
export function trafficSwitchView(body, groupName = "", groupId = "") {
  if (!body) {
    return (
      `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(groupName)}</strong></p>` +
      noSwitchCard(groupId)
    );
  }
  const open = body.openAttempt || null;
  // A switch with an attempt still open is never offered again. What is
  // offered is the look that settles it.
  const actions = open
    ? ""
    : `<button class="btn btn-danger" data-action="switch-traffic-now" data-group-id="${escapeHTML(
        groupId,
      )}" data-target-name="${escapeHTML(groupName)}">Move the traffic now</button> ` +
      `<button class="btn btn-primary" data-action="observe-traffic-switch" data-group-id="${escapeHTML(
        groupId,
      )}">Look from outside</button> `;
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(groupName)}</strong></p>` +
    (open ? trafficInFlightView(open, groupId) : "") +
    `<div class="card-body">${actions}<button class="btn" data-action="edit-traffic-switch" data-group-id="${escapeHTML(
      groupId,
    )}">Edit what is written down</button> <button class="btn btn-danger" data-action="delete-traffic-switch" data-group-id="${escapeHTML(
      groupId,
    )}" data-target-name="${escapeHTML(groupName)}">Delete it</button></div>` +
    `<div class="spec-grid">${specAt("Written down", formatDateTime(body.updated?.at))}${spec(
      "Written down by",
      body.updated?.by || "—",
    )}</div>` +
    (body.note ? `<div class="card-body">${fact("Why this is the right move", body.note)}</div>` : "") +
    (body.webhook ? webhookCard(body.webhook) + `<div style="height:12px"></div>` : "") +
    (body.dns ? dnsCard(body.dns) + `<div style="height:12px"></div>` : "") +
    credentialsCard(body.credentials || []) +
    `<div style="height:12px"></div>` +
    trafficLegendCard() +
    `<div style="height:12px"></div>` +
    attemptsCard(body.attempts || [])
  );
}

// ---- the form ----

// The form a switch is written down on.
//
// It has no field that could carry a secret. The TSIG key and every header
// value live in files on the KloudView server's own host and are named by
// reference, so there is no password input anywhere on this screen, and the
// form says where the login actually lives so nobody looks for one.
//
// The repeated parts -- records, resolvers, headers -- are one per line rather
// than a row of inputs that grows. A line the server will not take comes back
// as a refusal naming the line, which is a smaller thing to read on a disaster
// day than a form that silently dropped a row.
export function trafficSwitchFields(record = {}) {
  const hook = record.webhook || {};
  const plan = record.dns || {};
  const option = (value, label, chosen) =>
    `<option value="${escapeHTML(value)}" ${chosen === value ? "selected" : ""}>${label}</option>`;
  const recordLines = (plan.records || [])
    .map((row) => `${row.name || ""} ${row.type || ""} ${row.value || ""} ${Number(row.ttl || 0)}`)
    .join("\n");
  const headerLines = (hook.headers || [])
    .map((row) => `${row.name || ""} ${row.credentialRef || ""} ${row.field || ""}`)
    .join("\n");
  return (
    `<div class="warning-box"><span>${TRAFFIC_CREDENTIAL_RULE_TEXT}</span></div>` +
    `<div class="section-label"><span>The request this switch sends</span></div>` +
    `<div class="form-row"><label>HOW IT IS SENT</label><select id="traffic-method">${[
      option("", "Nothing: this switch sends no request", hook.method || ""),
      ...Object.entries(TRAFFIC_METHOD_TEXT).map(([value, label]) =>
        option(value, label, hook.method || ""),
      ),
    ].join("")}</select><div class="field-hint">A switch changes something at the far end, so it is a POST or a PUT and never a GET. Leave it empty for a group whose traffic moves by name alone.</div></div>` +
    `<div class="form-row"><label>WHERE IT IS SENT</label><input id="traffic-url" value="${escapeHTML(
      hook.url || "",
    )}" placeholder="https://lb.example.net/api/failover" autocomplete="off"><div class="field-hint">An http or https URL with a host. A URL carrying a user name or a password is refused: name a header and the file its value comes from instead.</div></div>` +
    `<div class="form-row"><label>HOW THE CERTIFICATE IS CHECKED</label><select id="traffic-trust">${[
      option("", "No TLS, because this URL is plain http", hook.trustMode || ""),
      ...Object.entries(TRAFFIC_TRUST_TEXT).map(([value, label]) =>
        option(value, label, hook.trustMode || ""),
      ),
    ].join("")}</select><div class="field-hint">${TRAFFIC_TRUST_RULE_TEXT}</div></div>` +
    `<div class="form-row"><label>AUTHORITY FILE</label><input id="traffic-ca" value="${escapeHTML(
      hook.caRef || "",
    )}" placeholder="lb-ca" autocomplete="off"><div class="field-hint">The name of the authority's certificate in the credential directory, for an endpoint checked against a named authority.</div></div>` +
    `<div class="form-row"><label>PINNED CERTIFICATE</label><input id="traffic-pin" value="${escapeHTML(
      hook.pin || "",
    )}" placeholder="sha256:1f2e…" autocomplete="off"><div class="field-hint">The digest of the one certificate accepted. A digest is public: it is not a secret and nothing here asks for one.</div></div>` +
    `<div class="form-row"><label>NAME ON THE CERTIFICATE</label><input id="traffic-server-name" value="${escapeHTML(
      hook.serverName || "",
    )}" placeholder="lb.example.net" autocomplete="off"><div class="field-hint">Only where the name on the certificate is not the host in the URL above.</div></div>` +
    `<div class="form-row"><label>HEADERS IT CARRIES</label><textarea id="traffic-headers" rows="3" placeholder="Authorization lb-token value">${escapeHTML(
      headerLines,
    )}</textarea><div class="field-hint">One header a line, as the header name, then the file in the credential directory, then the field in that file. The value itself is never typed here and never stored.</div></div>` +
    `<div class="form-row"><label>THE BODY IT SENDS</label><textarea id="traffic-body" rows="3" placeholder='{"site":"{{site}}"}'>${escapeHTML(
      hook.bodyTemplate || "",
    )}</textarea><div class="field-hint">Plain text, with {{name}} where a value is filled in. It is checked against a sample when the switch is saved, so a typo is found now rather than on the day.</div></div>` +
    `<div class="form-row"><label>HOW LONG THE REQUEST IS GIVEN</label><input id="traffic-webhook-timeout" type="number" min="1" max="60" value="${Number(
      hook.timeoutSeconds || 0,
    )}" autocomplete="off"><div class="field-hint">Seconds, 1 to 60. A load balancer answers in under a minute or it is not answering.</div></div>` +
    `<div class="section-label"><span>The names this switch moves</span></div>` +
    `<div class="form-row"><label>THE SERVER THE UPDATE IS SENT TO</label><input id="traffic-dns-server" value="${escapeHTML(
      plan.server || "",
    )}" placeholder="192.0.2.53 or ns1.example.com:53" autocomplete="off"><div class="field-hint">A host or host:port. Leave it empty for a group whose traffic moves by a request alone.</div></div>` +
    `<div class="form-row"><label>ZONE</label><input id="traffic-zone" value="${escapeHTML(
      plan.zone || "",
    )}" placeholder="example.com" autocomplete="off"><div class="field-hint">A server that holds one zone refuses an update about another, so every name below has to be in this one.</div></div>` +
    `<div class="form-row"><label>TSIG KEY FILE</label><input id="traffic-tsig" value="${escapeHTML(
      plan.tsigRef || "",
    )}" placeholder="failover-tsig" autocomplete="off"><div class="field-hint">The name of the file in the credential directory holding the algorithm, the key name and the secret. An unsigned update is one anybody on the path could have sent.</div></div>` +
    `<div class="form-row"><label>THE NAMES AND WHAT THEY MUST ANSWER WITH</label><textarea id="traffic-records" rows="3" placeholder="www.example.com A 203.0.113.20 60">${escapeHTML(
      recordLines,
    )}</textarea><div class="field-hint">One name a line, as the name, then A or AAAA, then the address it must answer with after the switch, then the TTL in seconds.</div></div>` +
    `<div class="form-row"><label>WHERE THE RESULT IS CHECKED FROM</label><textarea id="traffic-resolvers" rows="2" placeholder="192.0.2.54">${escapeHTML(
      (plan.resolvers || []).join("\n"),
    )}</textarea><div class="field-hint">One resolver a line, at least one. A resolver a customer's clients actually use, never the server the update was sent to: that one agrees with itself and proves nothing.</div></div>` +
    `<div class="form-row"><label>HOW LONG EACH LOOK IS GIVEN</label><input id="traffic-dns-timeout" type="number" min="1" max="60" value="${Number(
      plan.timeoutSeconds || 0,
    )}" autocomplete="off"><div class="field-hint">Seconds, 1 to 60.</div></div>` +
    `<div class="form-row"><label>WHY THIS IS THE RIGHT MOVE</label><textarea id="traffic-note" maxlength="1000" rows="2" placeholder="Which load balancer, which replacement site, who agreed it">${escapeHTML(
      record.note || "",
    )}</textarea><div class="field-hint">For whoever reads this on the day, who will not be whoever wrote it.</div></div>`
  );
}

// What carrying the switch out is about to send, named, so nobody presses this
// to find out what it does.
export function switchTrafficConfirm(body = {}, groupName = "") {
  const hook = body.webhook || null;
  const plan = body.dns || null;
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(groupName)}</strong></p>` +
    `<p>This moves this group's traffic to the addresses written down below. Clients that already resolved the old address keep using it until their copy runs out, which is read and reported afterwards.</p>` +
    `<div class="warning-box"><span>${NEVER_SENT_TWICE_TEXT}</span></div>` +
    `<div class="spec-grid">${
      hook ? spec("The request it sends", `${hook.method || ""} ${hook.url || ""}`) : ""
    }${plan ? spec("The server the update is sent to", plan.server || "—") : ""}${
      plan ? spec("Zone", plan.zone || "—") : ""
    }</div>` +
    (plan
      ? `<div class="card-body"><div class="section-label"><span>The names this switch moves</span></div>${sentences(
          (plan.records || []).map(
            (row) => `${row.name || ""} ${row.type || ""} → ${row.value || ""}`,
          ),
        )}</div>`
      : "") +
    `<div class="card-body"><div class="field-hint">${ACCEPTED_NOT_A_SWITCH_TEXT}</div><div class="field-hint">${OLD_TTL_RULE_TEXT}</div></div>`
  );
}

// What a delete is about to remove, named, as every destructive dialog here
// names the record it is offered for.
export function deleteTrafficSwitchConfirm(groupName = "") {
  return (
    `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(groupName)}</strong></p>` +
    `<p>This removes what is written down about where this group's traffic goes. Nothing is sent anywhere and no name changes: what goes is the plan, so on the day its primary fails there is nothing here to carry out.</p>`
  );
}
