import { formatTime, getLang } from "./i18n.js";
import { navPage } from "./navigation.js";
import { getTheme } from "./theme.js";
import { escapeHTML, pageOf, PAGE_SIZE } from "./ui.js";

// Feather-style inline SVG icon set (currentColor stroke, no external deps).
const ICON_PATHS = {
  overview:
    '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/>',
  alerting:
    '<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>',
  incidents:
    '<path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>',
  infra:
    '<rect x="2" y="2" width="20" height="8" rx="2"/><rect x="2" y="14" width="20" height="8" rx="2"/><line x1="6" y1="6" x2="6.01" y2="6"/><line x1="6" y1="18" x2="6.01" y2="18"/>',
  groups:
    '<path d="M12 2 3 7l9 5 9-5-9-5z"/><path d="M3 17l9 5 9-5"/><path d="M3 12l9 5 9-5"/>',
  inventory:
    '<path d="M8 4H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-2"/><rect x="8" y="2" width="8" height="4" rx="1"/><line x1="8" y1="11" x2="16" y2="11"/><line x1="8" y1="15" x2="14" y2="15"/>',
  fleet:
    '<rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><line x1="9" y1="1" x2="9" y2="4"/><line x1="15" y1="1" x2="15" y2="4"/><line x1="9" y1="20" x2="9" y2="23"/><line x1="15" y1="20" x2="15" y2="23"/><line x1="20" y1="9" x2="23" y2="9"/><line x1="20" y1="14" x2="23" y2="14"/><line x1="1" y1="9" x2="4" y2="9"/><line x1="1" y1="14" x2="4" y2="14"/>',
  terminal:
    '<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>',
  runbooks:
    '<circle cx="12" cy="12" r="10"/><polygon points="10 8 16 12 10 16 10 8"/>',
  jobs: '<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/>',
  access: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>',
  audit:
    '<path d="M3 3v5h5"/><path d="M3.05 13A9 9 0 1 0 6 5.3L3 8"/><path d="M12 7v5l4 2"/>',
  settings:
    '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>',
  notifications:
    '<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>',
  download:
    '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/>',
  activity: '<polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/>',
};

