import { formatSpan, translateFragment } from "./i18n.js";

export const escapeHTML = (value) =>
  String(value ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");

export function setHTML(target, html) {
  const template = document.createElement("template");
  template.innerHTML = html;
  template.content
    .querySelectorAll("script, iframe, object, embed, base, meta")
    .forEach((node) => node.remove());
  template.content.querySelectorAll("*").forEach((node) => {
    for (const attribute of [...node.attributes]) {
      const name = attribute.name.toLowerCase();
      const value = attribute.value.trim().toLowerCase();
      if (
        name.startsWith("on") ||
        name === "srcdoc" ||
        (["href", "src", "action", "formaction"].includes(name) &&
          value.startsWith("javascript:"))
      ) {
        node.removeAttribute(attribute.name);
      }
    }
  });
  nameFields(template.content);
  translateFragment(template.content);
  labelCardCells(template.content);
  target.replaceChildren(template.content.cloneNode(true));
}

// Sequence for fields carrying no id of their own.
let generatedFieldId = 0;

// Label-to-field pairing, made here rather than in every template: rows are
// written as label then control, and an unpaired label names nothing to a
// screen reader.
function nameFields(root) {
  for (const label of root.querySelectorAll("label:not([for])")) {
    const field = label.parentElement?.querySelector("input, select, textarea");
    // A label wrapping its control already names it.
    if (!field || field.closest("label")) continue;
    if (!field.id) field.id = `field-${++generatedFieldId}`;
    label.setAttribute("for", field.id);
  }
}

// A table drawn as cards on a phone loses its header row, so each cell carries
// its column's name for the card to show. Read after translation, so the
// label is in the reader's language.
export function labelCardCells(root) {
  for (const table of root.querySelectorAll("table.table-cards")) {
    const headers = [...table.querySelectorAll("thead th")].map((th) => th.textContent.trim());
    for (const row of table.querySelectorAll("tbody tr"))
      [...row.children].forEach((cell, index) => {
        if (headers[index] && cell.colSpan <= 1) cell.dataset.label = headers[index];
      });
  }
}

// What the docked terminal offers in a given panel mode.
//
// The panel is the only place the pty is ever drawn, so `showsPane` is also
// the answer to "is this session on screen at all": the paint path and the
// focus restore both hang off it, and a program that grabs the alternate
// screen must not pull the keyboard into a panel that is folded away.
//
// A stored mode that is not one of the three folds to the bar. That is the
// one state that cannot cover the page underneath, so it is the safe landing
// for a value from an older console or a hand-edited store.
export function terminalDockView(mode) {
  const resolved = mode === "open" ? "open" : mode === "max" ? "max" : "collapsed";
  const folded = resolved === "collapsed";
  return {
    mode: resolved,
    showsPane: !folded,
    foldLabel: folded ? "Show terminal" : "Collapse terminal",
    foldGlyph: folded ? "▴" : "▾",
    sizeLabel: resolved === "max" ? "Restore panel" : "Expand panel",
    sizeGlyph: resolved === "max" ? "⤡" : "⤢",
  };
}

// What the operator sees where a page should have been.
//
// A console that goes blank says nothing about whether the server is down,
// the session expired, or one view has a bug -- and with the shell gone there
// is no way to reach a page that still works. So the failure is reported in
// the content area and everything around it stays usable.
//
// The error text is escaped like any other interpolation: it carries whatever
// the failing data held, and that data comes off the wire.
export function failureCard(error) {
  const detail = String(error?.stack || error?.message || error);
  return `<div class="card"><div class="card-head"><div class="card-title">This page could not be drawn</div></div><div class="card-body"><p>The rest of the console still works — use the sidebar to move to another page. If this page keeps failing, reload with a fresh copy of the console (Ctrl+Shift+R).</p><pre class="wrap-any mono muted" data-i18n-skip>${escapeHTML(detail)}</pre></div></div>`;
}

// Which tier the heatmap opens on. An untouched heatmap opens on a tier that
// has something in it — a fleet of hypervisors has no node-typed resource at
// all — and a tier the operator picked stays picked even when it empties.
//
// `tiers` is [{ type, count }] in display order, counted under the filters the
// dashboard already has set.
export function heatmapTier(tiers, chosen, pinned) {
  if (pinned) return chosen;
  if (tiers.some((tier) => tier.type === chosen && tier.count > 0))
    return chosen;
  const populated = tiers.find((tier) => tier.count > 0);
  return populated ? populated.type : chosen;
}

// The dashboard banner: a verdict on the fleet and the figures behind it.
//
// `overview` is null until the first load lands. That is a wait, not a fleet
// with nothing wrong in it, so nothing here reads healthy before then. A fleet
// that has loaded with no resources in it is its own case too: there is
// nothing to be healthy, so it is not 100% of anything.
//
// `alerts` and `agents` are assigned by the same load as `overview`, so they
// are counted only once it is there.
export function fleetVerdict(overview, alerts, agents) {
  const stat = (value, label, tone = "") => ({ value, label, tone });
  if (!overview)
    return {
      level: "pending",
      glyph: "…",
      title: "Loading fleet status",
      sub: "Waiting for the first report from the server",
      target: null,
      stats: [
        stat("—", "Healthy"),
        stat("—", "Warning"),
        stat("—", "Critical"),
        stat("—", "Agents online"),
        stat("—", "Incidents"),
      ],
    };
  // Resource health leaves silenced alerts out, so the verdict counts them
  // separately rather than reading all-clear.
  const muted = (alerts || []).filter((a) => a.status === "silenced").length;
  const mutedLabel = muted ? `${muted} alert${muted === 1 ? "" : "s"} silenced` : "";
  // Counted, not quoted: these are the server's own tallies, and nothing
  // proves a number arrived. Number() both coerces and makes the value
  // traceable to the escaping scan, which the tiles interpolate it into.
  const crit = Number(overview.critical) || 0,
    warn = Number(overview.warning) || 0,
    inc = Number(overview.activeIncidents) || 0,
    unknown = Number(overview.unknown) || 0,
    total = Number(overview.total) || 0,
    healthy = Number(overview.healthy ?? Math.max(0, total - crit - warn - unknown)) || 0,
    online = (agents || []).filter((a) => a.status === "online").length,
    level = crit || inc ? "critical" : warn || muted ? "warn" : total ? "ok" : "pending";
  // 100% is reserved for nothing unhealthy and 0% for nothing healthy; every
  // mixed state clamps to 1-99 rather than rounding into either.
  const healthPct = !total
    ? "—"
    : `${
        healthy === total
          ? 100
          : healthy === 0
            ? 0
            : Math.min(99, Math.max(1, Math.round((healthy / total) * 100)))
      }%`;
  const verdict = {
    critical: [
      "✕",
      "Action required",
      `${crit} critical · ${inc} active incident${inc === 1 ? "" : "s"}${mutedLabel ? ` · ${mutedLabel}` : ""}`,
    ],
    warn: warn
      ? [
          "!",
          "Warnings to review",
          // Any resource type can carry a warning -- today's are zombie
          // processes, not nodes, so the banner does not say "nodes".
          `${warn} warning${warn === 1 ? "" : "s"} across the fleet${mutedLabel ? ` · ${mutedLabel}` : ""}`,
        ]
      : ["!", "Alerts are silenced", `${mutedLabel} · the condition is still there`],
    ok: ["✓", "All systems operational", `${total} resources monitored`],
    pending: ["–", "No resources reporting", "Install an agent to see the fleet here"],
  }[level];
  return {
    level,
    glyph: verdict[0],
    title: verdict[1],
    sub: verdict[2],
    // Banner target: incidents when open, else alerts.
    target: inc ? "incidents" : crit || warn ? "alerts" : null,
    stats: [
      stat(healthPct, "Healthy"),
      stat(warn, "Warning", warn ? "warn" : ""),
      stat(crit, "Critical", crit ? "critical" : ""),
      stat(`${online}/${(agents || []).length}`, "Agents online"),
      stat(inc, "Incidents", inc ? "critical" : ""),
    ],
  };
}

// The noun the alert selection bar uses for a count.
//
// Plural because one is the ordinary case: an operator declaring a single
// alert ticks one box, and "1 alerts selected" under their cursor reads as a
// bug in the thing they are about to trust with an outage.
//
// It is a phrase on its own rather than an assembled sentence so that the
// dictionary can translate it: i18n maps the exact text of a node, and a node
// holding a number no one has seen before matches nothing.
export function alertPickNoun(count) {
  return count === 1 ? "alert selected" : "alerts selected";
}

// What a bulk delete is about to remove, for its confirmation: the first few
// names, how many more, and how many of them the current filter hides. A pick
// survives a change of filter, so "3 selected" can include alerts that are no
// longer on screen, and the dialog has to say so before they go.
export function pickedForDelete(picked, shownIds, listed = 5) {
  const shown = new Set(shownIds);
  return {
    names: picked.slice(0, listed).map((alert) => alert.name || alert.resourceId || alert.id),
    more: Math.max(0, picked.length - listed),
    hidden: picked.filter((alert) => !shown.has(alert.id)).length,
  };
}

// How much a mark explains, most first. A cluster is shown in the colour of
// the most telling thing in it: a restart that sits inside the minute an
// alert cleared should not be read as "an alert cleared, and also something".
const MARK_RANK = ["alert", "alert-clear", "job-failed", "shell", "job"];

// Where an action falls on a chart drawn from `first` to `last`, so a trend
// says when the doing happened as well as what followed.
//
// x comes back in the chart's own 0-800 viewBox, so a mark lines up with the
// point above it. Anything outside the window is dropped rather than pinned
// to an edge, where it would claim a time it did not happen at.
//
// Marks closer together than `gap` merge into one that says how many and what
// they were. `gap` is in viewBox units: the trend plots are about 200px wide
// for those 800 units, and the default 24 is roughly six pixels, the closest
// two marks can be and still read as two.
export function chartMarks(marks, first, last, gap = 24) {
  const from = Date.parse(first);
  const to = Date.parse(last);
  if (!Number.isFinite(from) || !Number.isFinite(to) || to <= from) return [];
  const placed = (marks || [])
    .map((mark) => ({ ...mark, at: Date.parse(mark.at) }))
    .filter(
      (mark) => Number.isFinite(mark.at) && mark.at >= from && mark.at <= to,
    )
    .sort((a, b) => a.at - b.at)
    .map((mark) => ({ ...mark, x: ((mark.at - from) / (to - from)) * 800 }));
  if (gap <= 0) return placed.map((mark) => ({ ...mark, count: 1 }));

  const clusters = [];
  for (const mark of placed) {
    const open = clusters[clusters.length - 1];
    if (open && mark.x - open[0].x < gap) open.push(mark);
    else clusters.push([mark]);
  }
  return clusters.map((members) => {
    // The cluster sits where it began, which is the moment worth reading.
    const [head] = members;
    if (members.length === 1) return { ...head, count: 1 };
    const kind = MARK_RANK.find((rank) =>
      members.some((member) => member.kind === rank),
    );
    // Distinct labels: five shells opened by the same person say one thing,
    // and repeating it five times buries the alert that cleared among them.
    const distinct = [...new Set(members.map((member) => member.label))];
    const named = distinct.slice(0, 3);
    const rest = distinct.length - named.length;
    return {
      at: head.at,
      x: head.x,
      kind: kind || head.kind,
      count: members.length,
      label: `${members.length} events · ${named.join(" · ")}${rest ? ` · +${rest} more` : ""}`,
    };
  });
}

export function statusClass(status) {
  if (status === "Critical") return "critical";
  if (status === "Warning" || status === "Degraded") return "warn";
  if (status === "Unknown" || status === "Offline") return "unknown";
  return "ok";
}

export function formatBytes(value) {
  let size = Number(value || 0);
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024;
    unit++;
  }
  return `${size.toFixed(unit ? 1 : 0)} ${units[unit]}`;
}

