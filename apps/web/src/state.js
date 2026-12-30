export const state = {
  subject: localStorage.getItem("kv-subject") || "admin",
  // Set at sign-in from the scopes the identity holds.
  scopePath: "*",
  page: "overview",
  groupBy: "rack",
  metric: "cpu",
  heatmapType: "node",
  // Whether the operator chose that tier themselves. Until they do, the
  // heatmap opens on one that has something in it.
  heatmapTypePinned: false,
  metricMinutes: 60,
  overviewHealth: "all",
  overviewGroup: "all",
  anomaliesOnly: false,
  selectedResourceId: null,
  selectedResource: null,
  selectedAgentId: null,
  selectedIncidentId: null,
  incidentEvents: [],
  resourceMetrics: [],
  // What the selected node's rules watch on it: { items, observedAt }.
  resourceWatches: { items: [], observedAt: null },
  // What the selected node runs, as its agent discovered it:
  // { resourceId, items, observedAt, status, truncated }. Only status "ok" is
  // an answer; with any other status, or none at all because nothing has been
  // read yet, the services table falls back to the units in the last
  // inventory and says why.
  resourceServices: { items: [], observedAt: null, status: "", truncated: false },
  detailTab: "summary",
  agentTab: "hardware",
  subFilter: "",
  subQuery: "",
  activeTerminalTab: null,
  // How much of the docked shell is showing: "collapsed" (a bar in the
  // corner), "open", or "max". Collapsed at rest, so the panel never sits on
  // top of the page underneath.
  terminalDock: "collapsed",
  query: "",
  // Typed in the topbar but not yet submitted; kept so a re-render keeps it.
  searchDraft: "",
  resourceType: "",
  resourceHealth: "",
  resourceLifecycle: "",
  metricRange: "",
  resourceOffset: 0,
  pager: {},
  alerts: 7,
  sidebarCollapsed: localStorage.getItem("kv-sidebar") === "collapsed",
  mobileSidebarOpen: false,
  navStack: [],
  userMenuOpen: false,
  mapGroupBy: "",
  mapQuery: "",
  mapLoad: "all",
  mapExpanded: new Set(),
  liveAgents: [],
  liveRollout: null,
  liveInventories: [],
  liveResources: [],
  // Processes are most of a fleet and only a few pages show them, so they are
  // loaded apart from the rest, when one of those pages is open.
  liveProcesses: [],
  liveProcessesAt: 0,
  // The full inventory report of the agent whose page is open; the list
  // carries reports without their process lists.
  inventoryDetail: null,
  liveFilteredResources: [],
  liveResourceTotal: 0,
  liveRelations: [],
  liveGroups: [],
  liveMemberships: [],
  liveMetrics: null,
  liveMetricSeries: [],
  liveOverview: null,
  liveUtilization: null,
  utilFilter: "all",
  utilQuery: "",
  // Utilization > Network: the breakdown, the group it is narrowed to and
  // the node opened in it.
  liveNetwork: null,
  netGroup: "",
  netFocus: "",
  utilTab: "nodes",
  // Each table's header sort, by table: { key, dir }. A table not here is in
  // its own order.
  sorts: {},
  alertFilter: "all",
  // Alerts picked to become one incident, held by id so the choice survives
  // filtering, paging and the periodic refresh.
  alertsPicked: [],
  resourcesPicked: [],
  agentsPicked: [],
  incidentFilter: "all",
  opQuery: "",
  opStatus: "all",
  execQuery: "",
  execFilter: "all",
  terminalQuery: "",
  terminalFilter: "all",
  logTarget: "",
  logSource: "live",
  logLevel: "all",
  // What a read asks the node for: which half of its journal, and which
  // severity band. The live view carries named senders, so neither is a
  // question it can answer.
  logReadSource: "host",
  logBand: "",
  // Lines picked out of a read, held by their own text so a choice survives
  // paging and the periodic refresh.
  logPicked: [],
  logQuery: "",
  serviceFilter: "all",
  serviceQuery: "",
  workloadType: "all",
  workloadQuery: "",
  logCapture: null,
  logWindowMinutes: 60,
  // A date range read from the server's history, as datetime-local values.
  // Empty from means the window above, counted back from now.
  logFrom: "",
  logTo: "",
  // Days the server keeps lines and counts; 0 when it keeps them in memory only.
  logHistoryDays: 0,
  logHistoryDown: false,
  liveLogLines: [],
  liveLogCounters: [],
  userQuery: "",
  userStatus: "all",
  liveAlerts: [],
  liveIncidents: [],
  liveRoles: [],
  liveScopes: [],
  liveBindings: [],
  liveOperations: [],
  liveBatches: [],
  liveAlertRules: [],
  // What a rule may be written against, from the server, the per-mount and
  // per-NIC names nodes reported, and the services, processes, ports and
  // mounts they have.
  metricCatalog: [],
  reportedMetrics: [],
  reportedServices: [],
  reportedProcesses: [],
  reportedPorts: [],
  reportedMounts: [],
  liveAlertSilences: [],
  liveAlertInhibitions: [],
  liveNotificationChannels: [],
  liveNotificationRoutes: [],
  liveNotificationDeliveries: [],
  liveRunbooks: [],
  liveExecutions: [],
  // Runbook runs: a written procedure being carried out step by step. The
  // list, the run opened on its own page, and that run's record as the server
  // sent it. A live run is a page rather than a dialog, because the periodic
  // refresh is skipped while a dialog is open and a frozen run reads as a
  // stalled one.
  liveRunbookRuns: [],
  selectedRunbookRunId: null,
  selectedRunbookRun: null,
  // The recovery record of the run on screen, for a run that says what service
  // it was about. Read beside the run rather than on every refresh, because the
  // record only moves when the run does.
  selectedRunbookRecord: null,
  // The proposal the recovery dialog on screen was drawn from. The copy button
  // sends the steps it showed, so the steps a person read are the steps that
  // are copied.
  serviceRecovery: null,
  liveTerminals: [],
  liveAudit: [],
  // Judgement sheets (정기 판정표): the inspection days the server has judged,
  // the day opened on its own page, and that day's sheet as the server sent it
  // ({ sheet, counts, coverageFloorPercent }). A sheet is the record of a past
  // day, so it is read when the day opens rather than on every refresh.
  liveJudgementSheets: [],
  judgementSheetDate: null,
  judgementSheet: null,
  judgementVerdict: "all",
  // Rows whose evidence is unfolded, by "<resourceId>|<check>", so the periodic
  // refresh redraws the page with them still open.
  judgementExpanded: new Set(),
  auditTotal: 0,
  auditOffset: 0,
  auditActor: "people",
  auditAction: "",
  permissions: {},
  apiOnline: false,
  lastSyncAt: null,
  auth: { authenticated: false },
  liveUsers: [],
  liveTeams: [],
  // Sites: where nodes are, and which site recovers for which. Needs its read
  // permission; an identity without it sees none rather than an error.
  liveSites: [],
  // Protection groups: which services fail over together, how fast and how
  // completely they must come back, and what protects their data. Each needs
  // its own read permission, so an identity without one sees none rather than
  // an error.
  liveProtectionGroups: [],
  // The criteria profiles a group's targets come from, one entry per version
  // of each standard. The form reads its tiers and their figures from here.
  liveCriteriaProfiles: [],
  // DR readiness: for each protection group, whether it could be recovered if
  // it failed now, as the server last judged it ({ items }). A group the job
  // has not reached carries status "awaiting-evaluation" and is never shown as
  // ready. Needs the protection groups read permission, so an identity without
  // it sees none rather than an error.
  liveDrReadiness: { items: [] },
  // Groups whose verdict is unfolded to the evidence behind it, by group id, so
  // the periodic refresh redraws the page with them still open.
  drReadinessExpanded: new Set(),
  // The daily DR sheets: the snapshot days, the day opened on its own page, and
  // that day's sheet as the server sent it ({ sheet, counts, fullyVisible }). A
  // sheet is the record of a day that has been taken, so it is read when the
  // day opens rather than on every refresh.
  liveDrSheets: [],
  drSheetDate: null,
  drSheet: null,
  // The report on screen, as its address names it ({ kind, id, from, to }), and
  // what the server answered. It is read when it is opened and never on the
  // periodic refresh: a report is a document, and each reading is audited.
  drReport: null,
  drReportBody: null,
  // One group's failover: the group whose plan is open, the plan the server
  // answered, and which of the three procedures was asked for. The plan is read
  // when the page opens and again after anything that could have changed it,
  // never on the periodic refresh: a procedure that rewrote itself under
  // somebody reading it is the one thing this page must not do.
  failoverGroupId: null,
  failoverPlan: null,
  failoverKind: "failover",
  // The run the live declaration went to, where it has one. Read beside the
  // plan: the steps come from the run and what each leaves behind from the
  // plan, and one without the other is half an answer.
  failoverRun: null,
  // The management controller beside each server, as an operator recorded it.
  // It needs the power-fencing read permission, so an identity without it sees
  // none rather than an error. Never a secret: each record names the files its
  // login and its authority live in on the server's own host.
  livePowerControllers: [],
  // How the services of the one protection group on screen can be proved to
  // answer, as the open dialog read them, and which group that is. They are
  // read when somebody asks for that group rather than with the rest of the
  // console: thirty-five thousand resources is not a reason to fetch every
  // group's checks on every refresh.
  liveServiceChecks: [],
  serviceChecksGroup: null,
  // Where each server the open run touches stands on two people's word that it
  // is off or isolated, one entry per target node. Read beside the run, because
  // a word is about one run and one server and runs out on its own.
  selectedRunFenceWords: [],
  // Services that hold data and no protection group protects, as the fleet
  // service list answers them: { items, total, unknownNodes }. unknownNodes
  // above zero means some nodes could not answer and the list is partial.
  liveUnprotectedServices: { items: [], total: 0, unknownNodes: 0 },
  // Timeline entries from before the incident was declared are folded away:
  // the default question is "what have we done about this", and the evidence
  // from before is one click behind it.
  incidentHistoryOpen: false,
  incidentChecksOpen: false,
  // The metric explanation open on screen, a key of METRIC_HELP, or "". Kept
  // here so the live refresh that redraws the page leaves it open.
  metricHelpOpen: "",
};
