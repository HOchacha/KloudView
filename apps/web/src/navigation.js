// Sidebar navigation. Multi-page sections expose their pages as in-page tabs.
export const nav = [
  { page: "overview", icon: "overview", name: "Dashboard" },

  { label: "Issues" },
  {
    page: "dr-readiness",
    icon: "audit",
    name: "DR readiness",
    tabs: [
      ["dr-readiness", "DR readiness"],
      ["dr-sheets", "Daily DR sheets"],
    ],
  },
  { page: "alerts", icon: "alerting", name: "Alerts" },
  { page: "incidents", icon: "incidents", name: "Incidents" },
  { page: "judgement-sheets", icon: "audit", name: "Judgement sheets" },

  { label: "Infrastructure" },
  { page: "infra-map", icon: "infra", name: "Infrastructure Map" },
  { page: "infrastructure", icon: "inventory", name: "Resources" },
  { page: "sites", icon: "groups", name: "Sites" },
  { page: "protection-groups", icon: "groups", name: "Protection groups" },
  { page: "power-fencing", icon: "access", name: "Power fencing" },
  { page: "utilization", icon: "activity", name: "Utilization" },
  { page: "logs", icon: "audit", name: "Logs" },
  { page: "fleet", icon: "fleet", name: "Agents" },

  { label: "Operations" },
  { page: "terminal", icon: "terminal", name: "Remote shell" },
  { page: "runbooks", icon: "runbooks", name: "Automations" },
  { page: "runbook-runs", icon: "jobs", name: "Runs" },
  { page: "jobs", icon: "jobs", name: "Task history" },

  { label: "Settings" },
  {
    page: "users",
    icon: "access",
    name: "User Management",
    tabs: [
      ["users", "Users"],
      ["teams", "Teams"],
      ["roles", "Roles"],
      ["scopes", "Scopes"],
      ["bindings", "Role bindings"],
    ],
  },
  {
    page: "groups",
    icon: "groups",
    name: "Group Management",
    tabs: [
      ["groups", "Node groups"],
      ["dynamic-groups", "Dynamic groups"],
      ["tags", "Tags"],
    ],
  },
  {
    page: "unmanaged",
    icon: "infra",
    name: "Unmanaged",
    tabs: [["unmanaged", "Unmanaged resources"]],
  },
  {
    page: "alert-rules",
    icon: "alerting",
    name: "Alerting",
    tabs: [
      ["alert-rules", "Alert rules"],
      ["notification-routing", "Alert delivery"],
    ],
  },
  { page: "audit", icon: "audit", name: "Audit log" },
];

// A record opened on its own page sits under the section that lists its kind,
// however it was reached, so a reload or a pasted link marks the same item a
// click does. Listed in the order the console picks a page when several are set.
export const detailSections = [
  ["selectedIncidentId", "incidents"],
  ["selectedAgentId", "fleet"],
  ["selectedResourceId", "infrastructure"],
  ["judgementSheetDate", "judgement-sheets"],
  ["drSheetDate", "dr-readiness"],
  ["drReport", "dr-readiness"],
  ["failoverGroupId", "protection-groups"],
  ["selectedRunbookRunId", "runbook-runs"],
];

// The sidebar page the current route belongs to.
export function navPage(route) {
  const detail = detailSections.find(([key]) => route[key]);
  return detail ? detail[1] : route.page;
}