// A resource attribute as the facts card shows it, as [key, text]. The agent
// names a counter by its unit (cpuTimeNanos, diskWriteBytes), so the unit moves
// out of the name and into the value: "Disk Write 43.1 GB", not
// "DISK WRITE BYTES 46315802624".
export function resourceFact(key, value) {
  const number = Number(value);
  const numeric = String(value).trim() !== "" && Number.isFinite(number);
  if (numeric && key.endsWith("Bytes")) return [key.slice(0, -"Bytes".length), formatBytes(number)];
  if (numeric && key.endsWith("Nanos")) return [key.slice(0, -"Nanos".length), formatSpan(number / 1e9)];
  return [key, String(value)];
}

// The CPU, memory and disk of some hosts, as the server's domain.Usage gives
// them for the fleet and for each group: the share of the hosts' cores and
// memory in use, and their mean disk. A host whose agent is offline is left
// out; with no capacity known the share falls back to the plain mean. Hosts
// are /utilization nodes: { cpu, memory, disk, cores, memoryBytes, metricsStale }.
export function hostUsage(hosts) {
  const live = hosts.filter((host) => !host.metricsStale);
  const sum = { cores: 0, coresUsed: 0, mem: 0, memUsed: 0, cpu: 0, memory: 0, disk: 0 };
  for (const host of live) {
    const cpu = Number(host.cpu || 0);
    const memory = Number(host.memory || 0);
    const cores = Number(host.cores || 0);
    const memoryBytes = Number(host.memoryBytes || 0);
    sum.cores += cores;
    sum.coresUsed += (cores * cpu) / 100;
    sum.mem += memoryBytes;
    sum.memUsed += (memoryBytes * memory) / 100;
    sum.cpu += cpu;
    sum.memory += memory;
    sum.disk += Number(host.disk || 0);
  }
  const share = (used, total, plain) =>
    total > 0 ? (used / total) * 100 : live.length ? plain / live.length : 0;
  return {
    cpu: share(sum.coresUsed, sum.cores, sum.cpu),
    memory: share(sum.memUsed, sum.mem, sum.memory),
    disk: share(0, 0, sum.disk),
  };
}

