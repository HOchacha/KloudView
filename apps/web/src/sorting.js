import { escapeHTML } from "./ui.js";

// Click-to-sort table headers, one mechanism for every list.
//
// A table is described once, as columns: { key, label, value, num, className }.
// `value(row)` is what the column sorts by -- a number for figures (bytes, not
// the formatted size), text otherwise, and null when the row has no value. A
// list the server sorts marks its columns `sorts: true` instead. A column with
// neither is shown but does not sort, and its label may be markup (a pick-all
// box). A sort is { key, dir } with dir "asc" or "desc"; null is the table's
// own order.

// A header click walks ascending, descending, then back to no sort.
export function nextSort(current, key) {
  if (current?.key !== key) return { key, dir: "asc" };
  return current.dir === "asc" ? { key, dir: "desc" } : null;
}

const isMissing = (value) =>
  value === null || value === undefined || value === "" || value === "—" || Number.isNaN(value);

const collator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

// Missing values come last in both directions: "not sampled" is not the
// smallest reading, and not the largest either.
export function compareValues(a, b, dir = "asc") {
  const missingA = isMissing(a);
  const missingB = isMissing(b);
  if (missingA || missingB) return missingA === missingB ? 0 : missingA ? 1 : -1;
  const order =
    typeof a === "number" && typeof b === "number" ? a - b : collator.compare(String(a), String(b));
  return dir === "desc" ? -order : order;
}

// The rows in the sort's order; equal values keep the order they came in.
// Each row's value is read once, not once per comparison.
export function sortRows(rows, sort, columns) {
  const value = sort && columns.find((column) => column.key === sort.key)?.value;
  if (!value) return rows;
  return rows
    .map((row) => ({ row, value: value(row) }))
    .sort((a, b) => compareValues(a.value, b.value, sort.dir))
    .map((entry) => entry.row);
}

// Health and severity sort by how bad they are. Unknown is no reading.
const HEALTH_RANK = { healthy: 0, maintenance: 0.5, warning: 1, critical: 2 };
const SEVERITY_RANK = { info: 0, warning: 1, critical: 2 };
export const healthRank = (health) => HEALTH_RANK[health] ?? null;
export const severityRank = (severity) => SEVERITY_RANK[severity] ?? null;
// Timestamps sort as instants; a missing one parses to NaN, which is missing.
export const instant = (value) => (value ? Date.parse(value) : null);

// A Go duration such as "90s" or "1h30m" in seconds, so "5m" sorts after
// "90s"; anything else is no value.
const DURATION_UNITS = { h: 3600, m: 60, s: 1, ms: 0.001 };
export function durationSeconds(value) {
  const text = String(value ?? "");
  if (!/^(\d+(\.\d+)?(h|ms|m|s))+$/.test(text)) return null;
  let seconds = 0;
  for (const [, amount, unit] of text.matchAll(/(\d+(?:\.\d+)?)(h|ms|m|s)/g)) seconds += Number(amount) * DURATION_UNITS[unit];
  return seconds;
}

const ARIA = { asc: "ascending", desc: "descending" };
const ARROW = { asc: "▲", desc: "▼" };

// The header row. A sortable header is a button, so it takes focus and Enter,
// and the cell carries aria-sort for screen readers.
export function sortHead(table, sort, columns) {
  return columns
    .map(({ key, label, value, sorts, num, className = "" }) => {
      const classes = [className, num ? "num" : ""].filter(Boolean).join(" ");
      const cls = classes ? ` class="${classes}"` : "";
      if (!value && !sorts) return `<th${cls}>${escapeHTML(label)}</th>`;
      const dir = sort?.key === key ? sort.dir : "";
      return `<th${cls} aria-sort="${ARIA[dir] || "none"}"><button type="button" class="sort-head${dir ? " sorted" : ""}" data-sort-table="${escapeHTML(table)}" data-sort-key="${escapeHTML(key)}">${escapeHTML(label)}<span class="sort-arrow" aria-hidden="true">${ARROW[dir] || "↕"}</span></button></th>`;
    })
    .join("");
}