export function icon(name) {
  const path = ICON_PATHS[name];
  if (!path) return "";
  return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${path}</svg>`;
}

export function renderShell(content, state, navigation) {
  const label = (name) => `<span class="nav-text">${escapeHTML(name)}</span>`;
  const current = navPage(state);
  const navigationHTML = navigation
    .map((item) => {
      if (item.label) return `<div class="nav-label">${escapeHTML(item.label)}</div>`;
      const active =
        current === item.page ||
        (item.tabs && item.tabs.some((t) => t[0] === current));
      return `<button class="nav-item ${active ? "active" : ""}" data-page="${escapeHTML(item.page)}"><span class="nav-icon">${icon(item.icon)}</span>${label(item.name)}${item.badge ? `<span class="nav-badge">${escapeHTML(item.badge)}</span>` : ""}</button>`;
    })
    .join("");
  const sidebarLabel = state.sidebarCollapsed ? "Open" : "Close";
  const pending = (state.liveAlerts || []).filter(
    (alert) => alert.status !== "resolved" && alert.status !== "silenced",
  );
  const unread = pending.length;
  const unreadCritical = pending.some((alert) => alert.severity === "critical");
  return `<div class="app ${state.sidebarCollapsed ? "sidebar-collapsed" : ""} ${state.mobileSidebarOpen ? "mobile-sidebar-open" : ""}"><aside class="sidebar"><div class="brand"><span class="brand-mark">KV</span> KloudView</div>
  ${navigationHTML}
  <div class="sidebar-foot">${
    state.userMenuOpen
      ? `<div class="menu-backdrop" data-action="close-user-menu"></div><div class="user-menu"><button class="user-menu-item" data-action="edit-profile">Edit profile</button><button class="user-menu-item" data-action="settings">Console settings</button>${state.auth?.source === "session" ? `<button class="user-menu-item danger" data-action="logout">Logout</button>` : `<button class="user-menu-item" data-action="show-login">Login</button>`}</div>`
      : ""
  }<button class="user-trigger ${state.userMenuOpen ? "open" : ""}" data-action="user-menu" aria-haspopup="true" aria-expanded="${state.userMenuOpen ? "true" : "false"}"><div class="avatar">${escapeHTML((state.auth?.user?.displayName || state.auth?.subject || "KV").slice(0, 2).toUpperCase())}</div><div class="user-id"><span class="user-name">${escapeHTML(state.auth?.user?.displayName || state.auth?.subject || "Not signed in")}</span><small>${state.auth?.source === "session" ? "Signed in" : "Header identity"}</small></div><span class="user-caret">⌄</span></button></div></aside>
  <main class="main"><header class="topbar"><button class="icon-btn sidebar-toggle" data-action="toggle-sidebar" title="${sidebarLabel} sidebar" aria-label="${sidebarLabel} sidebar">☰</button>${state.navStack && state.navStack.length ? `<button class="btn btn-sm topbar-back" data-action="nav-back" title="Back" aria-label="Back"><span data-i18n-skip>←</span> Back</button>` : ""}<div class="search"><input id="global-search" placeholder="Search resources…" aria-label="Search resources" value="${escapeHTML(state.searchDraft)}"><span class="key">⌘ K</span></div><div class="top-actions"><span class="live ${state.apiOnline ? "" : "stale"}" title="${state.lastSyncAt ? `Last update ${formatTime(state.lastSyncAt)}` : "Waiting for the first update"}">${state.apiOnline ? "LIVE" : "OFFLINE"}</span><button class="icon-btn" data-action="toggle-theme" title="Theme" aria-label="Theme">${getTheme() === "light" ? "☾" : "☀"}</button><button class="icon-btn lang-toggle" data-action="toggle-lang" title="Language" aria-label="Language">${getLang() === "ko" ? "한" : "EN"}</button>${/* A bell with nothing on it gives no reason to press it; the count is the
      whole point of the control. */ ""}<button class="icon-btn notif-btn" data-action="notifications" aria-label="Notifications">${icon("notifications")}${unread ? `<span class="notif-dot ${unreadCritical ? "critical" : ""}">${unread > 9 ? "9+" : unread}</span>` : ""}</button></div></header><section class="content">${content}</section></main></div>`;
}

// verbatim marks a title carrying somebody's data - a hostname, an incident
// name - which is shown as typed rather than Title Cased.
export function pageHead(title, subtitle, actions = "", verbatim = false) {
  return `<div class="page-head"><div><h1 class="page-title${verbatim ? " verbatim" : ""}">${title}</h1><div class="page-sub">${subtitle}</div></div><div class="head-actions">${actions}</div></div>`;
}

// `meter` turns the tile into a capacity gauge: a fill proportional to the
// value with a tick at the saturation threshold, so "is this full?" is
// answered by shape before the number is read.
export function kpi(label, value, footer, className = "", glow = "", meter = null) {
  const gauge =
    meter == null
      ? ""
      : `<div class="kpi-meter"><i style="width:${Math.max(0, Math.min(100, Number(meter) || 0))}%"></i><b style="left:85%"></b></div>`;
  return `<div class="kpi" style="--glow:${glow}"><div class="kpi-label">${label}</div><div class="kpi-value ${className}">${value}</div>${gauge}<div class="kpi-foot">${footer}</div></div>`;
}

export function card(title, body, tools = "", className = "") {
  return `<div class="card ${className}"><div class="card-head"><div class="card-title">${title}</div>${tools ? `<div class="card-tools">${tools}</div>` : ""}</div>${body}</div>`;
}

// The audit log's filters, applied by the server. People is the default:
// agents' and unauthenticated callers' events are there when asked for.
const AUDIT_ACTORS = [
  ["people", "People"],
  ["agent", "Agents"],
  ["anonymous", "Unauthenticated"],
  ["", "Everyone"],
];
const AUDIT_ACTIONS = [
  ["", "Any action"],
  ["POST", "POST"],
  ["PUT", "PUT"],
  ["DELETE", "DELETE"],
];

// The query for the audit page the filter bar shows. Every fetch of the page
// builds it here, so the rows always match the chips that are lit.
export function auditEventsQuery({ offset = 0, actor = "", action = "" }) {
  const parameters = new URLSearchParams({ limit: PAGE_SIZE, offset });
  if (actor) parameters.set("actor", actor);
  if (action) parameters.set("action", action);
  return "/api/v1/audit-events?" + parameters.toString();
}

export function auditFilterBar(actor, action) {
  const chip = (attribute, current, [value, label]) =>
    `<button class="filter-chip ${value === current ? "active" : ""}" data-${attribute}="${escapeHTML(value)}">${escapeHTML(label)}</button>`;
  return `<div class="filterbar">${AUDIT_ACTORS.map((choice) => chip("audit-actor", actor, choice)).join("")}<span class="filter-divider"></span>${AUDIT_ACTIONS.map((choice) => chip("audit-action", action, choice)).join("")}</div>`;
}

// A checkbox list with a text filter, one chip per kind present, and a
// "Selected" chip to review what is ticked. Rows are hidden rather than
// rebuilt, so a tick survives any filter. Ticked rows lead the list.
// items: { value, title, sub, kind, text, checked, order }; kinds: [[kind, label]].
//
// `order` adds a number beside the tick, for a list whose items carry a
// position as well as a choice: a recovery's start order. It is left out
// where an item has none, and the checkbox stays the row's first input, which
// is the one the filter reads.
export function checkPicker(name, items, kinds = [], opts = {}) {
  if (!items.length)
    return `<div class="muted">${escapeHTML(opts.empty || "Nothing to choose from")}</div>`;
  const sorted = [...items.filter((i) => i.checked), ...items.filter((i) => !i.checked)];
  const present = kinds.filter(([kind]) => items.some((i) => i.kind === kind));
  const chips =
    present.length > 1
      ? `<button type="button" class="filter-chip active" data-picker-kind="">All ${items.length}</button>${present
          .map(
            ([kind, label]) =>
              `<button type="button" class="filter-chip" data-picker-kind="${escapeHTML(kind)}">${escapeHTML(label)} ${items.filter((i) => i.kind === kind).length}</button>`,
          )
          .join("")}`
      : "";
  const rows = sorted
    .map(
      (i) =>
        `<label class="relation-node member-option" data-picker-row data-kind="${escapeHTML(i.kind || "")}" data-text="${escapeHTML(String(i.text || i.title).toLowerCase())}"><input type="checkbox" value="${escapeHTML(i.value)}" ${i.checked ? "checked" : ""}><div><b data-i18n-skip>${escapeHTML(i.title)}</b><div class="muted mono" data-i18n-skip>${escapeHTML(i.sub || "")}</div></div>${i.order === undefined ? "" : `<input type="number" class="mono picker-order" data-picker-order min="1" max="9999" value="${Number(i.order) || 1}" aria-label="${escapeHTML(opts.orderLabel || "Order")}" title="${escapeHTML(opts.orderLabel || "Order")}">`}</label>`,
    )
    .join("");
  return `<div class="check-picker" data-picker="${escapeHTML(name)}"><div class="filterbar member-filter"><input data-picker-search placeholder="${escapeHTML(opts.placeholder || "Filter by name, type, or id…")}" autocomplete="off">${chips}<button type="button" class="filter-chip" data-picker-only>Selected</button><span class="result-count" data-picker-count></span></div><div class="member-list scroll-list">${rows}</div></div>`;
}

// Whether a picker row shows. "Selected" reviews every tick, so it sets the
// text and kind filters aside rather than narrowing them further.
export function pickerRowShown(row, { kind = "", query = "", onlyPicked = false }) {
  if (onlyPicked) return row.checked;
  return (!kind || row.kind === kind) && (!query || row.text.includes(query));
}

// The bar under a paged list. `kind` names the list to the click handler. The
// page field jumps straight to a page, so a list thousands of pages long needs
// no row of thousands of buttons, and the bar is the same width at any length.
export function pager(kind, offset, total) {
  const p = pageOf(offset, total);
  const step = (to, glyph, label, off) =>
    `<button class="btn btn-sm pager-step" data-pager="${escapeHTML(kind)}" data-page-to="${p.at(to)}" aria-label="${label}" title="${label}" ${off ? "disabled" : ""}>${glyph}</button>`;
  return `<nav class="pagination" aria-label="Pages"><span class="mono muted pager-range">${p.first}–${p.last} of ${escapeHTML(total)}</span>${step(1, "«", "First page", p.page === 1)}${step(p.page - 1, "‹", "Previous page", p.page === 1)}<span class="pager-jump"><input type="number" class="mono" inputmode="numeric" min="1" max="${p.pages}" value="${p.page}" data-pager-input="${escapeHTML(kind)}" data-total="${escapeHTML(total)}" aria-label="Page number" title="Page number"><span class="mono muted">/ ${p.pages}</span></span>${step(p.page + 1, "›", "Next page", p.page === p.pages)}${step(p.pages, "»", "Last page", p.page === p.pages)}</nav>`;
}