// A rate axis label. Every network figure is per second, the axis included.
export const rateTick = (value) => `${formatBytes(value).replace(" ", "")}/s`;

// The color a usage percentage is shown in. It follows the figure on screen,
// never another one such as the peak beside it.
export function usageTone(percent) {
  return percent >= 85 ? "critical" : percent >= 60 ? "warn" : "ok";
}

// The top of a percentage chart's axis: the smallest of 20, 40, 60, 80 and 100
// that holds every value. A fleet at 3% would be a line along the floor of a
// 0-100 box; the floor of 20 keeps a 1% wobble from filling the chart.
export function percentAxisTop(values) {
  const peak = Math.max(0, ...values.map((value) => Number(value) || 0));
  return Math.min(100, Math.max(20, Math.ceil(peak / 20) * 20));
}

// The change in a percentage over a window, in percentage points: "+17.0%"
// would read as 17 percent of the earlier value.
export function percentDelta(change) {
  const arrow = change > 0.5 ? "▲" : change < -0.5 ? "▼" : "→";
  return `${arrow} ${change >= 0 ? "+" : ""}${change.toFixed(1)} pp`;
}

export function localDateTime(value) {
  const date = new Date(value);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 16);
}

export function keyValues(value) {
  return Object.fromEntries(
    value
      .split(",")
      .map((item) => item.trim())
      .filter((item) => item.includes("="))
      .map((item) => item.split("=").map((part) => part.trim()))
      .filter(([key, itemValue]) => key && itemValue),
  );
}

