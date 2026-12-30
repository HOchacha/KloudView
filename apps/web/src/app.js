import { api, apiCollection, apiDownload } from "./api.js";
import { auditEventsQuery, auditFilterBar, card, checkPicker, pickerRowShown, icon, kpi, pageHead, pager, renderShell } from "./components.js";
import { nav } from "./navigation.js";
import { METRIC_HELP, bucketLabel } from "./metric-help.js";
import { actionPermissions, hasPermission, permissionChecks } from "./policy.js";
import { reportArticle, reportFile, reportFilename, reportPath } from "./dr-report.js";
import { OBSERVE_CHOICE_TEXT, RUNBOOK_OPERATION_TEXT, RUNBOOK_STEP_PARAMETERS, approveRunConfirm, changesTheHost, observeRunConfirm, procedureStartsADrill, requestRunFields, runIsLive, runPastDeadline, runbookRunPage, runbookRunPlanView, runbookRunsPage, serviceProcedureCopy, serviceRecoveryDialog, stopRunConfirm } from "./runbook-runs.js";
import { attestFields, controllerFields, declarersView, deleteControllerConfirm, fenceAttemptsView, fencePowerConfirm, powerFencingPage, powerOnConfirm, powerReadView, fenceAttemptView } from "./power-fencing.js";
import { deleteTrafficSwitchConfirm, switchTrafficConfirm, trafficAttemptView, trafficInFlightView, trafficSwitchFields, trafficSwitchView } from "./traffic-switch.js";
import { checkResultView, deleteServiceCheckConfirm, serviceCheckFields, serviceChecksView } from "./service-checks.js";
import { approvalFields, approvalLoss, byHandFilename, byHandText, declarationFields, failoverPlanView, failoverRunView, nextStep, startFailoverConfirm, withdrawalFields } from "./dr-failover.js";
import {
  formatClock,
  formatDate,
  formatDateTime,
  formatSpan,
  formatTime,
  formatWhen,
  getLang,
  localTimes,
  setLang,
  t,
  translateLive,
} from "./i18n.js";
import { durationSeconds, healthRank, instant, nextSort, severityRank, sortHead, sortRows } from "./sorting.js";
import { state } from "./state.js";
import { createTerminal, keyBytes, renderTerminal } from "./terminal.js";
import { applyTheme, getTheme, setTheme } from "./theme.js";
import {
  escapeHTML,
  resourceFact,
  chartAxis,
  BUSY_PERCENT,
  tinySpark,
  alertPickNoun,
  watchCondition,
  watchTargetLabels,
  familyChoices,
  pingProbe,
  metricReading,
  pickedForDelete,
  batchProgress,
  bulkOutcome,
  chartMarks,
  chunked,
  settleEach,
  failureCard,
  fleetVerdict,
  maintenanceWindows,
  windowFrom,
  heatmapTier,
  incidentTitleFor,
  formatBytes,
  formatLinkSpeed,
  formatUtilisation,
  guestTags,
  hostUsage,
  keyValues,
  localDateTime,
  networkShares,
  percentAxisTop,
  percentDelta,
  rateTick,
  setHTML,
  statusClass,
  terminalDockView,
  uplinkReadings,
  PAGE_SIZE,
  pageOf,
  usageTone,
} from "./ui.js";

const $ = (s) => document.querySelector(s);
let filterTimer;
let terminalSocket;
let terminalConnecting = false;
let terminalSessionId;
let terminalScreen = createTerminal(80, 24);
let terminalPaintPending = false;
let terminalScreenHadFocus = false;
// Whether a program currently owns the alternate screen. Tracked so the pane
// can be re-rendered the moment that changes rather than on the next refresh.
let terminalFullScreen = false;
// Whether this identity may type into the session at all. Keystrokes go
// straight to the pty; the deny policy gets its say on the server, which reads
// the line the shell echoes back when a Return arrives.
let terminalWritable = false;
// Draft command, preserved across re-renders: the input element is replaced
// each time and would otherwise lose what was half-typed in it.
let terminalDraft = "";
const terminalDecoder = new TextDecoder();
function can(resource, action) {
  return hasPermission(state.permissions, resource, action);
}
// Shimmer placeholders shown before the first data load completes.
function skeletonRows(rows, cols) {
  const cells = Array.from(
    { length: cols },
    (_, i) =>
      `<td class="${i >= 3 && i <= 6 ? "num" : ""}"><span class="sk sk-line"></span></td>`,
  ).join("");
  return Array.from(
    { length: rows },
    () => `<tr class="sk-row">${cells}</tr>`,
  ).join("");
}
function skeletonCells(n) {
  return `<div class="sk-cells">${'<span class="sk sk-cell"></span>'.repeat(n)}</div>`;
}

function overviewGroups() {
  let live = state.liveOverview?.groups || [];
  return live.length
    ? live.map((g) => ({
        id: g.id,
        name: g.name,
        count: g.total,
        ok: g.healthy,
        warn: g.warning,
        crit: g.critical,
        unknown: g.unknown,
        status: g.critical
          ? "Critical"
          : g.warning
            ? "Degraded"
            : g.unknown
              ? "Unknown"
              : "Healthy",
      }))
    : [];
}
function groupCards() {
  if (!state.liveOverview)
    return `<div class="card-body"><span class="sk sk-chart"></span></div>`;
  let cards = overviewGroups();
  if (!cards.length)
    return `<div class="card-body"><div class="empty">No groups configured</div></div>`;
  return `<div class="card-body"><div class="group-grid">${cards
    .map(
      (g) =>
        `<div class="group-card ${state.overviewGroup === g.id ? "selected" : ""}" data-overview-group="${escapeHTML(g.id) || "all"}"><div class="group-top"><div class="group-name">${escapeHTML(g.name)}</div><span class="status-pill ${statusClass(g.status)}">${escapeHTML(g.status)}</span></div><div class="group-count">${escapeHTML(g.count)}<span class="muted" style="font:11px Inter"> resources</span></div><div class="stack"><span class="s-ok" style="width:${g.count ? (g.ok / g.count) * 100 : 0}%"></span><span class="s-warn" style="width:${g.count ? (g.warn / g.count) * 100 : 0}%"></span><span class="s-crit" style="width:${g.count ? (g.crit / g.count) * 100 : 0}%"></span><span class="s-unknown" style="width:${g.count ? ((g.unknown || 0) / g.count) * 100 : 0}%"></span></div><div class="group-foot"><span><b class="ok">${escapeHTML(g.ok)}</b> healthy · <b class="warn">${escapeHTML(g.warn)}</b> warn · <b class="critical">${escapeHTML(g.crit)}</b> crit</span><span>${escapeHTML(g.unknown) || 0} unknown</span></div></div>`,
    )
    .join("")}</div></div>`;
}

function attention() {
  if (!state.liveOverview)
    return `<div class="attention-list"><span class="sk sk-line"></span></div>`;
  // Action list: active alerts plus unhealthy resources that have no alert.
  let alerts = state.apiOnline
    ? state.liveAlerts.filter(
        (a) => a.status !== "resolved" && a.status !== "silenced",
      )
    : [];
  let alertResourceIds = new Set(alerts.map((a) => a.resourceId).filter(Boolean));
  let sev = (s) => (s === "warning" || s === "Warning" ? "warn" : "critical");
  let items = alerts.map((a) => ({
    resource: a.resourceId || "",
    title: a.name,
    desc: `${a.resourceId || a.target || ""} · ${summaryLabel(a.summary) || a.status}`,
    sev: sev(a.severity || a.sev),
    time: a.updatedAt ? formatTime(a.updatedAt) : a.time || "",
  }));
  // The server's attention list spans every authorized resource; cells carry
  // the heatmap's type filter.
  (state.liveOverview?.attention || [])
    .filter((c) => !alertResourceIds.has(c.id))
    .forEach((c) =>
      items.push({
        resource: c.id,
        // A process name alone repeats across rows; the state and host
        // distinguish them.
        title: `${escapeHTML(c.name)}${c.host ? ` on ${c.host}` : ""}`,
        desc: [c.reason || `${c.health} health`, c.type, c.id]
          .filter(Boolean)
          .join(" · "),
        sev: sev(c.health),
        time: "",
      }),
    );
  items = items.slice(0, 8);
  // Bounded like the other in-card lists.
  return `<div class="attention-list scroll-list">${
    items.length
      ? items
          .map(
            (it) =>
              `<div class="attention"${it.resource ? ` data-live-resource="${escapeHTML(it.resource)}"` : ""}><i class="sev ${it.sev === "warn" ? "warn" : ""}"></i><div><div class="att-title">${escapeHTML(it.title)}</div><div class="att-desc">${escapeHTML(it.desc)}</div></div><div class="att-time">${escapeHTML(it.time)}</div></div>`,
          )
          .join("")
      : '<div class="empty">All resources healthy · no active alerts</div>'
  }</div>`;
}

// Cells the heatmap chooses between: everything the dashboard's filters
// allow, before the tier is picked. Tier buttons count these, so a tab
// reading 0 describes this view rather than the fleet.
function heatmapCandidates() {
  let cells = state.liveOverview?.cells || [];
  if (state.overviewGroup !== "all")
    cells = cells.filter((cell) => cell.groupId === state.overviewGroup);
  if (state.anomaliesOnly)
    cells = cells.filter(
      (cell) => !["healthy", "maintenance"].includes(cell.health),
    );
  else if (state.overviewHealth !== "all")
    cells = cells.filter((cell) => cell.health === state.overviewHealth);
  return cells;
}

function heatmap(tier) {
  if (!(state.apiOnline && state.liveOverview))
    return `<div class="heatmap-wrap">${skeletonCells(48)}</div>`;
  // One tier at a time; per-process detail lives in the resource drill-down.
  const cells = heatmapCandidates().filter((cell) => cell.type === tier);
  let legend =
    state.metric === "health"
      ? '<span class="legend-item" style="--c:var(--green)">Healthy</span><span class="legend-item" style="--c:var(--amber)">Warning</span><span class="legend-item" style="--c:var(--red)">Critical</span><span class="legend-item" style="--c:#4e5a68">Unknown</span>'
      : state.metric === "network"
        ? '<span class="legend-item" style="--c:#28666a">Throughput (RX+TX)</span><span class="legend-item" style="--c:#4e5a68">Stale / idle</span>'
        : '<span class="legend-item" style="--c:#28666a">Below 75%</span><span class="legend-item" style="--c:var(--amber)">75–90%</span><span class="legend-item" style="--c:var(--red)">90%+</span><span class="legend-item" style="--c:#4e5a68">Stale</span>';
  let cellHTML = (cell) => {
    let value = Number(cell[state.metric] || 0),
      cls =
        state.metric !== "health" && cell.metricsStale
          ? "unknown"
          : state.metric === "health"
            ? cell.health === "warning"
              ? "warn"
              : escapeHTML(cell.health)
            : state.metric === "network"
              ? value > 0
                ? "busy"
                : "unknown"
              : value >= 90
                ? "critical"
                : value >= 75
                  ? "warn"
                  : value > 0
                    ? "busy"
                    : "unknown",
      displayValue =
        state.metric === "health"
          ? cell.health
          : cell.metricsStale
            ? "stale"
            : state.metric === "network"
              ? `${formatBytes(value)}/s`
              : `${value.toFixed(1)}%`,
      intensity =
        state.metric === "network" && value > 0 && !cell.metricsStale
          ? ` style="opacity:${(0.35 + Math.min(0.65, Math.log10(value + 1) * 0.08125)).toFixed(2)}"`
          : "";
    return `<span class="heat-cell ${cls}"${intensity} data-tip="${escapeHTML(cell.name)} · ${escapeHTML(displayValue)}" aria-label="${escapeHTML(cell.name)} · ${escapeHTML(displayValue)}" data-live-resource="${escapeHTML(cell.id)}"></span>`;
  };
  return `<div class="heatmap-wrap"><div class="heatmap-legend">${legend}<span style="margin-left:auto">${cells.length} shown</span></div>${
    cells.length
      ? `<div class="heat-cells">${cells.map(cellHTML).join("")}</div>`
      : '<div class="empty">Nothing of this kind matches the current filters</div>'
  }</div>`;
}

// The scale a plot is drawn against, as labels down its left edge.
//
// The gridlines sit at quarters of the plot area, so these are the values at
// those quarters. Without them a line is a shape with no magnitude: a chart
// reading 8% and one reading 80% look identical if neither says what the top
// of the box means.
const percentTick = (value) => `${Math.round(value)}%`;

// The "?" that opens a metric's explanation, and the explanation itself.
function metricHelpToggle(key) {
  const open = state.metricHelpOpen === key;
  return `<button class="help-toggle${open ? " active" : ""}" data-action="toggle-metric-help" data-help="${escapeHTML(key)}" title="How is this computed?" aria-label="How is this computed?" aria-expanded="${open}">?</button>`;
}

function metricHelpPanel(key) {
  const help = METRIC_HELP[key];
  if (state.metricHelpOpen !== key || !help) return "";
  return `<div class="help-panel metric-help"><b>${escapeHTML(help.title)}</b><ul>${help.points.map((point) => `<li>${escapeHTML(point)}</li>`).join("")}</ul></div>`;
}

// What the newest point of a fleet chart is made of: how many hosts, over
// what bucket. A server that predates the host count says the bucket alone.
function seriesCaption(latest) {
  const bucket = bucketLabel(state.metricMinutes);
  return latest.hosts == null ? bucket : `${Number(latest.hosts)} hosts · ${bucket}`;
}

// After a restart the server serves before it has read the last day back,
// and a fleet series or a day's average drawn until then covers minutes.
const DAY_LOADING = "Reading the last day back after a restart";
function dayLoadingNote() {
  return state.liveMetricSeriesLoading
    ? `<span class="muted">${DAY_LOADING}</span>`
    : "";
}

function chart() {
  let data = state.liveMetricSeries;
  if (!data.length)
    return `<div class="card-body"><span class="sk sk-chart"></span></div>`;
  const top = percentAxisTop(data.flatMap((p) => [p.cpu, p.memory, p.disk]));
  let path = (key) =>
      data
        .map((point, index) => {
          let x = data.length === 1 ? 400 : (index / (data.length - 1)) * 800;
          let y =
            118 - (Math.max(0, Math.min(top, Number(point[key] || 0))) / top) * 112;
          return `${index ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`;
        })
        .join(" "),
    labels = [data[0], data[Math.floor(data.length / 2)], data.at(-1)].map(
      (point) => formatClock(point.timestamp),
    ),
    latest = data.at(-1);
  return `<div class="card-body"><div class="metric-legend"><span><i style="background:var(--blue)"></i>CPU <b>${Number(latest.cpu).toFixed(1)}%</b></span><span><i style="background:var(--purple)"></i>Memory <b>${Number(latest.memory).toFixed(1)}%</b></span><span><i style="background:var(--amber)"></i>Disk <b>${Number(latest.disk).toFixed(1)}%</b></span><span class="muted" style="margin-left:auto">${escapeHTML(seriesCaption(latest))}</span>${dayLoadingNote()}</div><div class="spark-area">${chartAxis(top, percentTick)}<div class="chart-grid"></div><svg viewBox="0 0 800 120" preserveAspectRatio="none"><path d="${path("cpu")}" fill="none" stroke="#5c9cf5" stroke-width="2"/><path d="${path("memory")}" fill="none" stroke="#9d85f5" stroke-width="2"/><path d="${path("disk")}" fill="none" stroke="#f2b84b" stroke-width="2"/></svg><div class="chart-labels">${labels.map((label) => `<span>${label}</span>`).join("")}</div></div></div>`;
}

// Throughput chart: bytes/s on its own axis, scaled to peak.
function networkChart() {
  let data = state.liveMetricSeries;
  if (!data.length)
    return `<div class="card-body"><span class="sk sk-chart"></span></div>`;
  let peak = Math.max(
    1,
    ...data.map((p) =>
      Math.max(Number(p.networkRxRate || 0), Number(p.networkTxRate || 0)),
    ),
  );
  let path = (key) =>
      data
        .map((point, index) => {
          let x = data.length === 1 ? 400 : (index / (data.length - 1)) * 800;
          let y = 118 - Math.min(112, (Number(point[key] || 0) / peak) * 112);
          return `${index ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`;
        })
        .join(" "),
    labels = [data[0], data[Math.floor(data.length / 2)], data.at(-1)].map(
      (point) => formatClock(point.timestamp),
    ),
    latest = data.at(-1);
  return `<div class="card-body"><div class="metric-legend"><span><i style="background:#5c9cf5"></i>RX <b>${formatBytes(Number(latest.networkRxRate || 0))}/s</b></span><span><i style="background:#f2b84b"></i>TX <b>${formatBytes(Number(latest.networkTxRate || 0))}/s</b></span><span class="muted" style="margin-left:auto">${escapeHTML(seriesCaption(latest))} · peak ${formatBytes(peak)}/s</span>${dayLoadingNote()}</div><div class="spark-area">${chartAxis(peak, rateTick)}<div class="chart-grid"></div><svg viewBox="0 0 800 120" preserveAspectRatio="none"><path d="${path("networkRxRate")}" fill="none" stroke="#5c9cf5" stroke-width="2"/><path d="${path("networkTxRate")}" fill="none" stroke="#f2b84b" stroke-width="2"/></svg><div class="chart-labels">${labels.map((label) => `<span>${label}</span>`).join("")}</div></div></div>`;
}

function liveResourceKpis() {
  let m = state.liveMetrics;
  if (!m)
    return `<div class="section-label">Live telemetry</div><div class="grid kpis">${["LIVE CPU", "LIVE MEMORY", "LIVE DISK", "NETWORK RX", "NETWORK TX"].map((label) => kpi(label, '<span class="sk sk-line"></span>', "Waiting for data")).join("")}</div>`;
  if (!m.count) return "";
  let fmt = (v) => Number(v || 0).toFixed(1) + "%";
  // The same figure as Capacity & usage and the utilization page: the online
  // hosts' share of cores and memory in use. Guests and processes run on
  // those hosts, so their load is already in it.
  return `<div class="section-label">Live telemetry ${metricHelpToggle("live")}</div>${metricHelpPanel("live")}<div class="page-sub" style="margin:-9px 0 12px"><span class="ok"><i class="dot"></i>Live Agent data</span> · ${escapeHTML(m.count)} hosts reporting · ${m.observedAt ? formatTime(m.observedAt) : "waiting"}</div><div class="grid kpis">${kpi("LIVE CPU", fmt(m.cpuAvg), `Of host cores · busiest ${fmt(m.cpuMax)}`, usageTone(m.cpuAvg))}${kpi("LIVE MEMORY", fmt(m.memoryAvg), `Of host memory · busiest ${fmt(m.memoryMax)}`, usageTone(m.memoryAvg))}${kpi("LIVE DISK", fmt(m.diskAvg), `Mean across hosts · fullest ${fmt(m.diskMax)}`, usageTone(m.diskAvg))}${kpi("NETWORK RX", formatBytes(m.networkRxRate) + "/s", "Current receive rate", "info")}${kpi("NETWORK TX", formatBytes(m.networkTxRate) + "/s", "Current transmit rate", "info")}</div>`;
}
// Verdict banner: current overall state.
function statusHero() {
  const { level, glyph, title, sub, target, stats } = fleetVerdict(
    state.liveOverview,
    state.liveAlerts,
    state.liveAgents,
  );
  return `<div class="status-hero ${level}${target ? " clickable" : ""}"${target ? ` data-page="${target}"` : ""}><div class="hero-verdict"><span class="hero-glyph">${glyph}</span><div><div class="hero-title">${title}${target ? ' <span class="hero-cta">→</span>' : ""}</div><div class="hero-sub">${sub}</div></div></div><div class="hero-stats">${stats
    .map(
      (stat) =>
        `<div class="hero-stat"><div class="hs-value ${escapeHTML(stat.tone)}">${escapeHTML(stat.value)}</div><div class="hs-label">${escapeHTML(stat.label)}</div></div>`,
    )
    .join("")}</div></div>`;
}

function capacitySummary() {
  const u = state.liveUtilization;
  if (!u || !u.fleet.coresTotal) return "";
  const f = u.fleet;
  const bar = (pct, t) =>
    `<div class="cap-bar"><div class="cap-fill ${t}" style="width:${Math.min(100, pct).toFixed(1)}%"></div></div>`;
  const metricCell = (label, pct, sub) =>
    `<div class="cap-metric"><div class="cap-head"><span>${label}</span><b class="${usageTone(pct)}">${pct.toFixed(1)}%</b></div>${bar(pct, usageTone(pct))}<div class="muted mono">${sub}</div></div>`;
  return card(
    "Capacity & usage",
    `<div class="card-body cap-grid">${metricCell("CPU of capacity", f.cpu, `${f.coresUsed.toFixed(1)} / ${escapeHTML(f.coresTotal)} cores · ${(f.coresTotal - f.coresUsed).toFixed(0)} free`)}${metricCell("Memory of capacity", f.memory, `${formatBytes(f.memUsedBytes)} / ${formatBytes(f.memTotalBytes)}`)}<div class="cap-flags"><div><b class="${f.saturated ? "critical" : "ok"}">${escapeHTML(f.saturated)}</b><span class="muted">saturated</span></div><div><b class="${f.idle ? "warn" : ""}">${escapeHTML(f.idle)}</b><span class="muted">idle</span></div></div></div>`,
    `<button class="btn btn-sm" data-page="utilization">View utilization</button>`,
    "span-2",
  );
}

function overview() {
  let o = state.liveOverview,
    groupTypes = [
      ...new Set(
        (state.liveGroups.length
          ? state.liveGroups.map((group) => group.type)
          : ["rack", "service", "cluster"]
        ).filter(Boolean),
      ),
    ],
    seg = `<div class="seg">${groupTypes.map((type) => `<button data-group-type="${escapeHTML(type)}" class="${state.groupBy === type ? "active" : ""}">${escapeHTML(type[0].toUpperCase() + type.slice(1))}</button>`).join("")}</div>`;
  // Tiers the payload actually carries, so the segment does not flicker as
  // the health chips narrow what is counted. A fleet with none of them at all
  // keeps the standard set rather than losing the control entirely.
  const allCells = state.liveOverview?.cells || [];
  const candidates = heatmapCandidates();
  const labels = [
    ["node", "Nodes"],
    ["hypervisor", "Hypervisors"],
    ["vm", "VMs"],
    ["container", "Containers"],
  ];
  const present = labels.filter(([type]) =>
    allCells.some((cell) => cell.type === type),
  );
  const heatTypes = (present.length ? present : labels).map(([type, label]) => ({
    type,
    label,
    count: candidates.filter((cell) => cell.type === type).length,
  }));
  const heatTier = heatmapTier(heatTypes, state.heatmapType, state.heatmapTypePinned);
  const typeSeg = `<div class="seg heat-type-seg">${heatTypes.map((tier) => `<button data-heatmap-type="${escapeHTML(tier.type)}" class="${heatTier === tier.type ? "active" : ""}">${escapeHTML(tier.label)} <span class="seg-count mono">${escapeHTML(tier.count)}</span></button>`).join("")}</div>`;
  let metric = `<div class="seg"><button data-metric="health" class="${state.metric === "health" ? "active" : ""}">Health</button><button data-metric="cpu" class="${state.metric === "cpu" ? "active" : ""}">CPU</button><button data-metric="memory" class="${state.metric === "memory" ? "active" : ""}">Memory</button><button data-metric="disk" class="${state.metric === "disk" ? "active" : ""}">Disk</button><button data-metric="network" class="${state.metric === "network" ? "active" : ""}">Network</button></div>`,
    fleetFilters = `<div class="filterbar"><button class="filter-chip ${state.overviewGroup === "all" ? "active" : ""}" data-overview-group="all">All groups</button>${["all", "healthy", "warning", "critical", "unknown"].map((health) => `<button class="filter-chip ${state.overviewHealth === health && !state.anomaliesOnly ? "active" : ""}" data-overview-health="${health}">${health === "all" ? "All states" : health}</button>`).join("")}<button class="filter-chip ${state.anomaliesOnly ? "active" : ""}" data-overview-anomalies="true">Anomalies first</button></div>`;
  return (
    pageHead(
      "Infrastructure overview",
      `${state.apiOnline ? "Real-time health, capacity, and alerts across your infrastructure" : "Server unavailable"}`,
      `<button class="btn" data-action="noc-mode">Fullscreen</button>`,
    ) +
    statusHero() +
    liveResourceKpis() +
    `${fleetFilters}<div class="grid dashboard-grid">${capacitySummary()}${/* Paired rather than stacked full-width: both are sparse on a small fleet,
      and two full-width rows of mostly empty card pushed the charts and the
      attention list below the fold. */ ""}${card("Group health", groupCards(), seg)}${card("Infrastructure heatmap", heatmap(heatTier), `${typeSeg}${metric}`)}${card("Host utilization", `${metricHelpPanel("utilization") ? `<div class="card-body">${metricHelpPanel("utilization")}</div>` : ""}${chart()}`, `${metricHelpToggle("utilization")}<select id="metric-window" class="time-select"><option value="60" ${state.metricMinutes === 60 ? "selected" : ""}>Last 1 hour</option><option value="360" ${state.metricMinutes === 360 ? "selected" : ""}>Last 6 hours</option><option value="1440" ${state.metricMinutes === 1440 ? "selected" : ""}>Last 24 hours</option></select>`)}${card("Network throughput", `${metricHelpPanel("network") ? `<div class="card-body">${metricHelpPanel("network")}</div>` : ""}${networkChart()}`, metricHelpToggle("network"))}${card("Attention required", attention(), `<button class="btn btn-sm" data-page="alerts">View all</button>`, "span-2")}</div>`
  );
}

// The resource columns and what each sorts by. The resources page is paged by
// the server, which sorts it by the fields it names here.
const RESOURCE_SERVER_SORTS = new Set(["name", "type", "health", "agent", "updated"]);
function resourceColumns(metrics) {
  return [
    { key: "name", label: "Resource", value: (r) => r.name },
    { key: "type", label: "Type", value: (r) => t(TYPE_LABELS[r.type] || r.type) },
    { key: "address", label: "Address", value: addressOf },
    { key: "health", label: "Health", value: (r) => (r.terminatedAt ? null : healthRank(metrics.get(r.id)?.health || r.health)) },
    { key: "group", label: "Group", value: (r) => structuralGroup(r.id)?.name },
    { key: "agent", label: "Agent", value: (r) => r.agentId },
    { key: "updated", label: "Updated", value: (r) => instant(r.terminatedAt || r.updatedAt) },
    { key: "actions", label: "Actions" },
  ];
}

// `table` names the list for its header sort. The resources list arrives
// sorted from the server, so there the headers only ask for an order.
function liveResourceTable(data, table, pickable = false) {
  const metrics = new Map((state.liveOverview?.cells || []).map((x) => [x.id, x]));
  let columns = resourceColumns(metrics);
  if (table === "resources") {
    columns = columns.map(({ value, ...column }) => ({ ...column, sorts: RESOURCE_SERVER_SORTS.has(column.key) }));
  }
  const sorted = sortedTable(table, data, columns);
  data = sorted.rows;
  const picked = new Set(state.resourcesPicked);
  const pageAll = data.length > 0 && data.every((r) => picked.has(r.id));
  const pickHead = pickable
    ? `<th class="pick-col"><input type="checkbox" data-resource-pick-page ${pageAll ? "checked" : ""} aria-label="Select this page"></th>`
    : "";
  const pickCell = (r) =>
    pickable
      ? `<td class="pick-col"><input type="checkbox" data-resource-pick="${escapeHTML(r.id)}" ${picked.has(r.id) ? "checked" : ""} aria-label="Select"></td>`
      : "";
  return `<div class="table-wrap"><table class="table table-cards"><thead><tr>${pickHead}${sorted.head}</tr></thead><tbody>${data
    .map((r) => {
      let m = metrics.get(r.id) || {},
        membership = structuralGroup(r.id),
        health = m.health || r.health || "unknown";
      // A terminated resource is a record: its last health is history, not state.
      if (r.terminatedAt)
        return `<tr class="row-terminated" data-live-resource="${escapeHTML(r.id)}">${pickCell(r)}<td class="row-head"><div class="resource"><span class="resource-icon">${escapeHTML(String(r.type).slice(0, 2).toUpperCase())}</span><div>${escapeHTML(r.name)}<div class="muted mono" data-i18n-skip>${escapeHTML(resourceIdentity(r, true))}</div></div></div></td><td class="mono">${escapeHTML(t(TYPE_LABELS[r.type] || r.type))}</td><td class="mono">${escapeHTML(addressOf(r))}</td><td class="muted"><i class="dot"></i>Terminated</td><td>${escapeHTML(membership?.name || "Ungrouped")}</td><td class="mono">${escapeHTML(r.agentId) || "—"}</td><td class="mono muted">${formatWhen(r.terminatedAt)}</td><td><span class="muted">Read-only</span></td></tr>`;
      return `<tr class="${picked.has(r.id) ? "picked" : ""}" data-live-resource="${escapeHTML(r.id)}">${pickCell(r)}<td class="row-head"><div class="resource"><span class="resource-icon">${escapeHTML(String(r.type).slice(0, 2).toUpperCase())}</span><div>${escapeHTML(r.name)}<div class="muted mono" data-i18n-skip>${escapeHTML(resourceIdentity(r, true))}</div></div></div></td><td class="mono">${escapeHTML(t(TYPE_LABELS[r.type] || r.type))}</td><td class="mono">${escapeHTML(addressOf(r))}</td><td class="${healthTone(health)}"><i class="dot"></i>${escapeHTML(health)}</td><td>${escapeHTML(membership?.name || "Ungrouped")}</td><td class="mono">${escapeHTML(r.agentId) || "—"}</td><td class="mono muted">${formatTime(r.updatedAt)}</td><td><button class="btn btn-sm" data-action="edit-resource" data-resource-id="${escapeHTML(r.id)}">Edit</button> ${r.agentId ? "" : `<button class="btn btn-sm btn-danger" data-action="delete-resource" data-target-name="${escapeHTML(r.name || "")}" data-resource-id="${escapeHTML(r.id)}">Delete</button>`}</td></tr>`;
    })
    .join("") ||
    (!state.apiOnline
      ? skeletonRows(12, 8)
      : `<tr><td colspan="${pickable ? 9 : 8}"><div class="empty">No resources match the current filters</div></td></tr>`)}</tbody></table></div>`;
}

// The bar over the resources table once rows are picked. Picks are kept by id,
// so they survive paging and the refresh; "Select all" takes every resource
// under the current search and filters, not just the page on screen.
function resourcePickBar() {
  const count = state.resourcesPicked.length;
  if (!count) return "";
  const total = Number(state.liveResourceTotal) || 0;
  return `<div class="filterbar attach-bar"><span><b class="mono">${count}</b> <span>${count === 1 ? "resource selected" : "resources selected"}</span></span>${total > count ? `<button class="btn btn-sm" data-action="pick-all-resources">Select all ${total} matching</button>` : ""}<button class="btn" data-action="bulk-set-tag">Set tag…</button><button class="btn" data-action="bulk-remove-tag">Remove tag…</button><button class="btn" data-action="bulk-add-group">Add to group…</button><button class="btn btn-danger" data-action="bulk-delete-resources">Delete…</button><button class="btn" data-action="clear-resource-picks">Clear</button></div>`;
}

// The query the resources page is showing, without its paging.
function resourceFilterParams() {
  const parameters = new URLSearchParams({ q: state.query || "" });
  if (state.resourceType) parameters.set("type", state.resourceType);
  if (state.resourceHealth) parameters.set("health", state.resourceHealth);
  if (state.resourceLifecycle) parameters.set("lifecycle", state.resourceLifecycle);
  return parameters;
}

// One bulk change over every picked resource, in requests the server takes.
async function bulkResources(change) {
  let updated = 0;
  const failed = [];
  for (const ids of chunked(state.resourcesPicked, 1000)) {
    const result = await api("/api/v1/resources/bulk", {
      method: "POST",
      body: JSON.stringify({ resourceIds: ids, ...change }),
    });
    updated += (result.updated || []).length;
    failed.push(...(result.failed || []));
  }
  await hydrate();
  await loadResources(state.query, true);
  toast(failed.length ? "Bulk change partly applied" : "Bulk change applied", bulkOutcome(updated, failed));
  if (!failed.length) state.resourcesPicked = [];
}

function infrastructure() {
  // Server-side match covers name, id, type, and tags; no second filter here.
  let data = state.liveFilteredResources,
    pageStart = state.liveResourceTotal ? Number(state.resourceOffset) + 1 : 0,
    pageEnd = Math.min(
      state.resourceOffset + data.length,
      state.liveResourceTotal,
    );
  return (
    pageHead(
      "Resources",
      "Browse and manage every physical, virtual, and container resource",
      `<button class="btn" data-action="export">${icon("download")}Export</button>`,
    ) +
    `<div class="filterbar"><input id="resource-filter" placeholder="Filter resources…" value="${escapeHTML(state.query)}"><button class="filter-chip ${!state.resourceType ? "active" : ""}" data-resource-filter="all">All</button><button class="filter-chip ${state.resourceType === "node" ? "active" : ""}" data-resource-filter="node">Node</button><button class="filter-chip ${state.resourceType === "hypervisor" ? "active" : ""}" data-resource-filter="hypervisor">Hypervisor</button><button class="filter-chip ${state.resourceType === "vm" ? "active" : ""}" data-resource-filter="vm">VM</button><button class="filter-chip ${state.resourceType === "container" ? "active" : ""}" data-resource-filter="container">Container</button><button class="filter-chip ${state.resourceType === "process" ? "active" : ""}" data-resource-filter="process">Process</button><span class="filter-divider"></span><button class="filter-chip ${state.resourceHealth === "critical" ? "active" : ""}" data-resource-filter="critical" title="Show only critical resources">Critical only</button><button class="filter-chip ${state.resourceLifecycle === "terminated" ? "active" : ""}" data-resource-filter="terminated" title="Show VMs, containers, and processes that stopped being reported">Terminated</button><span class="result-count">${pageStart}–${pageEnd} of ${escapeHTML(state.liveResourceTotal)} resources</span></div>${resourcePickBar()}${card("Resources", `${liveResourceTable(data, "resources", true)}${pager("resources", state.resourceOffset, state.liveResourceTotal)}`, "")}`
  );
}

// resourceBandMetric prefers the resource's own latest sample over the
// overview cell, which exists only when the dashboard's filters happen to
// include this resource's type.
// The meters on a detail page, taken from this resource's own last sample.
//
// The overview cell cannot stand in for a missing one. The server builds each
// cell by looking the resource up in a map of latest metrics, and a lookup
// that misses yields a zero sample — so a resource nobody has measured arrives
// carrying 0% for everything, which reads as "idle" when it means "unknown".
// This page has already asked for the resource's own samples; if there are
// none, that is the answer.
function resourceBandMetric(resource, cell) {
  const samples = (state.resourceMetrics || []).filter(
    (x) => !x.resourceId || x.resourceId === resource.id,
  );
  const latest = samples[samples.length - 1];
  if (!latest) return { health: cell?.health || resource.health };
  return {
    ...(cell || {}),
    cpu: latest.cpu,
    memory: latest.memory,
    disk: latest.disk,
    health: cell?.health || resource.health,
  };
}

// hostOfResource finds the node a guest runs on, following the relation the
// inventory writes when it discovers the guest.
function hostOfResource(resource) {
  if (!["vm", "container", "process"].includes(resource.type)) return "";
  return hostResource(resource.id, resource)?.id || "";
}

function liveResourceDetailPage() {
  let resource =
    state.selectedResource ||
    state.liveResources.find((x) => x.id === state.selectedResourceId);
  if (!resource) {
    state.selectedResourceId = null;
    state.selectedResource = null;
    return infrastructure();
  }
  let cells = new Map((state.liveOverview?.cells || []).map((x) => [x.id, x])),
    // The overview payload carries the dashboard's own filters, and its heatmap
    // defaults to nodes — so a VM or container asking for its cell got nothing
    // and showed zeros on its own page. This resource's last sample is loaded
    // for the trend anyway; it is the honest source for the meters.
    metric = resourceBandMetric(resource, cells.get(resource.id)),
    resourcesById = new Map(state.liveResources.map((x) => [x.id, x]));
  // Sub-resources: descendants only (node > vm > container > process).
  const typeRank = { node: 0, hypervisor: 0, vm: 1, container: 2, process: 3 };
  const selfRank = typeRank[resource.type] ?? 0;
  const belowTypes = ["vm", "container", "process"].filter(
    (t) => (typeRank[t] ?? 9) > selfRank,
  );
  const peers = state.liveRelations
    .filter((x) => x.sourceId === resource.id || x.targetId === resource.id)
    .map((x) => {
      const peerId = x.sourceId === resource.id ? x.targetId : x.sourceId;
      return { peerId, peer: resourcesById.get(peerId), rel: x.type, relationId: x.id };
    })
    .filter((e) => e.peer && (typeRank[e.peer.type] ?? 9) > selfRank);
  const q = (state.subQuery || "").toLowerCase();
  const typeF = state.subFilter || "";
  const filteredPeers = peers.filter(
    (e) =>
      (!typeF || e.peer.type === typeF) &&
      (!q ||
        `${e.peer.name} ${e.peerId} ${e.peer.type}`.toLowerCase().includes(q)),
  );
  const peerHealth = (e) => cells.get(e.peerId)?.health || e.peer.health || "unknown";
  const reading = (key) => (e) => cells.get(e.peerId)?.[key] ?? null;
  const subTable = sortedTable("subresources", filteredPeers, [
    { key: "name", label: "Resource", value: (e) => e.peer.name || e.peerId },
    { key: "type", label: "Type", value: (e) => e.peer.type },
    { key: "relation", label: "Relation", value: (e) => e.rel },
    { key: "health", label: "Health", value: (e) => healthRank(peerHealth(e)) },
    { key: "cpu", label: "CPU", num: true, value: reading("cpu") },
    { key: "memory", label: "Memory", num: true, value: reading("memory") },
    { key: "actions", label: "Actions" },
  ]);
  const subPage = pagedList(subTable.rows, "subresources");
  const subRows = filteredPeers.length
    ? subPage.slice
        .map((e) => {
          const m = cells.get(e.peerId) || {},
            health = peerHealth(e),
            pct = (key) =>
              m[key] != null ? Number(m[key]).toFixed(1) + "%" : "—";
          // Agent-discovered links are recreated by the next inventory, so
          // only a manually attached resource offers a detach.
          const detachable = !e.peer.agentId && can("relations", "delete");
          return `<tr data-live-resource="${escapeHTML(e.peerId)}"><td><div class="resource"><span class="resource-icon">${escapeHTML(e.peer.type.slice(0, 2).toUpperCase())}</span><div>${escapeHTML(e.peer.name || e.peerId)}<div class="muted mono">${escapeHTML(e.peerId)}</div></div></div></td><td class="mono">${escapeHTML(e.peer.type)}</td><td class="mono">${escapeHTML(e.rel)}</td><td class="${healthTone(health)}"><i class="dot"></i>${escapeHTML(health)}</td><td class="mono num">${pct("cpu")}</td><td class="mono num">${pct("memory")}</td><td>${detachable ? `<button class="btn btn-sm btn-danger" data-action="detach-resource" data-relation-id="${escapeHTML(e.relationId)}" data-peer-name="${escapeHTML(e.peer.name || e.peerId)}">Detach</button>` : '<span class="muted">Agent managed</span>'}</td></tr>`;
        })
        .join("")
    : `<tr><td colspan="7"><div class="empty">${peers.length ? "No matching sub-resources" : "No sub-resources"}</div></td></tr>`;
  const subChip = (k, label) =>
    `<button class="filter-chip ${typeF === k ? "active" : ""}" data-sub-filter="${k}">${label} <span class="count-badge">${peers.filter((e) => e.peer.type === k).length}</span></button>`;
  const subFilterbar = belowTypes.length
    ? `<div class="filterbar"><input id="sub-filter" placeholder="Filter sub-resources…" value="${escapeHTML(state.subQuery || "")}"><button class="filter-chip ${!typeF ? "active" : ""}" data-sub-filter="all">All <span class="count-badge">${peers.length}</span></button>${belowTypes.map((t) => subChip(t, t.toUpperCase())).join("")}<span class="result-count">${filteredPeers.length} of ${peers.length}</span></div>`
    : "";
  const report = state.liveInventories.find(
    (x) => x.agentId === resource.agentId,
  );
  const inventory = report?.data || {};
  const hasSpecs = !!report && ["node", "hypervisor"].includes(resource.type);

  // Root-cause context: this resource's alerts, tasks, and shell sessions.
  const alerts = state.liveAlerts.filter(
    (a) => a.resourceId === resource.id && a.status !== "resolved",
  );
  // A guest runs no agent of its own, so everything done about it is done on
  // the host that runs it: the shell someone opened to look at this container
  // is a session on the node. Matching only this resource's own id left the
  // page empty at exactly the moment someone was working on it.
  const hostID = hostOfResource(resource),
    onHost = (id) => hostID && id === hostID,
    hostName = hostID
      ? state.liveResources.find((x) => x.id === hostID)?.name || hostID
      : "",
    via = (isHost) => (isHost ? ` · on ${hostName}` : ""),
    concerns = (ids) => ids.some((id) => id === resource.id || onHost(id));
  const activity = [
    ...state.liveOperations
      .filter((o) => concerns(o.targetIds || []))
      .map((o) => ({
        when: o.updatedAt,
        kind: "OP",
        title: o.type + via(!(o.targetIds || []).includes(resource.id)),
        status: statusText(o.status),
        who: o.requestedBy,
        tone: statusTone(o.status),
      })),
    ...state.liveTerminals
      .filter((t) => t.targetId === resource.id || onHost(t.targetId))
      .map((t) => ({
        when: t.closedAt || t.startedAt || t.createdAt,
        kind: "TS",
        title: "Terminal session" + via(t.targetId !== resource.id),
        status: statusText(t.status),
        who: t.requestedBy,
        tone: statusTone(t.status),
      })),
  ]
    .sort((a, b) => Date.parse(b.when || 0) - Date.parse(a.when || 0))
    .slice(0, 8);

  const attributes = Object.entries(resource.attributes || {});
  const groupName = structuralGroup(resource.id)?.name || "Ungrouped";

  const trendSection = resourceTrend(state.resourceMetrics, resource);
  // A node's physical NICs, from the last sample. Guest and bridge traffic is
  // not here: it is counted where it leaves the machine.
  const uplinks = uplinkReadings((state.resourceMetrics || []).at(-1)?.values);
  const uplinkCard = uplinks.length
    ? `<div style="height:12px"></div>${card(
        "Uplinks",
        `<div class="table-wrap"><table class="table"><thead><tr><th>Interface</th><th class="num">RX</th><th class="num">TX</th><th class="num">Link speed</th><th class="num">Link used</th></tr></thead><tbody>${uplinks
          .map(
            (nic) =>
              `<tr><td class="mono" data-i18n-skip>${escapeHTML(nic.name)}</td><td class="mono num">${formatBytes(nic.rx)}/s</td><td class="mono num">${formatBytes(nic.tx)}/s</td><td class="mono num" data-i18n-skip>${formatLinkSpeed(nic.speed)}</td><td class="mono num ${nic.utilisation == null ? "" : usageTone(nic.utilisation)}" data-i18n-skip>${formatUtilisation(nic.utilisation)}</td></tr>`,
          )
          .join("")}</tbody></table></div>`,
        `<span class="muted">Link used is the busier direction against the NIC's own speed, not RX plus TX</span>`,
      )}`
    : "";
  const overviewTab =
    `${trendSection}<div style="height:12px"></div>` +
    `<div class="detail-layout"><div>${card(
      "Active alerts",
      `<div class="card-body">${
        alerts.length
          ? alerts
              .map(
                (a) =>
                  `<div class="relation-node"><span class="resource-icon">AL</span><div>${escapeHTML(a.name)}<div class="muted">${escapeHTML(summaryLabel(a.summary))} · ${formatWhen(a.updatedAt)}</div></div><span class="status-pill ${a.severity === "critical" ? "critical" : "warn"}" style="margin-left:auto">${escapeHTML(a.severity)}</span></div>`,
              )
              .join("")
          : '<div class="empty">No active alert on this resource</div>'
      }</div>`,
      alerts.length ? `<span class="count-badge critical">${alerts.length}</span>` : "",
    )}<div style="height:12px"></div>${card(
      "Recent activity",
      `<div class="card-body scroll-list">${
        activity.length
          ? activity
              .map(
                (e) =>
                  `<div class="relation-node"><span class="resource-icon">${escapeHTML(e.kind)}</span><div>${escapeHTML(e.title)}<div class="muted"><span>${escapeHTML(e.status)}</span> · <span>${escapeHTML(e.who)}</span></div></div><span class="mono muted" style="margin-left:auto">${formatWhen(e.when)}</span></div>`,
              )
              .join("")
          : '<div class="empty">No task or session recorded for this resource</div>'
      }</div>`,
    )}</div><div>${card(
      "Resource facts",
      `<div class="spec-grid"><div class="spec"><label>Type</label><span class="mono">${escapeHTML(resource.type)}</span></div><div class="spec"><label>Group</label><span>${escapeHTML(groupName)}</span></div><div class="spec"><label>Agent</label>${resource.agentId ? `<button class="link mono" data-live-agent-id="${escapeHTML(resource.agentId)}">${escapeHTML(resource.agentId)}</button>` : '<span class="mono">—</span>'}</div><div class="spec"><label>Last update</label><span class="mono">${formatWhen(resource.updatedAt)}</span></div>${hasSpecs ? journalStorageFact(inventory) : ""}${attributes.map(([key, value]) => resourceFact(key, value)).map(([k, v]) => `<div class="spec"><label>${escapeHTML(labelFromKey(k))}</label><span class="mono">${escapeHTML(v)}</span></div>`).join("")}</div>`,
    )}${uplinkCard}</div></div>`;

  // What the rules watch on this node, from its latest inventory.
  const watches =
    state.resourceWatches.resourceId === resource.id ? state.resourceWatches : { items: [], observedAt: null };
  const watchesTab = watchesCard(watches);

  // What this node runs, as its agent discovered it. Held per resource, so a
  // reply for the node that was open a moment ago is not drawn on this one.
  const services =
    state.resourceServices.resourceId === resource.id ? state.resourceServices : {};

  const subTab = card(
    "Sub-resources",
    `${subFilterbar}<div class="table-wrap"><table class="table"><thead><tr>${subTable.head}</tr></thead><tbody>${subRows}</tbody></table></div>${subPage.bar}`,
    can("relations", "create")
      ? `<button class="btn btn-sm" data-action="attach-resource" data-host-id="${escapeHTML(resource.id)}">Attach resource</button>`
      : "",
  );

  // One tab per question; counts on the tab labels.
  const tabs = [
    ["overview", "Overview", ""],
    ["sub", "Sub-resources", peers.length],
    ...(hasSpecs
      ? [
          ["hardware", "Hardware", specCount(inventory, "hardware")],
          ["runtime", "Services", serviceSource(inventory, services).rows.length],
          ["watches", "Watched", watches.items.length],
        ]
      : []),
  ];
  let tab = state.detailTab;
  if (!tabs.some(([key]) => key === tab)) tab = "overview";
  const tabBar = `<div class="tabbar">${tabs
    .map(
      ([key, label, count]) =>
        `<button class="tab ${key === tab ? "active" : ""}" data-detail-tab="${key}">${label}${count === "" || count === undefined ? "" : ` <span class="count-badge">${count}</span>`}</button>`,
    )
    .join("")}</div>`;

  const body =
    tab === "sub"
      ? subTab
      : tab === "hardware"
        ? machineSpecs(inventory, "hardware")
        : tab === "runtime"
          ? servicesSection(inventory, services, resource.id)
          : tab === "watches"
            ? watchesTab
            : overviewTab;

  // Missing reading, not zero: an unsampled process and an idle one are
  // different facts.
  const pct = (value) => (value == null ? "—" : Number(value).toFixed(1) + "%");
  const band = (value) =>
    Number(value || 0) >= 85 ? "critical" : Number(value || 0) >= 60 ? "warn" : "";
  const health = metric.health || resource.health || "unknown";
  // Meter sub-line: the denominator the percentage is a share of.
  const cap = (state.liveUtilization?.nodes || []).find(
    (x) => x.id === resource.id,
  );
  // Network counters are cumulative; the current rate is the delta over the
  // elapsed time between the last two samples.
  const rates = (() => {
    const samples = state.resourceMetrics || [];
    const [previous, latest] = samples.slice(-2);
    if (!previous || !latest) return null;
    const seconds =
      (Date.parse(latest.timestamp) - Date.parse(previous.timestamp)) / 1000;
    if (!(seconds > 0)) return null;
    const delta = (key) =>
      Math.max(0, Number(latest[key] || 0) - Number(previous[key] || 0)) /
      seconds;
    return { rx: delta("networkRx"), tx: delta("networkTx") };
  })();
  // A guest's disk is its own; the inventory here is the node's. A process
  // has no core or memory allowance, so its percentages are shares of the
  // machine, as a container's are.
  const isProcess = resource.type === "process";
  // Nor is a container, for CPU: its usage is a share of the host's cores,
  // while a VM's is a share of its own vCPUs. The meter cannot make the two
  // comparable, only stop implying they are measured alike.
  const isContainer = resource.type === "container";
  const isGuest = ["vm", "container", "process"].includes(resource.type),
    diskTotal = isGuest
      ? 0
      : (inventory.disks || []).reduce(
          (total, x) => total + Number(x.sizeBytes || 0),
          0,
        );
  // What the guest was given, which is what its percentages are a share of.
  const guestCores = Number(resource.attributes?.vcpus || 0),
    guestMemory = Number(resource.attributes?.memoryBytes || 0),
    guestMemoryUsed = Number(resource.attributes?.memoryUsedBytes || 0);
  // Sub-line derived from the percentage above it, not from the capacity
  // snapshot, which refreshes on its own cadence.
  const shareOf = (total, percent) => (Number(total || 0) * Number(percent || 0)) / 100;
  const ofTotal = (used, total, unit) =>
    total > 0
      ? unit === "cores"
        ? `${Number(used).toFixed(1)} / ${Number(total).toFixed(0)} cores`
        : `${formatBytes(used)} / ${formatBytes(total)}`
      : "";
  // Health and alert count sit beside the name, ahead of the meters.
  const headBadges = `<span class="status-pill ${healthTone(health)}">${escapeHTML(health)}</span>${alerts.length ? `<span class="status-pill critical">${alerts.length} active alerts</span>` : ""}`;
  return `<div class="breadcrumb"><button class="link" data-page="infrastructure">Infrastructure</button> / <span>${escapeHTML(resource.name)}</span></div>${pageHead(
    `${escapeHTML(resource.name)} ${headBadges}`,
    `${escapeHTML(resource.type)} · ${escapeHTML(groupName)} · ${escapeHTML(resource.id)}`,
    `${maintenanceWindows(state.liveAlertSilences, resource.id).length ? `<button class="btn" data-action="end-maintenance" data-resource-id="${escapeHTML(resource.id)}" data-target-name="${escapeHTML(resource.name || "")}">End maintenance</button>` : `<button class="btn" data-action="resource-maintenance" data-resource-id="${escapeHTML(resource.id)}">Maintenance…</button>`}${resource.agentId && ["node", "hypervisor"].includes(resource.type) ? '<button class="btn btn-primary" data-action="connect-terminal">Open terminal</button>' : ""}`,
    true,
  )}<div class="grid kpis">${kpi("CPU", pct(metric.cpu), isProcess || isContainer ? "Share of all cores" : isGuest ? (guestCores ? `Share of ${guestCores} vCPU` : "Share of its own cores") : ofTotal(shareOf(cap?.cores, metric.cpu), cap?.cores, "cores") || "Share of all cores", band(metric.cpu), "", metric.cpu)}${kpi("MEMORY", pct(metric.memory), isProcess ? ofTotal(guestMemoryUsed, hostMemoryOf(resource)) || "Share of installed memory" : isGuest ? ofTotal(guestMemoryUsed, guestMemory) || (isContainer ? "Share of installed memory" : "Share of assigned memory") : ofTotal(shareOf(cap?.memoryBytes, metric.memory), cap?.memoryBytes) || "Share of installed memory", band(metric.memory), "", metric.memory)}${isGuest ? "" : kpi("DISK", pct(metric.disk), ofTotal((diskTotal * Number(metric.disk || 0)) / 100, diskTotal) || "Share of disk capacity", band(metric.disk), "", metric.disk)}${isProcess ? kpi("THREADS", escapeHTML(resource.attributes?.threads || "—"), "Running now") : kpi("NETWORK", rates ? `<span class="kpi-split"><span>↓ ${formatBytes(rates.rx)}/s</span><span>↑ ${formatBytes(rates.tx)}/s</span></span>` : formatBytes(metric.network || 0) + "/s", rates ? "Receive / transmit" : "Throughput (RX+TX)")}</div>${tabBar}${body}`;
}

// One incident can be the reason for several alerts.
//
// A node running out of memory fires memory, then swap, then a service that
// could not allocate — three alerts, one outage. Declaring them separately
// splits the response across three timelines, and declaring one and ignoring
// the rest leaves the others firing with nobody looking at them.
//
// The selection is held by alert id rather than by row, so it survives the
// filter chips, paging, and the ten-second refresh that rebuilds the table.
function alertPickBar(hasAlerts) {
  const picked = pickedAlerts();
  if (!picked.length) {
    if (!hasAlerts) return "";
    // Nothing is picked, and the row buttons are gone. Without this line the
    // page offers no way to declare anything and does not say where one is.
    return `<div class="filterbar attach-bar quiet"><span class="muted">Tick the alerts an outage is showing through, then declare them as one incident.</span></div>`;
  }
  const resources = new Set(picked.map((alert) => alert.resourceId).filter(Boolean));
  return `<div class="filterbar attach-bar"><span><b class="mono">${picked.length}</b> <span>${alertPickNoun(picked.length)}</span>${resources.size > 1 ? ` · <b class="mono">${resources.size}</b> <span>resources</span>` : ""}</span><button class="btn btn-primary" data-action="declare-from-alerts">Declare one incident</button><button class="btn btn-danger" data-action="delete-picked-alerts">Delete selected</button><button class="btn" data-action="clear-alert-picks">Clear</button></div>`;
}

// Picked alerts in server order, skipping any that have since gone away.
function pickedAlerts() {
  return state.liveAlerts.filter((alert) => state.alertsPicked.includes(alert.id));
}

const ALERT_FILTERS = {
  firing: (a) => a.status === "firing",
  acknowledged: (a) => a.status === "acknowledged",
  critical: (a) => a.severity === "critical" && a.status !== "resolved",
  resolved: (a) => a.status === "resolved",
};

// Severity drawn the same in every table: its colour and a glyph, so a
// resolved critical still reads as critical beside its green status.
const severityCell = (severity) =>
  `<td class="${severity === "critical" ? "critical" : "warn"}"><i class="dot"></i>${escapeHTML(severity)}</td>`;

// The alerts the current filter chip lets through, across every page.
function alertsShown() {
  const filter = state.alertFilter || "all";
  return filter === "all"
    ? state.liveAlerts
    : state.liveAlerts.filter(ALERT_FILTERS[filter] || (() => true));
}

function alertsPage() {
  const all = state.liveAlerts;
  const filter = state.alertFilter || "all";
  const data = alertsShown();
  const count = (key) => all.filter(ALERT_FILTERS[key]).length;
  const tile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${filter === key ? "active" : ""}" data-alert-filter="${key}">${kpi(label, value, sub, tone)}</button>`;
  const ruleNames = new Map(state.liveAlertRules.map((r) => [r.id, r.name]));
  // Which alerts are about a systemd unit. An alert's unit is the target of
  // whichever rule raised it, and a process, a port and a mount are all carried
  // in the same field, so the rule's kind is the only thing that says this one
  // names a service. A rule the console has not loaded says nothing, which is
  // not a reason to offer a recovery for a port.
  const serviceRules = new Set(
    state.liveAlertRules.filter((r) => r.kind === "service").map((r) => r.id),
  );
  const recoverableAlert = (a) =>
    Boolean(a.unit) && Boolean(a.resourceId) && serviceRules.has(a.ruleId) && a.status !== "resolved";
  // The header box covers every alert the filter shows, not just this page.
  const shownPicked = data.filter((a) => state.alertsPicked.includes(a.id)).length;
  const pickAll = `<input type="checkbox" data-alert-pick-all aria-label="Select every alert in this filter" title="Select every alert in this filter" ${data.length && shownPicked === data.length ? "checked" : ""} ${shownPicked && shownPicked < data.length ? "data-indeterminate" : ""} ${data.length ? "" : "disabled"}>`;
  const table = sortedTable("alerts", data, [
    { key: "name", label: "Alert", value: (a) => a.name },
    { key: "severity", label: "Severity", value: (a) => severityRank(a.severity) },
    { key: "status", label: "Status", value: (a) => a.status },
    { key: "condition", label: "Condition", value: alertCondition },
    { key: "updated", label: "Updated", value: (a) => instant(a.updatedAt) },
    { key: "actions", label: "Actions", className: "col-actions" },
  ]);
  const { slice, bar } = pagedList(table.rows, "alerts");
  return (
    pageHead(
      "Alerts",
      "Monitor, acknowledge, and resolve infrastructure anomalies",
      `<button class="btn" data-action="export-alerts">${icon("download")}Export history</button><button class="btn" data-action="silence">Silence rules</button><button class="btn btn-primary" data-action="new-rule">+ New alert rule</button>`,
    ) +
    `<div class="grid kpis">${tile("firing", "FIRING", String(count("firing")), "Active conditions", count("firing") ? "critical" : "calm")}${tile("acknowledged", "ACKNOWLEDGED", String(count("acknowledged")), "Under investigation", count("acknowledged") ? "warn" : "calm")}${tile("critical", "CRITICAL", String(count("critical")), "Immediate attention", count("critical") ? "critical" : "calm")}${tile("resolved", "RESOLVED", String(count("resolved")), "Historical alerts", "ok")}</div>${alertPickBar(all.length > 0)}<div class="card"><div class="table-wrap"><table class="table table-cards"><thead><tr><th class="pick-col">${pickAll}</th>${table.head}</tr></thead><tbody>${data.length ? slice.map((a) => `<tr class="${state.alertsPicked.includes(a.id) ? "picked" : ""}"><td class="pick-col"><input type="checkbox" data-alert-pick="${escapeHTML(a.id)}" ${state.alertsPicked.includes(a.id) ? "checked" : ""}></td><td class="row-head"><div class="resource" data-live-resource="${escapeHTML(a.resourceId)}" title="Inspect resource"><span class="resource-icon">AL</span><div>${escapeHTML(a.name)}<div class="muted mono">${escapeHTML(a.resourceId)}</div></div></div></td>${severityCell(a.severity)}<td><span class="status-pill ${a.status === "firing" ? "critical" : a.status === "resolved" ? "ok" : "warn"}">${escapeHTML(a.status)}</span>${a.inhibited ? ` <span class="status-pill" title="${escapeHTML("An inhibition policy suppressed the notification for this alert. Nobody was paged.")}">inhibited</span>` : ""}</td><td class="prose"><div>${escapeHTML(alertCondition(a))}</div>${a.ruleId ? `<div class="muted">${escapeHTML(ruleNames.get(a.ruleId) || a.ruleId)}</div>` : ""}</td><td class="mono muted">${formatWhen(a.updatedAt)}</td><td>${a.status === "firing" ? `<button class="btn btn-sm" data-action="ack-alert" data-alert-id="${escapeHTML(a.id)}">Acknowledge</button> ` : ""}${a.status !== "resolved" ? `<button class="btn btn-sm" data-action="resolve-alert" data-alert-id="${escapeHTML(a.id)}">Resolve</button> ` : ""}${a.status !== "resolved" && a.status !== "silenced" && a.resourceId ? `<button class="btn btn-sm" data-action="silence-alert" data-alert-id="${escapeHTML(a.id)}">Silence…</button>` : ""}${recoverableAlert(a) ? ` <button class="btn btn-sm" data-action="recover-service" data-resource-id="${escapeHTML(a.resourceId)}" data-service-name="${escapeHTML(a.unit)}" data-target-name="${escapeHTML(a.unit)}">Recover this service</button>` : ""}</td></tr>`).join("") : `<tr><td colspan="7"><div class="empty">${all.length ? "No alert matches this filter" : "No server alerts"}</div></td></tr>`}</tbody></table></div>${bar}</div>`
  );
}

function utilizationPage() {
  const u = state.liveUtilization;
  const head = pageHead(
    "Utilization",
    "Capacity-aware usage, headroom, and idle or saturated nodes",
  );
  if (!u)
    return (
      head +
      `<div class="card"><div class="${state.apiOnline ? "empty" : "sk sk-chart"}">${state.apiOnline ? "No capacity data yet — install agents to report hardware inventory" : ""}</div></div>`
    );
  const f = u.fleet;
  const filter = state.utilFilter || "all";
  const q = (state.utilQuery || "").toLowerCase();
  const filtered = u.nodes.filter(
    (n) =>
      (filter === "all" || n.state === filter) &&
      (!q || `${escapeHTML(n.name)} ${n.id}`.toLowerCase().includes(q)),
  );
  const chip = (key, label) =>
    `<button class="filter-chip ${filter === key ? "active" : ""}" data-util-filter="${key}">${label}</button>`;
  const filterbar = `<div class="filterbar"><input id="util-filter" placeholder="Filter nodes…" value="${escapeHTML(state.utilQuery || "")}">${chip("all", `All nodes ${u.nodes.length}`)}${chip("saturated", `Saturated ${escapeHTML(f.saturated)}`)}${chip("idle", `Idle ${escapeHTML(f.idle)}`)}</div>`;
  // Same vocabulary as the map legend, so a state reads identically in both.
  const badge = (s) =>
    `<span class="status-pill ${s === "saturated" ? "critical" : s === "idle" ? "warn" : "ok"}">${LOAD_LABELS[s] || escapeHTML(s)}</span>`;
  const kpis = `<div class="grid kpis">${kpi("TOTAL CPU", `${f.cpu.toFixed(1)}%`, `${f.coresUsed.toFixed(1)} / ${escapeHTML(f.coresTotal)} cores`, usageTone(f.cpu))}${kpi("TOTAL MEMORY", `${f.memory.toFixed(1)}%`, `${formatBytes(f.memUsedBytes)} / ${formatBytes(f.memTotalBytes)}`, usageTone(f.memory))}${kpi("CPU HEADROOM", `${(f.coresTotal - f.coresUsed).toFixed(0)}`, "cores available")}${kpi("IDLE", escapeHTML(f.idle), "under 10% used", f.idle ? "warn" : "")}${kpi("SATURATED", escapeHTML(f.saturated), "over 85% used", f.saturated ? "critical" : "ok")}</div>`;
  const loadRank = (s) => Object.keys(LOAD_LABELS).indexOf(s);
  const nodeTable = sortedTable("utilNodes", filtered, [
    { key: "name", label: "Node", value: (n) => n.name },
    { key: "state", label: "State", value: (n) => (loadRank(n.state) < 0 ? null : loadRank(n.state)) },
    { key: "cpu", label: "CPU", num: true, value: (n) => n.cpu },
    { key: "memory", label: "Memory", num: true, value: (n) => n.memory },
    { key: "disk", label: "Disk", num: true, value: (n) => n.disk },
    { key: "cores", label: "Cores used", num: true, value: (n) => (n.cores ? n.coresUsed : null) },
    { key: "network", label: "Throughput (RX+TX)", num: true, value: (n) => n.network },
  ]);
  const nodePage = pagedList(nodeTable.rows, "utilNodes");
  const nodeRows = filtered.length
    ? nodePage.slice
        .map(
          (n) =>
            `<tr data-live-resource="${escapeHTML(n.id)}"><td><div class="resource"><span class="resource-icon">${escapeHTML(String(n.type).slice(0, 2).toUpperCase())}</span><div>${escapeHTML(n.name)}<div class="muted mono">${n.cores ? `${escapeHTML(n.cores)} cores · ${formatBytes(n.memoryBytes)}` : "no inventory"}</div></div></div></td><td>${badge(n.state)}</td><td class="mono num">${n.cpu.toFixed(1)}%</td><td class="mono num">${n.memory.toFixed(1)}%</td><td class="mono num">${n.disk.toFixed(1)}%</td><td class="mono num">${n.cores ? `${n.coresUsed.toFixed(1)} / ${escapeHTML(n.cores)}` : "—"}</td><td class="mono num">${formatBytes(n.network)}/s</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="7"><div class="empty">No nodes</div></td></tr>';
  const groupTable = sortedTable("utilGroups", u.groups, [
    { key: "name", label: "Group", value: (g) => g.name },
    { key: "type", label: "Type", value: (g) => g.type },
    { key: "nodes", label: "Nodes", num: true, value: (g) => g.nodes },
    { key: "cpu", label: "CPU", num: true, value: (g) => g.cpu },
    { key: "memory", label: "Memory", num: true, value: (g) => g.memory },
    { key: "disk", label: "Disk", num: true, value: (g) => g.disk },
    { key: "idle", label: "Idle", num: true, value: (g) => g.idle },
    { key: "saturated", label: "Saturated", num: true, value: (g) => g.saturated },
  ]);
  const groupRows = u.groups.length
    ? groupTable.rows
        .map(
          (g) =>
            `<tr><td><div class="resource"><span class="resource-icon">GR</span>${escapeHTML(g.name)}</div></td><td class="mono">${escapeHTML(g.type)}</td><td class="mono num">${escapeHTML(g.nodes)}</td><td class="mono num">${g.cpu.toFixed(1)}%</td><td class="mono num">${g.memory.toFixed(1)}%</td><td class="mono num">${g.disk.toFixed(1)}%</td><td class="mono num">${escapeHTML(g.idle)}</td><td class="mono num">${escapeHTML(g.saturated)}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="8"><div class="empty">No groups</div></td></tr>';
  const recRows = (list, extra) =>
    list.length
      ? `<div class="table-wrap"><table class="table"><thead><tr><th>Node</th><th class="num">Avg CPU</th><th class="num">Avg Mem</th>${extra.head}</tr></thead><tbody>${list
          .map(
            (n) =>
              `<tr data-live-resource="${escapeHTML(n.id)}"><td><div class="resource"><span class="resource-icon">${escapeHTML(String(n.type).slice(0, 2).toUpperCase())}</span>${escapeHTML(n.name)}</div></td><td class="mono num">${n.avgCpu.toFixed(1)}%</td><td class="mono num">${n.avgMemory.toFixed(1)}%</td>${extra.cell(n)}</tr>`,
          )
          .join("")}</tbody></table></div>`
      : `<div class="empty">${extra.empty}</div>`;
  const reclaimNodes = u.nodes.filter((n) => n.recommendation === "reclaim");
  const scaleNodes = u.nodes.filter((n) => n.recommendation === "scale");
  const rightsizing =
    '<div class="section-label">Rightsizing</div>' +
    card(
      "Reclaim candidates",
      `${recRows(reclaimNodes, { head: '<th class="num">Reclaimable</th>', cell: (n) => `<td class="mono num">${escapeHTML(n.cores)} cores · ${formatBytes(n.memoryBytes)}</td>`, empty: u.loading ? DAY_LOADING : "No sustained-idle nodes" })}`,
      `<span class="muted">${escapeHTML(f.reclaim)} nodes · ${f.reclaimCores.toFixed(0)} cores · ${formatBytes(f.reclaimMemBytes)}</span>`,
    ) +
    '<div style="height:12px"></div>' +
    card(
      "Scale candidates",
      `${recRows(scaleNodes, { head: '<th class="num">Cores</th>', cell: (n) => `<td class="mono num">${escapeHTML(n.cores) || "—"}</td>`, empty: u.loading ? DAY_LOADING : "No sustained-saturated nodes" })}`,
      `<span class="muted">${escapeHTML(f.scale)} nodes</span>`,
    );
  const series = u.series || [];
  const forecastThresholdPct = Number((u.forecast || [])[0]?.threshold) || 85;
  const clampPct = (v) => Math.max(0, Math.min(100, Number(v) || 0));
  const horizon = (fx) => {
    if (fx.daysToFull < 0)
      return { text: "No exhaustion projected", tone: "ok" };
    if (fx.daysToFull === 0) return { text: "At capacity now", tone: "critical" };
    const d = fx.daysToFull;
    const t =
      d < 1
        ? "< 1 day"
        : d < 90
          ? `~${Math.round(d)} days`
          : d < 730
            ? `~${Math.round(d / 30)} months`
            : "> 2 years";
    return { text: `Reaches ${escapeHTML(fx.threshold)}% in ${t}`, tone: d < 14 ? "critical" : d < 60 ? "warn" : "ok" };
  };
  const fcell = (label, metric) => {
    const fx = (u.forecast || []).find((x) => x.metric === metric);
    if (!fx) return "";
    const h = horizon(fx);
    const dir = fx.slopePerDay > 0.05 ? "up" : fx.slopePerDay < -0.05 ? "down" : "";
    const arrow = dir === "up" ? "▲" : dir === "down" ? "▼" : "▬";
    const sign = fx.slopePerDay >= 0 ? "+" : "";
    return `<div class="forecast-cell"><div class="forecast-head"><span class="muted">${label}</span><span class="status-pill ${h.tone}">${h.text}</span></div><div class="forecast-metrics"><span>Now <b>${fx.current.toFixed(1)}%</b></span><span>Trend <b class="trend-${dir || "flat"}">${arrow} ${sign}${fx.slopePerDay.toFixed(2)}%/day</b></span><span>In 30 days <b>${fx.projected30d.toFixed(1)}%</b></span><span class="muted">confidence ${escapeHTML(fx.confidence)}</span></div></div>`;
  };
  const netPeak = Math.max(1, ...series.map((p) => Number(p.network || 0)));
  const headroomY = (118 - forecastThresholdPct * 1.12).toFixed(1);
  const miniTrend = (key, label, color, isPct) => {
    const path = series
      .map((p, i) => {
        const x = series.length === 1 ? 400 : (i / (series.length - 1)) * 800;
        const v = Number(p[key] || 0);
        const y = isPct
          ? 118 - clampPct(v) * 1.12
          : 118 - Math.min(112, (v / netPeak) * 112);
        return `${i ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`;
      })
      .join(" ");
    const latest = series.at(-1) || {};
    const cur = isPct
      ? `${Number(latest[key] || 0).toFixed(1)}%`
      : `${formatBytes(Number(latest[key] || 0))}/s`;
    const headroom = isPct
      ? `<line x1="0" x2="800" y1="${headroomY}" y2="${headroomY}" stroke="var(--red)" stroke-width="1" stroke-dasharray="4 4" opacity="0.5"/>`
      : "";
    return `<div class="mini-trend"><div class="mini-trend-head"><span><i style="background:${color}"></i>${label}</span><b class="mono">${cur}</b></div><div class="spark-area"><div class="chart-grid"></div><svg viewBox="0 0 800 120" preserveAspectRatio="none">${headroom}<path d="${path}" fill="none" stroke="${color}" stroke-width="2"/></svg></div></div>`;
  };
  const trendChart =
    series.length >= 2
      ? `<div class="card-body"><div class="mini-trend-grid">${miniTrend("cpu", "CPU", "#629cf6", true)}${miniTrend("memory", "Memory", "#9d85f5", true)}${miniTrend("disk", "Disk", "#f2b84b", true)}${miniTrend("network", "Throughput", "#45d49b", false)}</div><div class="muted mono" style="margin-top:8px">last ${series.length}h · headroom line ${forecastThresholdPct}% (CPU / Memory / Disk)</div></div>`
      : `<div class="card-body"><div class="empty">Not enough history yet for a trend</div></div>`;
  const forecast = (u.forecast || []).length
    ? '<div class="section-label">Trends & Forecast</div>' +
      card(
        "Capacity forecast",
        `<div class="card-body"><div class="forecast-grid">${fcell("Total CPU", "cpu")}${fcell("Total memory", "memory")}</div></div>`,
        `<span class="muted">Linear projection from recent trend</span>`,
      ) +
      '<div style="height:12px"></div>' +
      card("Overall utilization trend", trendChart) +
      '<div style="height:12px"></div>'
    : "";
  // One tab per question, so a long node list never pushes the trends and the
  // rightsizing candidates off the page.
  const workloads = workloadUsage();
  const tabs = [
    ["nodes", "Nodes", u.nodes.length],
    ["workloads", "Workloads", workloads.length],
    ["trends", "Trends & forecast", ""],
    ["rightsizing", "Rightsizing", reclaimNodes.length + scaleNodes.length],
    ["groups", "Group rollup", u.groups.length],
    ["network", "Network", ""],
  ];
  let tab = state.utilTab;
  if (!tabs.some(([key]) => key === tab)) tab = "nodes";
  const tabBar = `<div class="tabbar">${tabs
    .map(
      ([key, label, count]) =>
        `<button class="tab ${key === tab ? "active" : ""}" data-util-tab="${key}">${label}${count === "" ? "" : ` <span class="count-badge">${count}</span>`}</button>`,
    )
    .join("")}</div>`;

  const nodesTab =
    filterbar +
    card(
      "Nodes by usage",
      `<div class="table-wrap"><table class="table"><thead><tr>${nodeTable.head}</tr></thead><tbody>${nodeRows}</tbody></table></div>${nodePage.bar}`,
      `<span class="muted">${filtered.length} of ${u.nodes.length} nodes</span>`,
    );

  const workloadsTab = workloadsSection(workloads, badge);

  const groupsTab = card(
    "Group rollup",
    `<div class="table-wrap"><table class="table"><thead><tr>${groupTable.head}</tr></thead><tbody>${groupRows}</tbody></table></div>`,
  );

  return (
    head +
    kpis +
    tabBar +
    (tab === "workloads"
      ? workloadsTab
      : tab === "trends"
        ? forecast
        : tab === "rightsizing"
          ? rightsizing
          : tab === "groups"
            ? groupsTab
            : tab === "network"
              ? networkTab()
              : nodesTab)
  );
}

// The network breakdown is fetched when its tab is drawn and kept for ten
// seconds: it walks every host and relation, and no other page needs it.
// The focus being fetched, or null when nothing is: "" is the fleet view.
let networkLoading = null;
function wantNetwork() {
  const focus = state.netFocus || "";
  const held = state.liveNetwork;
  if (networkLoading === focus) return;
  if (held && held.focus === focus && Date.now() - held.at < 10000) return;
  networkLoading = focus;
  api("/api/v1/network" + (focus ? `?nodeId=${encodeURIComponent(focus)}` : ""))
    .then((data) => {
      state.liveNetwork = { ...data, focus, at: Date.now() };
      render();
    })
    .catch(() => {
      state.liveNetwork = { groups: [], nodes: [], topGuests: [], focus, at: Date.now() };
      if (focus) state.netFocus = "";
      render();
    })
    .finally(() => {
      networkLoading = null;
    });
}

const NET_SHARE_COLORS = {
  host: "var(--dim)",
  "guest-0": "var(--blue)",
  "guest-1": "var(--purple)",
  "guest-2": "var(--amber)",
  "guest-3": "#45d49b",
  rest: "var(--line)",
};

// Where the network load is, one level at a time: groups, the hosts in the
// chosen one, and the NICs and guests of the host opened.
function networkTab() {
  wantNetwork();
  const data = state.liveNetwork;
  if (!data) return `<div class="card"><div class="card-body"><span class="sk sk-chart"></span></div></div>`;
  const rate = (value) => `${formatBytes(Number(value || 0))}/s`;
  const total = (flow) => Number(flow?.rx || 0) + Number(flow?.tx || 0);
  // A bar against the busiest row, so ranks read at a glance.
  const bar = (value, peak) =>
    `<span class="net-bar"><i style="width:${peak > 0 ? Math.max(2, (value / peak) * 100).toFixed(1) : 0}%"></i></span>`;
  const groups = data.groups || [];
  const groupPeak = Math.max(0, ...groups.map(total));
  const groupRows = groups.length
    ? groups
        .map(
          (g) =>
            `<tr class="${state.netGroup === g.id ? "picked" : ""}" data-net-group="${escapeHTML(g.id)}"><td><div class="resource"><span class="resource-icon">GR</span>${escapeHTML(g.name)}</div></td><td class="mono">${escapeHTML(g.type)}</td><td class="mono num">${escapeHTML(g.nodes)}</td><td class="mono num">${rate(g.rx)}</td><td class="mono num">${rate(g.tx)}</td><td>${bar(total(g), groupPeak)}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="6"><div class="empty">No groups hold a host</div></td></tr>';
  const nodes = (data.nodes || []).filter(
    (n) => !state.netGroup || (n.groupIds || []).includes(state.netGroup),
  );
  const nodePeak = Math.max(0, ...nodes.map(total));
  const nodePage = pagedList(nodes, "netNodes");
  const groupName = groups.find((g) => g.id === state.netGroup)?.name;
  const nodeRows = nodes.length
    ? nodePage.slice
        .map((n) => {
          const nic = (n.uplinks || [])[0];
          return `<tr class="${state.netFocus === n.id ? "picked" : ""}" data-net-node="${escapeHTML(n.id)}"><td><div class="resource"><span class="resource-icon">${escapeHTML(String(n.type).slice(0, 2).toUpperCase())}</span>${escapeHTML(n.name)}</div></td><td class="mono num">${rate(n.rx)}</td><td class="mono num">${rate(n.tx)}</td><td>${bar(total(n), nodePeak)}</td><td class="mono" data-i18n-skip>${nic ? `${escapeHTML(nic.name)} · ${rate(total(nic))}` : "—"}</td><td class="mono num ${n.peakUtilisation == null ? "" : usageTone(n.peakUtilisation)}" data-i18n-skip>${formatUtilisation(n.peakUtilisation)}</td><td class="mono num">${n.guestCount ? `${escapeHTML(n.guestCount)} · ${rate(total(n.guests))}` : "—"}</td><td class="mono num">${rate(total(n.hostOwn))}</td></tr>`;
        })
        .join("")
    : '<tr><td colspan="8"><div class="empty">No hosts report network</div></td></tr>';

  const focus = state.netFocus && (data.nodes || []).find((n) => n.id === state.netFocus);
  let detail = "";
  if (focus) {
    const guests = data.focus === focus.id ? data.guests || [] : [];
    const shares = networkShares(focus, guests);
    const sum = shares.reduce((acc, share) => acc + share.value, 0);
    const composition = shares.length
      ? `<div class="net-stack">${shares
          .map(
            (share) =>
              `<i style="width:${((share.value / sum) * 100).toFixed(2)}%;background:${NET_SHARE_COLORS[share.kind]}" data-tip="${escapeHTML([share.label, rate(share.value)].join(" · "))}"></i>`,
          )
          .join("")}</div><div class="metric-legend net-legend">${shares
          .map(
            (share) =>
              `<span><i style="background:${NET_SHARE_COLORS[share.kind]}"></i>${escapeHTML(share.label)} <b>${rate(share.value)}</b></span>`,
          )
          .join("")}</div>`
      : '<div class="empty">No traffic on this host</div>';
    const local = total(focus.local)
      ? `<div class="muted" style="margin-top:8px">${escapeHTML(`At least ${rate(total(focus.local))} went between guests on this host without reaching an uplink.`)}</div>`
      : "";
    const uplinks = (focus.uplinks || []).length
      ? `<div class="table-wrap"><table class="table"><thead><tr><th>Interface</th><th class="num">RX</th><th class="num">TX</th><th class="num">Link speed</th><th class="num">Link used</th></tr></thead><tbody>${focus.uplinks
          .map(
            (nic) =>
              `<tr><td class="mono" data-i18n-skip>${escapeHTML(nic.name)}</td><td class="mono num">${rate(nic.rx)}</td><td class="mono num">${rate(nic.tx)}</td><td class="mono num" data-i18n-skip>${formatLinkSpeed(nic.speed)}</td><td class="mono num ${nic.utilisation == null ? "" : usageTone(nic.utilisation)}" data-i18n-skip>${formatUtilisation(nic.utilisation)}</td></tr>`,
          )
          .join("")}</tbody></table></div><div class="muted" style="margin-top:8px">Link used is the busier direction against that NIC's own speed, never RX plus TX. A NIC whose agent reports no speed reads as a dash.</div>`
      : '<div class="empty">This agent reports no per-NIC rates</div>';
    const guestRows = guests.length
      ? `<div class="table-wrap"><table class="table"><thead><tr><th>Guest</th><th>Type</th><th class="num">RX</th><th class="num">TX</th></tr></thead><tbody>${guests
          .map(
            (g) =>
              `<tr data-live-resource="${escapeHTML(g.id)}"><td>${escapeHTML(g.name)}</td><td class="mono">${escapeHTML(t(TYPE_LABELS[g.type] || g.type))}</td><td class="mono num">${rate(g.rx)}</td><td class="mono num">${rate(g.tx)}</td></tr>`,
          )
          .join("")}</tbody></table></div>`
      : '<div class="empty">No guests on this host</div>';
    detail =
      '<div style="height:12px"></div>' +
      card(
        `<span class="verbatim" data-i18n-skip>${escapeHTML(focus.name)}</span>`,
        `<div class="card-body">${composition}${local}</div><div class="net-detail"><div><div class="section-label">Uplinks</div>${uplinks}</div><div><div class="section-label">Guests</div>${guestRows}</div></div>`,
        `<span class="mono muted">${rate(focus.rx)} in · ${rate(focus.tx)} out</span> <button class="btn btn-sm" data-net-node="">Close</button>`,
      );
  }

  // A guest that moved nothing is not "busy": a list of zeros ranks nothing.
  const top = (data.topGuests || []).filter((g) => g.rx + g.tx > 0);
  const topRows = top.length
    ? top
        .map(
          (g) =>
            `<tr data-live-resource="${escapeHTML(g.id)}"><td>${escapeHTML(g.name)}</td><td class="mono">${escapeHTML(t(TYPE_LABELS[g.type] || g.type))}</td><td>${escapeHTML((data.nodes || []).find((n) => n.id === g.hostId)?.name || g.hostId)}</td><td class="mono num">${rate(g.rx)}</td><td class="mono num">${rate(g.tx)}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="5"><div class="empty">No guest reports network</div></td></tr>';

  return (
    card(
      "Groups by throughput",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Group</th><th>Type</th><th class="num">Nodes</th><th class="num">RX</th><th class="num">TX</th><th></th></tr></thead><tbody>${groupRows}</tbody></table></div>`,
      state.netGroup ? `<button class="btn btn-sm" data-net-group="">Show all hosts</button>` : "",
    ) +
    '<div style="height:12px"></div>' +
    card(
      groupName ? `<span>Hosts in</span> <span class="verbatim" data-i18n-skip>${escapeHTML(groupName)}</span>` : "Hosts by throughput",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Node</th><th class="num">RX</th><th class="num">TX</th><th></th><th>Busiest NIC</th><th class="num">Fullest link</th><th class="num">Guests</th><th class="num">Host itself</th></tr></thead><tbody>${nodeRows}</tbody></table></div>${nodePage.bar}`,
      `<span class="muted">Uplink traffic: what left or reached each machine</span>`,
    ) +
    detail +
    '<div style="height:12px"></div>' +
    card(
      "Busiest guests",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Guest</th><th>Type</th><th>Host</th><th class="num">RX</th><th class="num">TX</th></tr></thead><tbody>${topRows}</tbody></table></div>`,
    )
  );
}

// What runs on the nodes, with the usage each type actually reports. The
// overview already carries a sample per resource, so this needs no extra call.
function workloadUsage() {
  wantProcesses();
  const metrics = new Map(
    (state.liveOverview?.cells || []).map((cell) => [cell.id, cell]),
  );
  const byId = new Map(state.liveResources.map((r) => [r.id, r]));
  const parent = new Map(
    state.liveRelations
      .filter((relation) => ["hosts", "runs"].includes(relation.type))
      .map((relation) => [relation.targetId, relation.sourceId]),
  );
  // Process relations are left out of the refresh, there being tens of
  // thousands, so a process with none is placed on the node of the agent that
  // reported it.
  const agentNode = new Map(
    state.liveResources
      .filter((r) => r.agentId && ["node", "hypervisor"].includes(r.type))
      .map((r) => [r.agentId, r.id]),
  );
  // Where a workload runs, outermost first: "node › vm" for a container in a
  // guest, "node" for a VM or a process on the host.
  const placement = (resource) => {
    const path = [];
    let id = parent.get(resource.id) || agentNode.get(resource.agentId);
    while (id && path.length < 4 && !path.includes(id)) {
      path.unshift(id);
      id = parent.get(id);
    }
    return path.map((x) => byId.get(x)?.name || x).join(" › ");
  };
  return allResources()
    .filter((resource) => ["vm", "container", "process"].includes(resource.type))
    .map((resource) => {
      const cell = metrics.get(resource.id) || {};
      const attributes = resource.attributes || {};
      return {
        id: resource.id,
        name: resource.name,
        type: resource.type,
        health: cell.health || resource.health || "unknown",
        node: placement(resource) || "—",
        cpu: Number(cell.cpu || 0),
        memory: Number(cell.memory || 0),
        // memoryBytes is what usage is a share of: a guest's assigned memory,
        // a container's limit or else the host's. Only a guest's is its limit.
        memoryBytes: Number(attributes.memoryUsedBytes || 0),
        memoryLimitBytes: Number(
          (resource.type === "vm" ? attributes.memoryBytes : attributes.memoryLimitBytes) || 0,
        ),
        processes: Number(attributes.processes || 0),
        // Guests and containers report bytes read and written since they
        // started, and a network rate; a process reports neither.
        diskRead: Number(attributes.diskReadBytes || 0),
        diskWrite: Number(attributes.diskWriteBytes || 0),
        hasDisk: "diskReadBytes" in attributes || "diskWriteBytes" in attributes,
        network: resource.type !== "process" && metrics.has(resource.id) ? Number(cell.network || 0) : null,
        networkRx: Number(cell.networkRx || 0),
        networkTx: Number(cell.networkTx || 0),
        // A resource with no sample is reported as unmeasured rather than as
        // idle, which is a different statement.
        measured: metrics.has(resource.id) && (cell.cpu > 0 || cell.memory > 0),
      };
    })
    // Busiest first until a header asks for another order.
    .sort((a, b) => b.cpu - a.cpu || b.memory - a.memory);
}

// What each workload column shows and sorts by. An unmeasured workload has no
// CPU or memory figure, so it sorts with the missing values, not as idle.
const WORKLOAD_COLUMNS = [
  { key: "name", label: "Workload", value: (w) => w.name },
  { key: "type", label: "Type", value: (w) => w.type },
  { key: "health", label: "Health", value: (w) => healthRank(w.health) },
  { key: "cpu", label: "CPU", num: true, value: (w) => (w.measured ? w.cpu : null) },
  { key: "memory", label: "Memory", num: true, value: (w) => (w.measured ? w.memory : null) },
  { key: "memoryUsed", label: "Memory used", num: true, value: (w) => w.memoryBytes || null },
  { key: "limit", label: "Limit", num: true, value: (w) => w.memoryLimitBytes || null },
  { key: "disk", label: "Disk I/O", num: true, value: (w) => (w.hasDisk ? w.diskRead + w.diskWrite : null) },
  { key: "network", label: "Throughput (RX+TX)", num: true, value: (w) => w.network },
  { key: "processes", label: "Processes", num: true, value: (w) => w.processes || null },
];

function workloadsSection(workloads, badge) {
  const type = state.workloadType || "all";
  const query = (state.workloadQuery || "").toLowerCase();
  const filtered = workloads.filter(
    (item) =>
      (type === "all" || item.type === type) &&
      (!query || `${escapeHTML(item.name)} ${item.id} ${item.node}`.toLowerCase().includes(query)),
  );
  const count = (key) =>
    key === "all"
      ? workloads.length
      : workloads.filter((item) => item.type === key).length;
  const chip = (key, label) =>
    `<button class="filter-chip ${type === key ? "active" : ""}" data-workload-type="${key}">${label} ${count(key)}</button>`;
  const filterbar = `<div class="filterbar"><input id="workload-filter" placeholder="Filter workloads…" value="${escapeHTML(state.workloadQuery || "")}">${chip("all", "All")}${chip("container", "Container")}${chip("vm", "VM")}${chip("process", "Process")}</div>`;

  const table = sortedTable("utilWorkloads", filtered, WORKLOAD_COLUMNS);
  const page = pagedList(table.rows, "utilWorkloads");
  const rows = filtered.length
    ? page.slice
        .map(
          (item) =>
            `<tr data-live-resource="${escapeHTML(item.id)}"><td><div class="resource"><span class="resource-icon">${escapeHTML(String(item.type).slice(0, 2).toUpperCase())}</span><div>${escapeHTML(item.name)}<div class="muted mono workload-host" title="${escapeHTML(item.node === "—" ? "Where this runs is not known" : `Runs on ${item.node}`)}">${item.node === "—" ? "—" : `↳ ${escapeHTML(item.node)}`}</div></div></div></td><td class="mono">${escapeHTML(item.type)}</td><td class="${healthTone(item.health)}"><i class="dot"></i>${escapeHTML(item.health)}</td>${
              item.measured
                ? `<td class="mono num ${usageTone(item.cpu)}">${item.cpu.toFixed(1)}%</td><td class="mono num ${usageTone(item.memory)}">${item.memory.toFixed(1)}%</td>`
                : `<td class="mono num muted" title="This resource type does not report usage yet">—</td><td class="mono num muted">—</td>`
            }<td class="mono num">${item.memoryBytes ? formatBytes(item.memoryBytes) : "—"}</td><td class="mono num">${item.memoryLimitBytes ? formatBytes(item.memoryLimitBytes) : "No limit"}</td>${
              item.hasDisk
                ? `<td class="mono num" title="${escapeHTML(`Read ${formatBytes(item.diskRead)} · written ${formatBytes(item.diskWrite)} since start`)}">${formatBytes(item.diskRead + item.diskWrite)}</td>`
                : `<td class="mono num muted">—</td>`
            }${
              item.network === null
                ? `<td class="mono num muted">—</td>`
                : `<td class="mono num" title="${escapeHTML(`RX ${formatBytes(item.networkRx)}/s · TX ${formatBytes(item.networkTx)}/s`)}">${formatBytes(item.network)}/s</td>`
            }<td class="mono num">${escapeHTML(item.processes) || "—"}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="10"><div class="empty">No workload matches the current filters</div></td></tr>';

  const unmeasured = workloads.filter((item) => !item.measured).length;
  // A count on its own reads as a failure. Most of these are processes
  // outside the sampled set, which is a deliberate bound rather than
  // something broken, and saying so is the difference between "the tool is
  // not working" and "this is what it measures".
  const note = processesLoading
    ? `<div class="page-sub" style="margin:-4px 0 10px">Loading processes…</div>`
    : unmeasured
    ? `<div class="page-sub" style="margin:-4px 0 10px">${unmeasured} of these are not sampled: only the heaviest processes by CPU and by memory are measured each tick. Containers and VMs are always measured.</div>`
    : "";
  return (
    filterbar +
    note +
    card(
      "Workloads by usage",
      `<div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${rows}</tbody></table></div>${page.bar}`,
      `<span class="muted">${filtered.length} of ${workloads.length}${unmeasured ? ` · ${unmeasured} not sampled` : ""}</span>`,
    )
  );
}

function unmanagedResourcesPage() {
  const data = state.liveResources.filter((r) => !r.agentId);
  return (
    pageHead(
      "Unmanaged resources",
      "Manually catalogued resources without an installed agent",
      `<button class="btn btn-primary" data-action="create-resource">+ Add resource</button>`,
    ) + card("Unmanaged resources", liveResourceTable(data, "unmanaged"))
  );
}

// Infrastructure map: nodes boxed by group, colored by load, expandable to
// their VMs and containers.
// Each map group's last hour, for the small charts in its header. Keyed by
// the group's node ids, so a group that gains or loses a node is asked again;
// an entry older than a minute is refreshed behind the one on screen.
const mapTrends = new Map();
function mapTrend(ids) {
  const key = [...ids].sort().join(",");
  let entry = mapTrends.get(key);
  if (entry && (entry.loading || Date.now() - entry.at < 60000)) return entry.items;
  if (mapTrends.size > 64) mapTrends.clear();
  entry = { at: Date.now(), items: entry?.items || [], loading: true };
  mapTrends.set(key, entry);
  api(`/api/v1/metrics/timeseries?minutes=60&bucketSeconds=60&resourceIds=${encodeURIComponent(key)}`)
    .then((result) => (entry.items = result.items || []))
    .catch(() => {})
    .finally(() => {
      entry.loading = false;
      entry.at = Date.now();
      // Not under a focused field or an open modal: the next refresh draws it.
      const active = document.activeElement;
      if (state.page !== "infra-map" || document.querySelector(".modal")) return;
      if (active && ["INPUT", "TEXTAREA", "SELECT"].includes(active.tagName)) return;
      render();
    });
  return entry.items;
}

// A line small enough to sit beside a number. It is scaled to its own peak, so
// it shows the shape of the last hour rather than its level; the number beside
// it gives the level.
function infraMapPage() {
  const head = pageHead(
    "Infrastructure Map",
    "Whole-infrastructure view grouped by cluster, rack, or label — colored by load",
  );
  const resources = new Map(state.liveResources.map((r) => [r.id, r]));
  const nodes = state.liveResources.filter((r) =>
    ["node", "hypervisor"].includes(r.type),
  );
  if (!nodes.length)
    return (
      head +
      `<div class="card"><div class="${state.apiOnline ? "empty" : "sk sk-chart"}">${state.apiOnline ? "No nodes to map yet — install agents to populate the map" : ""}</div></div>`
    );
  const groupsById = new Map(state.liveGroups.map((g) => [g.id, g]));
  const utilByNode = new Map(
    (state.liveUtilization?.nodes || []).map((n) => [n.id, n]),
  );
  const cells = new Map(
    (state.liveOverview?.cells || []).map((c) => [c.id, c]),
  );
  const outgoing = new Map();
  for (const rel of state.liveRelations) {
    if (!outgoing.has(rel.sourceId)) outgoing.set(rel.sourceId, []);
    outgoing.get(rel.sourceId).push(rel.targetId);
  }
  const membershipsByResource = new Map();
  for (const m of state.liveMemberships) {
    if (!membershipsByResource.has(m.resourceId))
      membershipsByResource.set(m.resourceId, []);
    membershipsByResource.get(m.resourceId).push(m.groupId);
  }

  // Grouping dimension: the distinct group types that actually contain nodes.
  const nodeIds = new Set(nodes.map((n) => n.id));
  const dimTypes = [
    ...new Set(
      state.liveMemberships
        .filter((m) => nodeIds.has(m.resourceId))
        .map((m) => groupsById.get(m.groupId)?.type)
        .filter(Boolean),
    ),
  ];
  const preferred = ["cluster", "rack", "label", "service", "zone"];
  const orderedDims = [
    ...preferred.filter((d) => dimTypes.includes(d)),
    ...dimTypes.filter((d) => !preferred.includes(d)),
  ];
  let dim = state.mapGroupBy;
  if (!orderedDims.includes(dim)) dim = orderedDims[0] || "";

  const tileState = (n) => {
    const u = utilByNode.get(n.id);
    if (u) {
      if (u.state === "saturated") return "saturated";
      if (u.state === "idle") return "idle";
      if (u.cpu >= BUSY_PERCENT || u.memory >= BUSY_PERCENT) return "busy";
      return "normal";
    }
    const health = cells.get(n.id)?.health || n.health;
    return health === "critical"
      ? "saturated"
      : health === "warning"
        ? "busy"
        : "normal";
  };
  const childTone = (k) => {
    const health = cells.get(k.id)?.health || k.health;
    return health === "critical"
      ? "critical"
      : health === "warning"
        ? "warn"
        : "ok";
  };
  const nodeTile = (n) => {
    const u = utilByNode.get(n.id) || {};
    const c = cells.get(n.id) || {};
    const cpu = Number(u.cpu ?? c.cpu ?? 0);
    const mem = Number(u.memory ?? c.memory ?? 0);
    const disk = Number(u.disk ?? c.disk ?? 0);
    const net = Number(u.network ?? c.network ?? 0);
    const rx = Number(u.networkRx ?? c.networkRx ?? 0);
    const tx = Number(u.networkTx ?? c.networkTx ?? 0);
    const kids = (outgoing.get(n.id) || [])
      .map((id) => resources.get(id))
      .filter((k) => k && ["vm", "container"].includes(k.type));
    const open = state.mapExpanded.has(n.id);
    const childChips =
      open && kids.length
        ? `<div class="map-children">${kids
            .map(
              (k) =>
                `<span class="map-chip ${childTone(k)}" data-live-resource="${escapeHTML(k.id)}" title="${escapeHTML(k.name)}"><i class="dot"></i>${k.type === "vm" ? "VM" : "CT"} ${escapeHTML(k.name)}</span>`,
            )
            .join("")}</div>`
        : "";
    return `<div class="map-node ${tileState(n)}"><div class="map-node-head"><span class="map-node-name" data-live-resource="${escapeHTML(n.id)}">${escapeHTML(n.name)}</span>${kids.length ? `<button class="map-expand" data-map-expand="${escapeHTML(n.id)}" aria-expanded="${open}" aria-label="${open ? "Hide guests" : "Show guests"}" title="${open ? "Hide guests" : "Show guests"}">${open ? "−" : "+"}</button>` : ""}</div><div class="map-node-meta"><div class="map-meta-row three"><span class="mono">CPU ${cpu.toFixed(0)}%</span><span class="mono">MEM ${mem.toFixed(0)}%</span><span class="mono">DSK ${disk.toFixed(0)}%</span></div><div class="map-meta-row two"><span class="mono">NET↓ ${formatBytes(rx)}/s</span><span class="mono">NET↑ ${formatBytes(tx)}/s</span></div></div>${guestTags(kids)}${childChips}</div>`;
  };

  // Name/group text filter combined with a load-state filter.
  const groupNamesFor = (n) =>
    (membershipsByResource.get(n.id) || [])
      .map((id) => groupsById.get(id)?.name || "")
      .join(" ");
  const query = (state.mapQuery || "").trim().toLowerCase();
  const load = state.mapLoad || "all";
  const visible = nodes.filter((n) => {
    if (load !== "all" && tileState(n) !== load) return false;
    if (!query) return true;
    return `${escapeHTML(n.name)} ${n.id} ${groupNamesFor(n)}`.toLowerCase().includes(query);
  });
  const loadCount = (key) => nodes.filter((n) => tileState(n) === key).length;

  // Bucket nodes into their group of the selected dimension.
  const buckets = new Map();
  const ungrouped = [];
  for (const n of visible) {
    const gid = (membershipsByResource.get(n.id) || []).find(
      (id) => groupsById.get(id)?.type === dim,
    );
    if (gid) {
      if (!buckets.has(gid)) buckets.set(gid, []);
      buckets.get(gid).push(n);
    } else {
      ungrouped.push(n);
    }
  }
  const groupBox = (name, type, list) => {
    const figures = list.map((n) => utilByNode.get(n.id) || cells.get(n.id) || {});
    // The same figure as the line beside it, which the server computes the
    // same way for these hosts.
    const usage = hostUsage(figures);
    const rate = (key) => figures.reduce((sum, u) => sum + Number(u[key] || 0), 0);
    const trend = mapTrend(list.map((node) => node.id));
    const series = (key) => trend.map((point) => Number(point[key] || 0));
    const pctSpark = (key, label, color) => tinySpark(series(key), color, { label, percent: true });
    const rateSpark = (key, label, color) =>
      tinySpark(series(key), color, { label, format: (v) => `${formatBytes(v)}/s` });
    const stat = `${list.length} hosts · CPU ${usage.cpu.toFixed(0)}%${pctSpark("cpu", "CPU", "#629cf6")} · MEM ${usage.memory.toFixed(0)}%${pctSpark("memory", "MEM", "#9d85f5")} · DSK ${usage.disk.toFixed(0)}%${pctSpark("disk", "DSK", "#f2b84b")} · NET↓ ${formatBytes(rate("networkRx"))}/s${rateSpark("networkRxRate", "NET↓", "#45d49b")} · NET↑ ${formatBytes(rate("networkTx"))}/s${rateSpark("networkTxRate", "NET↑", "#3fb8c9")}`;
    return `<div class="map-group"><div class="map-group-head"><div class="map-group-title"><span class="map-group-name">${escapeHTML(name)}</span>${type ? `<span class="map-type">${escapeHTML(type)}</span>` : ""}</div><div class="map-group-stat muted" title="Lines show the last hour">${stat}</div></div><div class="map-nodes">${list.map(nodeTile).join("")}</div></div>`;
  };
  const boxes = [...buckets.entries()]
    .sort((a, b) => b[1].length - a[1].length)
    .map(([gid, list]) => {
      const g = groupsById.get(gid);
      return groupBox(g?.name || gid, g?.type, list);
    });
  if (ungrouped.length)
    boxes.push(groupBox("Ungrouped", "", ungrouped));

  const loadChip = (key, label) =>
    `<button class="filter-chip ${load === key ? "active" : ""}" data-map-load="${key}">${label}</button>`;
  const selector = `<div class="filterbar"><input id="map-filter" placeholder="Filter nodes and groups…" value="${escapeHTML(state.mapQuery || "")}">${loadChip("all", `All nodes ${nodes.length}`)}${loadChip("saturated", `Saturated ${loadCount("saturated")}`)}${loadChip("busy", `Busy ${loadCount("busy")}`)}${loadChip("idle", `Idle ${loadCount("idle")}`)}${
    orderedDims.length
      ? `<span class="filterbar-spacer"></span>${orderedDims
          .map(
            (d) =>
              `<button class="filter-chip ${d === dim ? "active" : ""}" data-map-group-by="${escapeHTML(d)}">By ${escapeHTML(d)}</button>`,
          )
          .join("")}`
      : ""
  }</div>`;
  const total = (type) => state.liveResources.filter((r) => r.type === type).length;
  const filtered = visible.length !== nodes.length;
  // Nodes and hypervisors apart, as the heatmap counts them.
  const counts = filtered
    ? `${visible.length} of ${nodes.length} hosts`
    : `${total("node")} nodes · ${total("hypervisor")} hypervisors · ${total("vm")} VMs · ${total("container")} containers`;
  const legend = `<div class="map-legend"><span class="mono muted">${counts}</span><span class="map-key"><i class="map-swatch idle"></i>Idle</span><span class="map-key"><i class="map-swatch normal"></i>Normal</span><span class="map-key"><i class="map-swatch busy"></i>Busy</span><span class="map-key"><i class="map-swatch saturated"></i>Saturated</span></div>`;

  return (
    head +
    legend +
    selector +
    (boxes.length
      ? `<div class="map-grid">${boxes.join("")}</div>`
      : `<div class="card"><div class="empty">No node matches this filter</div></div>`)
  );
}

function groupsPage(mode = "all") {
  let data = state.liveGroups.filter(
      (group) => mode === "all" || group.mode === mode,
    ),
    dynamic = mode === "dynamic";
  return (
    pageHead(
      dynamic ? "Dynamic groups" : "Node groups",
      dynamic
        ? "Selector-managed membership based on resource tags"
        : "Manage physical and logical resource groups",
      `<button class="btn" data-action="export">${icon("download")}Export</button>${dynamic ? '<button class="btn" data-action="auto-group">+ Auto-group by label</button>' : ""}<button class="btn btn-primary" data-action="create-group">+ Create group</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Name</th><th>Type</th><th>Mode</th><th>Path</th><th>Members</th><th>Actions</th></tr></thead><tbody>${
      data.length
        ? data
            .map((g) => {
              let count = state.liveMemberships.filter(
                (m) => m.groupId === g.id,
              ).length;
              return `<tr><td><div class="resource"><span class="resource-icon">GR</span>${escapeHTML(g.name)}</div>${
                g.mode === "dynamic"
                  ? `<div class="muted mono">${Object.entries(g.selector || {})
                      .map(([key, value]) => `${escapeHTML(key)}=${escapeHTML(value)}`)
                      .join(", ")}</div>`
                  : ""
              }</td><td>${escapeHTML(g.type)}</td><td><span class="status-pill ${g.mode === "dynamic" ? "warn" : ""}">${escapeHTML(g.mode) || "static"}</span></td><td class="mono muted">${escapeHTML(g.path) || "—"}</td><td class="mono">${count}</td><td><button class="btn btn-sm" data-action="manage-members" data-group-id="${escapeHTML(g.id)}">Members</button> <button class="btn btn-sm" data-action="edit-group" data-group-id="${escapeHTML(g.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-group" data-target-name="${escapeHTML(g.name || "")}" data-group-id="${escapeHTML(g.id)}">Delete</button></td></tr>`;
            })
            .join("")
        : `<tr><td colspan="6"><div class="empty">No groups configured</div></td></tr>`
    }</tbody></table></div></div>`
  );
}

function tagsPage() {
  const index = new Map();
  for (const resource of state.liveResources) {
    for (const [key, value] of Object.entries(resource.tags || {})) {
      const id = `${key}=${value}`;
      if (!index.has(id)) index.set(id, { key, value, resources: [] });
      index.get(id).resources.push(resource);
    }
  }
  const tags = [...index.values()].sort(
    (left, right) =>
      right.resources.length - left.resources.length ||
      `${left.key}=${left.value}`.localeCompare(`${right.key}=${right.value}`),
  );
  return (
    pageHead(
      "Resource tags",
      "Tag index used by dynamic groups, alert selectors, and access scopes",
      `<button class="btn btn-primary" data-action="create-resource">+ Add tagged resource</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Key</th><th>Value</th><th>Resources</th><th>Types</th><th>Action</th></tr></thead><tbody>${tags.length ? tags.map((tag) => `<tr><td class="mono">${escapeHTML(tag.key)}</td><td><span class="scope-badge">${escapeHTML(tag.value)}</span></td><td>${tag.resources.length}</td><td>${escapeHTML([...new Set(tag.resources.map((resource) => resource.type))].join(", "))}</td><td><button class="btn btn-sm" data-tag-query="${escapeHTML(tag.key)}=${escapeHTML(tag.value)}">View resources</button></td></tr>`).join("") : '<tr><td colspan="5"><div class="empty">No resource tags</div></td></tr>'}</tbody></table></div></div>`
  );
}

// What the fleet is running against what it was told to run. Released only
// says the build was offered; an agent installs one where the host turned
// self-update on, so the two numbers can sit apart for hours with nothing
// else saying so.
function rolloutBanner() {
  const rollout = state.liveRollout;
  if (!rollout || !rollout.target) return "";
  const stalled = rollout.stalled || [];
  // A target with no matching build can never be taken, however long the fleet
  // is given. Saying only that nobody has taken it sends the operator to look
  // at the hosts.
  if (rollout.withheld) {
    // Two different faults hold a fleet, and an operator fixes them in
    // different places: a build stamped with the wrong version is republished,
    // while an unsigned one needs the release key the signing step was never
    // given. Naming the wrong one sends them to the wrong place.
    const why = rollout.unsigned
      ? `the published build is not signed, so nothing is being served; publish a signed ${rollout.target} or change the target`
      : `the published build is ${rollout.built}, so nothing is being served; publish ${rollout.target} or change the target`;
    return `<div class="card rollout-banner critical"><div class="rollout-head"><strong>No agent can take ${escapeHTML(rollout.target)}</strong><span class="mono muted">${escapeHTML(why)}</span></div></div>`;
  }
  const tone = stalled.length ? "warn" : rollout.onTarget === rollout.total ? "ok" : "";
  const headline = stalled.length
    ? `${stalled.length} of ${escapeHTML(rollout.total)} agents have not taken ${escapeHTML(rollout.target)}`
    : rollout.onTarget === rollout.total
      ? `Every agent is on ${escapeHTML(rollout.target)}`
      : `${escapeHTML(rollout.onTarget)} of ${escapeHTML(rollout.total)} agents are on ${escapeHTML(rollout.target)}`;
  const names = stalled.length
    ? `<div class="hero-sub mono">${stalled.map(escapeHTML).join(", ")}</div>`
    : "";
  return `<div class="card rollout-banner ${tone}"><div class="rollout-head"><strong>${headline}</strong><span class="mono muted">${escapeHTML(rollout.reason || "")}</span></div>${names}</div>`;
}

// The server measures each node's clock against its own from the samples it
// sends. Past the tolerance its samples are refused or charted at the wrong
// time, so the agent says why its charts stopped.
function agentClockNote(a) {
  if (!a.clockSkewed) return "";
  const offset = Number(a.clockOffsetSeconds) || 0;
  const text = offset > 0 ? `Clock ${formatSpan(offset)} ahead of the server` : `Clock ${formatSpan(-offset)} behind the server`;
  return `<div class="warn" title="Samples more than 5 minutes off the server's clock are refused or charted at the wrong time. Check time sync on this node.">${escapeHTML(text)}</div>`;
}

function fleetPage() {
  let data = state.liveAgents;
  const offline = data.filter((a) => a.status === "offline");
  const pickedOffline = state.agentsPicked.filter((id) => offline.some((a) => a.id === id));
  const invByAgent = new Map(
    state.liveInventories.map((r) => [r.agentId, r.data || {}]),
  );
  // From the overview, which counts every kind: the resource list the console
  // keeps leaves processes out, so counting it said "0 processes".
  const count = (type) => Number(state.liveOverview?.types?.[type]) || 0;
  const inventoryOf = (a) => invByAgent.get(a.id) || {};
  // sortHead escapes its labels, so the box gets a header cell of its own.
  const pickOffline = offline.length ? `<input type="checkbox" data-agent-pick-offline ${offline.every((x) => state.agentsPicked.includes(x.id)) ? "checked" : ""} title="Select every offline agent" aria-label="Select every offline agent">` : "";
  const table = sortedTable("agents", data, [
    { key: "name", label: "Agent", value: (a) => a.hostname },
    { key: "status", label: "Status", value: (a) => a.status },
    { key: "version", label: "Version", value: (a) => a.version },
    { key: "os", label: "Operating system", value: (a) => a.labels?.os || inventoryOf(a).os },
    { key: "cores", label: "Cores", num: true, value: (a) => inventoryOf(a).cpuCount || null },
    { key: "memory", label: "Memory", num: true, value: (a) => inventoryOf(a).memoryBytes || null },
    { key: "capabilities", label: "Capabilities", value: (a) => (a.capabilities || []).join(", ") },
    { key: "seen", label: "Last seen", value: (a) => instant(a.lastSeenAt) },
    { key: "action", label: "Action", className: "col-actions" },
  ]);
  return (
    pageHead(
      "Agents",
      "Connection health, versions, capabilities, and reported hardware",
      `<span class="${state.apiOnline ? "ok" : "critical"}"><i class="dot"></i>API ${state.apiOnline ? "connected" : "offline"}</span><button class="btn" data-action="export-coverage">${icon("download")}Export coverage</button><button class="btn" data-action="export-outages">${icon("download")}Export outages</button><button class="btn btn-primary" data-action="install-agent">Install agent</button><button class="btn" data-action="uninstall-agent">Uninstall agent</button>`,
    ) +
    rolloutBanner() +
    `<div class="grid kpis">${kpi("REGISTERED", data.length || "—", "Connected to Server API")}${kpi("ONLINE", data.filter((a) => a.status === "online").length || "—", "Heartbeat within threshold", "ok")}${kpi("VMs", String(count("vm")), "Discovered guests")}${kpi("CONTAINERS", String(count("container")), "Discovered runtimes")}${kpi("PROCESSES", String(count("process")), "Observed node processes")}</div>${pickedOffline.length ? `<div class="filterbar attach-bar"><span><b class="mono">${pickedOffline.length}</b> <span>offline agents selected</span></span><button class="btn btn-danger" data-action="remove-picked-agents">Remove records</button></div>` : ""}<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th class="pick-col">${pickOffline}</th>${table.head}</tr></thead><tbody>${
      data.length
        ? table.rows
            .map((a) => {
              const inv = invByAgent.get(a.id) || {};
              return `<tr data-live-agent="${escapeHTML(a.id)}"><td class="pick-col">${a.status === "offline" ? `<input type="checkbox" data-agent-pick="${escapeHTML(a.id)}" ${state.agentsPicked.includes(a.id) ? "checked" : ""} aria-label="Select">` : ""}</td><td><div class="resource"><span class="resource-icon">AG</span>${escapeHTML(a.hostname)}</div></td><td class="${a.status === "online" ? "ok" : "unknown"}"><i class="dot"></i>${escapeHTML(a.status)}${agentClockNote(a)}</td><td class="mono">${escapeHTML(a.version)}</td><td>${escapeHTML(a.labels?.os || inv.os || "—")}</td><td class="mono num">${inv.cpuCount ? `${escapeHTML(inv.cpuCount)} cores` : "—"}</td><td class="mono num">${inv.memoryBytes ? formatBytes(inv.memoryBytes) : "—"}</td><td>${escapeHTML((a.capabilities || []).join(", "))}</td><td class="mono muted">${formatDateTime(a.lastSeenAt)}</td><td>${a.status === "offline" ? `<button class="btn btn-sm btn-danger" data-action="delete-agent" data-target-name="${escapeHTML(a.hostname || "")}" data-agent-id="${escapeHTML(a.id)}">Remove record</button>` : "—"}</td></tr>`;
            })
            .join("")
        : `<tr><td colspan="10"><div class="empty">${state.apiOnline ? "No agents registered" : "Server API is unavailable"}</div></td></tr>`
    }</tbody></table></div></div>`
  );
}

function agentInventoryPage() {
  wantInventory(state.selectedAgentId);
  const detail = state.inventoryDetail;
  let report =
      (detail?.agentId === state.selectedAgentId && detail.report) ||
      state.liveInventories.find((x) => x.agentId === state.selectedAgentId),
    agent = state.liveAgents.find((x) => x.id === state.selectedAgentId);
  if (!report)
    return (
      pageHead(
        "Agent inventory",
        "Inventory report unavailable",
        ``,
      ) + `<div class="empty">Waiting for the first inventory report</div>`
    );
  let d = report.data || {};
  // Live usage of this agent's node, for the per-card sub-lines.
  const node = state.liveResources.find((r) => r.agentId === agent?.id);
  const usage =
    (state.liveUtilization?.nodes || []).find((n) => n.id === node?.id) ||
    (state.liveOverview?.cells || []).find((c) => c.id === node?.id);
  const used = (value) =>
    Number.isFinite(Number(value)) ? `${Number(value).toFixed(0)}% in use` : "";
  const platform = [d.os, d.arch].filter(Boolean).join(" · ");
  const agentTab = state.agentTab === "runtime" ? "runtime" : "hardware";
  const agentTabs = `<div class="tabbar">${[
    ["hardware", "Hardware"],
    ["runtime", "Services"],
  ]
    .map(
      ([key, label]) =>
        `<button class="tab ${key === agentTab ? "active" : ""}" data-agent-tab="${key}">${label} <span class="count-badge">${specCount(d, key)}</span></button>`,
    )
    .join("")}</div>`;
  return `<div class="breadcrumb"><button class="link" data-page="fleet">Agents</button> / <span>${escapeHTML(agent?.hostname) || escapeHTML(report.agentId)}</span></div>${pageHead(escapeHTML(agent?.hostname || "Agent inventory"), `${platform ? `${escapeHTML(platform)} · ` : ""}Observed ${formatDateTime(report.observedAt)}`, `${node ? `<button class="btn" data-live-resource="${escapeHTML(node.id)}">Open node</button>` : ""}<button class="btn btn-primary" data-action="create-operation" data-target-id="${escapeHTML(node?.id || "")}">Refresh inventory</button>`)}<div class="grid kpis">${kpi("CPU CORES", escapeHTML(d.cpuCount || 0), used(usage?.cpu) || escapeHTML(d.arch || "—"))}${kpi("MEMORY", formatBytes(d.memoryBytes), used(usage?.memory) || "Installed capacity")}${kpi("DISKS", String((d.disks || []).length), used(usage?.disk) || "Block devices")}${kpi("NETWORK", String((d.interfaces || []).length), "Interfaces")}${kpi("PROCESSES", String((d.processes || []).length), "Running on this host")}</div>${agentTabs}${machineSpecs(d, agentTab)}`;
}

// Inventory sections: hardware is what the machine is, runtime what it runs.
// Each renders as a table so columns line up instead of one joined sentence.
const SPEC_SECTIONS = {
  hardware: [
    {
      title: "Disks",
      columns: ["Device", "Size", "Model"],
      numeric: [1],
      pick: (d) => d.disks || [],
      row: (x) => [x.name, formatBytes(x.sizeBytes), x.model || "—"],
    },
    {
      title: "Network interfaces",
      columns: ["Interface", "Addresses", "MTU"],
      numeric: [2],
      pick: (d) => d.interfaces || [],
      row: (x) => [x.name, (x.addresses || []).join(", ") || "no address", x.mtu],
    },
  ],
  runtime: [
    {
      title: "Services",
      columns: ["Service", "Active", "Sub"],
      pick: (d) => d.services || [],
      row: (x) => [x.name, x.active, x.sub],
    },
  ],
};

const SPEC_ROW_CAP = 50;

// The services tab is a table of its own, so it gets the filtering and paging
// the shared spec card cannot: 160 units truncated to 50 hid the failed ones.
const SERVICE_FILTERS = [
  ["all", "All", () => true],
  // A correction decides this one: a service the operator called stateful is
  // stateful, whatever the agent concluded.
  ["stateful", "Stateful", (x) => (x.operatorStateful || x.statefulCandidate) === "yes"],
  ["failed", "Failed", (x) => x.sub === "failed" || x.state === "failed"],
  ["running", "Running", (x) => x.sub === "running"],
  // Only what is known to be stopped. A container whose runtime said nothing,
  // and a unit the node does not have, are found under All.
  ["inactive", "Inactive", (x) => x.state === "inactive"],
];

function serviceRank(item) {
  // A unit that was here and is gone leads: it is the one fact on this table
  // nobody went looking for.
  if (item.missing) return 0;
  if (item.sub === "failed" || item.state === "failed") return 1;
  if (item.sub === "running") return 2;
  if (item.state === "active") return 3;
  return 4;
}

// The vocabulary a service report speaks. Every signal an agent may send is
// here with the words an operator reads; one the console does not know is
// shown as the agent wrote it.
const SERVICE_SIGNALS = {
  "state-directory": "State directory",
  "logs-directory": "Logs directory",
  "working-directory": "Working directory",
  "writable-path": "Writable path",
  "bind-mount": "Bind mount",
  volume: "Volume",
  "database-data-directory": "Database data directory",
  "configuration-directory": "Configuration directory",
  "unit-file": "Unit file",
};
const signalLabel = (signal) => SERVICE_SIGNALS[signal] || escapeHTML(signal);

// A service confirmed on a node whose report never carried it has no kind, and
// the server does not guess one.
const SERVICE_KINDS = { unit: "Unit", container: "Container" };
const kindLabel = (kind) => (kind ? SERVICE_KINDS[kind] || escapeHTML(kind) : "Unknown kind");

// Why a verdict is unknown. An agent too old to look reads as it does on a
// watched target: the fact is not reported, rather than absent. A service
// whose only data path was dropped for being over-long is unknown too, never
// a "no": a cut list is not an answer, and reading it as one would miss
// exactly the data this feature exists to find. "missing" is left out on
// purpose: the Missing pill beside the name already says it.
const STATEFUL_UNKNOWN = {
  "agent-update": "Not reported by this agent",
  properties: "Unit properties unreadable",
  mounts: "Container mounts unreadable",
  truncated: "Path list truncated",
  "not-described": "No longer described",
};
const statefulUnknown = (reason) => STATEFUL_UNKNOWN[reason] || "Verdict unknown";

// What the agent concluded about this service, in words. An unknown verdict
// says why rather than reading as a "no".
function statefulLabel(x) {
  if (x.statefulCandidate === "yes") return "Holds data";
  if (x.statefulCandidate === "no") return "No data path found";
  return statefulUnknown(x.statefulReason);
}
// A service running a database holds data wherever that data is, and the
// packages start mysqld, mariadbd and redis-server from a config file with no
// path on the command line. The verdict is then "holds data" with no path
// under it, which would read as a contradiction, so the row says what the
// server derived: the paths beside it are not the data, and the operator is
// the one who can say where it is.
const databaseNote = (x) =>
  x.databaseDataUnknown
    ? `<div class="muted"><span>Database data directory not found</span> <span class="mono" data-i18n-skip>${escapeHTML(x.database || "—")}</span></div>`
    : "";

// Why part of this service could not be read, kept visible where the verdict
// is no longer unknown: a database settles the verdict, and what the runtime
// would not say is still a thing an operator wants to know.
const unreadableNote = (x) =>
  x.unreadable && x.statefulCandidate !== "unknown"
    ? `<div class="muted"><span>${statefulUnknown(x.unreadable)}</span></div>`
    : "";

const STATEFUL_TONES = { yes: "warn", no: "muted" };
const statefulTone = (x) => STATEFUL_TONES[x.statefulCandidate] || "unknown";
const OPERATOR_VERDICTS = { yes: "Holds data", no: "No data path found", unknown: "Verdict unknown" };

// What a service's recovery check is to be once something runs it. Nothing
// probes any of these in this phase, so it is recorded intent, not a result.
const HEALTH_CHECKS = {
  none: "No health check",
  "listen-port": "Listening port",
  http: "HTTP request",
  "unit-active": "Unit active",
};

// systemd's own words for what a unit is doing, plus the one a container
// runtime gives when it lists a container without saying: an absence of
// information, not a problem, so it keeps the muted tone.
const SERVICE_STATES = {
  active: "Active",
  failed: "Failed",
  inactive: "Inactive",
  absent: "Absent",
  unknown: "Unknown",
};

// What a node's service report is, in one word from the server. Three
// booleans could express states that must never happen, and the precedence
// between them is the server's decision, not a chain every client
// reimplements and one client gets wrong. Only "ok" is an answer.
const SERVICE_STATUS_NOTES = {
  "not-reported": "Not reported by this agent",
  unreadable: "The agent could not read this node's services",
  stale: "This report is out of date",
};

// Whether a recovery is worth offering for this row. A service that is active
// or running is up, whatever else the node is suffering, and a recovery offered
// against it would be an invitation to restart something that is working.
const recoverable = (x) => x.sub !== "running" && x.state !== "active";

// A service as drawn from a node's last inventory rather than from a service
// report: a name and a state, and no verdict anyone may act on.
const inventoryService = (unit) => ({
  name: unit.name || "",
  kind: unit.kind || "unit",
  state: unit.active || "",
  sub: unit.sub || "",
  statefulCandidate: "",
  statefulReason: "",
  dataPaths: [],
  configPaths: [],
  operatorDataPaths: [],
  operatorStateful: "",
  operatorNote: "",
  confirmed: false,
  missing: false,
});

// Where the services table's rows come from. Only an "ok" report is an answer;
// for every other status the node's last inventory still holds its units, so
// the list is not empty, and why the report is not an answer is said once for
// the whole table. A read that failed or was refused carries no status at all,
// and claims nothing.
//
// An "ok" report describes only the services worth recovering. The oneshot and
// transient units it passes over are still in the inventory, and are listed
// with no verdict, so a failed backup job does not vanish from its node.
function serviceSource(inventory, services) {
  const units = (inventory.services || []).map(inventoryService);
  if (services.status === "ok") {
    const described = new Set(services.items.map((x) => x.name));
    return {
      rows: [...services.items, ...units.filter((x) => !described.has(x.name))],
      reported: true,
      status: "ok",
    };
  }
  return {
    rows: units,
    reported: false,
    status: services.status || "",
  };
}

// A discovered path and the signal that made it a candidate. The path is the
// machine's own text; the signal is a word the console knows.
const pathRows = (paths) =>
  paths
    .map(
      (p) =>
        `<div><span class="mono" data-i18n-skip>${escapeHTML(p.path)}</span> <span class="muted">${signalLabel(p.signal)}</span></div>`,
    )
    .join("");

// The paths an operator wrote in place of the discovered ones; they carry no
// signal, because nothing discovered them.
const operatorPathRows = (paths) =>
  paths.map((p) => `<div><span class="mono" data-i18n-skip>${escapeHTML(p)}</span></div>`).join("");

function serviceNameCell(x) {
  const image =
    x.kind === "container" && (x.image || x.containerId)
      ? `<div class="muted mono" data-i18n-skip>${escapeHTML(x.image || x.containerId)}</div>`
      : "";
  const check =
    x.healthCheck?.type && x.healthCheck.type !== "none"
      ? `<div class="muted"><span>Health check</span> · <span>${HEALTH_CHECKS[x.healthCheck.type] || escapeHTML(x.healthCheck.type)}</span>${x.healthCheck.port ? ` <span class="mono" data-i18n-skip>${escapeHTML(x.healthCheck.port)}</span>` : ""}</div>`
      : "";
  // A unit that stopped being reported is still listed; it disappearing is the
  // very thing an operator planning a recovery has to see.
  const missing = x.missing ? ' <span class="status-pill critical">Missing</span>' : "";
  return `<td><span class="mono" data-i18n-skip>${escapeHTML(x.name || "—")}</span>${missing}${image}${check}</td>`;
}

// The discovered verdict, and the operator's correction under it. The
// correction is labelled as theirs, so it is never read as a discovery.
function statefulCell(x) {
  if (!x.statefulCandidate) return '<td class="muted">—</td>';
  const correction = x.operatorStateful
    ? `<div><span class="status-pill warn">Corrected by operator</span> <span>${OPERATOR_VERDICTS[x.operatorStateful] || escapeHTML(x.operatorStateful)}</span></div>`
    : "";
  const confirmed = x.confirmed
    ? `<div class="muted"><span>Confirmed by</span> <span class="mono" data-i18n-skip>${escapeHTML(x.confirmedBy || "—")}</span> <span class="mono">${formatWhen(x.confirmedAt)}</span></div>`
    : "";
  const note = x.operatorNote
    ? `<div class="muted" data-i18n-skip>${escapeHTML(x.operatorNote)}</div>`
    : "";
  return `<td class="${statefulTone(x)}"><i class="dot"></i><span>${statefulLabel(x)}</span>${databaseNote(x)}${unreadableNote(x)}${correction}${confirmed}${note}</td>`;
}

function servicePathsCell(x) {
  const data = pathRows(x.dataPaths);
  const config = x.configPaths.length
    ? `<div class="muted"><span>Configuration</span></div>${pathRows(x.configPaths)}`
    : "";
  const operator = x.operatorDataPaths.length
    ? `<div class="muted"><span>Operator paths</span></div>${operatorPathRows(x.operatorDataPaths)}`
    : "";
  const all = `${data}${config}${operator}`;
  return `<td>${all || '<span class="muted">—</span>'}</td>`;
}

// The confirm-or-correct dialog. The discovered verdict is shown as read-only
// fact; everything writable below it is the operator's own answer, kept apart
// from the discovery so neither overwrites the other.
function serviceCorrectionFields(x) {
  const discovered = x.dataPaths?.length
    ? pathRows(x.dataPaths)
    : '<span class="muted">—</span>';
  // The port the agent saw this service listening on. Shown because the
  // health check below asks for one, and guessing at something the system
  // already knows is not a question worth asking.
  const listening = x.listenPort
    ? `<div class="muted"><span>Listening on port</span> <span class="mono" data-i18n-skip>${escapeHTML(x.listenPort)}</span></div>`
    : "";
  const option = (value, label, current) =>
    `<option value="${escapeHTML(value)}" ${current === value ? "selected" : ""}>${label}</option>`;
  return (
    `<div class="form-row"><label>SERVICE</label><div class="mono" data-i18n-skip>${escapeHTML(x.name || "")}</div></div>` +
    `<div class="form-row"><label>DISCOVERED</label><div class="${statefulTone(x)}"><i class="dot"></i><span>${statefulLabel(x)}</span></div>${databaseNote(x)}${unreadableNote(x)}${discovered}${listening}</div>` +
    `<div class="form-row"><label>OPERATOR VERDICT</label><select id="service-stateful">${option("", "Keep the discovered verdict", x.operatorStateful || "")}${Object.entries(OPERATOR_VERDICTS)
      .map(([value, label]) => option(value, label, x.operatorStateful || ""))
      .join("")}</select><div class="field-hint">Keeping the discovered verdict also clears a correction already recorded.</div></div>` +
    `<div class="form-row"><label>DATA PATHS</label><input id="service-paths" value="${escapeHTML((x.operatorDataPaths || []).join(", "))}" placeholder="/var/lib/mysql, /var/log/mysql"><div class="field-hint">Comma-separated absolute paths, kept apart from the discovered ones. Leave empty to rely on what was discovered.</div></div>` +
    `<div class="form-row"><label>HEALTH CHECK</label><select id="service-health">${Object.entries(HEALTH_CHECKS)
      .map(([value, label]) => option(value, label, x.healthCheck?.type || "none"))
      .join("")}</select><div class="field-hint">Recorded for a later phase to run. Nothing probes it yet.</div></div>` +
    `<div class="form-row"><label>HEALTH CHECK PORT</label><input id="service-health-port" type="number" min="0" max="65535" value="${escapeHTML(x.healthCheck?.port || x.listenPort || 0)}"></div>` +
    `<div class="form-row"><label>NOTE</label><input id="service-note" value="${escapeHTML(x.operatorNote || "")}" placeholder="Why this verdict"></div>`
  );
}

function servicePayload() {
  // The port field is filled in with the port the agent saw, whatever check is
  // chosen, and the server refuses a port on a check that does not read one.
  const check = $("#service-health").value;
  const readsPort = check === "listen-port" || check === "http";
  return {
    operatorStateful: $("#service-stateful").value,
    operatorDataPaths: $("#service-paths")
      .value.split(",")
      .map((path) => path.trim())
      .filter(Boolean),
    operatorNote: $("#service-note").value,
    healthCheck: {
      type: check,
      port: readsPort ? Number($("#service-health-port").value) || 0 : 0,
    },
  };
}

function servicesSection(inventory, services, resourceID = "") {
  const source = serviceSource(inventory, services);
  const all = [...source.rows].sort(
    (a, b) => serviceRank(a) - serviceRank(b) || String(a.name).localeCompare(String(b.name)),
  );
  const key = SERVICE_FILTERS.some(([k]) => k === state.serviceFilter)
    ? state.serviceFilter
    : "all";
  const query = (state.serviceQuery || "").trim().toLowerCase();
  const match = SERVICE_FILTERS.find(([k]) => k === key)[2];
  const shown = all.filter(
    (x) => match(x) && (!query || String(x.name).toLowerCase().includes(query)),
  );
  const count = (k) => all.filter(SERVICE_FILTERS.find(([n]) => n === k)[2]).length;
  const chip = ([k, label]) =>
    `<button class="filter-chip ${key === k ? "active" : ""}" data-service-filter="${k}">${label} ${count(k)}</button>`;
  const page = pagedList(shown, "services");
  const tone = (x) =>
    x.sub === "failed" || x.state === "failed"
      ? "critical"
      : x.sub === "running"
        ? "ok"
        : "muted";
  const stateCell = (x) =>
    `<td class="${tone(x)}"><i class="dot"></i><span>${SERVICE_STATES[x.state] || escapeHTML(x.state || "—")}</span></td><td class="mono" data-i18n-skip>${escapeHTML(x.sub || "—")}</td>`;
  // Confirming a verdict is a write against a service the server holds, so the
  // button belongs only to a row a service report supplied.
  //
  // A service that is not up is offered a recovery beside it. The button opens
  // the proposal and starts nothing: what is wrong, which procedure fits, and
  // what it would do are all read before anybody asks for any of it. A service
  // that is up has nothing to recover, so it is not offered one.
  const act = (x) =>
    (x.statefulCandidate
      ? `<button class="btn btn-sm" data-action="confirm-service" data-resource-id="${escapeHTML(resourceID)}" data-service-name="${escapeHTML(x.name || "")}" data-target-name="${escapeHTML(x.name || "")}">Confirm or correct</button>`
      : "") +
    (recoverable(x) && resourceID
      ? ` <button class="btn btn-sm" data-action="recover-service" data-resource-id="${escapeHTML(resourceID)}" data-service-name="${escapeHTML(x.name || "")}" data-target-name="${escapeHTML(x.name || "")}">Recover this service</button>`
      : "") || '<span class="muted">—</span>';
  // Without a service report there is no verdict, no path and nothing to
  // confirm, so those columns are left out rather than drawn empty. That is
  // the table the agent inventory page has always shown.
  const row = (x) =>
    source.reported
      ? `<tr>${serviceNameCell(x)}<td>${kindLabel(x.kind)}</td>${stateCell(x)}${statefulCell(x)}${servicePathsCell(x)}<td>${act(x)}</td></tr>`
      : `<tr>${serviceNameCell(x)}${stateCell(x)}</tr>`;
  const columns = source.reported
    ? `<th>Service</th><th>Kind</th><th>State</th><th>Sub</th><th>Stateful candidate</th><th>Candidate paths</th><th>Actions</th>`
    : `<th>Service</th><th>State</th><th>Sub</th>`;
  // A whole report with nothing in it is the only case that may say this node
  // runs nothing. Every other empty table is a filter, a cut list, a runtime
  // that would not answer and left its containers out, or a non-answer.
  const unreadableRuntimes = services.containerRuntimesUnreadable || [];
  const empty =
    source.reported && !services.truncated && !unreadableRuntimes.length && !all.length
      ? "This node runs no service"
      : "No service matches the current filters";
  const rows = shown.length
    ? page.slice.map(row).join("")
    : `<tr><td colspan="${source.reported ? 7 : 3}"><div class="empty">${empty}</div></td></tr>`;
  // One line for the whole table rather than the same words on every row. A
  // report that is not an answer says which kind of non-answer it is; a list
  // the agent cut says so beside the time it was observed, so nobody reads a
  // short table as the whole of what this node runs.
  const observed = services.observedAt
    ? `<span class="muted">Observed ${formatDateTime(services.observedAt)}</span>`
    : "";
  const containers = unreadableRuntimes.length
    ? `<span class="muted"><span>This node's containers could not be read</span> <span class="mono" data-i18n-skip>${unreadableRuntimes.map(escapeHTML).join(", ")}</span></span>`
    : "";
  const note = [
    !source.reported
      ? source.status
        ? `<span class="muted"><span>Service discovery</span> · <span>${SERVICE_STATUS_NOTES[source.status] || escapeHTML(source.status)}</span></span>`
        : ""
      : services.truncated
        ? `<span class="muted">Only part of this node's services is shown</span>${observed ? ` · ${observed}` : ""}`
        : observed,
    containers,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    `<div class="filterbar"><input id="service-filter" placeholder="Filter services…" value="${escapeHTML(state.serviceQuery || "")}">${SERVICE_FILTERS.map(chip).join("")}<span class="result-count">${shown.length} of ${all.length}</span></div>` +
    card(
      "Services",
      `<div class="table-wrap"><table class="table compact"><thead><tr>${columns}</tr></thead><tbody>${rows}</tbody></table></div>${page.bar}`,
      note,
    )
  );
}

function specCard(d, section) {
  const items = section.pick(d);
  const shown = items.slice(0, SPEC_ROW_CAP);
  const align = (i) => (section.numeric?.includes(i) ? ' class="num mono"' : "");
  return card(
    escapeHTML(section.title),
    items.length
      ? `<div class="table-wrap scroll-list"><table class="table compact"><thead><tr>${section.columns.map((c, i) => `<th${align(i)}>${escapeHTML(c)}</th>`).join("")}</tr></thead><tbody data-i18n-skip>${shown
          .map(
            (item) =>
              `<tr>${section.row(item).map((value, i) => `<td${align(i)}>${escapeHTML(String(value ?? "—"))}</td>`).join("")}</tr>`,
          )
          .join("")}</tbody></table></div>${items.length > shown.length ? `<div class="list-foot muted">Showing ${shown.length} of ${items.length}</div>` : ""}`
      : '<div class="empty">Not detected or unavailable</div>',
    items.length ? `<span class="count-badge">${items.length}</span>` : "",
  );
}

function machineSpecs(d, section) {
  const sections = section
    ? SPEC_SECTIONS[section]
    : [...SPEC_SECTIONS.hardware, ...SPEC_SECTIONS.runtime];
  // An agent's own page shows the units in the report being read; a service's
  // verdict belongs to a node, so it is drawn on the node's page.
  if (section === "runtime") return servicesSection(d, {});
  return `<div class="inventory-grid">${sections.map((spec) => specCard(d, spec)).join("")}</div>`;
}

function specCount(d, section) {
  return SPEC_SECTIONS[section].reduce((total, spec) => total + spec.pick(d).length, 0);
}

function rolesPage() {
  let data = state.liveRoles;
  return (
    pageHead(
      "Roles",
      "Manage permissions by operational responsibility",
      `<button class="btn" data-action="test-access">Test access</button><button class="btn btn-primary" data-action="create-role">+ Create role</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Role</th><th>Type</th><th>Permissions</th><th>Usage</th><th>Actions</th></tr></thead><tbody>${data.map((r) => `<tr><td><div class="resource"><span class="resource-icon">RB</span>${escapeHTML(r.name)}</div></td><td>${r.system ? "System" : "Custom"}</td><td>${r.permissions.map((p) => `<span class="tag">${escapeHTML(p.resource)}:${escapeHTML(p.action)}</span>`).join(" ")}</td><td class="mono">${state.liveBindings.filter((b) => b.roleId === r.id).length} bindings</td><td><button class="btn btn-sm" data-action="edit-role" data-role-id="${escapeHTML(r.id)}">${r.system ? "View" : "Edit"}</button>${r.system ? "" : ` <button class="btn btn-sm btn-danger" data-action="delete-role" data-target-name="${escapeHTML(r.name || "")}" data-role-id="${escapeHTML(r.id)}">Delete</button>`}</td></tr>`).join("")}</tbody></table></div></div>`
  );
}

function scopesPage() {
  let data = state.liveScopes;
  return (
    pageHead(
      "Access scopes",
      "Manage hierarchical resource access boundaries",
      `<button class="btn btn-primary" data-action="create-scope">+ Create scope</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Scope</th><th>Hierarchy paths</th><th>Tag selector</th><th>Usage</th><th>Actions</th></tr></thead><tbody>${data
      .map(
        (s) =>
          `<tr><td><div class="resource"><span class="resource-icon">SC</span>${escapeHTML(s.name)}</div></td><td>${(s.paths || []).map((p) => `<span class="scope-badge">${escapeHTML(p)}</span>`).join(" ") || "—"}</td><td>${
            Object.entries(s.tags || {})
              .map(([k, v]) => `${escapeHTML(k)}=${escapeHTML(v)}`)
              .join(", ") || "—"
          }</td><td class="mono">${state.liveBindings.filter((b) => b.scopeId === s.id).length} bindings</td><td><button class="btn btn-sm" data-action="edit-scope" data-scope-id="${escapeHTML(s.id)}">${s.system ? "View" : "Edit"}</button>${s.system ? "" : ` <button class="btn btn-sm btn-danger" data-action="delete-scope" data-target-name="${escapeHTML(s.name || "")}" data-scope-id="${escapeHTML(s.id)}">Delete</button>`}</td></tr>`,
      )
      .join("")}</tbody></table></div></div>`
  );
}

function bindingsPage() {
  let roles = new Map(state.liveRoles.map((x) => [x.id, x.name])),
    scopes = new Map(state.liveScopes.map((x) => [x.id, x.name])),
    users = new Set(state.liveUsers.map((x) => x.username));
  return (
    pageHead(
      "Role bindings",
      "Assign roles to users and teams within hierarchy scopes",
      `<button class="btn btn-primary" data-action="create-binding">+ Create binding</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Subject</th><th>Role</th><th>Scope</th><th>Expires</th><th>Created</th><th>Actions</th></tr></thead><tbody>${state.liveBindings.length ? state.liveBindings.map((b) => `<tr><td><div class="resource"><span class="resource-icon">ID</span>${users.has(b.subjectId) ? `<button class="link" data-open-user="${escapeHTML(b.subjectId)}">${escapeHTML(b.subjectId)}</button>` : escapeHTML(b.subjectId)}</div></td><td>${escapeHTML(roles.get(b.roleId) || b.roleId)}</td><td><span class="scope-badge">${escapeHTML(scopes.get(b.scopeId) || b.scopeId)}</span></td><td class="mono muted">${b.expiresAt ? formatDateTime(b.expiresAt) : "Never"}</td><td class="mono muted">${formatDate(b.createdAt)}</td><td><button class="btn btn-sm" data-action="edit-binding" data-binding-id="${escapeHTML(b.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-binding" data-target-name="${escapeHTML(b.subjectId || "")}" data-binding-id="${escapeHTML(b.id)}">Delete</button></td></tr>`).join("") : `<tr><td colspan="6"><div class="empty">No role bindings</div></td></tr>`}</tbody></table></div></div>`
  );
}

function operationsPage() {
  const all = state.liveOperations;
  const query = (state.opQuery || "").trim().toLowerCase();
  const status = state.opStatus || "all";
  const data = all.filter((o) => {
    if (status === "all" ? false : o.status !== status) return false;
    if (!query) return true;
    return `${o.type} ${o.targetIds.join(" ")} ${o.requestedBy} ${o.reason || ""}`
      .toLowerCase()
      .includes(query);
  });
  const count = (key) => all.filter((o) => o.status === key).length;
  const tile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${status === key ? "active" : ""}" data-op-status="${key}">${kpi(label, value, sub, tone)}</button>`;
  const table = sortedTable("operations", data, [
    { key: "task", label: "Task", value: (o) => o.type },
    { key: "status", label: "Status", value: (o) => statusText(o.status) },
    { key: "target", label: "Target", value: (o) => o.targetIds.join(", ") },
    { key: "requester", label: "Requested by", value: (o) => o.requestedBy },
    { key: "updated", label: "Updated", value: (o) => instant(o.updatedAt) },
    { key: "actions", label: "Actions" },
  ]);
  const { slice, bar } = pagedList(table.rows, "operations");
  return (
    pageHead(
      "Task history",
      "Approved operations executed through managed agents",
      `<button class="btn" data-action="refresh-data">Refresh</button><button class="btn" data-action="create-batch">+ New batch…</button><button class="btn btn-primary" data-action="create-operation">+ Run diagnostic</button>`,
    ) +
    batchCards() +
    `<div class="grid kpis">${tile("all", "ALL TASKS", String(all.length), "Every request", count("failed") ? "" : "calm")}${tile("running", "RUNNING", String(count("running")), "Executing now", "info")}${tile("awaiting_approval", "AWAITING APPROVAL", String(count("awaiting_approval")), "Blocked on review", "warn")}${tile("failed", "FAILED", String(count("failed")), "Needs attention", count("failed") ? "critical" : "calm")}</div><div class="filterbar"><input id="op-filter" placeholder="Filter by task, target, requester, or reason…" value="${escapeHTML(state.opQuery || "")}">${status === "all" && !query ? "" : `<span class="mono muted">${data.length} of ${all.length}</span>`}</div><div class="card"><div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${data.length ? slice.map((o) => `<tr data-action="view-operation" data-operation-id="${escapeHTML(o.id)}"><td><div class="resource"><span class="resource-icon">OP</span><div>${escapeHTML(o.type)}<div class="muted line-clip">${escapeHTML(o.reason || o.id)}</div></div></div></td><td class="${statusTone(o.status)}"><i class="dot"></i>${escapeHTML(statusText(o.status))}</td><td>${o.targetIds.map((id) => `<button class="link mono" data-live-resource="${escapeHTML(id)}">${escapeHTML(id)}</button>`).join(", ")}</td><td>${escapeHTML(o.requestedBy)}</td><td class="mono muted">${formatWhen(o.updatedAt)}</td><td>${o.status === "awaiting_approval" ? `<button class="btn btn-sm btn-primary" data-action="approve-operation" data-operation-id="${escapeHTML(o.id)}">Approve</button>` : `<button class="btn btn-sm" data-action="view-operation" data-operation-id="${escapeHTML(o.id)}">View</button>`}</td></tr>`).join("") : `<tr><td colspan="6"><div class="empty">${all.length ? "No task matches this filter" : "No operations requested"}</div></td></tr>`}</tbody></table></div>${bar}</div>`
  );
}

const BATCH_TONES = {
  running: "info",
  awaiting_approval: "warn",
  succeeded: "ok",
  partial: "warn",
  halted: "critical",
  aborted: "unknown",
};

// Batches still running, or finished in the last day: the ones an operator is
// watching. Older ones stay in the operation list, one row per host.
function batchCards() {
  const recent = state.liveBatches.filter(
    (b) => !b.finishedAt || Date.now() - Date.parse(b.finishedAt) < 86400000,
  );
  if (!recent.length) return "";
  const names = new Map(state.liveResources.map((r) => [r.id, r.name]));
  return recent
    .map((b) => {
      const p = batchProgress(b);
      const failures = (b.targets || []).filter((x) => x.status === "failed");
      const actions = `${b.status === "awaiting_approval" ? `<button class="btn btn-sm btn-primary" data-action="approve-batch" data-batch-id="${escapeHTML(b.id)}">Approve</button>` : ""}${!b.finishedAt && ["running", "awaiting_approval"].includes(b.status) ? `<button class="btn btn-sm btn-danger" data-action="abort-batch" data-batch-id="${escapeHTML(b.id)}" data-target-name="${escapeHTML(b.reason || b.id)}">Abort</button>` : ""}`;
      const failureRows = failures.length
        ? `<div class="table-wrap"><table class="table"><thead><tr><th>Failed host</th><th>Error</th></tr></thead><tbody>${failures
            .slice(0, 10)
            .map((x) => `<tr><td>${escapeHTML(names.get(x.resourceId) || x.resourceId)}</td><td class="mono muted">${escapeHTML(x.error || "—")}</td></tr>`)
            .join("")}</tbody></table></div>${failures.length > 10 ? `<div class="muted">${escapeHTML(`+ ${failures.length - 10} more`)}</div>` : ""}`
        : "";
      return card(
        `${escapeHTML(b.type)} · ${escapeHTML(b.reason || "")}`,
        `<div class="card-body"><div class="batch-meta"><span class="status-pill ${BATCH_TONES[b.status] || ""}">${escapeHTML(b.status)}</span> <span class="mono muted">${escapeHTML(`${b.batchSize} at a time · stop after ${b.maxFailures} failures · by ${b.requestedBy}`)}</span></div><div class="batch-bar" title="${p.percent}%"><span class="ok" style="width:${(p.succeeded / Math.max(1, p.total)) * 100}%"></span><span class="critical" style="width:${(p.failed / Math.max(1, p.total)) * 100}%"></span><span class="info" style="width:${(p.inFlight / Math.max(1, p.total)) * 100}%"></span></div><div class="mono muted">${escapeHTML(`${p.succeeded} succeeded · ${p.failed} failed · ${p.inFlight} dispatched · ${p.queued} queued · ${p.canceled} canceled · ${p.total} hosts`)}</div>${failureRows}</div>`,
        actions,
      );
    })
    .join("");
}

// The nodes a batch form currently names: a group's agent-managed members,
// or every connected node, optionally only those reporting now.
function batchTargets() {
  const group = $("#batch-group")?.value || "";
  const onlineOnly = $("#batch-online")?.checked ?? true;
  const members = group
    ? new Set(state.liveMemberships.filter((m) => m.groupId === group).map((m) => m.resourceId))
    : null;
  return state.liveAgents
    .filter((agent) => agent.nodeId && (!onlineOnly || agent.status === "online"))
    .map((agent) => agent.nodeId)
    .filter((id) => !members || members.has(id))
    .slice(0, 500);
}

function incidentsPage() {
  const all = state.liveIncidents;
  const filter = state.incidentFilter || "all";
  const imatch = {
    active: (x) => x.status !== "resolved",
    investigating: (x) => x.status === "investigating",
    mitigating: (x) => x.status === "mitigating",
    resolved: (x) => x.status === "resolved",
  };
  const data = filter === "all" ? all : all.filter(imatch[filter] || (() => true));
  const icount = (key) => all.filter(imatch[key]).length;
  const itile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${filter === key ? "active" : ""}" data-incident-filter="${key}">${kpi(label, value, sub, tone)}</button>`;
  const table = sortedTable("incidents", data, [
    { key: "title", label: "Incident", value: (i) => i.title },
    { key: "severity", label: "Severity", value: (i) => severityRank(i.severity) },
    { key: "status", label: "Status", value: (i) => i.status },
    { key: "commander", label: "Commander", value: (i) => i.commander },
    { key: "resources", label: "Resources", num: true, value: (i) => (i.resourceIds || []).length },
    { key: "updated", label: "Updated", value: (i) => instant(i.updatedAt) },
  ]);
  return (
    pageHead(
      "Incidents",
      "Coordinate response and document infrastructure incidents",
      `<button class="btn btn-primary" data-action="create-incident">+ Declare incident</button>`,
    ) +
    `<div class="grid kpis">${itile("active", "ACTIVE", String(icount("active")), "Declared incidents", icount("active") ? "critical" : "calm")}${itile("investigating", "INVESTIGATING", String(icount("investigating")), "Under investigation", icount("investigating") ? "warn" : "calm")}${itile("mitigating", "MITIGATING", String(icount("mitigating")), "Actions in progress", "info")}${itile("resolved", "RESOLVED", String(icount("resolved")), "Closed incidents", "ok")}</div><div class="card"><div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${data.length ? table.rows.map((i) => `<tr data-incident="${escapeHTML(i.id)}"><td><div class="resource"><span class="resource-icon">IN</span><div>${escapeHTML(i.title)}<div class="mono muted">${escapeHTML(i.id)}</div></div></div></td>${severityCell(i.severity)}<td><span class="status-pill ${i.status === "resolved" ? "ok" : "warn"}">${escapeHTML(i.status)}</span></td><td>${escapeHTML(i.commander || "Unassigned")}</td><td class="num">${(i.resourceIds || []).length}</td><td class="mono muted">${formatWhen(i.updatedAt)}</td></tr>`).join("") : `<tr><td colspan="6"><div class="empty">${all.length ? "No incident matches this filter" : "No active incidents"}</div></td></tr>`}</tbody></table></div></div>`
  );
}

function incidentDetailPage() {
  let incident = state.liveIncidents.find(
    (x) => x.id === state.selectedIncidentId,
  );
  if (!incident) {
    state.selectedIncidentId = null;
    return incidentsPage();
  }
  const resourcesById = new Map(state.liveResources.map((r) => [r.id, r]));
  const cells = new Map(
    (state.liveOverview?.cells || []).map((c) => [c.id, c]),
  );
  const affected = incident.resourceIds || [];
  // Alerts linked to this incident at declaration.
  const linkedAlerts = (incident.alertIds || [])
    .map((id) => state.liveAlerts.find((a) => a.id === id))
    .filter(Boolean);
  const pct = (m, key) => (m[key] != null ? Number(m[key]).toFixed(1) + "%" : "—");
  const affectedRows = affected.length
    ? affected
        .map((id) => {
          const r = resourcesById.get(id),
            m = cells.get(id) || {},
            health = m.health || r?.health || "unknown";
          return `<tr data-live-resource="${escapeHTML(id)}"><td><div class="resource"><span class="resource-icon">${escapeHTML((r?.type || "rl").slice(0, 2).toUpperCase())}</span><div>${escapeHTML(r?.name || id)}<div class="muted mono">${escapeHTML(r?.type || id)}</div></div></div></td><td class="${healthTone(health)}"><i class="dot"></i>${escapeHTML(health)}</td><td class="mono num">${pct(m, "cpu")}</td><td class="mono num">${pct(m, "memory")}</td><td class="mono num">${pct(m, "disk")}</td></tr>`;
        })
        .join("")
    : '<tr><td colspan="5"><div class="empty">No resource linked to this incident</div></td></tr>';
  return `<div class="breadcrumb"><button class="link" data-page="incidents">Incidents</button> / <span>${escapeHTML(incident.id)}</span></div>${pageHead(escapeHTML(incident.title), escapeHTML(incident.description || "Infrastructure incident"), `<button class="btn" data-action="add-incident-note">+ Note</button><button class="btn" data-action="edit-incident">Edit</button><button class="btn btn-primary" data-action="change-incident-status">Change status</button><button class="btn btn-danger" data-action="delete-incident" data-target-name="${escapeHTML(incident.title || "")}">Delete</button>`, true)}${card(
    "Affected resources",
    `<div class="table-wrap"><table class="table"><thead><tr><th>Resource</th><th>Health</th><th class="num">CPU</th><th class="num">Memory</th><th class="num">Disk</th></tr></thead><tbody>${affectedRows}</tbody></table></div>`,
    `<span class="muted">Click a row to inspect</span>`,
  )}<div style="height:12px"></div><div class="detail-layout"><div>${card("Incident timeline", `<div class="card-body">${incidentTimelineBody(incident)}</div>`)}</div><div>${card("Incident details", `<div class="spec-grid"><div class="spec"><label>Status</label><span class="warn">${escapeHTML(incident.status)}</span></div><div class="spec"><label>Severity</label><span class="critical">${escapeHTML(incident.severity)}</span></div><div class="spec"><label>Commander</label><span>${escapeHTML(incident.commander) || "Unassigned"}</span></div><div class="spec"><label>Resources</label><span>${affected.length}</span></div></div>`)}<div style="height:12px"></div>${card("Linked alerts", `<div class="card-body">${
    linkedAlerts.length
      ? linkedAlerts
          .map(
            (alert) =>
              `<div class="relation-node"><span class="resource-icon">AL</span><div>${escapeHTML(alert.name)}<div class="muted">${escapeHTML(summaryLabel(alert.summary))} · ${formatWhen(alert.updatedAt)}</div></div><span class="status-pill ${alert.severity === "critical" ? "critical" : "warn"}" style="margin-left:auto">${escapeHTML(alert.status)}</span></div>`,
          )
          .join("")
      : '<div class="empty">No alert was linked to this incident</div>'
  }</div>`, linkedAlerts.length ? `<span class="count-badge">${linkedAlerts.length}</span>` : "")}</div></div>`;
}

// How the rule form, the rules table and the preview speak of each kind of
// target a rule can watch on a node.
const WATCH_TEXT = {
  service: {
    option: "Service state",
    field: "SERVICE UNITS",
    hint: "Fires when any of these systemd units is failed, stopped, restarting, or missing on a node. Each unit raises its own alert.",
    known: () => state.reportedServices,
    verb: "is not active",
  },
  process: {
    option: "Process running",
    field: "PROCESSES",
    hint: "A process name, such as mysqld, or a command-line pattern between slashes, such as /java .*cloudstack/. Fires when no running process matches on a node. Each process raises its own alert.",
    known: () => state.reportedProcesses,
    verb: "is not running",
  },
  port: {
    option: "Port listening",
    field: "PORTS",
    hint: "A protocol and port, such as tcp/3306 or udp/53, or one address, such as tcp/10.0.0.5:443. Fires when nothing listens there on a node. A socket on 0.0.0.0 or :: counts for every address.",
    known: () => state.reportedPorts,
    verb: "is not listening",
  },
  mount: {
    option: "Mount present",
    field: "MOUNT PATHS",
    hint: "An absolute path, such as /var/lib/mysql. Fires when nothing is mounted there on a node.",
    known: () => state.reportedMounts,
    verb: "is not mounted",
  },
  sysctl: {
    option: "Kernel parameter",
    field: "KERNEL PARAMETERS",
    hint: "A key and the value it must hold, such as vm.swappiness=10 or net.ipv4.tcp_rmem=4096 131072 6291456. Fires when a node holds another value or lacks the key. Words are compared one by one and integers by value. Wildcards, kernel.random, keys naming a secret and keys ending in _key are refused.",
    known: () => [],
    verb: "does not hold its expected value",
  },
};

// A watched target's state as the node's watch list shows it.
const WATCH_STATES = {
  present: "Present",
  absent: "Absent",
  active: "Active",
  failed: "Failed",
  inactive: "Inactive",
  unreadable: "Unreadable",
  match: "Matches",
  mismatch: "Mismatch",
};

// Why the agent did not send a target the server asked it to collect.
const WATCH_UNKNOWN = {
  "agent-update": "Agent update needed",
  "config-pending": "Waiting for the agent to apply its config",
  "config-rejected": "The agent refused its config",
};

// A node's watch list: each target its rules watch and what its latest
// inventory shows of it. A metric rule is listed only when the agent cannot
// read the mount its reading is for.
function watchesCard(watches) {
  const watchState = (w) =>
    w.state === "unknown"
      ? ["unknown", WATCH_UNKNOWN[w.reason] || "Not reported by this agent"]
      : w.state === "unreadable"
        ? ["unknown", WATCH_STATES.unreadable]
        : w.kind === "sysctl" && w.state === "absent"
          ? [w.firing ? "critical" : "warn", "Not in this kernel"]
          : [w.healthy ? "ok" : w.firing ? "critical" : "warn", WATCH_STATES[w.state] || escapeHTML(w.state)];
  const ruleKind = (w) =>
    w.kind === "metric" ? `<span class="mono" data-i18n-skip>${escapeHTML(w.metric)}</span>` : WATCH_TEXT[w.kind]?.option || escapeHTML(w.kind);
  return card(
    "Watched targets",
    `<div class="table-wrap"><table class="table"><thead><tr><th>Target</th><th>Rule</th><th>State</th><th>Since</th></tr></thead><tbody>${
      watches.items.length
        ? watches.items
            .map((w) => {
              const [tone, label] = watchState(w);
              const refusal = w.reason === "config-rejected" ? `<div class="muted mono" data-i18n-skip>${escapeHTML(w.summary)}</div>` : "";
              const values =
                w.kind === "sysctl" && w.expected
                  ? `<div class="muted"><span>Expected</span> <span class="mono" data-i18n-skip>${escapeHTML(w.expected)}</span> · <span>Actual</span> <span class="mono" data-i18n-skip>${escapeHTML(w.actual || "—")}</span></div>`
                  : "";
              return `<tr><td><span class="mono" data-i18n-skip>${escapeHTML(w.target || "—")}</span>${values}</td><td>${escapeHTML(w.ruleName)}<div class="muted">${ruleKind(w)}</div></td><td class="${tone}"><i class="dot"></i><span>${label}</span>${refusal}${w.firing ? ' <span class="status-pill critical">firing</span>' : ""}</td><td class="mono muted">${w.since ? formatWhen(w.since) : "—"}</td></tr>`;
            })
            .join("")
        : `<tr><td colspan="4"><div class="empty">No service, process, port, mount, or kernel parameter rule applies to this node</div></td></tr>`
    }</tbody></table></div>`,
    watches.observedAt ? `<span class="muted">Observed ${formatDateTime(watches.observedAt)}</span>` : "",
  );
}

// What a rule watches, as the rules table reads it.
function ruleCondition(rule) {
  if (rule.kind === "vm-state") {
    return `<span title="${escapeHTML(`Fires when a VM is crashed, or shut off or paused by a host fault, for ${rule.duration}`)}">VM stopped by its host</span>`;
  }
  const watch = WATCH_TEXT[rule.kind];
  if (watch) {
    const targets = watchTargetLabels(rule).join(", ");
    return `<span title="${escapeHTML(`Fires when any of ${targets} ${watch.verb} for ${rule.duration}`)}"><span>${escapeHTML(watch.option)}</span> <span class="mono" data-i18n-skip>${escapeHTML(targets)}</span></span>`;
  }
  if (rule.operator === "increased") {
    return `<span title="${escapeHTML(risesSentence(rule.metric, thresholdLabel(rule), rule.duration))}"><span>${escapeHTML(metricLabel(rule.metric))}</span> <span class="mono">Δ &gt; ${escapeHTML(thresholdLabel(rule))}</span></span>`;
  }
  return `<span title="${escapeHTML(`Fires when ${metricLabel(rule.metric)} stays ${rule.operator} ${thresholdLabel(rule)} for ${rule.duration}`)}"><span>${escapeHTML(metricLabel(rule.metric))}</span> <span class="mono">${escapeHTML(rule.operator)} ${escapeHTML(thresholdLabel(rule))}</span></span>`;
}

// An "increased" rule read back: how far a counter rose between two samples.
const risesSentence = (metric, threshold, duration) =>
  `Fires when ${metricLabel(metric)} rose by more than ${threshold} since the previous sample, for ${duration}`;

function alertRulesPage() {
  let data = state.liveAlertRules,
    silences = state.liveAlertSilences,
    now = Date.now();
  const table = sortedTable("alertRules", data, [
    { key: "name", label: "Rule", value: (r) => r.name },
    // Sorted by the text the cell shows, so every kind of rule sorts by what it reads as.
    { key: "condition", label: "Condition", value: (r) => ruleCondition(r).replace(/<[^>]*>/g, "") },
    { key: "duration", label: "Duration", value: (r) => durationSeconds(r.duration) },
    { key: "severity", label: "Severity", value: (r) => severityRank(r.severity) },
    { key: "scope", label: "Scope", value: (r) => r.scopePath || "*" },
    { key: "status", label: "Status", value: (r) => (r.enabled ? 0 : 1) },
    { key: "actions", label: "Actions" },
  ]);
  return (
    pageHead(
      "Alert rules",
      "Manage metric thresholds, watched targets, duration, severity, and hierarchy scope",
      `<button class="btn" data-action="export-rule-changes">${icon("download")}Export rule changes</button><button class="btn" data-action="export-alert-config">${icon("download")}Export config</button><button class="btn" data-action="import-alert-config">Import config</button><button class="btn" data-action="silence">+ Silence window</button><button class="btn btn-primary" data-action="create-alert-rule">+ New rule</button>`,
    ) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${data.length ? table.rows.map((r) => `<tr><td><div class="resource"><span class="resource-icon">AR</span>${escapeHTML(r.name)}</div></td><td>${ruleCondition(r)}</td><td class="mono">${escapeHTML(r.duration)}</td>${severityCell(r.severity)}<td><span class="scope-badge">${escapeHTML(r.scopePath || "*")}</span>${Object.entries(r.selector || {}).map(([k, v]) => `<span class="scope-badge">${escapeHTML(`${k}=${v}`)}</span>`).join("")}</td><td class="${r.enabled ? "ok" : "unknown"}"><i class="dot"></i>${r.enabled ? "Enabled" : "Disabled"}</td><td><button class="btn btn-sm" data-action="alert-rule-history" data-rule-id="${escapeHTML(r.id)}">History</button> <button class="btn btn-sm" data-action="edit-alert-rule" data-rule-id="${escapeHTML(r.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-alert-rule" data-target-name="${escapeHTML(r.name || "")}" data-rule-id="${escapeHTML(r.id)}">Delete</button></td></tr>`).join("") : `<tr><td colspan="7"><div class="empty">No alert rules configured</div></td></tr>`}</tbody></table></div></div><div style="height:12px"></div>${card("Silence windows", `<div class="table-wrap"><table class="table"><thead><tr><th>Name</th><th>Reason</th><th>Scope</th><th>Selector</th><th>Window</th><th>Status</th><th>Actions</th></tr></thead><tbody>${silences.length ? silences.map((s) => `<tr><td>${escapeHTML(s.name)}</td><td class="prose">${s.reason ? `<span data-i18n-skip>${escapeHTML(s.reason)}</span>` : '<span class="muted">—</span>'}${s.noticeId ? `<div class="muted"><span>Notice no.</span> <span class="mono" data-i18n-skip>${escapeHTML(s.noticeId)}</span></div>` : ""}</td><td class="mono">${escapeHTML(s.scopePath || "*")}${(s.resourceIds || []).length ? `<div class="muted" title="${escapeHTML(s.resourceIds.map(resourceName).join(", "))}">${escapeHTML(silenceTargetLabel(s.resourceIds))}</div>` : ""}</td><td class="mono">${escapeHTML(Object.entries(s.selector || {}).map(([k, v]) => `${k}=${v}`).join(", ") || "*")}</td><td>${formatDateTime(s.startsAt)}<br><span class="muted">to ${formatDateTime(s.endsAt)}</span></td><td><span class="status-pill ${now >= Date.parse(s.startsAt) && now < Date.parse(s.endsAt) ? "ok" : "unknown"}">${now < Date.parse(s.startsAt) ? "Scheduled" : now < Date.parse(s.endsAt) ? "Active" : "Expired"}</span></td><td><button class="btn btn-sm" data-action="silence-alerts" data-silence-id="${escapeHTML(s.id)}">Alerts</button> <button class="btn btn-sm" data-action="edit-alert-silence" data-silence-id="${escapeHTML(s.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-alert-silence" data-target-name="${escapeHTML(s.name || "")}" data-silence-id="${escapeHTML(s.id)}">Delete</button></td></tr>`).join("") : '<tr><td colspan="7"><div class="empty">No silence windows</div></td></tr>'}</tbody></table></div>`)}`
  );
}

function notificationRoutingPage() {
  let channels = new Map(state.liveNotificationChannels.map((item) => [item.id, item.name]));
  const del = pagedList(state.liveNotificationDeliveries, "deliveries");
  return pageHead("Alert delivery", "Inhibition policies, webhook routes, and delivery status", `<button class="btn" data-action="create-inhibition">+ Inhibition</button><button class="btn" data-action="create-channel">+ Channel</button><button class="btn btn-primary" data-action="create-route">+ Route</button>`) +
    `<div class="card"><div class="card-head"><div class="card-title">Inhibition policies</div></div><div class="table-wrap"><table class="table"><thead><tr><th>Name</th><th>Source</th><th>Target</th><th>Scope</th><th>Equal labels</th><th>Actions</th></tr></thead><tbody>${state.liveAlertInhibitions.length ? state.liveAlertInhibitions.map((item) => `<tr><td>${escapeHTML(item.name)}</td><td class="critical">${escapeHTML(item.sourceSeverity)}</td><td class="warn">${escapeHTML(item.targetSeverity)}</td><td class="mono">${escapeHTML(item.scopePath || "*")}</td><td class="mono">${escapeHTML((item.equalLabels || []).join(", ") || "same resource")}</td><td><button class="btn btn-sm" data-action="edit-inhibition" data-id="${escapeHTML(item.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-inhibition" data-target-name="${escapeHTML(item.name || "")}" data-id="${escapeHTML(item.id)}">Delete</button></td></tr>`).join("") : '<tr><td colspan="6"><div class="empty">No inhibition policies</div></td></tr>'}</tbody></table></div></div><div style="height:12px"></div>` +
    `<div class="detail-layout"><div class="card"><div class="card-head"><div class="card-title">Webhook channels</div></div><div class="card-body">${state.liveNotificationChannels.length ? state.liveNotificationChannels.map((item) => `<div class="relation-node"><span class="resource-icon">WH</span><div><b>${escapeHTML(item.name)}</b><div class="mono muted">${escapeHTML(item.url)}</div></div><button class="btn btn-sm" style="margin-left:auto" data-action="edit-channel" data-id="${escapeHTML(item.id)}">Edit</button><button class="btn btn-sm btn-danger" data-action="delete-channel" data-target-name="${escapeHTML(item.name || "")}" data-id="${escapeHTML(item.id)}">Delete</button></div>`).join("") : '<div class="empty">No channels</div>'}</div></div><div class="card"><div class="card-head"><div class="card-title">Routes</div></div><div class="card-body">${state.liveNotificationRoutes.length ? state.liveNotificationRoutes.map((item) => `<div class="relation-node"><span class="resource-icon">RT</span><div><b>${escapeHTML(item.name)}</b><div class="muted">${escapeHTML((item.severities || []).join(", ") || "all severities")} · ${(item.channelIds || []).map((id) => escapeHTML(channels.get(id) || id)).join(", ")}</div></div><button class="btn btn-sm" style="margin-left:auto" data-action="edit-route" data-id="${escapeHTML(item.id)}">Edit</button><button class="btn btn-sm btn-danger" data-action="delete-route" data-target-name="${escapeHTML(item.name || "")}" data-id="${escapeHTML(item.id)}">Delete</button></div>`).join("") : '<div class="empty">No routes</div>'}</div></div></div><div style="height:12px"></div>` +
    `<div class="card"><div class="card-head"><div class="card-title">Recent deliveries</div></div><div class="table-wrap"><table class="table"><thead><tr><th>Time</th><th>Alert</th><th>Event</th><th>Channel</th><th>Status</th><th>Attempts</th></tr></thead><tbody>${state.liveNotificationDeliveries.length ? del.slice.map((item) => `<tr><td class="mono muted">${formatTime(item.createdAt)}</td><td class="mono">${escapeHTML(item.alertId)}</td><td>${escapeHTML(item.event)}</td><td>${escapeHTML(channels.get(item.channelId) || item.channelId)}</td><td class="${item.status === "succeeded" ? "ok" : item.status === "failed" ? "critical" : "warn"}">${escapeHTML(item.status)}</td><td>${escapeHTML(item.attempts)}</td></tr>`).join("") : '<tr><td colspan="6"><div class="empty">No deliveries</div></td></tr>'}</tbody></table></div>${del.bar}</div>`;
}

function runbooksPage() {
  const data = state.liveRunbooks;
  const runbookName = new Map(data.map((r) => [r.id, r.name]));
  const query = (state.execQuery || "").trim().toLowerCase();
  const executions = state.liveExecutions.filter((e) =>
    query
      ? `${runbookName.get(e.runbookId) || ""} ${e.targetIds.join(" ")} ${e.requestedBy} ${e.status}`
          .toLowerCase()
          .includes(query)
      : true,
  );
  const execFilter = state.execFilter || "all";
  const eCount = (key) => state.liveExecutions.filter((e) => e.status === key).length;
  const eTile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${execFilter === key ? "active" : ""}" data-exec-filter="${key}">${kpi(label, value, sub, tone)}</button>`;
  const execKpis = `<div class="grid kpis">${eTile("all", "RUNBOOKS", String(data.length), "Defined procedures")}${eTile("succeeded", "SUCCEEDED", String(eCount("succeeded")), "Completed runs", "ok")}${eTile("awaiting_approval", "AWAITING APPROVAL", String(eCount("awaiting_approval")), "Blocked on review", eCount("awaiting_approval") ? "warn" : "calm")}${eTile("failed", "FAILED", String(eCount("failed")), "Needs attention", eCount("failed") ? "critical" : "calm")}</div>`;
  const exec = pagedList(
    execFilter === "all"
      ? executions
      : executions.filter((e) => e.status === execFilter),
    "executions",
  );
  return (
    pageHead(
      "Automations",
      "Reviewable runbooks for infrastructure diagnosis and recovery",
      `<button class="btn btn-primary" data-action="create-runbook">+ Create runbook</button>`,
    ) +
    execKpis +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Runbook</th><th>Risk</th><th>Steps</th><th>Description</th><th>Actions</th></tr></thead><tbody>${data.length ? data.map((r) => `<tr><td><div class="resource"><span class="resource-icon">RB</span>${escapeHTML(r.name)}</div></td><td><span class="status-pill ${r.risk === "high" ? "critical" : r.risk === "low" ? "ok" : "warn"}">${escapeHTML(riskText(r.risk))}</span></td><td class="mono">${r.steps.length}</td><td>${escapeHTML(r.description) || "—"}</td><td><button class="btn btn-sm" data-action="execute-runbook" data-runbook-id="${escapeHTML(r.id)}">Run</button> <button class="btn btn-sm" data-action="edit-runbook" data-runbook-id="${escapeHTML(r.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-runbook" data-target-name="${escapeHTML(r.name || "")}" data-runbook-id="${escapeHTML(r.id)}">Delete</button></td></tr>`).join("") : `<tr><td colspan="5"><div class="empty">No runbooks configured</div></td></tr>`}</tbody></table></div></div><div style="height:12px"></div><div class="card"><div class="card-head"><div class="card-title">Recent executions</div><input id="exec-filter" class="head-filter" placeholder="Filter executions…" value="${escapeHTML(state.execQuery || "")}"></div><div class="table-wrap"><table class="table"><thead><tr><th>Runbook</th><th>Status</th><th>Target</th><th>Steps</th><th>Requested by</th><th>Ran at</th><th>Action</th></tr></thead><tbody>${executions.length ? exec.slice.map((e) => `<tr data-action="view-execution" data-execution-id="${escapeHTML(e.id)}"><td><div class="resource"><span class="resource-icon">EX</span><div>${runbookName.has(e.runbookId) ? escapeHTML(runbookName.get(e.runbookId)) : e.runbookName ? `${escapeHTML(e.runbookName)} <span class="muted">(deleted)</span>` : '<span class="muted">Deleted runbook</span>'}<div class="muted mono">${escapeHTML(e.id)}</div></div></div></td><td class="${statusTone(e.status)}"><i class="dot"></i>${escapeHTML(statusText(e.status))}</td><td class="mono">${escapeHTML(e.targetIds.join(", "))}</td><td>${e.operationIds.length}</td><td>${escapeHTML(e.requestedBy)}</td><td class="mono muted">${formatWhen(e.updatedAt || e.createdAt)}</td><td>${e.status === "awaiting_approval" ? `<button class="btn btn-sm" data-action="approve-runbook" data-execution-id="${escapeHTML(e.id)}">Approve</button>` : `<button class="btn btn-sm" data-action="view-execution" data-execution-id="${escapeHTML(e.id)}">View</button>`}</td></tr>`).join("") : `<tr><td colspan="7"><div class="empty">${state.liveExecutions.length ? "No execution matches this filter" : "No executions"}</div></td></tr>`}</tbody></table></div>${exec.bar}</div>`
  );
}

// Which session the console is looking at.
//
// Several sessions can be open at once and the list reorders as they come and
// go, so a live connection outranks the first entry: the socket stays with the
// shell it belongs to rather than following the order.
function activeTerminalSession(sessions) {
  const pinned = state.activeTerminalTab;
  if (pinned) {
    const chosen = sessions.find((s) => s.id === pinned);
    if (chosen) return chosen;
    // The operator has asked for a particular session and it is not active
    // yet. Opening an unrelated one in the meantime would put their first
    // keystrokes into a shell they did not choose, and then move them out of
    // it the moment the approval landed.
    if (state.liveTerminals.some((s) => s.id === pinned)) return undefined;
  }
  return sessions.find((s) => s.id === terminalSessionId) || sessions[0];
}

function managedTerminalPage() {
  const allSessions = state.liveTerminals;
  const sessionFilter = state.terminalFilter || "all";
  const sessionQuery = (state.terminalQuery || "").trim().toLowerCase();
  const sCount = (key) => allSessions.filter((x) => x.status === key).length;
  const sTile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${sessionFilter === key ? "active" : ""}" data-terminal-filter="${key}">${kpi(label, value, sub, tone)}</button>`;
  const sessionKpis = `<div class="grid kpis">${sTile("all", "SESSIONS", String(allSessions.length), "Requested in total")}${sTile("awaiting_approval", "AWAITING APPROVAL", String(sCount("awaiting_approval")), "Blocked on review", sCount("awaiting_approval") ? "warn" : "calm")}${sTile("active", "ACTIVE", String(sCount("active")), "Open right now", sCount("active") ? "ok" : "calm")}${sTile("closed", "CLOSED", String(sCount("closed")), "Ended, recording kept")}</div>`;
  let data = allSessions.filter(
    (x) =>
      (sessionFilter === "all" || x.status === sessionFilter) &&
      (!sessionQuery ||
        `${x.targetId} ${x.requestedBy} ${x.approvedBy || ""} ${x.reason || ""}`
          .toLowerCase()
          .includes(sessionQuery)),
  ),
    activeSessions = allSessions.filter((x) => x.status === "active"),
    active = activeTerminalSession(activeSessions);
  // Order: awaiting approval, then active, then closed.
  const rank = (s) =>
    s.status === "awaiting_approval" ? 0 : s.status === "active" ? 1 : 2;
  const ordered = [...data].sort((a, b) => rank(a) - rank(b));
  const sessions = pagedList(ordered, "terminals");
  // The shell itself is drawn by the docked panel, which is on every page.
  // Drawing it here as well would put two elements with the same id on the
  // page, and the paint path finds the pane by that id: one copy would take
  // the output and the other the keystrokes. So this page points at the dock.
  const consoleBlock = active
    ? `<div class="card"><div class="card-body dock-pointer"><div><b>${escapeHTML(active.targetId)}</b> is open in the terminal panel<div class="muted mono">Session ${escapeHTML(active.id)} · Approved by ${escapeHTML(active.approvedBy || "—")}</div></div><button class="btn btn-primary" data-action="show-terminal-dock">Show terminal</button></div></div><div style="height:12px"></div>`
    : `<div class="card"><div class="card-body" style="text-align:center;color:var(--dim);padding:16px">No active session — request one and get it approved to open a shell.</div></div><div style="height:12px"></div>`;
  const terminalTabs =
    activeSessions.length > 1
      ? `<div class="tabbar">${activeSessions
          .map(
            (s) =>
              `<button class="tab ${active?.id === s.id ? "active" : ""}" data-term-tab="${escapeHTML(s.id)}">${escapeHTML(s.targetId)} <span class="muted mono">#${escapeHTML(s.id.slice(-4))}</span></button>`,
          )
          .join("")}</div>`
      : "";
  const rows = data.length
    ? sessions.slice
        .map(
          (s) =>
            `<tr><td><div class="resource"><span class="resource-icon">TS</span><div><button class="link" data-live-resource="${escapeHTML(s.targetId)}">${escapeHTML(s.targetId)}</button><div class="muted mono">${escapeHTML(s.id)}</div></div></div></td><td>${escapeHTML(s.requestedBy)}</td><td><span class="status-pill ${statusTone(s.status)}">${escapeHTML(statusText(s.status))}</span></td><td>${s.approvedBy ? escapeHTML(s.approvedBy) : "—"}</td><td class="mono muted">${formatWhen(s.createdAt)}</td><td class="mono muted">${s.closedAt ? formatWhen(s.closedAt) : "—"}</td><td>${s.status === "awaiting_approval" ? (s.requestedBy === state.subject && !can("terminal", "approve-self") ? `<span class="muted" title="Separation of duties: a different user must approve your own request">Needs another approver</span>` : `<button class="btn btn-sm btn-primary" data-action="approve-terminal" data-session-id="${escapeHTML(s.id)}">Approve</button>`) : `<button class="btn btn-sm" data-action="view-terminal-recording" data-session-id="${escapeHTML(s.id)}">Recording</button> <button class="btn btn-sm btn-danger" data-action="delete-terminal-recording" data-session-id="${escapeHTML(s.id)}">Delete</button>`}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="7"><div class="empty">No sessions requested</div></td></tr>';
  return (
    pageHead(
      "Remote shell",
      "Approval-controlled, audited terminal sessions to managed nodes",
      `<button class="btn btn-primary" data-action="create-terminal-session">+ Request session</button>`,
    ) +
    sessionKpis +
    terminalTabs +
    consoleBlock +
    card(
      "Session requests",
      `<div class="filterbar"><input id="terminal-filter" placeholder="Filter by target, requester, or reason…" value="${escapeHTML(state.terminalQuery || "")}">${data.length !== allSessions.length ? `<span class="mono muted">${data.length} of ${allSessions.length}</span>` : ""}</div><div class="table-wrap"><table class="table"><thead><tr><th>Target</th><th>Requested by</th><th>Status</th><th>Approved by</th><th>Requested</th><th>Ended</th><th>Actions</th></tr></thead><tbody>${rows}</tbody></table></div>${sessions.bar}`,
    )
  );
}

// The docked shell, drawn on every page like the sidebar, its session
// outliving the page it was opened from.
//
// Drawn in exactly one place: `#terminal-screen` is a single id the paint path
// finds the pane by, so a second screen would take the output while the
// keystrokes went to the first.
//
// Collapsed is the resting state - a corner bar naming the host and the stream,
// covering nothing underneath.
function terminalDockPanel() {
  if (!state.auth?.authenticated) return "";
  const actives = (state.liveTerminals || []).filter(
    (s) => s.status === "active",
  );
  const active = activeTerminalSession(actives);
  if (!active) return "";
  const view = terminalDockView(state.terminalDock);
  const streamConnected =
    terminalSessionId === active.id &&
    terminalSocket?.readyState === WebSocket.OPEN;
  // A pager or an editor has asked for the alternate screen, which means it
  // owns the terminal and is waiting on single keys. The command box sends
  // whole lines and cannot answer that -- a `q` typed there arrives as "q\n"
  // and the operator is stuck with no way out -- so it steps aside and says
  // where the keyboard went.
  const fullScreenProgram =
    terminalSessionId === active.id && !!terminalScreen.alternate;
  const tabs =
    actives.length > 1
      ? `<div class="dock-tabs">${actives
          .map(
            (s) =>
              `<button class="tab ${active.id === s.id ? "active" : ""}" data-term-tab="${escapeHTML(s.id)}">${escapeHTML(s.targetId)} <span class="muted mono">#${escapeHTML(s.id.slice(-4))}</span></button>`,
          )
          .join("")}</div>`
      : "";
  const body = !view.showsPane
    ? ""
    : `<div class="term-body">${tabs}<pre id="terminal-screen" class="terminal-screen term-output" data-i18n-skip ${terminalWritable ? 'tabindex="0"' : ""}>${terminalSessionId === active.id ? renderTerminal(terminalScreen, escapeHTML) : ""}</pre>${can("terminal", "create") ? `<div class="terminal-input${fullScreenProgram ? " held" : ""}"><span class="prompt">›</span><input id="managed-term-input" data-session-id="${escapeHTML(active.id)}" autocomplete="off" ${fullScreenProgram ? "disabled" : ""} placeholder="${fullScreenProgram ? "A full-screen program has the terminal — click the screen to use it" : "Click the screen to type, or enter a command here"}"></div>` : '<div class="term-dim">This identity has read-only terminal access.</div>'}<div class="term-dim dock-foot">Session ${escapeHTML(active.id)} · Approved by ${escapeHTML(active.approvedBy || "—")}</div></div>`;
  return `<div class="term-dock ${view.mode}"><div class="terminal"><div class="terminal-head"><span class="term-dots"><i></i><i></i><i></i></span><button class="dock-target" data-action="terminal-dock-toggle" title="${view.foldLabel}">${escapeHTML(active.targetId)}</button><span id="terminal-stream-status" class="${streamConnected ? "ok" : "warn"}">● Active · ${streamConnected ? "Connected" : "Connecting"}</span><span class="dock-tools">${view.showsPane ? `<button class="icon-btn" data-action="terminal-dock-size" title="${view.sizeLabel}" aria-label="${view.sizeLabel}"><span data-i18n-skip>${view.sizeGlyph}</span></button>` : ""}<button class="icon-btn" data-action="terminal-dock-toggle" title="${view.foldLabel}" aria-label="${view.foldLabel}"><span data-i18n-skip>${view.foldGlyph}</span></button><button class="icon-btn dock-close" data-action="close-terminal" data-session-id="${escapeHTML(active.id)}" title="Close session" aria-label="Close session"><span data-i18n-skip>×</span></button></span></div>${body}</div></div>`;
}

// Polls one operation until the agent finishes it or the deadline passes.
async function waitForOperation(id, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 1500));
    try {
      const list = await api("/api/v1/operations");
      const operation = (list.items || []).find((o) => o.id === id);
      if (operation && ["succeeded", "failed"].includes(operation.status))
        return operation;
    } catch {
      return null;
    }
  }
  return null;
}

// Two views. The live stream is what the node pushes as it happens — access and
// kernel activity, the senders worth interrupting someone for — so evidence
// exists even for a node that has gone quiet. The read asks the node for
// everything else, which on a working host is almost all of it, and reaches
// debug lines the stream drops and history from before the agent started.
const LOG_SOURCES = [
  ["live", "Live"],
  ["read", "Read from node"],
];

// Mirrors the agent's authIdentifiers, recorded in
// docs/contracts/agent-server.json and asserted against the agent there.
const AUTH_UNITS = new Set([
  "sshd", "sudo", "su", "login", "systemd-logind", "polkitd",
  "gdm-password", "sshd-session", "audit", "auditd", "useradd", "usermod", "passwd",
  "groupadd", "groupmod", "groupdel", "userdel", "chfn", "chsh", "newgrp",
]);

// Nothing in a category is a fact about the window, not a failure, so each says
// what was quiet rather than repeating one generic line.
const LOG_EMPTY = {
  live: "No access or kernel activity in this window.",
};

// The live view shows what arrived, which the agent has already narrowed to
// access and the kernel. Nothing is filtered again here.
const LOG_SCOPES = {
  live: () => true,
};

// What a read may ask a node for, mirroring logCaptureSources and
// logCapturePriorities in docs/contracts/agent-server.json.
//
// "Everything" is the honest default and almost never what is wanted: it
// answers with an application's traffic and buries the host in it. The host
// and container halves are separable because container output carries no
// syslog facility, and conmon is the monitor all of it passes through.
const LOG_READ_SOURCES = [
  ["host", "This host"],
  ["container", "Containers"],
  ["auth", "Logins and sudo"],
  ["kernel", "Kernel"],
  ["journal", "Everything"],
];

// The live view carries named senders rather than a severity range, so a
// severity band is something only a read can select on.
const LOG_READ_BANDS = [
  ["", "Any severity"],
  ["error", "Errors"],
  ["warning", "Warnings and worse"],
  ["routine", "Below warning"],
  ["notice", "Notice"],
  ["info", "Info"],
  ["debug", "Debug"],
];

// Syslog priorities, as the agent reports them.
// Display names for the syslog priorities. The journal's own abbreviations read
// as jargon and have no Korean form; these are what both log tables show.
const PRIORITY_LABELS = [
  "Emergency", "Alert", "Critical", "Error",
  "Warning", "Notice", "Info", "Debug",
];

const LOG_PRIORITIES = [
  ["emerg", 0],
  ["alert", 1],
  ["crit", 2],
  ["err", 3],
  ["warning", 4],
  ["notice", 5],
  ["info", 6],
  ["debug", 7],
];

// Streamed lines carry a priority, so severity is read rather than guessed.
const LIVE_LEVELS = [
  ["all", "All lines", () => true],
  ["error", "Errors", (line) => line.priority <= 3],
  ["warn", "Warnings", (line) => line.priority === 4],
  ["auth", "Access", (line) => /^(sshd|sudo|su|login|systemd-logind|polkitd)/.test(line.unit || "")],
];

// A captured line carries no priority field, so severity is read from its text.
//
// A logger states its own level as a bare uppercase word, and that beats any
// reading of the message: `WARN ... error="connection refused"` is a warning
// the logger already graded, and the words inside its own message must not
// promote it. `error=` is a structured field name, not a level, so a level word
// followed by `=` is not one.
const EXPLICIT_LEVEL =
  /\b(EMERG|ALERT|CRIT|FATAL|PANIC|ERROR|ERR|WARN|WARNING|NOTICE|INFO|DEBUG)\b(?!=)/;
const LEVEL_SEVERITY = {
  EMERG: "error", ALERT: "error", CRIT: "error", FATAL: "error", PANIC: "error",
  ERROR: "error", ERR: "error", WARN: "warn", WARNING: "warn",
  NOTICE: "info", INFO: "info", DEBUG: "info",
};

// Lines from tools that log no level at all -- sshd, sudo, the kernel -- are
// graded on what they say instead. Tests run in order and stop at the first
// match, so a line counts once.
const CAPTURE_SEVERITY = [
  ["error", /\b(fatal|panic|segfault|oom-kill|failed|failure|denied|refused|timed out|unreachable|cannot|unable to)\b/i],
  ["warn", /\b(warn|warning|deprecated?|retrying|throttl)\b/i],
];

function captureSeverity(raw) {
  const level = EXPLICIT_LEVEL.exec(raw);
  if (level) return LEVEL_SEVERITY[level[1].toUpperCase()];
  return CAPTURE_SEVERITY.find(([, pattern]) => pattern.test(raw))?.[0] || "info";
}

// journald's default syslog format:
//   2026-09-10T10:28:22+00:00 xeon1 kloudview-agent[4075458]: message
// RFC 3164 puts a bare "Sep 10 10:28:22" first. A line matching neither is kept
// whole as the message.
const SYSLOG_LINE =
  /^(\S+T\S+|\w{3}\s+\d{1,2}\s[\d:]{8})\s+(\S+)\s+([^:[]+?)(?:\[(\d+)\])?:\s(.*)$/;

function parseCaptureLine(raw) {
  const match = SYSLOG_LINE.exec(raw);
  const severity = captureSeverity(raw);
  const access = /\b(sshd|sudo|su|login|systemd-logind|polkitd|useradd|passwd)\b/i.test(
    match ? match[3] : raw,
  );
  if (!match) return { at: "", host: "", unit: "", pid: "", message: raw, severity, access, raw };
  return {
    at: match[1],
    host: match[2],
    unit: match[3].trim(),
    pid: match[4] || "",
    message: match[5],
    severity,
    access,
    raw,
  };
}

const LOG_LEVELS = [
  ["all", "All lines", () => true],
  ["error", "Errors", (line) => line.severity === "error"],
  ["warn", "Warnings", (line) => line.severity === "warn"],
  ["auth", "Access", (line) => line.access],
];

// The live tab: severity counts across every priority, and the lines the agent
// judged worth keeping.
// A quiet live view is the normal state of a healthy host, not a broken page.
//
// It carries access and kernel activity only, so on most hosts it is empty for
// hours at a time while the journal fills with an application's traffic. The
// counters already measure that at no transfer cost, so saying how much is
// waiting turns "nothing here" from a worry into a measurement -- and points
// at the read that can fetch it.
function waitingNote(totals, containerTotal) {
  const host = Object.values(totals || {}).reduce(
    (sum, n) => sum + Number(n || 0),
    0,
  );
  if (!host && !containerTotal) return "";
  // Two numbers, because there are two reads. One combined figure would be a
  // count nobody can ask the node to reproduce.
  const parts = [];
  if (host) parts.push(`<b class="mono">${host}</b> from this host`);
  if (containerTotal) parts.push(`<b class="mono">${containerTotal}</b> from its containers`);
  return `<div class="term-dim" style="margin-top:8px">Logins and kernel activity stream here. In the same window the node logged ${parts.join(" and ")} — read either from the node.</div>`;
}

// The window selector, and with a server-side history a date range beside it.
// Memory holds a day, so the longer choices are only offered when the server
// keeps more.
function logWindowControls() {
  const days = Number(state.logHistoryDays) || 0;
  const windows = [
    [60, "Last hour"],
    [360, "Last 6 hours"],
    [1440, "Last 24 hours"],
    ...(days >= 7 ? [[7 * 1440, "Last 7 days"]] : []),
    ...(days > 7 ? [[days * 1440, `Last ${days} days`]] : []),
  ];
  const ranged = Boolean(days && state.logFrom);
  const options =
    windows
      .map(
        ([minutes, label]) =>
          `<option value="${minutes}" ${!ranged && minutes === state.logWindowMinutes ? "selected" : ""}>${label}</option>`,
      )
      .join("") + (ranged ? `<option value="" selected>Custom range</option>` : "");
  const select = `<select id="log-window">${options}</select>`;
  if (!days) return select;
  const earliest = localDateTime(Date.now() - days * 86400000);
  const latest = localDateTime(Date.now());
  return `${select}<label class="muted">From</label><input id="log-from" type="datetime-local" min="${earliest}" max="${latest}" value="${escapeHTML(state.logFrom)}"><label class="muted">To</label><input id="log-to" type="datetime-local" min="${earliest}" max="${latest}" value="${escapeHTML(state.logTo)}">`;
}

function liveLogsSection(nodes, target, level, query, scope) {
  const inScope = LOG_SCOPES[scope] || LOG_SCOPES.live;
  const counters = state.liveLogCounters.filter(
    (window) => !target || window.nodeId === target,
  );
  const totals = {};
  let containerTotal = 0;
  let dropped = 0;
  for (const window of counters) {
    for (const [name, count] of Object.entries(window.counts || {}))
      totals[name] = (totals[name] || 0) + Number(count || 0);
    // Counted apart from the host's because it is read apart. One combined
    // number is dominated by whichever application talks most and answers to
    // no read anyone can make.
    for (const count of Object.values(window.containers || {}))
      containerTotal += Number(count || 0);
    dropped += Number(window.dropped || 0);
  }
  // The window the server actually holds. Without a history streamed logs
  // live in memory only, so a restart starts it over; asking for 24 hours does
  // not make the data older than the process, and the selector alone implied
  // it did.
  const windowStart = counters.reduce(
    (earliest, window) =>
      !earliest || window.from < earliest ? window.from : earliest,
    "",
  );
  const lines = state.liveLogLines.filter(
    (line) => (!target || line.nodeId === target) && inScope(line),
  );
  const matcher = LIVE_LEVELS.find(([key]) => key === level)?.[2] || (() => true);
  const shown = lines.filter(
    (line) =>
      matcher(line) &&
      (!query ||
        (line.message + " " + line.unit).toLowerCase().includes(query)),
  );
  const count = (key) =>
    lines.filter(LIVE_LEVELS.find(([k]) => k === key)?.[2] || (() => true)).length;
  const tile = (key, label, sub, tone) =>
    `<button class="kpi-filter ${level === key ? "active" : ""}" data-log-level="${key}">${kpi(label, String(count(key)), sub, tone)}</button>`;

  // Counts cover every severity, including the ones never shipped as lines, so
  // "is this normal" has a denominator. Labelled, so "54689 Info" beside
  // "LINES 30" reads as what the node logged rather than lines gone missing.
  const counted = LOG_PRIORITIES.filter(([name, priority]) => totals[name] && PRIORITY_LABELS[priority]);
  const volume =
    scope !== "live" || (!counted.length && !containerTotal)
      ? ""
      : `<span class="muted">Logged on the node</span>` +
        counted
          .map(
            ([name, priority]) =>
              `<span class="tag-chip"><b class="mono">${totals[name]}</b> ${escapeHTML(t(PRIORITY_LABELS[priority]))}</span>`,
          )
          .join("") +
        (containerTotal
          ? `<span class="tag-chip"><b class="mono">${containerTotal}</b> from containers</span>`
          : "");

  const logPage = pagedList(shown, "logs");
  const body = shown.length
    ? `<div class="table-wrap"><table class="table compact"><thead><tr><th>Time</th><th>Node</th><th>Unit</th><th>Severity</th><th>Message</th></tr></thead><tbody data-i18n-skip>${logPage.slice
        .map(
          (line) =>
            `<tr><td class="mono muted">${formatWhen(line.at)}</td><td class="mono">${escapeHTML(resourceName(line.nodeId))}</td><td class="mono">${escapeHTML(line.unit || "—")}</td><td class="${line.priority <= 3 ? "critical" : "warn"}"><i class="dot"></i>${escapeHTML(t(PRIORITY_LABELS[line.priority] || String(line.priority)))}</td><td class="log-message">${escapeHTML(line.message)}${line.repeat ? ` <span class="tag-chip">×${escapeHTML(line.repeat) + 1}</span>` : ""}</td></tr>`,
        )
        .join("")}</tbody></table></div>${logPage.bar}`
    : `<div class="empty">${LOG_EMPTY[scope] || LOG_EMPTY.live}${waitingNote(totals, containerTotal)}</div>`;

  const controls = `<div class="filterbar"><select id="log-target"><option value="">All nodes</option>${nodes
    .map(
      (n) =>
        `<option value="${escapeHTML(n.id)}" ${n.id === target ? "selected" : ""} data-i18n-skip>${escapeHTML(n.name)}</option>`,
    )
    .join("")}</select>${logWindowControls()}<input id="log-filter" placeholder="Filter lines…" value="${escapeHTML(state.logQuery || "")}">${/* The pager already carries the matched total; this only adds a fact when a
     filter has narrowed the window. */ ""}${shown.length < lines.length ? `<span class="mono muted">${shown.length} of ${lines.length} match</span>` : ""}</div>`;

  // Counters cover every severity; only login and kernel lines are shipped.
  // Stated, so the chips beside the list are not read as lines being withheld.
  const note = volume
    ? `<div class="page-sub" style="margin:-4px 0 12px">Only logins and kernel activity stream in as lines. The counts beside the list are every entry the node logged in this window — read the rest from the node.${state.logHistoryDays && !state.logHistoryDown ? ` Kept for ${escapeHTML(state.logHistoryDays)} days.` : windowStart ? ` Held since ${formatDateTime(windowStart)}.` : ""}</div>`
    : "";
  const down = state.logHistoryDown
    ? `<div class="warning-box">The log history cannot be read right now. Showing what this server has held in memory since it started.</div>`
    : "";
  return (
    `<div class="grid kpis">${tile("all", "LINES", "Streamed as they happen")}${tile("error", "ERRORS", "Error and worse", count("error") ? "critical" : "calm")}${tile("warn", "WARNINGS", "Warnings", count("warn") ? "warn" : "calm")}${tile("auth", "ACCESS", "Sessions and sudo")}</div>` +
    note +
    down +
    card(
      LOG_SOURCES.find(([key]) => key === scope)?.[1] || "Live",
      `${controls}<div class="term-body">${body}</div>`,
      `${volume}${dropped ? `<span class="tag-chip warn">${dropped} dropped</span>` : ""}`,
    )
  );
}

function logsPage() {
  const head = pageHead(
    "Logs",
    "Logins and kernel activity stream in as they happen; everything else waits on the node for a read",
  );
  const nodes = state.liveResources.filter(
    (r) => r.agentId && ["node", "hypervisor"].includes(r.type),
  );
  if (!nodes.length)
    return (
      head +
      `<div class="card"><div class="empty">No agent-managed node to read from</div></div>`
    );
  const source = LOG_SOURCES.some(([key]) => key === state.logSource)
    ? state.logSource
    : "live";
  const level = state.logLevel || "all";
  const query = (state.logQuery || "").trim().toLowerCase();
  const tabs = `<div class="tabbar">${LOG_SOURCES.map(
    ([key, label]) =>
      `<button class="tab ${key === source ? "active" : ""}" data-log-source="${key}">${label}</button>`,
  ).join("")}</div>`;
  // The live view spans the fleet, so an unset target means every node.
  if (LOG_SCOPES[source]) {
    const target = nodes.some((n) => n.id === state.logTarget)
      ? state.logTarget
      : "";
    return head + tabs + liveLogsSection(nodes, target, level, query, source);
  }
  const target = nodes.some((n) => n.id === state.logTarget)
    ? state.logTarget
    : nodes[0].id;

  const capture = state.logCapture;
  const lines = (capture?.text || "")
    .split("\n")
    .filter(Boolean)
    .map(parseCaptureLine);
  const matcher = LOG_LEVELS.find(([key]) => key === level)?.[2] || (() => true);
  const shown = lines.filter(
    (line) => matcher(line) && (!query || line.raw.toLowerCase().includes(query)),
  );
  const count = (key) => {
    const test = LOG_LEVELS.find(([k]) => k === key)?.[2] || (() => true);
    return lines.filter(test).length;
  };

  const tile = (key, label, sub, tone) =>
    `<button class="kpi-filter ${level === key ? "active" : ""}" data-log-level="${key}">${kpi(label, String(count(key)), sub, tone)}</button>`;

  const controls = `<div class="filterbar"><select id="log-target">${nodes
    .map(
      (n) =>
        `<option value="${escapeHTML(n.id)}" ${n.id === target ? "selected" : ""} data-i18n-skip>${escapeHTML(n.name)}</option>`,
    )
    .join("")}</select><select id="log-window"><option value="30">Last 30 minutes</option><option value="120" selected>Last 2 hours</option><option value="1440">Last 24 hours</option></select><select id="log-read-source">${LOG_READ_SOURCES.map(([key, label]) => `<option value="${key}" ${key === (state.logReadSource || "host") ? "selected" : ""}>${label}</option>`).join("")}</select><select id="log-band">${LOG_READ_BANDS.map(([key, label]) => `<option value="${key}" ${key === (state.logBand || "") ? "selected" : ""}>${label}</option>`).join("")}</select><button class="btn btn-primary" data-action="capture-logs">Read logs</button><input id="log-filter" placeholder="Filter lines…" value="${escapeHTML(state.logQuery || "")}">${shown.length < lines.length ? `<span class="mono muted">${shown.length} of ${lines.length} match</span>` : ""}</div>`;

  const capturePage = pagedList(shown, "logs");
  const body = capture?.pending
    ? '<div class="empty">Waiting for the agent to answer…</div>'
    : capture?.error
      ? `<div class="warning-box">${escapeHTML(capture.error)}</div>`
      : !lines.length
        ? '<div class="empty">Choose a node and a window, then read the logs</div>'
        : !shown.length
          ? '<div class="empty">No line matches the current filter</div>'
          : `<div class="table-wrap"><table class="table compact"><thead><tr><th class="pick-col"></th><th>Time</th><th>Host</th><th>Unit</th><th>Severity</th><th>Message</th></tr></thead><tbody data-i18n-skip>${capturePage.slice
              .map(
                (line) =>
                  `<tr class="${state.logPicked.includes(line.raw) ? "picked" : ""}"><td class="pick-col"><input type="checkbox" data-log-pick="${escapeHTML(line.raw)}" ${state.logPicked.includes(line.raw) ? "checked" : ""}></td><td class="mono muted">${escapeHTML(formatCaptureTime(line.at))}</td><td class="mono">${escapeHTML(line.host || "—")}</td><td class="mono">${escapeHTML(line.unit || "—")}${line.pid ? `<span class="muted">[${escapeHTML(line.pid)}]</span>` : ""}</td><td class="${line.severity === "error" ? "critical" : line.severity === "warn" ? "warn" : "muted"}"><i class="dot"></i>${escapeHTML(t(SEVERITY_LABELS[line.severity]))}</td><td class="log-message">${escapeHTML(line.message)}</td></tr>`,
              )
              .join("")}</tbody></table></div>${capturePage.bar}`;

  // Picking lines out of a read is the point of reading it. A read's own
  // output is let go after half an hour; the lines that explain an outage
  // belong to the incident, so they are copied into it rather than linked.
  const openIncidents = state.liveIncidents.filter((x) => x.status !== "resolved");
  const attachBar = state.logPicked.length
    ? `<div class="filterbar attach-bar"><span><b class="mono">${state.logPicked.length}</b> lines selected</span>${
        openIncidents.length
          ? `<select id="log-attach-incident">${openIncidents
              .map(
                (incident) =>
                  `<option value="${escapeHTML(incident.id)}" data-i18n-skip>${escapeHTML(incident.title)}</option>`,
              )
              .join("")}</select><button class="btn btn-primary" data-action="attach-log-lines">Attach to incident</button>`
          : `<span class="muted">Declare an incident to attach them to</span>`
      }<button class="btn" data-action="clear-log-picks">Clear</button></div>`
    : "";

  // Tabs choose the view and the tiles summarise it, so the tiles sit below
  // them here as they do on the live tab.
  return (
    head +
    tabs +
    `<div class="grid kpis">${tile("all", "LINES", "Read from the node")}${tile("error", "ERRORS", "Failures and denials", count("error") ? "critical" : "calm")}${tile("warn", "WARNINGS", "Warnings", count("warn") ? "warn" : "calm")}${tile("auth", "ACCESS", "Sessions and sudo")}</div>` +
    card(
      capture
        ? `${LOG_READ_SOURCES.find(([key]) => key === state.logReadSource)?.[1] || "Read"} · ${escapeHTML(resourceName(target))}`
        : "Logs",
      `${controls}${attachBar}<div class="term-body">${body}</div>`,
      capture?.capturedAt ? `<span class="muted">${formatWhen(capture.capturedAt)}</span>` : "",
    )
  );
}

function auditPage() {
  const data = state.liveAudit;
  return (
    pageHead(
      "Audit log",
      "Record of every change across the API, agents, approvals, and terminals",
      `<button class="btn" data-action="export">${icon("download")}Export page</button><button class="btn" data-action="refresh-data">Refresh</button>`,
    ) +
    auditFilterBar(state.auditActor, state.auditAction) +
    `<div class="card"><div class="table-wrap"><table class="table"><thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th><th>Result</th><th>Source</th></tr></thead><tbody>${data.length ? data.map((e) => `<tr><td class="mono muted">${formatWhen(e.timestamp)}</td><td>${escapeHTML(e.actor)}</td><td class="mono">${escapeHTML(e.action)}</td><td class="mono">${escapeHTML(e.target)}</td><td class="${e.result === "succeeded" ? "ok" : "critical"}"><i class="dot"></i>${escapeHTML(e.result)}</td><td class="mono muted">${escapeHTML(e.sourceIp || "—")}</td></tr>`).join("") : `<tr><td colspan="6"><div class="empty">No events match this filter</div></td></tr>`}</tbody></table></div>${pager("audit", state.auditOffset, state.auditTotal)}</div>`
  );
}

// Judgement sheets (정기 판정표): one sheet per inspection day, every resource
// judged against every check item that applies to it, with the evidence each
// verdict was read from. The list picks a day; the day shows its rows.
//
// The four verdicts in the order a sheet shows them: what a person has to look
// at leads, and what was fine comes last.
const JUDGEMENT_VERDICTS = ["abnormal", "pending", "no_status", "normal"];
const VERDICT_LABELS = {
  abnormal: "Abnormal",
  pending: "Pending judgement",
  no_status: "No status",
  normal: "Normal",
};
const VERDICT_TONES = { abnormal: "critical", pending: "warn", no_status: "unknown", normal: "ok" };
// A verdict the console has no label for sorts last rather than first: it is
// not more urgent than an abnormal row for being unrecognised.
const verdictRank = (verdict) => {
  const at = JUDGEMENT_VERDICTS.indexOf(verdict);
  return at < 0 ? JUDGEMENT_VERDICTS.length : at;
};

// Why a row reads the way it does: the clause of the judgement rules it was
// decided by, so a reader explains a verdict from the row alone.
const JUDGEMENT_REASONS = {
  over_threshold: "Over the threshold for its duration",
  silenced_breach: "Breach was inside a silence window",
  collection_failed_two_days: "Collection failed on this day and the one before",
  collection_failed: "Collection failed on this day",
  never_reported: "The reading never arrived",
  within_threshold: "Within the threshold all period",
};

// The check item every node carries beside its rules: was the day collected at
// all. The server sends it as this literal, and no rule may use it.
const COLLECTION_CHECK = "collection";

// A time the sheet carries, shown as the server wrote it. from, to, maxAt and
// the over-intervals are already in the sheet's own zone, to the minute; read
// back through a browser-zone formatter they would shift, and a reading taken
// at 11:03 on the 22nd would be filed under another day.
function sheetMinute(value) {
  const text = String(value ?? "")
    .replace("T", " ")
    .replace(/(?:Z|[+-]\d\d:\d\d)$/, "");
  return escapeHTML(text || "—");
}

// A row's identity within its day: one resource against one check item.
const judgementRowKey = (row) => `${row.resourceId}|${row.check}`;

// What a row's check item is called: the rule's name as it stood when the day
// was judged, not as it stands today.
function judgementCheckName(row) {
  return row.rule?.name || row.check;
}

// A reading's peak with the unit it was read in, or a dash when the reading
// never arrived at all.
function judgementPeak(row) {
  if (row.max == null) return escapeHTML("—");
  return `${Number(row.max)}${escapeHTML(UNIT_SUFFIX[row.unit] || "")}`;
}

// The inspection days the site has judged, newest first as the server sends
// them, each with its verdict counts, whether it generated, and whether the
// person on duty has signed it off.
function judgementSheetsPage() {
  const days = state.liveJudgementSheets || [];
  const { slice, bar } = pagedList(days, "judgementSheets");
  const verdictCount = (day, verdict) => Number(day.counts?.[verdict] || 0);
  const table = sortedTable("judgementSheets", slice, [
    { key: "date", label: "Inspection day", value: (d) => d.date },
    { key: "abnormal", label: "Abnormal", num: true, value: (d) => verdictCount(d, "abnormal") },
    { key: "pending", label: "Pending judgement", num: true, value: (d) => verdictCount(d, "pending") },
    { key: "no_status", label: "No status", num: true, value: (d) => verdictCount(d, "no_status") },
    { key: "normal", label: "Normal", num: true, value: (d) => verdictCount(d, "normal") },
    { key: "rows", label: "Judged rows", num: true, value: (d) => Number(d.rows || 0) },
    { key: "status", label: "Generation", value: (d) => d.status },
    { key: "confirmed", label: "Confirmation", value: (d) => instant(d.confirmation?.at) },
  ]);
  // A failed day is on the list with its reason: a day that could not be judged
  // has to be visible as such rather than absent.
  const generation = (day) =>
    day.status === "failed"
      ? `<td><span class="status-pill critical">Generation failed</span><div class="muted">${escapeHTML(day.failureReason || "")}</div></td>`
      : `<td><span class="status-pill">Generated</span><div class="mono muted">${formatWhen(day.generatedAt)}</div></td>`;
  const confirmation = (day) =>
    day.confirmation
      ? `<td><span class="status-pill ok">Confirmed</span><div class="muted" data-i18n-skip>${escapeHTML(day.confirmation.by || "")}</div><div class="mono muted">${formatWhen(day.confirmation.at)}</div></td>`
      : `<td><span class="status-pill warn">Awaiting confirmation</span></td>`;
  const dayRow = (day) =>
    `<tr data-judgement-date="${escapeHTML(day.date)}"><td class="mono" data-i18n-skip>${escapeHTML(day.date)}</td>${JUDGEMENT_VERDICTS.map(
      (verdict) =>
        `<td class="num ${verdictCount(day, verdict) ? VERDICT_TONES[verdict] : "muted"}">${verdictCount(day, verdict)}</td>`,
    ).join("")}<td class="num">${Number(day.rows || 0)}</td>${generation(day)}${confirmation(day)}</tr>`;
  return (
    pageHead(
      "Judgement sheets",
      "The daily inspection record: every resource against every check item that applies to it",
      `<button class="btn btn-primary" data-action="generate-judgement-sheet">+ Generate sheet</button>`,
    ) +
    card(
      "Inspection days",
      `<div class="table-wrap"><table class="table table-cards"><thead><tr>${table.head}</tr></thead><tbody>${
        table.rows.length
          ? table.rows.map(dayRow).join("")
          : `<tr><td colspan="8"><div class="empty">No day has been judged yet</div></td></tr>`
      }</tbody></table></div>${bar}`,
      `<span class="muted">Click a day to read its sheet</span>`,
    )
  );
}

// What a verdict was read from: the rule as it stood on the day, the stretches
// the condition held, and how much of the period was collected. Every figure
// here is the sheet's own; nothing is recomputed from today's rules.
function judgementEvidence(row) {
  const spans = (intervals) =>
    intervals.length
      ? intervals
          .map(
            (span) =>
              `<div class="mono muted" data-i18n-skip>${sheetMinute(span.from)} → ${sheetMinute(span.to)} · ${formatSpan(Number(span.minutes) * 60)}</div>`,
          )
          .join("")
      : `<div class="muted">None</div>`;
  const rule = row.rule;
  const facts = [
    rule
      ? `<div class="spec"><label>Rule</label><span data-i18n-skip>${escapeHTML(rule.name)}</span></div><div class="spec"><label>Condition</label><span class="mono" data-i18n-skip>${escapeHTML(rule.metric)} ${escapeHTML(rule.operator)} ${Number(rule.threshold)}${escapeHTML(UNIT_SUFFIX[row.unit] || "")} · ${escapeHTML(rule.duration)} · ${escapeHTML(rule.severity)}</span></div>`
      : `<div class="spec"><label>Check item</label><span>Whether the period was collected at all</span></div>`,
    `<div class="spec"><label>Peak</label><span class="mono" data-i18n-skip>${judgementPeak(row)}${row.maxAt ? ` · ${sheetMinute(row.maxAt)}` : ""}</span></div>`,
    `<div class="spec"><label>Collected</label><span class="mono" data-i18n-skip>${Number(row.coveragePercent || 0).toFixed(1)}%</span></div>`,
    `<div class="spec"><label>Uncollected</label><span class="mono" data-i18n-skip>${formatSpan(Number(row.gapMinutes || 0) * 60)}</span></div>`,
    row.collectionFailed
      ? `<div class="spec"><label>Collection</label><span class="critical">${row.collectionFailedBefore ? "Failed on this day and the one before" : "Failed on this day"}</span></div>`
      : "",
  ].join("");
  // Only a rule has a condition to breach: the collection check item has no
  // threshold, and listing an empty one under it reads as a reading that held.
  const breaches = rule
    ? `<div class="card-body"><div class="field-hint">Over the threshold for its duration</div>${spans(row.over || [])}<div class="field-hint">Of those, inside a silence window</div>${spans(row.silenced || [])}</div>`
    : "";
  return `<div class="spec-grid">${facts}</div>${breaches}`;
}

// One inspection day. Rows a person has to look at lead, the verdict chips
// narrow them, and any row unfolds to the evidence behind its verdict.
function judgementSheetPage() {
  const date = state.judgementSheetDate;
  const loaded = state.judgementSheet;
  const sheet = loaded?.sheet;
  const crumb = `<div class="breadcrumb"><button class="link" data-page="judgement-sheets">Judgement sheets</button> / <span data-i18n-skip>${escapeHTML(date || "")}</span></div>`;
  // The day is fetched when it opens, so until it lands there is nothing to
  // draw but the day it will be.
  if (!sheet || sheet.date !== date)
    return (
      crumb +
      pageHead(escapeHTML(date || ""), "Reading this day's sheet", "", true) +
      card("Judgement sheet", `<div class="card-body"><div class="empty">Reading this day's sheet…</div></div>`)
    );
  const confirmed = sheet.confirmation;
  // Two days the server will not sign off, so the console says why rather than
  // offering a button that fails when it is pressed. A confirmation stands
  // behind every row the day holds, including the rows this reader's scope
  // keeps off their screen; and a day that could not be judged holds no
  // judgement to stand behind, and signing it off would freeze it unjudged.
  const refusal =
    loaded.fullyVisible === false
      ? "This day judges resources outside your scope, so it cannot be signed off here"
      : sheet.status === "failed"
        ? "This day could not be judged, so there is nothing to sign off"
        : "";
  const confirmButton = refusal
    ? `<button class="btn" disabled title="${refusal}">Confirm sheet</button>`
    : `<button class="btn btn-primary" data-action="confirm-judgement-sheet">Confirm sheet</button>`;
  const head = pageHead(
    escapeHTML(date || ""),
    `<span data-i18n-skip>${sheetMinute(sheet.from)} → ${sheetMinute(sheet.to)} · ${escapeHTML(sheet.timezone || "")}</span>`,
    `<button class="btn" data-action="export-judgement-sheet">${icon("download")}Download CSV</button>${
      confirmed ? "" : confirmButton
    }`,
    true,
  );
  const confirmationCard = card(
    "Confirmation",
    confirmed
      ? `<div class="spec-grid"><div class="spec"><label>Confirmed by</label><span data-i18n-skip>${escapeHTML(confirmed.by || "")}</span></div><div class="spec"><label>Confirmed at</label><span class="mono">${formatDateTime(confirmed.at)}</span></div></div>${
          confirmed.note
            ? `<div class="card-body"><div class="muted" data-i18n-skip>${escapeHTML(confirmed.note)}</div></div>`
            : ""
        }`
      : `<div class="card-body"><div class="empty">This day has not been confirmed yet</div>${
          refusal ? `<div class="field-hint">${refusal}</div>` : ""
        }</div>`,
    confirmed ? `<span class="status-pill ok">Confirmed</span>` : `<span class="status-pill warn">Awaiting confirmation</span>`,
  );
  // A failed day has no rows to judge, so it shows why it failed instead. The
  // reason is one of a fixed set of lines, so it is translated like any other
  // text the console shows.
  if (sheet.status === "failed")
    return (
      crumb +
      head +
      card(
        "Generation failed",
        `<div class="card-body"><p>This day could not be judged, so it carries no rows. Generate it again once the reason below is dealt with.</p><pre class="wrap-any mono muted">${escapeHTML(sheet.failureReason || "")}</pre></div>`,
      ) +
      `<div style="height:12px"></div>` +
      confirmationCard
    );
  const counts = loaded.counts || {};
  const filter = state.judgementVerdict || "all";
  const all = sheet.rows || [];
  const rows = filter === "all" ? all : all.filter((row) => row.verdict === filter);
  // The sheet's own order: what needs attention first, then by resource and
  // check item, so the same day reads the same way twice.
  const ordered = [...rows].sort(
    (a, b) =>
      verdictRank(a.verdict) - verdictRank(b.verdict) ||
      String(a.resource).localeCompare(String(b.resource)) ||
      String(a.check).localeCompare(String(b.check)),
  );
  const chip = (key, label, value) =>
    `<button class="filter-chip ${filter === key ? "active" : ""}" data-judgement-verdict="${escapeHTML(key)}">${label} <span class="count-badge">${Number(value)}</span></button>`;
  const chips = `<div class="filterbar">${chip("all", "All", all.length)}${JUDGEMENT_VERDICTS.map(
    (verdict) => chip(verdict, VERDICT_LABELS[verdict], counts[verdict] || 0),
  ).join("")}</div>`;
  const table = sortedTable("judgementRows", ordered, [
    { key: "resource", label: "Resource", value: (r) => r.resource },
    { key: "check", label: "Check item", value: (r) => judgementCheckName(r) },
    { key: "verdict", label: "Verdict", value: (r) => verdictRank(r.verdict) },
    { key: "reason", label: "Reason", value: (r) => JUDGEMENT_REASONS[r.reason] || r.reason },
    { key: "max", label: "Peak", num: true, value: (r) => (r.max == null ? null : Number(r.max)) },
    { key: "coverage", label: "Collected", num: true, value: (r) => Number(r.coveragePercent || 0) },
    { key: "evidence", label: "Evidence" },
  ]);
  // No table in this console has an expandable row, so a row's evidence is a
  // row of its own, opened by the ids held in state the way the map holds its
  // open nodes: a refresh redraws the page with the same rows unfolded.
  const sheetRow = (row) => {
    const key = judgementRowKey(row);
    const open = state.judgementExpanded.has(key);
    return (
      `<tr><td class="row-head"><span data-i18n-skip>${escapeHTML(row.resource || row.resourceId)}</span><div class="muted mono" data-i18n-skip>${escapeHTML(row.resourceType || "")}</div></td><td>${
        row.check === COLLECTION_CHECK
          ? "Collection"
          : `<span data-i18n-skip>${escapeHTML(judgementCheckName(row))}</span>`
      }<div class="muted mono" data-i18n-skip>${escapeHTML(row.metric || row.check)}</div></td><td class="${VERDICT_TONES[row.verdict] || "unknown"}"><i class="dot"></i>${
        VERDICT_LABELS[row.verdict] || escapeHTML(row.verdict || "")
      }</td><td class="muted">${JUDGEMENT_REASONS[row.reason] || escapeHTML(row.reason || "—")}</td><td class="mono num" data-i18n-skip>${judgementPeak(row)}</td><td class="mono num" data-i18n-skip>${Number(row.coveragePercent || 0).toFixed(1)}%</td><td><button class="btn btn-sm" data-judgement-row="${escapeHTML(key)}" aria-expanded="${open ? "true" : "false"}">${open ? "Hide" : "Show"}</button></td></tr>` +
      (open ? `<tr><td colspan="7">${judgementEvidence(row)}</td></tr>` : "")
    );
  };
  const floor = Number(loaded.coverageFloorPercent || 0);
  return (
    crumb +
    head +
    confirmationCard +
    `<div style="height:12px"></div>` +
    chips +
    card(
      "Judged rows",
      `<div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${
        table.rows.length
          ? table.rows.map(sheetRow).join("")
          : `<tr><td colspan="7"><div class="empty">${all.length ? "No row holds this verdict" : "This day was judged with no rows"}</div></td></tr>`
      }</tbody></table></div><div class="muted" style="margin-top:8px"><span>A day with less than ${floor}% of its period collected counts as a failed collection.</span> <span>Generated ${formatDateTime(sheet.generatedAt)}.</span></div>`,
      `<span class="muted">Showing ${Number(table.rows.length)} of ${Number(all.length)}</span>`,
    )
  );
}

function usersPage() {
  const query = (state.userQuery || "").trim().toLowerCase();
  const all = state.liveUsers || [];
  const status = state.userStatus || "all";
  const users = all.filter(
    (u) =>
      (status === "all" || u.status === status) &&
      (!query ||
        `${escapeHTML(u.username)} ${u.displayName || ""}`.toLowerCase().includes(query)),
  );
  const count = (key) => all.filter((u) => u.status === key).length;
  const tile = (key, label, value, sub, tone) =>
    `<button class="kpi-filter ${status === key ? "active" : ""}" data-user-status="${key}">${kpi(label, value, sub, tone)}</button>`;
  const kpis = `<div class="grid kpis">${tile("all", "ACCOUNTS", String(all.length), "Local accounts")}${tile("active", "ACTIVE", String(count("active")), "Can sign in", "ok")}${tile("disabled", "DISABLED", String(count("disabled")), "Sign-in blocked", count("disabled") ? "warn" : "calm")}${kpi("TEAMS", String((state.liveTeams || []).length), "Groupings for bindings")}</div>`;
  return (
    pageHead(
      "Users",
      "Manage local accounts and access status",
      `<button class="btn btn-primary" data-action="create-user">+ Add user</button>`,
    ) +
    kpis +
    card(
      "Accounts",
      `<div class="filterbar"><input id="user-filter" placeholder="Filter users…" value="${escapeHTML(state.userQuery || "")}">${users.length !== all.length ? `<span class="mono muted">${users.length} of ${all.length}</span>` : ""}</div><div class="table-wrap"><table class="table"><thead><tr><th>Username</th><th>Display name</th><th>Status</th><th>Created</th><th>Actions</th></tr></thead><tbody>${
        users.length
          ? users
              .map(
                (u) =>
                  `<tr><td class="mono">${escapeHTML(u.username)}</td><td>${escapeHTML(u.displayName || "")}</td><td class="${u.status === "active" ? "ok" : "muted"}"><i class="dot"></i>${escapeHTML(u.status)}</td><td class="mono muted">${formatDate(u.createdAt)}</td><td><button class="btn btn-sm" data-action="edit-user" data-user-id="${escapeHTML(u.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-user" data-target-name="${escapeHTML(u.username || "")}" data-user-id="${escapeHTML(u.id)}">Delete</button></td></tr>`,
              )
              .join("")
          : '<tr><td colspan="5"><div class="empty">No users</div></td></tr>'
      }</tbody></table></div>`,
    )
  );
}

function teamFields(team = {}) {
  let members = new Set(team.memberIds || []);
  return `<div class="form-row"><label>NAME</label><input id="team-name" value="${escapeHTML(team.name || "")}" placeholder="Platform Team"></div><div class="form-row"><label>DESCRIPTION</label><input id="team-desc" value="${escapeHTML(team.description || "")}" placeholder="Owns platform services"></div><div class="form-row"><label>MEMBERS</label><select id="team-members" multiple size="6">${(state.liveUsers || []).map((u) => `<option value="${escapeHTML(u.id)}" ${members.has(u.id) ? "selected" : ""}>${escapeHTML(u.displayName || u.username)}</option>`).join("")}</select></div>`;
}

function teamPayload() {
  return {
    name: $("#team-name").value,
    description: $("#team-desc").value,
    memberIds: [...$("#team-members").selectedOptions].map((o) => o.value),
  };
}

function teamsPage() {
  let teams = state.liveTeams || [];
  let userName = new Map(
    (state.liveUsers || []).map((u) => [u.id, u.displayName || u.username]),
  );
  return (
    pageHead(
      "Teams",
      "Group users for ownership and organization",
      `<button class="btn btn-primary" data-action="create-team">+ Add team</button>`,
    ) +
    card(
      "Teams",
      `<div class="table-wrap"><table class="table"><thead><tr><th>Name</th><th>Description</th><th>Members</th><th>Actions</th></tr></thead><tbody>${
        teams.length
          ? teams
              .map(
                (t) =>
                  `<tr><td>${escapeHTML(t.name)}</td><td class="muted">${escapeHTML(t.description || "")}</td><td>${(t.memberIds || []).length ? (t.memberIds || []).map((id) => escapeHTML(userName.get(id) || id)).join(", ") : '<span class="muted">—</span>'}</td><td><button class="btn btn-sm" data-action="edit-team" data-team-id="${escapeHTML(t.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-team" data-target-name="${escapeHTML(t.name || "")}" data-team-id="${escapeHTML(t.id)}">Delete</button></td></tr>`,
              )
              .join("")
          : '<tr><td colspan="4"><div class="empty">No teams</div></td></tr>'
      }</tbody></table></div>`,
    )
  );
}

// The two roles a site can have: where services run today, and where they are
// meant to come back.
const SITE_ROLE_LABELS = { primary: "Primary", recovery: "Recovery" };
const SITE_ROLE_TONES = { primary: "ok", recovery: "warn" };

// Only a machine can belong to a site; a VM or a container is wherever the
// node that runs it is.
const siteNodes = () =>
  (state.liveResources || []).filter((x) => ["node", "hypervisor"].includes(x.type));

function siteFields(site = {}) {
  const assigned = new Set(site.nodeIds || []);
  const role = site.role || "primary";
  // The list this form posts holds only the nodes its reader may see, so the
  // server keeps the rest where they are rather than reading their absence as
  // a release. Saying so is the difference between a kept node and a surprise.
  const hidden = site.hiddenNodes
    ? `<div class="field-hint">Nodes outside your scope stay in this site when it is saved.</div>`
    : "";
  const offered = siteNodes().map((x) => [x.id, x.name || x.id]);
  // An assigned node this page has not loaded is offered by its id. Left out,
  // saving the form would quietly take it off the site.
  const known = new Set(offered.map(([id]) => id));
  const options = [...offered, ...[...assigned].filter((id) => !known.has(id)).map((id) => [id, id])];
  return (
    `<div class="form-row"><label>NAME</label><input id="site-name" value="${escapeHTML(site.name || "")}" placeholder="Seoul DC-1"></div>` +
    `<div class="form-row"><label>ROLE</label><select id="site-role">${Object.entries(SITE_ROLE_LABELS).map(([value, label]) => `<option value="${value}" ${role === value ? "selected" : ""}>${label}</option>`).join("")}</select></div>` +
    `<div class="form-row"><label>DESCRIPTION</label><input id="site-desc" value="${escapeHTML(site.description || "")}" placeholder="Primary rack room"></div>` +
    `<div class="form-row"><label>NODES</label><select id="site-nodes" multiple size="8">${options
      .map(
        ([id, name]) =>
          `<option value="${escapeHTML(id)}" ${assigned.has(id) ? "selected" : ""}>${escapeHTML(name)}</option>`,
      )
      .join("")}</select><div class="field-hint">A node belongs to one site. Assigning one that another site holds is refused, and the refusal names that site.</div>${hidden}</div>`
  );
}

// The server stores the site as sent, so the tags this form does not edit are
// sent back as they were: they decide who may see and change the site.
function sitePayload(site = {}) {
  return {
    tags: site.tags || {},
    name: $("#site-name").value,
    role: $("#site-role").value,
    description: $("#site-desc").value,
    nodeIds: [...$("#site-nodes").selectedOptions].map((o) => o.value),
  };
}

// What a site holds and its reader may not name. The server answers the nodes
// in their scope and a count of the rest, because a filtered list with nothing
// beside it reads as the whole of what the site holds.
const siteHiddenNodes = (site) =>
  site.hiddenNodes
    ? `<div class="muted"><span>Nodes outside your scope</span> <span class="mono" data-i18n-skip>${Number(site.hiddenNodes)}</span></div>`
    : "";

function sitesPage() {
  const data = state.liveSites || [];
  const nodeName = new Map(siteNodes().map((x) => [x.id, x.name || x.id]));
  const table = sortedTable("sites", data, [
    { key: "name", label: "Site", value: (s) => s.name },
    { key: "role", label: "Role", value: (s) => s.role },
    { key: "description", label: "Description", value: (s) => s.description || "" },
    { key: "nodes", label: "Nodes", num: true, value: (s) => (s.nodeIds || []).length },
    { key: "updated", label: "Updated", value: (s) => instant(s.updatedAt) },
    { key: "actions", label: "Actions" },
  ]);
  return (
    pageHead(
      "Sites",
      "Group nodes by where they are, and say which site recovers for which",
      `<button class="btn btn-primary" data-action="create-site">+ Add site</button>`,
    ) +
    card(
      "Sites",
      `<div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${
        data.length
          ? table.rows
              .map(
                (s) =>
                  `<tr><td><div class="resource"><span class="resource-icon">ST</span>${escapeHTML(s.name)}</div></td><td class="${SITE_ROLE_TONES[s.role] || "unknown"}"><i class="dot"></i><span>${SITE_ROLE_LABELS[s.role] || escapeHTML(s.role)}</span></td><td class="muted" data-i18n-skip>${escapeHTML(s.description || "—")}</td><td>${(s.nodeIds || []).length ? `<span data-i18n-skip>${(s.nodeIds || []).map((id) => escapeHTML(nodeName.get(id) || id)).join(", ")}</span>` : '<span class="muted">—</span>'}${siteHiddenNodes(s)}</td><td class="mono muted">${formatWhen(s.updatedAt)}</td><td><button class="btn btn-sm" data-action="edit-site" data-site-id="${escapeHTML(s.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-site" data-target-name="${escapeHTML(s.name || "")}" data-site-id="${escapeHTML(s.id)}">Delete</button></td></tr>`,
              )
              .join("")
          : '<tr><td colspan="6"><div class="empty">No sites</div></td></tr>'
      }</tbody></table></div>`,
    )
  );
}

// Protection groups: which services fail over together, how fast and how
// completely they must come back, and what protects their data.
//
// Nothing on this page is discovered. Every figure here is somebody's answer,
// which is why the page shows where each one came from and what it does not
// meet, rather than a verdict of its own.

// A recovery target in the words an operator reads: the largest unit the
// figure divides into exactly, so 180 minutes is "3 hours" and 90 is
// "90 minutes". The number cannot live in the dictionary, so i18n translates
// the unit around it; see DURATION_WORDS there.
function durationWords(minutes) {
  const value = Number(minutes);
  if (!Number.isFinite(value) || value < 0) return "";
  if (value >= 1440 && value % 1440 === 0) return countedUnit(value / 1440, "day");
  if (value >= 60 && value % 60 === 0) return countedUnit(value / 60, "hour");
  return countedUnit(value, "minute");
}
const countedUnit = (count, unit) => `${Number(count)} ${unit}${count === 1 ? "" : "s"}`;

// A target cell. Zero is an answer -- a recovery point of 0 is continuous
// replication -- and absent is a question nobody has answered yet, so the two
// never read the same.
const targetCell = (minutes) =>
  minutes == null
    ? `<span>Not set</span>`
    : `<span class="mono">${durationWords(minutes)}</span>`;

// What a group's own figures do not meet, as the console says it. The server
// sends the code, the figure and the article; the sentence is written here
// because a sentence with a number in it cannot be translated as a whole.
const FINDING_SENTENCES = {
  rto_required: "No recovery time is set",
  rpo_required: "No recovery point is set",
  rto_over_limit: "The recovery time is longer than this standard allows",
  rpo_over_limit: "The recovery point is longer than this standard allows",
  recovery_site_required: "No recovery site is chosen",
  tier_required: "No tier of this standard is chosen",
  core_tier_mismatch: "The core business marking and the tier do not agree",
};
// A requirement is a document obliging its reader, quoted with the article
// that obliges it. A suggestion is a figure a document proposes, or a silence
// somebody still has to fill. Neither ever blocks a save: a group recording
// what it has today is how a gap becomes visible.
const FINDING_SEVERITIES = {
  requirement: ["critical", "Does not meet a requirement"],
  suggestion: ["warn", "Differs from the chosen tier"],
};

// Where one finding is written down. A citation is not translated.
function findingCitation(source = {}) {
  const article = source.article
    ? `<span class="mono" data-i18n-skip>${escapeHTML(source.article)}</span> `
    : "";
  return `<div class="muted">${article}<span data-i18n-skip>${escapeHTML(source.document || "")}</span></div>`;
}

function findingsCell(group) {
  // A group pinned to a version this server no longer defines is read against
  // nothing: reading it against whatever the newest version says is exactly
  // what pinning prevents.
  if (group.profileKnown === false)
    return `<td class="muted"><span>This group follows a version of its standard this server no longer defines, so nothing is judged.</span></td>`;
  const findings = group.findings || [];
  if (!findings.length) return `<td class="ok"><i class="dot"></i><span>Nothing to answer for</span></td>`;
  return `<td>${findings
    .map((finding) => {
      const [tone, verdict] = FINDING_SEVERITIES[finding.severity] || FINDING_SEVERITIES.suggestion;
      const limit =
        finding.limitMinutes == null
          ? ""
          : `<div class="muted"><span>Limit</span> <span class="mono">${durationWords(finding.limitMinutes)}</span></div>`;
      return `<div class="finding ${tone}"><div><span>${FINDING_SENTENCES[finding.code] || "This group does not meet something its standard asks for"}</span></div><div class="muted"><span>${verdict}</span></div>${limit}${findingCitation(finding.source)}</div>`;
    })
    .join("")}</td>`;
}

// One version of one standard, by id and the version a group pinned. A group
// whose version this server no longer defines falls back to nothing, and the
// page says so rather than quoting figures the group never agreed to.
const criteriaProfile = (id, version) =>
  (state.liveCriteriaProfiles || []).find(
    (profile) => profile.id === id && profile.version === version,
  );
// The newest version of one standard: what a new group is written against.
const latestCriteriaProfile = (id) =>
  (state.liveCriteriaProfiles || [])
    .filter((profile) => profile.id === id)
    .sort((a, b) => Number(a.version) - Number(b.version))
    .at(-1);
// Every standard a group may name, newest version of each, in the order the
// API lists them.
const criteriaProfileChoices = () =>
  [...new Set((state.liveCriteriaProfiles || []).map((profile) => profile.id))]
    .map((id) => latestCriteriaProfile(id))
    .filter(Boolean);

// The tier a group named, as the standard labels it. A customer following
// their own policy types their own, and this server labels none of them.
function tierLabel(profile, tier) {
  if (!tier) return "";
  return profile?.tiers?.find((candidate) => candidate.name === tier)?.label || tier;
}

// What a tier says about one of RTO and RPO: the figure a form fills in, how
// the source writes it, and the article it is written in. Null where the
// standard has no such tier, so nothing is filled in from a guess.
function protectionTierFill(profiles, profileId, version, tierName) {
  const profile = (profiles || []).find(
    (candidate) => candidate.id === profileId && candidate.version === version,
  );
  const tier = profile?.tiers?.find((candidate) => candidate.name === tierName);
  if (!tier) return null;
  return {
    rtoMinutes: tier.rto?.minutes ?? null,
    rpoMinutes: tier.rpo?.minutes ?? null,
    rtoText: tier.rto?.text || "",
    rpoText: tier.rpo?.text || "",
    rtoArticle: tier.rto?.source?.article || "",
    rpoArticle: tier.rpo?.source?.article || "",
  };
}

// What the standard says beside a target field: how the source writes the
// figure, the article it is in, and -- where it names no number -- that this
// one is the operator's to choose.
function targetSource(text, article, known) {
  if (!text && !article) return "";
  const cited = article
    ? ` <span class="mono" data-i18n-skip>${escapeHTML(article)}</span>`
    : "";
  const ours = known
    ? ""
    : ` <span>This standard names no number here, so this one is yours to choose.</span>`;
  return `<div class="field-hint"><span class="mono" data-i18n-skip>${escapeHTML(text)}</span>${cited}</div>${ours ? `<div class="field-hint">${ours.trim()}</div>` : ""}`;
}

// What a group holds and its reader may not name. The server answers the
// services and sources in their scope and a count of the rest, because a
// filtered list with nothing beside it reads as the whole of what the group
// protects -- the wrong thing to believe before a recovery.
function protectionHidden(group) {
  const line = (label, count) =>
    count
      ? `<div class="muted"><span>${label}</span> <span class="mono" data-i18n-skip>${Number(count)}</span></div>`
      : "";
  return (
    line("Services outside your scope", group.hiddenMembers) +
    line("Protection sources outside your scope", group.hiddenSources)
  );
}

const siteNameOf = (id) =>
  (state.liveSites || []).find((site) => site.id === id)?.name || id || "";

// Where a group runs and where it is meant to come back. A group with nowhere
// to go says so: that is the gap an operator most needs to see.
function protectionSitesCell(group) {
  const recovery = group.recoverySiteId
    ? `<span data-i18n-skip>${escapeHTML(siteNameOf(group.recoverySiteId))}</span>`
    : `<span class="warn">Not chosen yet</span>`;
  return `<td><span data-i18n-skip>${escapeHTML(siteNameOf(group.primarySiteId))}</span> <span class="muted" data-i18n-skip>→</span> ${recovery}</td>`;
}

// Whether this group could be recovered if it failed now, as the readiness
// engine last judged it. A group nothing has judged yet is not a group with
// nothing wrong, so it says so rather than reading as ready or as nothing.
const groupReadiness = (id) =>
  (state.liveDrReadiness?.items || []).find((entry) => entry.groupId === id);
// A group nothing has judged sorts with the ones nobody can answer for, which
// is where an operator needs to find it.
const protectionReadinessVerdict = (id) => {
  const judged = groupReadiness(id);
  return judged ? readinessVerdictOf(judged) : "unknown";
};
function protectionReadinessCell(group) {
  const judged = groupReadiness(group.id);
  if (!judged) return `<td><span class="status-pill warn">Not judged yet</span></td>`;
  return `<td><button class="link" data-page="dr-readiness">${readinessPill(readinessVerdictOf(judged))}</button></td>`;
}

function protectionGroupsTable(data) {
  const table = sortedTable("protection-groups", data, [
    { key: "name", label: "Group", value: (g) => g.name },
    { key: "sites", label: "Sites", value: (g) => siteNameOf(g.primarySiteId) },
    {
      key: "readiness",
      label: "Readiness",
      value: (g) => readinessRank(protectionReadinessVerdict(g.id)),
    },
    {
      key: "standard",
      label: "Standard and tier",
      value: (g) => criteriaProfile(g.profileId, g.profileVersion)?.name || g.profileId,
    },
    { key: "rto", label: "Recovery time", num: true, value: (g) => g.rtoMinutes },
    { key: "rpo", label: "Recovery point", num: true, value: (g) => g.rpoMinutes },
    { key: "members", label: "Services", num: true, value: (g) => (g.members || []).length },
    {
      key: "findings",
      label: "What it does not meet",
      num: true,
      value: (g) => (g.findings || []).length,
    },
    { key: "updated", label: "Updated", value: (g) => instant(g.updatedAt) },
    { key: "actions", label: "Actions" },
  ]);
  const row = (g) => {
    const profile = criteriaProfile(g.profileId, g.profileVersion);
    const tier = tierLabel(profile, g.tier);
    return `<tr><td><div class="resource"><span class="resource-icon">PG</span><div data-i18n-skip>${escapeHTML(g.name)}${g.description ? `<div class="muted">${escapeHTML(g.description)}</div>` : ""}</div></div></td>${protectionSitesCell(g)}${protectionReadinessCell(g)}<td><div data-i18n-skip>${escapeHTML(profile?.name || g.profileId || "—")}</div>${tier ? `<div class="muted" data-i18n-skip>${escapeHTML(tier)}</div>` : ""}</td><td class="num">${targetCell(g.rtoMinutes)}</td><td class="num">${targetCell(g.rpoMinutes)}</td><td class="num"><span class="mono" data-i18n-skip>${Number((g.members || []).length)}</span>${protectionHidden(g)}</td>${findingsCell(g)}<td class="mono muted">${formatWhen(g.updatedAt)}</td><td><button class="btn btn-sm" data-action="group-declarers" data-group-id="${escapeHTML(g.id)}" data-target-name="${escapeHTML(g.name || "")}">Who may declare</button> <button class="btn btn-sm" data-action="failover-plan" data-group-id="${escapeHTML(g.id)}" data-target-name="${escapeHTML(g.name || "")}">Failover plan</button> <button class="btn btn-sm" data-action="group-traffic-switch" data-group-id="${escapeHTML(g.id)}" data-target-name="${escapeHTML(g.name || "")}">Traffic switch</button> <button class="btn btn-sm" data-action="group-service-checks" data-group-id="${escapeHTML(g.id)}" data-target-name="${escapeHTML(g.name || "")}">Service checks</button> <button class="btn btn-sm" data-action="edit-protection-group" data-group-id="${escapeHTML(g.id)}">Edit</button> <button class="btn btn-sm btn-danger" data-action="delete-protection-group" data-target-name="${escapeHTML(g.name || "")}" data-group-id="${escapeHTML(g.id)}">Delete</button></td></tr>`;
  };
  return `<div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${
    data.length
      ? table.rows.map(row).join("")
      : '<tr><td colspan="10"><div class="empty">No protection groups</div></td></tr>'
  }</tbody></table></div>`;
}

// Services that hold data and no group protects. This is the first thing a
// customer has to see, so it is on the page rather than behind a filter.
function unprotectedServicesCard() {
  const report = state.liveUnprotectedServices || {};
  const items = report.items || [];
  const unknown = Number(report.unknownNodes || 0);
  // A node that could not answer is not a node with nothing on it, and an
  // operator reading this list has to be able to tell the two apart.
  const partial = unknown
    ? `<div class="warning-box"><span>Some nodes could not answer, so services they hold may be missing from this list.</span> <span>Nodes that could not answer</span> <span class="mono" data-i18n-skip>${Number(unknown)}</span></div>`
    : "";
  // The server answers one page of services. On this list, of all lists, the
  // number left out is itself the news: a customer reading it to find what
  // nothing protects must not take the page for the whole.
  const total = Number(report.total || 0);
  const capped =
    total > items.length
      ? `<div class="warning-box"><span>More services hold data and are in no group than this table lists.</span> <span class="mono">Showing ${Number(items.length)} of ${Number(total)}</span></div>`
      : "";
  const page = pagedList(items, "unprotected-services");
  const row = (x) =>
    `<tr><td><span class="mono" data-i18n-skip>${escapeHTML(x.nodeName || x.nodeId)}</span></td><td><span class="mono" data-i18n-skip>${escapeHTML(x.name)}</span><div class="muted">${kindLabel(x.kind)}</div></td><td>${pathRows(x.dataPaths || []) || (x.database ? `<div><span>Database</span> <span class="mono" data-i18n-skip>${escapeHTML(x.database)}</span></div>` : `<span class="muted">—</span>`)}</td><td><button class="btn btn-sm" data-action="protect-service" data-node-id="${escapeHTML(x.nodeId)}" data-service-name="${escapeHTML(x.name)}">Put in a group</button></td></tr>`;
  return (
    card(
      "Services holding data in no protection group",
      `${partial}${capped}<div class="table-wrap"><table class="table"><thead><tr><th>Node</th><th>Service</th><th>What holds data</th><th>Actions</th></tr></thead><tbody>${
        items.length
          ? page.slice.map(row).join("")
          : '<tr><td colspan="4"><div class="empty">Every service that holds data is in a group</div></td></tr>'
      }</tbody></table></div>${page.bar}`,
    )
  );
}

function protectionGroupsPage() {
  const data = state.liveProtectionGroups || [];
  return (
    pageHead(
      "Protection groups",
      "Say which services fail over together, how fast they must come back, and what protects their data",
      `<button class="btn btn-primary" data-action="create-protection-group">+ Add protection group</button>`,
    ) +
    card("Protection groups", protectionGroupsTable(data)) +
    `<div style="height:12px"></div>` +
    unprotectedServicesCard()
  );
}

// Power fencing: the management controller beside each server, what it says
// about the power, and what cutting it proved. Nothing here is discovered: an
// operator writes the controller down, and the three things it may be asked are
// asked one at a time, by somebody who holds the grant for that one thing.

// The controller recorded for one server, from the list already on screen.
const powerControllerOf = (nodeId) =>
  (state.livePowerControllers || []).find((controller) => controller.nodeId === nodeId) || {};

// The servers this console can see with no controller recorded. A server whose
// power cannot be cut is the thing a recovery finds out about on the worst
// possible day, so it is on the page rather than behind a filter. Only a
// machine has one: a VM or a container is wherever the node that runs it is.
function controllerlessNodes() {
  const recorded = new Set((state.livePowerControllers || []).map((c) => c.nodeId));
  return siteNodes()
    .filter((node) => !recorded.has(node.id))
    .sort((a, b) => String(a.name || a.id).localeCompare(String(b.name || b.id)));
}

// One of the three things a controller may be asked, carried out and answered.
//
// A refusal comes back as the whole attempt rather than as a message: the
// server will not send anything to a controller it cannot tie to this server,
// and what it refused on is exactly what the person in front of it has to read.
// So a 409 carrying an outcome is an answer here, not a failure.
async function powerAttempt(nodeId, path, body) {
  try {
    return await api(`/api/v1/power-controllers/${encodeURIComponent(nodeId)}/${path}`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  } catch (error) {
    if (error.payload?.outcome) return error.payload;
    toast("Request failed", error.message);
    return null;
  }
}

// Cutting a server's power, and switching it back on: a reason, one request,
// and the answer in the same dialog. The answer replaces the question rather
// than opening a second dialog, because what was proven is the whole point of
// having pressed the button, and a toast cannot carry it.
async function powerChange(el, path, opts) {
  const nodeId = el.dataset.nodeId;
  let answered = false;
  modal(
    opts.title,
    opts.body + `<div id="power-result"></div>`,
    opts.confirm,
    opts.danger,
    async () => {
      // The second press closes the dialog. The attempt has already happened,
      // and pressing again must never send a second one.
      if (answered) {
        closeModal();
        await hydrate();
        return true;
      }
      const reason = ($(opts.field)?.value || "").trim();
      if (!reason) {
        toast(opts.missing[0], opts.missing[1]);
        return true;
      }
      const attempt = await powerAttempt(nodeId, path, { reason });
      if (!attempt) return true;
      answered = true;
      setHTML($("#power-result"), fenceAttemptView(attempt));
      $(opts.field).disabled = true;
      $("[data-confirm]").textContent = t("Close");
      return true;
    },
    { wide: true },
  );
}

// Where each server a run touches stands on two people's word that it is off.
//
// Asked only for a run whose procedure has a step that rests on one: every
// other run has nothing to say about anybody's word. Asked once per server,
// because a word is about one server -- somebody who looked at a rack did not
// look at every server in it -- and the name is put beside the id here, where
// the console knows it.
async function loadFenceWords(run) {
  const rests = (run?.steps || []).some(
    (step) => step.operation === "fence.attested" || step.operation === "power.fence",
  );
  if (!run || !rests) {
    state.selectedRunFenceWords = [];
    return;
  }
  const words = [];
  for (const nodeId of run.targetIds || []) {
    try {
      const body = await api(
        `/api/v1/runbook-runs/${encodeURIComponent(run.id)}/fence-attestations?nodeId=${encodeURIComponent(nodeId)}`,
      );
      words.push({ ...body, nodeName: resourceName(nodeId) });
    } catch {
      // A server outside this reader's scope, or a read that failed. The run
      // itself is what the page is for, so the other servers still show.
    }
  }
  state.selectedRunFenceWords = words;
}

// The record the form posts. Both ways of checking a certificate are sent as
// typed: the server clears whichever the chosen way does not use, so a way
// changed and changed back still finds its value where it was left.
//
// There is no secret here and there is no field for one. The two references
// are names of files in the credential directory on the server's own host.
function controllerPayload() {
  return {
    kind: $("#controller-kind").value,
    address: $("#controller-address").value.trim(),
    systemId: $("#controller-system").value.trim(),
    verify: $("#controller-verify").value,
    caRef: $("#controller-ca").value.trim(),
    serverName: $("#controller-server-name").value.trim(),
    pin: $("#controller-pin").value.trim(),
    credentialRef: $("#controller-credential").value.trim(),
    note: $("#controller-note").value,
  };
}

// ---- Where a protection group's traffic goes ----
//
// A group's traffic switch and its service checks are read when somebody asks
// for the group rather than with the rest of the console. A fleet of thirty-five
// thousand resources is not a reason to fetch every group's DNS plan on every
// refresh, and the one group in front of the reader is the only one that matters.

// One textarea read as a list, one entry a line. The repeated parts of a
// switch are written this way rather than as a row of inputs that grows,
// because a line the server will not take comes back as a refusal naming the
// line, which is a smaller thing to read on a disaster day than a form that
// silently dropped a row.
const dialogLines = (id) =>
  ($(id)?.value || "")
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);

// What the form was filled in with. Either half may be absent -- a site that
// moves traffic with a load balancer's API has a request and no DNS, one that
// moves it by name has DNS and no request -- so an empty half is left out
// rather than sent as an empty object the server would have to refuse.
function trafficPayload() {
  const method = $("#traffic-method").value;
  const server = $("#traffic-dns-server").value.trim();
  const body = { note: $("#traffic-note").value };
  if (method) {
    body.webhook = {
      method,
      url: $("#traffic-url").value.trim(),
      trustMode: $("#traffic-trust").value,
      caRef: $("#traffic-ca").value.trim(),
      pin: $("#traffic-pin").value.trim(),
      serverName: $("#traffic-server-name").value.trim(),
      headers: dialogLines("#traffic-headers").map((line) => {
        const [name = "", credentialRef = "", field = ""] = line.split(/\s+/);
        return { name, credentialRef, field };
      }),
      bodyTemplate: $("#traffic-body").value,
      timeoutSeconds: Number($("#traffic-webhook-timeout").value || 0),
    };
  }
  if (server) {
    body.dns = {
      server,
      zone: $("#traffic-zone").value.trim(),
      tsigRef: $("#traffic-tsig").value.trim(),
      records: dialogLines("#traffic-records").map((line) => {
        const [name = "", type = "", value = "", ttl = "0"] = line.split(/\s+/);
        return { name, type, value, ttl: Number(ttl) || 0 };
      }),
      resolvers: dialogLines("#traffic-resolvers"),
      timeoutSeconds: Number($("#traffic-dns-timeout").value || 0),
    };
  }
  return body;
}

const trafficPath = (groupId, tail = "") =>
  `/api/v1/protection-groups/${encodeURIComponent(groupId)}/traffic-switch${tail}`;

// The switch as the server holds it, null where nothing is written down, and
// undefined where the request itself failed. A group with no switch is the
// ordinary case today, so a 404 is an answer here and not a failure.
async function loadTrafficSwitch(groupId) {
  try {
    return await api(trafficPath(groupId));
  } catch (error) {
    if (error.status === 404) return null;
    toast("Request failed", error.message);
    return undefined;
  }
}

async function openTrafficSwitch(groupId, groupName) {
  const body = await loadTrafficSwitch(groupId);
  if (body === undefined) return;
  modal(
    "Where this group's traffic goes",
    trafficSwitchView(body, groupName, groupId),
    "Close",
    false,
    null,
    { wide: true, viewer: true },
  );
  bindDialogActions();
}

// Moving the traffic. The answer replaces the question in the same dialog,
// because what the names answer from outside is the whole point of having
// pressed the button and a toast cannot carry it.
//
// A switch already in flight is refused with 409, and that refusal offers the
// look that settles it and nothing else: the first update may already have
// changed the zone, so it is never sent a second time.
async function switchTrafficNow(groupId, groupName) {
  const body = await loadTrafficSwitch(groupId);
  if (!body) return;
  let answered = false;
  modal(
    "Move this group's traffic now",
    switchTrafficConfirm(body, groupName) + `<div id="traffic-result"></div>`,
    "Move the traffic",
    true,
    async () => {
      // The second press closes the dialog. The update has already been sent,
      // and pressing again must never send another.
      if (answered) {
        closeModal();
        return true;
      }
      const done = (markup) => {
        answered = true;
        setHTML($("#traffic-result"), markup);
        bindDialogActions();
        $("[data-confirm]").textContent = t("Close");
        return true;
      };
      try {
        return done(trafficAttemptView(await api(trafficPath(groupId, "/switch"), { method: "POST" })));
      } catch (error) {
        if (error.code === "traffic_switch_in_flight") {
          return done(
            trafficInFlightView({ ...(body.openAttempt || {}), summary: error.message }, groupId),
          );
        }
        toast("Request failed", error.message);
        return true;
      }
    },
    { wide: true },
  );
}

// ---- How a protection group's services can be proved to answer ----

// The services a group protects, with each node's name beside its id, so a
// card read under pressure names the server rather than only its id.
function groupServiceMembers(groupId) {
  const group = (state.liveProtectionGroups || []).find((g) => g.id === groupId) || {};
  return (group.members || []).map((member) => ({
    nodeId: member.nodeId,
    service: member.service,
    nodeName: resourceName(member.nodeId),
  }));
}

// The checks shown in the open dialog, so Edit and Delete work on the record
// the reader is looking at rather than asking the server for it again.
const serviceCheckOf = (id) => (state.liveServiceChecks || []).find((check) => check.id === id) || {};

async function openServiceChecks(groupId, groupName) {
  try {
    const answer = await api(`/api/v1/service-checks?groupId=${encodeURIComponent(groupId)}`);
    state.liveServiceChecks = answer.items || [];
  } catch (error) {
    toast("Request failed", error.message);
    return;
  }
  state.serviceChecksGroup = { id: groupId, name: groupName };
  modal(
    "How these services can be proved to answer",
    serviceChecksView(state.liveServiceChecks, groupServiceMembers(groupId), groupName, groupId),
    "Close",
    false,
    null,
    { wide: true, viewer: true },
  );
  bindDialogActions();
}

// Which half of the form the kind asks for. The server refuses a block
// belonging to another kind rather than ignoring it, because a block that is
// ignored is an expectation the operator believes is being checked.
function bindCheckKindBlocks() {
  const kind = $("#check-kind");
  if (!kind) return;
  const apply = () => {
    const shown =
      kind.value === "http"
        ? ["http"]
        : kind.value === "postgresql"
          ? ["database", "postgresql"]
          : kind.value === "mysql"
            ? ["database"]
            : [];
    for (const row of $("#modal-root").querySelectorAll("[data-check-block]"))
      row.hidden = !shown.includes(row.dataset.checkBlock);
  };
  kind.onchange = apply;
  apply();
}

// What the form was filled in with. Only the block the chosen kind asks for is
// sent, for the reason above; a tcp check sends neither, because it opens a
// connection and reads nothing.
function serviceCheckPayload() {
  const [nodeId = "", service = ""] = ($("#check-member").value || "").split("|");
  const kind = $("#check-kind").value;
  const trust = {
    mode: $("#check-trust").value,
    caRef: $("#check-ca").value.trim(),
    pin: $("#check-pin").value.trim(),
    serverName: $("#check-server-name").value.trim(),
  };
  const body = {
    nodeId,
    service,
    name: $("#check-name").value.trim(),
    kind,
    address: $("#check-address").value.trim(),
    port: Number($("#check-port").value || 0),
    timeoutSeconds: Number($("#check-timeout").value || 0),
    note: $("#check-note").value,
    disabled: $("#check-disabled").value === "yes",
  };
  if (kind === "http") {
    body.http = {
      method: $("#check-method").value,
      path: $("#check-path").value.trim(),
      acceptStatus: ($("#check-status").value || "")
        .split(",")
        .map((code) => Number(code.trim()))
        .filter((code) => code > 0),
      bodyContains: $("#check-body").value,
      trust,
    };
  } else if (kind === "postgresql" || kind === "mysql") {
    body.database = {
      // MySQL names no database: it connects to the server and reads the
      // server's own settings, and one sent with a name is refused.
      database: kind === "mysql" ? "" : $("#check-database").value.trim(),
      credentialRef: $("#check-credential").value.trim(),
      clientCertificateRef: $("#check-client-certificate").value.trim(),
      trust,
    };
  }
  return body;
}

// A check's declaration, written down or corrected. The dialog it was opened
// from is replaced by the panel afterwards, so the reader sees what they just
// saved among the rest rather than a toast and a stale list.
function serviceCheckForm(title, confirm, check, send) {
  const group = state.serviceChecksGroup || {};
  modal(
    title,
    serviceCheckFields(check, groupServiceMembers(group.id || "")),
    confirm,
    false,
    async () => {
      await send();
      closeModal();
      await openServiceChecks(group.id || "", group.name || "");
      return true;
    },
    { wide: true },
  );
  bindCheckKindBlocks();
}

// DR readiness: for each protection group, whether it could actually be
// recovered if it failed now, and within the target it signed up to. A false
// "ready" is the worst thing this product can do, so every verdict carries the
// evidence it was read from, the document that obliges it -- or that nothing
// does -- and the next step. Nothing here is a verdict of the console's own:
// the server judges, and this page says what it judged and why.

// The verdicts, worst first. This order is this product's own rule, and the
// page says so rather than letting it pass for a standard.
const READINESS_VERDICTS = ["not-recoverable", "unknown", "misses-target", "needs-work", "ready"];
const READINESS_VERDICT_LABELS = {
  "not-recoverable": "Not recoverable",
  unknown: "Cannot tell",
  "misses-target": "Misses the target",
  "needs-work": "Needs work",
  ready: "Ready",
};
// Tones follow the severity each verdict is alerted at: not knowing whether a
// recovery works is as serious as knowing it does not. The words carry the
// verdict on their own, so no reader depends on the colour.
const READINESS_VERDICT_TONES = {
  "not-recoverable": "critical",
  unknown: "critical",
  "misses-target": "warn",
  "needs-work": "warn",
  ready: "ok",
};
// A verdict this console has no label for sorts worst, which is the only safe
// direction for a word nobody here recognises.
const readinessRank = (verdict) => {
  const at = READINESS_VERDICTS.indexOf(verdict);
  return at < 0 ? -1 : at;
};

// The three questions a group is judged against, in the order every screen
// shows them. They are different questions and never one: a replica answers
// the first and not the second.
const READINESS_EVENTS = ["server-failure", "data-damage", "site-disaster"];
const READINESS_EVENT_LABELS = {
  "server-failure": "Server failure",
  "data-damage": "Data damage or deletion",
  "site-disaster": "Site disaster",
};
const READINESS_ITEM_LABELS = {
  coverage: "What is covered",
  freshness: "How recent",
  integrity: "Whether the copy is sound",
  location: "Where the copy is",
  "restore-test": "Restore test",
  "failover-path": "Whether a switchover could run",
  "failover-test": "Whether it has been switched over",
};

// What one rule found, as the console says it. The server sends the code, the
// figures and the evidence; the sentence is written here because a sentence
// with a number in it cannot be translated as a whole, and because an operator
// reading this in Korean must not be handed the server's English.
const READINESS_REASONS = {
  "evidence.agent-not-reporting":
    "This node's agent does not read what protects it, so nothing about it could be read",
  "evidence.no-report": "This node's agent reads what protects it but has sent nothing yet",
  "evidence.report-stale": "The last reading from this node is too old to judge from",
  "evidence.node-offline": "This node's agent is offline, so nothing current was read from it",
  "evidence.clock-skew":
    "This node's clock is ahead of the server's, so no time it reports is trusted",
  "evidence.declaration-missing": "The file that declares what protects this node is not there",
  "evidence.declaration-unsafe":
    "The file that declares what protects this node can be written by anyone, so it was not read",
  "evidence.declaration-malformed":
    "The file that declares what protects this node could not be read",
  "evidence.source-not-reported":
    "This group names something that protects it, and the node reported nothing about it",
  "evidence.source-unreadable": "The node could not read what this protection source did",
  "evidence.source-errored":
    "The tool listed this source's copies and reported an error about the repository itself alongside them",
  "evidence.services-unreadable":
    "What this node runs could not be read, so what is covered is unknown",
  // The same sentence the protection group page shows for a pinned version
  // this server lost: reading a group against figures it never agreed to is
  // exactly what pinning prevents.
  "evidence.profile-unknown":
    "This group follows a version of its standard this server no longer defines, so nothing is judged.",
  "coverage.no-sources": "This group names nothing that protects its data",
  "coverage.data-path-uncovered":
    "Nothing usable protects a place this service keeps its data",
  "coverage.config-path-uncovered":
    "Nothing protects a place this service keeps its configuration",
  "coverage.data-directory-unknown":
    "Nothing found where this service keeps its data, so whether it is covered is unknown",
  "coverage.member-missing": "This group names a service the node does not report",
  "coverage.replica-only":
    "Only a replica covers this service, and a replica copies a deletion as fast as it copies anything else",
  "coverage.replica-delayed-only":
    "Only a deliberately delayed replica covers this service, which holds a deletion off for the length of its delay and is not a point anybody can restore to",
  "coverage.nothing-to-check":
    "No member of this group names a data path, a configuration path or a database, so there was nothing to check for cover",
  "coverage.source-other":
    "The only thing covering this service is outside KloudView, so nothing here can read whether it worked",
  "freshness.no-rpo":
    "This group has not said how much recent data a recovery may lose, so there is nothing to judge the newest copy against",
  "freshness.no-usable-copy":
    "There is no copy and no caught-up replica this service could be recovered from",
  "freshness.over-rpo":
    "The newest thing this service could be recovered from is older than this group allows",
  "freshness.archive-off":
    "This database is not keeping its write-ahead log, so between copies there is no moment to go back to",
  "freshness.archive-stalled":
    "WAL archiving is on and has recorded no archived segment for longer than this group allows, which is what a hung archiver and an unwritten database look like alike",
  "freshness.point-in-future":
    "The newest recovery point for this member is dated in the future, so nothing here says how old the newest real one is",
  "freshness.archive-failing":
    "This database's write-ahead log is failing to archive, so the moments between copies are being lost",
  "freshness.no-point-in-time":
    "Nothing proves this database's write-ahead log is being kept, so the newest copy is the only moment to go back to",
  "freshness.binary-log-off":
    "This database's binary log is off, so between copies there is no moment to go back to",
  "freshness.commit-not-durable":
    "This database acknowledges commits it has not yet written to disk, so losing the host loses transactions the application was told had succeeded",
  "freshness.point-approximate":
    "This copy records only when it finished, and its tool copies files while they are changing, so the moment a recovery would land on is earlier than the time shown",
  "freshness.rpo-zero-asynchronous":
    "This group allows no data loss at all, and its standby replicates asynchronously, which can never promise that however small the delay is now",
  "freshness.survival-unknown":
    "A newer copy exists and nothing records where it is kept, so whether this event leaves it behind is not known: the recovery point shown is the older one that certainly survives",
  "freshness.result-file-stale":
    "A backup wrote its last result longer ago than the window the operator themselves declared for it, which is evidence it stopped running",
  "integrity.none-verified": "No copy of this source has been checked against what it holds",
  "integrity.verification-stale":
    "The newest copy of this source that was read back was read back longer ago than a copy should go unverified",
  "integrity.latest-failed": "The newest copy of this source failed its own check",
  "integrity.no-copies":
    "This source was read and holds no copies at all, so there is nothing whose soundness could be checked",
  "integrity.verification-failed":
    "A copy of this source was read back, the read-back failed, and no copy of it has ever been read back successfully",
  "integrity.size-unknown":
    "The newest usable copy of this source reports no size, so nothing says whether it holds as much as the copies before it",
  "integrity.size-history-truncated":
    "This source holds more copies than the agent reported, so the earlier sizes needed to judge the newest one may be among those left out",
  "integrity.size-drop": "The newest copy is far smaller than the copies before it",
  "copy.undated":
    "A copy of this source does not say when it finished, so it cannot be counted as a recovery point",
  "copy.failed": "A copy of this source failed",
  "copy.errored":
    "The tool recorded an error against this copy, whatever it recorded as its result",
  "copy.result-unrecognised":
    "A copy's result is a word this product does not recognise, so it says neither that the copy worked nor that it failed",
  "copy.covers-elsewhere":
    "A copy states what it would restore, and what it states does not include the data this source is declared to protect",
  "copy.size-zero": "A copy of this source holds nothing",
  "copy.future-dated":
    "A copy of this source is dated later than the node's own clock, so no time on it is trusted",
  "copy.base-missing":
    "This copy is an increment on a full copy that is not there, so it cannot be restored on its own",
  "copy.chain-broken":
    "This copy is an increment that starts where no copy beside it ends, so the chain it continues has a gap and it restores nothing past that gap",
  "replica.disconnected":
    "This standby is not connected to its primary, so it is not following it any more",
  "replica.catching-up":
    "The primary says this standby is not streaming yet, so it is not keeping up whatever its byte counts say",
  "replica.identity-mismatch":
    "This standby is a copy of a different database from the one it is meant to protect",
  "replica.absent": "The primary reports no standby by this name",
  "replica.point-unknown":
    "Nothing in the evidence places this standby's recovery point in time, so how much a failover would lose is not known",
  "replica.semisync-fallen-back":
    "Semi-synchronous replication is switched on for this database and it is waiting for no replica, so a guarantee somebody configured is not being kept and nothing said so",
  "replica.membership-unread":
    "This database is in a Group Replication group or a Galera cluster and its membership could not be read, so what replicates it is not known",
  "replica.membership-degraded":
    "This database is a member of a group or cluster and is not in the state that group calls fully joined, so it is neither replicating normally nor absent from the group",
  "location.off-server-unknown":
    "Every usable copy of this service is on the server that runs it, and nothing says a copy is kept anywhere else",
  "location.member-site-unknown":
    "Nothing records which site this member is at, so nothing can say any copy of it is kept at another one",
  "location.off-site-unknown":
    "Nothing says a copy of this service is kept at another site",
  "location.same-site":
    "Every copy that says where it is kept names this service's own site",
  "restore-test.not-recorded":
    "Nothing has read a copy of this group back, so whether a restore works, and how long it takes, is not known",
  "restore-test.failed":
    "A copy of this group was read back and did not come back: the restore drill failed",
  "restore-test.unreadable":
    "This group's restore drill records did not read back, so what the last drill came to is not known here",
  "restore-test.left-data-behind":
    "A restore drill left the data it restored on the host, and that data is a copy of real customer data",
  "restore-test.stale":
    "The last restore drill that worked is older than a month, so what it proved is about a setup that may have moved on",
  "restore-test.setup-changed":
    "The last restore drill that worked no longer describes what this group holds now",
  "restore-test.primary-site-only":
    "Every restore drill that worked ran beside the primary, so nothing says the recovery site can read these copies",
  "restore-test.slower-than-the-target":
    "Restoring this group took longer than its own recovery time target, and that is the restore alone",
  "restore-test.point-not-measured":
    "The restore reached a write-ahead log position the restored database could put no time against",
  "failover-path.not-read":
    "This server has not yet worked out whether a switchover of this group could run",
  "failover-path.unreadable":
    "This group's switchover plan could not be built, so what stands in the way of one is not known",
  "failover-path.cannot-run":
    "This group's own switchover plan has something blocking in it, so a switchover of it would refuse to start",
  "failover-path.gaps":
    "A switchover of this group could run, with things its own plan says are still open",
  "failover-drill.unreadable":
    "This group's switchover records did not read back, so what the last switch came to is not known here",
  "failover-drill.not-recorded":
    "Nothing records this group ever having been switched over to its recovery side",
  "failover-drill.unsettled":
    "This group's last switch was carried out with a server never stopped from writing, so whether two servers wrote to one set of data is not known",
  "failover-drill.failed":
    "This group's last switch did not get to the end",
  "failover-drill.service-not-proven":
    "This group's last switch finished without anything confirming the service answered afterwards, so it measured no recovery time",
  "failover-drill.stale":
    "This group's last switch that stood as a proof is more than a year old",
  "failover-drill.only-attested":
    "Every server in this group's last switch was settled on two people's word and none was read back off, so cutting the power has not been rehearsed",
  "failover-drill.no-way-back":
    "This group was switched over and nothing records it coming back, so the way home is unproven and what was written on the recovery side is still only there",
  "failover-drill.loss-not-measured":
    "This group's last switch read no position off the standby before promoting it, so it says nothing about how much data a real switch would lose",
  "failover-drill.slower-than-the-target":
    "Switching this group over took longer than the recovery time it set, measured from the declaration to the service being confirmed normal",
};

// What to do about it, one per rule. Written here for the same reason the
// reasons are: the server's own next step cannot be translated.
const READINESS_NEXT_STEPS = {
  "evidence.agent-not-reporting": "Update the agent on this node to one that reads what protects it.",
  "evidence.no-report": "Wait for this node's next report, or check its agent is running.",
  "evidence.report-stale": "Check the agent on this node is running and reaching the server.",
  "evidence.node-offline": "Bring this node's agent back online.",
  "evidence.clock-skew": "Put this node's clock back in step with the server's.",
  "evidence.declaration-missing": "Write the protection declaration file on this node.",
  "evidence.declaration-unsafe":
    "Let only root write the protection declaration file on this node.",
  "evidence.declaration-malformed":
    "Fix the protection declaration file on this node so it can be read.",
  "evidence.source-not-reported":
    "Check the tool named here runs on this node and records what it did.",
  "evidence.source-errored":
    "Read the error the tool reported. A repository that lists copies and reports a problem is reporting a problem: the list is not an answer to it.",
  "evidence.source-unreadable":
    "Read the reason below on the node, and make this source readable.",
  "evidence.services-unreadable":
    "Check the agent on this node is running and reading its services.",
  "evidence.profile-unknown":
    "Move this group to a version of its standard this server defines.",
  "coverage.no-sources":
    "Record what protects this group's data: a backup, a replica, or something outside KloudView.",
  "coverage.data-path-uncovered":
    "Cover this path with a backup or a replica, and record it on the group.",
  "coverage.config-path-uncovered":
    "Cover this configuration path with a backup, and record it on the group.",
  "coverage.data-directory-unknown":
    "Say where this service keeps its data, on the service or on the group.",
  "coverage.member-missing":
    "Check this service still exists on the node, or take it out of the group.",
  "coverage.replica-only":
    "Add a backup of this service, so there is a copy a deletion does not reach.",
  "coverage.replica-delayed-only":
    "Add a backup of this service. The delay buys time to notice a deletion and stop the replica before it applies one; it does not let anyone pick a moment to go back to, and once the delay has run out the deletion is applied like anything else.",
  "coverage.nothing-to-check":
    "Check that this group holds the members you meant it to, and that their services report their paths. An answer about cover means nothing until something is there to cover.",
  "coverage.source-other":
    "Record how this cover is checked, or add one KloudView can read.",
  "freshness.no-rpo": "Set this group's recovery point.",
  "freshness.no-usable-copy":
    "Make a copy of this service's data, and check that it finished.",
  "freshness.over-rpo":
    "Copy this service's data more often, or loosen the group's recovery point to what is actually met.",
  "freshness.archive-off": "Turn on write-ahead log archiving for this database.",
  "freshness.archive-stalled":
    "Check that archive_command still completes, and compare against whether anything has been written to this database. Setting archive_timeout makes an idle primary archive anyway, which is what tells the two apart.",
  "freshness.point-in-future":
    "Fix the clock on the node that wrote this copy, or on this server. A recovery point dated ahead of now is inside every objective by arithmetic and tells you nothing.",
  "freshness.archive-failing": "Read the archive command's own error on the node, and fix it.",
  "freshness.no-point-in-time":
    "Check write-ahead log archiving is working on this database and is reported here.",
  "freshness.binary-log-off":
    "Turn log_bin on for this database, and keep a copy of the log where the backups are kept. Without it a deletion costs everything written since the last copy, and no replica can be built from this server either.",
  "freshness.commit-not-durable":
    "Set sync_binlog=1 and innodb_flush_log_at_trx_commit=1 on this database. MariaDB ships sync_binlog=0, so this is the default rather than a choice somebody made, and it means an acknowledged commit can go with the machine.",
  "freshness.point-approximate":
    "Record when this copy started. A tool that copies files copies them as they were when it began, so that is the moment a recovery lands on, and nothing here says how long the run took.",
  "freshness.rpo-zero-asynchronous":
    "Make this standby synchronous, or set a recovery point this group can meet. An asynchronous standby loses whatever the primary had not yet sent, and nothing makes that nothing.",
  "freshness.survival-unknown":
    "Record where this copy is kept, by site at least. A repository read from a server looks the same whether it is that server's own disk or a mount at another site, and that difference is the whole question this event asks.",
  "freshness.result-file-stale":
    "Check whether this backup is still running. Its own declaration says how often it should write a result, and it has not written one inside that window.",
  "integrity.none-verified": "Verify a copy of this source, and keep the record of it.",
  "integrity.verification-stale":
    "Verify a copy of this source again and record the result. A copy that restored a year ago is not evidence that today's copy restores.",
  "integrity.latest-failed":
    "Read this source's own log on the node, and make a copy that passes.",
  "integrity.no-copies":
    "Find out why this repository is empty. Whether its copies would restore is a question with no answer here, and the freshness of this group says what the emptiness costs.",
  "integrity.verification-failed":
    "Treat this repository as holding nothing you can restore until a read-back of it passes. A failed verification is the tool telling you the copy does not restore, which is worse news than never having tried.",
  "integrity.size-unknown":
    "Check why the tool reports no size for this copy. A copy of unknown size cannot be compared against the ones before it, which is how a backup that silently stopped including something is caught.",
  "integrity.size-history-truncated":
    "Reduce the retention this source reports, or read the repository directly, if you need the size comparison. This is a limit of what was read, not a finding about the repository.",
  "integrity.size-drop":
    "Check what this source copied, and whether it is still copying everything.",
  "copy.undated": "Check this source records when each copy finished.",
  "copy.failed": "Read this source's own log on the node, and make a copy that finishes.",
  "copy.errored":
    "Read this copy in the backup tool's own report, where the error was recorded, and take the copy again. Nothing here can tell you what the tool meant by it.",
  "copy.result-unrecognised":
    "Write one of succeeded, success or ok for a copy that worked, or failed, failure, fail, error, aborted, cancelled, canceled, timeout or timed-out for one that did not. Your backup tool's own word is yours to choose, and this product reads these.",
  "copy.size-zero": "Check this source is copying what it is meant to.",
  "copy.covers-elsewhere":
    "Point this source at the data it is declared to protect, or correct what the group says it covers. The tool is restoring something else than the group believes.",
  "copy.future-dated": "Put this node's clock back in step, then make a copy.",
  "copy.base-missing": "Make a full copy of this source, so the increments have a base.",
  "copy.chain-broken":
    "Make a full copy of this source, and find out what removed the copies in between. An increment is applied to its base and to every increment after it, in order, so one copy missing from the middle stops the restore there.",
  "replica.disconnected": "Reconnect this standby to its primary.",
  "replica.catching-up":
    "Wait for the standby to reach streaming, and read its own log if it does not. A standby still starting up or catching up can report nothing behind while holding none of the recent data.",
  "replica.identity-mismatch":
    "Rebuild this standby from the primary it is meant to protect.",
  "replica.absent":
    "Check this standby's name on the primary, and record it as the primary names it.",
  "replica.point-unknown":
    "Read the primary's own replay lag for this standby. A byte distance is not a recovery point, and a standby's own figures cannot show it is receiving late: it has applied everything it received either way.",
  "replica.semisync-fallen-back":
    "Read this database's own error log for the line where it fell back. A source whose replicas stop answering inside the timeout reverts to asynchronous replication by itself, goes on accepting commits, and keeps reporting semi-synchronous replication as enabled for as long as it runs.",
  "replica.membership-unread":
    "Grant the monitoring account the reading its membership needs. A member of either is replicated whether or not it has a replica thread, so a reading that found no replica thread must not be taken for a database nobody replicates.",
  "replica.membership-degraded":
    "Read this member's own state on the node. A member that is recovering, donating or partitioned holds some of the data and serves none of it, and rejoining it is a different operation from failing over to it.",
  "location.off-server-unknown": "Keep a copy off this server, and record where it is kept.",
  "location.member-site-unknown":
    "Record the site of this member's node, and the group's primary site. Until one of them is known, a copy that names its own site cannot be compared against anything.",
  "location.off-site-unknown": "Keep a copy at another site, and record where it is kept.",
  "location.same-site":
    "Keep a copy at a site the same disaster would not reach, and record where it is kept.",
  "restore-test.not-recorded":
    "Run a restore drill of this group and record it. A copy nobody has read back is not a copy anybody has.",
  "restore-test.failed":
    "Read the drill's own reason and fix what it found before anything else. Every other check here reads what a backup tool said about its own files; this one read a copy back.",
  "restore-test.unreadable":
    "Check this server's own logs for what failed to read. A record that cannot be read is neither a drill that failed nor one that passed.",
  "restore-test.left-data-behind":
    "Remove what the drill restored from that host, and check the drill directory by hand.",
  "restore-test.stale":
    "Run a restore drill of this group again.",
  "restore-test.setup-changed":
    "Run a restore drill against the setup as it is now. A drill is evidence about the version, the tool and the amount of data it ran against.",
  "restore-test.primary-site-only":
    "Run a restore drill on a host at the recovery site.",
  "restore-test.slower-than-the-target":
    "Either shorten the restore, or raise the target to one this restore can meet. Deciding, approving, switching over and checking the service all still come after it.",
  "restore-test.point-not-measured":
    "Nothing is wrong on the host. Read this beside the freshness check: the drill proves the copy restores, and the recovery point comes from the backup's own records.",
  "failover-path.not-read":
    "Wait for the next round. This server reads every group's switchover plan on its own slower one; to see it now, open this group's failover plan.",
  "failover-path.unreadable":
    "Open this group's failover plan and read what it says. A plan that cannot be built is a group this product cannot answer for.",
  "failover-path.cannot-run":
    "Open this group's failover plan and close what it lists as blocking. Until then the recovery time this group promised rests on a switchover that would refuse to start.",
  "failover-path.gaps":
    "Open this group's failover plan and close what it lists. Each one is a step somebody would be doing by hand in the middle of a recovery.",
  "failover-drill.unreadable":
    "Check the server's own logs for what failed to read. A record that cannot be read is neither a switch that worked nor one that did not.",
  "failover-drill.not-recorded":
    "Declare a drill of this group, have a second person approve it, switch it over for real and bring it back. A recovery site nobody has ever served from is a recovery site nobody knows about.",
  "failover-drill.unsettled":
    "Open that switch's own record and find out what that server was doing. Until somebody says, two servers writing to one set of data cannot be ruled out, and nothing read afterwards would tell it apart from a clean switch.",
  "failover-drill.failed":
    "Open the switch's own record, step by step, and fix what stopped it. This is the only check on this page where somebody actually tried to recover this group.",
  "failover-drill.service-not-proven":
    "Record a service check for this group's members, reachable from outside every host, and switch over again. The recovery time is measured to the moment the service is confirmed normal, and without that moment there is no figure.",
  "failover-drill.stale":
    "Declare another drill of this group and switch it over. Both documents that ask for a real switch ask for one every year.",
  "failover-drill.only-attested":
    "Record a power controller for the hosts that would be stopped, and use it in the next drill. Two people's word is the settlement left when a controller is dead, and a drill that only ever used it has rehearsed the paperwork and not the fence.",
  "failover-drill.no-way-back":
    "Rebuild the old side as a standby from the side that took over, then run this group's failback and let it finish. Until it does, what was written at the recovery site is only there.",
  "failover-drill.loss-not-measured":
    "Nothing is wrong on the hosts. Read this beside the freshness check: a switch that did not read the standby's position says nothing about what a real one would lose.",
  "failover-drill.slower-than-the-target":
    "Open the switch's own record for where the time went -- the minutes spent waiting for a person are usually most of it -- or raise the target to one this group can meet.",
};

// What this product cannot answer yet. Listed on every group and never counted
// as passed: a check nobody runs that reads as a pass is the one thing this
// product must never do.
const READINESS_UNCHECKED = {
  "unchecked.deletion-protection":
    "Whether a copy can be deleted or expired early is not read yet.",
  "unchecked.encryption-keys":
    "Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet.",
  "unchecked.capacity":
    "Whether the recovery site has the capacity to run these services is not read yet.",
  "unchecked.config-drift":
    "Whether the recovery side's configuration still matches the primary's is not read yet.",
};

// The numbers a reason is about, in the order they are shown: the name the
// server sends them under, the words beside them, and the unit they are in. A
// figure this console has no row for is left out: a bare number nobody can
// read is worse than no number.
//
// The unit is written down here rather than worked out in the renderer,
// because a figure added without one fell through to minutes, which is how a
// byte count or a server setting came to be shown as a length of time.
const READINESS_FIGURES = [
  ["ageMinutes", "Age of the newest recovery point", "minutes"],
  ["rpoMinutes", "Recovery point objective", "minutes"],
  ["limitMinutes", "Limit", "minutes"],
  ["sizeBytes", "Size of the newest copy", "bytes"],
  ["earlierSizeBytes", "Usual size of the earlier copies", "bytes"],
  ["delaySeconds", "Deliberate delay of this replica", "seconds"],
  // How far a replica is behind, in the unit its engine measures it in. MySQL
  // and MariaDB count transactions, because nothing in either engine says how
  // many bytes lie between two global transaction identifiers. The two are
  // never converted into one another, so each has a row of its own and words
  // of its own; a reading that gives both shows both.
  ["behindBytes", "Distance behind its primary", "bytes"],
  ["behindTransactions", "Distance behind its source", "transactions"],
  // A server's own setting, under the name the server knows it by. An
  // identifier reads the same in both languages, so it is not translated; the
  // sentence above it and the next step below it carry what it means.
  ["syncBinlog", "sync_binlog", "setting"],
  ["innodbFlushLogAtTrxCommit", "innodb_flush_log_at_trx_commit", "setting"],
];

// How a figure of each unit is written. A setting is a value the server was
// given rather than a quantity of anything, so it is shown as the number it is.
const READINESS_FIGURE_UNITS = {
  minutes: durationWords,
  seconds: formatSpan,
  bytes: formatBytes,
  transactions: (value) => countedUnit(value, "transaction"),
  setting: String,
};
// What one piece of evidence was read from.
// The stages a drill times, in the order they happen. A total that is not the
// sum of the others is not an error: the host measures each stage itself.
const DRILL_STAGES = ["prepare", "restore", "recover", "start", "checks", "cleanup", "total"];
const DRILL_STAGE_TEXT = {
  prepare: "Preparing the directory",
  restore: "Restoring",
  recover: "Finishing recovery",
  start: "Starting",
  checks: "Checking",
  cleanup: "Removing it again",
  total: "In all",
};
// What a drill left behind, in the words an operator acts on.
const DRILL_CLEANUP_TEXT = {
  removed: "Removed",
  failed: "Still on the host",
  unknown: "Not known",
};

const READINESS_EVIDENCE_KINDS = {
  "protection-report": "Protection report",
  "backup-copy": "Backup copy",
  replica: "Replica",
  archive: "Archive",
  declaration: "Declaration",
  service: "Service",
  group: "Protection group",
  agent: "Agent",
  drill: "Restore drill",
  failover: "Switchover",
  none: "Nothing was read",
};

// A verdict with no word at all would be a pill carrying only its colour, which
// is the one thing this page may not do -- and a red pill with nothing in it
// reads as decoration rather than as an answer. A missing verdict is reachable
// whenever the body omits the field, so it falls back to the words for "cannot
// tell" rather than to an empty span. An unrecognised but non-empty verdict is
// still shown verbatim and escaped, because hiding the word the server actually
// sent would make the disagreement harder to find, not easier.
const readinessPill = (verdict) =>
  `<span class="status-pill ${READINESS_VERDICT_TONES[verdict] || "critical"}">${
    READINESS_VERDICT_LABELS[verdict] ||
    (verdict ? escapeHTML(verdict) : READINESS_VERDICT_LABELS.unknown)
  }</span>`;

// A group the evaluation job has not reached is not a group with nothing
// wrong. Whatever verdict travels with it, this page reads it as "cannot
// tell", because the one thing this product must never do is show a recovery
// nobody has judged as one somebody has.
const readinessVerdictOf = (group) =>
  group.status === "evaluated" ? group.verdict : "unknown";
const readinessEventVerdict = (group, name) => {
  if (group.status !== "evaluated") return "unknown";
  const found = (group.events || []).find((entry) => entry.event === name);
  return found ? found.verdict : "unknown";
};

const readinessFigureRows = (figures = {}) =>
  READINESS_FIGURES.filter(([name]) => figures[name] != null)
    .map(
      ([name, label, unit]) =>
        `<div class="muted"><span${
          unit === "setting" ? ` class="mono" data-i18n-skip` : ""
        }>${label}</span> <span class="mono">${READINESS_FIGURE_UNITS[unit](
          Number(figures[name]),
        )}</span></div>`,
    )
    .join("");

// One thing the verdict was read from, with its time and where it came from, so
// a reader can check the verdict without rerunning anything.
const readinessEvidenceRows = (evidence) =>
  (evidence || [])
    .map((piece) => {
      const name = piece.name
        ? ` <span class="mono" data-i18n-skip>${escapeHTML(piece.name)}</span>`
        : "";
      const read = piece.source
        ? `<div class="muted"><span>Read from</span> <span class="mono" data-i18n-skip>${escapeHTML(piece.source)}</span></div>`
        : "";
      const when = piece.observedAt
        ? `<div class="muted"><span>Observed</span> <span class="mono">${formatDateTime(piece.observedAt)}</span></div>`
        : piece.receivedAt
          ? `<div class="muted"><span>Received</span> <span class="mono">${formatDateTime(piece.receivedAt)}</span></div>`
          : "";
      const detail = piece.detail
        ? `<div class="muted mono wrap-any" data-i18n-skip>${escapeHTML(piece.detail)}</div>`
        : "";
      return `<div class="muted"><span>Evidence</span> <span>${
        READINESS_EVIDENCE_KINDS[piece.kind] || escapeHTML(piece.kind || "")
      }</span>${name}</div>${read}${when}${detail}`;
    })
    .join("");

// What makes a rule more than this product's opinion. A rule with no document
// behind it says so, in those words: borrowing authority this product does not
// have is the same lie as a false "ready".
const readinessBasisRows = (basis) => {
  const all = basis || [];
  const cited = all.filter((entry) => entry.document);
  const own = all.length === 0 || all.length > cited.length;
  return (
    cited
      .map(
        (entry) =>
          `<div class="muted">${
            entry.article
              ? `<span class="mono" data-i18n-skip>${escapeHTML(entry.article)}</span> `
              : ""
          }<span data-i18n-skip>${escapeHTML(entry.document)}</span></div>`,
      )
      .join("") + (own ? `<div class="muted"><span>This product's own rule</span></div>` : "")
  );
};

function readinessFinding(finding) {
  const reason = READINESS_REASONS[finding.code];
  const next = READINESS_NEXT_STEPS[finding.code];
  return `<div class="finding ${READINESS_VERDICT_TONES[finding.verdict] || "critical"}"><div><span${
    reason ? "" : " data-i18n-skip"
  }>${reason || escapeHTML(finding.reason || "")}</span></div>${
    finding.subject
      ? `<div class="muted"><span>What it is about</span> <span class="mono" data-i18n-skip>${escapeHTML(finding.subject)}</span></div>`
      : ""
  }${readinessFigureRows(finding.figures)}${readinessEvidenceRows(
    finding.evidence,
  )}${readinessBasisRows(finding.basis)}<div class="muted"><span>Next step</span> <span${
    next ? "" : " data-i18n-skip"
  }>${next || escapeHTML(finding.nextStep || "")}</span></div>${
    finding.since
      ? `<div class="muted"><span>Since when</span> <span class="mono">${formatDateTime(finding.since)}</span></div>`
      : ""
  }</div>`;
}

// One item of one event: its verdict, then every rule that fired under it. An
// item nothing fired on keeps its row, so a reader can see it was asked.
const readinessItemBlock = (entry) =>
  `<div class="spec"><label>${
    READINESS_ITEM_LABELS[entry.item] || escapeHTML(entry.item || "")
  }</label>${readinessPill(entry.verdict)}${(entry.findings || [])
    .map(readinessFinding)
    .join("")}</div>`;

const readinessEventBlock = (group, name) => {
  const found = (group.events || []).find((entry) => entry.event === name);
  const items = found ? found.items || [] : [];
  return `<div class="section-label"><span>${
    READINESS_EVENT_LABELS[name]
  }</span> ${readinessPill(readinessEventVerdict(group, name))}</div>${
    items.length
      ? items.map(readinessItemBlock).join("")
      : `<div class="empty">Nothing has been judged for this group yet</div>`
  }`;
};

// What a group's verdict was read from, unfolded under its row: the fencing
// rule first, then each event with its items and their findings, then what this
// product cannot answer yet.
function readinessDetail(group) {
  // A verdict a reader sees only part of is still the group's real verdict.
  // They are told in words that part of the reason is outside their scope, and
  // nothing about a node they may not see -- name, id or path -- reaches them.
  const hidden =
    group.fullyVisible === false
      ? `<div class="warning-box"><span>Part of the reason for this verdict is outside your scope</span> <span>Findings outside your scope</span> <span class="mono" data-i18n-skip>${Number(group.hiddenFindings || 0)}</span></div>`
      : "";
  const notChecked = (group.notChecked || [])
    .map(
      (entry) =>
        `<div class="finding"><div><span${
          READINESS_UNCHECKED[entry.code] ? "" : " data-i18n-skip"
        }>${READINESS_UNCHECKED[entry.code] || escapeHTML(entry.text || "")}</span></div>${readinessBasisRows(
          entry.basis,
        )}</div>`,
    )
    .join("");
  return `<div class="card-body"><div><button class="btn btn-sm" data-dr-report="group" data-report-id="${escapeHTML(
    group.groupId,
  )}">Readiness report</button></div>${readinessDueBlock(group)}<div class="field-hint"><span>A restore drill reads one backup back on a host and measures it</span> <span>It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.</span></div>${hidden}${readinessDrillTable(group.groupId)}${READINESS_EVENTS.map(
    (name) => readinessEventBlock(group, name),
  ).join("")}<div class="section-label" data-dr-unchecked><span>Not checked yet</span></div><div class="field-hint"><span>Ready means every check this product makes passes. It does not mean this group will recover: these are not checked at all and are never counted as passing.</span></div>${notChecked}</div>`;
}

// When this group's next real switchover drill falls due.
//
// It is above everything else on the unfolded row, and it is the only thing on
// this page about a date in the future. Everything else is a judgement about
// now; this is an obligation with a deadline, and an operator who has to work
// out "a year after the last one" themselves is an operator who works it out
// wrong once.
//
// A group whose own profile asks for no real switch has no block here at all,
// rather than an empty one: 행정안전부고시 제20조제1항 asks an A3 or A4 system
// for a tabletop instead, and this product records no tabletops.
function readinessDueBlock(group) {
  const due = group.due || [];
  if (due.length === 0) return "";
  return due
    .map((entry) => {
      // No date at all is a group nothing has ever switched over. There is
      // nothing to count a year from, so it is open rather than late on some
      // invented day.
      const when = entry.dueAt
        ? `<span class="mono" data-i18n-skip>${formatDateTime(entry.dueAt)}</span>${
            entry.daysLeft === undefined || entry.daysLeft === null
              ? ""
              : ` <span class="mono" data-i18n-skip>${Math.abs(Number(entry.daysLeft))}</span> <span>${
                  Number(entry.daysLeft) < 0 ? "days overdue" : "days left"
                }</span>`
          }`
        : `<span>No switchover drill has ever been recorded, so there is no date to count a year from</span>`;
      const last = entry.lastAt
        ? `<div><span>Last one that stood as a proof</span> <span class="mono" data-i18n-skip>${formatDateTime(entry.lastAt)}</span></div>`
        : "";
      return `<div class="${entry.overdue ? "warning-box" : "info-box"}" data-dr-due="${escapeHTML(
        entry.code,
      )}"><div><span>${
        entry.overdue ? "A real switchover drill is due now" : "Next real switchover drill due"
      }</span> ${when}</div>${last}<div class="field-hint"><span data-i18n-skip>${escapeHTML(
        entry.text || "",
      )}</span></div>${readinessBasisRows(entry.basis)}</div>`;
    })
    .join("");
}

// One group's restore drills. A read that fails is remembered as a failure,
// because "none recorded" and "could not be read" are different answers and an
// operator must not read the second as the first.
async function loadGroupDrills(groupID) {
  try {
    const answer = await api(`/api/v1/dr-drills?groupId=${encodeURIComponent(groupID)}`);
    state.liveDrills = { ...(state.liveDrills || {}), [groupID]: { items: answer.items || [] } };
  } catch {
    state.liveDrills = { ...(state.liveDrills || {}), [groupID]: { error: true, items: [] } };
  }
  render();
}

// What the restore drills of one group measured, newest first. This is the
// only place the product says how long a restore of this group actually took
// and what was checked about it, so every stage it timed and every check it
// ran is here rather than summarised: an operator deciding whether a target is
// met reads the numbers, not a pill. A group whose drills have not been read
// yet says so rather than reading as a group with none.
function readinessDrillTable(groupID) {
  const loaded = state.liveDrills?.[groupID];
  if (!loaded) {
    return `<div class="section-label"><span>Restore drills</span></div><div class="empty"><span>Reading this group's restore drills</span></div>`;
  }
  if (loaded.error) {
    return `<div class="section-label"><span>Restore drills</span></div><div class="empty"><span>This group's restore drills could not be read</span></div>`;
  }
  if (!loaded.items.length) {
    return `<div class="section-label"><span>Restore drills</span></div><div class="empty"><span>No restore drill has been recorded for this group</span></div>`;
  }
  const rows = loaded.items
    .map(({ drill, passed }) => {
      const stages = DRILL_STAGES.filter((stage) => Number.isFinite(Number(drill.seconds?.[stage])))
        .map(
          (stage) =>
            `<div class="muted"><span>${DRILL_STAGE_TEXT[stage]}</span> <span class="mono">${escapeHTML(
              formatSpan(Number(drill.seconds[stage])),
            )}</span></div>`,
        )
        .join("");
      const checks = (drill.checks || [])
        .map(
          (check) =>
            `<div class="finding ${check.passed ? "" : "bad"}"><div><span class="mono" data-i18n-skip>${escapeHTML(
              check.check,
            )}</span> ${check.passed ? "<span>Passed</span>" : "<span>Failed</span>"}</div><div class="muted wrap-any" data-i18n-skip>${escapeHTML(
              check.detail || "",
            )}</div></div>`,
        )
        .join("");
      // What the drill left behind is its own column, never folded into the
      // verdict: a drill that restored a bank's ledger and left it on the host
      // is the one outcome an operator has to act on today.
      const cleanup =
        drill.cleanup === "removed"
          ? `<span class="status-pill ok">Removed</span>`
          : `<span class="status-pill bad">${escapeHTML(DRILL_CLEANUP_TEXT[drill.cleanup] || drill.cleanup || "")}</span>`;
      const point = drill.pointAt
        ? `<div class="muted"><span>Restored up to</span> <span class="mono">${formatDateTime(drill.pointAt)}</span></div>`
        : `<div class="muted"><span>The restored database put no time against the point it reached</span></div>`;
      // Whether a copy of real customer data could be restored at all is a
      // question this product asks and does not answer: see the server's
      // dr_drill_customer_data.go. What it shows here is the answer the person
      // who asked for the drill gave, in their words -- and, where the group's
      // profile asks for one and the record carries none, that it is missing.
      // A record with neither line is a group the rule does not speak to.
      const basis = drill.customerDataBasis
        ? `<div class="muted wrap-any"><span>Basis for restoring customer data (제13조제1항제8호)</span> <span data-i18n-skip>${escapeHTML(
            drill.customerDataBasis,
          )}</span></div>`
        : drill.customerDataBasisRequired
          ? `<div class="critical wrap-any"><span>No basis for restoring customer data was recorded (제13조제1항제8호)</span></div>`
          : "";
      return `<tr><td class="row-head"><span class="mono" data-i18n-skip>${escapeHTML(
        drill.drill || "",
      )}</span><div class="muted"><span class="mono" data-i18n-skip>${escapeHTML(drill.tool || "")}</span> <span class="mono" data-i18n-skip>${escapeHTML(
        drill.copy || "",
      )}</span></div>${basis}<button class="btn btn-sm" data-dr-report="restore" data-report-id="${escapeHTML(
        drill.id,
      )}">Report</button></td><td>${
        passed ? `<span class="status-pill ok">Passed</span>` : `<span class="status-pill bad">Failed</span>`
      }${
        drill.reason ? `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(drill.reason)}</div>` : ""
      }</td><td class="mono">${formatDateTime(drill.startedAt)}</td><td><span class="mono" data-i18n-skip>${escapeHTML(
        drill.nodeName || drill.nodeID || "",
      )}</span>${
        drill.onRecoverySite
          ? `<div class="muted"><span>At the recovery site</span></div>`
          : `<div class="muted"><span>Not at the recovery site</span></div>`
      }</td><td>${stages}${point}</td><td>${cleanup}${
        drill.cleanupProof
          ? `<div class="muted wrap-any" data-i18n-skip>${escapeHTML(drill.cleanupProof)}</div>`
          : ""
      }</td><td>${checks}</td></tr>`;
    })
    .join("");
  return `<div class="section-label"><span>Restore drills</span></div><div class="table-wrap"><table class="table"><thead><tr><th>Drill</th><th>Result</th><th>Started</th><th>Host</th><th>Measured</th><th>What it left behind</th><th>Checks</th></tr></thead><tbody>${rows}</tbody></table></div>`;
}

// Worst first, because a manager reads the list top down and stops at the first
// row: the group in the most trouble has to be that row.
const readinessWorstFirst = (groups) =>
  [...groups].sort(
    (a, b) =>
      readinessRank(readinessVerdictOf(a)) - readinessRank(readinessVerdictOf(b)) ||
      String(a.groupName).localeCompare(String(b.groupName)),
  );

function readinessGroupsTable(groups) {
  const table = sortedTable("dr-readiness", groups, [
    { key: "group", label: "Group", value: (g) => g.groupName },
    { key: "verdict", label: "Overall", value: (g) => readinessRank(readinessVerdictOf(g)) },
    ...READINESS_EVENTS.map((name) => ({
      key: name,
      label: READINESS_EVENT_LABELS[name],
      value: (g) => readinessRank(readinessEventVerdict(g, name)),
    })),
    { key: "since", label: "Since when", value: (g) => instant(g.since) },
    { key: "evidence", label: "Evidence" },
  ]);
  const row = (g) => {
    const open = state.drReadinessExpanded.has(g.groupId);
    return (
      `<tr data-dr-group="${escapeHTML(g.groupId)}"><td class="row-head"><span data-i18n-skip>${escapeHTML(
        g.groupName || g.groupId,
      )}</span></td><td>${readinessPill(readinessVerdictOf(g))}${
        g.status === "evaluated" ? "" : `<span class="status-pill warn">Not judged yet</span>`
      }</td>${READINESS_EVENTS.map(
        (name) => `<td>${readinessPill(readinessEventVerdict(g, name))}</td>`,
      ).join("")}<td class="mono muted">${formatWhen(
        g.since,
      )}</td><td><button class="btn btn-sm" data-dr-readiness-row="${escapeHTML(
        g.groupId,
      )}" aria-expanded="${open ? "true" : "false"}">${open ? "Hide" : "Show"}</button></td></tr>` +
      (open ? `<tr><td colspan="7">${readinessDetail(g)}</td></tr>` : "")
    );
  };
  return `<div class="table-wrap"><table class="table"><thead><tr>${table.head}</tr></thead><tbody>${
    table.rows.length
      ? table.rows.map(row).join("")
      : `<tr><td colspan="7"><div class="empty">No protection group has been judged yet</div></td></tr>`
  }</tbody></table></div>`;
}

// The page a manager opens. The worst group is the first row, its verdict is a
// word and not a colour, and the drill rule that keeps everything short of
// ready is said once at the top rather than hidden in a finding.
function drReadinessPage() {
  const groups = readinessWorstFirst(state.liveDrReadiness?.items || []);
  const { slice, bar } = pagedList(groups, "dr-readiness");
  return (
    pageHead(
      "DR readiness",
      "For each protection group: if it fails now, can we recover it, and within the target",
    ) +
    `<div class="warning-box"><span>A restore drill reads one backup back on a host and measures it</span> <span>It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.</span></div>` +
    `<div style="height:12px"></div>` +
    card(
      "Protection groups, worst first",
      `${readinessGroupsTable(slice)}${bar}<div class="muted" style="margin-top:8px"><span>These five readiness labels and their order are KloudView's own, not an official standard.</span></div>`,
      `<span class="muted">Click a group to read what its verdict was based on</span>`,
    ) +
    `<div style="height:12px"></div>` +
    unprotectedServicesCard()
  );
}

// The snapshot days the site has taken, newest first as the server sends them,
// each with how many groups fell into each verdict and whether the person on
// duty has signed it off.
function drSheetsPage() {
  const days = state.liveDrSheets || [];
  const { slice, bar } = pagedList(days, "drSheets");
  const verdictCount = (day, verdict) => Number(day.counts?.[verdict] || 0);
  const table = sortedTable("drSheets", slice, [
    { key: "date", label: "Snapshot day", value: (d) => d.date },
    ...READINESS_VERDICTS.map((verdict) => ({
      key: verdict,
      label: READINESS_VERDICT_LABELS[verdict],
      num: true,
      value: (d) => verdictCount(d, verdict),
    })),
    { key: "groups", label: "Groups judged", num: true, value: (d) => Number(d.groups || 0) },
    { key: "status", label: "Generation", value: (d) => d.status },
    { key: "confirmed", label: "Confirmation", value: (d) => instant(d.confirmation?.at) },
  ]);
  // A day that could not be taken is on the list with its reason: a day absent
  // from this list reads as a day nothing was wrong on.
  const generation = (day) =>
    day.status === "failed"
      ? `<td><span class="status-pill critical">Generation failed</span><div class="muted">${escapeHTML(day.failureReason || "")}</div></td>`
      : `<td><span class="status-pill">Generated</span><div class="mono muted">${formatWhen(day.generatedAt)}</div></td>`;
  const confirmation = (day) =>
    day.confirmation
      ? `<td><span class="status-pill ok">Confirmed</span><div class="muted" data-i18n-skip>${escapeHTML(day.confirmation.by || "")}</div><div class="mono muted">${formatWhen(day.confirmation.at)}</div></td>`
      : `<td><span class="status-pill warn">Awaiting confirmation</span></td>`;
  const dayRow = (day) =>
    `<tr data-dr-sheet-date="${escapeHTML(day.date)}"><td class="mono" data-i18n-skip>${escapeHTML(
      day.date,
    )}</td>${READINESS_VERDICTS.map(
      (verdict) =>
        `<td class="num ${
          verdictCount(day, verdict) ? READINESS_VERDICT_TONES[verdict] : "muted"
        }">${verdictCount(day, verdict)}</td>`,
    ).join("")}<td class="num">${Number(day.groups || 0)}</td>${generation(day)}${confirmation(day)}</tr>`;
  return (
    pageHead(
      "Daily DR sheets",
      "One snapshot a day of every protection group's recovery readiness",
      `<button class="btn btn-primary" data-action="generate-dr-sheet">+ Generate DR sheet</button>`,
    ) +
    card(
      "Snapshot days",
      `<div class="table-wrap"><table class="table table-cards"><thead><tr>${table.head}</tr></thead><tbody>${
        table.rows.length
          ? table.rows.map(dayRow).join("")
          : `<tr><td colspan="9"><div class="empty">No day has been snapshotted yet</div></td></tr>`
      }</tbody></table></div>${bar}`,
      `<span class="muted">Click a day to read its sheet</span>`,
    )
  );
}

// One snapshot day, frozen as the groups stood. A sheet is a snapshot and not a
// period, so it carries the date and the moment it was taken and nothing else.
// The one button the next step offers. At most one: the page says the single
// thing to do now, and a second button beside it would be a choice this screen
// is here to have already made.
//
// Starting is not gated here at all. The server answers it on the plan, as
// mayStart, having asked every question the start itself asks -- the grant on
// every node, the grant for every server step the procedure carries, the
// declaration, its window, its kind. The next step only reaches "start" when
// that answer was yes, and where it was no the card already carries the
// server's own sentence in place of the button. A console that re-derived any
// of that would be a second copy of the rules, and a weaker one.
//
// Declaring is gated on the console's own permission map, because the plan has
// no per-reader answer for it until a declaration exists. Unknown reads as
// denied, so the button is absent before the first permission sync as well.
function failoverStepButton(plan) {
  const step = nextStep(plan);
  const buttons = {
    "declare-disaster": `<button class="btn btn-primary" data-action="declare-disaster">Declare a disaster</button>`,
    "approve-declaration": `<button class="btn btn-primary" data-action="approve-declaration">Approve this declaration</button>`,
    "start-failover": `<button class="btn btn-danger" data-action="start-failover">Start the failover</button>`,
    "open-failover-run": plan.declaration?.runId
      ? `<button class="btn" data-runbook-run="${escapeHTML(plan.declaration.runId)}">Open the run</button>`
      : "",
  };
  if (!step.action || !buttons[step.action]) return "";
  if (step.action === "start-failover") return buttons[step.action];
  const [resource, action] = actionPermissions[step.action] || [];
  if (resource && !can(resource, action)) {
    return `<div class="field-hint">You do not hold the grant for this step. Somebody who holds it has to do it.</div>`;
  }
  return buttons[step.action];
}

// One group's failover, as the page somebody reads at three in the morning.
//
// Plan and run are one reading. While the failover is running, the steps come
// from the run and what each leaves behind comes from the plan; before it
// starts, the plan is the whole of it.
function failoverPlanPage() {
  const groupId = state.failoverGroupId;
  const body = state.failoverPlan;
  const crumb = `<div class="breadcrumb"><button class="link" data-page="protection-groups">Protection groups</button> / <span data-i18n-skip>${escapeHTML(
    body?.groupName || groupId || "",
  )}</span></div>`;
  if (!body || body.groupId !== groupId)
    return (
      crumb +
      pageHead(escapeHTML(groupId || ""), "Reading this group's plan", "", true) +
      card("Failover plan", `<div class="card-body"><div class="empty">Reading this group's plan…</div></div>`)
    );
  const declaration = body.declaration || null;
  const run = state.failoverRun;
  // The by-hand copy is offered whether or not the plan can be run: a group that
  // cannot be fenced is exactly the group somebody needs the reason for on paper.
  const head = pageHead(
    escapeHTML(body.groupName || groupId || ""),
    `<span data-i18n-skip>${escapeHTML(body.groupId || "")}</span>`,
    `<button class="btn" data-action="export-failover-plan">${icon("download")}Download the by-hand steps</button>${
      declaration?.mayWithdraw
        ? `<button class="btn" data-action="withdraw-declaration">Withdraw the declaration</button>`
        : ""
    }`,
    true,
  );
  return (
    crumb +
    head +
    (run
      ? failoverRunView(body, run, declaration)
      : failoverPlanView(body, body.steps || [], failoverStepButton(body)))
  );
}

// The console's own readiness vocabulary, handed to the report so that a
// finding reads the same on the page, on the sheet and in the document.
const reportWords = () => ({
  verdicts: READINESS_VERDICT_LABELS,
  order: READINESS_VERDICTS,
  events: READINESS_EVENT_LABELS,
  eventOrder: READINESS_EVENTS,
  items: READINESS_ITEM_LABELS,
  reasons: READINESS_REASONS,
  nextSteps: READINESS_NEXT_STEPS,
  unchecked: READINESS_UNCHECKED,
  evidence: READINESS_EVIDENCE_KINDS,
});

// One drill's report, or one group's over a period. The page is the document
// itself with the two downloads above it; what is in the file is what is here.
function drReportPage() {
  const { kind, id } = state.drReport;
  const report = state.drReportBody;
  const name = report?.groupName || report?.target?.groupName || id;
  const crumb = `<div class="breadcrumb"><button class="link" data-page="dr-readiness">DR readiness</button> / <span data-i18n-skip>${escapeHTML(name)}</span></div>`;
  if (!report) return crumb + card("Report", `<div class="card-body"><div class="empty">Reading this report…</div></div>`);
  const save = (lang, label) =>
    `<button class="btn" data-action="export-dr-report" data-lang="${lang}">${icon("download")}${label}</button>`;
  const period =
    kind === "group"
      ? `<div class="filterbar"><label>From <input type="date" id="dr-report-from" value="${escapeHTML(report.from)}"></label><label>To <input type="date" id="dr-report-to" value="${escapeHTML(report.to)}"></label><button class="btn btn-primary" data-action="read-dr-report">Read this period</button></div>`
      : "";
  return (
    crumb +
    pageHead(
      escapeHTML(name),
      "One file that opens and prints with no network",
      save("ko", "Download in Korean") + save("en", "Download in English"),
      true,
    ) +
    period +
    reportArticle(kind, report, reportWords())
  );
}

function drSheetPage() {
  const date = state.drSheetDate;
  const loaded = state.drSheet;
  const sheet = loaded?.sheet;
  const crumb = `<div class="breadcrumb"><button class="link" data-page="dr-sheets">Daily DR sheets</button> / <span data-i18n-skip>${escapeHTML(date || "")}</span></div>`;
  if (!sheet || sheet.date !== date)
    return (
      crumb +
      pageHead(escapeHTML(date || ""), "Reading this day's sheet", "", true) +
      card("DR sheet", `<div class="card-body"><div class="empty">Reading this day's sheet…</div></div>`)
    );
  const confirmed = sheet.confirmation;
  // Two days the server will not sign off, so the console says why rather than
  // offering a button that fails when it is pressed. A confirmation stands
  // behind every group the day holds, this reader's scope notwithstanding; and
  // a day that could not be taken holds nothing to stand behind.
  const refusal =
    loaded.fullyVisible === false
      ? "This day covers protection groups outside your scope, so it cannot be signed off here"
      : sheet.status === "failed"
        ? "This day could not be judged, so there is nothing to sign off"
        : "";
  const confirmButton = refusal
    ? `<button class="btn" disabled title="${refusal}">Confirm sheet</button>`
    : `<button class="btn btn-primary" data-action="confirm-dr-sheet">Confirm sheet</button>`;
  const head = pageHead(
    escapeHTML(date || ""),
    `<span data-i18n-skip>${escapeHTML(sheet.timezone || "")}</span>`,
    `<button class="btn" data-action="export-dr-sheet">${icon("download")}Download CSV</button>${
      confirmed ? "" : confirmButton
    }`,
    true,
  );
  const confirmationCard = card(
    "Confirmation",
    confirmed
      ? `<div class="spec-grid"><div class="spec"><label>Confirmed by</label><span data-i18n-skip>${escapeHTML(confirmed.by || "")}</span></div><div class="spec"><label>Confirmed at</label><span class="mono">${formatDateTime(confirmed.at)}</span></div></div>${
          confirmed.note
            ? `<div class="card-body"><div class="muted" data-i18n-skip>${escapeHTML(confirmed.note)}</div></div>`
            : ""
        }`
      : `<div class="card-body"><div class="empty">This day has not been confirmed yet</div>${
          refusal ? `<div class="field-hint">${refusal}</div>` : ""
        }</div>`,
    confirmed
      ? `<span class="status-pill ok">Confirmed</span>`
      : `<span class="status-pill warn">Awaiting confirmation</span>`,
  );
  if (sheet.status === "failed")
    return (
      crumb +
      head +
      card(
        "Generation failed",
        `<div class="card-body"><p>This day could not be judged, so it carries no groups. Generate it again once the reason below is dealt with.</p><pre class="wrap-any mono muted">${escapeHTML(sheet.failureReason || "")}</pre></div>`,
      ) +
      `<div style="height:12px"></div>` +
      confirmationCard
    );
  const groups = readinessWorstFirst(sheet.groups || []);
  return (
    crumb +
    head +
    confirmationCard +
    `<div style="height:12px"></div>` +
    card(
      "Groups judged on this day",
      `${readinessGroupsTable(groups)}<div class="muted" style="margin-top:8px"><span>These five readiness labels and their order are KloudView's own, not an official standard.</span> <span>A restore drill reads one backup back on a host and measures it</span> <span>It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.</span> <span>Taken</span> <span class="mono">${formatDateTime(sheet.generatedAt)}</span></div>`,
      `<span class="muted">Click a group to read what its verdict was based on</span>`,
    )
  );
}

// The services a group may take: the ones it already holds, then the ones
// that hold data and no group protects. A service another group holds is not
// offered, because taking it is refused by name rather than moved.
function protectionMemberItems(group) {
  const held = (group.members || []).map((member) => ({
    value: `${member.nodeId}|${member.service}`,
    title: member.service,
    sub: resourceName(member.nodeId),
    text: `${member.service} ${resourceName(member.nodeId)}`.toLowerCase(),
    checked: true,
    order: member.startOrder || 1,
  }));
  const taken = new Set(held.map((item) => item.value));
  const free = (state.liveUnprotectedServices?.items || [])
    .map(({ nodeId, nodeName, name }) => ({
      value: `${nodeId}|${name}`,
      title: name,
      sub: nodeName || nodeId,
      text: `${name} ${nodeName || nodeId}`.toLowerCase(),
      checked: false,
      order: 1,
    }))
    .filter((item) => !taken.has(item.value));
  return [...held, ...free];
}

// The kinds a source may carry, in the order the server offers them. The
// tools are named as their makers name them.
//
// Two kinds name a pair of tools, because the server stores one kind for each
// pair: MySQL and MariaDB replicate by the same arrangement, and Percona
// XtraBackup and mariabackup write the same files. Both names are offered so
// an operator picks the row their own tool is in, rather than having to know
// which fork answers to the other one's name.
const PROTECTION_SOURCE_KINDS = [
  ["postgresql-replication", "PostgreSQL replication"],
  ["mysql-replication", "MySQL or MariaDB replication"],
  ["pgbackrest", "pgBackRest"],
  ["xtrabackup", "XtraBackup or mariabackup"],
  ["restic", "restic"],
  ["result-file", "Result file"],
  ["other", "Outside KloudView"],
];

// One protection source: what protects which data, as an operator declares it.
// A row names the node, kind and name its evidence will arrive under, never
// the evidence itself -- a source whose report has not arrived is a source all
// the same.
function protectionSourceFields(source = {}) {
  const nodes = siteNodes();
  const offered = [...new Set([source.nodeId, ...nodes.map((node) => node.id)].filter(Boolean))];
  const kind = source.kind || "pgbackrest";
  return `<div class="card-body" data-protection-source data-source-id="${escapeHTML(source.id || "")}"><div style="display:flex;align-items:center;justify-content:space-between"><label>PROTECTION SOURCES</label><button type="button" class="btn btn-sm btn-danger" data-remove-source>Remove</button></div><div class="form-row"><label>KIND</label><select data-source-kind>${PROTECTION_SOURCE_KINDS.map(([value, label]) => `<option value="${value}" ${value === kind ? "selected" : ""}>${label}</option>`).join("")}</select></div><div class="form-row"><label>NODE</label><select data-source-node data-i18n-skip>${offered.map((id) => `<option value="${escapeHTML(id)}" ${id === source.nodeId ? "selected" : ""}>${escapeHTML(resourceName(id))}</option>`).join("")}</select></div><div class="form-row"><label>SOURCE NAME</label><input data-source-name value="${escapeHTML(source.name || "")}" placeholder="ledger-backup"></div><div class="form-row"><label>COVERED PATHS</label><input data-source-paths value="${escapeHTML((source.paths || []).join(", "))}" placeholder="/var/lib/postgresql"><div class="field-hint">Comma-separated absolute paths, such as /var/lib/postgresql.</div></div><div class="form-row"><label>DATABASE</label><input data-source-database value="${escapeHTML(source.database || "")}" placeholder="ledger"></div><div class="form-row"><label>RETENTION DAYS</label><input data-source-retention type="number" min="0" max="3650" value="${source.retentionDays ? Number(source.retentionDays) : ""}"></div><div class="form-row"><label>NOTE</label><input data-source-note value="${escapeHTML(source.note || "")}" placeholder="nightly, verified weekly"></div></div>`;
}

// A user or a team, as the group records them: an existing record, because a
// name typed into a box is nobody to call at three in the morning.
const principalValue = (principal) => `${principal.kind}|${principal.id}`;
function principalChoices() {
  return [
    ...(state.liveUsers || []).map((user) => [
      `user|${user.id}`,
      user.displayName || user.username || user.id,
    ]),
    ...(state.liveTeams || []).map((team) => [`team|${team.id}`, team.name || team.id]),
  ];
}
function principalFrom(value) {
  const text = String(value || "");
  const divider = text.indexOf("|");
  if (divider < 0) return { kind: "user", id: "" };
  return {
    kind: text.slice(0, divider) === "team" ? "team" : "user",
    id: text.slice(divider + 1),
  };
}

// Whether this form would move the group to another version of its standard,
// and the control that does it. A group is read against the version it pinned
// for the rest of its life, so moving it is always somebody's decision and is
// never a side effect of an unrelated edit. A group pinned to a version this
// server no longer defines opens with the move already ticked, because there
// is no other version to save it against, and the tick says so on screen.
function profileMoveRow(group) {
  const behind = Number(group.profileLatestVersion) > Number(group.profileVersion);
  const unknown = group.profileKnown === false;
  if (!behind && !unknown) return "";
  const notice = unknown
    ? `<div class="field-hint"><span>This group follows a version of its standard this server no longer defines, so nothing is judged.</span></div>`
    : `<div class="field-hint"><span>This group follows an older version of this standard, and its figures are read against that version.</span></div>`;
  return `${notice}<label class="check-row"><input id="pg-profile-move" type="checkbox" ${unknown ? "checked" : ""}> <span>Move this group to the newest version of this standard</span></label>`;
}

function protectionGroupFields(group = {}) {
  const profiles = criteriaProfileChoices();
  // The version whose figures this form fills in: the one the group pinned,
  // the newest where that one is gone, and the newest for a group being made.
  const pinned = criteriaProfile(group.profileId, group.profileVersion);
  const chosen = pinned || latestCriteriaProfile(group.profileId) || profiles[0] || { tiers: [] };
  const fill = protectionTierFill(state.liveCriteriaProfiles || [], chosen.id, chosen.version, group.tier);
  const sites = state.liveSites || [];
  const owner = group.owner ? principalValue(group.owner) : "";
  const declarers = new Set((group.declarers || []).map(principalValue));
  const people = principalChoices();
  const sources = group.sources?.length ? group.sources : [{}];
  // The lists this form posts hold only what its reader may see, so the server
  // keeps the rest where they are rather than reading their absence as a
  // release. Saying so is the difference between a kept service and a surprise.
  const hidden = group.hiddenMembers
    ? `<div class="field-hint">Services outside your scope stay in this group when it is saved.</div>`
    : "";
  const siteOptions = (selected, empty) =>
    `${empty ? `<option value="">Not chosen yet</option>` : ""}${sites.map((site) => `<option value="${escapeHTML(site.id)}" ${site.id === selected ? "selected" : ""}>${escapeHTML(site.name)}</option>`).join("")}`;
  return (
    `<div class="form-row"><label>NAME</label><input id="pg-name" value="${escapeHTML(group.name || "")}" placeholder="Core banking"></div>` +
    `<div class="form-row"><label>DESCRIPTION</label><input id="pg-desc" value="${escapeHTML(group.description || "")}" placeholder="The ledger and what it needs"></div>` +
    `<div class="form-row"><label>PRIMARY SITE</label><select id="pg-primary-site" data-i18n-skip>${siteOptions(group.primarySiteId, false)}</select></div>` +
    `<div class="form-row"><label>RECOVERY SITE</label><select id="pg-recovery-site">${siteOptions(group.recoverySiteId, true)}</select></div>` +
    `<div class="form-row"><label>STANDARD</label><select id="pg-profile" data-i18n-skip>${profiles.map((profile) => `<option value="${escapeHTML(profile.id)}" data-version="${Number(profile.id === group.profileId ? group.profileVersion || profile.version : profile.version)}" data-latest="${Number(profile.version)}" ${profile.id === chosen.id ? "selected" : ""}>${escapeHTML(profile.name)}</option>`).join("")}</select>${profiles.length ? "" : `<div class="field-hint">No standard could be read, so saving this group will be refused.</div>`}${profileMoveRow(group)}</div>` +
    `<div class="form-row"><label>TIER</label>${protectionTierControl(chosen, group.tier)}<div class="field-hint">Choosing a tier fills in the figures that tier's standard gives.</div></div>` +
    `<div class="form-row"><label>RECOVERY TIME</label><input id="pg-rto" type="number" min="0" max="525600" value="${group.rtoMinutes == null ? "" : Number(group.rtoMinutes)}"><div class="field-hint">How long these services may be down before they are back, in minutes.</div><div id="pg-rto-source">${targetSource(fill?.rtoText, fill?.rtoArticle, fill?.rtoMinutes != null)}</div></div>` +
    `<div class="form-row"><label>RECOVERY POINT</label><input id="pg-rpo" type="number" min="0" max="525600" value="${group.rpoMinutes == null ? "" : Number(group.rpoMinutes)}"><div class="field-hint">How much recent data a recovery may lose, in minutes.</div><div id="pg-rpo-source">${targetSource(fill?.rpoText, fill?.rpoArticle, fill?.rpoMinutes != null)}</div></div>` +
    `<div class="form-row"><label>CORE BUSINESS FUNCTION</label><label class="check-row"><input id="pg-core" type="checkbox" ${group.coreBusinessFunction ? "checked" : ""}> <span>This group carries a core business function</span></label></div>` +
    `<div class="form-row"><label>OWNER</label><select id="pg-owner" data-i18n-skip>${people.map(([value, label]) => `<option value="${escapeHTML(value)}" ${value === owner ? "selected" : ""}>${escapeHTML(label)}</option>`).join("")}</select></div>` +
    `<div class="form-row"><label>WHO MAY DECLARE A DISASTER</label><select id="pg-declarers" multiple size="5" data-i18n-skip>${people.map(([value, label]) => `<option value="${escapeHTML(value)}" ${declarers.has(value) ? "selected" : ""}>${escapeHTML(label)}</option>`).join("")}</select></div>` +
    `<div class="form-row"><label>SERVICES</label>${checkPicker("pg-members", protectionMemberItems(group), [], { placeholder: "Filter by service or node…", empty: "No service that holds data is free to join a group", orderLabel: "Start order" })}<div class="field-hint">Services with the same number start together, lowest first.</div><div class="field-hint">A service belongs to one protection group. Naming one that another group holds is refused, and the refusal names that group.</div>${hidden}</div>` +
    `<div class="card" data-protection-sources>${sources.map(protectionSourceFields).join("")}</div>` +
    `<button type="button" class="btn" data-add-protection-source>+ Add protection source</button>` +
    `<div class="field-hint">Something that protects this group's data outside KloudView is recorded here too, so the cover is written down in full.</div>`
  );
}

// How a group names its tier. A standard with tiers offers exactly those; a
// customer following their own policy has whatever tiers they use, so the
// control is a box they type their own into and this server checks none of
// them. Both carry the same id, so the payload reads one field.
function protectionTierControl(profile, tier) {
  if (!profile?.tiers?.length)
    return `<input id="pg-tier" value="${escapeHTML(tier || "")}" placeholder="A1" data-i18n-skip>`;
  return `<select id="pg-tier" data-i18n-skip>${profile.tiers
    .map(
      (candidate) =>
        `<option value="${escapeHTML(candidate.name)}" ${candidate.name === tier ? "selected" : ""}>${escapeHTML(candidate.label)}</option>`,
    )
    .join("")}</select>`;
}

// Putting one service into an existing group, from the row that found it. The
// group is named here and everything else about it is left alone; where it
// starts in a recovery is the group's own form to answer.
function protectServiceFields(nodeId, service) {
  const groups = state.liveProtectionGroups || [];
  const named = `<p class="confirm-target"><strong data-i18n-skip>${escapeHTML(service || "")}</strong> <span class="mono muted" data-i18n-skip>${escapeHTML(resourceName(nodeId))}</span></p>`;
  if (!groups.length)
    return `${named}<p><span>No protection group exists yet. Create one and name this service in it.</span></p>`;
  return `${named}<div class="form-row"><label>PROTECTION GROUP</label><select id="protect-group" data-i18n-skip>${groups
    .map((group) => `<option value="${escapeHTML(group.id)}">${escapeHTML(group.name)}</option>`)
    .join("")}</select><div class="field-hint">The service joins in the first start order. Edit the group to say when it starts.</div></div>`;
}

const minutesField = (selector) => {
  const raw = $(selector).value.trim();
  return raw === "" ? null : Number(raw);
};

// The services ticked in the member picker, each with the order a recovery
// would start it in.
function pickedMembers() {
  return [...document.querySelectorAll('[data-picker="pg-members"] [data-picker-row]')]
    .filter((row) => row.querySelector("input").checked)
    .map((row) => {
      const value = String(row.querySelector("input").value);
      const divider = value.indexOf("|");
      return {
        nodeId: value.slice(0, divider),
        service: value.slice(divider + 1),
        startOrder: Number(row.querySelector("[data-picker-order]")?.value) || 1,
      };
    });
}

// The source rows as filled in. A row nobody typed a name into is not a
// statement about anything, so it is not sent.
function protectionSourceRows() {
  return [...document.querySelectorAll("[data-protection-source]")]
    .map((row) => ({
      id: row.dataset.sourceId || "",
      kind: row.querySelector("[data-source-kind]").value,
      nodeId: row.querySelector("[data-source-node]").value,
      name: row.querySelector("[data-source-name]").value.trim(),
      paths: row
        .querySelector("[data-source-paths]")
        .value.split(",")
        .map((path) => path.trim())
        .filter(Boolean),
      database: row.querySelector("[data-source-database]").value.trim(),
      retentionDays: Number(row.querySelector("[data-source-retention]").value) || 0,
      note: row.querySelector("[data-source-note]").value.trim(),
    }))
    .filter((source) => source.name);
}

// The version of the standard the form is showing: the one the group pinned,
// or its newest where the operator ticked the box that moves the group to it.
// Every option carries both, so this reads one control and never a list.
function shownProfileVersion() {
  const option = $("#pg-profile").selectedOptions[0];
  const moving = $("#pg-profile-move")?.checked;
  return Number(moving ? option?.dataset?.latest : option?.dataset?.version) || 0;
}

// The server stores the group as sent, so the tags this form does not edit are
// sent back as they were: they decide who may see and change the group. The
// version sent is the one whose figures the form showed, so an edit that says
// nothing about the standard leaves the group where it was pinned.
function protectionGroupPayload(group = {}) {
  const profile = $("#pg-profile").selectedOptions[0];
  return {
    id: group.id,
    // The version this form opened on: the server refuses the save when
    // somebody else saved the group since, rather than writing over them.
    updatedAt: group.updatedAt,
    tags: group.tags || {},
    name: $("#pg-name").value,
    description: $("#pg-desc").value,
    primarySiteId: $("#pg-primary-site").value,
    recoverySiteId: $("#pg-recovery-site").value,
    profileId: profile?.value || "",
    profileVersion: shownProfileVersion(),
    tier: $("#pg-tier").value,
    rtoMinutes: minutesField("#pg-rto"),
    rpoMinutes: minutesField("#pg-rpo"),
    coreBusinessFunction: $("#pg-core").checked,
    owner: principalFrom($("#pg-owner").value),
    declarers: [...$("#pg-declarers").selectedOptions].map((option) =>
      principalFrom(option.value),
    ),
    members: pickedMembers(),
    sources: protectionSourceRows(),
  };
}

// Fallback for an unrecognized route; every real page routes to its own view.
function generic() {
  return (
    pageHead("Page not found", "This view is unavailable") +
    card(
      "Page not found",
      `<div class="card-body"><div class="empty">This view is unavailable. Use the sidebar to navigate.</div></div>`,
    )
  );
}

// What a URL has to carry for a view to survive a reload or reach a colleague.
//
// A filter is part of what someone is looking at: "the critical alerts" and
// "all eight alerts" are different screens. These were held only in memory, so
// a refresh silently widened the view under the operator and a pasted link
// showed the recipient something else.
const ROUTE_FIELDS = [
  "page",
  "selectedResourceId",
  "selectedResource",
  "selectedAgentId",
  "selectedIncidentId",
  "judgementSheetDate",
  "judgementSheet",
  "judgementVerdict",
  "drSheetDate",
  "drSheet",
  "drReport",
  "drReportBody",
  "selectedRunbookRunId",
  "selectedRunbookRun",
  "selectedRunbookRecord",
  "failoverGroupId",
  "failoverPlan",
  "failoverRun",
  "failoverKind",
  "detailTab",
  "query",
  "searchDraft",
  "resourceType",
  "resourceHealth",
  "resourceLifecycle",
  "metricRange",
  "resourceOffset",
  "alertFilter",
  "incidentFilter",
  "logSource",
  "utilTab",
  "sorts",
];

// The ones that travel in the query string, and the state key each maps to.
// Defaults are left out of the URL so an unfiltered view stays a clean link.
const ROUTE_QUERY = [
  ["alerts", "alertFilter", "all"],
  ["incidents", "incidentFilter", "all"],
  ["logs", "logSource", "live"],
  ["util", "utilTab", "nodes"],
  ["verdict", "judgementVerdict", "all"],
];
function routeSnapshot() {
  const snap = {};
  for (const key of ROUTE_FIELDS) snap[key] = state[key];
  return snap;
}
function applyRoute(snap) {
  for (const key of ROUTE_FIELDS) state[key] = snap[key];
}
// Route as a URL path; the server falls back to index.html for these.
function routeURL() {
  const tab =
    state.detailTab && state.detailTab !== "overview"
      ? `?tab=${encodeURIComponent(state.detailTab)}`
      : "";
  if (state.selectedResourceId)
    return `/resources/${encodeURIComponent(state.selectedResourceId)}${tab}`;
  if (state.selectedAgentId)
    return `/agents/${encodeURIComponent(state.selectedAgentId)}`;
  if (state.selectedIncidentId)
    return `/incidents/${encodeURIComponent(state.selectedIncidentId)}`;
  // A day's link carries the verdict the reader had narrowed it to: "the
  // abnormal rows of the 23rd" is a different screen from the whole day.
  if (state.judgementSheetDate) {
    const narrowed =
      state.judgementVerdict && state.judgementVerdict !== "all"
        ? `?verdict=${encodeURIComponent(state.judgementVerdict)}`
        : "";
    return `/judgement-sheets/${encodeURIComponent(state.judgementSheetDate)}${narrowed}`;
  }
  if (state.drSheetDate) return `/dr-sheets/${encodeURIComponent(state.drSheetDate)}`;
  if (state.drReport) {
    const { kind, id, from, to } = state.drReport;
    const period = kind === "group" && from && to ? `?${new URLSearchParams({ from, to })}` : "";
    return `/dr-reports/${encodeURIComponent(kind)}/${encodeURIComponent(id)}${period}`;
  }
  // A failover plan is a page and never a dialog: it is read in full, it is
  // printed, and a dialog a stray Escape closes is the wrong place for the one
  // procedure nobody may half-read.
  if (state.failoverGroupId)
    return `/failover-plan/${encodeURIComponent(state.failoverGroupId)}`;
  // A live run is a page, not a dialog: a dialog is frozen, because the
  // periodic refresh is skipped while one is open.
  if (state.selectedRunbookRunId)
    return `/runbook-runs/${encodeURIComponent(state.selectedRunbookRunId)}`;
  // The list and a detail share one section, so /resources is the list URL and
  // /resources/{id} its detail; the internal page key differs.
  const path =
    state.page === "infrastructure"
      ? "/resources"
      : state.page === "overview"
        ? "/"
        : `/${state.page}`;
  const query = new URLSearchParams();
  for (const [param, key, fallback] of ROUTE_QUERY) {
    const value = state[key];
    if (value && value !== fallback) query.set(param, value);
  }
  if (state.page === "infrastructure" && state.query) query.set("q", state.query);
  const sort = state.sorts[pageSortTable()];
  if (sort) {
    query.set("sort", sort.key);
    query.set("order", sort.dir);
  }
  const search = query.toString();
  return search ? `${path}?${search}` : path;
}

// URL sync for in-page moves; navTo() is what pushes a history entry.
function syncURL() {
  const url = routeURL();
  if (location.pathname + location.search === url) return;
  try {
    history.replaceState(history.state, "", url);
  } catch {}
}

// The table whose sort a page's link carries: the list the page leads with.
function pageSortTable() {
  if (
    state.selectedResourceId ||
    state.selectedAgentId ||
    state.selectedIncidentId ||
    state.judgementSheetDate ||
    state.drSheetDate ||
    state.drReport ||
    state.failoverGroupId
  )
    return "";
  const util = { nodes: "utilNodes", workloads: "utilWorkloads", groups: "utilGroups" };
  const tables = {
    infrastructure: "resources",
    utilization: util[state.utilTab],
    alerts: "alerts",
    incidents: "incidents",
    fleet: "agents",
    "alert-rules": "alertRules",
    "judgement-sheets": "judgementSheets",
    "dr-readiness": "dr-readiness",
    "dr-sheets": "drSheets",
    jobs: "operations",
    sites: "sites",
  };
  return tables[state.page] || "";
}

// State from the current URL, for first load and unrecognized history entries.
async function applyLocation() {
  await applyRouteLocation();
  const params = new URLSearchParams(location.search);
  const table = pageSortTable();
  if (table && params.get("sort")) {
    const dir = params.get("order") === "desc" ? "desc" : "asc";
    state.sorts = { ...state.sorts, [table]: { key: params.get("sort"), dir } };
  }
}

async function applyRouteLocation() {
  const [, section, id] = location.pathname.split("/");
  const params = new URLSearchParams(location.search);
  const tab = params.get("tab");
  // A filter in the link is part of the view the sender was looking at.
  for (const [param, key, fallback] of ROUTE_QUERY) {
    state[key] = params.get(param) || fallback;
  }
  if (params.has("q")) {
    state.query = params.get("q");
    state.searchDraft = state.query;
  }
  state.selectedResourceId = null;
  state.selectedResource = null;
  state.selectedAgentId = null;
  state.selectedIncidentId = null;
  state.judgementSheetDate = null;
  state.judgementSheet = null;
  state.drSheetDate = null;
  state.drSheet = null;
  state.drReport = null;
  state.drReportBody = null;
  state.selectedRunbookRunId = null;
  state.selectedRunbookRun = null;
  state.selectedRunbookRecord = null;
  state.failoverGroupId = null;
  state.failoverPlan = null;
  state.failoverRun = null;
  if (!section) {
    state.page = "overview";
    return;
  }
  if (section === "resources" && !id) {
    state.page = "infrastructure";
    return;
  }
  if (section === "resources" && id) {
    try {
      const resource = aliased(await api(`/api/v1/resources/${encodeURIComponent(id)}`));
      state.selectedResourceId = id;
      state.selectedResource = resource;
      state.detailTab = tab || "overview";
      await loadResourceDetail(id);
    } catch (error) {
      state.page = "infrastructure";
      missingRecord("Resource", error);
    }
    return;
  }
  if (section === "agents" && id) {
    state.selectedAgentId = id;
    return;
  }
  if (section === "incidents" && id) {
    // Fetched rather than looked up in the list. A shared link arrives before
    // any list has loaded, and a page that could only find an incident among
    // the ones already fetched dropped the reader on the dashboard.
    try {
      const incident = await api(`/api/v1/incidents/${encodeURIComponent(id)}`);
      if (!state.liveIncidents.some((x) => x.id === incident.id)) {
        state.liveIncidents = [incident, ...state.liveIncidents];
      }
      state.selectedIncidentId = id;
      await loadIncidentTimeline(id);
    } catch (error) {
      state.page = "incidents";
      missingRecord("Incident", error);
    }
    return;
  }
  if (section === "judgement-sheets" && id) {
    // Fetched rather than looked up among the days already listed: a shared
    // link to one day arrives before any list has.
    state.page = "judgement-sheets";
    try {
      await loadJudgementSheet(id);
      state.judgementSheetDate = id;
    } catch (error) {
      missingRecord("Judgement sheet", error);
    }
    return;
  }
  if (section === "dr-sheets" && id) {
    // Fetched rather than looked up among the days already listed: a shared
    // link to one day arrives before any list has.
    state.page = "dr-sheets";
    try {
      await loadDrSheet(id);
      state.drSheetDate = id;
    } catch (error) {
      missingRecord("DR sheet", error);
    }
    return;
  }
  if (section === "dr-sheets") {
    state.page = "dr-sheets";
    loadDrSheets().then(render);
    return;
  }
  if (section === "dr-reports" && ["switch", "restore", "group"].includes(id)) {
    state.page = "dr-readiness";
    const wanted = {
      kind: id,
      id: decodeURIComponent(location.pathname.split("/")[3] || ""),
      from: params.get("from") || "",
      to: params.get("to") || "",
    };
    try {
      await loadDrReport(wanted);
    } catch (error) {
      missingRecord("report", error);
    }
    return;
  }
  // A plan reached by its address. Fetched rather than looked up among the
  // groups already listed: the link to a plan is pasted to a colleague
  // mid-incident, before any list of theirs has loaded.
  if (section === "failover-plan" && id) {
    state.page = "protection-groups";
    try {
      await loadFailoverPlan(id, state.failoverKind);
      state.failoverGroupId = id;
    } catch (error) {
      missingRecord("failover plan", error);
    }
    return;
  }
  if (section === "runbook-runs" && id) {
    // Fetched rather than looked up in the list: a link to a run reaches a
    // colleague mid-incident, before any list of theirs has loaded.
    state.page = "runbook-runs";
    try {
      await loadRunbookRun(id);
      state.selectedRunbookRunId = id;
    } catch (error) {
      missingRecord("Run", error);
    }
    return;
  }
  state.page = section;
}

// A shared link outlives what it points at. Landing on the list with no word
// looks like the link worked, so the reader is told which of the two happened.
function missingRecord(what, error) {
  if (error?.status === 404) {
    toast(`${what} not found`, "The link points at a record that no longer exists.");
    return;
  }
  toast(`${what} lookup failed`, error?.message || "The record could not be loaded.");
}

// Timeline: what people wrote into the incident, merged with what was done to
// its resources. The second half is derived at read time, so it also covers
// attempts made before the incident was declared.
async function loadIncidentTimeline(id) {
  try {
    state.incidentEvents =
      (await api(`/api/v1/incidents/${encodeURIComponent(id)}/timeline`))
        .items || [];
  } catch {
    state.incidentEvents = [];
  }
}

// A session that ended elsewhere, noticed on the next request.
let sessionEnded = false;
window.addEventListener("kloudview:session-ended", async () => {
  if (sessionEnded || !state.auth?.authenticated) return;
  // Confirmed first: a 401 can belong to a request from a session already
  // replaced, and an unreachable server answers nothing at all.
  const me = await api("/api/v1/auth/me").catch(() => null);
  if (!me || me.authenticated) return;
  sessionEnded = true;
  state.auth = { authenticated: false };
  renderLogin("Your session has ended. Sign in again.");
});

// Current history depth, compared against the one popstate lands on to tell
// back from forward.
let historyDepth = 0;

// Forward navigation: snapshot the route, apply changes, push history.
function navTo(mutate) {
  state.navStack.push(routeSnapshot());
  mutate();
  historyDepth = state.navStack.length;
  try {
    history.pushState({ depth: historyDepth }, "", routeURL());
  } catch {}
  render();
}
// Previous route; used by browser Back and the in-app Back button.
function navBack() {
  if (!state.navStack.length) return;
  applyRoute(state.navStack.pop());
  render();
  syncURL();
}
window.addEventListener("popstate", async (event) => {
  const depth = event.state?.depth ?? 0;
  const goingBack = depth < historyDepth;
  historyDepth = depth;
  // Back walks the snapshots, which hold what the URL does not; forward is
  // read off the location, as a pasted link is.
  if (goingBack && state.navStack.length) {
    navBack();
    return;
  }
  await applyLocation();
  render();
});

// Which page the console is showing. Separate from render() so a page that
// throws is caught with the shell still drawn.
function pageContent() {
  return state.selectedIncidentId
    ? incidentDetailPage()
    : state.selectedAgentId
      ? agentInventoryPage()
      : state.selectedResourceId
        ? liveResourceDetailPage()
        : state.judgementSheetDate
          ? judgementSheetPage()
        : state.drSheetDate
          ? drSheetPage()
        : state.drReport
          ? drReportPage()
        : state.failoverGroupId
          ? failoverPlanPage()
        : state.selectedRunbookRunId
          ? runbookRunPage(
              state.selectedRunbookRun,
              state.selectedRunbookRunId,
              state.selectedRunbookRecord,
              state.selectedRunFenceWords,
            )
        : state.page === "overview"
          ? overview()
            : state.page === "infra-map"
              ? infraMapPage()
            : state.page === "infrastructure"
              ? infrastructure()
                : state.page === "utilization"
                  ? utilizationPage()
                  : state.page === "unmanaged"
                  ? unmanagedResourcesPage()
                  : state.page === "groups"
                    ? groupsPage()
                  : state.page === "dynamic-groups"
                    ? groupsPage("dynamic")
                    : state.page === "tags"
                      ? tagsPage()
                      : state.page === "alerts"
                        ? alertsPage()
                        : state.page === "alert-rules"
                          ? alertRulesPage()
                          : state.page === "incidents"
                            ? incidentsPage()
                            : state.page === "judgement-sheets"
                              ? judgementSheetsPage()
                            : state.page === "terminal"
                              ? managedTerminalPage()
                              : state.page === "notification-routing"
                                ? notificationRoutingPage()
                              : state.page === "fleet"
                                ? fleetPage()
                                  : state.page === "jobs"
                                    ? operationsPage()
                                    : state.page === "runbooks"
                                      ? runbooksPage()
                                      : state.page === "roles"
                                        ? rolesPage()
                                        : state.page === "scopes"
                                          ? scopesPage()
                                          : state.page === "bindings"
                                            ? bindingsPage()
                                            : state.page === "logs"
                                              ? logsPage()
                                              : state.page === "audit"
                                              ? auditPage()
                                              : state.page === "users"
                                                ? usersPage()
                                                : state.page === "teams"
                                                  ? teamsPage()
                                                  : state.page === "sites"
                                                    ? sitesPage()
                                                    : state.page === "protection-groups"
                                                      ? protectionGroupsPage()
                                                      : state.page === "power-fencing"
                                                        ? powerFencingPage(
                                                            state.livePowerControllers || [],
                                                            controllerlessNodes(),
                                                          )
                                                      : state.page === "dr-readiness"
                                                        ? drReadinessPage()
                                                        : state.page === "dr-sheets"
                                                          ? drSheetsPage()
                                                          : state.page === "runbook-runs"
                                                            ? runbookRunsPage(state.liveRunbookRuns)
                                                            : generic(state.page);
}

// Remote shell is something agents offer, each only when started with it
// (KLOUDVIEW_TERMINAL_ENABLED). With no agent offering it and no session
// waiting or open, the menu leaves it out; its page and recordings stay
// reachable by address. Before the agents have loaded nothing is hidden, so
// the menu does not shift under the first click.
function shownNav() {
  if (!state.liveAgents.length) return nav;
  const offered = state.liveAgents.some((agent) => (agent.capabilities || []).includes("terminal"));
  const open = state.liveTerminals.some((session) =>
    ["awaiting_approval", "approved", "active"].includes(session.status),
  );
  return offered || open ? nav : nav.filter((item) => item.page !== "terminal");
}

function render() {
  // Late replies must not paint the console over the sign-in screen.
  if (sessionEnded) return;
  let content;
  try {
    content = pageContent();
  } catch (error) {
    content = renderFailure(error);
  }
  content = sectionTabBar() + content;
  // Scroll survives in-place re-render, resets on navigation.
  let contentEl = $(".content");
  let scrollTop = contentEl && renderState.page === state.page ? contentEl.scrollTop : 0;
  try {
    setHTML($("#app"), renderShell(content, state, shownNav()) + terminalDockPanel());
  } catch (error) {
    // The shell or the docked terminal failed rather than the page. Draw the
    // plain shell so the sidebar is still there to navigate away with.
    setHTML($("#app"), renderShell(renderFailure(error), state, nav));
  }
  try {
    bind();
  } catch (error) {
    console.error("KloudView: binding the page failed", error);
  }
  let restored = $(".content");
  if (restored) restored.scrollTop = scrollTop;
  renderState.page = state.page;
  syncURL();
  // Not `page === "terminal"` any more: the panel is on every page, so the
  // session has to be connected on every page too.
  if (state.auth?.authenticated) connectTerminalStream();
}
// What the operator sees when a page cannot be drawn. Reported where the page
// would have been, so the rest of the console stays usable.
function renderFailure(error) {
  console.error("KloudView: rendering this page failed", error);
  return failureCard(error);
}

const renderState = { page: null };

// In-page tabs for multi-page sections.
function sectionTabBar() {
  const section = nav.find(
    (item) => item.tabs && item.tabs.some((t) => t[0] === state.page),
  );
  if (!section || section.tabs.length < 2) return "";
  return `<div class="tabbar">${section.tabs
    .map(
      ([page, tabLabel]) =>
        `<button class="tab ${state.page === page ? "active" : ""}" data-page="${escapeHTML(page)}">${escapeHTML(tabLabel)}</button>`,
    )
    .join("")}</div>`;
}

// opts.wide: wider dialog for tables and terminal output.
// opts.viewer: read-only dialog, no Cancel button.
// The top bar advertises "⌘ K" beside the search field, so the shortcut has to
// exist. Bound once: the wiring around it re-runs on every render.
let searchShortcutBound = false;
function bindSearchShortcut() {
  if (searchShortcutBound) return;
  searchShortcutBound = true;
  document.addEventListener("keydown", (event) => {
    if (event.key !== "k" || !(event.metaKey || event.ctrlKey)) return;
    // A dialog owns the keyboard while it is open.
    if ($("#modal-root .modal")) return;
    const field = $("#global-search");
    if (!field) return;
    event.preventDefault();
    field.focus();
    field.select();
  });
}

// The element that raised the open dialog, so focus can return to it.
let modalOpener = null;

// Dismisses the dialog and undoes what opening it changed: the key handler and
// the caller's place in the tab order.
function closeModal() {
  const root = $("#modal-root");
  if (!root.innerHTML) return;
  root.innerHTML = "";
  document.removeEventListener("keydown", modalKeydown, true);
  const opener = modalOpener;
  modalOpener = null;
  if (opener && document.contains(opener)) opener.focus();
}

// Escape dismisses. Tab cycles inside the dialog rather than walking the page
// behind it, which is otherwise still reachable and still operable.
function modalKeydown(event) {
  const dialog = $("#modal-root .modal");
  if (!dialog) return;
  if (event.key === "Escape") {
    event.preventDefault();
    closeModal();
    return;
  }
  if (event.key !== "Tab") return;
  const stops = [...dialog.querySelectorAll(FOCUSABLE)].filter(
    (el) => !el.disabled && el.offsetParent !== null,
  );
  if (!stops.length) return;
  const first = stops[0],
    last = stops[stops.length - 1];
  if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    first.focus();
  } else if (event.shiftKey && document.activeElement === first) {
    event.preventDefault();
    last.focus();
  }
}

const FOCUSABLE =
  'input:not([type="hidden"]), select, textarea, button, a[href], [tabindex]:not([tabindex="-1"])';

// Copy buttons, wherever they are drawn.
function bindCopyButtons(root) {
  (root || document).querySelectorAll("[data-copy]").forEach(
    (b) =>
      (b.onclick = () => {
        const code = b.closest(".copy-field")?.querySelector("code");
        const text = b.dataset.copy || code?.textContent || "";
        navigator.clipboard?.writeText(text);
        const original = b.textContent;
        b.textContent = "Copied";
        setTimeout(() => (b.textContent = original), 1200);
      }),
  );
}

function modal(
  title,
  body,
  confirm = "Confirm",
  danger = false,
  onConfirm = null,
  opts = {},
) {
  const help = FORM_HELP[opts.help];
  setHTML(
    $("#modal-root"),
    `<div class="modal-backdrop"><div class="modal${opts.wide ? " modal-wide" : ""}" role="dialog" aria-modal="true" aria-labelledby="modal-title"><div class="modal-head"><h3 id="modal-title">${title}</h3>${help ? `<button class="help-toggle" data-help-toggle title="What is this?" aria-label="What is this?">?</button>` : ""}<button class="icon-btn" data-close style="margin-left:auto">×</button></div><div class="modal-body">${help ? `<div class="help-panel" id="form-help" hidden><b>${escapeHTML(help.title)}</b><ul>${help.points.map((point) => `<li>${escapeHTML(point)}</li>`).join("")}</ul></div>` : ""}${body}</div><div class="modal-foot">${opts.viewer ? "" : '<button class="btn" data-close>Cancel</button>'}<button class="btn ${danger ? "btn-danger" : "btn-primary"}" data-confirm>${confirm}</button></div></div></div>`,
  );
  modalOpener = document.activeElement;
  document.addEventListener("keydown", modalKeydown, true);
  document.querySelectorAll("[data-close]").forEach((b) => (b.onclick = closeModal));
  // A dialog is drawn outside the page bind() walks, so anything it offers has
  // to be wired here.
  bindCopyButtons($("#modal-root"));
  // Focus starts on the first field so the dialog is usable from the keyboard
  // without tabbing through the page it opened over. A viewer has nothing to
  // fill in, so its close button takes the focus instead.
  const firstField = opts.viewer
    ? null
    : [...($("#modal-root .modal-body")?.querySelectorAll(FOCUSABLE) || [])].find(
        // A disabled or hidden field silently refuses focus, leaving it on the
        // page behind the dialog.
        (el) => !el.disabled && el.offsetParent !== null,
      );
  (firstField || $("#modal-root [data-close]"))?.focus();
  // Threshold unit follows the metric: a byte-rate selector for a rate, a
  // suffix for anything else.
  if ($("#rule-metric")) {
    const applyUnit = () => {
      const spec = readingOf($("#rule-metric").value);
      $("#rule-probe-row").hidden = pingProbe($("#rule-metric").value)?.address === undefined;
      const rate = spec.unit === "rate";
      $("#rule-threshold-unit").style.display = rate ? "" : "none";
      $("#rule-threshold-unit-text").style.display = rate ? "none" : "";
      $("#rule-threshold-unit-text").textContent = UNIT_SUFFIX[spec.unit] || "";
      $("#rule-threshold").max = UNIT_MAX[spec.unit] ?? "";
      // Only a counter that keeps its total can rise from one sample to the next.
      const increased = $('#rule-operator option[value="increased"]');
      increased.hidden = increased.disabled = !spec.cumulative;
      if (!spec.cumulative && $("#rule-operator").value === "increased") $("#rule-operator").value = ">";
      setHTML(
        $("#rule-metric-hint"),
        escapeHTML(spec.hint || "A reading a node sends, such as fs_root or link_eth0."),
      );
    };
    // The whole condition read back as one sentence, so the operator, the
    // number, its unit, and the duration are seen together.
    const preview = () => {
      const duration = $("#rule-duration")?.value.trim() || "0s";
      if ($("#rule-kind").value === "vm-state") {
        setHTML(
          $("#rule-preview"),
          escapeHTML(`Fires when a VM is crashed, or shut off or paused by a host fault, for ${duration}`),
        );
        return;
      }
      const kind = $("#rule-kind").value;
      if (WATCH_TEXT[kind]) {
        const targets = pickedTargets(kind).join(", ");
        setHTML(
          $("#rule-preview"),
          targets
            ? escapeHTML(`Fires when any of ${targets} ${WATCH_TEXT[kind].verb} for ${duration}`)
            : "Add a target to see when this rule fires.",
        );
        return;
      }
      const metric = $("#rule-metric").value;
      const spec = readingOf(metric);
      const raw = $("#rule-threshold").value.trim();
      const unit =
        spec.unit === "rate"
          ? " " + $("#rule-threshold-unit").selectedOptions[0]?.textContent
          : UNIT_SUFFIX[spec.unit] || "";
      setHTML(
        $("#rule-preview"),
        raw === ""
          ? "Enter a threshold to see when this rule fires."
          : escapeHTML(
              // A log count is a total over the duration, not a level that
              // has to hold for it.
              spec.source === "logs"
                ? `Fires when ${metricLabel(metric)} within ${duration} is ${$("#rule-operator").value} ${raw}`
                : $("#rule-operator").value === "increased"
                  ? risesSentence(metric, raw, duration)
                  : `Fires when ${metricLabel(metric)} stays ${$("#rule-operator").value} ${raw}${unit} for ${duration}`,
            ),
      );
    };
    const changed = () => {
      applyUnit();
      preview();
    };
    // "Another reading…" swaps the select for a text box under the same id, for
    // a mount or NIC no node has reported yet.
    $("#rule-metric").onchange = (event) => {
      if (event.target.value === "__custom__") {
        const input = document.createElement("input");
        input.placeholder = "fs_var_lib_mysql";
        event.target.removeAttribute("id");
        input.id = "rule-metric";
        event.target.replaceWith(input);
        input.oninput = changed;
        input.focus();
      }
      changed();
    };
    ["#rule-operator", "#rule-threshold-unit"].forEach((s) => ($(s).onchange = preview));
    $("#rule-kind").onchange = () => {
      const kind = $("#rule-kind").value;
      document.querySelectorAll("#modal-root [data-watch-kind]").forEach((fields) => (fields.hidden = fields.dataset.watchKind !== kind));
      $("#rule-name").placeholder = t(RULE_NAME_EXAMPLE[kind] || RULE_NAME_EXAMPLE.metric);
      $("#rule-vm-fields").hidden = kind !== "vm-state";
      $("#rule-metric-fields").hidden = kind !== "metric";
      preview();
    };
    // The chips write the hidden field without an input event; watch the lists.
    document
      .querySelectorAll("#modal-root [data-watch-kind] [data-tag-chips]")
      .forEach((chips) => new MutationObserver(preview).observe(chips, { childList: true }));
    ["#rule-threshold", "#rule-duration"].forEach((s) => $(s) && ($(s).oninput = preview));
    changed();
  }
  // Checkbox pickers: filter by text, kind, and "selected" without
  // rebuilding the list, so a tick stays while the filter moves around it.
  document.querySelectorAll("#modal-root [data-picker]").forEach((picker) => {
    const rows = [...picker.querySelectorAll("[data-picker-row]")];
    const search = picker.querySelector("[data-picker-search]");
    const only = picker.querySelector("[data-picker-only]");
    const count = picker.querySelector("[data-picker-count]");
    const kindChips = [...picker.querySelectorAll("[data-picker-kind]")];
    let kind = "";
    const apply = () => {
      const query = search.value.trim().toLowerCase();
      const onlyPicked = only.classList.contains("active");
      let shown = 0;
      for (const row of rows) {
        const visible = pickerRowShown(
          { kind: row.dataset.kind, text: row.dataset.text, checked: row.querySelector("input").checked },
          { kind, query, onlyPicked },
        );
        row.hidden = !visible;
        if (visible) shown += 1;
      }
      const selected = rows.filter((row) => row.querySelector("input").checked).length;
      count.textContent = translateLive(
        `${shown} shown${selected ? ` · ${selected} selected` : ""}`,
      );
    };
    search.oninput = apply;
    kindChips.forEach((chip) => {
      chip.onclick = () => {
        kind = chip.dataset.pickerKind;
        kindChips.forEach((other) => other.classList.toggle("active", other === chip));
        apply();
      };
    });
    only.onclick = () => {
      only.classList.toggle("active");
      apply();
    };
    // A selection made under one filter has to stay visible in the count.
    rows.forEach((row) => row.querySelector("input").addEventListener("change", apply));
    apply();
  });

  // "Custom…" on a plain select swaps it for a text box carrying the same id,
  // so payload builders keep reading one field.
  document.querySelectorAll("[data-custom-select]").forEach((select) => {
    select.onchange = () => {
      if (select.value !== "__custom__") return;
      const input = document.createElement("input");
      input.id = select.id;
      select.removeAttribute("id");
      select.replaceWith(input);
      input.focus();
    };
  });
  // Tag and path pickers: chips are the value, held in a hidden input as a
  // comma-separated list so the payload builders stay unchanged.
  document.querySelectorAll("[data-tag-picker]").forEach((picker) => {
    const field = $(`#${picker.dataset.tagPicker}`);
    const chips = picker.querySelector("[data-tag-chips]");
    const keySelect = picker.querySelector("[data-tag-key]");
    const valueSelect = picker.querySelector("[data-tag-value]");
    const sync = () => {
      const values = [...chips.querySelectorAll("[data-tag-remove]")].map(
        (b) => b.dataset.tagRemove,
      );
      field.value = values.join(", ");
      chips
        .querySelectorAll("[data-tag-remove]")
        .forEach((b) => (b.onclick = () => (b.parentElement.remove(), sync())));
    };
    // "Custom…" turns a select into a text box for a value not observed yet.
    const custom = (select, placeholder) => {
      if (select.value !== "__custom__") return;
      const input = document.createElement("input");
      input.placeholder = placeholder;
      input.dataset[select.dataset.tagKey !== undefined ? "tagKey" : "tagValue"] =
        "";
      input.className = "tag-custom";
      select.replaceWith(input);
      input.focus();
      return input;
    };
    if (keySelect)
      keySelect.onchange = () => {
        if (custom(keySelect, "tag key")) return;
        const values = knownTags().get(keySelect.value) || new Set();
        setHTML(
          valueSelect,
          [...values]
            .sort()
            .map(
              (value) =>
                `<option value="${escapeHTML(value)}">${escapeHTML(value)}</option>`,
            )
            .join("") + '<option value="__custom__">Custom…</option>',
        );
      };
    valueSelect.onchange = () => custom(valueSelect, "value");
    picker.querySelector("[data-tag-add]").onclick = () => {
      const key = picker.querySelector("[data-tag-key]");
      const value = picker.querySelector("[data-tag-value]");
      if (!value.value || value.value === "__custom__") return;
      if (key && (!key.value || key.value === "__custom__")) return;
      const entry = key ? `${key.value}=${value.value}` : value.value;
      if (field.value.split(", ").filter(Boolean).includes(entry)) return;
      chips.insertAdjacentHTML("beforeend", tagChip(entry));
      sync();
    };
    sync();
  });
  const helpToggle = $("[data-help-toggle]");
  if (helpToggle)
    helpToggle.onclick = () => {
      const panel = $("#form-help");
      panel.hidden = !panel.hidden;
      helpToggle.classList.toggle("active", !panel.hidden);
    };
  // Buttons inside a dialog reach the same action dispatcher as the page.
  document.querySelectorAll("#modal-root [data-action]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.preventDefault();
        action(b.dataset.action, b);
      }),
  );
  bindCopyButtons(document);
  document.querySelectorAll("[data-remove-membership]").forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          await api("/api/v1/memberships/" + b.dataset.removeMembership, {
            method: "DELETE",
          });
          await hydrate();
          closeModal();
          toast("Membership removed", "Resource removed from static group.");
        } catch (error) {
          toast("Request failed", error.message);
        }
      }),
  );
  let stepList = $("[data-runbook-steps]");
  if (stepList) {
    let renumber = () =>
      stepList.querySelectorAll("[data-runbook-step]").forEach((row, index) => {
        row.querySelector("[data-step-number]").textContent = `STEP ${index + 1}`;
        row.querySelector("[data-step-name]").placeholder = `Step ${index + 1}`;
        row.querySelector("[data-remove-step]").disabled =
          stepList.querySelectorAll("[data-runbook-step]").length === 1;
      });
    // Every action that reaches the host may only be stored at high risk: the
    // server refuses the procedure otherwise, and risk is what the console
    // shows an approver above the steps. So choosing such a step sets the risk
    // and holds it there, with the reason beside it, rather than letting the
    // dialog send something that comes back a 400 an operator has to decode.
    let applyRisk = () => {
      let risk = $("#runbook-risk");
      if (!risk) return;
      let forced = changesTheHost(
        [...stepList.querySelectorAll("[data-step-operation]")].map((select) => ({
          operation: select.value,
        })),
      );
      if (forced) risk.value = "high";
      risk.disabled = forced;
      setHTML(
        $("[data-runbook-risk-note]"),
        forced
          ? "<span>This procedure changes the host, so it is high risk and needs an approval. The server refuses it at any lower risk.</span>"
          : "",
      );
    };
    stepList.onclick = (event) => {
      let remove = event.target.closest("[data-remove-step]");
      if (!remove || remove.disabled) return;
      remove.closest("[data-runbook-step]").remove();
      renumber();
      applyRisk();
    };
    // A step shows the inputs its action takes, so choosing another action
    // rewrites them. Written through setHTML, as the protection group's tier
    // control is, so what is inserted is sanitised and translated like the rest
    // of the dialog.
    stepList.onchange = (event) => {
      let select = event.target.closest("[data-step-operation]");
      if (!select) return;
      let row = select.closest("[data-runbook-step]");
      // What is already typed survives a change that still takes it: a unit
      // name is the same unit name whether it is restarted, started or fenced.
      let kept = Object.fromEntries(
        [...row.querySelectorAll("[data-step-parameter]")].map((field) => [
          field.dataset.stepParameter,
          field.value,
        ]),
      );
      let holder = document.createElement("div");
      setHTML(holder, runbookStepParameters(select.value, kept));
      row.querySelector("[data-step-parameters]").replaceWith(holder.firstChild);
      applyRisk();
    };
    $("[data-add-runbook-step]").onclick = () => {
      let holder = document.createElement("div");
      setHTML(holder, runbookStepFields({}, stepList.children.length));
      while (holder.firstChild) stepList.appendChild(holder.firstChild);
      renumber();
      applyRisk();
    };
    renumber();
    applyRisk();
  }
  // A protection group's sources are a list an operator adds rows to. A row
  // added after the dialog opened is written through setHTML, so it is
  // sanitised and translated like everything else the console draws.
  const sourceList = $("[data-protection-sources]");
  if (sourceList && $("[data-add-protection-source]")) {
    const sourceRows = () => sourceList.querySelectorAll("[data-protection-source]");
    const updateSourceButtons = () =>
      sourceRows().forEach(
        (row) => (row.querySelector("[data-remove-source]").disabled = sourceRows().length === 1),
      );
    sourceList.onclick = (event) => {
      const remove = event.target.closest("[data-remove-source]");
      if (!remove || remove.disabled) return;
      remove.closest("[data-protection-source]").remove();
      updateSourceButtons();
    };
    $("[data-add-protection-source]").onclick = () => {
      const holder = document.createElement("div");
      setHTML(holder, protectionSourceFields());
      while (holder.firstChild) sourceList.appendChild(holder.firstChild);
      updateSourceButtons();
    };
    updateSourceButtons();
  }
  // Choosing a standard and a tier is choosing that tier's figures: the two
  // target fields are filled from the table the standard publishes, and each
  // says which article it came from. The dialog does not fill them when it
  // opens, because what is already in them is what the group committed to.
  if ($("#pg-profile")) {
    const profileSelect = $("#pg-profile");
    // The same version the payload will send, so the figures on screen are
    // the figures that get saved -- ticking the move box refills them from
    // the newest version rather than leaving the older one's on display.
    const chosenProfile = () => criteriaProfile(profileSelect.value, shownProfileVersion());
    const applyTier = () => {
      const profile = chosenProfile();
      const fill = protectionTierFill(
        state.liveCriteriaProfiles || [],
        profile?.id,
        profile?.version,
        $("#pg-tier").value,
      );
      if (!fill) {
        setHTML($("#pg-rto-source"), "");
        setHTML($("#pg-rpo-source"), "");
        return;
      }
      $("#pg-rto").value = fill.rtoMinutes == null ? "" : fill.rtoMinutes;
      $("#pg-rpo").value = fill.rpoMinutes == null ? "" : fill.rpoMinutes;
      setHTML(
        $("#pg-rto-source"),
        targetSource(fill.rtoText, fill.rtoArticle, fill.rtoMinutes != null),
      );
      setHTML(
        $("#pg-rpo-source"),
        targetSource(fill.rpoText, fill.rpoArticle, fill.rpoMinutes != null),
      );
    };
    const wireTier = () => ($("#pg-tier").onchange = applyTier);
    const rebuildTiers = () => {
      const holder = document.createElement("div");
      setHTML(holder, protectionTierControl(chosenProfile(), ""));
      $("#pg-tier").replaceWith(holder.firstChild);
      wireTier();
      applyTier();
    };
    profileSelect.onchange = rebuildTiers;
    if ($("#pg-profile-move")) $("#pg-profile-move").onchange = rebuildTiers;
    wireTier();
  }
  let permissionList = $("[data-role-permissions]");
  if (permissionList && $("[data-add-role-permission]")) {
    let updatePermissionButtons = () =>
      permissionList
        .querySelectorAll("[data-role-permission]")
        .forEach(
          (row) =>
            (row.querySelector("[data-remove-permission]").disabled =
              permissionList.querySelectorAll("[data-role-permission]").length === 1),
        );
    permissionList.onclick = (event) => {
      let remove = event.target.closest("[data-remove-permission]");
      if (!remove || remove.disabled) return;
      remove.closest("[data-role-permission]").remove();
      updatePermissionButtons();
    };
    $("[data-add-role-permission]").onclick = () => {
      permissionList.insertAdjacentHTML("beforeend", rolePermissionFields());
      updatePermissionButtons();
    };
    updatePermissionButtons();
  }
  const confirmButton = $("[data-confirm]");
  confirmButton.onclick = async () => {
    if (!onConfirm) {
      // No request was made; no toast.
      closeModal();
      return;
    }
    // One press, one request; the button returns only if the dialog stays open.
    if (confirmButton.disabled) return;
    confirmButton.disabled = true;
    try {
      const keepOpen = await onConfirm();
      if (keepOpen === true) {
        confirmButton.disabled = false;
        return;
      }
      closeModal();
      toast(title, "Request completed successfully.");
    } catch (error) {
      toast("Request failed", error.message);
      confirmButton.disabled = false;
    }
  };
}
// Destructive dialog body, led by the name of the record the button belonged to.
function confirmTarget(el, consequence) {
  const name = el?.dataset?.targetName;
  return `${name ? `<p class="confirm-target"><strong>${escapeHTML(name)}</strong></p>` : ""}<p>${consequence}</p>`;
}
// Failures stay up longer than confirmations and are marked.
function toast(title, detail) {
  const failed = /failed|denied|unavailable|error/i.test(title);
  setHTML(
    $("#toast-root"),
    `<div class="toast ${failed ? "failed" : ""}"><strong>${escapeHTML(title)}</strong><div>${escapeHTML(detail)}</div></div>`,
  );
  setTimeout(() => ($("#toast-root").innerHTML = ""), failed ? 6000 : 3200);
}
function resourceFields(resource = {}) {
  let types = ["node", "hypervisor", "vm", "container", "process"],
    health = ["healthy", "warning", "critical", "unknown", "maintenance"],
    // An agent describes its own resources; the alias and tags are all an
    // operator sets on them.
    locked = resource.agentId ? "disabled" : "";
  return `<div class="form-row"><label>NAME</label><input id="resource-name" value="${escapeHTML(resource.reportedName || resource.name || "")}" placeholder="e.g. legacy-node-01" ${locked}></div><div class="form-row"><label>ALIAS</label><input id="resource-alias" value="${escapeHTML(resource.alias || "")}" placeholder="e.g. Billing DB"><div class="field-hint">Shown in place of the name across the console. Agents never change it; leave empty to show the name.</div></div><div class="form-row"><label>TYPE</label><select id="resource-type" ${locked}>${types.map((value) => `<option value="${value}" ${resource.type === value ? "selected" : ""}>${value}</option>`).join("")}</select></div><div class="form-row"><label>HEALTH</label><select id="resource-health" ${locked}>${health.map((value) => `<option value="${value}" ${resource.health === value ? "selected" : ""}>${value}</option>`).join("")}</select></div><div class="form-row"><label>TAGS</label><input id="resource-tags" value="${Object.entries(
    resource.tags || {},
  )
    .map(([key, value]) => `${escapeHTML(key)}=${escapeHTML(value)}`)
    .join(
      ", ",
    )}" placeholder="environment=production, owner=platform"></div><div class="form-row"><label>ATTRIBUTES</label><input id="resource-attributes" ${locked} value="${Object.entries(
    resource.attributes || {},
  )
    .map(([key, value]) => `${escapeHTML(key)}=${escapeHTML(value)}`)
    .join(
      ", ",
    )}" placeholder="ip=192.0.2.10, os=linux"></div>${resource.agentId ? '<div class="warning-box">This resource is described by its agent. Only the alias and tags can be changed here.</div>' : ""}`;
}
function resourcePayload() {
  return {
    name: $("#resource-name").value,
    alias: $("#resource-alias").value.trim(),
    type: $("#resource-type").value,
    health: $("#resource-health").value,
    tags: keyValues($("#resource-tags").value),
    attributes: keyValues($("#resource-attributes").value),
  };
}
function bindingFields(binding = {}) {
  let roles = state.liveRoles
      .map(
        (r) =>
          `<option value="${escapeHTML(r.id)}" ${r.id === binding.roleId ? "selected" : ""}>${escapeHTML(r.name)}</option>`,
      )
      .join(""),
    scopes = state.liveScopes
      .map(
        (s) =>
          `<option value="${escapeHTML(s.id)}" ${s.id === binding.scopeId ? "selected" : ""}>${escapeHTML(s.name)}</option>`,
      )
      .join("");
  return `${selectField("binding-subject", "SUBJECT", knownSubjects(true), binding.subjectId || "", { custom: true, skipI18n: true, hint: "A local account or a team." })}<div class="form-row"><label>ROLE</label><select id="binding-role">${roles}</select></div><div class="form-row"><label>SCOPE</label><select id="binding-scope">${scopes}</select></div><div class="form-row"><label>EXPIRES AT</label><input id="binding-expires" type="datetime-local" value="${escapeHTML(binding.expiresAt ? binding.expiresAt.slice(0, 16) : "")}"></div>`;
}
function bindingPayload() {
  let expires = $("#binding-expires").value;
  return {
    subjectId: $("#binding-subject").value,
    roleId: $("#binding-role").value,
    scopeId: $("#binding-scope").value,
    expiresAt: expires ? new Date(expires).toISOString() : null,
  };
}
// Values ticked in one checkPicker.
function pickerValues(name) {
  return [
    ...document.querySelectorAll(`[data-picker="${CSS.escape(name)}"] [data-picker-row] input:checked`),
  ].map((input) => input.value);
}
// Resource rows for checkPicker; the id disambiguates the repeats a fleet is
// full of -- several processes share a name, and only the id says which.
const RESOURCE_KINDS = [
  ["node", "Node"],
  ["hypervisor", "Hypervisor"],
  ["vm", "VM"],
  ["container", "Container"],
  ["process", "Process"],
  ["gone", "Gone"],
];
function resourcePickItems(resources, checked = new Set()) {
  return resources.map((r) => ({
    value: r.id,
    title: r.name,
    sub: `${t(TYPE_LABELS[r.type] || r.type)} · ${resourceIdentity(r)}`,
    kind: r.type,
    text: [r.name, r.type, r.id, resourceIdentity(r)].join(" "),
    checked: checked.has(r.id),
  }));
}

const ALERT_KINDS = [
  ["firing", "Firing"],
  ["acknowledged", "Acknowledged"],
  ["silenced", "Silenced"],
  ["resolved", "Resolved"],
];
// An incident's resources may name one that has since gone -- a container the
// kernel killed is exactly the case, and it is the one the incident is about.
// It stays listed and ticked: the timeline pulls activity by resource, so
// dropping it would lose sight of the thing that failed.
function incidentResourceItems(checked) {
  const listed = new Set(state.liveResources.map((resource) => resource.id));
  return [
    ...resourcePickItems(state.liveResources, checked),
    ...[...checked]
      .filter((id) => !listed.has(id))
      .map((id) => ({ value: id, title: id, sub: t("no longer running"), kind: "gone", text: id, checked: true })),
  ];
}

// How a threshold reads in each unit of the server's metric catalog.
const UNIT_SUFFIX = { percent: "%", ms: " ms" };
const UNIT_MAX = { percent: 100, bool: 1 };
// The catalog entry for a metric, or a bare count for a name it does not know,
// so an unknown name is shown as typed rather than as a percentage.
const readingOf = (metric) =>
  metricReading(state.metricCatalog, metric) || { name: metric, unit: "count", label: metric, hint: "" };
// A stored threshold in the unit its metric is read in: a rate as bytes per
// second scaled to KB/MB/GB, anything else with its suffix.
function thresholdLabel(rule) {
  const { unit } = readingOf(rule.metric);
  if (unit === "rate") return `${formatBytes(rule.threshold)}/s`;
  return `${rule.threshold}${UNIT_SUFFIX[unit] || ""}`;
}
const RATE_UNITS = [
  ["B/s", 1],
  ["KB/s", 1024],
  ["MB/s", 1024 ** 2],
  ["GB/s", 1024 ** 3],
];

// Splits a bytes/second threshold into the largest unit that keeps it readable.
function rateParts(bytesPerSecond) {
  const value = Number(bytesPerSecond) || 0;
  for (let i = RATE_UNITS.length - 1; i > 0; i--) {
    if (value >= RATE_UNITS[i][1]) return { value: value / RATE_UNITS[i][1], scale: RATE_UNITS[i][1] };
  }
  return { value, scale: 1 };
}

// The group a resource is filed under. Label groups (OS, arch) rank last so a
// node reads as its cluster or rack.
const GROUP_RANK = { cluster: 0, rack: 1, zone: 2, service: 3 };
function structuralGroup(resourceID) {
  return state.liveMemberships
    .filter((m) => m.resourceId === resourceID)
    .map((m) => state.liveGroups.find((g) => g.id === m.groupId))
    .filter(Boolean)
    .sort((a, b) => (GROUP_RANK[a.type] ?? 9) - (GROUP_RANK[b.type] ?? 9))[0];
}

// Health values map onto the four status colours; "healthy" has no class of
// its own.
const healthTone = (health) =>
  ({ healthy: "ok", warning: "warn", critical: "critical" })[health] ||
  "unknown";

// Short tags for incident timeline entries.
// The timeline answers two questions at different weights: what has been done
// since the incident was declared leads, and what happened just before it folds
// behind a count - often the cause, too noisy to lead with.
function incidentTimelineBody(incident) {
  if (!state.incidentEvents.length)
    return '<div class="empty">No timeline entry yet</div>';
  const declaredAt = Date.parse(incident.createdAt),
    // A check reads the machine and changes nothing, so it folds behind the
    // same count, leaving the entries that changed something in front.
    isCheck = (e) => e.metadata?.effect === "read",
    before = state.incidentEvents.filter((e) => Date.parse(e.createdAt) < declaredAt),
    since = state.incidentEvents.filter((e) => Date.parse(e.createdAt) >= declaredAt),
    checks = since.filter(isCheck),
    changes = since.filter((e) => !isCheck(e)),
    fold = (open, action, count, label) =>
      count
        ? `<button class="btn btn-sm" data-action="${action}" style="margin:0 6px 8px 0">${open ? "Hide" : "Show"} ${count} ${label}</button>`
        : "";
  return (
    `<div>${fold(state.incidentHistoryOpen, "toggle-incident-history", before.length, "before it was declared")}${fold(state.incidentChecksOpen, "toggle-incident-checks", checks.length, "checks")}</div>` +
    (state.incidentHistoryOpen ? before.map(incidentTimelineRow).join("") : "") +
    (state.incidentChecksOpen
      ? since.map(incidentTimelineRow).join("")
      : changes.length
        ? changes.map(incidentTimelineRow).join("")
        : '<div class="empty">Nothing has changed this host since it was declared</div>')
  );
}

// A timeline row. A derived row was not typed by anyone — it is an action the
// server found against this incident's resources — so it is marked as such and
// carries the record it came from, rather than opening the note editor.
// A derived row points at the record it came from, so it opens that record
// rather than the note editor: a shell session opens its recording, an
// operation opens its result. Reading what was typed during the incident is
// the reason to look at the timeline at all.
function incidentTimelineLink(event) {
  const meta = event.metadata || {};
  if (meta.sessionId)
    return {
      action: `data-action="view-terminal-recording" data-session-id="${escapeHTML(meta.sessionId)}"`,
      title: "View the session recording",
    };
  // Only when the operation is still held: the store prunes old ones, and a
  // row that opens an empty dialog is worse than one that does nothing.
  if (meta.operationId && state.liveOperations.some((o) => o.id === meta.operationId))
    return {
      action: `data-action="view-operation" data-operation-id="${escapeHTML(meta.operationId)}"`,
      title: "View the task",
    };
  return null;
}

function incidentTimelineRow(event) {
  const derived = event.source === "derived",
    tag = EVENT_TAGS[event.type] || escapeHTML(event.type.slice(0, 2).toUpperCase()),
    where = event.metadata?.resourceId,
    link = derived ? incidentTimelineLink(event) : null,
    open = derived
      ? link
        ? ` ${link.action} title="${escapeHTML(link.title)}"`
        : ""
      : ` data-incident-event="${escapeHTML(event.id)}" title="View entry"`;
  // Evidence is shown, not linked. Someone attached these lines because they
  // are the reason for a conclusion, and a reader should not have to ask for
  // them -- especially long after the read that found them was let go.
  const excerpt = event.metadata?.excerpt
    ? `<pre class="timeline-excerpt" data-i18n-skip>${escapeHTML(event.metadata.excerpt)}</pre>`
    : "";
  const steps = timelineSteps(event);
  return `<div class="relation-node${derived && !link ? " timeline-derived" : " clickable"}${derived ? " timeline-derived-row" : ""}"${open}><span class="resource-icon">${tag}</span><div><b>${escapeHTML(event.message)}</b><div class="muted"><span>${escapeHTML(event.actor || "—")}</span> · ${formatWhen(event.createdAt)}${where ? ` · <span class="mono">${escapeHTML(where)}</span>` : ""}${derived ? ' · <span class="timeline-auto">recorded elsewhere</span>' : ""}</div>${steps}${excerpt}</div></div>`;
}

// The steps inside one entry. A shell session is one entry with its lifecycle
// underneath, not a row per stage.
function timelineSteps(event) {
  const meta = event.metadata || {};
  const steps = [];
  if (meta.requestedAt)
    steps.push(`Requested by ${escapeHTML(meta.requestedBy || "—")} · ${formatWhen(meta.requestedAt)}`);
  if (meta.approvedAt)
    steps.push(`Approved by ${escapeHTML(meta.approvedBy || "—")} · ${formatWhen(meta.approvedAt)}`);
  if (meta.closedAt) steps.push(`Closed · ${formatWhen(meta.closedAt)}`);
  if (meta.heldFor) steps.push(`Held for ${escapeHTML(meta.heldFor)}`);
  if (meta.commands) steps.push(`${escapeHTML(meta.commands)} commands sent`);
  if (!steps.length) return "";
  return `<ul class="timeline-steps">${steps.map((step) => `<li>${step}</li>`).join("")}</ul>`;
}

const EVENT_TAGS = {
  declared: "IN",
  evidence: "EV",
  note: "NO",
  status: "ST",
  resource: "RS",
  operation: "OP",
  terminal: "SH",
  approval: "AP",
  alert: "AL",
};

// The one-line installer. Over plain HTTP the script itself is fetched in the
// clear, so the reviewable form is offered instead of piping it into a shell.
// The agent runs unprivileged, so each collection needs its own group. The
// installer grants only what is enabled here. A --no- option is on until turned
// off; the others are off until asked for. The last two entries let the server
// act on the host, so the installer refuses them over plain http.
const INSTALL_OPTIONS = [
  ["logs", "Logs", "--no-logs", "Reads the system journal and /var/log. Needs the systemd-journal and adm groups."],
  ["containers", "Containers", "--no-containers", "Discovers containers and reads their cgroup usage. Needs the container runtime group."],
  ["vms", "Virtual machines", "--no-vms", "Discovers guests and reads their usage from the hypervisor. Needs the libvirt group."],
  ["persistentJournal", "Reboot logs", "--no-persistent-journal", "Keeps the journal across reboots. A Storage= the host already sets is left alone."],
  ["terminal", "Remote shell", "--terminal", "Offers approval-gated shell sessions on this host. Off unless chosen, and only over https.", true],
  ["autoUpdate", "Automatic updates", "--auto-update", "Lets the server replace the agent binary. Off unless chosen, and only over https. Without it, update the host by running the install command again.", true],
];

const installDefaults = () => Object.fromEntries(INSTALL_OPTIONS.map(([key, , flag]) => [key, flag.startsWith("--no-")]));

// The installer's own rule: https, or http to the host itself, where no
// network lies between the agent and the server.
function serverUrlIsPrivate(origin) {
  const { protocol, hostname } = new URL(origin);
  return protocol === "https:" || ["127.0.0.1", "localhost", "[::1]"].includes(hostname);
}

// Options the installer would carry out for a server at origin.
function effectiveInstallOptions(origin, options) {
  if (serverUrlIsPrivate(origin)) return options;
  const effective = { ...options };
  for (const [key, , , , remote] of INSTALL_OPTIONS) if (remote) effective[key] = false;
  return effective;
}

function installCommands(origin, token, options = {}) {
  const effective = effectiveInstallOptions(origin, options);
  const flags = INSTALL_OPTIONS.filter(([key, , flag]) =>
    flag.startsWith("--no-") ? effective[key] === false : effective[key] === true,
  )
    .map(([, , flag]) => flag)
    .join(" ");
  const args = `${token}${flags ? " " + flags : ""}`;
  return {
    pipe: `curl -fsSL ${origin}/api/v1/agent-install.sh | sudo sh -s -- ${args}`,
  };
}

// The install block, rebuilt whenever a collection option changes.
function installBlock(origin, token, options) {
  const commands = installCommands(origin, token, options);
  const effective = effectiveInstallOptions(origin, options);
  const plainHttp = !serverUrlIsPrivate(origin);
  const toggles = INSTALL_OPTIONS.map(
    ([key, label, , hint, remote]) =>
      `<label class="check-row" title="${escapeHTML(hint)}"><input type="checkbox" data-install-option="${key}" ${effective[key] ? "checked" : ""} ${remote && plainHttp ? "disabled" : ""}> ${label}</label>`,
  ).join("");
  const httpWarning = plainHttp
    ? `<div class="warning-box">Remote shell and automatic updates need https. This console is served over plain http, where anyone on the network path could send a host commands or a binary, so the installer leaves both off.</div>`
    : "";
  return `<div class="form-row" style="margin-top:12px"><label>COLLECTION</label><div class="check-grid">${toggles}</div><div class="field-hint">The installer grants only the group each enabled collection needs.</div>${httpWarning}</div><div class="form-row"><label>ONE-LINE INSTALL</label><div class="copy-field wrap"><code>${escapeHTML(commands.pipe)}</code><button class="btn btn-sm" data-copy="${escapeHTML(commands.pipe)}">Copy</button></div><div class="field-hint">Verifies the checksum, installs the service, and enrols. Run before the token expires.</div></div>`;
}

// Help shown behind the [?] on create and edit dialogs.
const FORM_HELP = {
  relation: {
    title: "Attach resource",
    points: [
      "Links a manually registered resource to this host so it appears under its sub-resources and inherits scope through the link.",
      "Only resources below this one in the hierarchy are offered: node > vm > container > process.",
      "Agent-managed resources are attached by their own inventory and are not listed here.",
      "hosts and runs are ownership; contains is grouping; depends_on records a dependency without ownership, so it does not propagate scope.",
    ],
  },
  resource: {
    title: "Unmanaged resource",
    points: [
      "For hosts and services no agent reports on. An agent-managed resource is created automatically and cannot be deleted here.",
      "Type places it in the hierarchy: node > vm > container > process.",
      "Health is what the console shows until a metric or alert says otherwise.",
      "Tags drive dynamic group membership and alert rule selectors. Use key=value pairs separated by commas.",
    ],
  },
  group: {
    title: "Node group",
    points: [
      "Groups aggregate health and capacity, and a group's path is the scope a role binding can be limited to.",
      "Type is what the group means: rack, cluster, service, or zone. The infrastructure map groups by it.",
      "Path is the hierarchy position, such as production/dc-1/rack-08. Scopes match on it by prefix.",
      "Static membership is chosen by hand; dynamic membership follows the tag selector and updates itself.",
    ],
  },
  alertRule: {
    title: "Alert rule",
    points: [
      "An alert is raised only after the condition holds continuously for the duration.",
      "CPU, memory, and disk are percentages of capacity. The network metrics are a byte rate; pick the unit beside the threshold.",
      "A service rule watches systemd units on nodes. Active and reloading are healthy; failed, stopped, restarting, and missing units are not. Nodes whose agent is offline are not evaluated.",
      "A VM rule watches libvirt guests for a stop the host caused, told apart by libvirt's reason: shut off after a crash or failed start, or paused on an I/O error. A guest shut down by its owner does not fire.",
      "Scope limits the rule to a hierarchy path; the tag selector narrows it further to resources carrying every tag.",
      "Editing, disabling, or deleting a rule resolves the alerts it raised and restarts its duration.",
    ],
  },
  silence: {
    title: "Silence window",
    points: [
      "Matching alerts are suppressed for the window; the underlying condition is still evaluated.",
      "Existing matching alerts move to silenced when the window opens.",
      "A reason is required, and the notice number ties the window to the announcement of the work. Alerts on a window lists every alert that was open during it.",
      "Scope and tag selector decide what matches. Leave the selector empty to cover the whole scope.",
    ],
  },
  incident: {
    title: "Incident",
    points: [
      "Declare one when something needs coordinated response; the timeline records every change with its author.",
      "An incident needs at least one resource or alert. Resources of linked alerts are added automatically.",
      "The commander is the person accountable for the response, not necessarily the one who declared it.",
    ],
  },
  user: {
    title: "Account",
    points: [
      "An account signs in; what it may do comes from role bindings, not from the account itself.",
      "Assigning a role here creates the binding for you. Fine-grained access is managed under Role bindings.",
      "Disabling blocks sign-in and ends existing sessions but keeps the account and its audit trail.",
    ],
  },
  scope: {
    title: "Scope",
    points: [
      "A scope is the set of hierarchy paths a role binding applies to.",
      "Paths match by prefix: production/dc-1 covers everything beneath it.",
      "A tag selector restricts the scope further to resources carrying every tag.",
    ],
  },
  role: {
    title: "Role",
    points: [
      "A role is a list of resource and action pairs; * means every resource or every action.",
      "A role grants nothing on its own until a binding attaches it to a subject and a scope.",
      "System roles cannot be edited, so a working administrator role always remains.",
    ],
  },
  binding: {
    title: "Role binding",
    points: [
      "A binding is what actually grants access: it attaches a role to a subject within a scope.",
      "The subject is a local account or a team.",
      "An expiry makes the grant temporary; the binding stops applying once it passes.",
    ],
  },
  runbook: {
    title: "Runbook",
    points: [
      "A runbook is an ordered list of agent operations run against one target node.",
      "Risk decides whether an execution needs a second person's approval before it runs.",
      "Only operations on the agent's allowlist execute, whatever the runbook asks for.",
    ],
  },
  operation: {
    title: "Agent task",
    points: [
      "Tasks run through the agent on the target node, never over SSH from the server.",
      "Service operations are limited to the agent's allowlist, and a restart needs approval.",
      "The reason is recorded in the audit trail; write what a reviewer would need to know.",
    ],
  },
  terminal: {
    title: "Terminal session",
    points: [
      "A session opens only after another person approves it, and every keystroke and byte of output is recorded.",
      "Recordings are masked for common secret patterns, capped, and expire on their own.",
      "The session runs as the agent's unprivileged account unless the host configures otherwise.",
    ],
  },
  channel: {
    title: "Notification channel",
    points: [
      "A channel is where notifications go; the current type is a generic HTTP webhook.",
      "Routes decide which alerts reach which channel; a channel referenced by a route cannot be deleted.",
    ],
  },
  route: {
    title: "Notification route",
    points: [
      "A route matches alerts by severity, event, scope, and tags, then sends them to its channels.",
      "Evaluation stops at the first matching route unless it is set to continue.",
    ],
  },
  inhibition: {
    title: "Inhibition policy",
    points: [
      "An inhibition suppresses notification for target alerts while a matching source alert is active.",
      "The alert itself keeps firing; only its delivery is held back.",
      "Equal labels decide what counts as related. With none, only alerts on the same resource are compared.",
    ],
  },
};

// What the affected resources were doing when an event was recorded. The window
// is read from retained history, so an event older than the live series still
// resolves.
async function contextAtTime(resourceIDs, when) {
  const at = Date.parse(when);
  const window = `?from=${new Date(at - 30 * 60 * 1000).toISOString()}&to=${new Date(at + 30 * 60 * 1000).toISOString()}`;
  const rows = await Promise.all(
    resourceIDs.slice(0, 6).map(async (id) => {
      try {
        const result = await api(
          `/api/v1/resources/${encodeURIComponent(id)}/metrics${window}`,
        );
        const samples = result.items || [];
        if (!samples.length) return { id, samples: [] };
        // Nearest sample either side of the event.
        const nearest = samples.reduce((best, sample) =>
          Math.abs(Date.parse(sample.timestamp) - at) <
          Math.abs(Date.parse(best.timestamp) - at)
            ? sample
            : best,
        );
        return { id, nearest, drift: Date.parse(nearest.timestamp) - at, samples };
      } catch {
        return { id, samples: [] };
      }
    }),
  );
  return rows;
}

const CONTEXT_TOLERANCE = 10 * 60 * 1000;

function contextTable(rows) {
  const usable = rows.filter(
    (row) => row.nearest && Math.abs(row.drift) <= CONTEXT_TOLERANCE,
  );
  if (!usable.length)
    return '<div class="empty">No metric sample covers this moment</div>';
  const pct = (value) => `${Number(value || 0).toFixed(1)}%`;
  return `<div class="table-wrap"><table class="table compact"><thead><tr><th>Resource</th><th class="num">CPU</th><th class="num">Memory</th><th class="num">Disk</th><th class="num">Offset</th></tr></thead><tbody data-i18n-skip>${usable
    .map(
      (row) =>
        `<tr><td>${escapeHTML(resourceName(row.id))}</td><td class="num mono">${pct(row.nearest.cpu)}</td><td class="num mono">${pct(row.nearest.memory)}</td><td class="num mono">${pct(row.nearest.disk)}</td><td class="num mono muted">${(row.drift / 1000).toFixed(0)}s</td></tr>`,
    )
    .join("")}</tbody></table></div>`;
}

function resourceName(id) {
  return findResource(id)?.name || id;
}

// Lookups by ID over whatever is loaded, rebuilt only when a list is replaced.
// Pages call these once per row, and a scan per row over the fleet is what
// made long tables slow.
let lookup = {};
function lookups() {
  const { liveResources, liveProcesses, liveRelations } = state;
  if (
    lookup.resources !== liveResources ||
    lookup.processes !== liveProcesses ||
    lookup.relations !== liveRelations
  ) {
    const byId = new Map();
    const machineOfAgent = new Map();
    for (const resource of liveResources) {
      byId.set(resource.id, resource);
      if (resource.agentId && ["node", "hypervisor"].includes(resource.type))
        machineOfAgent.set(resource.agentId, resource);
    }
    for (const resource of liveProcesses) byId.set(resource.id, resource);
    const parentOf = new Map();
    for (const relation of liveRelations)
      if (["hosts", "runs"].includes(relation.type))
        parentOf.set(relation.targetId, relation.sourceId);
    lookup = {
      resources: liveResources,
      processes: liveProcesses,
      relations: liveRelations,
      byId,
      machineOfAgent,
      parentOf,
    };
  }
  return lookup;
}

// A resource is drawn under its alias when it has one. The reported name stays
// beside it, for the line under the name and for the edit form.
function aliased(resource) {
  return resource?.alias
    ? { ...resource, name: resource.alias, reportedName: resource.name }
    : resource;
}
function aliasedItems(result) {
  return { ...result, items: (result?.items || []).map(aliased) };
}

function findResource(id) {
  return (
    lookups().byId.get(id) ||
    state.liveFilteredResources.find((r) => r.id === id) ||
    (state.selectedResource?.id === id ? state.selectedResource : undefined)
  );
}

// Machines and their workloads, plus the processes when they have been loaded.
function allResources() {
  return state.liveProcesses.length
    ? state.liveResources.concat(state.liveProcesses)
    : state.liveResources;
}

// The whole fleet, processes fetched now if they are not already loaded.
async function everyResource() {
  const processes = await apiCollection("/api/v1/resources?type=process", 1000)
    .then((result) => aliasedItems(result).items)
    .catch(() => state.liveProcesses);
  return state.liveResources.concat(processes);
}

// Display names for resource types. Capitalised so the language patterns that
// translate a "<Type> <count>" chip apply to them.
const SEVERITY_LABELS = { error: "Error", warn: "Warning", info: "Info" };

const TYPE_LABELS = {
  node: "Node",
  hypervisor: "Hypervisor",
  vm: "VM",
  container: "Container",
  process: "Process",
};

// Whether the logs that say why a node rebooted survive the reboot: journald
// keeps them only when it writes under /var/log/journal. An agent older than
// the check sends nothing, which is unknown rather than lost.
const JOURNAL_STORAGE = {
  persistent: "Kept across reboots",
  volatile: "Lost at reboot",
};
function journalStorageFact(inventory) {
  const label = JOURNAL_STORAGE[inventory.journalStorage] || "Unknown";
  const tone = inventory.journalStorage === "volatile" ? "status-pill warn" : "";
  return `<div class="spec"><label>Reboot logs</label><span class="${tone}">${label}</span></div>`;
}

// The node a workload runs on, from the structural relations.
// Where a workload runs. Process links are not loaded with the rest, since
// there is one per process; a process runs on the machine its agent reports.
function hostResource(resourceID, resource = findResource(resourceID)) {
  const { parentOf, byId, machineOfAgent } = lookups();
  const parent = parentOf.get(resourceID);
  if (parent) return byId.get(parent);
  if (resource?.type === "process" && resource.agentId)
    return machineOfAgent.get(resource.agentId);
  return undefined;
}

function hostOf(resourceID) {
  return hostResource(resourceID)?.name || "";
}

// The address a resource answers on. A workload has none of its own, so it is
// reached at its host's -- which is the address an operator would dial.
function addressOf(resource) {
  if (!resource) return "—";
  const own = resource.attributes?.address;
  if (own) return own;
  return hostResource(resource.id)?.attributes?.address || "—";
}

// The line under a resource name that tells two same-named rows apart. A fleet
// runs one `bash` per session and one `(sd-pam)` per login, so the name alone
// never identifies a row: a node is known by the address it answers on, and a
// workload by the host and the pid or container id it holds there. A table
// with its own Address column passes `besideAddress`, and the line leaves the
// address to that column.
function resourceIdentity(resource, besideAddress = false) {
  if (!resource) return "";
  // Under an alias, the name the agent reports is what tells the row apart.
  const identity = machineIdentity(resource, besideAddress);
  return resource.reportedName ? `${resource.reportedName} · ${identity}` : identity;
}

function machineIdentity(resource, besideAddress = false) {
  const attributes = resource.attributes || {};
  const address = besideAddress ? "" : attributes.address;
  const hostname = attributes.hostname !== resource.name && attributes.hostname;
  if (["node", "hypervisor"].includes(resource.type))
    return address || hostname || resource.id;
  const parts = [];
  const host = hostOf(resource.id);
  if (host) parts.push(host);
  if (resource.type === "process" && attributes.pid)
    parts.push("pid " + attributes.pid);
  else if (address) parts.push(address);
  else if (attributes.id) parts.push(attributes.id);
  return parts.join(" · ") || resource.id;
}

// Load states, named as the map legend names them.
const LOAD_LABELS = {
  idle: "Idle",
  normal: "Normal",
  busy: "Busy",
  saturated: "Saturated",
};

// A fixed reading reads as its label; one mount's or NIC's reading is its
// name, fs_var_lib_mysql, which says which one better than any label.
const metricLabel = (metric) => {
  const reading = readingOf(metric);
  return reading.family ? metric : reading.label;
};

// Rule summaries are stored with the metric identifier; substitute the display
// name so existing alerts read the same as new ones.
const summaryLabel = (summary) => {
  const text = localTimes(summary);
  const metric = /^[a-z][a-z0-9_]*/.exec(text)?.[0];
  return metric ? metricLabel(metric) + text.slice(metric.length) : text;
};

// A service alert's summary leads with a unit name, which is not a reading.
const alertCondition = (alert) =>
  (alert.unit ? alert.summary : summaryLabel(alert.summary)) || "Metric rule condition";

// Identities that can be assigned: local accounts and teams.
function knownSubjects(includeTeams = false) {
  const subjects = state.liveUsers.map((user) => user.username);
  if (includeTeams) subjects.push(...state.liveTeams.map((team) => team.id));
  return [...new Set(subjects.filter(Boolean))].sort();
}

// Select over known values. `custom` appends an option that turns the control
// into a text box for a value the console cannot enumerate.
function selectField(id, label, options, value = "", opts = {}) {
  const all = [...new Set([value, ...options].filter(Boolean))];
  const selected = (option) =>
    opts.multiple
      ? (Array.isArray(value) ? value : []).includes(option)
      : option === value;
  const list = opts.multiple ? [...new Set(options.filter(Boolean))] : all;
  return `<div class="form-row"><label>${label}</label><select id="${id}" ${opts.multiple ? `multiple size="${Math.min(5, Math.max(3, list.length))}"` : ""} ${opts.custom ? "data-custom-select" : ""} ${opts.skipI18n ? "data-i18n-skip" : ""}>${list.map((option) => `<option value="${escapeHTML(option)}" ${selected(option) ? "selected" : ""}>${escapeHTML(option)}</option>`).join("")}${opts.custom ? '<option value="__custom__">Custom…</option>' : ""}</select>${opts.hint ? `<div class="field-hint">${escapeHTML(opts.hint)}</div>` : ""}</div>`;
}

// Hierarchy paths in use, from groups and from assigned scopes.
function knownScopePaths() {
  const paths = new Set();
  for (const group of state.liveGroups) if (group.path) paths.add(group.path);
  for (const scope of state.liveScopes)
    for (const path of scope.paths || []) if (path) paths.add(path);
  return [...paths].sort();
}

// Scope select over the paths in use. A stored path that matches no group is
// kept as an option, so editing cannot silently drop it.
function scopeField(id, value = "", label = "SCOPE") {
  const options = [...new Set([value, ...knownScopePaths()].filter(Boolean))];
  return `<div class="form-row"><label>${label}</label><select id="${id}" data-i18n-skip>${options.map((path) => `<option value="${escapeHTML(path)}" ${path === value ? "selected" : ""}>${escapeHTML(path)}</option>`).join("")}</select></div>`;
}

// Tag keys and values observed across resources.
function knownTags() {
  const tags = new Map();
  for (const resource of state.liveResources)
    for (const [key, value] of Object.entries(resource.tags || {})) {
      if (!tags.has(key)) tags.set(key, new Set());
      tags.get(key).add(String(value));
    }
  return tags;
}

// Tag selector built from observed key/value pairs. The chosen pairs are held in
// a hidden input as "k=v, k=v" so the existing payload builders are unchanged.
function tagSelectorField(id, selector = {}, label = "TAG SELECTOR", hint = "") {
  const tags = knownTags();
  const keys = [...tags.keys()].sort();
  const pairs = Object.entries(selector).map(([k, v]) => `${k}=${v}`);
  const first = keys[0] || "";
  return `<div class="form-row"><label>${label}</label><div class="tag-picker" data-tag-picker="${id}"><div class="tag-chips" data-tag-chips data-i18n-skip>${pairs.map((pair) => tagChip(pair)).join("")}</div><div class="tag-controls"><select data-tag-key data-i18n-skip>${keys.map((key) => `<option value="${escapeHTML(key)}">${escapeHTML(key)}</option>`).join("")}<option value="__custom__">Custom…</option></select><select data-tag-value data-i18n-skip>${[...(tags.get(first) || [])].sort().map((value) => `<option value="${escapeHTML(value)}">${escapeHTML(value)}</option>`).join("")}<option value="__custom__">Custom…</option></select><button type="button" class="btn btn-sm" data-tag-add>Add</button></div><input type="hidden" id="${id}" value="${escapeHTML(pairs.join(", "))}"></div>${hint ? `<div class="field-hint">${hint}</div>` : ""}</div>`;
}

// A list of values picked from known ones, or typed: hierarchy paths, or the
// service units a rule watches.
function listPickerField(id, values = [], label = "HIERARCHY PATHS", disabled = "", known = knownScopePaths(), hint = "") {
  return `<div class="form-row"><label>${label}</label><div class="tag-picker" data-tag-picker="${id}"><div class="tag-chips" data-tag-chips data-i18n-skip>${values.map((value) => tagChip(value)).join("")}</div><div class="tag-controls"><select data-tag-value data-i18n-skip ${disabled}>${known.map((value) => `<option value="${escapeHTML(value)}">${escapeHTML(value)}</option>`).join("")}<option value="__custom__">Custom…</option></select><button type="button" class="btn btn-sm" data-tag-add ${disabled}>Add</button></div><input type="hidden" id="${id}" value="${escapeHTML(values.join(", "))}"></div>${hint ? `<div class="field-hint">${hint}</div>` : ""}</div>`;
}

function tagChip(pair) {
  return `<span class="tag-chip"><span class="mono">${escapeHTML(pair)}</span><button type="button" data-tag-remove="${escapeHTML(pair)}" aria-label="Remove">×</button></span>`;
}

// The name the rule form suggests, by what the rule watches.
const RULE_NAME_EXAMPLE = { metric: "CPU saturation", service: "Core service down", "vm-state": "VM crashed" };

function alertRuleFields(rule = {}) {
  // A network threshold is stored in bytes/second; show it in the largest unit
  // that keeps the number readable.
  const isRate = readingOf(rule.metric || "cpu").unit === "rate";
  const parts = isRate ? rateParts(rule.threshold) : null;
  const thresholdValue = isRate ? parts.value : (rule.threshold ?? 90);
  const thresholdScale = isRate ? parts.scale : 1;
  // Read top to bottom as the rule reads: what it watches and when it fires,
  // what it applies to, then how loud it is.
  const operators = [
    [">", "> above"],
    [">=", "≥ at or above"],
    ["<", "< below"],
    ["<=", "≤ at or below"],
    ["increased", "Δ rose by more than"],
  ];
  const kind = WATCH_TEXT[rule.kind] || rule.kind === "vm-state" ? rule.kind : "metric";
  return `<div class="form-row"><label>NAME</label><input id="rule-name" value="${escapeHTML(rule.name || "")}" placeholder="${RULE_NAME_EXAMPLE[kind] || RULE_NAME_EXAMPLE.metric}"></div><div class="form-divider">Condition</div><div class="form-row"><label>WATCHES</label><select id="rule-kind"><option value="metric" ${kind === "metric" ? "selected" : ""}>A metric reading</option>${Object.entries(WATCH_TEXT).map(([kind, text]) => `<option value="${kind}" ${rule.kind === kind ? "selected" : ""}>${escapeHTML(text.option)}</option>`).join("")}<option value="vm-state" ${kind === "vm-state" ? "selected" : ""}>VM stopped by its host</option></select></div><div id="rule-vm-fields" class="field-hint" ${kind === "vm-state" ? "" : "hidden"}>Fires when a VM crashes, or when libvirt reports it shut off or paused for a host reason: QEMU died, the guest failed to start, or its disk stopped answering (paused on an I/O error, as when NFS hangs). A VM its owner shut down, or an operator paused or destroyed, does not fire.</div>${Object.entries(WATCH_TEXT).map(([kind, text]) => `<div data-watch-kind="${kind}" ${rule.kind === kind ? "" : "hidden"}>${listPickerField(`rule-targets-${kind}`, rule.kind === kind ? watchTargetLabels(rule) : [], text.field, "", text.known(), text.hint)}</div>`).join("")}<div id="rule-metric-fields" ${kind === "metric" ? "" : "hidden"}><div class="form-row"><label>METRIC</label>${metricSelect(rule.metric || "cpu")}<div class="field-hint" id="rule-metric-hint"></div></div><div class="form-row" id="rule-probe-row" hidden><label>PROBE ADDRESS</label><input id="rule-probe-address" value="${escapeHTML(rule.probe?.address || "")}" placeholder="10.0.0.1"><div class="field-hint">The IPv4 address to ping, such as 10.0.0.1. Every rule on this target name must give the same address. ping_loss_gw and ping_rtt_gw ping the node's default gateway and take no address. Hostnames and IPv6 are not pinged.</div></div><div class="form-row"><label>FIRES WHEN THE VALUE IS</label><div class="condition-row"><select id="rule-operator" aria-label="Comparison">${operators.map(([x, label]) => `<option value="${x}" ${x === (rule.operator || ">") ? "selected" : ""} ${x === "increased" && !readingOf(rule.metric || "cpu").cumulative ? "hidden disabled" : ""}>${label}</option>`).join("")}</select><input id="rule-threshold" type="number" min="0" step="any" aria-label="Threshold" placeholder="90" value="${escapeHTML(String(thresholdValue))}"><select id="rule-threshold-unit" aria-label="Unit" data-i18n-skip>${RATE_UNITS.map(([label, scale]) => `<option value="${scale}" ${scale === thresholdScale ? "selected" : ""}>${label}</option>`).join("")}</select><span id="rule-threshold-unit-text" class="unit-suffix">%</span></div></div></div><div class="form-row"><label>FOR AT LEAST</label><input id="rule-duration" value="${escapeHTML(rule.duration) || "5m"}" placeholder="5m"><div class="field-hint">How long the condition must hold before the alert fires, such as 30s, 5m, or 1h.</div></div><div class="rule-preview" id="rule-preview" aria-live="polite"></div><div class="form-divider">Applies to</div>${scopeField("rule-scope", rule.scopePath || state.scopePath)}${tagSelectorField("rule-selector", rule.selector, "TAG SELECTOR", "Only resources carrying every tag are evaluated. Leave empty to match the whole scope.")}<div class="form-divider">Alert</div><div class="form-pair"><div class="form-row"><label>SEVERITY</label><select id="rule-severity"><option value="warning" ${rule.severity === "warning" ? "selected" : ""}>Warning</option><option value="critical" ${rule.severity !== "warning" ? "selected" : ""}>Critical</option></select></div><div class="form-row"><label>ENABLED</label><select id="rule-enabled"><option value="true" ${rule.enabled !== false ? "selected" : ""}>Enabled</option><option value="false" ${rule.enabled === false ? "selected" : ""}>Disabled</option></select></div></div>`;
}
// Why a rule is edited or deleted. The rule's change history keeps it beside
// what changed and who changed it.
function ruleReasonField() {
  return `<div class="form-row"><label>REASON FOR CHANGE</label><input id="rule-reason" maxlength="1000" placeholder="Change ticket, or why the criteria change"><div class="field-hint">Optional. Kept in the rule's change history.</div></div>`;
}
const RULE_CHANGE_TEXT = { created: "Created", updated: "Updated", deleted: "Deleted" };
// A recorded value as a person reads it: text as itself, anything else as JSON.
function ruleValueText(value) {
  if (value === undefined) return "—";
  return typeof value === "string" ? value : JSON.stringify(value);
}
function ruleHistoryTable(items) {
  const rows = items.length
    ? items
        .map(
          (change) =>
            `<tr><td class="mono muted">${formatDateTime(change.at)}</td><td data-i18n-skip>${escapeHTML(change.actor || "—")}</td><td>${RULE_CHANGE_TEXT[change.change] || escapeHTML(change.change)}</td><td>${(change.fields || []).map((field) => `<div><span class="mono" data-i18n-skip>${escapeHTML(field.field)}</span> <span class="mono muted" data-i18n-skip>${escapeHTML(ruleValueText(field.from))} → ${escapeHTML(ruleValueText(field.to))}</span></div>`).join("") || '<span class="muted">—</span>'}</td><td class="prose">${change.reason ? `<span data-i18n-skip>${escapeHTML(change.reason)}</span>` : '<span class="muted">—</span>'}</td></tr>`,
        )
        .join("")
    : '<tr><td colspan="5"><div class="empty">No recorded changes</div></td></tr>';
  return `<div class="table-wrap"><table class="table"><thead><tr><th>When</th><th>By</th><th>Change</th><th>Before → after</th><th>Reason</th></tr></thead><tbody>${rows}</tbody></table></div>`;
}
// Fixed readings by label, then each mount, disk and NIC a node reported under
// its family, then a way to type a name no node has sent yet.
function metricSelect(selected) {
  const option = (name, text) =>
    `<option value="${escapeHTML(name)}" ${name === selected ? "selected" : ""}>${escapeHTML(text)}</option>`;
  const fixed = state.metricCatalog.filter((reading) => !reading.family);
  const groups = familyChoices(state.metricCatalog, state.reportedMetrics, selected);
  return `<select id="rule-metric">${fixed.map((reading) => option(reading.name, reading.label)).join("")}${groups.map(({ reading, names }) => `<optgroup label="${escapeHTML(t(reading.label))}" data-i18n-skip>${names.map((name) => option(name, name)).join("")}</optgroup>`).join("")}<option value="__custom__">Another reading…</option></select>`;
}
function alertRulePayload(rule = {}) {
  const common = {
    ...rule,
    name: $("#rule-name").value,
    duration: $("#rule-duration").value,
    severity: $("#rule-severity").value,
    scopePath: $("#rule-scope").value,
    selector: keyValues($("#rule-selector").value),
    enabled: $("#rule-enabled").value === "true",
  };
  const kind = $("#rule-kind").value;
  if (kind === "vm-state") return { ...common, ...watchCondition("vm-state", []) };
  if (WATCH_TEXT[kind]) return { ...common, ...watchCondition(kind, pickedTargets(kind)) };
  return {
    ...common,
    ...watchCondition("metric", []),
    metric: $("#rule-metric").value,
    probe: pingProbe($("#rule-metric").value, $("#rule-probe-address").value),
    operator: $("#rule-operator").value,
    threshold:
      Number($("#rule-threshold").value) *
      (readingOf($("#rule-metric").value).unit === "rate"
        ? Number($("#rule-threshold-unit").value) || 1
        : 1),
  };
}
// The zone exports write their times in: the one the reader's clock is in.
function browserTimeZone() {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}
function exportFormatField() {
  return `<div class="form-row"><label>FORMAT</label><select id="export-format"><option value="csv">CSV (spreadsheet)</option><option value="json">JSON</option></select></div>`;
}
function exportPeriodFields() {
  const to = new Date();
  const from = new Date(to.getTime() - 30 * 24 * 60 * 60 * 1000);
  return `<div class="form-row"><label>FROM</label><input id="export-from" type="datetime-local" value="${localDateTime(from)}"></div><div class="form-row"><label>TO</label><input id="export-to" type="datetime-local" value="${localDateTime(to)}"></div>${exportFormatField()}`;
}
function exportPeriodQuery() {
  const from = new Date($("#export-from").value);
  const to = new Date($("#export-to").value);
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) throw new Error("Choose a start and an end.");
  return new URLSearchParams({ from: from.toISOString(), to: to.toISOString(), format: $("#export-format").value, tz: browserTimeZone() });
}
async function downloadExport(path) {
  const { blob, filename } = await apiDownload(path);
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = filename;
  link.click();
  URL.revokeObjectURL(link.href);
}
// The report as a file. It is read again rather than saved off the screen, so
// that the file is of the moment it says and the server's audit log holds an
// entry for the file itself and the language it was taken in.
async function downloadDrReport(wanted, lang) {
  const report = await api(reportPath(wanted, lang));
  const link = document.createElement("a");
  link.href = URL.createObjectURL(
    new Blob([reportFile(wanted.kind, report, reportWords(), lang)], { type: "text/html;charset=utf-8" }),
  );
  link.download = reportFilename(wanted.kind, wanted.id, report, lang);
  link.click();
  URL.revokeObjectURL(link.href);
}
// stepAlertImport checks a file, or applies it when given the plan its check
// returned. The server refuses an apply whose plan no longer matches the
// stored config, so what is written is what the operator saw; when that
// happens the file is checked again and the fresh plan comes back marked
// changed, to be reviewed before another apply.
async function stepAlertImport(text, plan) {
  const check = () => api("/api/v1/alert-config/import?dryRun=true", { method: "POST", body: text });
  if (!plan) return { preview: await check() };
  try {
    await api(`/api/v1/alert-config/import?plan=${encodeURIComponent(plan)}`, { method: "POST", body: text });
    return { applied: true };
  } catch (error) {
    if (error.code !== "import_changed") throw error;
    return { preview: await check(), changed: true };
  }
}
function alertImportPreview(preview, changed) {
  return `${changed ? `<div class="warning-box"><b>The alert config changed after you checked the file. Nothing was imported.</b> Below is the plan against the config now. Review it, then import again.</div>` : ""}<div class="spec-grid"><div class="spec"><label>Create</label><span class="mono">${escapeHTML(preview.created)}</span></div><div class="spec"><label>Replace</label><span class="mono">${escapeHTML(preview.updated)}</span></div><div class="spec"><label>Unchanged</label><span class="mono">${escapeHTML(preview.unchanged)}</span></div><div class="spec"><label>Skip</label><span class="mono">${escapeHTML(preview.skipped)}</span></div></div><div class="table-wrap"><table class="table"><tbody>${preview.items.map((item) => `<tr><td>${escapeHTML(item.kind)}</td><td>${escapeHTML(item.name)}</td><td class="mono">${escapeHTML(item.action)}${item.reason ? ` (${escapeHTML(item.reason)})` : ""}</td></tr>`).join("")}</tbody></table></div>`;
}
// The expected host list is long and changes rarely, so the last one typed
// is offered again.
function rememberedExpectedHosts() {
  try {
    return localStorage.getItem("kv-expected-hosts") || "";
  } catch {
    return "";
  }
}
function rememberExpectedHosts(value) {
  try {
    localStorage.setItem("kv-expected-hosts", value);
  } catch {
    // The list simply is not remembered.
  }
}
// The targets listed for one watch kind in the rule form. A target typed into
// the box counts without pressing Add. Read from the chips, not the hidden
// field, because a command pattern may hold a comma.
function pickedTargets(kind) {
  const fields = document.querySelector(`#modal-root [data-watch-kind="${CSS.escape(kind)}"]`);
  if (!fields) return [];
  const targets = [...fields.querySelectorAll("[data-tag-remove]")].map((chip) => chip.dataset.tagRemove);
  const typed = fields.querySelector(".tag-custom")?.value.trim();
  if (typed && !targets.includes(typed)) targets.push(typed);
  return targets;
}
function alertSilenceFields(silence = {}) {
  let startsAt = silence.startsAt || new Date(),
    endsAt = silence.endsAt || new Date(Date.now() + 60 * 60 * 1000),
    selector = Object.entries(silence.selector || {})
      .map(([key, value]) => `${key}=${value}`)
      .join(", ");
  return `<div class="form-row"><label>NAME</label><input id="silence-name" value="${escapeHTML(silence.name || "")}" placeholder="Planned rack maintenance"></div>${silenceReasonFields(silence)}${scopeField("silence-scope", silence.scopePath || state.scopePath)}${tagSelectorField("silence-selector", silence.selector)}<div class="form-row"><label>START</label><input id="silence-start" type="datetime-local" value="${localDateTime(startsAt)}"></div><div class="form-row"><label>END</label><input id="silence-end" type="datetime-local" value="${localDateTime(endsAt)}"></div><div class="warning-box">Matching active alerts become silenced. New matching alerts are suppressed during this window.</div>`;
}
// Why alerts are held and which notice announced the work. The API takes a
// silence without a reason, for the scripts that open them; a person is asked.
function silenceReasonFields(silence = {}) {
  return `<div class="form-row"><label>REASON</label><input id="silence-reason" value="${escapeHTML(silence.reason || "")}" placeholder="BMC firmware update on rack 8" required></div><div class="form-row"><label>NOTICE NO.</label><input id="silence-notice" value="${escapeHTML(silence.noticeId || "")}" placeholder="NOTICE-2026-031"><div class="field-hint">The announcement of this work, if there is one.</div></div>`;
}
function silenceReason() {
  const reason = $("#silence-reason").value.trim();
  if (!reason) throw new Error("Enter why alerts are being silenced");
  return { reason, noticeId: $("#silence-notice").value.trim() };
}
// "web-1", "web-1 + 3 more": what a silence names, short enough for a cell.
function silenceTargetLabel(ids) {
  const names = ids.map(resourceName);
  return names.length > 1 ? `${names[0]} + ${names.length - 1} more` : names[0] || "";
}

// The window a resource's maintenance opens. Workloads are its direct VMs
// and containers: rebooting a host takes them down with it, and their alerts
// are the same outage seen from inside.
function maintenanceFields(resource) {
  const workloads = maintenanceWorkloads(resource.id);
  return `${silenceReasonFields()}<div class="form-row"><label>DURATION</label><select id="maint-hours">${[1, 4, 8, 24].map((h) => `<option value="${h}" ${h === 4 ? "selected" : ""}>${h === 1 ? "1 hour" : `${h} hours`}</option>`).join("")}</select></div>${workloads.length ? `<div class="form-row"><label class="check-row"><input type="checkbox" id="maint-workloads" checked> Include ${workloads.length} workloads on this host</label></div>` : ""}<div class="warning-box">Alerts on the covered resources are silenced and they show as in maintenance until the window ends.</div>`;
}

function maintenanceWorkloads(resourceId) {
  const byId = new Map(state.liveResources.map((r) => [r.id, r]));
  return (state.liveRelations || [])
    .filter((x) => x.sourceId === resourceId && ["vm", "container"].includes(byId.get(x.targetId)?.type))
    .map((x) => x.targetId);
}

function alertSilencePayload(silence = {}) {
  return {
    ...silence,
    name: $("#silence-name").value,
    ...silenceReason(),
    scopePath: $("#silence-scope").value,
    selector: keyValues($("#silence-selector").value),
    startsAt: new Date($("#silence-start").value).toISOString(),
    endsAt: new Date($("#silence-end").value).toISOString(),
  };
}
function inhibitionFields(item = {}) {
  return `<div class="form-row"><label>NAME</label><input id="inhibition-name" value="${escapeHTML(item.name || "")}" placeholder="Critical suppresses warning"></div><div class="form-row"><label>SOURCE SEVERITY</label><select id="inhibition-source"><option value="critical">Critical</option><option value="warning" ${item.sourceSeverity === "warning" ? "selected" : ""}>Warning</option></select></div><div class="form-row"><label>TARGET SEVERITY</label><select id="inhibition-target"><option value="warning">Warning</option><option value="critical" ${item.targetSeverity === "critical" ? "selected" : ""}>Critical</option></select></div>${scopeField("inhibition-scope", item.scopePath || state.scopePath)}${selectField("inhibition-labels", "EQUAL LABELS", [...knownTags().keys()].sort(), item.equalLabels || [], { multiple: true, skipI18n: true, hint: "Select none to compare alerts on the same resource only." })}<div class="form-row"><label>ENABLED</label><select id="inhibition-enabled"><option value="true">Enabled</option><option value="false" ${item.enabled === false ? "selected" : ""}>Disabled</option></select></div>`;
}
function inhibitionPayload(item = {}) { return {...item,name:$("#inhibition-name").value,sourceSeverity:$("#inhibition-source").value,targetSeverity:$("#inhibition-target").value,scopePath:$("#inhibition-scope").value,equalLabels:[...$("#inhibition-labels").selectedOptions].map((option)=>option.value),enabled:$("#inhibition-enabled").value === "true"}; }
function channelFields(item = {}) { return `<div class="form-row"><label>NAME</label><input id="channel-name" value="${escapeHTML(item.name || "")}" placeholder="Platform webhook"></div><div class="form-row"><label>WEBHOOK URL</label><input id="channel-url" value="${escapeHTML(item.url || "")}" placeholder="https://hooks.example.net/alerts"></div><div class="form-row"><label>ENABLED</label><select id="channel-enabled"><option value="true">Enabled</option><option value="false" ${item.enabled === false ? "selected" : ""}>Disabled</option></select></div>`; }
// The list masks headers and the body template; sending them back masked
// keeps the stored values.
function channelPayload(item = {}) { return {name:$("#channel-name").value,type:"webhook",url:$("#channel-url").value,headers:item.headers,bodyTemplate:item.bodyTemplate,enabled:$("#channel-enabled").value === "true"}; }
function routeFields(item = {}) { let options=state.liveNotificationChannels.map((channel)=>`<option value="${escapeHTML(channel.id)}" ${(item.channelIds || []).includes(channel.id)?"selected":""}>${escapeHTML(channel.name)}</option>`).join(""); return `<div class="form-row"><label>NAME</label><input id="route-name" value="${escapeHTML(item.name || "")}" placeholder="Critical production"></div><div class="form-row"><label>CHANNELS</label><select id="route-channels" multiple>${options}</select></div>${selectField("route-severities", "SEVERITIES", ["critical", "warning"], item.severities || ["critical"], { multiple: true })}${selectField("route-events", "EVENTS", ["firing", "resolved"], item.events || ["firing", "resolved"], { multiple: true })}${scopeField("route-scope", item.scopePath || state.scopePath)}<div class="form-row"><label>CONTINUE</label><select id="route-continue"><option value="false">Stop after route</option><option value="true" ${item.continue ? "selected" : ""}>Continue matching</option></select></div><div class="form-row"><label>ENABLED</label><select id="route-enabled"><option value="true">Enabled</option><option value="false" ${item.enabled === false ? "selected" : ""}>Disabled</option></select></div>`; }
function routePayload(item = {}) { return {...item,name:$("#route-name").value,channelIds:[...$("#route-channels").selectedOptions].map((option)=>option.value),severities:[...$("#route-severities").selectedOptions].map((option)=>option.value),events:[...$("#route-events").selectedOptions].map((option)=>option.value),scopePath:$("#route-scope").value,continue:$("#route-continue").value === "true",enabled:$("#route-enabled").value === "true"}; }
// The form label, example and note for each parameter an action takes. The
// label is upper case like every other field in these dialogs. The note says
// where the value is looked up, because a cluster and an address name an entry
// in the host's own /etc/kloudview/actions.json rather than anything the
// console or the step knows: the address, the interface and the data directory
// live there, under a name, and that name is all a procedure carries.
const RUNBOOK_PARAMETER_FIELDS = {
  service: { label: "SERVICE", placeholder: "containerd.service", hint: "" },
  cluster: {
    label: "CLUSTER",
    placeholder: "main",
    hint: "Names an entry in the host's /etc/kloudview/actions.json, not a connection string.",
  },
  systemIdentifier: {
    label: "SYSTEM IDENTIFIER",
    placeholder: "7891234567890123456",
    hint: "The cluster's own identifier, as SELECT system_identifier FROM pg_control_system() reports it. The host reads its own and refuses a promote on any other cluster.",
  },
  minReceiveLsn: {
    label: "LEAST WAL RECEIVED",
    placeholder: "0/3000000",
    hint: "Optional. The host refuses the promote unless the standby has received at least this much. Leave it empty to promote whatever it has.",
  },
  vip: {
    label: "ADDRESS ENTRY",
    placeholder: "db-primary",
    hint: "Names an entry in the host's /etc/kloudview/actions.json. The address and the interface live there.",
  },
  drill: {
    label: "RESTORE DRILL",
    placeholder: "ledger-restore",
    hint: "Names an entry in the host's /etc/kloudview/actions.json. Which backup is read, where it is restored to, under which account and within which limits all live there, and nothing a procedure carries can change them.",
  },
  group: {
    label: "PROTECTION GROUP",
    placeholder: "core-banking",
    hint: "Which group this drill is evidence about. It never reaches the host. A host may only file a drill against a group it is part of.",
  },
};
// What this console does with a step whose action it does not write.
const UNWRITTEN_OPERATION_TEXT =
  "This console does not write this action. The step is kept exactly as it was stored.";

// The inputs one action takes, and nothing else. The server refuses a stored
// step carrying a key its action does not take, so an operator must not be able
// to write a promote with a unit name in it, nor a fence with a cluster in it.
//
// An action this editor does not write -- a log capture copied from a built-in
// recovery -- keeps the parameters it was stored with, carried through
// untouched rather than dropped by an edit about something else.
function runbookStepParameters(operation, parameters = {}) {
  const keys = RUNBOOK_STEP_PARAMETERS[operation];
  const inputs = keys
    ? keys
        .map((key) => {
          const field = RUNBOOK_PARAMETER_FIELDS[key];
          return `<div class="form-row"><label>${escapeHTML(field.label)}</label><input data-step-parameter="${escapeHTML(key)}" value="${escapeHTML(parameters[key] ?? "")}" placeholder="${escapeHTML(field.placeholder)}">${field.hint ? `<div class="field-hint">${escapeHTML(field.hint)}</div>` : ""}</div>`;
        })
        .join("")
    : Object.entries(parameters)
        .map(
          ([key, value]) =>
            `<input type="hidden" data-step-parameter="${escapeHTML(key)}" value="${escapeHTML(value ?? "")}">`,
        )
        .join("");
  return `<div data-step-parameters><div class="field-hint">${RUNBOOK_OPERATION_TEXT[operation] || UNWRITTEN_OPERATION_TEXT}</div>${inputs}</div>`;
}
function runbookStepFields(step = {}, index = 0) {
  const chosen = step.operation || "inventory.refresh";
  // A stored action this editor does not offer is kept as an option, the way
  // the scope select keeps a path no group matches, so opening a procedure to
  // rename it cannot silently rewrite a step nobody touched.
  const operations = [...new Set([...Object.keys(RUNBOOK_STEP_PARAMETERS), chosen])];
  return `<div class="card-body" data-runbook-step><div style="display:flex;align-items:center;justify-content:space-between"><label data-step-number>STEP ${index + 1}</label><button type="button" class="btn btn-sm btn-danger" data-remove-step>Remove</button></div><div class="form-row"><label>NAME</label><input data-step-name value="${escapeHTML(step.name || "")}" placeholder="Step ${index + 1}"></div><div class="form-row"><label>OPERATION</label><select data-step-operation data-i18n-skip>${operations.map((x) => `<option value="${escapeHTML(x)}" ${x === chosen ? "selected" : ""}>${escapeHTML(x)}</option>`).join("")}</select></div>${runbookStepParameters(chosen, step.parameters || {})}</div>`;
}
function runbookFields(runbook = {}) {
  let steps = runbook.steps?.length ? runbook.steps : [{}];
  return `<div class="form-row"><label>NAME</label><input id="runbook-name" value="${escapeHTML(runbook.name || "")}" placeholder="Node inventory refresh"></div><div class="form-row"><label>RISK</label><select id="runbook-risk">${["low", "medium", "high"].map((x) => `<option value="${x}" ${x === (runbook.risk || "low") ? "selected" : ""}>${x}</option>`).join("")}</select><div class="field-hint" data-runbook-risk-note></div></div><div class="form-row"><label>DESCRIPTION</label><textarea id="runbook-description">${escapeHTML(runbook.description || "")}</textarea></div><div class="card" data-runbook-steps>${steps.map(runbookStepFields).join("")}</div><button type="button" class="btn" data-add-runbook-step>+ Add step</button>`;
}
function runbookPayload(runbook = {}) {
  return {
    ...runbook,
    name: $("#runbook-name").value,
    risk: $("#runbook-risk").value,
    description: $("#runbook-description").value,
    steps: [...document.querySelectorAll("[data-runbook-step]")].map(
      (row, index) => {
        let operation = row.querySelector("[data-step-operation]").value;
        // Only what is on the row, which is only what this action takes: a key
        // the action does not take is a 400 from the server, so a value left
        // behind by an action the operator had chosen before must not be sent.
        let parameters = {};
        for (const field of row.querySelectorAll("[data-step-parameter]")) {
          parameters[field.dataset.stepParameter] = field.value.trim();
        }
        return {
          name: row.querySelector("[data-step-name]").value || `Step ${index + 1}`,
          operation,
          parameters,
        };
      },
    ),
  };
}
// Every resource the API guards, and every action a role may grant.
const PERMISSION_RESOURCES = [
  "*",
  "resources",
  "relations",
  "groups",
  "agents",
  "metrics",
  "alerts",
  "alert-rules",
  "incidents",
  "operations",
  "runbooks",
  "terminal",
  "users",
  "teams",
  "roles",
  "scopes",
  "bindings",
  "audit",
];
const PERMISSION_ACTIONS = [
  "read",
  "create",
  "update",
  "delete",
  "execute",
  "approve",
  "approve-self",
  "close",
  "*",
];

function rolePermissionFields(permission = {}, disabled = false) {
  const resources = PERMISSION_RESOURCES,
    actions = PERMISSION_ACTIONS;
  return `<div class="relation-node" data-role-permission><select data-permission-resource ${disabled ? "disabled" : ""}>${resources.map((value) => `<option value="${value}" ${value === permission.resource ? "selected" : ""}>${value}</option>`).join("")}</select><select data-permission-action ${disabled ? "disabled" : ""}>${actions.map((value) => `<option value="${value}" ${value === (permission.action || "read") ? "selected" : ""}>${value}</option>`).join("")}</select>${disabled ? "" : '<button type="button" class="btn btn-sm btn-danger" data-remove-permission>Remove</button>'}</div>`;
}
function roleFields(role = {}) {
  let permissions = role.permissions?.length
    ? role.permissions
    : [{ resource: "resources", action: "read" }];
  return `<div class="form-row"><label>ROLE NAME</label><input id="role-name" value="${escapeHTML(role.name || "")}" ${role.system ? "disabled" : ""}></div><div class="form-row"><label>DESCRIPTION</label><textarea id="role-description" ${role.system ? "disabled" : ""}>${escapeHTML(role.description || "")}</textarea></div><div class="form-row"><label>PERMISSIONS</label><div data-role-permissions>${permissions.map((permission) => rolePermissionFields(permission, role.system)).join("")}</div></div>${role.system ? '<div class="warning-box">System roles are immutable.</div>' : '<button type="button" class="btn" data-add-role-permission>+ Add permission</button>'}`;
}
function rolePayload(role = {}) {
  return {
    ...role,
    name: $("#role-name").value,
    description: $("#role-description").value,
    permissions: [...document.querySelectorAll("[data-role-permission]")].map(
      (row) => ({
        resource: row.querySelector("[data-permission-resource]").value,
        action: row.querySelector("[data-permission-action]").value,
      }),
    ),
  };
}

async function action(a, el) {
  if (a === "toggle-lang") {
    setLang(getLang() === "ko" ? "en" : "ko");
    render();
    return;
  }
  if (a === "toggle-theme") {
    setTheme(getTheme() === "light" ? "dark" : "light");
    render();
    return;
  }
  if (a === "logout") {
    try {
      await api("/api/v1/auth/logout", { method: "POST" });
    } catch {
      /* ignore */
    }
    // Full reload re-evaluates the cleared session.
    window.location.reload();
    return;
  }
  if (a === "show-login") {
    renderLogin();
    return;
  }
  if (a === "user-menu") {
    state.userMenuOpen = !state.userMenuOpen;
    render();
    return;
  }
  if (a === "close-user-menu") {
    state.userMenuOpen = false;
    render();
    return;
  }
  if (a === "toggle-incident-history") {
    state.incidentHistoryOpen = !state.incidentHistoryOpen;
    render();
    return;
  }
  if (a === "clear-log-picks") {
    state.logPicked = [];
    render();
    return;
  }
  if (a === "attach-log-lines") {
    const incidentId = $("#log-attach-incident")?.value;
    if (!incidentId) return;
    const incident = state.liveIncidents.find((x) => x.id === incidentId);
    // The lines go in the order they were logged, not the order they were
    // clicked: an excerpt read back later has to make sense on its own.
    const ordered = (state.logCapture?.text || "")
      .split("\n")
      .filter((raw) => state.logPicked.includes(raw));
    const excerpt = ordered.join("\n");
    modal(
      "Attach to incident",
      `<p>${ordered.length} lines will be copied into <b>${escapeHTML(incident?.title || incidentId)}</b>. A read's output is let go after thirty minutes; what is attached here stays with the incident.</p><div class="form-row"><label>WHY THIS MATTERS</label><input id="evidence-note" placeholder="What these lines show" autofocus></div><pre class="terminal-screen rec-screen" style="max-height:30vh" data-i18n-skip>${escapeHTML(excerpt)}</pre>`,
      "Attach",
      false,
      async () => {
        const note = ($("#evidence-note")?.value || "").trim();
        await api(`/api/v1/incidents/${encodeURIComponent(incidentId)}/events`, {
          method: "POST",
          body: JSON.stringify({
            type: "evidence",
            message: note || `${ordered.length} log lines attached`,
            metadata: {
              excerpt,
              source: state.logReadSource || "host",
              resourceId: state.logTarget || "",
            },
          }),
        });
        state.logPicked = [];
        if (state.selectedIncidentId === incidentId)
          await loadIncidentTimeline(incidentId);
        toast("Attached", `${ordered.length} lines are now part of the incident`);
        render();
      },
      { wide: true },
    );
    return;
  }
  if (a === "toggle-metric-help") {
    state.metricHelpOpen = state.metricHelpOpen === el.dataset.help ? "" : el.dataset.help;
    render();
    return;
  }
  if (a === "toggle-incident-checks") {
    state.incidentChecksOpen = !state.incidentChecksOpen;
    render();
    return;
  }
  if (a === "toggle-sidebar") {
    const mobile = window.matchMedia("(max-width: 760px)").matches;
    if (mobile) {
      state.mobileSidebarOpen = !state.mobileSidebarOpen;
    } else {
      state.sidebarCollapsed = !state.sidebarCollapsed;
      localStorage.setItem(
        "kv-sidebar",
        state.sidebarCollapsed ? "collapsed" : "open",
      );
    }
    render();
  } else if (a === "noc-mode") {
    state.sidebarCollapsed = true;
    render();
    document.documentElement.requestFullscreen?.();
  } else if (a === "settings") {
    state.userMenuOpen = false;
    render();
    modal(
      "Console settings",
      `<div class="spec-grid"><div class="spec"><label>API endpoint</label><span class="mono">${escapeHTML(location.origin)}</span></div><div class="spec"><label>Identity</label><span>${escapeHTML(state.subject)}</span></div><div class="spec"><label>Scope</label><span>${escapeHTML(state.scopePath)}</span></div><div class="spec"><label>API state</label><span class="${state.apiOnline ? "ok" : "critical"}">${state.apiOnline ? "Connected" : "Offline"}</span></div></div>`,
      "Close",
    );
  } else if (a === "edit-profile") {
    const current = state.auth?.user;
    if (!current) return;
    state.userMenuOpen = false;
    render();
    modal(
      "Edit profile",
      `<div class="form-row"><label>USERNAME</label><input value="${escapeHTML(current.username || "")}" disabled></div><div class="form-row"><label>DISPLAY NAME</label><input id="profile-display" value="${escapeHTML(current.displayName || "")}" autocomplete="name"></div><div class="form-divider">Change password (optional)</div><div class="form-row"><label>CURRENT PASSWORD</label><input id="profile-current" type="password" autocomplete="current-password" placeholder="required to set a new password"></div><div class="form-row"><label>NEW PASSWORD</label><input id="profile-new" type="password" autocomplete="new-password" placeholder="at least 6 characters"></div><div class="form-row"><label>CONFIRM NEW PASSWORD</label><input id="profile-confirm" type="password" autocomplete="new-password"></div>`,
      "Save changes",
      false,
      async () => {
        const displayName = $("#profile-display").value.trim();
        if (!displayName) throw new Error("Display name cannot be empty");
        const currentPassword = $("#profile-current").value;
        const newPassword = $("#profile-new").value;
        const confirmPassword = $("#profile-confirm").value;
        const body = { displayName };
        if (newPassword || confirmPassword || currentPassword) {
          if (!currentPassword)
            throw new Error("Enter your current password to change it");
          if (newPassword.length < 6)
            throw new Error("New password must be at least 6 characters");
          if (newPassword !== confirmPassword)
            throw new Error("New password and confirmation do not match");
          body.currentPassword = currentPassword;
          body.newPassword = newPassword;
        }
        await api("/api/v1/auth/me", {
          method: "PUT",
          body: JSON.stringify(body),
        });
        try {
          state.auth = await api("/api/v1/auth/me");
        } catch {
          /* keep existing session view */
        }
        await hydrate();
      },
    );
  } else if (a === "install-agent") {
    modal(
      "Install Agent",
      `<div class="install-flow"><p class="muted">Issue a token, then run the command it produces on the target host.</p>
<div class="form-row"><label>1 · ENROLLMENT TOKEN</label><div class="token-issue"><select id="token-ttl"><option value="60">Valid 1 minute</option><option value="300" selected>Valid 5 minutes</option><option value="900">Valid 15 minutes</option><option value="3600">Valid 1 hour</option></select><input id="token-hostname" placeholder="Bind to hostname (optional)"><input id="token-cidr" placeholder="Bind to CIDR (optional)"><button class="btn btn-primary" data-action="issue-token">Issue token</button></div></div>
<div id="token-result"></div></div>`,
      "Done",
      false,
      null,
      { viewer: true },
    );
  } else if (a === "capture-logs") {
    const target = $("#log-target").value;
    const minutes = Number($("#log-window").value) || 120;
    const since = new Date(Date.now() - minutes * 60000).toISOString();
    // The tab is "read"; what to read is chosen in the bar beside it.
    const source = $("#log-read-source")?.value || state.logReadSource || "host";
    const band = $("#log-band")?.value ?? state.logBand ?? "";
    state.logReadSource = source;
    state.logBand = band;
    state.logCapture = { pending: true, label: `${source} · ${target}` };
    render();
    try {
      const operation = await api("/api/v1/operations", {
        method: "POST",
        body: JSON.stringify({
          type: "logs.capture",
          targetIds: [target],
          reason: `Read ${source} logs for the last ${minutes} minutes`,
          parameters: { source, since, priority: band, lines: "2000" },
        }),
      });
      // The agent claims work on its polling interval, so wait for the result.
      const finished = await waitForOperation(operation.id, 40000);
      // The lines themselves are not in the operation. An operation's result
      // is a field in the state document, bounded at four kilobytes because
      // that document is rewritten whole every few seconds -- a read of one
      // host's last two hours is eighty-six. The operation says how much there
      // is; the text is fetched from where it is actually held.
      let text = "";
      if (finished && !finished.error) {
        text = await api(`/api/v1/operations/${operation.id}/report`)
          .then((r) => r.text || "")
          .catch(() => "");
      }
      state.logCapture = {
        label: `${source} · ${target}`,
        text,
        error:
          finished?.error ||
          (finished
            ? text
              ? ""
              : "The node answered, but the output is no longer held. Read again."
            : "The agent did not answer in time"),
        capturedAt: new Date().toISOString(),
      };
    } catch (error) {
      state.logCapture = { label: source, error: error.message };
    }
    render();
  } else if (a === "issue-token") {
    const box = $("#token-result");
    try {
      const issued = await api("/api/v1/enrollment-tokens", {
        method: "POST",
        body: JSON.stringify({
          ttlSeconds: Number($("#token-ttl").value),
          hostname: $("#token-hostname").value.trim(),
          allowedCidr: $("#token-cidr").value.trim(),
          maxUses: 0,
        }),
      });
      const expires = formatTime(issued.token.expiresAt);
      const options = installDefaults();
      const header = `<div class="field-hint">Shown once. A bound token is refused from any other host and expires whether or not it is used.</div><div class="copy-field"><code>${escapeHTML(issued.value)}</code><button class="btn btn-sm" data-copy="${escapeHTML(issued.value)}">Copy</button></div><div class="field-hint">Expires at ${escapeHTML(expires)}${issued.token.hostname ? ` · host ${escapeHTML(issued.token.hostname)}` : ""}${issued.token.allowedCidr ? ` · from ${escapeHTML(issued.token.allowedCidr)}` : ""}</div>`;
      const bindInstall = () => {
        document.querySelectorAll("[data-copy]").forEach(
          (b) =>
            (b.onclick = () => {
              navigator.clipboard?.writeText(
                b.dataset.copy || b.closest(".copy-field")?.querySelector("code")?.textContent || "",
              );
              const original = b.textContent;
              b.textContent = "Copied";
              setTimeout(() => (b.textContent = original), 1200);
            }),
        );
        document.querySelectorAll("[data-install-option]").forEach(
          (input) =>
            (input.onchange = () => {
              options[input.dataset.installOption] = input.checked;
              draw();
            }),
        );
      };
      const draw = () => {
        setHTML(
          box,
          header +
            installBlock(location.origin, issued.value, options) +
            `<p class="muted">Reconnects after a reboot without a new token.</p>`,
        );
        bindInstall();
      };
      draw();
    } catch (error) {
      if (box) setHTML(box, `<div class="warning-box">${escapeHTML(error.message)}</div>`);
    }
  }
  else if (a === "attach-resource") {
    const hostId = el.dataset.hostId;
    const host = state.liveResources.find((item) => item.id === hostId);
    // Read the current list rather than the cached one: a resource registered
    // moments ago is exactly what someone is here to attach.
    let known = state.liveResources;
    try {
      known = aliasedItems(await api("/api/v1/resources?limit=1000")).items;
    } catch {}
    const attached = new Set(
      state.liveRelations
        .filter((item) => item.sourceId === hostId)
        .map((item) => item.targetId),
    );
    const typeRank = { node: 0, hypervisor: 0, vm: 1, container: 2, process: 3 };
    // Only manually registered resources below this one in the hierarchy: an
    // agent-managed resource is already attached by its own inventory.
    const candidates = known.filter(
      (item) =>
        !item.agentId &&
        item.id !== hostId &&
        !attached.has(item.id) &&
        (typeRank[item.type] ?? 9) > (typeRank[host?.type] ?? 0),
    );
    if (!candidates.length) {
      toast(
        "Nothing to attach",
        "Every unmanaged resource below this one is already attached",
      );
      return;
    }
    const names = new Map(candidates.map((item) => [item.name + " · " + item.id, item.id]));
    modal(
      "Attach resource",
      selectField("attach-target", "RESOURCE", [...names.keys()], "", {
        skipI18n: true,
      }) +
        selectField("attach-type", "RELATION", ["hosts", "runs", "contains", "depends_on"], "hosts"),
      "Attach",
      false,
      async () => {
        await api("/api/v1/relations", {
          method: "POST",
          body: JSON.stringify({
            sourceId: hostId,
            targetId: names.get($("#attach-target").value),
            type: $("#attach-type").value,
          }),
        });
        await hydrate();
      },
      { help: "relation" },
    );
  } else if (a === "detach-resource") {
    const relationId = el.dataset.relationId;
    modal(
      "Detach resource",
      `<p>Detach <b>${escapeHTML(el.dataset.peerName || "")}</b>? The resource itself is kept; only the link to this host is removed.</p>`,
      "Detach",
      true,
      async () => {
        await api("/api/v1/relations/" + encodeURIComponent(relationId), {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  } else if (a === "create-resource")
    modal(
      "Add unmanaged resource",
      resourceFields({ health: "unknown", type: "node" }),
      "Create resource",
      false,
      async () => {
        await api("/api/v1/resources", {
          method: "POST",
          body: JSON.stringify(resourcePayload()),
        });
        await hydrate();
      },
      { help: "resource" },
    );
  else if (a === "edit-resource") {
    let resource = findResource(el.dataset.resourceId);
    modal(
      `Edit resource · ${escapeHTML(resource.name)}`,
      resourceFields(resource),
      "Save",
      false,
      async () => {
        const updated = await api("/api/v1/resources/" + resource.id, {
          method: "PUT",
          body: JSON.stringify(resourcePayload()),
        });
        // The open detail page holds its own copy.
        if (state.selectedResource?.id === resource.id)
          state.selectedResource = aliased(updated);
        await hydrate();
      },
      { help: "resource" },
    );
  } else if (a === "delete-resource")
    modal(
      "Delete unmanaged resource",
      confirmTarget(el, "Relations, group memberships, and stored metrics for this resource will also be removed."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/resources/" + el.dataset.resourceId, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  else if (a === "create-user")
    modal(
      "Add user",
      `<div class="form-row"><label>USERNAME</label><input id="user-username" placeholder="jsmith" autocomplete="off"></div><div class="form-row"><label>DISPLAY NAME</label><input id="user-display" placeholder="Jane Smith"></div><div class="form-row"><label>PASSWORD</label><input id="user-password" type="password" placeholder="at least 6 characters" autocomplete="new-password"></div><div class="form-row"><label>CONFIRM PASSWORD</label><input id="user-password-confirm" type="password" autocomplete="new-password"></div><div class="form-row"><label>STATUS</label><select id="user-status"><option value="active">Active</option><option value="disabled">Disabled</option></select></div><div class="form-row"><label>ROLE</label><select id="user-role"><option value="">No role (assign later)</option>${state.liveRoles.map((role) => `<option value="${escapeHTML(role.id)}">${escapeHTML(role.name)}</option>`).join("")}</select></div><div class="form-row"><label>SCOPE</label><select id="user-scope">${state.liveScopes.map((scope) => `<option value="${escapeHTML(scope.id)}" ${scope.id === "scope-global" ? "selected" : ""}>${escapeHTML(scope.name)}</option>`).join("")}</select></div>`,
      "Create user",
      false,
      async () => {
        if ($("#user-password").value !== $("#user-password-confirm").value)
          throw new Error("Password and confirmation do not match");
        let username = $("#user-username").value;
        await api("/api/v1/users", {
          method: "POST",
          body: JSON.stringify({
            username,
            displayName: $("#user-display").value,
            password: $("#user-password").value,
            status: $("#user-status").value,
          }),
        });
        let roleId = $("#user-role").value;
        if (roleId) {
          await api("/api/v1/role-bindings", {
            method: "POST",
            body: JSON.stringify({
              subjectId: username,
              roleId,
              scopeId: $("#user-scope").value,
            }),
          });
        }
        await hydrate();
      },
      { help: "user" },
    );
  else if (a === "edit-user") {
    let user = state.liveUsers.find((u) => u.id === el.dataset.userId) || {};
    modal(
      "Edit user",
      `<div class="form-row"><label>USERNAME</label><input value="${escapeHTML(user.username || "")}" disabled></div><div class="form-row"><label>DISPLAY NAME</label><input id="user-display" value="${escapeHTML(user.displayName || "")}"></div>${user.username === state.subject ? '<div class="form-row"><label>CURRENT PASSWORD</label><input id="user-current-password" type="password" autocomplete="current-password"><div class="field-hint">Required to change your own password.</div></div>' : ""}<div class="form-row"><label>NEW PASSWORD</label><input id="user-password" type="password" placeholder="leave blank to keep current" autocomplete="new-password"></div><div class="form-row"><label>CONFIRM NEW PASSWORD</label><input id="user-password-confirm" type="password" autocomplete="new-password"></div><div class="form-row"><label>STATUS</label><select id="user-status"><option value="active" ${user.status === "active" ? "selected" : ""}>Active</option><option value="disabled" ${user.status === "disabled" ? "selected" : ""}>Disabled</option></select></div>`,
      "Save changes",
      false,
      async () => {
        const newPassword = $("#user-password").value;
        if (newPassword && newPassword !== $("#user-password-confirm").value)
          throw new Error("New password and confirmation do not match");
        let body = {
          displayName: $("#user-display").value,
          status: $("#user-status").value,
        };
        if (newPassword) {
          body.password = newPassword;
          const current = $("#user-current-password");
          if (current) {
            if (!current.value)
              throw new Error("Enter your current password to change it");
            body.currentPassword = current.value;
          }
        }
        await api(`/api/v1/users/${user.id}`, {
          method: "PUT",
          body: JSON.stringify(body),
        });
        await hydrate();
      },
      { help: "user" },
    );
  } else if (a === "delete-user")
    modal(
      "Delete user",
      confirmTarget(el, "This permanently removes the account and revokes its active sessions."),
      "Delete",
      true,
      async () => {
        await api(`/api/v1/users/${el.dataset.userId}`, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "create-team")
    modal("Add team", teamFields(), "Create team", false, async () => {
      await api("/api/v1/teams", {
        method: "POST",
        body: JSON.stringify(teamPayload()),
      });
      await hydrate();
    });
  else if (a === "edit-team") {
    let team = state.liveTeams.find((t) => t.id === el.dataset.teamId) || {};
    modal("Edit team", teamFields(team), "Save changes", false, async () => {
      await api(`/api/v1/teams/${team.id}`, {
        method: "PUT",
        body: JSON.stringify(teamPayload()),
      });
      await hydrate();
    });
  } else if (a === "delete-team")
    modal(
      "Delete team",
      confirmTarget(el, "This removes the team. User accounts are not affected."),
      "Delete",
      true,
      async () => {
        await api(`/api/v1/teams/${el.dataset.teamId}`, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "create-site")
    modal("Add site", siteFields(), "Create site", false, async () => {
      // A node another site holds is refused by the server, naming that site.
      // The dialog reports the refusal and stays open, so the operator can
      // deselect that node rather than retype the whole form.
      await api("/api/v1/sites", {
        method: "POST",
        body: JSON.stringify(sitePayload()),
      });
      await hydrate();
    });
  else if (a === "edit-site") {
    const site = (state.liveSites || []).find((s) => s.id === el.dataset.siteId) || {};
    modal("Edit site", siteFields(site), "Save changes", false, async () => {
      await api(`/api/v1/sites/${encodeURIComponent(site.id)}`, {
        method: "PUT",
        body: JSON.stringify(sitePayload(site)),
      });
      await hydrate();
    });
  } else if (a === "delete-site")
    modal(
      "Delete site",
      confirmTarget(el, "This removes the site. The nodes it held are not affected, and belong to no site until one is assigned."),
      "Delete",
      true,
      async () => {
        await api(`/api/v1/sites/${encodeURIComponent(el.dataset.siteId)}`, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "create-protection-group")
    modal(
      "Add protection group",
      protectionGroupFields(),
      "Create protection group",
      false,
      async () => {
        // A service another group holds is refused by the server, naming that
        // group. The dialog reports the refusal and stays open, so the
        // operator can untick that service rather than retype the whole form.
        await api("/api/v1/protection-groups", {
          method: "POST",
          body: JSON.stringify(protectionGroupPayload()),
        });
        await hydrate();
      },
      { wide: true },
    );
  else if (a === "edit-protection-group") {
    const group =
      (state.liveProtectionGroups || []).find((g) => g.id === el.dataset.groupId) || {};
    modal(
      "Edit protection group",
      protectionGroupFields(group),
      "Save changes",
      false,
      async () => {
        await api(`/api/v1/protection-groups/${encodeURIComponent(group.id)}`, {
          method: "PUT",
          body: JSON.stringify(protectionGroupPayload(group)),
        });
        await hydrate();
      },
      { wide: true },
    );
  } else if (a === "delete-protection-group")
    modal(
      "Delete protection group",
      confirmTarget(
        el,
        "This removes the protection group. The services it held are released and belong to no group until one is assigned.",
      ),
      "Delete",
      true,
      async () => {
        await api(
          `/api/v1/protection-groups/${encodeURIComponent(el.dataset.groupId)}`,
          { method: "DELETE" },
        );
        await hydrate();
      },
    );
  else if (a === "protect-service") {
    // One service joining one group: the group is sent back as it stands with
    // the service added, so nothing else about it changes on the way through.
    const nodeId = el.dataset.nodeId;
    const service = el.dataset.serviceName;
    modal(
      "Put in a group",
      protectServiceFields(nodeId, service),
      "Save changes",
      false,
      async () => {
        // With no group to join, the dialog has nothing to choose from and
        // says so; confirming it asks for nothing and stays open.
        const chosen = $("#protect-group");
        const group = (state.liveProtectionGroups || []).find(
          (candidate) => candidate.id === chosen?.value,
        );
        if (!group) return true;
        await api(`/api/v1/protection-groups/${encodeURIComponent(group.id)}`, {
          method: "PUT",
          body: JSON.stringify({
            ...group,
            members: [
              ...(group.members || []),
              { nodeId, service, startOrder: 1 },
            ],
          }),
        });
        await hydrate();
      },
    );
  } else if (a === "create-power-controller") {
    // The server list the form offers is the servers with nothing recorded yet.
    // A row in that card names its own server, so the form opens on it.
    const nodes = controllerlessNodes();
    if (!nodes.length) {
      toast(
        "Nothing to record",
        "Every server this console can see already has a management controller recorded.",
      );
      return;
    }
    modal(
      "Record a management controller",
      controllerFields({ nodeId: "", nodeName: "" }, nodes),
      "Record it",
      false,
      async () => {
        const nodeId = $("#controller-node").value;
        await api(`/api/v1/power-controllers/${encodeURIComponent(nodeId)}`, {
          method: "PUT",
          body: JSON.stringify(controllerPayload()),
        });
        await hydrate();
      },
      { wide: true },
    );
    if (el.dataset.nodeId) $("#controller-node").value = el.dataset.nodeId;
  } else if (a === "edit-power-controller") {
    const controller = powerControllerOf(el.dataset.nodeId);
    modal(
      "Edit this management controller",
      controllerFields(controller, controllerlessNodes()),
      "Save changes",
      false,
      async () => {
        await api(`/api/v1/power-controllers/${encodeURIComponent(controller.nodeId)}`, {
          method: "PUT",
          body: JSON.stringify(controllerPayload()),
        });
        await hydrate();
      },
      { wide: true },
    );
  } else if (a === "delete-power-controller") {
    const controller = powerControllerOf(el.dataset.nodeId);
    modal(
      "Delete this management controller",
      deleteControllerConfirm(controller),
      "Delete",
      true,
      async () => {
        await api(`/api/v1/power-controllers/${encodeURIComponent(el.dataset.nodeId)}`, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  } else if (a === "check-power-state") {
    // A check reads the power state and changes nothing, so it asks for no
    // reason and needs no confirmation: it is the read its own grant allows.
    const attempt = await powerAttempt(el.dataset.nodeId, "check", {});
    if (!attempt) return;
    modal("The power state now", powerReadView(attempt), "Close", false, null, {
      wide: true,
      viewer: true,
    });
  } else if (a === "fence-power") {
    await powerChange(el, "fence", {
      title: "Cut this server's power",
      confirm: "Cut the power",
      danger: true,
      body: fencePowerConfirm(powerControllerOf(el.dataset.nodeId)),
      field: "#fence-reason",
      missing: [
        "Say why this server's power is being cut",
        "It goes on the record with who asked and what was taken as proof. Say why before cutting the power.",
      ],
    });
  } else if (a === "power-on-node") {
    await powerChange(el, "power-on", {
      title: "Switch this server back on",
      confirm: "Switch it on",
      danger: false,
      body: powerOnConfirm(powerControllerOf(el.dataset.nodeId)),
      field: "#power-on-reason",
      missing: [
        "Say why this server is being switched on",
        "A failback is a decision somebody makes on purpose. Say why before switching the server on.",
      ],
    });
  } else if (a === "power-fence-attempts") {
    let items;
    try {
      items = (
        await api(
          `/api/v1/power-controllers/${encodeURIComponent(el.dataset.nodeId)}/attempts`,
        )
      ).items;
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    modal(
      "What has been asked of this controller",
      fenceAttemptsView(items || [], el.dataset.targetName || ""),
      "Close",
      false,
      null,
      { wide: true, viewer: true },
    );
  } else if (a === "attest-fence") {
    const runId = el.dataset.runId;
    const nodeId = el.dataset.nodeId;
    modal(
      "Say what you found",
      attestFields(el.dataset.targetName || nodeId),
      "Record what I found",
      false,
      async () => {
        const checked = ($("#attest-checked")?.value || "").trim();
        if (!checked) {
          toast(
            "Say what you checked",
            "Which outlet, which port, which reading. The whole value of this record is that somebody can weigh it afterwards.",
          );
          return true;
        }
        await api(`/api/v1/runbook-runs/${encodeURIComponent(runId)}/fence-attestations`, {
          method: "POST",
          body: JSON.stringify({
            nodeId,
            state: $("#attest-state").value,
            method: $("#attest-method").value,
            checked,
          }),
        });
        await loadFenceWords(state.selectedRunbookRun);
        render();
      },
    );
  } else if (a === "group-declarers") {
    let body;
    try {
      body = await api(
        `/api/v1/protection-groups/${encodeURIComponent(el.dataset.groupId)}/declarers`,
      );
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    modal("Who may declare a disaster", declarersView(body), "Close", false, null, {
      wide: true,
      viewer: true,
    });
  } else if (a === "group-traffic-switch") {
    await openTrafficSwitch(el.dataset.groupId, el.dataset.targetName || "");
  } else if (a === "write-traffic-switch" || a === "edit-traffic-switch") {
    const groupId = el.dataset.groupId;
    const groupName = el.dataset.targetName || "";
    const current = a === "edit-traffic-switch" ? await loadTrafficSwitch(groupId) : null;
    if (current === undefined) return;
    modal(
      a === "edit-traffic-switch"
        ? "Edit where this group's traffic goes"
        : "Write down where this group's traffic goes",
      trafficSwitchFields(current || {}),
      "Save it",
      false,
      async () => {
        await api(trafficPath(groupId), {
          method: "PUT",
          body: JSON.stringify(trafficPayload()),
        });
        closeModal();
        await openTrafficSwitch(groupId, groupName);
        return true;
      },
      { wide: true },
    );
  } else if (a === "switch-traffic-now") {
    await switchTrafficNow(el.dataset.groupId, el.dataset.targetName || "");
  } else if (a === "observe-traffic-switch") {
    // Looking sends nothing, which is why it is also how an attempt whose
    // answer was lost is settled.
    let attempt;
    try {
      attempt = await api(trafficPath(el.dataset.groupId, "/observe"), { method: "POST" });
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    modal("What these names answer now", trafficAttemptView(attempt), "Close", false, null, {
      wide: true,
      viewer: true,
    });
  } else if (a === "delete-traffic-switch") {
    const groupId = el.dataset.groupId;
    modal(
      "Delete where this group's traffic goes",
      deleteTrafficSwitchConfirm(el.dataset.targetName || ""),
      "Delete",
      true,
      async () => {
        await api(trafficPath(groupId), { method: "DELETE" });
      },
    );
  } else if (a === "failover-plan") {
    openFailoverPlan(el.dataset.groupId, el.dataset.planKind || "failover");
  } else if (a === "export-failover-plan") {
    // The by-hand copy is written here from what is already on screen, not
    // asked of the server: KloudView may be on the site that was lost, and a
    // download that needed a round trip would be a download nobody gets on the
    // night they need it.
    const plan = state.failoverPlan;
    if (!plan) return;
    const link = document.createElement("a");
    link.href = URL.createObjectURL(
      new Blob([byHandText(plan)], { type: "text/plain;charset=utf-8" }),
    );
    link.download = byHandFilename(plan);
    link.click();
    URL.revokeObjectURL(link.href);
  } else if (a === "declare-disaster") {
    const plan = state.failoverPlan;
    const groupId = el.dataset.groupId || plan?.groupId;
    if (!groupId) return;
    modal(
      "Declare a disaster",
      declarationFields({ id: groupId, name: plan?.groupName || el.dataset.targetName || "" }),
      "Declare it",
      true,
      async () => {
        const observed = $("#declaration-observed").value.trim();
        const why = $("#declaration-why").value.trim();
        if (!observed || !why)
          throw new Error("Say what you saw and why you are declaring it. Both are read by the second person.");
        await api(`/api/v1/protection-groups/${encodeURIComponent(groupId)}/declarations`, {
          method: "POST",
          body: JSON.stringify({
            event: $("#declaration-event").value,
            observed,
            why,
            drill: $("#declaration-drill").checked,
          }),
        });
        closeModal();
        await refreshFailoverPlan();
        return true;
      },
      { wide: true },
    );
  } else if (a === "approve-declaration") {
    const declaration = state.failoverPlan?.declaration;
    if (!declaration) return;
    modal(
      "Approve this declaration",
      approvalFields(declaration),
      "Approve it",
      true,
      async () => {
        const why = $("#approval-why").value.trim();
        if (!why)
          throw new Error("Say why you agree. An approval with no words is a second button press and not a second judgement.");
        // The figure the page showed, named by the person rather than filled in
        // behind them. Nothing chosen is refused here: an approval that did not
        // name the loss is not an approval of it, and guessing which of the two
        // they meant is exactly the guess this screen exists to prevent.
        const chose = document.querySelector('input[name="loss-ack"]:checked')?.value || "";
        const acknowledged = approvalLoss(declaration, chose);
        if (acknowledged === null)
          throw new Error("Read what would be lost and say that you are approving it.");
        await api(`/api/v1/disaster-declarations/${encodeURIComponent(declaration.id)}/approve`, {
          method: "POST",
          body: JSON.stringify({ why, acknowledgedLossSeconds: acknowledged }),
        });
        closeModal();
        await refreshFailoverPlan();
        return true;
      },
      { wide: true },
    );
  } else if (a === "withdraw-declaration") {
    const declaration = state.failoverPlan?.declaration;
    if (!declaration) return;
    modal(
      "Withdraw this declaration",
      withdrawalFields(declaration),
      "Withdraw it",
      true,
      async () => {
        const why = $("#withdrawal-why").value.trim();
        if (!why) throw new Error("Say why you are taking it back.");
        await api(`/api/v1/disaster-declarations/${encodeURIComponent(declaration.id)}/withdraw`, {
          method: "POST",
          body: JSON.stringify({ why }),
        });
        closeModal();
        await refreshFailoverPlan();
        return true;
      },
    );
  } else if (a === "start-failover") {
    const plan = state.failoverPlan;
    const declaration = plan?.declaration;
    if (!plan || !declaration) return;
    modal(
      "Start the failover",
      startFailoverConfirm(plan, declaration),
      "Start it",
      true,
      async () => {
        await stepFailoverStart(plan, declaration);
        closeModal();
        await refreshFailoverPlan();
        return true;
      },
      { wide: true },
    );
  } else if (a === "group-service-checks") {
    await openServiceChecks(el.dataset.groupId, el.dataset.targetName || "");
  } else if (a === "create-service-check") {
    const member = el.dataset.nodeId
      ? { nodeId: el.dataset.nodeId, service: el.dataset.serviceName }
      : {};
    serviceCheckForm("Write down how this service answers", "Write it down", member, () =>
      api("/api/v1/service-checks", {
        method: "POST",
        body: JSON.stringify(serviceCheckPayload()),
      }),
    );
  } else if (a === "edit-service-check") {
    const check = serviceCheckOf(el.dataset.checkId);
    serviceCheckForm("Edit this check", "Save changes", check, () =>
      api(`/api/v1/service-checks/${encodeURIComponent(check.id)}`, {
        method: "PUT",
        body: JSON.stringify(serviceCheckPayload()),
      }),
    );
  } else if (a === "delete-service-check") {
    const check = serviceCheckOf(el.dataset.checkId);
    const group = state.serviceChecksGroup || {};
    modal(
      "Delete this check",
      deleteServiceCheckConfirm(check),
      "Delete",
      true,
      async () => {
        await api(`/api/v1/service-checks/${encodeURIComponent(check.id)}`, { method: "DELETE" });
        closeModal();
        await openServiceChecks(group.id || "", group.name || "");
        return true;
      },
    );
  } else if (a === "run-service-check") {
    // A reading that concluded nothing is an answer, not an error, so this
    // always opens on a result.
    let result;
    try {
      result = await api(
        `/api/v1/service-checks/${encodeURIComponent(el.dataset.checkId)}/run`,
        { method: "POST" },
      );
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    modal("What this check reads right now", checkResultView(result), "Close", false, null, {
      wide: true,
      viewer: true,
    });
  } else if (a === "confirm-service") {
    const name = el.dataset.serviceName;
    const service =
      (state.resourceServices.items || []).find((x) => x.name === name) || { name };
    modal(
      "Confirm or correct",
      serviceCorrectionFields(service),
      "Save",
      false,
      async () => {
        // The reply is the whole service, as a read of the node would return
        // it, so the row is redrawn from what was just saved rather than by
        // asking the fleet for everything again.
        const saved = await api(
          `/api/v1/resources/${encodeURIComponent(el.dataset.resourceId)}/services/${encodeURIComponent(name)}`,
          { method: "PUT", body: JSON.stringify(servicePayload()) },
        );
        if (state.resourceServices.resourceId === el.dataset.resourceId) {
          state.resourceServices = {
            ...state.resourceServices,
            items: (state.resourceServices.items || []).map((x) => (x.name === name ? saved : x)),
          };
        }
        render();
      },
    );
  } else if (a === "create-role")
    modal(
      "Create role",
      roleFields(),
      "Create role",
      false,
      async () => {
        await api("/api/v1/roles", {
          method: "POST",
          body: JSON.stringify(rolePayload()),
        });
        await hydrate();
      },
      { help: "role" },
    );
  else if (a === "edit-role") {
    let role = state.liveRoles.find((x) => x.id === el.dataset.roleId);
    modal(
      role.system ? "System role" : "Edit role",
      roleFields(role),
      role.system ? "Close" : "Save",
      false,
      role.system
        ? null
        : async () => {
            await api("/api/v1/roles/" + role.id, {
              method: "PUT",
              body: JSON.stringify(rolePayload(role)),
            });
            await hydrate();
          },
    );
  } else if (a === "delete-role")
    modal(
      "Delete custom role",
      confirmTarget(el, "This role will be removed after active bindings are reviewed."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/roles/" + el.dataset.roleId, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "create-scope")
    modal(
      "Create access scope",
      `<div class="form-row"><label>SCOPE NAME</label><input id="scope-name" placeholder="e.g. DC-1 Production"></div>${listPickerField("scope-path", [], "HIERARCHY PATHS")}${tagSelectorField("scope-tag", {})}`,
      "Create scope",
      false,
      async () => {
        // Comma-separated paths and tag pairs, as in edit-scope.
        await api("/api/v1/scopes", {
          method: "POST",
          body: JSON.stringify({
            name: $("#scope-name").value,
            paths: $("#scope-path")
              .value.split(",")
              .map((path) => path.trim())
              .filter(Boolean),
            tags: keyValues($("#scope-tag").value),
          }),
        });
        await hydrate();
      },
      { help: "scope" },
    );
  else if (a === "edit-scope") {
    let scope = state.liveScopes.find((x) => x.id === el.dataset.scopeId),
      tags = Object.entries(scope.tags || {})
        .map(([k, v]) => `${k}=${v}`)
        .join(", "),
      disabled = scope.system ? "disabled" : "";
    modal(
      scope.system ? "System scope" : "Edit access scope",
      `<div class="form-row"><label>SCOPE NAME</label><input id="scope-name" value="${escapeHTML(scope.name)}" ${disabled}></div>${listPickerField("scope-path", scope.paths || [], "HIERARCHY PATHS", disabled)}${tagSelectorField("scope-tag", scope.tags || {})}${scope.system ? '<div class="warning-box">System scopes are immutable.</div>' : ""}`,
      scope.system ? "Close" : "Save",
      false,
      scope.system
        ? null
        : async () => {
            await api("/api/v1/scopes/" + scope.id, {
              method: "PUT",
              body: JSON.stringify({
                ...scope,
                name: $("#scope-name").value,
                paths: $("#scope-path")
                  .value.split(",")
                  .map((x) => x.trim())
                  .filter(Boolean),
                tags: keyValues($("#scope-tag").value),
              }),
            });
            await hydrate();
          },
    );
  } else if (a === "delete-scope")
    modal(
      "Delete access scope",
      confirmTarget(el, "Scopes referenced by role bindings cannot be deleted."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/scopes/" + el.dataset.scopeId, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "create-binding")
    modal(
      "Create role binding",
      bindingFields(),
      "Create binding",
      false,
      async () => {
        await api("/api/v1/role-bindings", {
          method: "POST",
          body: JSON.stringify(bindingPayload()),
        });
        await hydrate();
      },
      { help: "binding" },
    );
  else if (a === "edit-binding") {
    let binding = state.liveBindings.find((x) => x.id === el.dataset.bindingId);
    modal(
      "Edit role binding",
      bindingFields(binding),
      "Save",
      false,
      async () => {
        await api("/api/v1/role-bindings/" + binding.id, {
          method: "PUT",
          body: JSON.stringify(bindingPayload()),
        });
        await hydrate();
      },
    );
  } else if (a === "delete-binding")
    modal(
      "Delete role binding",
      confirmTarget(el, "Assigned access will be revoked immediately."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/role-bindings/" + el.dataset.bindingId, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  else if (a === "test-access") {
    const subjects = [
      ...new Set(
        [
          state.subject,
          ...state.liveUsers.map((u) => u.username),
          ...state.liveBindings.map((b) => b.subjectId),
        ].filter(Boolean),
      ),
    ];
    modal(
      "Access simulator",
      `${selectField("sim-subject", "SUBJECT", subjects, state.subject, { custom: true, skipI18n: true })}${selectField("sim-resource", "RESOURCE", PERMISSION_RESOURCES, "operations", { skipI18n: true })}${selectField("sim-action", "ACTION", PERMISSION_ACTIONS, "create", { skipI18n: true })}${scopeField("sim-scope", state.scopePath, "SCOPE PATH")}<div id="sim-result" class="warning-box muted">Run the check to see the decision.</div>`,
      "Evaluate",
      false,
      async () => {
        const box = $("#sim-result");
        try {
          const decision = await api("/api/v1/access/evaluate", {
            method: "POST",
            body: JSON.stringify({
              subjectId: $("#sim-subject").value.trim(),
              resource: $("#sim-resource").value.trim(),
              action: $("#sim-action").value.trim(),
              resourcePath: $("#sim-scope").value.trim(),
            }),
          });
          if (!box) return true;
          box.className = "warning-box";
          box.innerHTML = `<span class="${decision.allowed ? "ok" : "critical"}">● ${decision.allowed ? "Allowed" : "Denied"}</span> ${escapeHTML(decision.reason || (decision.allowed ? "matched a role binding" : "no binding grants this"))}`;
        } catch (error) {
          if (box) {
            box.className = "warning-box";
            box.innerHTML = `<span class="critical">● Evaluation failed</span> ${escapeHTML(error.message)}`;
          }
        }
        // Stays open for another evaluation.
        return true;
      },
    );
  }
  else if (a === "refresh-data") hydrate();
  else if (a === "uninstall-agent") {
    // The same command on every host: it carries no token and names no agent.
    const command = `curl -fsSL ${location.origin}/api/v1/agent-uninstall.sh | sudo sh`;
    // Each sentence is one text node on one line: the translator walks text
    // nodes, so a tag inside a sentence splits it and half of it comes back in
    // the other language.
    modal(
      "Uninstall an agent",
      `<p>Run this on the host you are removing. It stops and removes the service, its configuration, its identity and the account it runs as.</p>
       <div class="form-row"><label>ONE-LINE REMOVAL</label><div class="copy-field wrap"><code data-i18n-skip>${escapeHTML(command)}</code><button class="btn btn-sm" data-copy="${escapeHTML(command)}">Copy</button></div><div class="field-hint">Adding --dry-run prints what it would remove and changes nothing.</div></div>
       <p class="muted">The console keeps that node and its history until its record is removed here as well, once the agent has gone offline.</p>`,
      "Done",
    );
  }
  else if (a === "delete-agent")
    modal(
      "Remove this agent's record",
      confirmTarget(el, "The agent record, its discovered resources, inventory, relations and metrics are removed from the console. This does not take the agent off its host."),
      "Remove record",
      true,
      async () => {
        await api("/api/v1/agents/" + el.dataset.agentId, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "nav-back") history.back();
  else if (a === "ack-alert" || a === "resolve-alert") {
    let alert = state.liveAlerts.find((x) => x.id === el.dataset.alertId),
      status = a === "ack-alert" ? "acknowledged" : "resolved";
    modal(
      `${status[0].toUpperCase() + status.slice(1)} alert`,
      `${selectField("alert-assignee", "ASSIGNEE", knownSubjects(), alert.assignee || state.subject, { custom: true, skipI18n: true })}<div class="form-row"><label>SUMMARY</label><textarea id="alert-summary">${escapeHTML(alert.summary) || ""}</textarea></div>`,
      "Update alert",
      false,
      async () => {
        await api("/api/v1/alerts/" + alert.id, {
          method: "PUT",
          body: JSON.stringify({
            ...alert,
            status,
            assignee: $("#alert-assignee").value,
            summary: $("#alert-summary").value,
          }),
        });
        await hydrate();
      },
    );
  } else if (a === "add-incident-note")
    modal(
      "Add incident note",
      `<div class="form-row"><label>NOTE</label><textarea id="incident-note" placeholder="Investigation finding or mitigation update"></textarea></div>`,
      "Add note",
      false,
      async () => {
        await api("/api/v1/incidents/" + state.selectedIncidentId + "/events", {
          method: "POST",
          body: JSON.stringify({
            type: "note",
            message: $("#incident-note").value,
          }),
        });
        await loadIncidentTimeline(state.selectedIncidentId);
        render();
      },
    );
  else if (a === "change-incident-status") {
    let incident = state.liveIncidents.find(
      (x) => x.id === state.selectedIncidentId,
    );
    modal(
      "Change incident status",
      `<div class="form-row"><label>STATUS</label><select id="incident-status">${["declared", "investigating", "mitigating", "monitoring", "resolved"].map((x) => `<option value="${x}" ${x === incident.status ? "selected" : ""}>${x}</option>`).join("")}</select></div>`,
      "Update status",
      false,
      async () => {
        await api("/api/v1/incidents/" + incident.id, {
          method: "PUT",
          body: JSON.stringify({
            ...incident,
            status: $("#incident-status").value,
          }),
        });
        await hydrate();
        await loadIncidentTimeline(incident.id);
        render();
      },
    );
  } else if (a === "delete-incident")
    modal(
      "Delete incident",
      confirmTarget(el, "The incident and its timeline will be removed."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/incidents/" + state.selectedIncidentId, {
          method: "DELETE",
        });
        state.selectedIncidentId = null;
        await hydrate();
      },
    );
  else if (a === "create-operation") {
    // Node the action was invoked from.
    const preset = el.dataset.targetId || "";
    const services = [
      ...new Set(
        state.liveInventories.flatMap((report) =>
          (report.data?.services || []).map((service) => service.name),
        ),
      ),
    ].sort();
    let options = state.liveAgents
      .map(
        (x) =>
          `<option value="${escapeHTML(x.nodeId)}" ${x.nodeId === preset ? "selected" : ""}>${escapeHTML(x.hostname)} · ${escapeHTML(x.nodeId)}</option>`,
      )
      .join("");
    modal(
      "Run agent diagnostic",
      `<div class="form-row"><label>TARGET NODE</label><select id="operation-target">${options || "<option>No connected agents</option>"}</select></div><div class="form-row"><label>OPERATION</label><select id="operation-type"><option value="inventory.refresh">Refresh inventory</option><option value="service.status">Check service status</option><option value="service.restart">Restart service</option></select></div>${selectField("operation-service", "SERVICE", services, "", { custom: true, skipI18n: true, hint: "Only used by the service operations." })}<div class="form-row"><label>REASON</label><textarea id="operation-reason" placeholder="Operational reason and related incident"></textarea></div><div class="warning-box">Service restart requires independent approval. Agent allowlist enforcement remains authoritative.</div>`,
      "Run diagnostic",
      false,
      async () => {
        await api("/api/v1/operations", {
          method: "POST",
          body: JSON.stringify({
            type: $("#operation-type").value,
            targetIds: [$("#operation-target").value],
            parameters: $("#operation-type").value.startsWith("service.")
              ? { service: $("#operation-service").value }
              : {},
            reason: $("#operation-reason").value || "Manual diagnostic",
            requestedBy: state.subject,
          }),
        });
        state.page = "jobs";
        await hydrate();
      },
      { help: "operation" },
    );
  } else if (a === "create-batch") {
    const services = [
      ...new Set(state.liveInventories.flatMap((report) => (report.data?.services || []).map((service) => service.name))),
    ].sort();
    const nodes = state.liveAgents.filter((x) => x.nodeId);
    const groups = state.liveGroups;
    modal(
      "New batch operation",
      `<div class="form-row"><label>OPERATION</label><select id="batch-type"><option value="inventory.refresh">Refresh inventory</option><option value="service.status">Check service status</option><option value="service.restart">Restart service</option></select></div>${selectField("batch-service", "SERVICE", services, "", { custom: true, skipI18n: true, hint: "Only used by the service operations." })}<div class="form-row"><label>TARGETS</label><select id="batch-group"><option value="">Every connected node (${nodes.length})</option>${groups.map((g) => `<option value="${escapeHTML(g.id)}">${escapeHTML(g.path || g.name)}</option>`).join("")}</select></div><div class="form-row"><label>ONLINE ONLY</label><label class="check-row"><input type="checkbox" id="batch-online" checked> Skip agents that are offline now</label></div><div class="form-row"><label>BATCH SIZE</label><input id="batch-size" type="number" min="1" max="100" value="10"></div><div class="form-row"><label>STOP AFTER FAILURES</label><input id="batch-failures" type="number" min="0" value="0"></div><div class="form-row"><label>REASON</label><textarea id="batch-reason" placeholder="Change ticket or incident"></textarea></div><div id="batch-preview" class="muted"></div><div class="warning-box">Hosts run in waves of the batch size. Once more hosts fail than the limit allows, the rest are canceled. Service restart needs one independent approval for the whole batch.</div>`,
      "Create batch",
      false,
      async () => {
        const type = $("#batch-type").value;
        await api("/api/v1/operation-batches", {
          method: "POST",
          body: JSON.stringify({
            type,
            parameters: type.startsWith("service.") ? { service: $("#batch-service").value } : {},
            targetIds: batchTargets(),
            batchSize: Number($("#batch-size").value),
            maxFailures: Number($("#batch-failures").value),
            reason: $("#batch-reason").value || "Batch operation",
          }),
        });
        state.page = "jobs";
        await hydrate();
      },
      { help: "operation" },
    );
    const preview = () => {
      const box = $("#batch-preview");
      if (box) box.textContent = t(`${batchTargets().length} hosts will run this`);
    };
    for (const id of ["#batch-group", "#batch-online"]) {
      const field = $(id);
      if (field) field.onchange = preview;
    }
    preview();
  } else if (a === "approve-batch") {
    await api(`/api/v1/operation-batches/${encodeURIComponent(el.dataset.batchId)}/approve`, { method: "POST" });
    await hydrate();
  } else if (a === "abort-batch")
    modal(
      "Abort batch",
      confirmTarget(el, "Hosts that have not started are canceled. Hosts already running finish what they were given."),
      "Abort",
      true,
      async () => {
        await api(`/api/v1/operation-batches/${encodeURIComponent(el.dataset.batchId)}/abort`, { method: "POST" });
        await hydrate();
      },
    );
  else if (a === "edit-incident") {
    const incident = state.liveIncidents.find(
      (x) => x.id === state.selectedIncidentId,
    );
    if (!incident) return;
    const selected = new Set(incident.resourceIds || []);
    modal(
      "Edit incident",
      `<div class="form-row"><label>TITLE</label><input id="incident-title" value="${escapeHTML(incident.title || "")}"></div><div class="form-row"><label>SEVERITY</label><select id="incident-severity"><option value="critical" ${incident.severity === "critical" ? "selected" : ""}>Critical</option><option value="warning" ${incident.severity === "warning" ? "selected" : ""}>Warning</option></select></div>${selectField("incident-commander", "COMMANDER", knownSubjects(), incident.commander || "", { custom: true, skipI18n: true })}<div class="form-row"><label>AFFECTED RESOURCES</label>${checkPicker("incident-resources", incidentResourceItems(selected), RESOURCE_KINDS)}</div><div class="form-row"><label>DESCRIPTION</label><textarea id="incident-description">${escapeHTML(incident.description || "")}</textarea></div>`,
      "Save incident",
      false,
      async () => {
        await api(`/api/v1/incidents/${incident.id}`, {
          method: "PUT",
          body: JSON.stringify({
            ...incident,
            title: $("#incident-title").value,
            severity: $("#incident-severity").value,
            commander: $("#incident-commander").value,
            description: $("#incident-description").value,
            resourceIds: pickerValues("incident-resources"),
          }),
        });
        await hydrate();
      },
      { help: "incident" },
    );
  } else if (a === "delete-picked-alerts") {
    const picked = pickedAlerts();
    if (!picked.length) return;
    modal(
      "Delete selected alerts",
      (() => {
        const { names, more, hidden } = pickedForDelete(picked, alertsShown().map((alert) => alert.id));
        return `<p class="confirm-target"><strong class="mono">${picked.length}</strong> <span>${alertPickNoun(picked.length)}</span></p><ul class="confirm-list">${names.map((name) => `<li data-i18n-skip>${escapeHTML(name)}</li>`).join("")}${more ? `<li class="muted"><span>${escapeHTML(`and ${more} more`)}</span></li>` : ""}</ul>${hidden ? `<div class="warning-box">${escapeHTML(`${hidden} of them are not in the current filter.`)}</div>` : ""}<p>The selected alert records will be removed.</p>`;
      })(),
      "Delete",
      true,
      async () => {
        const { done, failed } = await settleEach(
          picked.map((alert) => alert.id),
          (id) => api("/api/v1/alerts/" + encodeURIComponent(id), { method: "DELETE" }),
        );
        // The ones left behind stay ticked, so the operator can see which.
        state.alertsPicked = state.alertsPicked.filter((id) => !done.includes(id));
        await hydrate();
        toast("Alerts deleted", bulkOutcome(done.length, failed));
      },
    );
  } else if (a === "clear-alert-picks") {
    state.alertsPicked = [];
    render();
    return;
  } else if (a === "create-incident" || a === "declare-from-alerts") {
    // Declaring from the bar acts on everything ticked, one alert included.
    // The screen already knows what the incident is about, so the form is
    // filled in from that rather than from the responder's memory at three in
    // the morning.
    const fromAlerts = a === "declare-from-alerts" ? pickedAlerts() : [];
    const seededResources = new Set(fromAlerts.map((x) => x.resourceId).filter(Boolean));
    const seededAlerts = new Set(fromAlerts.map((x) => x.id));
    const seededSeverity = fromAlerts.some((x) => x.severity === "critical")
      ? "critical"
      : fromAlerts.length
        ? "warning"
        : "critical";
    const alertItems = state.liveAlerts
      .filter((alert) => alert.status !== "resolved" || seededAlerts.has(alert.id))
      .map((alert) => ({
        value: alert.id,
        title: alert.name,
        sub: `${t(alert.severity)} · ${t(alert.status)} · ${alert.resourceId}`,
        kind: alert.status,
        text: [alert.name, alert.resourceId, alert.severity, alert.status].join(" "),
        checked: seededAlerts.has(alert.id),
      }));
    modal(
      "Declare incident",
      `<div class="form-row"><label>TITLE</label><input id="incident-title" value="${escapeHTML(incidentTitleFor(fromAlerts))}" placeholder="Customer-facing impact"></div><div class="form-row"><label>SEVERITY</label><select id="incident-severity"><option value="critical" ${seededSeverity === "critical" ? "selected" : ""}>Critical</option><option value="warning" ${seededSeverity === "warning" ? "selected" : ""}>Warning</option></select></div><div class="form-row"><label>AFFECTED RESOURCES</label>${checkPicker("incident-resources", incidentResourceItems(seededResources), RESOURCE_KINDS)}</div><div class="form-row"><label>RELATED ALERTS</label>${checkPicker("incident-alerts", alertItems, ALERT_KINDS, { placeholder: "Filter alerts…", empty: "No open alerts" })}</div>${selectField("incident-commander", "COMMANDER", knownSubjects(), state.subject, { custom: true, skipI18n: true })}<div class="form-row"><label>DESCRIPTION</label><textarea id="incident-description"></textarea></div>`,
      "Declare incident",
      false,
      async () => {
        const declared = await api("/api/v1/incidents", {
          method: "POST",
          body: JSON.stringify({
            title: $("#incident-title").value,
            severity: $("#incident-severity").value,
            status: "declared",
            commander: $("#incident-commander").value,
            description: $("#incident-description").value,
            resourceIds: pickerValues("incident-resources"),
            alertIds: pickerValues("incident-alerts"),
          }),
        });
        state.alertsPicked = [];
        // Land on the incident rather than on the list. The next thing anyone
        // does is work it, and the list does not say which one is new.
        state.page = "incidents";
        if (declared?.id) {
          state.selectedIncidentId = declared.id;
          state.liveIncidents = [declared, ...state.liveIncidents];
        }
        await hydrate();
        if (declared?.id) await loadIncidentTimeline(declared.id);
        render();
      },
      { help: "incident" },
    );
  } else if (a === "silence")
    modal(
      "Create silence window",
      alertSilenceFields(),
      "Create silence",
      false,
      async () => {
        await api("/api/v1/alert-silences", {
          method: "POST",
          body: JSON.stringify(alertSilencePayload()),
        });
        state.page = "alert-rules";
        await hydrate();
      },
      { help: "silence" },
    );
  else if (a === "edit-alert-silence") {
    let silence = state.liveAlertSilences.find(
      (item) => item.id === el.dataset.silenceId,
    );
    modal(
      "Edit silence window",
      alertSilenceFields(silence),
      "Save",
      false,
      async () => {
        await api("/api/v1/alert-silences/" + silence.id, {
          method: "PUT",
          body: JSON.stringify(alertSilencePayload(silence)),
        });
        await hydrate();
      },
      { help: "silence" },
    );
  } else if (a === "resource-maintenance") {
    const resource = state.liveResources.find((r) => r.id === el.dataset.resourceId) || { id: el.dataset.resourceId };
    modal(
      "Enter maintenance",
      maintenanceFields(resource),
      "Start maintenance",
      false,
      async () => {
        const ids = [resource.id, ...($("#maint-workloads")?.checked ? maintenanceWorkloads(resource.id) : [])];
        await api("/api/v1/alert-silences", {
          method: "POST",
          body: JSON.stringify({
            name: `Maintenance: ${resource.name || resource.id}`,
            ...silenceReason(),
            resourceIds: [...new Set(ids)].slice(0, 500),
            ...windowFrom(Date.now(), Number($("#maint-hours").value)),
          }),
        });
        await hydrate();
        await refreshSelectedResource();
      },
      { help: "silence" },
    );
  } else if (a === "end-maintenance") {
    const windows = maintenanceWindows(state.liveAlertSilences, el.dataset.resourceId);
    modal(
      "End maintenance",
      confirmTarget(el, `Ends ${windows.length === 1 ? "the window" : `${windows.length} windows`} naming this resource now. Its alert rules resume evaluation.`),
      "End maintenance",
      false,
      async () => {
        const now = new Date().toISOString();
        for (const silence of windows)
          await api("/api/v1/alert-silences/" + silence.id, {
            method: "PUT",
            body: JSON.stringify({ ...silence, endsAt: now }),
          });
        await hydrate();
        await refreshSelectedResource();
      },
    );
  } else if (a === "silence-alert") {
    const alert = state.liveAlerts.find((item) => item.id === el.dataset.alertId);
    if (!alert) return;
    const preset = {
      name: ["Silence:", alert.name, "on", resourceName(alert.resourceId)].join(" "),
      resourceIds: [alert.resourceId],
      ...windowFrom(Date.now(), 1),
    };
    modal(
      "Silence alert",
      `<div class="form-row"><label>RESOURCE</label><div class="mono">${escapeHTML(resourceName(alert.resourceId))}</div></div>${alertSilenceFields(preset)}`,
      "Create silence",
      false,
      async () => {
        await api("/api/v1/alert-silences", {
          method: "POST",
          body: JSON.stringify(alertSilencePayload({ resourceIds: preset.resourceIds })),
        });
        await hydrate();
      },
      { help: "silence" },
    );
  } else if (a === "silence-alerts") {
    const silence = state.liveAlertSilences.find((item) => item.id === el.dataset.silenceId);
    if (!silence) return;
    const { items = [] } = await api(`/api/v1/alert-silences/${encodeURIComponent(silence.id)}/alerts`);
    const rows = items.length
      ? items
          .map(
            (alert) =>
              `<tr><td><div>${escapeHTML(alert.name)}</div><div class="muted mono" data-i18n-skip>${escapeHTML(resourceName(alert.resourceId))}</div></td>${severityCell(alert.severity)}<td><span class="status-pill ${alert.status === "firing" ? "critical" : alert.status === "resolved" ? "ok" : "warn"}">${escapeHTML(alert.status)}</span></td><td class="prose">${escapeHTML(alertCondition(alert))}</td><td class="mono muted">${formatDateTime(alert.startedAt)}${alert.resolvedAt ? `<br>${formatDateTime(alert.resolvedAt)}` : ""}</td></tr>`,
          )
          .join("")
      : '<tr><td colspan="5"><div class="empty">No alert was open during this window</div></td></tr>';
    modal(
      `Alerts during · ${escapeHTML(silence.name)}`,
      `<div class="spec-grid"><div class="spec"><label>Window</label><span class="mono">${formatDateTime(silence.startsAt)} – ${formatDateTime(silence.endsAt)}</span></div><div class="spec"><label>Reason</label><span data-i18n-skip>${escapeHTML(silence.reason || "—")}</span></div><div class="spec"><label>Notice no.</label><span class="mono" data-i18n-skip>${escapeHTML(silence.noticeId || "—")}</span></div></div><div class="field-hint">Every alert on a covered resource that was open at some moment of the window. Silenced ones were held by it. A rule does not evaluate a silenced resource, so a condition that started and ended inside the window raised no alert.</div><div class="table-wrap"><table class="table"><thead><tr><th>Alert</th><th>Severity</th><th>Status</th><th>Condition</th><th>Started / resolved</th></tr></thead><tbody>${rows}</tbody></table></div>`,
      "Close",
      false,
      null,
      { wide: true, viewer: true },
    );
  } else if (a === "delete-alert-silence")
    modal(
      "Delete silence window",
      confirmTarget(el, "Matching alert rules will resume evaluation immediately."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/alert-silences/" + el.dataset.silenceId, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  else if (a === "create-alert-rule" || a === "new-rule")
    modal(
      "Create alert rule",
      alertRuleFields(),
      "Create rule",
      false,
      async () => {
        await api("/api/v1/alert-rules", {
          method: "POST",
          body: JSON.stringify(alertRulePayload()),
        });
        state.page = "alert-rules";
        await hydrate();
      },
      { help: "alertRule" },
    );
  else if (a === "edit-alert-rule") {
    let rule = state.liveAlertRules.find((x) => x.id === el.dataset.ruleId);
    modal("Edit alert rule", alertRuleFields(rule) + ruleReasonField(), "Save", false, async () => {
      await api("/api/v1/alert-rules/" + rule.id, {
        method: "PUT",
        body: JSON.stringify({ ...alertRulePayload(rule), reason: $("#rule-reason").value }),
      });
      await hydrate();
    },
      { help: "alertRule" },
    );
  } else if (a === "alert-rule-history") {
    const rule = state.liveAlertRules.find((x) => x.id === el.dataset.ruleId);
    if (!rule) return;
    const { items = [] } = await api(`/api/v1/alert-rules/${encodeURIComponent(rule.id)}/history`);
    modal(
      `Change history · ${escapeHTML(rule.name)}`,
      `<div class="field-hint">Every change to this rule's criteria, newest first: who made it, the value before and after, and why. Changes are kept as long as the audit log keeps events.</div>${ruleHistoryTable(items)}`,
      "Close",
      false,
      null,
      { wide: true, viewer: true },
    );
  } else if (a === "delete-alert-rule")
    modal(
      "Delete alert rule",
      confirmTarget(el, "The selected rule will stop evaluating new metric samples.") + ruleReasonField(),
      "Delete",
      true,
      async () => {
        const reason = new URLSearchParams({ reason: $("#rule-reason").value });
        await api(`/api/v1/alert-rules/${encodeURIComponent(el.dataset.ruleId)}?${reason}`, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  else if (a === "create-inhibition" || a === "edit-inhibition") {
    let item = state.liveAlertInhibitions.find((value) => value.id === el.dataset.id) || {};
    modal(item.id ? "Edit inhibition" : "Create inhibition", inhibitionFields(item), item.id ? "Save" : "Create", false, async () => {
      await api(item.id ? `/api/v1/alert-inhibitions/${item.id}` : "/api/v1/alert-inhibitions", {method:item.id ? "PUT" : "POST",body:JSON.stringify(inhibitionPayload(item))}); await hydrate();
    },
      { help: "inhibition" },
    );
  } else if (a === "delete-inhibition") modal("Delete inhibition", confirmTarget(el, "Suppressed alerts may become eligible for notification immediately."), "Delete", true, async()=>{await api(`/api/v1/alert-inhibitions/${el.dataset.id}`,{method:"DELETE"});await hydrate();});
  else if (a === "create-channel" || a === "edit-channel") {
    let item = state.liveNotificationChannels.find((value) => value.id === el.dataset.id) || {};
    modal(item.id ? "Edit webhook channel" : "Create webhook channel", channelFields(item), item.id ? "Save" : "Create", false, async()=>{await api(item.id?`/api/v1/notification-channels/${item.id}`:"/api/v1/notification-channels",{method:item.id?"PUT":"POST",body:JSON.stringify(channelPayload(item))});await hydrate();},
      { help: "channel" },
    );
  } else if (a === "delete-channel") modal("Delete channel",confirmTarget(el, "Channels referenced by a route cannot be deleted."),"Delete",true,async()=>{await api(`/api/v1/notification-channels/${el.dataset.id}`,{method:"DELETE"});await hydrate();});
  else if (a === "create-route" || a === "edit-route") {
    let item = state.liveNotificationRoutes.find((value) => value.id === el.dataset.id) || {};
    modal(item.id ? "Edit notification route" : "Create notification route", routeFields(item), item.id ? "Save" : "Create", false, async()=>{await api(item.id?`/api/v1/notification-routes/${item.id}`:"/api/v1/notification-routes",{method:item.id?"PUT":"POST",body:JSON.stringify(routePayload(item))});await hydrate();},
      { help: "route" },
    );
  } else if (a === "delete-route") modal("Delete route",confirmTarget(el, "New alerts will no longer be sent through this route."),"Delete",true,async()=>{await api(`/api/v1/notification-routes/${el.dataset.id}`,{method:"DELETE"});await hydrate();});
  else if (a === "create-runbook")
    modal(
      "Create runbook",
      runbookFields(),
      "Create runbook",
      false,
      async () => {
        await api("/api/v1/runbooks", {
          method: "POST",
          body: JSON.stringify(runbookPayload()),
        });
        state.page = "runbooks";
        await hydrate();
      },
      { help: "runbook" },
    );
  else if (a === "edit-runbook") {
    let runbook = state.liveRunbooks.find((x) => x.id === el.dataset.runbookId);
    modal("Edit runbook", runbookFields(runbook), "Save", false, async () => {
      await api("/api/v1/runbooks/" + runbook.id, {
        method: "PUT",
        body: JSON.stringify(runbookPayload(runbook)),
      });
      await hydrate();
    });
  } else if (a === "delete-runbook")
    modal(
      "Delete runbook",
      confirmTarget(el, "The runbook definition will be removed. Execution history remains."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/runbooks/" + el.dataset.runbookId, {
          method: "DELETE",
        });
        await hydrate();
      },
    );
  else if (a === "execute-runbook") {
    let options = state.liveAgents
      .map((x) => `<option value="${escapeHTML(x.nodeId)}">${escapeHTML(x.hostname)}</option>`)
      .join("");
    modal(
      "Execute runbook",
      `<div class="form-row"><label>TARGET</label><select id="runbook-target">${options}</select></div><div class="form-row"><label>REASON</label><textarea id="runbook-reason" placeholder="Incident, ticket, or operational reason"></textarea></div><div class="warning-box">Steps execute sequentially. High-risk runbooks require independent approval.</div>`,
      "Start execution",
      false,
      async () => {
        await api("/api/v1/runbooks/" + el.dataset.runbookId + "/execute", {
          method: "POST",
          body: JSON.stringify({
            targetIds: [$("#runbook-target").value],
            reason: $("#runbook-reason").value || "Manual runbook execution",
          }),
        });
        await hydrate();
      },
    );
  } else if (a === "approve-runbook")
    modal(
      "Approve runbook execution",
      `<p>The execution plan and targets were reviewed. Approval will release the first blocked step.</p>`,
      "Approve",
      false,
      async () => {
        await api(
          "/api/v1/runbook-executions/" + el.dataset.executionId + "/approve",
          {
            method: "POST",
          },
        );
        await hydrate();
      },
    );
  else if (a === "view-execution") {
    let execution = state.liveExecutions.find(
      (x) => x.id === el.dataset.executionId,
    );
    if (!execution) return;
    const runbook = state.liveRunbooks.find((r) => r.id === execution.runbookId);
    // The runbook may be gone; the execution recorded its name at run time.
    const runbookLabel =
      runbook?.name ||
      (execution.runbookName
        ? `${execution.runbookName} (deleted)`
        : "Deleted runbook");
    const ops = (execution.operationIds || [])
      .map((id) => state.liveOperations.find((o) => o.id === id))
      .filter(Boolean);
    // One block per step: outcome on the header, payload behind a summary.
    const steps = ops.length
      ? ops
          .map((o) => {
            const payload = prettyJSON(o.result || o.error || "");
            return `<div class="step"><div class="step-head"><span class="mono">${escapeHTML(o.type)}</span><span class="${statusTone(o.status)}"><i class="dot"></i>${escapeHTML(statusText(o.status))}</span><span class="mono muted">${formatWhen(o.updatedAt)}</span>${payload ? `<button class="btn btn-sm" data-copy="${escapeHTML(payload)}" style="margin-left:auto">Copy</button>` : ""}</div>${
              payload
                ? `<details class="step-result"><summary>${escapeHTML(summarizeResult(payload))}</summary><pre class="wrap-any scroll-list">${escapeHTML(payload)}</pre></details>`
                : '<div class="step-result muted">No output recorded</div>'
            }</div>`;
          })
          .join("")
      : '<div class="empty">No step operations recorded</div>';
    modal(
      `Execution · ${escapeHTML(runbookLabel)}`,
      `<div class="spec-grid"><div class="spec"><label>Runbook</label><span>${escapeHTML(runbookLabel)}</span></div><div class="spec"><label>Status</label><span class="${statusTone(execution.status)}">${escapeHTML(statusText(execution.status))}</span></div><div class="spec"><label>Target</label><span class="mono">${escapeHTML(execution.targetIds.join(", "))}</span></div><div class="spec"><label>Requested by</label><span>${escapeHTML(execution.requestedBy)}</span></div></div><div class="form-row"><label>STEPS EXECUTED</label></div>${steps}`,
      "Close",
      false,
      null,
      { wide: true, viewer: true },
    );
  } else if (a === "create-runbook-run" || a === "plan-runbook-run") {
    // One form, two answers: the dry run says what would happen and starts
    // nothing, the request starts it. The hosts offered are the ones an agent
    // is connected on, as the runbook dialog offers them.
    const dry = a === "plan-runbook-run";
    const targets = state.liveAgents.map((agent) => ({ id: agent.nodeId, name: agent.hostname }));
    // A form offering no procedure or no host is indistinguishable from a
    // console that cannot run anything at all.
    if (!state.liveRunbooks.length || !targets.length) {
      toast(
        "Nothing to run",
        state.liveRunbooks.length
          ? "No agent is connected to carry a procedure out on."
          : "No procedure has been written for this console to carry out.",
      );
      return;
    }
    modal(
      dry ? "Dry run" : "Request a run",
      requestRunFields(state.liveRunbooks, targets),
      dry ? "Show the plan" : "Request a run",
      false,
      async () => {
        const chosen = [...$("#run-targets").selectedOptions].map((option) => option.value);
        const basis = $("#run-customer-data-basis")?.value || "";
        const body = JSON.stringify({
          runbookId: $("#run-runbook").value,
          targetIds: chosen,
          ...(dry ? {} : { reason: $("#run-reason").value }),
          // Sent on the dry run too: the dry run is where the rule is read and
          // the answer tried, and a plan that refused a basis the operator had
          // already given would be answering a question nobody asked.
          ...(basis ? { customerDataBasis: basis } : {}),
        });
        if (dry) {
          const plan = await api("/api/v1/runbook-runs/plan", { method: "POST", body });
          modal("What this run would do", runbookRunPlanView(plan), "Close", false, null, {
            wide: true,
            viewer: true,
          });
          // The plan replaced the dialog; the caller must not close it.
          return true;
        }
        const run = await api("/api/v1/runbook-runs", { method: "POST", body });
        await hydrate();
        if (run?.id) openRunbookRun(run.id);
      },
    );
    // The customer-data question belongs to the procedure, not to the dialog:
    // a drill asks it and a service restart does not, so it follows the choice
    // rather than sitting there for everything.
    const runbookSelect = $("#run-runbook");
    if (runbookSelect) {
      runbookSelect.onchange = () => {
        const chosen = state.liveRunbooks.find((item) => item.id === runbookSelect.value);
        $("#run-customer-data").hidden = !procedureStartsADrill(chosen);
      };
    }
  } else if (a === "stop-runbook-run") {
    const id = el.dataset.runId;
    modal("Stop this run", stopRunConfirm(runbookRunOf(id)), "Stop this run", true, async () => {
      await api(`/api/v1/runbook-runs/${encodeURIComponent(id)}/stop`, {
        method: "POST",
        body: JSON.stringify({ reason: $("#run-stop-reason").value }),
      });
      await loadRunbookRun(id).catch(() => {});
      await hydrate();
    });
  } else if (a === "approve-runbook-run") {
    const id = el.dataset.runId;
    modal("Approve this run", approveRunConfirm(runbookRunOf(id)), "Approve this run", false, async () => {
      await api(`/api/v1/runbook-runs/${encodeURIComponent(id)}/approve`, {
        method: "POST",
        body: JSON.stringify({ reason: $("#run-approve-reason").value }),
      });
      await loadRunbookRun(id).catch(() => {});
      await hydrate();
    });
  } else if (a === "observe-runbook-run") {
    // The three ways out of a handover. The dialog is asked again, with the
    // extension on it, when it is the server's clock rather than this one that
    // says the run is out of time.
    const id = el.dataset.runId;
    const choice = el.dataset.choice;
    const ask = (extendable) =>
      modal(
        "Record what you found",
        observeRunConfirm(runbookRunOf(id), choice, extendable),
        OBSERVE_CHOICE_TEXT[choice] || "Record what you found",
        choice !== "continue",
        async () => {
          const answer = await stepRunObservation(
            id,
            $("#run-observation").value,
            choice,
            $("#run-extend-seconds")?.value,
          );
          if (answer.pastDeadline) {
            ask(true);
            // The dialog asking for the extension replaced this one; the
            // caller must not close it.
            return true;
          }
          await loadRunbookRun(id).catch(() => {});
          await hydrate();
        },
      );
    ask(choice !== "stop" && runPastDeadline(runbookRunOf(id)));
  } else if (a === "export-runbook-run") {
    try {
      await downloadExport(
        `/api/v1/runbook-runs/${encodeURIComponent(el.dataset.runId)}/timeline?format=${
          el.dataset.format === "csv" ? "csv" : "json"
        }`,
      );
    } catch (error) {
      toast("Download failed", error.message);
    }
  } else if (a === "export-runbook-record") {
    try {
      await downloadExport(
        `/api/v1/runbook-runs/${encodeURIComponent(el.dataset.runId)}/record?format=${
          el.dataset.format === "csv" ? "csv" : "json"
        }`,
      );
    } catch (error) {
      toast("Download failed", error.message);
    }
  } else if (a === "recover-service") {
    // A read, and only a read: the proposal says what is wrong, which procedure
    // fits and what it would do. Nothing reaches the host until somebody asks
    // for the recovery from the dialog this opens.
    let proposal;
    try {
      proposal = await api(
        `/api/v1/resources/${encodeURIComponent(el.dataset.resourceId)}/service-recovery?service=${encodeURIComponent(
          el.dataset.serviceName || "",
        )}`,
      );
    } catch (error) {
      toast("Recovery proposal failed", error.message);
      return;
    }
    // Held so the copy sends the steps the person read rather than asking the
    // server for them again, which could answer with a different procedure.
    state.serviceRecovery = proposal;
    modal(
      "Recover this service",
      serviceRecoveryDialog(proposal, {
        plan: can("runbook-runs", "read"),
        request: can("runbook-runs", "create"),
        copy: can("runbooks", "create"),
      }),
      "Close",
      false,
      null,
      { wide: true, viewer: true },
    );
  } else if (a === "plan-service-recovery") {
    let plan;
    try {
      plan = await api("/api/v1/runbook-runs/plan", {
        method: "POST",
        body: JSON.stringify(recoveryRunRequest(el)),
      });
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    modal("What this run would do", runbookRunPlanView(plan), "Close", false, null, {
      wide: true,
      viewer: true,
    });
  } else if (a === "request-service-recovery") {
    // The reason is the record of why a host was touched, so it is asked for
    // here rather than taken as empty.
    const reason = ($("#recovery-reason")?.value || "").trim();
    if (!reason) {
      toast(
        "Say why this recovery is needed",
        "A recovery is a written procedure and a reason. Say why before asking for one.",
      );
      return;
    }
    let run;
    try {
      run = await api("/api/v1/runbook-runs", {
        method: "POST",
        body: JSON.stringify({ ...recoveryRunRequest(el), reason }),
      });
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    closeModal();
    await hydrate();
    if (run?.id) openRunbookRun(run.id);
  } else if (a === "copy-service-procedure") {
    // The built-in is never stored, so a copy is an ordinary runbook with the
    // steps the proposal showed. Risk follows the steps exactly as the server's
    // own built-ins do, because the validator refuses a restart at any lower
    // risk and the two must not be able to disagree.
    const procedure = state.serviceRecovery?.procedure;
    if (!procedure) {
      toast("Nothing to copy", "No procedure was offered for this service, so there is nothing to copy.");
      return;
    }
    try {
      await api("/api/v1/runbooks", {
        method: "POST",
        body: JSON.stringify(serviceProcedureCopy(procedure, el.dataset.serviceName || "")),
      });
    } catch (error) {
      toast("Request failed", error.message);
      return;
    }
    closeModal();
    await hydrate();
    toast("Procedure copied", "The steps were copied into a procedure you can edit. Nothing was started.");
  } else if (a === "create-terminal-session") {
    // A dialog that offers no target because a background refresh has not
    // landed yet is indistinguishable from having no agents at all.
    let agents = state.liveAgents;
    if (!agents.length) {
      try {
        agents = (await api("/api/v1/agents")).items || [];
        state.liveAgents = agents;
      } catch {}
    }
    if (!agents.length) {
      toast("No target available", "No agent is connected to open a session on");
      return;
    }
    let options = agents
      .map((x) => `<option value="${escapeHTML(x.nodeId)}">${escapeHTML(x.hostname)}</option>`)
      .join("");
    modal(
      "Request terminal session",
      `<div class="form-row"><label>TARGET</label><select id="terminal-target">${options}</select></div><div class="form-row"><label>ACCESS REASON</label><textarea id="terminal-reason" placeholder="Incident, ticket, or operational reason"></textarea></div><div class="warning-box">Independent approval required. Session input and output will be audited.</div>`,
      "Request session",
      false,
      async () => {
        const created = await api("/api/v1/terminal-sessions", {
          method: "POST",
          body: JSON.stringify({
            targetId: $("#terminal-target").value,
            reason: $("#terminal-reason").value,
          }),
        });
        // The session just asked for is the one the operator wants to be on,
        // whatever else is already open.
        if (created?.id) state.activeTerminalTab = created.id;
        state.terminalDock = "open";
        await hydrate();
      },
      { help: "terminal" },
    );
  } else if (a === "approve-terminal")
    modal(
      "Approve terminal session",
      `<p>Approval will activate this audited terminal session. The requester and approver are recorded separately.</p>`,
      "Approve",
      false,
      async () => {
        state.activeTerminalTab = el.dataset.sessionId;
        state.terminalDock = "open";
        await api(
          "/api/v1/terminal-sessions/" + el.dataset.sessionId + "/approve",
          {
            method: "POST",
          },
        );
        await hydrate();
      },
    );
  else if (a === "close-terminal")
    modal(
      "Close terminal session",
      `<p>The active session will be closed and retained in the audit trail.</p>`,
      "Close session",
      true,
      async () => {
        await api(
          "/api/v1/terminal-sessions/" + el.dataset.sessionId + "/close",
          { method: "POST" },
        );
        await hydrate();
      },
    );
  else if (a === "view-terminal-recording") {
    const sessionId = el.dataset.sessionId;
    const session = state.liveTerminals.find((x) => x.id === sessionId);
    let recording = await api(
      `/api/v1/terminal-sessions/${sessionId}/recording`,
    );
    let url = URL.createObjectURL(
      new Blob([JSON.stringify(recording, null, 2)], {
        type: "application/json",
      }),
    );
    const events = recording.events || [];
    // Replay: output goes through the same emulator the live session uses, so
    // a redraw reads as what the operator saw rather than as the escape codes
    // that produced it. Control events are dividers and echoed input is
    // dropped. The recording carries no pty width, so a run is replayed at a
    // width wide enough for most output.
    let replaySize = { cols: 100, rows: 24 };
    let blocks = [];
    let run = null;
    const flushRun = () => {
      if (!run) return;
      blocks.push(renderTerminal(run, escapeHTML));
      run = null;
    };
    for (let i = 0; i < events.length; i++) {
      const event = events[i];
      const data = `${event.data || ""}`;
      if (event.direction === "control") {
        flushRun();
        const size = /^screen (\d+)x(\d+)$/.exec(stripAnsi(data).trim());
        if (size) {
          // Not a divider but the geometry the rest was drawn at.
          replaySize = { cols: Number(size[1]), rows: Number(size[2]) };
          continue;
        }
        blocks.push(
          `<div class="term-line"><span class="rec-mark">── ${escapeHTML(stripAnsi(data).trim())} · ${formatTime(event.timestamp)} ──</span></div>`,
        );
        continue;
      }
      if (event.direction === "output") {
        if (!run) {
          run = createTerminal(replaySize.cols, replaySize.rows);
          run.cursorVisible = false;
        }
        run.write(data);
        continue;
      }
      // Input the shell echoed back is already in the output; showing it twice
      // would read as the operator typing everything twice.
      const next = events[i + 1];
      if (
        next?.direction === "output" &&
        stripAnsi(next.data || "").trim() === stripAnsi(data).trim()
      )
        continue;
      flushRun();
      const label = event.direction === "blocked" ? "rec-mark" : "rec-input";
      blocks.push(
        `<div class="term-line"><span class="${label}">${escapeHTML(stripAnsi(data))}</span></div>`,
      );
    }
    flushRun();
    const screen = blocks.join("");
    modal(
      "Masked terminal recording",
      `<div class="terminal"><div class="terminal-head"><span class="term-dots"><i></i><i></i><i></i></span>${escapeHTML(session?.targetId || sessionId)} — replay<span style="margin-left:auto" class="term-dim">${events.length} events · ${escapeHTML(recording.bytes)} bytes${recording.truncated ? " · truncated" : ""}</span></div><div class="term-body"><pre class="terminal-screen rec-screen" data-i18n-skip>${screen || '<span class="rec-mark">Nothing was recorded for this session</span>'}</pre></div></div><div class="term-dim" style="margin:10px 0">Expires ${formatDateTime(recording.expiresAt)}</div><a class="btn" href="${url}" download="terminal-${escapeHTML(recording.sessionId)}.json">Download JSON</a>`,
      "Close",
      false,
      async () => URL.revokeObjectURL(url),
      { wide: true, viewer: true },
    );
  } else if (a === "delete-terminal-recording")
    modal(
      "Delete terminal recording",
      `<p>This permanently deletes the masked input and output recording.</p>`,
      "Delete recording",
      true,
      async () => {
        await api(`/api/v1/terminal-sessions/${el.dataset.sessionId}/recording`, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "auto-group") {
    let keys = [
      ...new Set(
        state.liveResources.flatMap((r) => Object.keys(r.tags || {})),
      ),
    ]
      .filter((k) => k !== "source")
      .sort();
    if (!keys.length) {
      toast("No labels", "No resource labels are available to group by.");
      return;
    }
    modal(
      "Auto-group by label",
      `<p>Create a dynamic group for each distinct value of a label. Matching resources — including nodes added later — are grouped automatically.</p><div class="form-row"><label>LABEL</label><select id="autogroup-key">${keys.map((k) => `<option value="${escapeHTML(k)}">${escapeHTML(k)}</option>`).join("")}</select></div>`,
      "Create groups",
      false,
      async () => {
        let key = $("#autogroup-key").value;
        let values = [
          ...new Set(
            state.liveResources.map((r) => (r.tags || {})[key]).filter(Boolean),
          ),
        ];
        let existing = new Set(state.liveGroups.map((g) => g.path));
        let created = 0;
        for (const value of values) {
          let path = `labels/${key}/${value}`;
          if (existing.has(path)) continue;
          await api("/api/v1/groups", {
            method: "POST",
            body: JSON.stringify({
              name: value,
              type: "label",
              path,
              mode: "dynamic",
              selector: { [key]: value },
            }),
          });
          created++;
        }
        await hydrate();
        toast(
          "Auto-grouping complete",
          `${created} dynamic group${created === 1 ? "" : "s"} created for label "${key}".`,
        );
      },
    );
  } else if (a === "create-group") {
    let parents = state.liveGroups
      .map((g) => `<option value="${escapeHTML(g.id)}">${escapeHTML(g.name)}</option>`)
      .join("");
    modal(
      "Create node group",
      `<div class="form-row"><label>GROUP NAME</label><input id="group-name" placeholder="e.g. Rack-08"></div><div class="form-row"><label>GROUP TYPE</label><select id="group-type"><option value="rack">Physical rack</option><option value="service">Service</option><option value="cluster">Cluster</option><option value="environment">Environment</option></select></div><div class="form-row"><label>PARENT</label><select id="group-parent"><option value="">No parent</option>${parents}</select></div><div class="form-row"><label>PATH</label><input id="group-path" placeholder="production/dc-1/rack-08"></div><div class="form-row"><label>MEMBERSHIP MODE</label><select id="group-mode"><option value="static">Static</option><option value="dynamic">Dynamic</option></select></div>${tagSelectorField("group-selector", {}, "DYNAMIC SELECTOR", "Resources carrying every tag join this group automatically.")}`,
      "Create group",
      false,
      async () => {
        let tags = keyValues($("#group-selector").value);
        await api("/api/v1/groups", {
          method: "POST",
          body: JSON.stringify({
            name: $("#group-name").value,
            type: $("#group-type").value,
            parentId: $("#group-parent").value,
            path: $("#group-path").value,
            mode: $("#group-mode").value,
            selector: tags,
          }),
        });
        state.page = "groups";
        await hydrate();
      },
      { help: "group" },
    );
  } else if (a === "edit-group") {
    let group = state.liveGroups.find((g) => g.id === el.dataset.groupId),
      parents = state.liveGroups
        .filter((g) => g.id !== group.id)
        .map(
          (g) =>
            `<option value="${escapeHTML(g.id)}" ${g.id === group.parentId ? "selected" : ""}>${escapeHTML(g.name)}</option>`,
        )
        .join(""),
      selector = Object.entries(group.selector || {})
        .map(([k, v]) => `${k}=${v}`)
        .join(",");
    modal(
      "Edit node group",
      `<div class="form-row"><label>GROUP NAME</label><input id="group-name" value="${escapeHTML(group.name)}"></div>${selectField("group-type", "GROUP TYPE", ["rack", "service", "cluster", "zone", "label"], group.type, { custom: true, skipI18n: true })}<div class="form-row"><label>PARENT</label><select id="group-parent"><option value="">No parent</option>${parents}</select></div><div class="form-row"><label>PATH</label><input id="group-path" value="${escapeHTML(group.path) || ""}"></div><div class="form-row"><label>MEMBERSHIP MODE</label><select id="group-mode"><option value="static" ${group.mode !== "dynamic" ? "selected" : ""}>Static</option><option value="dynamic" ${group.mode === "dynamic" ? "selected" : ""}>Dynamic</option></select></div>${tagSelectorField("group-selector", group.selector || {}, "DYNAMIC SELECTOR")}`,
      "Save changes",
      false,
      async () => {
        let tags = keyValues($("#group-selector").value);
        await api("/api/v1/groups/" + group.id, {
          method: "PUT",
          body: JSON.stringify({
            ...group,
            name: $("#group-name").value,
            type: $("#group-type").value,
            parentId: $("#group-parent").value,
            path: $("#group-path").value,
            mode: $("#group-mode").value,
            selector: tags,
          }),
        });
        await hydrate();
      },
      { help: "group" },
    );
  } else if (a === "manage-members") {
    let group = state.liveGroups.find((g) => g.id === el.dataset.groupId),
      existing = state.liveMemberships.filter((m) => m.groupId === group.id),
      existingIDs = new Set(existing.map((m) => m.resourceId));
    let current = existing
      .map((m) => {
        let resource = findResource(m.resourceId);
        return `<div class="relation-node"><span class="resource-icon">${escapeHTML(String(resource?.type || "rs").slice(0, 2).toUpperCase())}</span><div><b>${escapeHTML(resource?.name || m.resourceId)}</b><div class="muted mono" data-i18n-skip>${escapeHTML(resource ? `${t(TYPE_LABELS[resource.type] || resource.type)} · ${resourceIdentity(resource)}` : m.resourceId)}</div></div>${m.id.startsWith("dynamic-") ? '<span class="scope-badge">dynamic</span>' : `<button class="btn btn-sm btn-danger" data-remove-membership="${escapeHTML(m.id)}">Remove</button>`}</div>`;
      })
      .join("");
    let pool = state.liveResources.filter((r) => !existingIDs.has(r.id));
    modal(
      `Manage members · ${escapeHTML(group.name)}`,
      `${
        group.mode === "dynamic"
          ? `<div class="warning-box">Dynamic membership: ${Object.entries(
              group.selector || {},
            )
              .map(([k, v]) => `${escapeHTML(k)}=${escapeHTML(v)}`)
              .join(", ")}</div>`
          : ""
      }<div class="form-row"><label>CURRENT MEMBERS</label>${current || '<div class="muted">No members</div>'}</div>${group.mode !== "dynamic" ? `<div class="form-row"><label>ADD RESOURCES</label>${checkPicker("members", resourcePickItems(pool), RESOURCE_KINDS, { empty: "All resources assigned" })}</div>` : ""}`,
      "Save",
      false,
      async () => {
        for (let resourceId of pickerValues("members"))
          await api("/api/v1/memberships", {
            method: "POST",
            body: JSON.stringify({ groupId: group.id, resourceId }),
          });
        await hydrate();
      },
    );
  } else if (a === "delete-group")
    modal(
      "Delete node group",
      confirmTarget(el, "The group will be removed. Member resources remain available."),
      "Delete",
      true,
      async () => {
        await api("/api/v1/groups/" + el.dataset.groupId, { method: "DELETE" });
        await hydrate();
      },
    );
  else if (a === "terminal-dock-toggle") {
    state.terminalDock =
      state.terminalDock === "collapsed" ? "open" : "collapsed";
    render();
  } else if (a === "terminal-dock-size") {
    state.terminalDock = state.terminalDock === "max" ? "open" : "max";
    render();
  } else if (a === "show-terminal-dock") {
    if (state.terminalDock === "collapsed") state.terminalDock = "open";
    render();
  } else if (a === "connect-terminal")
    modal(
      "Request secure terminal session",
      `<div class="form-row"><label>TARGET NODE</label><input value="${escapeHTML(state.selectedResourceId) || ""}" disabled></div><div class="form-row"><label>ACCESS REASON</label><textarea id="resource-terminal-reason" placeholder="Incident, ticket, or operational reason"></textarea></div><div class="warning-box">Independent approval is required before commands can run.</div>`,
      "Request",
      false,
      async () => {
        const created = await api("/api/v1/terminal-sessions", {
          method: "POST",
          body: JSON.stringify({
            targetId: state.selectedResourceId,
            reason: $("#resource-terminal-reason").value,
          }),
        });
        // The resource page stays put: the shell answers a question about
        // what is on screen, so the question stays on screen.
        if (created?.id) state.activeTerminalTab = created.id;
        state.terminalDock = "open";
        await hydrate();
      },
    );
  else if (a === "clear-resource-picks") {
    state.resourcesPicked = [];
    render();
  } else if (a === "pick-all-resources") {
    const { items } = await apiCollection("/api/v1/resources?" + resourceFilterParams().toString());
    state.resourcesPicked = items.map((r) => r.id);
    render();
  } else if (a === "bulk-set-tag")
    modal(
      "Set tag",
      `<div class="form-row"><label>KEY</label><input id="bulk-tag-key" placeholder="env"></div><div class="form-row"><label>VALUE</label><input id="bulk-tag-value" placeholder="prod"></div><div class="warning-box">${escapeHTML(`Applies to ${state.resourcesPicked.length} resources. A key the agent reports as a label is set again on its next heartbeat.`)}</div>`,
      "Set tag",
      false,
      async () => {
        const key = $("#bulk-tag-key").value.trim();
        await bulkResources({ setTags: { [key]: $("#bulk-tag-value").value.trim() } });
      },
    );
  else if (a === "bulk-remove-tag") {
    const keys = [...new Set(state.liveResources.filter((r) => state.resourcesPicked.includes(r.id)).flatMap((r) => Object.keys(r.tags || {})))].sort();
    modal(
      "Remove tag",
      `<div class="form-row"><label>KEY</label><select id="bulk-tag-remove">${keys.map((k) => `<option value="${escapeHTML(k)}">${escapeHTML(k)}</option>`).join("")}</select></div>${keys.length ? "" : '<div class="empty">The selected resources carry no tags</div>'}`,
      "Remove tag",
      true,
      async () => {
        const key = $("#bulk-tag-remove")?.value;
        if (key) await bulkResources({ removeTags: [key] });
      },
    );
  } else if (a === "bulk-add-group") {
    const groups = state.liveGroups.filter((g) => g.mode !== "dynamic");
    modal(
      "Add to group",
      `<div class="form-row"><label>GROUP</label><select id="bulk-group">${groups.map((g) => `<option value="${escapeHTML(g.id)}">${escapeHTML(g.path || g.name)}</option>`).join("")}</select></div>${groups.length ? "" : '<div class="empty">No static groups; dynamic groups follow their selector</div>'}`,
      "Add",
      false,
      async () => {
        const group = $("#bulk-group")?.value;
        if (group) await bulkResources({ addToGroupId: group });
      },
    );
  } else if (a === "bulk-delete-resources") {
    const byId = new Map(state.liveResources.map((r) => [r.id, r]));
    const manual = state.resourcesPicked.filter((id) => byId.has(id) && !byId.get(id).agentId);
    const owned = state.resourcesPicked.length - manual.length;
    modal(
      "Delete resources",
      `<p>${escapeHTML(`Deletes ${manual.length} manually added resources.`)}</p>${owned ? `<div class="warning-box">${escapeHTML(`${owned} agent-discovered resources are skipped; remove their agent instead.`)}</div>` : ""}`,
      "Delete",
      true,
      async () => {
        const { done, failed } = await settleEach(manual, (id) =>
          api("/api/v1/resources/" + encodeURIComponent(id), { method: "DELETE" }),
        );
        state.resourcesPicked = state.resourcesPicked.filter((id) => !done.includes(id));
        await hydrate();
        await loadResources(state.query, true);
        toast("Resources deleted", bulkOutcome(done.length, failed));
      },
    );
  } else if (a === "remove-picked-agents") {
    const ids = state.agentsPicked.filter((id) => state.liveAgents.some((x) => x.id === id && x.status === "offline"));
    modal(
      "Remove agent records",
      `<p>${escapeHTML(`Removes ${ids.length} offline agent records with their resources and metrics. A host that comes back has to enrol again.`)}</p>`,
      "Remove",
      true,
      async () => {
        const { done, failed } = await settleEach(ids, (id) =>
          api("/api/v1/agents/" + encodeURIComponent(id), { method: "DELETE" }),
        );
        state.agentsPicked = state.agentsPicked.filter((id) => !done.includes(id));
        await hydrate();
        toast("Agent records removed", bulkOutcome(done.length, failed));
      },
    );
  } else if (a === "export-rule-changes") {
    modal(
      "Export rule changes",
      `${exportPeriodFields()}<div class="warning-box">Every change to an alert rule during the period, one row per changed field: when, who, the value before and after, and the reason. Times are to the second in your time zone.</div>`,
      "Download",
      false,
      () => downloadExport(`/api/v1/alert-rule-changes?${exportPeriodQuery()}`),
    );
  } else if (a === "export-alerts" || a === "export-outages") {
    const outages = a === "export-outages";
    modal(
      outages ? "Export agent outages" : "Export alert history",
      `${exportPeriodFields()}<div class="warning-box">${
        outages
          ? "Each time an agent stopped reporting, with when it came back and for how long. Deleted alerts are included."
          : "Every alert open during the period, with deleted alerts included and marked. Times are to the minute in your time zone."
      }</div>`,
      "Download",
      false,
      () => downloadExport(`${outages ? "/api/v1/agents/outages" : "/api/v1/alerts/export"}?${exportPeriodQuery()}`),
    );
  } else if (a === "export-coverage") {
    modal(
      "Export agent coverage",
      `<div class="form-row"><label>EXPECTED HOSTS</label><textarea id="export-expected" rows="8" placeholder="hv-01&#10;hv-02&#10;nfs-01">${escapeHTML(rememberedExpectedHosts())}</textarea><div class="field-hint">One hostname per line, or separated by commas. An expected host with no agent is listed as missing. Leave empty to list agents only.</div></div>${exportFormatField()}`,
      "Download",
      false,
      () => {
        const expected = $("#export-expected").value.trim();
        rememberExpectedHosts(expected);
        const query = new URLSearchParams({ format: $("#export-format").value, tz: browserTimeZone() });
        if (expected) query.set("expected", expected);
        return downloadExport(`/api/v1/agents/coverage?${query}`);
      },
    );
  } else if (a === "export-alert-config") {
    const secrets = can("alert-rules", "read-secrets");
    modal(
      "Export alert config",
      `<p>Rules, silences, inhibitions, notification channels and routes, in one file that Import config reads back.</p><div class="form-row"><label class="check-row"><input type="checkbox" id="export-secrets" ${secrets ? "" : "disabled"}> Include channel secrets</label><div class="field-hint">Webhook URLs and header values are credentials. Masked, the file cannot recreate a channel on a new install.${secrets ? "" : " <span>Only an administrator can include them.</span>"}</div></div>`,
      "Download",
      false,
      () => downloadExport(`/api/v1/alert-config/export${$("#export-secrets").checked ? "?secrets=include" : ""}`),
    );
  } else if (a === "import-alert-config") {
    // The file and plan last checked; an apply sends both back.
    let checked = null;
    modal(
      "Import alert config",
      `<div class="form-row"><label>ALERT CONFIG FILE</label><input id="import-file" type="file" accept=".json,application/json"></div><div class="warning-box">Items whose id exists are replaced and new ids are created. Nothing missing from the file is changed or deleted. The whole file is checked before anything is written.</div><div id="import-result"></div>`,
      "Check file",
      false,
      async () => {
        let text = checked?.text;
        if (!text) {
          const file = $("#import-file").files[0];
          if (!file) throw new Error("Choose a file exported from KloudView.");
          text = await file.text();
        }
        let step;
        try {
          step = await stepAlertImport(text, checked?.plan);
        } catch (error) {
          checked = null;
          $("[data-confirm]").textContent = t("Check file");
          setHTML(
            $("#import-result"),
            `<div class="warning-box"><b>${escapeHTML(error.message)}</b><ul>${(error.problems || []).map((problem) => `<li>${escapeHTML(problem)}</li>`).join("")}</ul></div>`,
          );
          return true;
        }
        if (step.applied) {
          await hydrate();
          closeModal();
          toast("Import complete", "The alert config in the file is now in use.");
          return true;
        }
        checked = { text, plan: step.preview.plan };
        setHTML($("#import-result"), alertImportPreview(step.preview, step.changed));
        $("[data-confirm]").textContent = t("Import");
        return true;
      },
    );
    // A different file has not been checked.
    $("#import-file").onchange = () => {
      checked = null;
      $("[data-confirm]").textContent = t("Check file");
      setHTML($("#import-result"), "");
    };
  } else if (a === "generate-judgement-sheet") {
    modal(
      "Generate judgement sheet",
      // The newest day on the list is the last inspection period to have ended,
      // in the site's zone rather than this browser's. Today's date is refused
      // until the site's 09:00 has come, so it is the wrong thing to offer.
      `<div class="form-row"><label>INSPECTION DAY</label><input id="judgement-date" type="date" value="${escapeHTML(
        state.liveJudgementSheets?.[0]?.date || localDateTime(new Date()).slice(0, 10),
      )}"><div class="field-hint">The period runs from 09:00 the day before to 09:00 on the day chosen. A day whose period has not ended yet is refused, and a day already confirmed is never rewritten.</div></div>`,
      "Generate",
      false,
      async () => {
        const result = await api("/api/v1/judgement-sheets", {
          method: "POST",
          body: JSON.stringify({ date: $("#judgement-date").value }),
        });
        await loadJudgementSheets();
        // The day just judged may be the one open; show what came back.
        if (result?.sheet?.date && result.sheet.date === state.judgementSheetDate)
          state.judgementSheet = { ...state.judgementSheet, ...result };
        render();
      },
    );
  } else if (a === "confirm-judgement-sheet") {
    const date = state.judgementSheetDate;
    // The version on screen, taken when the dialog opens. A day judged again
    // between here and the write is a day this reader has not read.
    const generatedAt = state.judgementSheet?.sheet?.generatedAt;
    modal(
      "Confirm judgement sheet",
      `<div class="form-row"><label>NOTE</label><textarea id="judgement-note" maxlength="1000" placeholder="What was checked, and what was done about it"></textarea><div class="field-hint">A confirmed day is the signed record of that day: it cannot be confirmed or generated again.</div></div>`,
      "Confirm",
      false,
      async () => {
        const step = await stepJudgementConfirm(date, generatedAt, $("#judgement-note").value);
        if (state.judgementSheetDate === date && step.confirmed)
          state.judgementSheet = { ...state.judgementSheet, ...step.confirmed };
        await loadJudgementSheets();
        if (step.changed) {
          // The day on screen is now the day as it was judged again. It is
          // behind the dialog, so the dialog goes and the reader reads it.
          closeModal();
          toast(
            "The sheet changed",
            "This day was judged again while it was open. The sheet has been read again; read it and confirm.",
          );
        }
        render();
        return step.changed === true;
      },
    );
  } else if (a === "generate-dr-sheet") {
    modal(
      "Generate DR sheet",
      `<div class="form-row"><label>SNAPSHOT DAY</label><input id="dr-sheet-date" type="date" value="${escapeHTML(
        state.liveDrSheets?.[0]?.date || localDateTime(new Date()).slice(0, 10),
      )}"><div class="field-hint">A day already confirmed is never rewritten.</div></div>`,
      "Generate",
      false,
      async () => {
        const result = await api("/api/v1/dr-sheets", {
          method: "POST",
          body: JSON.stringify({ date: $("#dr-sheet-date").value }),
        });
        await loadDrSheets();
        // The day just taken may be the one open; show what came back.
        if (result?.sheet?.date && result.sheet.date === state.drSheetDate)
          state.drSheet = { ...state.drSheet, ...result };
        render();
      },
    );
  } else if (a === "confirm-dr-sheet") {
    const date = state.drSheetDate;
    // The snapshot on screen, taken when the dialog opens. A day taken again
    // between here and the write is a day this reader has not read.
    const generatedAt = state.drSheet?.sheet?.generatedAt;
    modal(
      "Confirm DR sheet",
      `<div class="form-row"><label>NOTE</label><textarea id="dr-sheet-note" maxlength="1000" placeholder="What was checked, and what was done about it"></textarea><div class="field-hint">A confirmed day is the signed record of that day: it cannot be confirmed or generated again.</div></div>`,
      "Confirm",
      false,
      async () => {
        const step = await stepDrSheetConfirm(date, generatedAt, $("#dr-sheet-note").value);
        if (state.drSheetDate === date && step.confirmed)
          state.drSheet = { ...state.drSheet, ...step.confirmed };
        await loadDrSheets();
        if (step.changed) {
          closeModal();
          toast(
            "The DR sheet changed",
            "This day was taken again while it was open. The sheet has been read again; read it and confirm.",
          );
        }
        render();
        return step.changed === true;
      },
    );
  } else if (a === "read-dr-report") {
    openDrReport({ ...state.drReport, from: $("#dr-report-from").value, to: $("#dr-report-to").value });
  } else if (a === "export-dr-report") {
    try {
      await downloadDrReport(state.drReport, el.dataset.lang);
    } catch (error) {
      toast("Download failed", error.message);
    }
  } else if (a === "export-dr-sheet") {
    try {
      await downloadExport(`/api/v1/dr-sheets/${encodeURIComponent(state.drSheetDate)}?format=csv`);
    } catch (error) {
      toast("Download failed", error.message);
    }
  } else if (a === "export-judgement-sheet") {
    try {
      await downloadExport(
        `/api/v1/judgement-sheets/${encodeURIComponent(state.judgementSheetDate)}?format=csv`,
      );
    } catch (error) {
      toast("Download failed", error.message);
    }
  } else if (a === "export") {
    let auditExport = state.page === "audit",
      columns = auditExport
        ? ["timestamp", "actor", "action", "target", "result", "sourceIp"]
        : ["id", "name", "type", "health", "agentId"],
      rows = auditExport ? state.liveAudit : await everyResource(),
      // A cell a spreadsheet would run as a formula is prefixed to stay text.
      quote = (value) => {
        const text = String(value ?? "");
        const inert = /^[=+\-@\t\r]/.test(text) ? `'${text}` : text;
        return `"${inert.replaceAll('"', '""')}"`;
      },
      csv = [columns.join(",")]
        .concat(
          rows.map((row) =>
            columns.map((column) => quote(row[column])).join(","),
          ),
        )
        .join("\n"),
      link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([csv], { type: "text/csv" }));
    link.download = `kloudview-${auditExport ? "audit" : "resources"}-${new Date().toISOString().slice(0, 10)}.csv`;
    link.click();
    URL.revokeObjectURL(link.href);
    toast("Export complete", `${rows.length} ${auditExport ? "audit events" : "resources"} exported.`);
  } else if (a === "view-operation") {
    let operation = state.liveOperations.find(
      (item) => item.id === el.dataset.operationId,
    );
    modal(
      `Operation · ${escapeHTML(operation.id)}`,
      `<div class="spec-grid"><div class="spec"><label>Type</label><span>${escapeHTML(operation.type)}</span></div><div class="spec"><label>Status</label><span>${escapeHTML(operation.status)}</span></div><div class="spec"><label>Target</label><span class="mono">${escapeHTML(operation.targetIds.join(", "))}</span></div><div class="spec"><label>Requested by</label><span>${escapeHTML(operation.requestedBy)}</span></div><div class="spec"><label>Attempts</label><span>${escapeHTML(operation.attempts) || 0}</span></div><div class="spec"><label>Updated</label><span>${formatDateTime(operation.updatedAt)}</span></div></div><div class="form-row"><label>REASON</label><div>${escapeHTML(operation.reason)}</div></div>${operation.result ? `<div class="form-row"><label>RESULT</label><pre class="term-output">${escapeHTML(operation.result)}</pre></div>` : ""}${operation.error ? `<div class="warning-box">${escapeHTML(operation.error)}</div>` : ""}`,
      "Close",
    );
  } else if (a === "approve-operation") {
    let operation = state.liveOperations.find(
      (item) => item.id === el.dataset.operationId,
    );
    modal(
      "Approve high-risk operation",
      `<div class="warning-box">Approval authorizes ${escapeHTML(operation.type)} on ${escapeHTML(operation.targetIds.join(", "))}. The requester cannot approve their own operation.</div><div class="form-row"><label>REQUESTED BY</label><div>${escapeHTML(operation.requestedBy)}</div></div><div class="form-row"><label>REASON</label><div>${escapeHTML(operation.reason)}</div></div>`,
      "Approve operation",
      false,
      async () => {
        await api(`/api/v1/operations/${encodeURIComponent(operation.id)}/approve`, {
          method: "POST",
        });
        await hydrate();
      },
    );
  }
  else if (a === "notifications") {
    // A bell is expected to list what is pending, not flash a count that is
    // gone in three seconds and cannot be clicked through to anything.
    const active = state.liveAlerts.filter(
      (alert) => alert.status !== "resolved" && alert.status !== "silenced",
    );
    const rows = active
      .slice(0, 12)
      .map(
        (alert) =>
          `<div class="relation-node" data-live-resource="${escapeHTML(alert.resourceId || "")}"><span class="resource-icon">AL</span><div>${escapeHTML(alert.name)}<div class="muted">${escapeHTML(alert.resourceId || "")} · ${formatWhen(alert.updatedAt)}</div></div><span class="status-pill ${alert.severity === "critical" ? "critical" : "warn"}" style="margin-left:auto">${escapeHTML(alert.severity)}</span></div>`,
      )
      .join("");
    modal(
      "Notifications",
      `<div class="card-body scroll-list">${rows || `<div class="empty">No active alert in ${escapeHTML(state.scopePath)}</div>`}</div>${active.length > 12 ? `<div class="list-foot muted">Showing 12 of ${active.length}</div>` : ""}`,
      "View all alerts",
      false,
      () => {
        navTo(() => {
          state.page = "alerts";
          state.alertFilter = "all";
        });
      },
      // Nothing here is being edited, so there is nothing to cancel.
      { viewer: true },
    );
  }
  // Unrecognized action: no-op.
}

// One button that asks the server for something. An identity without the grant
// gets a button that says so rather than one that fails at the server: the
// grant is the same one the server checks, read from policy.js.
function bindAction(b) {
  const permission = actionPermissions[b.dataset.action];
  if (permission && !can(...permission)) {
    b.disabled = true;
    b.title = `${state.subject}: permission denied`;
    b.onclick = (e) => {
      e.stopPropagation();
      toast(
        "Permission denied",
        `${permission[0]}:${permission[1]} is not assigned to this identity.`,
      );
    };
    return;
  }
  b.onclick = (e) => {
    e.stopPropagation();
    // One press, one request, as in a dialog's confirm.
    if (b.dataset.busy) return;
    b.dataset.busy = "1";
    Promise.resolve(action(b.dataset.action, b)).finally(() => {
      delete b.dataset.busy;
    });
  };
}

// A dialog is drawn after bind() has already walked the page, so a dialog that
// offers an action of its own has to wire its own buttons, exactly as
// bindCopyButtons wires its copy buttons. Called again whenever a dialog
// redraws part of itself.
function bindDialogActions() {
  for (const b of $("#modal-root")?.querySelectorAll("[data-action]") || []) bindAction(b);
}

function bind() {
  fitScrollLists();
  // A table whose last column holds row controls pins that column, so the
  // controls stay reachable once the table outgrows the viewport. Detected from
  // the markup rather than the header text, which is translated.
  document.querySelectorAll(".content .table").forEach((table) => {
    // A column can be an actions column while every row's control is currently
    // conditioned away, so the header can also declare it.
    const lastCell = table.querySelector("tbody tr td:last-child");
    const declared = !!table.querySelector("thead th:last-child.col-actions");
    table.classList.toggle(
      "sticky-actions",
      declared || !!lastCell?.querySelector("button"),
    );
  });
  // Tooltips without the native title delay: a heatmap cell, and a mark on a
  // trend. Both say a thing the operator is hovering to find out, and a second
  // of nothing reads as the hover having missed.
  let heatTip = $("#heat-tip");
  const showTip = (text, event) => {
    if (!heatTip || !text) return;
    heatTip.textContent = text;
    heatTip.style.display = "block";
    heatTip.style.left =
      Math.min(event.clientX + 12, window.innerWidth - 220) + "px";
    heatTip.style.top = event.clientY + 14 + "px";
  };
  const hideTip = () => {
    if (heatTip) heatTip.style.display = "none";
  };
  document.querySelectorAll(".heat-cells").forEach((grid) => {
    grid.onmousemove = (e) => {
      let cell = e.target.closest(".heat-cell");
      if (cell && cell.dataset.tip) showTip(cell.dataset.tip, e);
      else hideTip();
    };
    grid.onmouseleave = hideTip;
  });
  // Bound per mark rather than per plot: the layer is click-through so the
  // chart underneath stays readable, and an element the pointer cannot hit
  // is never told the pointer left it.
  document.querySelectorAll(".net-stack i[data-tip]").forEach((segment) => {
    segment.onmousemove = (e) => showTip(segment.dataset.tip, e);
    segment.onmouseleave = hideTip;
  });
  document.querySelectorAll(".trend-mark[data-tip]").forEach((mark) => {
    mark.onmousemove = (e) => showTip(mark.dataset.tip, e);
    mark.onmouseleave = hideTip;
  });
  document.querySelectorAll("[data-page]").forEach(
    (b) =>
      (b.onclick = () => {
        navTo(() => {
          state.page = b.dataset.page;
          state.selectedResourceId = null;
          state.selectedResource = null;
          state.selectedAgentId = null;
          state.selectedIncidentId = null;
          state.judgementSheetDate = null;
          state.judgementSheet = null;
          state.drSheetDate = null;
          state.drSheet = null;
          state.drReport = null;
          state.mobileSidebarOpen = false;
        });
        if (state.page === "logs" && LOG_SCOPES[state.logSource])
          loadLogStream().then(render);
        if (state.page === "judgement-sheets") loadJudgementSheets().then(render);
        if (state.page === "dr-sheets") loadDrSheets().then(render);
      }),
  );
  document.querySelectorAll("[data-metric]").forEach(
    (b) =>
      (b.onclick = () => {
        state.metric = b.dataset.metric;
        render();
      }),
  );
  document.querySelectorAll("[data-heatmap-type]").forEach(
    (b) =>
      (b.onclick = () => {
        state.heatmapType = b.dataset.heatmapType;
        // Asked for by name: keep showing it even when it empties.
        state.heatmapTypePinned = true;
        loadOverview(state.groupBy);
      }),
  );
  document.querySelectorAll("[data-group-type]").forEach(
    (button) =>
      (button.onclick = () => {
        state.groupBy = button.dataset.groupType;
        state.overviewGroup = "all";
        loadOverview(state.groupBy);
      }),
  );
  document.querySelectorAll("[data-overview-group]").forEach(
    (button) =>
      (button.onclick = () => {
        // Narrows what is already loaded; the payload does not change.
        state.overviewGroup = button.dataset.overviewGroup;
        render();
      }),
  );
  document.querySelectorAll("[data-overview-health]").forEach(
    (button) =>
      (button.onclick = () => {
        state.overviewHealth = button.dataset.overviewHealth;
        state.anomaliesOnly = false;
        render();
      }),
  );
  document.querySelectorAll("[data-sort-table]").forEach(
    (button) =>
      (button.onclick = () => {
        const { sortTable: table, sortKey: key } = button.dataset;
        const sort = nextSort(state.sorts[table], key);
        state.sorts = { ...state.sorts, [table]: sort };
        if (!sort) delete state.sorts[table];
        // A new order starts at its first page. The table id is its pager's key.
        state.pager[table] = 0;
        syncURL();
        // The header is drawn anew; focus goes back to it for the next key press.
        const refocus = () =>
          [...document.querySelectorAll("[data-sort-table]")]
            .find((el) => el.dataset.sortTable === table && el.dataset.sortKey === key)
            ?.focus();
        if (table === "resources") {
          state.resourceOffset = 0;
          loadResources(state.query).then(refocus);
        } else {
          render();
          refocus();
        }
      }),
  );
  document.querySelectorAll("[data-util-filter]").forEach(
    (button) =>
      (button.onclick = () => {
        state.utilFilter = button.dataset.utilFilter;
        render();
      }),
  );
  document.querySelectorAll("[data-overview-anomalies]").forEach(
    (button) =>
      (button.onclick = () => {
        state.anomaliesOnly = !state.anomaliesOnly;
        render();
      }),
  );
  document.querySelectorAll("[data-resource-filter]").forEach(
    (button) =>
      (button.onclick = () => {
        let filter = button.dataset.resourceFilter;
        if (filter === "all") {
          state.resourceType = "";
          state.resourceHealth = "";
          state.resourceLifecycle = "";
        } else if (filter === "terminated") {
          // Stopped children are hidden until asked for; health does not apply.
          state.resourceLifecycle =
            state.resourceLifecycle === "terminated" ? "" : "terminated";
          if (state.resourceLifecycle) state.resourceHealth = "";
        } else if (filter === "critical") {
          // Health toggle, independent of the type filter.
          state.resourceHealth =
            state.resourceHealth === "critical" ? "" : "critical";
        } else {
          state.resourceType = filter;
        }
        state.resourceOffset = 0;
        loadResources(state.query);
      }),
  );
  document.querySelectorAll("[data-metric-range]").forEach(
    (button) =>
      (button.onclick = async () => {
        state.metricRange = button.dataset.metricRange;
        await loadResourceMetrics(state.selectedResourceId);
        render();
      }),
  );
  document.querySelectorAll("[data-pager]").forEach(
    (button) => (button.onclick = () => goToPage(button.dataset.pager, Number(button.dataset.pageTo))),
  );
  document.querySelectorAll("[data-pager-input]").forEach(
    (input) =>
      (input.onchange = () =>
        goToPage(input.dataset.pagerInput, pageOf(0, Number(input.dataset.total)).at(Number(input.value)))),
  );
  document.querySelectorAll("[data-audit-actor], [data-audit-action]").forEach(
    (button) =>
      (button.onclick = () => {
        if ("auditActor" in button.dataset) state.auditActor = button.dataset.auditActor;
        else state.auditAction = button.dataset.auditAction;
        state.auditOffset = 0;
        loadAudit();
      }),
  );
  document.querySelectorAll("[data-tag-query]").forEach(
    (button) =>
      (button.onclick = () => {
        state.page = "infrastructure";
        state.query = button.dataset.tagQuery;
        state.searchDraft = state.query;
        loadResources(state.query);
      }),
  );
  document.querySelectorAll("[data-action]").forEach(bindAction);
  document.querySelectorAll("[data-map-group-by]").forEach(
    (b) =>
      (b.onclick = () => {
        state.mapGroupBy = b.dataset.mapGroupBy;
        render();
      }),
  );
  document.querySelectorAll("[data-agent-tab]").forEach(
    (b) =>
      (b.onclick = () => {
        state.agentTab = b.dataset.agentTab;
        render();
      }),
  );
  document.querySelectorAll("[data-net-group]").forEach(
    (b) =>
      (b.onclick = () => {
        const id = b.dataset.netGroup;
        state.netGroup = id && state.netGroup !== id ? id : "";
        state.pager.netNodes = 0;
        render();
      }),
  );
  document.querySelectorAll("[data-net-node]").forEach(
    (b) =>
      (b.onclick = () => {
        const id = b.dataset.netNode;
        state.netFocus = id && state.netFocus !== id ? id : "";
        render();
      }),
  );
  document.querySelectorAll("[data-util-tab]").forEach(
    (b) =>
      (b.onclick = () => {
        state.utilTab = b.dataset.utilTab;
        state.pager.utilWorkloads = 0;
        render();
      }),
  );
  document.querySelectorAll("[data-detail-tab]").forEach(
    (b) =>
      (b.onclick = () => {
        state.detailTab = b.dataset.detailTab;
        render();
      }),
  );
  for (const [attr, key, pager] of [
    ["data-terminal-filter", "terminalFilter", "terminals"],
    ["data-exec-filter", "execFilter", "executions"],
  ]) {
    document.querySelectorAll(`[${attr}]`).forEach(
      (b) =>
        (b.onclick = () => {
          const value = b.getAttribute(attr);
          state[key] = state[key] === value ? "all" : value;
          state.pager[pager] = 0;
          render();
        }),
    );
  }
  document.querySelectorAll("[data-service-filter]").forEach(
    (b) =>
      (b.onclick = () => {
        state.serviceFilter = b.dataset.serviceFilter;
        state.pager.services = 0;
        render();
      }),
  );
  document.querySelectorAll("[data-workload-type]").forEach(
    (b) =>
      (b.onclick = () => {
        state.workloadType = b.dataset.workloadType;
        state.pager.utilWorkloads = 0;
        render();
      }),
  );
  document.querySelectorAll("[data-log-source]").forEach(
    (b) =>
      (b.onclick = async () => {
        state.logSource = b.dataset.logSource;
        state.logCapture = null;
        state.pager.logs = 0;
        if (LOG_SCOPES[state.logSource]) await loadLogStream();
        render();
      }),
  );
  // Picking a line keeps it by its own text rather than by its position, so a
  // choice survives paging, filtering, and the ten-second refresh.
  // Picking an alert keeps it by id, so a choice survives the filter chips,
  // paging, and the refresh that rebuilds the table underneath it.
  // The pick boxes sit in rows that open the resource; a tick is not a visit.
  // The whole cell is the target, so a click beside the box ticks it too.
  document.querySelectorAll(".pick-col").forEach((cell) => {
    cell.onclick = (event) => {
      event.stopPropagation();
      if (event.target === cell)
        cell.querySelector('input[type="checkbox"]:not(:disabled)')?.click();
    };
  });
  document.querySelectorAll("[data-resource-pick]").forEach(
    (box) =>
      (box.onchange = () => {
        const id = box.dataset.resourcePick;
        state.resourcesPicked = box.checked
          ? [...new Set([...state.resourcesPicked, id])]
          : state.resourcesPicked.filter((x) => x !== id);
        render();
      }),
  );
  const pagePick = $("[data-resource-pick-page]");
  if (pagePick)
    pagePick.onchange = () => {
      const ids = state.liveFilteredResources.map((r) => r.id);
      state.resourcesPicked = pagePick.checked
        ? [...new Set([...state.resourcesPicked, ...ids])]
        : state.resourcesPicked.filter((x) => !ids.includes(x));
      render();
    };
  document.querySelectorAll("[data-agent-pick]").forEach(
    (box) =>
      (box.onchange = () => {
        const id = box.dataset.agentPick;
        state.agentsPicked = box.checked
          ? [...new Set([...state.agentsPicked, id])]
          : state.agentsPicked.filter((x) => x !== id);
        render();
      }),
  );
  const offlinePick = $("[data-agent-pick-offline]");
  if (offlinePick)
    offlinePick.onchange = () => {
      const offline = state.liveAgents.filter((x) => x.status === "offline").map((x) => x.id);
      state.agentsPicked = offlinePick.checked ? offline : [];
      render();
    };
  document.querySelectorAll("[data-alert-pick]").forEach(
    (box) =>
      (box.onchange = () => {
        const id = box.dataset.alertPick;
        state.alertsPicked = box.checked
          ? [...state.alertsPicked, id]
          : state.alertsPicked.filter((x) => x !== id);
        render();
      }),
  );
  const pickAll = document.querySelector("[data-alert-pick-all]");
  if (pickAll) {
    pickAll.indeterminate = pickAll.hasAttribute("data-indeterminate");
    pickAll.onchange = () => {
      const shown = new Set(alertsShown().map((alert) => alert.id));
      const rest = state.alertsPicked.filter((id) => !shown.has(id));
      state.alertsPicked = pickAll.checked ? [...rest, ...shown] : rest;
      render();
    };
  }
  document.querySelectorAll("[data-log-pick]").forEach(
    (box) =>
      (box.onchange = () => {
        const raw = box.dataset.logPick;
        state.logPicked = box.checked
          ? [...state.logPicked, raw]
          : state.logPicked.filter((x) => x !== raw);
        render();
      }),
  );
  document.querySelectorAll("[data-log-level]").forEach(
    (b) =>
      (b.onclick = () => {
        state.logLevel =
          state.logLevel === b.dataset.logLevel ? "all" : b.dataset.logLevel;
        state.pager.logs = 0;
        render();
      }),
  );
  const logTarget = $("#log-target");
  if (logTarget)
    logTarget.onchange = async () => {
      state.logTarget = logTarget.value;
      state.logCapture = null;
      if (LOG_SCOPES[state.logSource]) await loadLogStream();
      render();
    };
  const logWindow = $("#log-window");
  if (logWindow && LOG_SCOPES[state.logSource])
    logWindow.onchange = async () => {
      if (!logWindow.value) return;
      state.logWindowMinutes = Number(logWindow.value) || 60;
      state.logFrom = state.logTo = "";
      await loadLogStream();
      render();
    };
  // A range starts when From is set; To left empty runs up to now.
  for (const [id, key] of [
    ["#log-from", "logFrom"],
    ["#log-to", "logTo"],
  ]) {
    const input = $(id);
    if (input)
      input.onchange = async () => {
        state[key] = input.value;
        if (state.logTo && !state.logFrom)
          state.logFrom = localDateTime(new Date(state.logTo).getTime() - 3600000);
        await loadLogStream();
        render();
      };
  }
  document.querySelectorAll("[data-user-status]").forEach(
    (b) =>
      (b.onclick = () => {
        state.userStatus =
          state.userStatus === b.dataset.userStatus ? "all" : b.dataset.userStatus;
        render();
      }),
  );
  for (const [attr, key, pager] of [
    ["data-alert-filter", "alertFilter", "alerts"],
    ["data-incident-filter", "incidentFilter", "incidents"],
  ]) {
    document.querySelectorAll(`[${attr}]`).forEach(
      (b) =>
        (b.onclick = () => {
          const value = b.getAttribute(attr);
          state[key] = state[key] === value ? "all" : value;
          state.pager[pager] = 0;
          render();
        }),
    );
  }
  document.querySelectorAll("[data-op-status]").forEach(
    (b) =>
      (b.onclick = () => {
        state.opStatus = b.dataset.opStatus;
        state.pager.operations = 0;
        render();
      }),
  );
  for (const [selector, key] of [
    ["#op-filter", "opQuery"],
    ["#exec-filter", "execQuery"],
    ["#user-filter", "userQuery"],
    ["#terminal-filter", "terminalQuery"],
    ["#service-filter", "serviceQuery"],
    ["#workload-filter", "workloadQuery"],
    ["#log-filter", "logQuery"],
  ]) {
    const input = $(selector);
    if (!input) continue;
    input.oninput = (event) => {
      const pos = event.target.selectionStart;
      state[key] = event.target.value;
      // A narrowed list starts at its first page.
      if (key === "logQuery") state.pager.logs = 0;
      render();
      const again = $(selector);
      if (again) {
        again.focus();
        again.setSelectionRange(pos, pos);
      }
    };
  }
  document.querySelectorAll("[data-map-load]").forEach(
    (b) =>
      (b.onclick = () => {
        state.mapLoad = b.dataset.mapLoad;
        render();
      }),
  );
  let mf = $("#map-filter");
  if (mf)
    mf.oninput = (event) => {
      const pos = event.target.selectionStart;
      state.mapQuery = event.target.value;
      render();
      const again = $("#map-filter");
      if (again) {
        again.focus();
        again.setSelectionRange(pos, pos);
      }
    };
  document.querySelectorAll("[data-judgement-date]").forEach(
    (b) => (b.onclick = () => openJudgementSheet(b.dataset.judgementDate)),
  );
  // The row and its Open button carry the same id, so the button's click stops
  // where it is rather than opening the run twice.
  document.querySelectorAll("[data-runbook-run]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        openRunbookRun(b.dataset.runbookRun);
      }),
  );
  document.querySelectorAll("[data-judgement-verdict]").forEach(
    (b) =>
      (b.onclick = () => {
        state.judgementVerdict = b.dataset.judgementVerdict;
        syncURL();
        render();
      }),
  );
  document.querySelectorAll("[data-dr-sheet-date]").forEach(
    (b) => (b.onclick = () => openDrSheet(b.dataset.drSheetDate)),
  );
  document.querySelectorAll("[data-dr-report]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        openDrReport({ kind: b.dataset.drReport, id: b.dataset.reportId });
      }),
  );
  document.querySelectorAll("[data-dr-readiness-row]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        const key = b.dataset.drReadinessRow;
        if (state.drReadinessExpanded.has(key)) state.drReadinessExpanded.delete(key);
        else {
          state.drReadinessExpanded.add(key);
          // Read on opening rather than with the page: a drill record is a
          // document per drill and a fleet of groups would be a large read
          // nobody asked for. It is read again on each opening so an operator
          // watching a drill run sees it finish.
          loadGroupDrills(key);
        }
        render();
      }),
  );
  document.querySelectorAll("[data-judgement-row]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        const key = b.dataset.judgementRow;
        state.judgementExpanded.has(key)
          ? state.judgementExpanded.delete(key)
          : state.judgementExpanded.add(key);
        render();
      }),
  );
  document.querySelectorAll("[data-map-expand]").forEach(
    (b) =>
      (b.onclick = (e) => {
        e.stopPropagation();
        const id = b.dataset.mapExpand;
        state.mapExpanded.has(id)
          ? state.mapExpanded.delete(id)
          : state.mapExpanded.add(id);
        render();
      }),
  );
  document.querySelectorAll("[data-open-user]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        navTo(() => {
          state.page = "users";
          state.userQuery = b.dataset.openUser;
        });
      }),
  );
  document.querySelectorAll("[data-live-agent-id]").forEach(
    (b) =>
      (b.onclick = (event) => {
        event.stopPropagation();
        const agent = state.liveAgents.find(
          (x) => x.id === b.dataset.liveAgentId,
        );
        if (!agent) return toast("Agent unavailable", "This agent is no longer registered.");
        navTo(() => {
          state.selectedAgentId = agent.id;
          state.selectedResourceId = null;
          state.selectedResource = null;
        });
      }),
  );
  document.querySelectorAll("[data-live-agent]").forEach(
    (b) =>
      (b.onclick = () =>
        navTo(() => {
          state.selectedAgentId = b.dataset.liveAgent;
        })),
  );
  document.querySelectorAll("[data-live-resource]").forEach(
    (b) =>
      (b.onclick = async (event) => {
        // These sit inside clickable rows; the row action must not also fire.
        event.stopPropagation();
        try {
          const id = b.dataset.liveResource;
          const resource = aliased(
            await api("/api/v1/resources/" + encodeURIComponent(id)),
          );
          state.resourceMetrics = [];
          navTo(() => {
            // Whatever detail is open has to give way, or the view does not
            // change: an incident outranks a resource in the render order, so
            // clicking an affected resource updated the address bar and left
            // the incident on screen, which reads as a dead link.
            state.selectedIncidentId = null;
            state.selectedAgentId = null;
            state.selectedResourceId = id;
            state.selectedResource = resource;
            state.detailTab = "overview";
            state.subFilter = "";
            state.subQuery = "";
          });
          await loadResourceDetail(id);
          render();
        } catch (error) {
          toast("Resource lookup failed", error.message);
        }
      }),
  );
  document.querySelectorAll("[data-incident-event]").forEach(
    (b) =>
      (b.onclick = () => {
        const event = state.incidentEvents.find(
          (x) => x.id === b.dataset.incidentEvent,
        );
        if (!event) return;
        const metadata = Object.entries(event.metadata || {});
        const incident = state.liveIncidents.find(
          (x) => x.id === state.selectedIncidentId,
        );
        modal(
          "Timeline entry",
          `<div class="spec-grid"><div class="spec"><label>Type</label><span class="mono">${escapeHTML(event.type)}</span></div><div class="spec"><label>Actor</label><span>${escapeHTML(event.actor)}</span></div><div class="spec"><label>Recorded</label><span class="mono">${formatDateTime(event.createdAt)}</span></div><div class="spec"><label>Entry</label><span class="mono">${escapeHTML(event.id)}</span></div></div><div class="form-row"><label>MESSAGE</label><div>${escapeHTML(event.message)}</div></div>${
            metadata.length
              ? `<div class="form-row"><label>DETAILS</label><div class="spec-grid">${metadata.map(([key, value]) => `<div class="spec"><label>${escapeHTML(key)}</label><span class="mono">${escapeHTML(value)}</span></div>`).join("")}</div></div>`
              : ""
          }<div class="form-row"><label>STATE AT THIS MOMENT</label><div id="event-context" class="muted">Loading…</div></div>`,
          "Close",
          false,
          null,
          { viewer: true },
        );
        // Fetched after the dialog paints so it opens immediately.
        contextAtTime(incident?.resourceIds || [], event.createdAt).then(
          (rows) => {
            const box = $("#event-context");
            if (box) setHTML(box, contextTable(rows));
          },
        );
      }),
  );
  document.querySelectorAll("[data-incident]").forEach(
    (b) =>
      (b.onclick = async () => {
        const id = b.dataset.incident;
        await loadIncidentTimeline(id);
        navTo(() => {
          state.selectedIncidentId = id;
        });
      }),
  );
  bindSearchShortcut();
  let search = $("#global-search");
  if (search) {
    // Held on every keystroke so a redraw keeps it; submitted on Enter.
    search.oninput = (e) => {
      state.searchDraft = e.target.value;
    };
    search.onkeydown = (e) => {
      if (e.key === "Escape") {
        e.target.blur();
        return;
      }
      if (e.key === "Enter") {
        const value = e.target.value;
        navTo(() => {
          state.query = value;
          state.searchDraft = value;
          state.resourceOffset = 0;
          state.page = "infrastructure";
        });
        loadResources(state.query);
      }
    };
  }
  let metricWindow = $("#metric-window");
  if (metricWindow) {
    metricWindow.onchange = async () => {
      state.metricMinutes = Number(metricWindow.value);
      try {
        const series = await api(
          `/api/v1/metrics/timeseries?minutes=${state.metricMinutes}&bucketSeconds=${state.metricMinutes >= 360 ? 300 : 60}`,
        );
        state.liveMetricSeries = series.items || [];
        state.liveMetricSeriesLoading = Boolean(series.loading);
        render();
      } catch (error) {
        toast("Metric refresh failed", error.message);
      }
    };
  }
  let rf = $("#resource-filter");
  if (rf) {
    rf.oninput = (e) => {
      state.query = e.target.value;
      state.searchDraft = state.query;
      state.resourceOffset = 0;
      clearTimeout(filterTimer);
      filterTimer = setTimeout(() => loadResources(state.query), 300);
    };
  }
  let uf = $("#util-filter");
  if (uf) {
    // Client-side filter; caret restored so typing is uninterrupted.
    uf.oninput = (e) => {
      const pos = e.target.selectionStart;
      state.utilQuery = e.target.value;
      render();
      const again = $("#util-filter");
      if (again) {
        again.focus();
        again.setSelectionRange(pos, pos);
      }
    };
  }
  document.querySelectorAll("[data-sub-filter]").forEach(
    (b) =>
      (b.onclick = () => {
        state.subFilter = b.dataset.subFilter === "all" ? "" : b.dataset.subFilter;
        render();
      }),
  );
  let sf = $("#sub-filter");
  if (sf) {
    sf.oninput = (e) => {
      const pos = e.target.selectionStart;
      state.subQuery = e.target.value;
      render();
      const again = $("#sub-filter");
      if (again) {
        again.focus();
        again.setSelectionRange(pos, pos);
      }
    };
  }
  document.querySelectorAll("[data-term-tab]").forEach(
    (b) =>
      (b.onclick = () => {
        state.activeTerminalTab = b.dataset.termTab;
        if (state.terminalDock === "collapsed") state.terminalDock = "open";
        render();
      }),
  );
  let termScreen = $("#terminal-screen");
  // Report the pane's size once it exists.
  //
  // The socket opens before the pane is drawn, so asking at that moment found
  // nothing and the far side kept the size the server guessed when it opened
  // the session: a shell that believed it had 32 rows drawing into a pane with
  // 15, which put vi's status line below the bottom of every session. Asking
  // on each paint is safe because the send is skipped when the size has not
  // changed.
  if (termScreen) sendTerminalSize(terminalSocket);
  if (termScreen && terminalWritable) {
    termScreen.onkeydown = (event) => {
      let bytes = keyBytes(event);
      if (bytes === null) return; // let the browser keep its own shortcuts
      event.preventDefault();
      sendTerminalKeys(bytes);
    };
    // A paste is just a fast typist as far as the pty is concerned.
    termScreen.onpaste = (event) => {
      event.preventDefault();
      let text = event.clipboardData?.getData("text");
      if (text) sendTerminalKeys(text.replace(/\r?\n/g, "\r"));
    };
    // A re-render must not drop the operator out of the editor they are in:
    // the page repaints every ten seconds, and the screen is a plain element
    // that loses focus when it is replaced.
    // The pane is replaced on every repaint, so focus has to be put back by
    // hand. It is not an `autofocus` attribute on either element: that fires
    // whenever the element is inserted, so a repaint mid-command pulled focus
    // to the command box and split what was being typed between the two --
    // "vi /tmp/notes.txt" reached the shell as "vi /tmp/notes" with ".txt"
    // left sitting in the box, and vi opened an empty buffer.
    if (terminalScreenHadFocus) termScreen.focus({ preventScroll: true });
    termScreen.onfocus = () => {
      terminalScreenHadFocus = true;
    };
    termScreen.onblur = () => {
      // A repaint replaces this element, and the browser blurs it on the way
      // out. That is not the operator leaving the shell -- if it counted as
      // one, focus would never be restored and the next keystroke would land
      // on the page instead of the pty.
      if (termScreen.isConnected) terminalScreenHadFocus = false;
    };
  }

  let managedInput = $("#managed-term-input");
  if (managedInput) {
    const send = (data) => {
      if (terminalSocket?.readyState === WebSocket.OPEN) {
        terminalSocket.send(
          JSON.stringify({ type: "input", data: bytesToBase64(data) }),
        );
        return true;
      }
      toast("Terminal unavailable", "The PTY stream is not connected.");
      return false;
    };
    managedInput.oninput = (event) => {
      terminalDraft = event.target.value;
    };
    managedInput.onkeydown = (event) => {
      if (event.key === "c" && event.ctrlKey) {
        // Ctrl+C interrupts the foreground command.
        event.preventDefault();
        send("\x03");
        event.target.value = terminalDraft = "";
        return;
      }
      if (event.key !== "Enter" || !event.target.value.trim()) return;
      let command = event.target.value + "\n";
      event.target.value = "";
      terminalDraft = "";
      send(command);
    };
    managedInput.value = terminalDraft;
    // Focus the command line unless another field has focus.
    let focused = document.activeElement;
    if (!focused || focused === document.body || focused === managedInput) {
      managedInput.focus();
      managedInput.setSelectionRange(
        terminalDraft.length,
        terminalDraft.length,
      );
    }
    // Click on the screen focuses the command line, unless text is selected.
    let shell = managedInput.closest(".terminal");
    if (shell)
      shell.onclick = (event) => {
        if (
          event.target.closest("button") ||
          window.getSelection()?.toString()
        )
          return;
        if (terminalScreenHadFocus) return;
        managedInput.focus();
      };
  }
}

// sendTerminalKeys hands raw bytes to the pty. Unlike a command they are not
// screened, which is why the mode that permits them is a separate grant.
function sendTerminalKeys(data) {
  if (terminalSocket?.readyState !== WebSocket.OPEN) {
    toast("Terminal unavailable", "The PTY stream is not connected.");
    return;
  }
  terminalSocket.send(
    JSON.stringify({ type: "keys", data: bytesToBase64(data) }),
  );
}

// The emulator's own answers to questions the program asked. They are not
// operator input, so they cross in either mode; the server checks the shape.
terminalScreen.reply = (data) => {
  if (terminalSocket?.readyState !== WebSocket.OPEN) return;
  terminalSocket.send(JSON.stringify({ type: "reply", data: bytesToBase64(data) }));
};



function stripAnsi(value) {
  // CSI and single-character escapes; a replay is plain text.
  return `${value}`
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, "")
    .replace(/\u001b[@-Z\\-_]/g, "")
    .replace(/\r\n/g, "\n");
}

// One-line description of a step payload, for the collapsed summary.
function summarizeResult(payload) {
  try {
    const parsed = JSON.parse(payload);
    if (parsed && typeof parsed === "object") {
      const facts = ["hostname", "os", "state", "status", "message", "name"]
        .filter((key) => parsed[key] != null)
        .map((key) => `${parsed[key]}`);
      const counts = ["disks", "interfaces", "services", "containers", "processes"]
        .filter((key) => Array.isArray(parsed[key]))
        .map((key) => `${key} ${parsed[key].length}`);
      const summary = [...facts, ...counts].join(" · ");
      if (summary) return summary;
    }
  } catch {}
  const line = payload.split("\n")[0];
  return line.length > 120 ? `${line.slice(0, 120)}…` : line;
}

// Indented JSON for a step result; other payloads pass through.
// What a selected resource's page loads beside hydrate(): its metric history
// and what its rules watch on it.
function loadResourceDetail(resourceID) {
  return Promise.all([
    loadResourceMetrics(resourceID),
    loadResourceWatches(resourceID),
    loadResourceServices(resourceID),
  ]);
}

// The services this node's agent discovered. A refused or failed read leaves
// the payload without a resourceId, so the table falls back to the inventory
// rather than claiming the agent reports nothing.
async function loadResourceServices(resourceID) {
  if (!resourceID) return;
  try {
    const result = await api(`/api/v1/resources/${encodeURIComponent(resourceID)}/services`);
    if (state.selectedResourceId !== resourceID) return;
    state.resourceServices = {
      resourceId: resourceID,
      items: result.items || [],
      observedAt: result.observedAt || null,
      status: result.status || "",
      truncated: Boolean(result.truncated),
    };
  } catch {
    state.resourceServices = { items: [], observedAt: null, status: "", truncated: false };
  }
}

async function loadResourceWatches(resourceID) {
  if (!resourceID) return;
  try {
    const result = await api(`/api/v1/resources/${encodeURIComponent(resourceID)}/watches`);
    if (state.selectedResourceId !== resourceID) return;
    state.resourceWatches = { resourceId: resourceID, items: result.items || [], observedAt: result.observedAt };
  } catch {
    state.resourceWatches = { items: [], observedAt: null };
  }
}

// Metric history for the selected resource; not part of hydrate().
async function loadResourceMetrics(resourceID) {
  if (!resourceID) {
    state.resourceMetrics = [];
    return;
  }
  const range = METRIC_RANGES.find((item) => item.key === state.metricRange);
  let query = "";
  if (range?.hours) {
    const to = new Date();
    const from = new Date(to.getTime() - range.hours * 3600 * 1000);
    query = `?from=${from.toISOString()}&to=${to.toISOString()}`;
  }
  try {
    const result = await api(
      `/api/v1/resources/${encodeURIComponent(resourceID)}/metrics${query}`,
    );
    // Stale response for a previous selection.
    if (state.selectedResourceId !== resourceID) return;
    state.resourceMetrics = downsampleSeries(result.items || [], 240);
  } catch {
    state.resourceMetrics = [];
  }
}

// One sparkline per metric over the resource's own history.
// Compresses a window to at most `points` buckets, keeping each bucket's peak
// rather than a sample from it, so a spike inside a wide window stays visible.
function downsampleSeries(samples, points) {
  if (samples.length <= points) return samples;
  const first = Date.parse(samples[0].timestamp);
  const span = Date.parse(samples.at(-1).timestamp) - first;
  if (!(span > 0)) return samples.slice(-points);
  const buckets = new Map();
  for (const sample of samples) {
    const index = Math.min(
      points - 1,
      Math.floor(((Date.parse(sample.timestamp) - first) / span) * points),
    );
    const peak = buckets.get(index);
    if (!peak) {
      buckets.set(index, { ...sample });
      continue;
    }
    // Percentages take the bucket maximum; network counters are cumulative, so
    // the latest reading is both the maximum and the right base for a rate.
    peak.cpu = Math.max(Number(peak.cpu || 0), Number(sample.cpu || 0));
    peak.memory = Math.max(Number(peak.memory || 0), Number(sample.memory || 0));
    peak.disk = Math.max(Number(peak.disk || 0), Number(sample.disk || 0));
    peak.networkRx = sample.networkRx;
    peak.networkTx = sample.networkTx;
    peak.timestamp = sample.timestamp;
  }
  return [...buckets.keys()].sort((a, b) => a - b).map((key) => buckets.get(key));
}

// Windows the trend can be read over. Live is the in-memory series; the rest
// are served from retained history.
const METRIC_RANGES = [
  { key: "", label: "Live" },
  { key: "24h", label: "24h", hours: 24 },
  { key: "7d", label: "7d", hours: 24 * 7 },
  { key: "30d", label: "30d", hours: 24 * 30 },
];

function metricRangeChips() {
  return `<span class="chip-row">${METRIC_RANGES.map(
    (range) =>
      `<button class="filter-chip ${state.metricRange === range.key ? "active" : ""}" data-metric-range="${escapeHTML(range.key)}">${escapeHTML(range.label)}</button>`,
  ).join("")}</span>`;
}

// A host's installed memory, which is what a process's memory share is of: a
// process was given no allowance of its own to be a share of. It rides along
// with the reading, because the host resource does not carry its own total.
function hostMemoryOf(resource) {
  return Number(resource.attributes?.hostMemoryBytes || 0);
}

// What to say when there is no line to draw.
//
// For most resources an empty trend means the samples have not arrived yet.
// For a process it usually means something else: only the heaviest few dozen
// on a host are sampled, because a host runs thousands and a sample for each
// of them every tick would cost more than the answer is worth. Saying "not
// enough samples yet" there would be a promise that never comes true, so the
// process is told plainly that it is not in the set — and pointed at the
// thing that does have a trend.
function emptyTrendBody(resource) {
  if (resource?.type !== "process") {
    return `<div class="empty">${state.metricRange ? "No samples retained for this window" : "Not enough samples yet"}</div>`;
  }
  if (resource.attributes?.metricsSampledAt) {
    return `<div class="empty">Sampled, but not long enough yet for a line</div>`;
  }
  const owner = trendOwnerOf(resource);
  const unit = resource.attributes?.unit;
  return `<div class="empty"><div>This process is not among the ones sampled for a trend</div><div class="term-dim" style="margin-top:6px">Only the heaviest by CPU and by memory are measured each tick.</div>${unit ? `<div class="mono" style="margin-top:10px" data-i18n-skip>${escapeHTML(unit)}</div>` : ""}${owner ? `<div style="margin-top:10px"><div class="mono" data-i18n-skip>${escapeHTML(owner.name)}</div><button class="btn" style="margin-top:8px" data-live-resource="${escapeHTML(owner.id)}">${owner.kind === "container" ? "See the container's trend" : "See the host's trend"}</button></div>` : ""}</div>`;
}

// Where to send someone looking for a trend a process does not have: the
// container it runs inside if there is one, otherwise the host itself. Both
// are measured every tick.
function trendOwnerOf(resource) {
  const containerId = resource.attributes?.containerId;
  if (containerId) {
    const short = containerId.slice(0, 12);
    const container = state.liveResources.find(
      (x) =>
        x.type === "container" &&
        String(x.attributes?.id || "").startsWith(short),
    );
    if (container) {
      return { id: container.id, name: container.name, kind: "container" };
    }
  }
  const host = state.liveResources.find(
    (x) => x.id === hostOfResource(resource),
  );
  return host ? { id: host.id, name: host.name, kind: "host" } : null;
}

// Operations that only look. They leave no trace in a metric, so putting one
// on a chart would offer an explanation that cannot be true.
// docs/contracts/agent-server.json holds the full list of four.
const READ_ONLY_OPERATIONS = new Set([
  "logs.capture",
  "inventory.refresh",
  "service.status",
]);

// What was done to this resource, as marks over its charts.
//
// A shell session and a job name the node they ran on, not the container they
// were run for, so a host's actions belong on its containers' charts too. The
// agent ties the two: a container carries its agent's id, the agent the
// node's.
function resourceMarks(resource) {
  if (!resource) return [];
  const agent = (state.liveAgents || []).find((a) => a.id === resource.agentId);
  const hosts = new Set([resource.id, agent?.nodeId].filter(Boolean));
  const marks = [];
  for (const session of state.liveTerminals || []) {
    if (!hosts.has(session.targetId)) continue;
    // A request that was never approved opened no shell and ran nothing, so
    // it cannot be what moved the line.
    if (!session.startedAt) continue;
    marks.push({
      at: session.startedAt,
      kind: "shell",
      label: `Shell opened by ${session.requestedBy} on ${session.targetId}`,
    });
  }
  for (const operation of state.liveOperations || []) {
    if (!(operation.targetIds || []).some((id) => hosts.has(id))) continue;
    // A mark claims the line above it might be explained by this, and reading
    // logs or re-reading an inventory cannot explain anything. An operation
    // type the console has not heard of counts as changing something: a new
    // one should appear on the chart and be argued with, not vanish from it.
    if (READ_ONLY_OPERATIONS.has(operation.type)) continue;
    // Stamped where the effect lands, not where it was asked for: a job that
    // queued at 06:40 and ran at 06:44 explains a dip at 06:44.
    marks.push({
      at: operation.finishedAt || operation.createdAt,
      kind: operation.status === "failed" ? "job-failed" : "job",
      label: `${operation.type} ${operation.status} · ${operation.requestedBy}`,
    });
  }
  for (const alert of state.liveAlerts || []) {
    if (alert.resourceId !== resource.id) continue;
    marks.push({
      at: alert.startedAt,
      kind: "alert",
      label: `${escapeHTML(alert.name)} fired`,
    });
    if (alert.resolvedAt)
      marks.push({
        at: alert.resolvedAt,
        kind: "alert-clear",
        label: `${escapeHTML(alert.name)} resolved`,
      });
  }
  return marks;
}

// The marks as an overlay, in the chart's own coordinates. HTML rather than
// more SVG: the plot is drawn with preserveAspectRatio="none", which stretches
// a one-pixel vertical rule into a band whose width depends on how wide the
// card happens to be.
function trendMarkLayer(marks) {
  if (!marks.length) return "";
  return `<div class="trend-marks">${marks
    .map(
      (mark) =>
        `<i class="trend-mark ${escapeHTML(mark.kind)}" style="left:${(mark.x / 8).toFixed(2)}%" data-tip="${escapeHTML(`${formatWhen(new Date(mark.at).toISOString())} · ${escapeHTML(mark.label)}`)}"></i>`,
    )
    .join("")}</div>`;
}

function resourceTrend(samples, resource) {
  if (!samples || samples.length < 2)
    return card(
      "Trend",
      `<div class="card-body">${metricHelpPanel("trend")}${emptyTrendBody(resource)}</div>`,
      `${metricHelpToggle("trend")}${metricRangeChips()}`,
    );
  // Network counters are cumulative; the rate is the delta over elapsed time.
  const points = samples.map((sample, i) => {
    const previous = samples[i - 1];
    const seconds = previous
      ? (Date.parse(sample.timestamp) - Date.parse(previous.timestamp)) / 1000
      : 0;
    const delta = previous
      ? Math.max(
          0,
          Number(sample.networkRx || 0) +
            Number(sample.networkTx || 0) -
            (Number(previous.networkRx || 0) + Number(previous.networkTx || 0)),
        )
      : 0;
    return {
      cpu: Number(sample.cpu || 0),
      memory: Number(sample.memory || 0),
      disk: Number(sample.disk || 0),
      network: seconds > 0 ? delta / seconds : 0,
      timestamp: sample.timestamp,
    };
  });
  const netPeak = Math.max(1, ...points.map((p) => p.network));
  const marks = chartMarks(
    resourceMarks(resource),
    points[0].timestamp,
    points.at(-1).timestamp,
  );
  const markLayer = trendMarkLayer(marks);
  const spark = (key, label, color, isPct) => {
    // A percentage is drawn against 0-100 rather than against its own range.
    // Scaling to fit would make eight percent of a CPU look like a crisis and
    // would stop the four charts being comparable to each other; the axis is
    // what makes a low line readable instead.
    const top = isPct ? 100 : netPeak;
    const path = points
      .map((p, i) => {
        const x = (i / (points.length - 1)) * 800;
        const value = Math.max(0, Math.min(top, p[key]));
        const y = 118 - (value / top) * 112;
        return `${i ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`;
      })
      .join(" ");
    const latest = points.at(-1);
    const first = points[0];
    const change = isPct ? latest[key] - first[key] : 0;
    const current = isPct
      ? `${latest[key].toFixed(1)}%`
      : `${formatBytes(latest[key])}/s`;
    const axis = chartAxis(top, isPct ? percentTick : rateTick);
    return `<div class="mini-trend"><div class="mini-trend-head"><span><i style="background:${color}"></i>${label}</span><b class="mono">${current}</b>${isPct ? `<span class="mono muted" title="Change since ${escapeHTML(formatWhen(first.timestamp))}, in percentage points">${percentDelta(change)}</span>` : ""}</div><div class="spark-area">${axis}<div class="chart-grid"></div><svg viewBox="0 0 800 120" preserveAspectRatio="none"><path d="${path}" fill="none" stroke="${color}" stroke-width="2"/></svg>${markLayer}</div></div>`;
  };
  const span = formatWhen(points[0].timestamp);
  // Only what was actually measured gets a line. Nothing reads a process's
  // disk or network, so drawing them would be four charts where two of them
  // are a flat zero that means "never asked".
  // A VM's or container's disk reading is bytes moved, kept as an attribute,
  // so its sample carries no disk share either.
  const type = resource?.type;
  const series =
    type === "process"
      ? `${spark("cpu", "CPU", "#629cf6", true)}${spark("memory", "Memory", "#9d85f5", true)}`
      : `${spark("cpu", "CPU", "#629cf6", true)}${spark("memory", "Memory", "#9d85f5", true)}${type === "vm" || type === "container" ? "" : spark("disk", "Disk", "#f2b84b", true)}${spark("network", "Throughput", "#45d49b", false)}`;
  return card(
    "Trend",
    `<div class="card-body">${metricHelpPanel("trend")}<div class="mini-trend-grid">${series}</div></div>`,
    `${metricHelpToggle("trend")}${marks.length ? `<span class="mark-legend"><i class="trend-mark alert"></i>fired<i class="trend-mark alert-clear"></i>resolved<i class="trend-mark shell"></i>shell<i class="trend-mark job"></i>job</span>` : ""}<span class="muted">${points.length} samples since ${span}</span>${metricRangeChips()}`,
  );
}

// Locale for browser-rendered dates.
// Shared status vocabulary for operations, executions, and terminal sessions.
const statusTone = (status) =>
  ({
    succeeded: "ok",
    active: "ok",
    failed: "critical",
    rejected: "critical",
    running: "info",
    awaiting_approval: "warn",
    approved: "warn",
    closed: "unknown",
    expired: "unknown",
  })[status] || "warn";

const riskText = (risk) =>
  ({ low: "Low risk", medium: "Medium risk", high: "High risk" })[risk] || risk;

const statusText = (status) =>
  ({
    succeeded: "Succeeded",
    failed: "Failed",
    running: "Running",
    awaiting_approval: "Awaiting approval",
    approved: "Approved",
    rejected: "Rejected",
    active: "Active",
    closed: "Closed",
    expired: "Expired",
  })[status] || status;

function prettyJSON(value) {
  let text = `${value}`;
  try {
    const parsed = JSON.parse(text);
    if (parsed && typeof parsed === "object")
      return JSON.stringify(parsed, null, 2);
  } catch {}
  return text;
}

function bytesToBase64(value) {
  let bytes = new TextEncoder().encode(value),
    binary = "";
  for (let byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

// One character cell, measured rather than guessed: the console font differs
// between platforms, and a pty told the wrong size draws its full-screen
// programs off the edge.
function terminalCell(screen) {
  let probe = document.createElement("span");
  probe.textContent = "0".repeat(40);
  probe.style.cssText =
    "position:absolute;visibility:hidden;white-space:pre;font:inherit";
  screen.appendChild(probe);
  let rect = probe.getBoundingClientRect();
  probe.remove();
  let width = rect.width / 40 || 7,
    height = rect.height || 18;
  return { width, height };
}

function terminalSize(screen) {
  let cell = terminalCell(screen);
  return {
    cols: Math.max(20, Math.floor(screen.clientWidth / cell.width)),
    rows: Math.max(6, Math.floor(screen.clientHeight / cell.height)),
  };
}

function paintTerminal() {
  terminalPaintPending = false;
  // Taking or giving up the alternate screen changes what the pane offers --
  // the command box steps aside for a program that wants single keys -- and
  // that is chrome outside the screen element, so it needs a real render.
  // Painting alone would leave the box live until the next periodic refresh,
  // which is ten seconds of a trap.
  const fullScreen = !!terminalScreen.alternate;
  if (fullScreen !== terminalFullScreen) {
    terminalFullScreen = fullScreen;
    // The program is waiting on keys, so put the keyboard where they go --
    // but only into a pane that is on screen. The panel folds, and stealing
    // focus into a folded one would take the keyboard away from the page the
    // operator is actually reading.
    if (fullScreen && terminalDockView(state.terminalDock).showsPane)
      terminalScreenHadFocus = true;
    render();
    return;
  }
  let screen = $("#terminal-screen");
  if (!screen) return;
  let atBottom =
    screen.scrollHeight - screen.scrollTop - screen.clientHeight < 24;
  setHTML(screen, renderTerminal(terminalScreen, escapeHTML));
  // Follow the output unless the operator has scrolled back to read something.
  if (atBottom) screen.scrollTop = screen.scrollHeight;
}

function appendTerminalOutput(value) {
  terminalScreen.write(value);
  // A busy program sends many small chunks; paint once per frame, not once
  // per chunk.
  if (terminalPaintPending) return;
  terminalPaintPending = true;
  requestAnimationFrame(paintTerminal);
}

// Tell the pty how big the screen is, and resize our own grid to match. The
// far side records every size it is told, so an unchanged size is not sent.
//
// What "unchanged" means is per connection, not per browser: a new session
// gets a new pty that knows nothing of what the last one was told. Remembering
// across sockets meant the second session of a page load was never sent its
// size at all, and its shell kept the size the server guessed when it opened
// it -- 32 rows drawn into a pane with 15, cutting the bottom off vi.
let terminalSentSize = "";
function sendTerminalSize(socket, force = false) {
  let screen = $("#terminal-screen");
  if (!screen || !socket || socket.readyState !== WebSocket.OPEN) return;
  let { cols, rows } = terminalSize(screen);
  if (terminalScreen.resize(cols, rows)) paintTerminal();
  let size = `${cols}x${rows}`;
  if (!force && size === terminalSentSize) return;
  terminalSentSize = size;
  socket.send(JSON.stringify({ type: "resize", cols, rows }));
}

async function connectTerminalStream() {
  let actives = state.liveTerminals.filter((s) => s.status === "active"),
    active = activeTerminalSession(actives);
  if (!active) {
    if (terminalSocket) terminalSocket.close();
    terminalSocket = null;
    terminalSessionId = null;
    terminalScreen.reset();
    terminalWritable = false;
    terminalFullScreen = false;
    return;
  }
  // A connect in flight owns the session; a second ticket would duplicate the
  // PTY stream.
  if (terminalSessionId === active.id && (terminalConnecting || terminalSocket))
    return;
  if (terminalSocket) terminalSocket.close();
  if (terminalSessionId !== active.id) {
    terminalScreen.reset();
    terminalFullScreen = false;
  }
  // A fresh pty has been told nothing yet.
  terminalSentSize = "";
  terminalSessionId = active.id;
  state.activeTerminalTab = active.id;
  terminalConnecting = true;
  try {
    let result = await api(
      `/api/v1/terminal-sessions/${active.id}/stream-ticket`,
      { method: "POST", body: "{}" },
    );
    if (terminalSessionId !== active.id) return;
    terminalWritable = !!result.writable;
    let protocol = location.protocol === "https:" ? "wss:" : "ws:";
    // Handlers bind to their own socket, not to the current terminalSocket.
    let socket = new WebSocket(
      `${protocol}//${location.host}/api/v1/terminal-sessions/${active.id}/stream?ticket=${encodeURIComponent(result.ticket)}`,
    );
    terminalSocket = socket;
    socket.onopen = () => {
      if (terminalSocket !== socket) return;
      let status = $("#terminal-stream-status");
      if (status) {
        status.className = "ok";
        status.textContent = t("● Active · Connected");
      }
      sendTerminalSize(socket, true);
    };
    socket.onmessage = (event) => {
      let message = JSON.parse(event.data);
      if (message.type === "output" && message.data) {
        let binary = atob(message.data),
          bytes = Uint8Array.from(binary, (character) =>
            character.charCodeAt(0),
          );
        appendTerminalOutput(terminalDecoder.decode(bytes, { stream: true }));
      } else if (message.type === "error" || message.type === "status") {
        appendTerminalOutput(`\r\n[${message.message}]\r\n`);
      }
    };
    socket.onclose = () => {
      if (terminalSocket !== socket) return;
      // Cleared so the keepalive reconnects.
      terminalSocket = null;
      let status = $("#terminal-stream-status");
      if (status) {
        status.className = "warn";
        status.textContent = t("● Active · Reconnecting");
      }
    };
  } catch (error) {
    toast("Terminal connection failed", error.message);
  } finally {
    terminalConnecting = false;
  }
}
// Server-paged lists fetch the new page; the rest are sliced in place.
function goToPage(kind, offset) {
  if (kind === "resources") {
    state.resourceOffset = offset;
    loadResources(state.query);
  } else if (kind === "audit") {
    state.auditOffset = offset;
    loadAudit();
  } else {
    state.pager[kind] = offset;
    render();
  }
}

// Attribute keys arrive as the agent named them. The spec grid uppercases its
// labels, which ran the words together: agentVersion read as "AGENTVERSION".
function labelFromKey(key) {
  return String(key)
    .replace(/([a-z\d])([A-Z])/g, "$1 $2")
    .replace(/[_-]+/g, " ")
    .trim();
}

// Bounds each in-card scrolling list to the space left below it, so a long list
// scrolls inside its card instead of pushing the page past the viewport. The
// list's offset depends on what the page put above it, so it is measured.
function fitScrollLists() {
  const content = $(".content");
  if (!content) return;
  const floor =
    content.getBoundingClientRect().bottom -
    parseFloat(getComputedStyle(content).paddingBottom || 0);
  for (const list of document.querySelectorAll(".content .scroll-list")) {
    const box = list.getBoundingClientRect();
    // Whatever the enclosing card draws below the list -- padding, border --
    // measured rather than assumed, since it differs per card.
    const card = list.closest(".card");
    const chrome = card ? card.getBoundingClientRect().bottom - box.bottom : 0;
    list.style.maxHeight =
      Math.max(160, Math.floor(floor - box.top - chrome)) + "px";
  }
}

// A captured timestamp is journald's ISO form, or the bare "Sep 10 10:28:22" a
// plain log file writes. Only the first can be localised; the second is already
// human-readable and is shown as it was written.
function formatCaptureTime(value) {
  if (!value) return "—";
  return value.includes("T") ? formatWhen(value) : value;
}

// A table's header row and its rows, in the order its header sort asks for.
function sortedTable(table, rows, columns) {
  const sort = state.sorts[table] || null;
  return { head: sortHead(table, sort, columns), rows: sortRows(rows, sort, columns) };
}

// One page of `items`, with a bar only when the list runs past a page.
function pagedList(items, key) {
  const { offset } = pageOf(state.pager[key] || 0, items.length);
  return {
    slice: items.slice(offset, offset + PAGE_SIZE),
    bar: items.length > PAGE_SIZE ? pager(key, offset, items.length) : "",
  };
}

async function loadResources(query = "", silent = false) {
  try {
    let parameters = new URLSearchParams({ q: query });
    if (state.resourceType) parameters.set("type", state.resourceType);
    if (state.resourceHealth) parameters.set("health", state.resourceHealth);
    if (state.resourceLifecycle)
      parameters.set("lifecycle", state.resourceLifecycle);
    parameters.set("limit", PAGE_SIZE);
    parameters.set("offset", state.resourceOffset);
    const sort = state.sorts.resources;
    if (sort && RESOURCE_SERVER_SORTS.has(sort.key)) {
      parameters.set("sort", sort.key);
      parameters.set("order", sort.dir);
    }
    let result = aliasedItems(await api("/api/v1/resources?" + parameters.toString()));
    state.liveFilteredResources = result.items || [];
    state.liveResourceTotal = result.total ?? state.liveFilteredResources.length;
    if (!silent) render();
  } catch (error) {
    if (!silent) toast("Resource search failed", error.message);
  }
}
// Streamed lines and their severity counts for the selected window.
async function loadLogStream() {
  const parameters = new URLSearchParams({ limit: "1000" });
  if (state.logHistoryDays && state.logFrom) {
    parameters.set("from", new Date(state.logFrom).toISOString());
    if (state.logTo) parameters.set("to", new Date(state.logTo).toISOString());
  } else {
    parameters.set("minutes", String(state.logWindowMinutes || 60));
  }
  if (state.logTarget) parameters.set("nodeId", state.logTarget);
  try {
    const [lines, counters] = await Promise.all([
      api("/api/v1/logs/lines?" + parameters.toString()),
      api("/api/v1/logs/counters?" + parameters.toString()),
    ]);
    state.liveLogLines = lines.items || [];
    state.liveLogCounters = counters.items || [];
    state.logHistoryDays = counters.historyDays || 0;
    state.logHistoryDown = Boolean(lines.historyUnavailable || counters.historyUnavailable);
  } catch {
    state.liveLogLines = [];
    state.liveLogCounters = [];
  }
}

// The server puts machines ahead of processes under the cell cap, so the
// heatmap's nodes, VMs and containers are always in the payload.
function overviewQuery(groupType = state.groupBy) {
  const parameters = new URLSearchParams({
    groupType: groupType || "rack",
    cellLimit: "1000",
  });
  // Dashboard filters are applied where the heatmap renders, never sent to the
  // server: one payload feeds every page that reads it, so narrowing the
  // request would take cells away from pages the filter was never set on.
  return parameters.toString();
}

async function loadOverview(groupType = "rack") {
  try {
    state.liveOverview = await api("/api/v1/overview?" + overviewQuery(groupType));
    render();
  } catch (error) {
    toast("Overview refresh failed", error.message);
  }
}
// The audit page the chips and pager ask for. A chip, a page turn and the
// periodic refresh all fetch it; only the one asked last may land.
let auditAsked = 0;
function askAudit() {
  const ticket = ++auditAsked;
  const request = api(auditEventsQuery({ offset: state.auditOffset, actor: state.auditActor, action: state.auditAction }));
  return { request, current: () => ticket === auditAsked };
}
function showAudit(result) {
  state.liveAudit = result.items || [];
  state.auditOffset = result.offset ?? state.auditOffset;
  state.auditTotal = result.total ?? state.liveAudit.length;
}
async function loadAudit() {
  const { request, current } = askAudit();
  try {
    const result = await request;
    if (!current()) return;
    showAudit(result);
    render();
  } catch (error) {
    if (current()) toast("Audit refresh failed", error.message);
  }
}
// The inspection days the list shows. A sheet is the record of a day that has
// ended rather than live state, so the list is read when its page opens and
// again after a day is generated or signed off.
async function loadJudgementSheets() {
  try {
    const result = await api("/api/v1/judgement-sheets?limit=30");
    state.liveJudgementSheets = result.items || [];
  } catch (error) {
    toast("Judgement sheets refresh failed", error.message);
  }
}

// One day in full. Only the day asked for last may land: a reader clicking down
// the list must not have an earlier day's rows arrive over a later one.
let sheetAsked = 0;
async function loadJudgementSheet(date) {
  const ticket = ++sheetAsked;
  try {
    const result = await api(`/api/v1/judgement-sheets/${encodeURIComponent(date)}`);
    if (ticket === sheetAsked) state.judgementSheet = result;
  } catch (error) {
    if (ticket === sheetAsked) state.judgementSheet = null;
    throw error;
  }
}

// stepJudgementConfirm signs off the version of a day that was read, naming it
// by the generatedAt the sheet carried. A day judged again since then is a day
// this reader has not read: the server refuses it, and the console reads the
// day again so what is on screen is what a second press would sign.
async function stepJudgementConfirm(date, generatedAt, note) {
  try {
    return {
      confirmed: await api(`/api/v1/judgement-sheets/${encodeURIComponent(date)}/confirm`, {
        method: "POST",
        body: JSON.stringify({ generatedAt, note }),
      }),
    };
  } catch (error) {
    if (error.code !== "sheet_changed") throw error;
    await loadJudgementSheet(date);
    return { changed: true };
  }
}

// What a person found on the host, and what they chose to do about it. Apart
// from the dialog that collects it, so the body the server reads can be
// checked without a browser.
//
// An empty reading is refused here rather than sent: the record of why a
// half-finished recovery was let through is the whole point of the handover.
//
// The console offers the extension by this machine's clock. Where the server's
// clock says the run is out of time and this one does not, the refusal is not
// a dead end: the run is read again and the caller asks for the extension.
async function stepRunObservation(id, observation, choice, extendSeconds = 0) {
  const found = (observation || "").trim();
  if (!found) throw new Error("Say what you found before this is recorded");
  const seconds = Number(extendSeconds) || 0;
  try {
    return {
      observed: await api(`/api/v1/runbook-runs/${encodeURIComponent(id)}/observe`, {
        method: "POST",
        body: JSON.stringify({
          observation: found,
          choice,
          ...(seconds > 0 ? { extendSeconds: Math.trunc(seconds) } : {}),
        }),
      }),
    };
  } catch (error) {
    if (error.code !== "run_past_deadline") throw error;
    await loadRunbookRun(id).catch(() => {});
    return { pastDeadline: true };
  }
}

// One run in full. Only the run asked for last may land: an operator moving
// down the list must not have an earlier run's steps arrive over a later one.
// A failed read leaves the record it already had on screen and throws: the
// poll runs every three seconds against a live procedure, and one dropped
// request must not blank the steps an operator is reading mid-incident. The
// callers that opened the run clear it instead, so a link to a run that is
// gone says so rather than showing a stale one.
let runAsked = 0;
async function loadRunbookRun(id) {
  const ticket = ++runAsked;
  const run = await api(`/api/v1/runbook-runs/${encodeURIComponent(id)}`);
  if (ticket !== runAsked) return;
  state.selectedRunbookRun = run;
  await loadRecoveryRecord(run, ticket);
  if (ticket === runAsked) await loadFenceWords(run);
}

// The recovery record of a run that says what service it was about. Read beside
// the run rather than on its own poll, and only when the run has moved, because
// the record only changes when the run does. A read that fails leaves the run
// on screen: the record is what the run leaves behind, not what it is.
async function loadRecoveryRecord(run, ticket) {
  if (!run?.subject) {
    state.selectedRunbookRecord = null;
    return;
  }
  if (
    state.selectedRunbookRecord?.run?.id === run.id &&
    state.selectedRunbookRecord?.readAt === run.updatedAt
  )
    return;
  try {
    // The record is answered through the same export machinery every download
    // uses, so the JSON arrives in that envelope: one item, which is the record.
    const body = await api(`/api/v1/runbook-runs/${encodeURIComponent(run.id)}/record`);
    const record = (body?.items || [])[0];
    if (ticket === runAsked && record)
      state.selectedRunbookRecord = { ...record, readAt: run.updatedAt };
  } catch {
    // Left as it was; the run itself is what the page is for.
  }
}

// What a recovery button asks the server for: one built-in procedure, for one
// service, on one node. A diagnosis is about one service on one node, so the
// request carries exactly one target and the server refuses any more.
const recoveryRunRequest = (el) => ({
  runbookId: el.dataset.runbookId || "",
  targetIds: [el.dataset.resourceId || ""],
  service: el.dataset.serviceName || "",
});

// The run whose id a button carries: the one open on screen, else the list's.
const runbookRunOf = (id) =>
  state.selectedRunbookRun?.id === id
    ? state.selectedRunbookRun
    : (state.liveRunbookRuns || []).find((run) => run.id === id) || null;

// A run opens on its own page. The row's record is shown at once so the page
// is never blank, and the full record replaces it when it lands.
function openRunbookRun(id) {
  navTo(() => {
    state.selectedRunbookRunId = id;
    state.selectedRunbookRun = runbookRunOf(id);
    state.selectedRunbookRecord = null;
    state.selectedRunFenceWords = [];
    state.drReport = null;
    state.selectedResourceId = null;
    state.selectedResource = null;
    state.selectedAgentId = null;
    state.selectedIncidentId = null;
    state.judgementSheetDate = null;
  });
  loadRunbookRun(id)
    .catch((error) => {
      state.selectedRunbookRunId = null;
      state.selectedRunbookRun = null;
      state.selectedRunbookRecord = null;
      missingRecord("Run", error);
    })
    .finally(render);
}

// Opening a day from the list. Each day opens on its whole sheet with nothing
// unfolded, so the filter of the day before does not hide rows of this one.
function openJudgementSheet(date) {
  navTo(() => {
    state.judgementSheetDate = date;
    state.judgementSheet = null;
    state.judgementVerdict = "all";
    state.judgementExpanded = new Set();
    state.selectedResourceId = null;
    state.selectedResource = null;
    state.selectedAgentId = null;
    state.selectedIncidentId = null;
  });
  loadJudgementSheet(date)
    .catch((error) => {
      state.judgementSheetDate = null;
      missingRecord("Judgement sheet", error);
    })
    .finally(render);
}

// The snapshot days the list shows. A DR sheet is the record of a day that has
// been taken rather than live state, so the list is read when its page opens
// and again after a day is taken or signed off.
async function loadDrSheets() {
  try {
    const result = await api("/api/v1/dr-sheets?limit=30");
    state.liveDrSheets = result.items || [];
  } catch (error) {
    toast("DR sheets refresh failed", error.message);
  }
}

// One day in full. Only the day asked for last may land: a reader clicking down
// the list must not have an earlier day's groups arrive over a later one.
let drSheetAsked = 0;
async function loadDrSheet(date) {
  const ticket = ++drSheetAsked;
  try {
    const result = await api(`/api/v1/dr-sheets/${encodeURIComponent(date)}`);
    if (ticket === drSheetAsked) state.drSheet = result;
  } catch (error) {
    if (ticket === drSheetAsked) state.drSheet = null;
    throw error;
  }
}

// stepDrSheetConfirm signs off the snapshot of a day that was read, naming it
// by the generatedAt the sheet carried. A day taken again since then is a day
// this reader has not read: the server refuses it, and the console reads the
// day again so what is on screen is what a second press would sign.
async function stepDrSheetConfirm(date, generatedAt, note) {
  try {
    return {
      confirmed: await api(`/api/v1/dr-sheets/${encodeURIComponent(date)}/confirm`, {
        method: "POST",
        body: JSON.stringify({ generatedAt, note }),
      }),
    };
  } catch (error) {
    if (error.code !== "sheet_changed") throw error;
    await loadDrSheet(date);
    return { changed: true };
  }
}

// One group's plan, and the live declaration that goes with it. Only the group
// asked for last may land: a reader moving between groups must not have an
// earlier group's procedure arrive over a later one.
let failoverPlanAsked = 0;
async function loadFailoverPlan(groupId, kind) {
  const ticket = ++failoverPlanAsked;
  try {
    const result = await api(
      `/api/v1/protection-groups/${encodeURIComponent(groupId)}/failover-plan?kind=${encodeURIComponent(
        kind || "failover",
      )}`,
    );
    if (ticket !== failoverPlanAsked) return;
    state.failoverPlan = result;
    // The run the declaration went to, where it has one. It is read beside the
    // plan rather than on a poll of its own, because the failover and the plan
    // it is running are one reading: the steps come from the run and what each
    // one leaves behind comes from the plan, and a page holding one without the
    // other would be half an answer.
    const runId = result?.declaration?.runId;
    state.failoverRun = null;
    if (runId) {
      try {
        const run = await api(`/api/v1/runbook-runs/${encodeURIComponent(runId)}`);
        if (ticket === failoverPlanAsked) state.failoverRun = run;
      } catch (error) {
        // The plan is on screen and is what the reader came for. A run that
        // could not be read is said in a toast rather than taking the page
        // down with it.
        toast("The failover run could not be read", error.message);
      }
    }
  } catch (error) {
    if (ticket === failoverPlanAsked) state.failoverPlan = null;
    throw error;
  }
}

// Reading the plan again, after anything that could have changed it. The server
// refuses a start whose procedure no longer matches the one that was shown, so
// what is on screen after this is what a start would run.
async function refreshFailoverPlan() {
  if (!state.failoverGroupId) return;
  try {
    await loadFailoverPlan(state.failoverGroupId, state.failoverKind);
  } catch (error) {
    toast("Failover plan refresh failed", error.message);
  }
  render();
}

// Starting the failover a declaration authorises.
//
// The declaration is named rather than looked up, so that whoever starts a
// failover is starting the one they read. planFingerprint is the procedure they
// were shown, as the plan route answered it: the server compares it with the
// steps it is about to run and refuses where the two have parted, which is the
// one mistake that route will not make for somebody.
//
// A refused start is shown to the person and never swallowed. The plan is read
// again first, so that what is on screen when they read the refusal is the
// procedure a second press would run -- and then the error is rethrown, because
// a dialog that closed quietly on a plan that had changed would be the console
// deciding on its own that the change did not matter.
//
// The reread is a courtesy and may never replace the refusal. It redraws the
// page, and anything that throws while redrawing would otherwise surface in
// place of the reason the start was refused, leaving somebody looking at a
// rendering error where the words "the plan has changed" should have been. So
// it is allowed to fail and the original refusal is what is raised.
async function stepFailoverStart(plan, declaration) {
  try {
    return await api(`/api/v1/protection-groups/${encodeURIComponent(plan.groupId)}/failover`, {
      method: "POST",
      body: JSON.stringify({
        declarationId: declaration.id,
        kind: plan.kind,
        planFingerprint: plan.planFingerprint || "",
      }),
    });
  } catch (error) {
    if (error.code === "plan_changed") {
      try {
        await refreshFailoverPlan();
      } catch {
        // Said by the refusal itself, which is the thing worth reading.
      }
    }
    throw error;
  }
}

// Opening one group's plan.
function openFailoverPlan(groupId, kind) {
  navTo(() => {
    state.failoverGroupId = groupId;
    state.failoverPlan = null;
    state.failoverRun = null;
    state.failoverKind = kind || "failover";
    state.selectedResourceId = null;
    state.selectedResource = null;
    state.selectedAgentId = null;
    state.selectedIncidentId = null;
    state.judgementSheetDate = null;
    state.judgementSheet = null;
    state.drSheetDate = null;
    state.drSheet = null;
    state.drReport = null;
  });
  loadFailoverPlan(groupId, kind || "failover")
    .catch((error) => {
      state.failoverGroupId = null;
      missingRecord("failover plan", error);
    })
    .finally(render);
}

// One report. Only the one asked for last may land.
let drReportAsked = 0;
async function loadDrReport(wanted) {
  const ticket = ++drReportAsked;
  state.drReport = wanted;
  state.drReportBody = null;
  try {
    const body = await api(reportPath(wanted));
    if (ticket !== drReportAsked) return;
    state.drReportBody = body;
    // The period the server chose where none was asked for, so that the
    // address of the page names the days it shows.
    if (wanted.kind === "group") state.drReport = { ...wanted, from: body.from, to: body.to };
  } catch (error) {
    if (ticket === drReportAsked) state.drReport = null;
    throw error;
  }
}

function openDrReport(wanted) {
  navTo(() => {
    for (const key of [
      "drSheetDate",
      "drSheet",
      "failoverGroupId",
      "selectedRunbookRunId",
      "selectedResourceId",
      "selectedResource",
      "selectedAgentId",
      "selectedIncidentId",
      "judgementSheetDate",
      "judgementSheet",
    ])
      state[key] = null;
    state.drReport = wanted;
    state.drReportBody = null;
  });
  loadDrReport(wanted)
    .then(syncURL)
    .catch((error) => missingRecord("report", error))
    .finally(render);
}

// Opening a day from the list. Each day opens with nothing unfolded, so a group
// left open on one day does not hide the rest of the next.
function openDrSheet(date) {
  navTo(() => {
    state.drReport = null;
    state.drSheetDate = date;
    state.drSheet = null;
    state.drReadinessExpanded = new Set();
    state.liveDrills = {};
    state.selectedResourceId = null;
    state.selectedResource = null;
    state.selectedAgentId = null;
    state.selectedIncidentId = null;
    state.judgementSheetDate = null;
    state.judgementSheet = null;
  });
  loadDrSheet(date)
    .catch((error) => {
      state.drSheetDate = null;
      missingRecord("DR sheet", error);
    })
    .finally(render);
}

// A refresh that started earlier must not land after one that started later.
// Page actions and the periodic refresh both hydrate, so two are regularly in
// flight; the later one wins.
let hydrateGeneration = 0;
// Refreshes in flight, whoever started them. The automatic ones wait for these
// to finish: a refresh slower than the interval would otherwise start the next
// beside it, every one running slows the rest, and on a large fleet the
// console never stops asking.
let hydrating = 0;

// The open resource page renders from the record fetched when it opened, so a
// change that alters its health (a maintenance window) re-reads it.
async function refreshSelectedResource() {
  const id = state.selectedResource?.id;
  if (!id) return;
  try {
    const resource = aliased(await api(`/api/v1/resources/${encodeURIComponent(id)}`));
    if (state.selectedResource?.id === id) state.selectedResource = resource;
  } catch {
    // The list reload already ran; the page shows what it has.
  }
}

async function hydrate() {
  hydrating++;
  try {
    await refresh();
  } finally {
    hydrating--;
  }
}
function refreshInBackground() {
  if (!hydrating) hydrate();
}

// Every action the console can show, decided in one request.
async function permissionDecisions() {
  const checks = permissionChecks();
  const result = await api("/api/v1/access/evaluate-batch", {
    method: "POST",
    body: JSON.stringify({
      requests: checks.map((key) => {
        const [resource, action] = key.split(":");
        return { resource, action, resourcePath: state.scopePath };
      }),
    }),
  });
  const items = result.items || [];
  return Object.fromEntries(checks.map((key, i) => [key, items[i]?.allowed === true]));
}

// Processes are fetched when a page that lists them is drawn, and kept for a
// minute: there are tens of thousands, and the dashboard needs none of them.
let processesLoading = null;
function wantProcesses() {
  if (processesLoading || Date.now() - state.liveProcessesAt < 60000) return;
  processesLoading = apiCollection("/api/v1/resources?type=process", 1000)
    .then((result) => {
      state.liveProcesses = aliasedItems(result).items;
      render();
    })
    .catch(() => {})
    .finally(() => {
      // A failure waits out the same minute rather than retrying every draw.
      state.liveProcessesAt = Date.now();
      processesLoading = null;
    });
}

// The open agent's report in full, processes included. Fetched again when the
// summary shows a newer report than the one held.
let inventoryLoading = "";
function wantInventory(agentId) {
  if (inventoryLoading === agentId) return;
  const observedAt = state.liveInventories.find((x) => x.agentId === agentId)?.observedAt;
  const detail = state.inventoryDetail;
  if (detail?.agentId === agentId && detail.observedAt === observedAt) return;
  inventoryLoading = agentId;
  api(`/api/v1/agents/${encodeURIComponent(agentId)}/inventory`)
    .then((report) => {
      state.inventoryDetail = { agentId, report, observedAt };
      render();
    })
    .catch(() => {
      state.inventoryDetail = { agentId, report: null, observedAt };
    })
    .finally(() => {
      inventoryLoading = "";
    });
}

async function refresh() {
  const generation = ++hydrateGeneration;
  const superseded = () => generation !== hydrateGeneration;
  const audit = askAudit();
  try {
    let [
      agents,
      inventories,
      resources,
      serverGroups,
      memberships,
      relations,
      metrics,
      metricSeries,
      overviewData,
      serverAlerts,
      incidents,
      roles,
      scopes,
      bindings,
      operations,
      rules,
	      silences,
	      inhibitions,
	      notificationChannels,
	      notificationRoutes,
	      notificationDeliveries,
	      runbooks,
      executions,
      terminals,
      auditEvents,
      rollout,
      users,
      teams,
      sites,
      protectionGroups,
      criteriaProfiles,
      unprotectedServices,
      drReadiness,
      powerControllers,
      runbookRuns,
      utilization,
    ] = await Promise.all([
      api("/api/v1/agents"),
      api("/api/v1/inventories?summary=true"),
      // The server caps a page at 1000. Every page costs it a pass over the
      // whole fleet, so fewer, larger pages are the cheaper way to the same rows.
      apiCollection("/api/v1/resources?excludeTypes=process", 1000),
      api("/api/v1/groups"),
      api("/api/v1/memberships"),
      api("/api/v1/relations?excludeTypes=process"),
      api("/api/v1/metrics/summary"),
      api(
        `/api/v1/metrics/timeseries?minutes=${state.metricMinutes}&bucketSeconds=${state.metricMinutes >= 360 ? 300 : 60}`,
      ),
      api("/api/v1/overview?" + overviewQuery()),
      apiCollection("/api/v1/alerts"),
      api("/api/v1/incidents"),
      api("/api/v1/roles"),
      api("/api/v1/scopes"),
      api("/api/v1/role-bindings"),
      api("/api/v1/operations"),
      api("/api/v1/alert-rules"),
	      api("/api/v1/alert-silences"),
	      api("/api/v1/alert-inhibitions"),
	      api("/api/v1/notification-channels"),
	      api("/api/v1/notification-routes"),
	      api("/api/v1/notification-deliveries"),
	      api("/api/v1/runbooks"),
      api("/api/v1/runbook-executions"),
      api("/api/v1/terminal-sessions"),
      audit.request,
      api("/api/v1/agents/rollout"),
      // Users, teams and sites need their read permission; others see none.
      api("/api/v1/users").catch(() => ({})),
      api("/api/v1/teams").catch(() => ({})),
      api("/api/v1/sites").catch(() => ({})),
      // Protection groups and the standards their targets come from each need
      // their own read permission, as do the fleet's services. The services
      // asked for are the ones that hold data and no group protects, which is
      // the question the protection groups page opens with.
      api("/api/v1/protection-groups").catch(() => ({})),
      api("/api/v1/criteria-profiles").catch(() => ({})),
      api("/api/v1/services?stateful=yes&group=none").catch(() => ({})),
      // What the readiness engine last judged of each group, read beside the
      // groups themselves because every page that shows a group shows its
      // verdict. It needs the same read permission the groups do.
      api("/api/v1/dr-readiness").catch(() => ({})),
      // The management controller beside each server. It needs the fencing read
      // permission, so an identity without it sees none rather than an error.
      api("/api/v1/power-controllers").catch(() => ({})),
      api("/api/v1/runbook-runs").catch(() => ({})),
      api("/api/v1/utilization").catch(() => null),
    ]);
    if (superseded()) return;
    state.liveAgents = agents.items || [];
    state.liveRollout = rollout || null;
    state.liveInventories = inventories.items || [];
    state.liveResources = aliasedItems(resources).items;
    // Re-apply the active filter and page so auto-refresh preserves them.
    await loadResources(state.query, true);
    state.liveGroups = serverGroups.items || [];
    state.liveMemberships = memberships.items || [];
    state.liveRelations = relations.items || [];
    state.liveMetrics = metrics;
    state.liveMetricSeries = metricSeries.items || [];
    state.liveMetricSeriesLoading = Boolean(metricSeries.loading);
    state.liveOverview = overviewData;
    state.liveAlerts = serverAlerts.items || [];
    state.liveIncidents = incidents.items || [];
    state.liveRoles = roles.items || [];
    state.liveScopes = scopes.items || [];
    state.liveBindings = bindings.items || [];
    state.liveUsers = users.items || [];
    state.liveTeams = teams.items || [];
    state.liveSites = sites.items || [];
    state.liveProtectionGroups = protectionGroups.items || [];
    state.liveCriteriaProfiles = criteriaProfiles.items || [];
    state.liveUnprotectedServices = {
      items: unprotectedServices.items || [],
      total: unprotectedServices.total || 0,
      unknownNodes: unprotectedServices.unknownNodes || 0,
    };
    state.liveDrReadiness = { items: drReadiness.items || [] };
    state.livePowerControllers = powerControllers.items || [];
    state.liveRunbookRuns = runbookRuns.items || [];
    state.liveBatches = await api("/api/v1/operation-batches")
      .then((r) => r.items || [])
      .catch(() => []);
    if (superseded()) return;
    state.liveOperations = operations.items || [];
    state.liveAlertRules = rules.items || [];
    state.metricCatalog = rules.metrics || [];
    state.reportedMetrics = rules.reportedMetrics || [];
    state.reportedServices = rules.reportedServices || [];
    state.reportedProcesses = rules.reportedProcesses || [];
    state.reportedPorts = rules.reportedPorts || [];
    state.reportedMounts = rules.reportedMounts || [];
	    state.liveAlertSilences = silences.items || [];
	    state.liveAlertInhibitions = inhibitions.items || [];
	    state.liveNotificationChannels = notificationChannels.items || [];
	    state.liveNotificationRoutes = notificationRoutes.items || [];
	    state.liveNotificationDeliveries = notificationDeliveries.items || [];
	    state.liveRunbooks = runbooks.items || [];
    state.liveExecutions = executions.items || [];
    state.liveTerminals = terminals.items || [];
    connectTerminalStream();
    if (audit.current()) showAudit(auditEvents);
    state.liveUtilization = utilization;
    // Asked only once the reads above were answered: a session that ended
    // fails them first, and a question asked without one is an audited 401.
    const decisions = await permissionDecisions().catch(() => state.permissions);
    if (superseded()) return;
    state.permissions = decisions;
  } catch {
    // Reachability is settled by api() per call; a refused panel is not an outage.
  }
  if (state.selectedResourceId)
    await loadResourceDetail(state.selectedResourceId);
  if (state.page === "logs" && LOG_SCOPES[state.logSource]) await loadLogStream();
  // Only the list moves on its own: a generated day appears, and a colleague's
  // confirmation shows up. The open day is a finished record, re-read when the
  // reader acts on it.
  if (state.page === "judgement-sheets" && !state.judgementSheetDate) await loadJudgementSheets();
  if (state.selectedRunbookRunId)
    await loadRunbookRun(state.selectedRunbookRunId).catch(() => {});
  render();
}
document.documentElement.lang = getLang();
applyTheme(getTheme());
boot();
setInterval(() => {
  if (state.auth?.authenticated && state.apiOnline) connectTerminalStream();
}, 3000);

// The log stream refreshes faster than the rest of the console, and only while
// it is on screen: a login should appear seconds after it happens, and the
// general refresh below is too slow to read as live.
setInterval(async () => {
  if (!state.auth?.authenticated || !state.apiOnline) return;
  if (state.page !== "logs" || !LOG_SCOPES[state.logSource]) return;
  if (document.hidden || document.querySelector(".modal")) return;
  // Re-rendering under a focused control would take the caret with it.
  const active = document.activeElement;
  if (active && ["INPUT", "TEXTAREA", "SELECT"].includes(active.tagName)) return;
  await loadLogStream();
  render();
}, 3000);

// A run in progress refreshes at the same pace, and only while it is the page
// on screen: an operator watching a procedure has to see a step change when it
// changes, not up to ten seconds later. A finished run never moves again.
setInterval(async () => {
  if (!state.auth?.authenticated || !state.apiOnline) return;
  if (!state.selectedRunbookRunId || !runIsLive(state.selectedRunbookRun)) return;
  if (document.hidden || document.querySelector(".modal")) return;
  const active = document.activeElement;
  if (active && ["INPUT", "TEXTAREA", "SELECT"].includes(active.tagName)) return;
  await loadRunbookRun(state.selectedRunbookRunId).catch(() => {});
  render();
}, 3000);

// Auto-refresh in place. Skipped while a modal is open, the tab is hidden, or
// a field has focus.
setInterval(() => {
  if (!state.auth?.authenticated) return;
  if (document.hidden || document.querySelector(".modal")) return;
  let active = document.activeElement;
  if (active && ["INPUT", "TEXTAREA", "SELECT"].includes(active.tagName)) return;
  refreshInBackground();
}, 10000);

// A tab returning to the front refreshes rather than waiting out the interval.
document.addEventListener("visibilitychange", () => {
  if (document.hidden || !state.auth?.authenticated) return;
  if (document.querySelector(".modal")) return;
  refreshInBackground();
});

async function boot() {
  sessionEnded = false;
  try {
    historyDepth = 0;
    history.replaceState({ depth: 0 }, "");
  } catch {}
  try {
    state.auth = await api("/api/v1/auth/me");
  } catch {
    state.auth = { authenticated: false };
  }
  if (!state.auth.authenticated) {
    renderLogin();
    return;
  }
  if (state.auth.subject) state.subject = state.auth.subject;
  // The scope every request names, taken from the ones this identity holds; a
  // remembered choice is kept while it is still among them.
  const held = Array.isArray(state.auth.scopePaths) ? state.auth.scopePaths : [];
  let remembered = null;
  try {
    remembered = localStorage.getItem("kv-scope");
  } catch {}
  state.scopePath = held.includes(remembered) ? remembered : held[0] || "*";
  // Route from the address bar before the first paint.
  await applyLocation();
  render();
  hydrate();
}

let resizeTimer;
window.addEventListener("resize", () => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => {
    // A narrower window is a narrower pty: the far side re-wraps its output.
    sendTerminalSize(terminalSocket);
  }, 300);
});

function renderLogin(message = "") {
  setHTML(
    $("#app"),
    `<div class="login-screen"><form class="login-card" id="login-form">
      <div class="login-brand"><span class="brand-mark">KV</span> KloudView</div>
      <div class="login-sub">Sign in to the operations console</div>
      <div class="form-row"><label>USERNAME</label><input id="login-username" autocomplete="username" autofocus></div>
      <div class="form-row"><label>PASSWORD</label><input id="login-password" type="password" autocomplete="current-password"></div>
      <div class="login-error">${escapeHTML(message)}</div>
      <button class="btn btn-primary" type="submit" style="width:100%">Sign in</button>
    </form></div>`,
  );
  $("#login-form").onsubmit = async (event) => {
    event.preventDefault();
    try {
      await api("/api/v1/auth/login", {
        method: "POST",
        body: JSON.stringify({
          username: $("#login-username").value,
          password: $("#login-password").value,
        }),
      });
      boot();
    } catch {
      renderLogin("Invalid username or password");
    }
  };
}