// A title the responder can recognise a week later, built from what fired.
//
// One alert names itself and its resource. Several on one resource name the
// resource; several across resources say how wide it reached, because that is
// the fact that decides how the response gets run — and it is the thing a
// responder typing a title from memory at three in the morning is least
// likely to get right.
export function incidentTitleFor(alerts) {
  if (!alerts || !alerts.length) return "";
  const resources = [...new Set(alerts.map((alert) => alert.resourceId).filter(Boolean))];
  if (alerts.length === 1) {
    return `${alerts[0].name} on ${alerts[0].resourceId || "an unnamed resource"}`;
  }
  if (resources.length === 1) {
    return `${alerts.length} alerts on ${resources[0]}`;
  }
  return `${alerts.length} alerts across ${resources.length} resources`;
}

// How far a batch has got, counted from its own record of each target.
export function batchProgress(batch) {
  // The server counts the whole batch; the targets it lists are only the
  // hosts this caller can read, so counting them would understate it.
  const p = batch?.progress;
  if (p && typeof p.total === "number") {
    const done = p.succeeded + p.failed + p.canceled;
    return {
      queued: p.queued,
      inFlight: p.inFlight,
      succeeded: p.succeeded,
      failed: p.failed,
      canceled: p.canceled,
      total: p.total,
      percent: p.total ? Math.round((done / p.total) * 100) : 0,
    };
  }
  const counts = { queued: 0, inFlight: 0, succeeded: 0, failed: 0, canceled: 0 };
  for (const target of batch?.targets || []) {
    if (target.status === "queued") counts.queued++;
    else if (["pending", "running", "awaiting_approval"].includes(target.status)) counts.inFlight++;
    else if (target.status === "succeeded") counts.succeeded++;
    else if (target.status === "failed") counts.failed++;
    else if (target.status === "canceled") counts.canceled++;
  }
  const total = (batch?.targets || []).length;
  const finished = counts.succeeded + counts.failed + counts.canceled;
  return { ...counts, total, percent: total ? Math.round((finished / total) * 100) : 0 };
}

// Runs one request per id, a few at a time, and reports which ids are gone and
// which are not. A 404 counts as gone: the record the operator wanted removed
// is not there. Any other refusal leaves the id in `failed` with its reason,
// so one record outside the caller's scope does not stop the rest.
export async function settleEach(ids, run, limit = 6) {
  const done = [],
    failed = [];
  let next = 0;
  const worker = async () => {
    while (next < ids.length) {
      const id = ids[next++];
      try {
        await run(id);
        done.push(id);
      } catch (error) {
        if (error?.status === 404) done.push(id);
        else failed.push({ id, error });
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, ids.length) }, worker));
  return { done, failed };
}

// Splits ids into requests the server accepts in one go.
export function chunked(ids, size) {
  const out = [];
  for (let i = 0; i < ids.length; i += size) out.push(ids.slice(i, i + size));
  return out;
}

// What a bulk change did, in one line for a toast: the count that went
// through, and for the rest the first reason, which is usually all of them.
export function bulkOutcome(updated, failed) {
  if (!failed.length) return `${updated} updated`;
  const reason = failed[0].error?.message || failed[0].error || "refused";
  return `${updated} updated, ${failed.length} failed: ${reason}`;
}

// The silences that put a resource into maintenance by name and are in force
// now: the ones "End maintenance" closes. A scope- or tag-wide window also
// quiets the host, but ending it would end it for every other host it covers.
export function maintenanceWindows(silences, resourceId, now = Date.now()) {
  return (silences || []).filter(
    (silence) =>
      (silence.resourceIds || []).includes(resourceId) &&
      Date.parse(silence.startsAt) <= now &&
      now < Date.parse(silence.endsAt),
  );
}

// The window a maintenance or quick silence opens: from now for `hours`.
export function windowFrom(now, hours) {
  return {
    startsAt: new Date(now).toISOString(),
    endsAt: new Date(now + hours * 3600 * 1000).toISOString(),
  };
}

// Who moves a host's traffic, as bar segments: the host itself, its busiest
// guests by name, and the rest folded into one, so a host with two hundred
// containers still reads as a handful of parts. Values are rx + tx in bytes/s.
export function networkShares(node, guests, limit = 4) {
  const total = (flow) => Number(flow?.rx || 0) + Number(flow?.tx || 0);
  const sorted = [...(guests || [])].sort((a, b) => total(b) - total(a));
  const shares = [];
  if (total(node?.hostOwn) > 0)
    shares.push({ label: "Host itself", value: total(node.hostOwn), kind: "host" });
  sorted.slice(0, limit).forEach((guest, index) => {
    if (total(guest) > 0)
      shares.push({ label: guest.name, value: total(guest), kind: `guest-${index}` });
  });
  const rest = sorted.slice(limit).reduce((sum, guest) => sum + total(guest), 0);
  if (rest > 0) shares.push({ label: `${sorted.length - limit} more`, value: rest, kind: "rest" });
  return shares;
}

// Each uplink, from the named readings the agent sends with a node's sample:
// net_rx_<nic> and net_tx_<nic> in bytes per second, and where the agent could
// read the link, link_speed_<nic> and net_util_<nic>. Busiest first by
// throughput, which is not the same order as fullest link.
export function uplinkReadings(values) {
  const byNic = new Map();
  for (const [name, value] of Object.entries(values || {})) {
    const match = /^net_(rx|tx)_(.+)$/.exec(name);
    if (!match) continue;
    const entry = byNic.get(match[2]) || { name: match[2], rx: 0, tx: 0, speed: null, utilisation: null };
    entry[match[1]] = Number(value) || 0;
    byNic.set(match[2], entry);
  }
  // A NIC is in the list because it reported throughput. Its link, where the
  // agent could read one, is the speed it negotiated and the share of that
  // speed in use: null means unknown, which the page shows as a dash rather
  // than as an idle 0%.
  for (const [name, value] of Object.entries(values || {})) {
    const match = /^(link_speed|net_util)_(.+)$/.exec(name);
    const entry = match && byNic.get(match[2]);
    if (!entry || !Number.isFinite(Number(value))) continue;
    entry[match[1] === "link_speed" ? "speed" : "utilisation"] = Number(value);
  }
  return [...byNic.values()].sort(
    (a, b) => b.rx + b.tx - (a.rx + a.tx) || a.name.localeCompare(b.name),
  );
}

// A link speed the way the NIC is sold: bits per second, in thousands. The
// agent sends bytes per second, and 125 MB/s is nobody's idea of the 1 Gb/s
// port they ordered.
export function formatLinkSpeed(bytesPerSecond) {
  let bits = Number(bytesPerSecond || 0) * 8;
  if (!(bits > 0)) return "—";
  const units = ["b", "Kb", "Mb", "Gb", "Tb"];
  let unit = 0;
  while (bits >= 1000 && unit < units.length - 1) {
    bits /= 1000;
    unit++;
  }
  return `${Number.isInteger(bits) ? bits : bits.toFixed(1)} ${units[unit]}/s`;
}

// One NIC's share of its own link. Unknown is a dash: an agent that reported
// no speed measured nothing, which is not the same as a quiet port.
export function formatUtilisation(percent) {
  return percent == null ? "—" : `${Number(percent).toFixed(1)}%`;
}

// The catalog entry a rule's metric falls under, read the way the server reads
// it: a fixed name first, so link_down is a count rather than the link of a
// NIC called "down", then the longest family prefix it extends, so
// link_speed_eth0 is a speed and not the carrier of a NIC called "speed_eth0".
// A family's own bare name is no reading at all.
export function metricReading(catalog, name) {
  const metric = String(name || "");
  const fixed = catalog.find((reading) => !reading.family && reading.name === metric);
  if (fixed) return fixed;
  if (catalog.some((reading) => reading.family && reading.name === metric)) return undefined;
  return catalog
    .filter(
      (reading) =>
        reading.family && metric.length > reading.name.length && metric.startsWith(reading.name),
    )
    .sort((a, b) => b.name.length - a.name.length)[0];
}

// The per-mount, per-disk and per-NIC names a rule form can offer, grouped
// under their family: what the nodes reported, plus the name the rule being
// edited already carries so editing never drops it. Families nobody reported
// are left out.
// The probe a ping reading is written against: ping_loss_gw and ping_rtt_gw
// probe the node's default gateway, and any other name the address typed
// for it. Other readings take none.
export function pingProbe(metric, address = "") {
  const name = /^ping_(?:loss|rtt)_(.+)$/.exec(metric)?.[1];
  if (!name) return undefined;
  return name === "gw" ? { name, gateway: true } : { name, address: address.trim() };
}

export function familyChoices(catalog, reported, current = "") {
  const groups = new Map();
  for (const name of new Set([...(reported || []), current].filter(Boolean))) {
    const reading = metricReading(catalog, name);
    if (!reading?.family) continue;
    if (!groups.has(reading)) groups.set(reading, []);
    groups.get(reading).push(name);
  }
  return catalog
    .filter((reading) => groups.has(reading))
    .map((reading) => ({ reading, names: groups.get(reading).sort() }));
}

// The guests a map node hosts, counted by kind and drawn as tags under the
// node's figures, so "3 VM" is not read as one more metric. Empty when the
// node hosts none.
export function guestTags(guests) {
  const count = (type) => (guests || []).filter((g) => g.type === type).length;
  const tags = [
    [count("vm"), "VM"],
    [count("container"), "CT"],
  ]
    .filter(([n]) => n > 0)
    .map(([n, kind]) => `<span class="map-kid-tag">${n} ${kind}</span>`)
    .join("");
  return tags ? `<div class="map-node-kids">${tags}</div>` : "";
}

// Rows per page on every paged list, at every width. A size fitted to the
// window made the same list 9 rows on one screen and 5 on a phone, so a page
// number meant nothing from one screen to the next.
export const PAGE_SIZE = 25;

// Where a list of `total` rows stands at `offset`: the page it shows, the rows
// on it, and `at(n)`, the offset of page n. An offset past the end lands on the
// last page, and `at` keeps any n inside the list, so a typed page number or a
// list that shrank under the pager still shows rows.
export function pageOf(offset, total, size = PAGE_SIZE) {
  const pages = Math.max(1, Math.ceil(total / size));
  const at = (n) => (Math.min(Math.max(1, Math.floor(n) || 1), pages) - 1) * size;
  const page = Math.min(pages, Math.floor(Math.max(0, offset) / size) + 1);
  const start = at(page);
  return {
    page,
    pages,
    offset: start,
    first: total ? start + 1 : 0,
    last: Math.min(start + size, total),
    at,
  };
}

// What a rule can watch on a node besides a reading, and how each kind's
// targets read as text in the form, the rules table, and an alert: a unit, a
// process name or a /command pattern/, a port as tcp/443 or tcp/10.0.0.5:443,
// a mount path, and a kernel parameter as key=expected. The same text, up to
// a kernel parameter's =, is the alert's unit.
export const WATCH_KINDS = {
  service: { field: "units", read: (unit) => unit, write: (text) => text },
  process: {
    field: "processes",
    read: (target) => (target.name ? target.name : `/${target.command}/`),
    write: (text) =>
      text.length > 2 && text.startsWith("/") && text.endsWith("/")
        ? { command: text.slice(1, -1) }
        : { name: text },
  },
  port: {
    field: "ports",
    read: (target) =>
      `${target.protocol}/${target.address ? `${target.address.includes(":") ? `[${target.address}]` : target.address}:` : ""}${target.port}`,
    write: (text) => {
      const [, protocol = "tcp", rest] = /^(?:(tcp|udp)\/)?(.*)$/i.exec(text.trim());
      const at = /^(?:\[([^\]]+)\]|([^:]+)):(\d+)$/.exec(rest);
      const target = { protocol: protocol.toLowerCase(), port: Number(at ? at[3] : rest) };
      if (at) target.address = at[1] || at[2];
      return target;
    },
  },
  mount: { field: "mounts", read: (path) => path, write: (text) => text },
  sysctl: {
    field: "sysctls",
    read: (target) => `${target.key}=${target.expected}`,
    write: (text) => {
      const [key, ...expected] = text.split("=");
      return { key: key.trim(), expected: expected.join("=").trim() };
    },
  },
};

// A watch rule's targets as text, one per alert it can raise.
export function watchTargetLabels(rule) {
  const spec = WATCH_KINDS[rule.kind];
  return spec ? (rule[spec.field] || []).map(spec.read) : [];
}

// The condition fields of a rule watching these targets, with every other
// kind's cleared so an edited rule does not keep its old kind's list.
export function watchCondition(kind, labels) {
  const condition = { kind, metric: "", operator: "", threshold: 0 };
  for (const [other, spec] of Object.entries(WATCH_KINDS)) condition[spec.field] = other === kind ? labels.map(spec.write) : undefined;
  return condition;
}

// A host is busy from this share of CPU or memory: the map colours its tile so,
// and a map sparkline draws a dashed line here.
export const BUSY_PERCENT = 60;

// A map group's sparkline for the last hour. A percentage is drawn on the full
// 0–100% range with a dashed line at BUSY_PERCENT, so a flat 9% sits low in its
// box instead of filling it; drawn to its own peak, a calm line and a pegged one
// looked the same. A rate has no ceiling, so it is drawn to its own peak and the
// tooltip names the range and the scale.
export function tinySpark(values, color, { label = "", percent = false, format = (v) => `${v.toFixed(0)}%` } = {}) {
  if (values.length < 2) return "";
  const low = Math.min(...values);
  const high = Math.max(...values);
  const top = percent ? 100 : high * 1.15 || 1;
  const y = (v) => (17 - (Math.min(Math.max(v, 0), top) / top) * 15).toFixed(1);
  const step = 60 / (values.length - 1);
  const points = values.map((v, i) => `${(i * step).toFixed(1)},${y(v)}`).join(" ");
  const rule = (at, dash) =>
    `<line x1="0" x2="60" y1="${y(at)}" y2="${y(at)}" stroke="currentColor" stroke-opacity="${dash ? 0.45 : 0.25}"${dash ? ' stroke-dasharray="2 2"' : ""} vector-effect="non-scaling-stroke"/>`;
  const range = `${label} last hour ${format(low)}–${format(high)}`;
  const title = percent ? `${range} · scale 0–100% · dashed line ${BUSY_PERCENT}%` : `${range} · scale 0 to peak`;
  return `<span class="map-spark-wrap" title="${escapeHTML(title)}"><svg class="map-spark" viewBox="0 0 60 18" preserveAspectRatio="none" aria-hidden="true">${rule(0, false)}${percent ? rule(BUSY_PERCENT, true) : ""}<polyline points="${points}" fill="none" stroke="${escapeHTML(color)}" stroke-width="1.4" vector-effect="non-scaling-stroke"/></svg></span>`;
}

// The scale beside a plot. Each label sits on the height its value is drawn
// at: every chart maps a value v of top to y = 118 - v/top * 112 in a
// 120-high viewBox, and .chart-grid strikes its lines at the same heights.
export function chartAxis(top, format) {
  return `<div class="chart-axis">${[1, 0.75, 0.5, 0.25, 0]
    .map((fraction) => `<span style="top:${(((118 - fraction * 112) / 120) * 100).toFixed(2)}%">${escapeHTML(format(top * fraction))}</span>`)
    .join("")}</div>`;
}
