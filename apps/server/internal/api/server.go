package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type Server struct {
	store *store.Memory
	// declarations is where disaster declarations are kept. Nil on a server
	// with no database: a declaration authorises a failover against real hosts
	// and must outlive a restart.
	declarations declarationStore
	// selfSiteID is the site this server itself runs at, where somebody has
	// said so.
	selfSiteID    string
	audit         auditLog
	access        *access.Engine
	enrollmentKey string
	credentialKey string
	webRoot       string
	alertMu       sync.Mutex
	// alertConfigMu orders every write to alert rules, silences,
	// inhibitions, channels and routes, so an import's check and its writes
	// see the same configuration.
	alertConfigMu  sync.Mutex
	breaches       map[string]time.Time
	activeAlerts   map[string]string
	terminal       *terminalHub
	storageHealth  func(context.Context) error
	saveMu         sync.Mutex
	saveHealth     saveHealth
	logFlushHealth logFlushHealth
	metricHistory  func(context.Context, string, time.Time, time.Time) ([]domain.MetricSample, error)
	recentMetrics  func(context.Context, string) ([]domain.MetricSample, error)
	periodMetrics  func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error)
	// summaryRuns holds the one daily summary that may read at a time: a
	// week of it is tens of seconds of the database the saves share.
	summaryRuns chan struct{}
	// sheets is where judgement sheets are kept. Nil on a server with no
	// database: a sheet is a record of a day and must outlive a restart.
	sheets judgementSheets
	// protection is where a node's recovery evidence is kept. Never nil: a
	// server with no database keeps it in memory, because a report is
	// telemetry an agent sends every cycle rather than a record someone signs.
	protection protectionStore
	// actuatorDeclarations is where what each host's privileged helper allows
	// is kept. Never nil, for the same reason as protection: a host reports it
	// on a cycle rather than signing it once.
	actuatorDeclarations actuatorDeclarationStore
	// fenceAttempts is where what was asked of each node's power is kept. Never
	// nil: a server with no database keeps it in memory and loses it on a stop.
	fenceAttempts fenceAttemptStore
	// startedAt is when this process began listening to agents.
	startedAt time.Time
	// readiness is where each protection group's recovery verdict is kept.
	// Never nil, for the same reason as protection: the verdict is read again
	// from the evidence a minute from now.
	readiness readinessStore
	// drills is where restore drill records are kept.
	drills drillStore
	// drSheets is where the daily DR sheets are kept. Nil on a server with no
	// database: a sheet is the signed record of a day and must outlive a
	// restart.
	drSheets drSheetStore
	// failoverReadings is the last slower round of the readiness job: whether
	// each group's switchover could run, and what its recorded switches came
	// to. failoverReadAt is when it was taken. Only the readiness job writes
	// them, and only from its own goroutine, so they need no lock.
	failoverReadings failoverReadings
	failoverReadAt   time.Time
	// runs is where executions of a written procedure are kept. Nil on a
	// server with no database: a run is the record of what was done to a
	// fleet, and the engine refuses to begin one it could not account for.
	runs runbookRuns
	// runLimits are the engine's bounds. A zero value reads as the defaults.
	runLimits domain.RunLimits
	// runMu orders every move of every run, so an agent's completion and the
	// sweep cannot both send the same step.
	runMu sync.Mutex
	// siteTimezone is the zone the inspection day is counted in. Nil means the
	// server's own zone; see siteLocation.
	siteTimezone *time.Location
	// recentReads bounds how many requests read a resource's day from the
	// database at once while a restart loads it, so open consoles cannot
	// crowd out the load itself.
	recentReads        chan struct{}
	logHistory         LogHistory
	notificationClient *http.Client
	overviewCacheMu    sync.RWMutex
	// ignoredLabels remembers which agent labels were refused, to log each once.
	ignoredLabels        sync.Map
	overviewCache        map[string]overviewCacheEntry
	terminalDenyPatterns []*regexp.Regexp
	version              string
	sessions             *auth.SessionStore
	logins               *loginLimiter
	devHeaderAuth        bool
	silentAgents         map[string]time.Time
	releaseDir           string
	releaseVersion       string
	canary               string
	canarySoak           time.Duration
	releases             releaseCache
	publicURL            string
	trustedProxies       []netip.Prefix
	// lockedPasswordMu keeps two matches for one account to one alert.
	lockedPasswordMu sync.Mutex
	// checkPassword is auth.CheckPassword, swapped in tests to count checks.
	checkPassword func(hash, password string) bool
	configSent    agentConfigSent
	clocks        agentClocks
	// facts is what the server can prove about when each node's reports were
	// collected, which is what lets a recovery be judged on what the node says
	// after the action rather than before it.
	facts agentFacts
	// outbound decides what this server may dial on a disaster day and dials
	// it: a management controller, a DNS server, a webhook, a service it is
	// checking. See outbound.go.
	outbound outboundGuard
	// credentials is the directory the controller logins, TSIG keys and
	// webhook tokens are kept in, on this server's own host. Nothing read from
	// it reaches an answer, a log or a record. See credentials.go.
	credentials credentialStore
	// fenceSettle is the pause between the two power readings a fence takes,
	// and fenceTimeout how long one exchange with a controller may take. Both
	// default to the real figures and are cut down by tests, so a test is not
	// ten seconds of sleeping. Nothing in the configuration or the API sets
	// either: they are not an operator's to shorten, because the settle wait is
	// what makes the second reading a second reading.
	fenceSettle  time.Duration
	fenceTimeout time.Duration
}

// WithCredentialDirectory names where the secrets this server holds are kept.
// An empty directory is a server with none: every credential is refused at the
// moment it is wanted, naming the setting, rather than at start-up.
func (s *Server) WithCredentialDirectory(dir string) *Server {
	s.credentials = credentialStore{dir: dir}
	return s
}

// WithAgentReleases serves agent builds from dir and advertises version as the
// target for connected agents.
func (s *Server) WithAgentReleases(dir, version string) *Server {
	s.releaseDir, s.releaseVersion = dir, version
	return s
}

// WithAgentRollout stages self-update behind one node. An empty canary offers a
// new target to every agent at once.
func (s *Server) WithAgentRollout(canary string, soak time.Duration) *Server {
	s.canary, s.canarySoak = canary, soak
	return s
}

type overviewCacheEntry struct {
	value     map[string]any
	expiresAt time.Time
}

const agentProtocolVersion = "1"

func (s *Server) WithVersion(version string) *Server {
	s.version = version
	return s
}

// WithDevHeaderAuth toggles the X-KloudView-Subject header fallback. When false,
// only a valid session cookie authenticates a human subject (production posture).
func (s *Server) WithDevHeaderAuth(enabled bool) *Server {
	s.devHeaderAuth = enabled
	return s
}

func (s *Server) WithAgentCredentialKey(key string) *Server {
	s.credentialKey = key
	return s
}

func (s *Server) WithStorageHealth(check func(context.Context) error) *Server {
	s.storageHealth = check
	return s
}

// WithSiteTimezone sets the zone the site's inspection day is counted in: the
// 09:00 boundaries a judgement sheet and the daily summary use when the caller
// names no zone. Without it they use the server's own zone.
func (s *Server) WithSiteTimezone(location *time.Location) *Server {
	s.siteTimezone = location
	return s
}

// siteLocation is the site's zone, the server's own when none was set.
func (s *Server) siteLocation() *time.Location {
	if s.siteTimezone != nil {
		return s.siteTimezone
	}
	return time.Local
}

// WithMetricHistory supplies the reader for windows older than the in-memory
// one. Without it the metric endpoint only reaches back as far as memory holds.
func (s *Server) WithMetricHistory(read func(context.Context, string, time.Time, time.Time) ([]domain.MetricSample, error)) *Server {
	s.metricHistory = read
	return s
}

// WithPeriodMetrics supplies the reader the daily summary judges a period of
// nodes from. Without it there is no summary: memory keeps a day only at five
// minutes a point, too coarse to tell a gap or a five-minute run.
func (s *Server) WithPeriodMetrics(read func(context.Context, []string, time.Time, time.Time, []string) (map[string]store.PeriodMetrics, error)) *Server {
	s.periodMetrics = read
	s.summaryRuns = make(chan struct{}, 1)
	return s
}

// recentMetricReads is how many database reads of a resource's day may run
// at once while a restart loads metrics; one costs about 0.3 s.
const recentMetricReads = 2

// WithRecentMetrics supplies the reader for a resource's last day while a
// restart is still loading it into memory.
func (s *Server) WithRecentMetrics(read func(context.Context, string) ([]domain.MetricSample, error)) *Server {
	s.recentMetrics = read
	s.recentReads = make(chan struct{}, recentMetricReads)
	return s
}

// LogHistory is where streamed lines and counts are kept past a restart.
type LogHistory interface {
	LogLines(ctx context.Context, allowed map[string]bool, from, to time.Time, limit int) ([]domain.LogLine, error)
	LogCounters(ctx context.Context, allowed map[string]bool, from, to time.Time) ([]domain.LogCounters, error)
	LogRetention() time.Duration
}

// WithLogHistory makes the log endpoints read the database rather than
// memory. Without it they read the day memory holds since the last start.
func (s *Server) WithLogHistory(history LogHistory) *Server {
	s.logHistory = history
	return s
}

// auditLog is where audit events go: memory by default, the database once
// WithAuditLog names it.
type auditLog interface {
	AddAudit(domain.AuditEvent)
	AuditPage(context.Context, store.AuditQuery) (store.AuditPage, error)
}

func (s *Server) WithAuditLog(log auditLog) *Server {
	s.audit = log
	return s
}

func New(memory *store.Memory, enrollmentKey, webRoot string) *Server {
	return NewWithAccess(memory, access.NewEngine(), enrollmentKey, webRoot)
}

func NewWithAccess(memory *store.Memory, accessEngine *access.Engine, enrollmentKey, webRoot string) *Server {
	server := &Server{store: memory, audit: memory, access: accessEngine, enrollmentKey: enrollmentKey, credentialKey: enrollmentKey, webRoot: webRoot, breaches: map[string]time.Time{}, activeAlerts: map[string]string{}, terminal: newTerminalHub(), notificationClient: &http.Client{Timeout: 10 * time.Second}, overviewCache: map[string]overviewCacheEntry{}, terminalDenyPatterns: defaultTerminalDenyPatterns(), sessions: auth.NewSessionStore(24 * time.Hour), logins: newLoginLimiter(), checkPassword: auth.CheckPassword, devHeaderAuth: true, protection: store.NewMemoryProtection(), actuatorDeclarations: store.NewMemoryActuatorDeclarations(), readiness: store.NewMemoryReadiness(), outbound: newOutboundGuard(), drills: store.NewMemoryDrills(), fenceAttempts: store.NewMemoryFenceAttempts(), startedAt: time.Now().UTC()}
	for _, alert := range memory.ListAlerts() {
		if alert.Status == "firing" && alert.RuleID != "" {
			key := alertKey(alert.RuleID, alert.ResourceID, alert.Unit)
			server.activeAlerts[key] = alert.ID
			server.breaches[key] = alert.StartedAt
		}
	}
	return server
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerCoreRoutes(mux)
	s.registerIncidentRoutes(mux)
	s.registerExecutionRoutes(mux)
	s.registerRunbookRunRoutes(mux)
	s.registerDRSwitchRoutes(mux)
	s.registerActuatorRoutes(mux)
	s.registerDRFailoverRoutes(mux)
	s.registerAccessRoutes(mux)
	if s.webRoot != "" {
		mux.Handle("/", s.spaHandler())
	}
	return s.requestLog(s.securityHeaders(s.cors(mux)))
}

// spaHandler serves the console's static files and falls back to index.html for
// deep links. A missing asset and an unrouted API path both 404.
func (s *Server) spaHandler() http.Handler {
	files := http.FileServer(http.Dir(s.webRoot))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An unrouted API path answers JSON, never the console.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "no_such_endpoint", "no API endpoint at this path")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			files.ServeHTTP(w, r)
			return
		}
		// The console has no build step and no fingerprinted filenames, so a
		// file keeps its name across versions. Served with only Last-Modified,
		// a browser is free to guess how long it stays fresh, and it guesses
		// hours: an operator reloads after an upgrade and gets the previous
		// console, with the address bar changing and the page not. no-cache
		// still allows a conditional request, so an unchanged file is answered
		// with 304 and no body.
		w.Header().Set("Cache-Control", "no-cache")
		clean := path.Clean(r.URL.Path)
		if strings.Contains(clean, "..") {
			http.NotFound(w, r)
			return
		}
		// Requests with an extension are assets; the file server answers them.
		if path.Ext(clean) != "" || clean == "/" {
			files.ServeHTTP(w, r)
			return
		}
		if _, err := os.Stat(filepath.Join(s.webRoot, filepath.FromSlash(clean))); err == nil {
			files.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.webRoot, "index.html"))
	})
}

type enrollmentRequest struct {
	Token        string            `json:"token"`
	Hostname     string            `json:"hostname"`
	MachineID    string            `json:"machineId"`
	Version      string            `json:"version"`
	Protocol     string            `json:"protocolVersion"`
	Capabilities []string          `json:"capabilities"`
	Labels       map[string]string `json:"labels"`
}

func (s *Server) enrollAgent(w http.ResponseWriter, r *http.Request) {
	var input enrollmentRequest
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// A console-issued token is accepted while it is inside its window and its
	// bindings match the presenting host; the configured bootstrap token stays
	// valid for unattended installs.
	issued, issuedOK := s.store.FindEnrollmentToken(input.Token)
	switch {
	case issuedOK && !enrollmentAllowed(issued, input.Hostname, r.RemoteAddr):
		writeError(w, http.StatusForbidden, "token_host_mismatch", "enrollment token is not valid for this host")
		return
	case !issuedOK && (s.enrollmentKey == "" || input.Token != s.enrollmentKey):
		writeError(w, http.StatusUnauthorized, "invalid_token", "invalid or expired enrollment token")
		return
	}
	if input.Hostname == "" {
		writeError(w, http.StatusBadRequest, "hostname_required", "hostname is required")
		return
	}
	if input.Protocol == "" {
		input.Protocol = agentProtocolVersion
	}
	if err := validateAgentMetadata(input.Hostname, input.Version, input.Protocol, input.Capabilities, input.Labels); err != nil {
		if input.Protocol != agentProtocolVersion {
			writeError(w, http.StatusConflict, "unsupported_agent_protocol", "agent protocol version is not supported")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_agent_metadata", err.Error())
		}
		return
	}
	id := stableID("agent", input.Hostname)
	nodeID := stableID("node", input.Hostname)
	if current, ok := s.store.Agent(id); ok {
		if !strings.EqualFold(strings.TrimSpace(current.Hostname), strings.TrimSpace(input.Hostname)) {
			writeError(w, http.StatusConflict, "agent_identity_collision", "hostname resolves to an existing agent identity")
			return
		}
		// Identity comes from the hostname, so two machines called the same
		// thing would enrol as one: each would overwrite the other's inventory
		// and credential, and the console would show one node flickering
		// between two hosts. The machine id tells them apart. A host that is
		// set up again reports the same one and takes its record back.
		if current.MachineID != "" && input.MachineID != "" && current.MachineID != input.MachineID {
			writeError(w, http.StatusConflict, "agent_hostname_taken",
				"another machine is already enrolled as "+current.Hostname+"; hostnames identify agents and must be unique")
			return
		}
	}
	now := time.Now().UTC()
	agent := s.store.UpsertAgent(domain.Agent{ID: id, NodeID: nodeID, Hostname: input.Hostname, MachineID: input.MachineID, Version: input.Version, Protocol: input.Protocol, Status: "online", Capabilities: input.Capabilities, Labels: input.Labels, LastSeenAt: now})
	var previousTags map[string]string
	if previous, ok := s.store.Resource(nodeID); ok {
		previousTags = previous.Tags
	}
	protected := s.protectedTagKeys()
	tags := map[string]string{}
	for key, value := range previousTags {
		if protected[key] {
			tags[key] = value
		}
	}
	s.store.UpsertResource(domain.Resource{ID: nodeID, Name: input.Hostname, Type: domain.ResourceNode, Health: domain.HealthHealthy, AgentID: id, Attributes: map[string]string{"agentVersion": input.Version}, Tags: s.labelTags(id, tags, input.Labels)})
	if issuedOK {
		s.store.UseEnrollmentToken(issued.ID)
	}
	credential, err := newCredential()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "credential_failed", "could not issue an agent credential")
		return
	}
	agent.CredentialHash = hashCredential(credential)
	agent.CredentialIssuedAt = time.Now().UTC()
	agent = s.store.UpsertAgent(agent)
	writeJSON(w, http.StatusCreated, map[string]any{"agent": agent, "credential": credential, "heartbeatIntervalSeconds": 10, "protocolVersion": agentProtocolVersion})
}

func (s *Server) systemInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"apiVersion":               "v1",
		"serverVersion":            s.version,
		"agentProtocolVersions":    []string{agentProtocolVersion},
		"heartbeatIntervalSeconds": 10,
	})
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	current, ok := s.store.Agent(id)
	if !ok {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	var input domain.Agent
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.NodeID != "" && input.NodeID != current.NodeID || input.Hostname != "" && !strings.EqualFold(strings.TrimSpace(input.Hostname), strings.TrimSpace(current.Hostname)) {
		writeError(w, http.StatusConflict, "agent_identity_mismatch", "heartbeat identity does not match enrollment")
		return
	}
	if input.Protocol == "" {
		input.Protocol = current.Protocol
	}
	if err := validateAgentMetadata(current.Hostname, input.Version, input.Protocol, input.Capabilities, input.Labels); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_agent_metadata", err.Error())
		return
	}
	// The soak clock starts when the version changes, not on every heartbeat.
	if current.Version != input.Version || current.VersionSince.IsZero() {
		current.VersionSince = time.Now().UTC()
	}
	current.Version = input.Version
	current.Protocol = input.Protocol
	current.Capabilities = input.Capabilities
	current.Labels = input.Labels
	current.Status = "online"
	current.LastSeenAt = time.Now().UTC()
	updated := s.store.UpsertAgent(current)
	s.evaluateWatchRules(updated.ID, current.LastSeenAt)
	s.evaluateVMStateRules(updated.ID, current.LastSeenAt)
	if resource, exists := s.store.Resource(current.NodeID); exists {
		if resource.Attributes == nil {
			resource.Attributes = map[string]string{}
		}
		resource.Attributes["agentVersion"] = current.Version
		resource.Tags = s.labelTags(current.ID, resource.Tags, current.Labels)
		s.store.UpsertResource(resource)
	}
	// The agent compares targetVersion with its own and updates itself when the
	// two differ and self-update is enabled on the host.
	manifest := s.agentReleases()
	// Staged: the canary is offered the new build first, and everyone else is
	// offered the version they already run until it has soaked and their own
	// turn in the rollout window has come.
	now := time.Now().UTC()
	state := s.rollout(now)
	match := s.matchAgentCredential(updated, updated.ID, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	rotated, credential := s.rotateAgentCredential(updated, match)
	target, releases := targetVersionFor(updated, state, now), manifest.offerable()
	// Nothing is offered to an agent that reached this server in the clear.
	//
	// This is not a defence against someone on the network path: they hold the
	// whole heartbeat response and can write targetVersion and releases into it
	// themselves, digest included, since the digest arrives on the connection
	// they control. What it does is keep an honest server from being the thing
	// that breaks the fleet. An agent whose KLOUDVIEW_SERVER_URL is http would
	// otherwise update itself onto a build that refuses that URL, exit, and be
	// restarted into the same refusal until someone visits the host. Pinning a
	// CA is what makes the channel safe; this makes the rollout safe to turn on
	// before every host is pinned.
	//
	// Its own version is the answer the rollout already gives an agent whose
	// turn has not come: the agent compares equal and leaves itself alone.
	if requestScheme(r, s.forwardedProtoTrusted(r)) != "https" {
		target, releases = updated.Version, nil
	}
	response := map[string]any{
		"agent":         rotated,
		"targetVersion": target,
		"releases":      releases,
		// The token the node tags what it collects from here on with. It is
		// the server's own clock, and an agent cannot echo it before it has
		// been given it, which is what proves a reading was taken after an
		// action without either side trusting the other's clock.
		"factsToken": mintFactsToken(now),
	}
	// An inventory every five minutes is no use to a recovery, so a node an
	// action has just touched is told to collect one now.
	if s.facts.inventoryOwed(updated.ID) {
		response["collectInventory"] = true
	}
	// Present only when a rotation happened; an older agent ignores it and keeps
	// using the credential it holds, which stays valid until it uses the new one.
	if credential != "" {
		response["credential"] = credential
	}
	// Absent for an agent that takes no collection config; it would ignore
	// both fields anyway.
	if version, config := s.heartbeatConfig(updated, now); version != "" {
		response["configVersion"] = version
		if config != nil {
			response["config"] = config
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	agents := s.store.ListAgents()
	visible := make([]agentView, 0, len(agents))
	for index := range agents {
		if !s.authorizeResourceTarget(r, "resources", "read", agents[index].NodeID) {
			continue
		}
		if !agentOnline(agents[index], time.Now().UTC()) {
			agents[index].Status = "offline"
		}
		visible = append(visible, s.agentView(agents[index]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": visible})
}

// agentOfflineAfter is the silence that counts as gone: three missed beats at
// the ten-second interval agents report on by default. The console should say
// a node went quiet quickly, so this stays short.
const agentOfflineAfter = 30 * time.Second

func agentOnline(agent domain.Agent, now time.Time) bool {
	return !agent.LastSeenAt.IsZero() && !agent.LastSeenAt.Before(now.Add(-agentOfflineAfter))
}

func (s *Server) onlineAgentIDs(now time.Time) map[string]bool {
	online := map[string]bool{}
	for _, agent := range s.store.ListAgents() {
		if agentOnline(agent, now) {
			online[agent.ID] = true
		}
	}
	return online
}

func (s *Server) currentMetricResourceIDs(r *http.Request, now time.Time) map[string]bool {
	return s.currentMetricResourceIDsWith(r, now, s.store.ResourceScopes())
}

func (s *Server) currentMetricResourceIDsWith(r *http.Request, now time.Time, scopes map[string]store.ResourceScope) map[string]bool {
	visible := s.visibleResourceIDsWith(r, "metrics", scopes)
	online := s.onlineAgentIDs(now)
	for _, resource := range s.store.ListLiveResources() {
		if resource.AgentID != "" && !online[resource.AgentID] {
			delete(visible, resource.ID)
		}
	}
	return visible
}

func effectiveResourceHealth(resource domain.Resource, alertHealth map[string]domain.Health, onlineAgents map[string]bool, maintenance map[string]bool) (domain.Health, bool) {
	metricsStale := resource.AgentID != "" && !onlineAgents[resource.AgentID]
	// Maintenance first: a host under planned work is expected to alert and
	// to drop off, and showing either would make it look like an incident.
	if maintenance[resource.ID] || resource.Health == domain.HealthMaintenance {
		return domain.HealthMaintenance, metricsStale
	}
	if health, ok := alertHealth[resource.ID]; ok {
		return health, metricsStale
	}
	if metricsStale || resource.Health == "" {
		return domain.HealthUnknown, metricsStale
	}
	return resource.Health, false
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.store.Agent(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "agent not found")
		return
	}
	if !s.authorizeResourceTarget(r, "agents", "delete", agent.NodeID) {
		writeError(w, http.StatusForbidden, "access_denied", "agent scope is not assigned")
		return
	}
	if err := s.store.DeleteAgent(r.PathValue("id")); err != nil {
		// Removing the agent removes its node, and a node a protection group
		// would start is not one that disappears while the group still names
		// it.
		var use *store.ProtectionUse
		if errors.As(err, &use) {
			writeProtectionUse(w, use)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "agent not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putInventory(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.store.Agent(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	var data map[string]any
	if err := readJSONNumbers(r, &data, 1<<20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	arrived := time.Now().UTC()
	inventory := domain.AgentInventory{AgentID: agent.ID, NodeID: agent.NodeID, Data: data, ObservedAt: arrived}
	// Stamped on arrival, so the engine compares it against the server's own
	// clock; the token says what the stamp cannot, which is when the node
	// started collecting.
	s.facts.observeInventory(agent.ID, factProof{of: arrived, after: collectedAfter(r, arrived)})
	s.reconcileInventory(inventory)
	s.seeServices(inventory)
	stored := s.store.PutInventory(inventory)
	s.evaluateWatchRules(agent.ID, inventory.ObservedAt)
	s.evaluateVMStateRules(agent.ID, inventory.ObservedAt)
	writeJSON(w, http.StatusOK, stored)
}

func (s *Server) getInventory(w http.ResponseWriter, r *http.Request) {
	inventory, ok := s.store.Inventory(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "inventory not found")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "read", inventory.NodeID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	writeJSON(w, http.StatusOK, inventory)
}
func (s *Server) listInventories(w http.ResponseWriter, r *http.Request) {
	summary := r.URL.Query().Get("summary") == "true"
	items := []domain.AgentInventory{}
	for _, inventory := range s.store.Inventories() {
		if !s.authorizeResourceTarget(r, "resources", "read", inventory.NodeID) {
			continue
		}
		if summary {
			inventory.Data = inventorySummary(inventory.Data)
		}
		items = append(items, inventory)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) reconcileInventory(inventory domain.AgentInventory) {
	observed := inventory.ObservedAt
	if observed.IsZero() {
		observed = time.Now().UTC()
	}
	retained := map[string]bool{}
	for _, kind := range []struct {
		key          string
		resourceType domain.ResourceType
		idField      string
		relationType string
	}{{"vms", domain.ResourceVM, "name", "hosts"}, {"containers", domain.ResourceContainer, "id", "runs"}, {"processes", domain.ResourceProcess, "pid", "runs"}} {
		values, ok := inventory.Data[kind.key].([]any)
		if !ok {
			continue
		}
		for _, raw := range values {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			// Same normalization as the attribute map, or the resource ID slug
			// and the pid attribute would disagree for the same process.
			identity := attributeString(item[kind.idField])
			if identity == "<nil>" {
				identity = ""
			}
			name, _ := item["name"].(string)
			if identity == "" {
				identity = name
			}
			if identity == "" {
				continue
			}
			resourceID := stableID(string(kind.resourceType), inventory.NodeID+"-"+identity)
			retained[resourceID] = true
			attributes := inventoryAttributes(item)
			attributes["discoveredBy"] = inventory.AgentID
			// Inventory runs on a slower cycle than cgroup readings, so keys
			// the metric path owns are carried over instead of being erased
			// every five minutes.
			// What operators set -- alias and tags -- is theirs, not the
			// inventory's, and survives it.
			var alias string
			var tags map[string]string
			if previous, found := s.store.Resource(resourceID); found {
				for _, key := range metricOwnedAttributes {
					if value, ok := previous.Attributes[key]; ok {
						attributes[key] = value
					}
				}
				alias, tags = previous.Alias, previous.Tags
			}
			s.store.UpsertResource(domain.Resource{ID: resourceID, Name: name, Alias: alias, Type: kind.resourceType, Health: inventoryHealth(kind.resourceType, item), AgentID: inventory.AgentID, Attributes: attributes, Tags: tags, LastSeenAt: observed})
			s.store.PutRelation(domain.Relation{ID: stableID("relation", inventory.NodeID+"-"+kind.relationType+"-"+resourceID), SourceID: inventory.NodeID, TargetID: resourceID, Type: kind.relationType})
		}
	}
	s.store.PruneAgentResources(inventory.AgentID, inventory.NodeID, retained)
	if node, found := s.store.Resource(inventory.NodeID); found {
		node.Type = domain.ResourceNode
		if values, ok := inventory.Data["vms"].([]any); ok && len(values) > 0 {
			node.Type = domain.ResourceHypervisor
		}
		if node.Attributes == nil {
			node.Attributes = map[string]string{}
		}
		primary, all := nodeAddresses(inventory.Data["interfaces"])
		if primary != "" {
			node.Attributes["address"] = primary
		}
		if all != "" {
			node.Attributes["addresses"] = all
		}
		if hostname, ok := inventory.Data["hostname"].(string); ok && hostname != "" {
			node.Attributes["hostname"] = hostname
		}
		s.store.UpsertResource(node)
	}
}

// virtualInterfaces are host-side ends of container and VM networking. Their
// addresses belong to the bridge, not to the node an operator connects to, so
// they are excluded from the address a node is identified by.
var virtualInterfaces = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "kube", "tun", "tap"}

// nodeAddresses picks the address a node is reached on and lists the rest.
// The agent reports every interface in CIDR form; loopback and link-local
// identify no host, and the first global IPv4 on a physical interface is what
// an operator recognises the machine by.
func nodeAddresses(raw any) (primary, all string) {
	values, ok := raw.([]any)
	if !ok {
		return "", ""
	}
	collected := []string{}
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		name, _ := item["name"].(string)
		virtual := false
		for _, prefix := range virtualInterfaces {
			if strings.HasPrefix(name, prefix) {
				virtual = true
				break
			}
		}
		addresses, ok := item["addresses"].([]any)
		if !ok {
			continue
		}
		for _, entry := range addresses {
			text, _ := entry.(string)
			ip, _, err := net.ParseCIDR(text)
			if err != nil {
				if ip = net.ParseIP(text); ip == nil {
					continue
				}
			}
			if !ip.IsGlobalUnicast() {
				continue
			}
			collected = append(collected, ip.String())
			if primary == "" && !virtual && ip.To4() != nil {
				primary = ip.String()
			}
		}
	}
	// A node reachable only over IPv6, or only through a bridge, still needs an
	// address rather than none.
	if primary == "" && len(collected) > 0 {
		primary = collected[0]
	}
	return primary, strings.Join(collected, ", ")
}

// supportedOperationTypes are the operations an agent executor implements. Must
// match docs/contracts/agent-server.json: a type accepted here that the agent
// cannot run is claimed, sent to a host and failed there, and one missing here
// is a console button that always returns 400.
var supportedOperationTypes = map[string]bool{
	"inventory.refresh": true,
	"service.status":    true,
	"service.restart":   true,
	"service.start":     true,
	"service.fence":     true,
	"service.unfence":   true,
	"postgres.promote":  true,
	"vip.add":           true,
	"vip.remove":        true,
	"logs.capture":      true,
	"drill.start":       true,
	"drill.status":      true,
	"drill.release":     true,
}

// attentionLimit caps the unhealthy resources the overview names outright. The
// full count travels alongside as attentionTotal.
const attentionLimit = 8

// metricOwnedAttributes are written by the container, VM and process metric
// paths, not by the inventory that creates the resource. Inventory runs on a
// far slower cycle, so without this every reading would be erased minutes
// after it was taken.
var metricOwnedAttributes = []string{"memoryBytes", "memoryLimitBytes", "memoryUsedBytes", "hostMemoryBytes", "diskReadBytes", "diskWriteBytes", "processes", "vcpus", "threads", "startedAt", "metricsSampledAt"}

func inventoryAttributes(item map[string]any) map[string]string {
	attributes := map[string]string{}
	for key, value := range item {
		if value != nil {
			attributes[key] = attributeString(value)
		}
	}
	return attributes
}

// attributeString renders an inventory value for storage. The PUT path decodes
// numbers as json.Number, but inventory reloaded from the database comes back
// through float64, where fmt.Sprint switches to scientific notation at 1e6.
// A whole number is written in full so a PID or byte count reads as itself.
func attributeString(value any) string {
	if f, ok := value.(float64); ok && f == math.Trunc(f) && math.Abs(f) < 1e18 {
		return strconv.FormatInt(int64(f), 10)
	}
	return fmt.Sprint(value)
}

// healthReason answers why a resource is on the attention list, in the order
// effectiveResourceHealth decides it: a firing alert, then a stale agent, then
// the state the inventory last reported.
func healthReason(resource domain.Resource, alertHealth map[string]domain.Health, metricsStale bool) string {
	if _, ok := alertHealth[resource.ID]; ok {
		return "active alert"
	}
	if metricsStale {
		return "agent not reporting"
	}
	// The state string is what inventoryHealth graded, so it is the reason.
	if state := strings.TrimSpace(resource.Attributes["state"]); state != "" {
		return state
	}
	return ""
}

// inventoryHealth grades a reported state. A guest is graded on its state and
// libvirt's reason for it (domain.ObserveVM). Elsewhere a zombie is a child the
// parent has not reaped yet, ordinary on Linux and self-clearing, so it is a
// warning; critical is reserved for a runtime reporting a workload as dead.
func inventoryHealth(resourceType domain.ResourceType, item map[string]any) domain.Health {
	if resourceType == domain.ResourceVM {
		state, _ := item["state"].(string)
		reason, _ := item["stateReason"].(string)
		return domain.ObserveVM(state, reason).Health
	}
	state := strings.ToLower(fmt.Sprint(item["state"]))
	if strings.Contains(state, "zombie") || strings.HasPrefix(state, "z ") {
		return domain.HealthWarning
	}
	if strings.Contains(state, "dead") {
		return domain.HealthCritical
	}
	if strings.Contains(state, "stopped") || strings.Contains(state, "shut") || strings.Contains(state, "exited") || strings.Contains(state, "paused") {
		return domain.HealthWarning
	}
	return domain.HealthHealthy
}

func (s *Server) listResources(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, 1000)
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	resourceType := r.URL.Query().Get("type")
	excludedTypes := typeSet(r.URL.Query().Get("excludeTypes"))
	health := r.URL.Query().Get("health")
	lifetime, err := parseLifetimeFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_time", err.Error())
		return
	}
	order, err := parseResourceOrder(r.URL.Query().Get("sort"), r.URL.Query().Get("order"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_sort", err.Error())
		return
	}
	// A cursor names a place in the store's order, which a sorted list is not in.
	if order.key != nil && r.URL.Query().Get("cursor") != "" {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor paging follows the default order; page a sorted list with offset")
		return
	}
	alertHealth := s.activeAlertHealth()
	maintenance := s.inMaintenance(time.Now().UTC())
	onlineAgents := s.onlineAgentIDs(time.Now().UTC())
	allowed := s.resourceAuthorizer(r, "resources", "read")
	filtered := make([]domain.Resource, 0)
	for _, resource := range s.store.ListResources() {
		if !allowed(resource.ID) {
			continue
		}
		if !lifetime.match(resource) {
			continue
		}
		resource.Health, _ = effectiveResourceHealth(resource, alertHealth, onlineAgents, maintenance)
		searchable := strings.ToLower(resource.Name + " " + resource.Alias + " " + resource.ID + " " + string(resource.Type))
		for key, value := range resource.Tags {
			searchable += " " + strings.ToLower(key+"="+value+" "+key+" "+value)
		}
		if query != "" && !strings.Contains(searchable, query) {
			continue
		}
		if resourceType != "" && string(resource.Type) != resourceType {
			continue
		}
		if excludedTypes[string(resource.Type)] {
			continue
		}
		if health != "" && string(resource.Health) != health {
			continue
		}
		filtered = append(filtered, resource)
	}
	order.apply(filtered)
	total := len(filtered)
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		parts, valid := decodeCursor(cursor, 3)
		if !valid {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor is invalid")
			return
		}
		last := domain.Resource{Type: domain.ResourceType(parts[0]), Name: parts[1], ID: parts[2]}
		offset = sort.Search(len(filtered), func(index int) bool {
			return store.ResourceBefore(last, filtered[index])
		})
	}
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	response := map[string]any{"items": filtered[offset:end], "total": total, "limit": limit, "offset": offset}
	if end < total {
		response["nextOffset"] = end
		if order.key == nil {
			last := filtered[end-1]
			response["nextCursor"] = encodeCursor(string(last.Type), last.Name, last.ID)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

// lifetimeFilter selects resources by when they existed. `lifecycle` is live
// (default), terminated, or all; `at` answers what was running at a past moment.
type lifetimeFilter struct {
	at        *time.Time
	lifecycle string
}

func parseLifetimeFilter(r *http.Request) (lifetimeFilter, error) {
	filter := lifetimeFilter{lifecycle: r.URL.Query().Get("lifecycle")}
	switch filter.lifecycle {
	case "", "live", "terminated", "all":
	default:
		return filter, errors.New("lifecycle must be live, terminated, or all")
	}
	raw := strings.TrimSpace(r.URL.Query().Get("at"))
	if raw == "" {
		return filter, nil
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return filter, errors.New("at must be an RFC3339 timestamp")
	}
	at = at.UTC()
	filter.at = &at
	return filter, nil
}

func (f lifetimeFilter) match(resource domain.Resource) bool {
	if f.at != nil {
		if !resource.CreatedAt.IsZero() && resource.CreatedAt.After(*f.at) {
			return false
		}
		return resource.TerminatedAt == nil || resource.TerminatedAt.After(*f.at)
	}
	switch f.lifecycle {
	case "terminated":
		return resource.TerminatedAt != nil
	case "all":
		return true
	default:
		return resource.TerminatedAt == nil
	}
}

func (s *Server) getResource(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "read", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	now := time.Now().UTC()
	resource.Health, _ = effectiveResourceHealth(resource, s.activeAlertHealth(), s.onlineAgentIDs(now), map[string]bool{resource.ID: s.alertSilenced(resource.ID, now)})
	writeJSON(w, http.StatusOK, resource)
}

func (s *Server) createResource(w http.ResponseWriter, r *http.Request) {
	var resource domain.Resource
	if err := readJSON(r, &resource); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResource(&resource); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_resource", err.Error())
		return
	}
	if reason := s.scopingTagRefused(r, nil, resource.Tags); reason != "" {
		writeError(w, http.StatusForbidden, "scoping_tag", reason)
		return
	}
	resource.ID = fmt.Sprintf("resource-%d", time.Now().UnixNano())
	resource.AgentID = ""
	writeJSON(w, http.StatusCreated, s.store.UpsertResource(resource))
}

func (s *Server) updateResource(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "update", current.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	var resource domain.Resource
	if err := readJSON(r, &resource); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateResource(&resource); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_resource", err.Error())
		return
	}
	if reason := s.scopingTagRefused(r, current.Tags, resource.Tags); reason != "" {
		writeError(w, http.StatusForbidden, "scoping_tag", reason)
		return
	}
	resource.ID = current.ID
	resource.AgentID = current.AgentID
	// An agent's resource is described by its agent; only the alias and the
	// tags are the operator's to set.
	if current.AgentID != "" {
		current.Alias, current.Tags = resource.Alias, resource.Tags
		resource = current
	}
	writeJSON(w, http.StatusOK, s.store.UpsertResource(resource))
}

func (s *Server) deleteResource(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "delete", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	if resource.AgentID != "" {
		writeError(w, http.StatusConflict, "agent_managed_resource", "remove the owning agent from Agent Fleet")
		return
	}
	if err := s.store.DeleteResource(resource.ID); err != nil {
		var use *store.ProtectionUse
		if errors.As(err, &use) {
			writeProtectionUse(w, use)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type overviewGroup struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Path     string `json:"path,omitempty"`
	Total    int    `json:"total"`
	Healthy  int    `json:"healthy"`
	Warning  int    `json:"warning"`
	Critical int    `json:"critical"`
	Unknown  int    `json:"unknown"`
}

type overviewCell struct {
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Type    domain.ResourceType `json:"type"`
	Health  domain.Health       `json:"health"`
	GroupID string              `json:"groupId,omitempty"`
	CPU     float64             `json:"cpu"`
	Memory  float64             `json:"memory"`
	Disk    float64             `json:"disk"`
	Network float64             `json:"network"`
	// Split rates; Network is their sum, kept for the single-value views.
	NetworkRx float64 `json:"networkRx"`
	NetworkTx float64 `json:"networkTx"`
	Stale     bool    `json:"metricsStale,omitempty"`
	// Set only on the attention list. Health alone says a resource needs
	// looking at; these say why, and on which host.
	Reason string `json:"reason,omitempty"`
	Host   string `json:"host,omitempty"`
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	cacheKey := s.subjectFromRequest(r) + "\x00" + r.Header.Get("X-KloudView-Scope") + "\x00" + r.URL.RawQuery
	s.overviewCacheMu.RLock()
	cached, found := s.overviewCache[cacheKey]
	s.overviewCacheMu.RUnlock()
	if found && time.Now().Before(cached.expiresAt) {
		w.Header().Set("X-KloudView-Cache", "hit")
		writeJSON(w, http.StatusOK, cached.value)
		return
	}
	// Scopes for the whole fleet resolve in one pass; asking per resource rescans
	// every membership and relation each time, quadratic in resource count.
	subject := s.subjectFromRequest(r)
	scopes := s.store.ResourceScopes()
	resources := []domain.Resource{}
	for _, resource := range s.store.ListLiveResources() {
		scope, known := scopes[resource.ID]
		if s.authorizeWithContext(subject, "resources", "read", scope.AccessContext, known) {
			resources = append(resources, resource)
		}
	}
	groups := s.store.ListGroups()
	groupType := r.URL.Query().Get("groupType")
	selectedGroup := r.URL.Query().Get("groupId")
	selectedHealth := r.URL.Query().Get("health")
	// The heatmap shows one kind at a time. Without this the cell cap is
	// reached by whatever is most numerous -- processes -- and the nodes the
	// caller asked for never reach the response.
	selectedTypes := map[string]bool{}
	for _, value := range strings.Split(r.URL.Query().Get("types"), ",") {
		if value = strings.TrimSpace(value); value != "" {
			selectedTypes[value] = true
		}
	}
	anomaliesOnly := r.URL.Query().Get("anomalies") == "true"
	cellLimit := 1000
	if value, err := strconv.Atoi(r.URL.Query().Get("cellLimit")); err == nil && value > 0 {
		cellLimit = min(value, 5000)
	}
	groupIndex := map[string]*overviewGroup{}
	for _, group := range groups {
		if groupType != "" && group.Type != groupType {
			continue
		}
		if !s.authorizeGroupTarget(r, "resources", "read", group.ID) {
			continue
		}
		groupIndex[group.ID] = &overviewGroup{ID: group.ID, Name: group.Name, Type: group.Type, Path: group.Path}
	}
	resourceGroupSets := map[string]map[string]bool{}
	for _, resource := range resources {
		for _, groupID := range scopes[resource.ID].GroupIDs {
			if _, ok := groupIndex[groupID]; !ok {
				continue
			}
			if resourceGroupSets[resource.ID] == nil {
				resourceGroupSets[resource.ID] = map[string]bool{}
			}
			resourceGroupSets[resource.ID][groupID] = true
		}
	}
	resourceGroups := map[string][]string{}
	for resourceID, groupSet := range resourceGroupSets {
		for groupID := range groupSet {
			resourceGroups[resourceID] = append(resourceGroups[resourceID], groupID)
		}
		sort.Strings(resourceGroups[resourceID])
	}
	health := s.activeAlertHealth()
	onlineAgents := s.onlineAgentIDs(time.Now().UTC())
	maintenance := s.inMaintenance(time.Now().UTC())
	latestMetrics := s.store.LatestMetrics()
	networkRates := s.store.NetworkRates()
	cells := make([]overviewCell, 0, len(resources))
	// Collected separately from cells: cells carry the caller's display filters,
	// while this answers "what needs looking at" across the whole authorized set.
	attention := make([]overviewCell, 0, attentionLimit)
	counts := map[string]int{}
	// How many of each kind, over the whole authorized set, so a screen that
	// loads only some kinds -- every list but the process table leaves processes
	// out -- still counts the same fleet as the banner's total.
	types := map[domain.ResourceType]int{}
	for _, resource := range resources {
		resourceHealth, metricsStale := effectiveResourceHealth(resource, health, onlineAgents, maintenance)
		counts[string(resourceHealth)]++
		types[resource.Type]++
		metric := latestMetrics[resource.ID]
		network := networkRates[resource.ID]
		groupIDs := resourceGroups[resource.ID]
		groupID := ""
		if len(groupIDs) > 0 {
			groupID = groupIDs[0]
		}
		included := selectedGroup == "" || slices.Contains(groupIDs, selectedGroup)
		included = included && (len(selectedTypes) == 0 || selectedTypes[string(resource.Type)])
		included = included && (selectedHealth == "" || string(resourceHealth) == selectedHealth)
		included = included && (!anomaliesOnly || (resourceHealth != domain.HealthHealthy && resourceHealth != domain.HealthMaintenance))
		cell := overviewCell{ID: resource.ID, Name: resource.DisplayName(), Type: resource.Type, Health: resourceHealth, GroupID: groupID, CPU: metric.CPU, Memory: metric.Memory, Disk: metric.Disk, Network: network.Rx + network.Tx, NetworkRx: network.Rx, NetworkTx: network.Tx, Stale: metricsStale}
		if resourceHealth != domain.HealthHealthy && resourceHealth != domain.HealthMaintenance {
			attention = append(attention, cell)
		}
		if included {
			if selectedGroup != "" {
				cell.GroupID = selectedGroup
			}
			cells = append(cells, cell)
		}
		// Group health counts machines, not what runs inside them. Membership is
		// inherited, so a rack holding three hosts also holds their hundreds of
		// processes: right for deciding who may see what, wrong for a tile read
		// at a glance, where one critical container would be a sliver of the
		// bar. The heatmap draws the same line.
		if resource.Type != domain.ResourceProcess {
			for _, id := range groupIDs {
				group := groupIndex[id]
				group.Total++
				switch resourceHealth {
				case domain.HealthHealthy:
					group.Healthy++
				case domain.HealthWarning:
					group.Warning++
				case domain.HealthCritical:
					group.Critical++
				default:
					group.Unknown++
				}
			}
		}
	}
	groupItems := make([]overviewGroup, 0, len(groupIndex))
	for _, group := range groupIndex {
		groupItems = append(groupItems, *group)
	}
	sort.Slice(groupItems, func(i, j int) bool { return groupItems[i].Name < groupItems[j].Name })
	priority := map[domain.Health]int{domain.HealthCritical: 0, domain.HealthWarning: 1, domain.HealthUnknown: 2, domain.HealthMaintenance: 3, domain.HealthHealthy: 4}
	// Machines come first so the cap is never spent on processes before the
	// nodes, VMs and containers the heatmap draws are in.
	sort.Slice(cells, func(i, j int) bool {
		if ri, rj := store.ResourceTypeRank(cells[i].Type), store.ResourceTypeRank(cells[j].Type); ri != rj {
			return ri < rj
		}
		if priority[cells[i].Health] != priority[cells[j].Health] {
			return priority[cells[i].Health] < priority[cells[j].Health]
		}
		return cells[i].Name < cells[j].Name
	})
	cellTotal := len(cells)
	if len(cells) > cellLimit {
		cells = cells[:cellLimit]
	}
	sort.Slice(attention, func(i, j int) bool {
		if priority[attention[i].Health] != priority[attention[j].Health] {
			return priority[attention[i].Health] < priority[attention[j].Health]
		}
		return attention[i].Name < attention[j].Name
	})
	attentionTotal := len(attention)
	if len(attention) > attentionLimit {
		attention = attention[:attentionLimit]
	}
	// Only the entries that survive the cap are enriched, so the lookups are
	// bounded however large the fleet's unhealthy set is.
	for i := range attention {
		resource, ok := s.store.Resource(attention[i].ID)
		if !ok {
			continue
		}
		attention[i].Reason = healthReason(resource, health, attention[i].Stale)
		if agent, found := s.store.Agent(resource.AgentID); found {
			attention[i].Host = agent.Hostname
		}
	}
	activeIncidents := 0
	incidentAllowed := s.resourceAuthorizerWith(r, "incidents", "read", scopes)
	for _, incident := range s.store.ListIncidents() {
		if incident.Status != "resolved" && s.anyTargetAllowed(r, "incidents", "read", incident.ResourceIDs, incidentAllowed) {
			activeIncidents++
		}
	}
	response := map[string]any{"total": len(resources), "healthy": counts[string(domain.HealthHealthy)], "warning": counts[string(domain.HealthWarning)], "critical": counts[string(domain.HealthCritical)], "unknown": counts[string(domain.HealthUnknown)], "types": types, "activeIncidents": activeIncidents, "groups": groupItems, "cells": cells, "cellTotal": cellTotal, "cellLimit": cellLimit, "cellsTruncated": cellTotal > len(cells), "attention": attention, "attentionTotal": attentionTotal, "metrics": s.store.MetricSummaryFor("", s.currentMetricResourceIDsWith(r, time.Now().UTC(), scopes))}
	s.overviewCacheMu.Lock()
	if len(s.overviewCache) > 256 {
		s.overviewCache = map[string]overviewCacheEntry{}
	}
	s.overviewCache[cacheKey] = overviewCacheEntry{value: response, expiresAt: time.Now().Add(2 * time.Second)}
	s.overviewCacheMu.Unlock()
	w.Header().Set("X-KloudView-Cache", "miss")
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) activeAlertHealth() map[string]domain.Health {
	health := map[string]domain.Health{}
	for _, alert := range s.store.ListAlerts() {
		if alert.Status == "resolved" || alert.Status == "silenced" {
			continue
		}
		candidate := domain.HealthWarning
		if alert.Severity == "critical" {
			candidate = domain.HealthCritical
		}
		if health[alert.ResourceID] != domain.HealthCritical {
			health[alert.ResourceID] = candidate
		}
	}
	return health
}
func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	items := []domain.Group{}
	for _, group := range s.store.ListGroups() {
		if s.authorizeGroupTarget(r, "groups", "read", group.ID) {
			items = append(items, group)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var group domain.Group
	if err := readJSON(r, &group); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if code, err := validateGroup(&group); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	if group.ParentID == "" && !s.authorizeConfiguredScope(r, "groups", "create", group.Path, group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "group scope is not assigned")
		return
	}
	if group.ParentID != "" {
		if _, ok := s.store.Group(group.ParentID); !ok {
			writeError(w, http.StatusBadRequest, "parent_not_found", "parent group not found")
			return
		}
		if !s.authorizeGroupTarget(r, "groups", "create", group.ParentID) {
			writeError(w, http.StatusForbidden, "access_denied", "parent group scope is not assigned")
			return
		}
	}
	group.ID = fmt.Sprintf("grp-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusCreated, s.store.PutGroup(group))
}

func (s *Server) updateGroup(w http.ResponseWriter, r *http.Request) {
	var group domain.Group
	if err := readJSON(r, &group); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	group.ID = r.PathValue("id")
	if _, ok := s.store.Group(group.ID); !ok {
		writeError(w, http.StatusNotFound, "not_found", "group not found")
		return
	}
	if !s.authorizeGroupTarget(r, "groups", "update", group.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "group scope is not assigned")
		return
	}
	if code, err := validateGroup(&group); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	if group.ParentID != "" {
		if _, ok := s.store.Group(group.ParentID); !ok {
			writeError(w, http.StatusBadRequest, "parent_not_found", "parent group not found")
			return
		}
		if !s.authorizeGroupTarget(r, "groups", "update", group.ParentID) {
			writeError(w, http.StatusForbidden, "access_denied", "parent group scope is not assigned")
			return
		}
	} else if !s.authorizeConfiguredScope(r, "groups", "update", group.Path, group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "group scope is not assigned")
		return
	}
	if s.store.WouldCreateGroupCycle(group.ID, group.ParentID) {
		writeError(w, http.StatusConflict, "hierarchy_cycle", "parent would create a hierarchy cycle")
		return
	}
	writeJSON(w, http.StatusOK, s.store.PutGroup(group))
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.store.Group(r.PathValue("id")); !ok {
		writeError(w, http.StatusNotFound, "not_found", "group not found")
		return
	}
	if !s.authorizeGroupTarget(r, "groups", "delete", r.PathValue("id")) {
		writeError(w, http.StatusForbidden, "access_denied", "group scope is not assigned")
		return
	}
	if s.store.HasChildGroups(r.PathValue("id")) {
		writeError(w, http.StatusConflict, "group_not_empty", "move or delete child groups first")
		return
	}
	if err := s.store.DeleteGroup(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "group not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createMembership(w http.ResponseWriter, r *http.Request) {
	var member domain.GroupMembership
	if err := readJSON(r, &member); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if member.GroupID == "" || member.ResourceID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "groupId and resourceId are required")
		return
	}
	group, ok := s.store.Group(member.GroupID)
	if !ok {
		writeError(w, http.StatusBadRequest, "group_not_found", "group not found")
		return
	}
	if group.Mode == "dynamic" {
		writeError(w, http.StatusConflict, "dynamic_group", "dynamic group membership is selector-managed")
		return
	}
	if !s.store.HasResource(member.ResourceID) {
		writeError(w, http.StatusBadRequest, "resource_not_found", "resource not found")
		return
	}
	if !s.authorizeGroupTarget(r, "groups", "update", member.GroupID) || !s.authorizeResourceTarget(r, "groups", "update", member.ResourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "membership scope is not assigned")
		return
	}
	member.ID = stableID("membership", member.GroupID+"-"+member.ResourceID)
	writeJSON(w, http.StatusCreated, s.store.PutMembership(member))
}

func (s *Server) listMemberships(w http.ResponseWriter, r *http.Request) {
	allowed := s.resourceAuthorizer(r, "groups", "read")
	items := []domain.GroupMembership{}
	for _, membership := range s.store.ListMemberships(r.URL.Query().Get("groupId")) {
		if allowed(membership.ResourceID) && s.authorizeGroupTarget(r, "groups", "read", membership.GroupID) {
			items = append(items, membership)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) deleteMembership(w http.ResponseWriter, r *http.Request) {
	membership, ok := s.store.Membership(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "membership not found")
		return
	}
	if !s.authorizeGroupTarget(r, "groups", "update", membership.GroupID) || !s.authorizeResourceTarget(r, "groups", "update", membership.ResourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "membership scope is not assigned")
		return
	}
	if err := s.store.DeleteMembership(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "membership not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createRelation(w http.ResponseWriter, r *http.Request) {
	var relation domain.Relation
	if err := readJSON(r, &relation); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if relation.SourceID == "" || relation.TargetID == "" || relation.Type == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "sourceId, targetId and type are required")
		return
	}
	if relation.SourceID == relation.TargetID {
		writeError(w, http.StatusBadRequest, "self_relation", "relation source and target must differ")
		return
	}
	if !map[string]bool{"hosts": true, "runs": true, "contains": true, "depends_on": true}[relation.Type] {
		writeError(w, http.StatusBadRequest, "invalid_relation_type", "unsupported relation type")
		return
	}
	source, sourceOK := s.store.Resource(relation.SourceID)
	target, targetOK := s.store.Resource(relation.TargetID)
	if !sourceOK || !targetOK {
		writeError(w, http.StatusBadRequest, "resource_not_found", "relation source and target resources must exist")
		return
	}
	if err := validateRelationTypes(relation, source, target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_relation_hierarchy", err.Error())
		return
	}
	if scopeInheritingRelationType(relation.Type) && s.store.WouldCreateRelationCycle(relation.SourceID, relation.TargetID) {
		writeError(w, http.StatusConflict, "relation_cycle", "relation would create a hierarchy cycle")
		return
	}
	if !s.authorizeEntityTarget(r, "relations", "create", relation.SourceID) || !s.authorizeEntityTarget(r, "relations", "create", relation.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "relation scope is not assigned")
		return
	}
	relation.ID = stableID("relation", relation.SourceID+"-"+relation.Type+"-"+relation.TargetID)
	writeJSON(w, http.StatusCreated, s.store.PutRelation(relation))
}

func (s *Server) listRelations(w http.ResponseWriter, r *http.Request) {
	allowed := s.entityAuthorizer(r, "relations", "read")
	// A relation is left out when either end is of an excluded type: every
	// process hangs off its host by one, so they outnumber the rest.
	excluded := map[string]bool{}
	if excludedTypes := typeSet(r.URL.Query().Get("excludeTypes")); len(excludedTypes) > 0 {
		for _, resource := range s.store.ListResources() {
			if excludedTypes[string(resource.Type)] {
				excluded[resource.ID] = true
			}
		}
	}
	items := []domain.Relation{}
	for _, relation := range s.store.ListRelations() {
		if excluded[relation.SourceID] || excluded[relation.TargetID] {
			continue
		}
		if allowed(relation.SourceID) && allowed(relation.TargetID) {
			items = append(items, relation)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) deleteRelation(w http.ResponseWriter, r *http.Request) {
	relation, ok := s.store.Relation(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "relation not found")
		return
	}
	if !s.authorizeEntityTarget(r, "relations", "delete", relation.SourceID) || !s.authorizeEntityTarget(r, "relations", "delete", relation.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "relation scope is not assigned")
		return
	}
	if err := s.store.DeleteRelation(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "relation not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ingestMetric(w http.ResponseWriter, r *http.Request) {
	// Read once into a shape that can tell a reading sent as zero from one
	// nobody sent. cpu, memory and disk have a field each, and 0% cpu is a
	// real reading, so this handler is the only place that can know which it
	// was: everything downstream sees a float64.
	var body struct {
		domain.MetricSample
		CPU    *float64 `json:"cpu"`
		Memory *float64 `json:"memory"`
		Disk   *float64 `json:"disk"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	sample := body.MetricSample
	absent := []string{}
	for _, reading := range []struct {
		name  string
		value *float64
		field *float64
	}{{"cpu", body.CPU, &sample.CPU}, {"memory", body.Memory, &sample.Memory}, {"disk", body.Disk, &sample.Disk}} {
		if reading.value == nil {
			absent = append(absent, reading.name)
			continue
		}
		*reading.field = *reading.value
	}
	if sample.ResourceID == "" {
		writeError(w, http.StatusBadRequest, "resource_required", "resourceId is required")
		return
	}
	resource, ok := s.store.Resource(sample.ResourceID)
	if !ok {
		writeError(w, http.StatusNotFound, "resource_not_found", "resource is not registered")
		return
	}
	if resource.AgentID != r.PathValue("id") {
		writeError(w, http.StatusForbidden, "resource_ownership_mismatch", "resource is managed by another agent")
		return
	}
	// Measured before validation, so a sample refused for its time still
	// tells the console why.
	s.clocks.observe(resource.AgentID, sample.Timestamp, time.Now().UTC())
	if err := validateMetricSample(sample, time.Now().UTC()); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_metric", err.Error())
		return
	}
	if sample.Timestamp.IsZero() {
		sample.Timestamp = time.Now().UTC()
	}
	// The timestamp is the node's own clock, so it says nothing about when the
	// reading was collected in the server's terms. The token does.
	arrived := time.Now().UTC()
	s.facts.observeMetric(sample.ResourceID, metricProof{
		factProof: factProof{of: sample.Timestamp, after: collectedAfter(r, arrived)},
		arrived:   arrived,
		absent:    absent,
	})
	s.recordSample(sample)
	w.WriteHeader(http.StatusAccepted)
}

// recordSample stores a sample and checks the metric rules against it. The
// resource's sample before it is kept for rules on how far a counter rose.
//
// A sample no newer than the one already held is the past arriving late: an
// agent resending what it kept through an outage, or a resend of a request
// whose response was lost. It goes into the charts, but rules judge the
// present, so it neither fires nor resolves anything.
func (s *Server) recordSample(sample domain.MetricSample) {
	previous, known := s.store.LatestMetric(sample.ResourceID)
	s.store.AddMetric(sample)
	if known && !sample.Timestamp.After(previous.Timestamp) {
		return
	}
	s.evaluateRules(sample, previous, s.store.NetworkRate(sample.ResourceID))
}

func (s *Server) evaluateRules(sample, previous domain.MetricSample, network domain.NetworkRate) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	now := time.Now().UTC()
	for _, rule := range s.store.ListAlertRules() {
		// A log count is summed from log reports, never read off a sample,
		// even one that carries a value by the same name.
		if !rule.Enabled || !rule.IsMetric() || logCountRule(rule) {
			continue
		}
		if !s.store.ResourceMatchesScope(sample.ResourceID, rule.ScopePath, rule.Selector) {
			continue
		}
		if s.alertSilenced(sample.ResourceID, now) {
			continue
		}
		if rule.Operator == domain.OperatorIncreased {
			rise, known := counterRise(rule.Metric, sample, previous)
			if !known {
				continue
			}
			summary := fmt.Sprintf("%s rose by %.2f since the previous sample, more than %.2f", rule.Metric, rise, rule.Threshold)
			s.observeCondition(rule, sample.ResourceID, "", rise > rule.Threshold, summary, now)
			continue
		}
		value, ok := metricValue(rule.Metric, sample, network)
		if !ok {
			continue
		}
		summary := fmt.Sprintf("%s %s %.2f, observed %.2f", rule.Metric, rule.Operator, rule.Threshold, value)
		s.observeCondition(rule, sample.ResourceID, "", compareMetric(value, rule.Operator, rule.Threshold), summary, now)
	}
}

// alertKey names one condition the server tracks: a rule on a resource, and
// for a service, process, port or mount rule one of the targets it watches.
func alertKey(ruleID, resourceID, unit string) string {
	if unit == "" {
		return ruleID + ":" + resourceID
	}
	return ruleID + ":" + resourceID + ":" + unit
}

// observeCondition is every rule kind's alert lifecycle. A condition that holds
// starts a clock; once it has held for the rule's duration the alert fires.
// A condition that no longer holds stops the clock and resolves the alert.
// The caller holds alertMu.
func (s *Server) observeCondition(rule domain.AlertRule, resourceID, unit string, breached bool, summary string, now time.Time) {
	key := alertKey(rule.ID, resourceID, unit)
	if !breached {
		delete(s.breaches, key)
		if alertID, exists := s.activeAlerts[key]; exists {
			if alert, found := s.store.Alert(alertID); found {
				alert.Status = "resolved"
				alert = s.store.PutAlert(alert)
				s.processAlertEvent(alert, "resolved")
			}
			delete(s.activeAlerts, key)
		}
		return
	}
	started, exists := s.breaches[key]
	if !exists {
		s.breaches[key] = now
		started = now
	}
	// A log count's duration is the window it is counted over, so it fires
	// as soon as the count crosses; holding it for the duration again would
	// wait out a burst before reporting it.
	hold, err := time.ParseDuration(rule.Duration)
	if logCountRule(rule) {
		hold = 0
	}
	if err != nil || now.Sub(started) < hold {
		return
	}
	if _, exists := s.activeAlerts[key]; exists {
		return
	}
	alert := domain.Alert{ID: fmt.Sprintf("alert-%d", time.Now().UnixNano()), RuleID: rule.ID, Name: rule.Name, Severity: rule.Severity, Status: "firing", ResourceID: resourceID, Unit: unit, Summary: summary, StartedAt: started}
	alert = s.store.PutAlert(alert)
	s.activeAlerts[key] = alert.ID
	s.processAlertEvent(alert, "firing")
}

// metricValue resolves the name a rule is written against. The two network
// rates are derived from counters rather than stored, so they are answered
// here; everything else the sample knows about itself.
func metricValue(metric string, sample domain.MetricSample, network domain.NetworkRate) (float64, bool) {
	switch metric {
	case "network_rx_rate":
		return network.Rx, true
	case "network_tx_rate":
		return network.Tx, true
	}
	return sample.Value(metric)
}

// counterRise is how far a cumulative reading rose since the previous sample.
// It is unknown on a resource's first sample, when the previous sample lacks
// the reading or is not older, and when the counter went down: a restart or a
// wrap started it again, and how far it rose since is not known.
func counterRise(metric string, sample, previous domain.MetricSample) (float64, bool) {
	now, ok := sample.Value(metric)
	before, had := previous.Value(metric)
	if !ok || !had || !previous.Timestamp.Before(sample.Timestamp) || now < before {
		return 0, false
	}
	return now - before, true
}

func compareMetric(value float64, operator string, threshold float64) bool {
	switch operator {
	case ">":
		return value > threshold
	case ">=":
		return value >= threshold
	case "<":
		return value < threshold
	case "<=":
		return value <= threshold
	case "==":
		return value == threshold
	default:
		return false
	}
}

func (s *Server) listMetrics(w http.ResponseWriter, r *http.Request) {
	resourceID := r.PathValue("id")
	if !s.authorizeResourceTarget(r, "metrics", "read", resourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "metric resource scope is not assigned")
		return
	}
	from, to, ranged, err := parseMetricWindow(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_time", err.Error())
		return
	}
	if !ranged {
		s.listRecentMetrics(w, r, resourceID)
		return
	}
	if s.metricHistory == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": filterSamples(s.store.Metrics(resourceID), from, to), "from": from, "to": to, "source": "memory"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	items, err := s.metricHistory(ctx, resourceID, from, to)
	if err != nil {
		writeError(w, http.StatusBadGateway, "history_unavailable", "metric history could not be read")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "from": from, "to": to, "source": "history"})
}

// listRecentMetrics answers with the series memory holds. While a restart is
// still loading the last day, memory holds minutes of it, so the day is read
// from the database and what arrived since is merged over it. Should that
// read fail, the minutes are what there is, and the answer says so.
func (s *Server) listRecentMetrics(w http.ResponseWriter, r *http.Request, resourceID string) {
	if s.recentMetrics == nil || !s.store.RecentMetricsLoading() {
		writeJSON(w, http.StatusOK, map[string]any{"items": s.store.Metrics(resourceID)})
		return
	}
	select {
	case s.recentReads <- struct{}{}:
		defer func() { <-s.recentReads }()
	default:
		writeJSON(w, http.StatusOK, map[string]any{"items": s.store.Metrics(resourceID), "loading": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	loaded, err := s.recentMetrics(ctx, resourceID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": s.store.Metrics(resourceID), "loading": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.MetricsWith(resourceID, loaded)})
}

// parseMetricWindow reads from/to. Absent both, the caller serves the live
// window; to alone defaults to an hour before it.
func parseMetricWindow(r *http.Request) (time.Time, time.Time, bool, error) {
	rawFrom := strings.TrimSpace(r.URL.Query().Get("from"))
	rawTo := strings.TrimSpace(r.URL.Query().Get("to"))
	if rawFrom == "" && rawTo == "" {
		return time.Time{}, time.Time{}, false, nil
	}
	to := time.Now().UTC()
	if rawTo != "" {
		parsed, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			return time.Time{}, time.Time{}, false, errors.New("to must be an RFC3339 timestamp")
		}
		to = parsed.UTC()
	}
	from := to.Add(-time.Hour)
	if rawFrom != "" {
		parsed, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			return time.Time{}, time.Time{}, false, errors.New("from must be an RFC3339 timestamp")
		}
		from = parsed.UTC()
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, false, errors.New("from must precede to")
	}
	if to.Sub(from) > 400*24*time.Hour {
		return time.Time{}, time.Time{}, false, errors.New("window must not exceed 400 days")
	}
	return from, to, true, nil
}

func filterSamples(items []domain.MetricSample, from, to time.Time) []domain.MetricSample {
	window := make([]domain.MetricSample, 0, len(items))
	for _, item := range items {
		if !item.Timestamp.Before(from) && !item.Timestamp.After(to) {
			window = append(window, item)
		}
	}
	return window
}
func (s *Server) metricSummary(w http.ResponseWriter, r *http.Request) {
	resourceID := r.URL.Query().Get("resourceId")
	if resourceID != "" && !s.authorizeResourceTarget(r, "metrics", "read", resourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "metric resource scope is not assigned")
		return
	}
	writeJSON(w, http.StatusOK, s.store.MetricSummaryFor(resourceID, s.currentMetricResourceIDs(r, time.Now().UTC())))
}

// maxTimeseriesResources bounds one narrowed timeseries request.
const maxTimeseriesResources = 1000

func (s *Server) metricTimeseries(w http.ResponseWriter, r *http.Request) {
	minutes := 60
	if value, err := strconv.Atoi(r.URL.Query().Get("minutes")); err == nil && value > 0 {
		minutes = min(value, 24*60)
	}
	bucketSeconds := 60
	if value, err := strconv.Atoi(r.URL.Query().Get("bucketSeconds")); err == nil && value >= 10 {
		bucketSeconds = min(value, 3600)
	}
	since := time.Now().UTC().Add(-time.Duration(minutes) * time.Minute)
	allowed := s.visibleResourceIDs(r, "metrics")
	// resourceIds narrows the series to some resources, a group's nodes for
	// instance, and never widens it past what the caller may read.
	if list := r.URL.Query().Get("resourceIds"); list != "" {
		ids := strings.Split(list, ",")
		if len(ids) > maxTimeseriesResources {
			writeError(w, http.StatusBadRequest, "too_many_resources", fmt.Sprintf("resourceIds takes at most %d ids", maxTimeseriesResources))
			return
		}
		narrowed := map[string]bool{}
		for _, id := range ids {
			if id = strings.TrimSpace(id); allowed[id] {
				narrowed[id] = true
			}
		}
		allowed = narrowed
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.AggregatedMetricsFor(since, time.Duration(bucketSeconds)*time.Second, allowed), "loading": s.store.RecentMetricsLoading()})
}

func (s *Server) createAlert(w http.ResponseWriter, r *http.Request) {
	var alert domain.Alert
	if err := readJSON(r, &alert); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if alert.Name == "" || alert.ResourceID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "name and resourceId are required")
		return
	}
	if !s.authorizeResourceTarget(r, "alerts", "create", alert.ResourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "alert resource scope is not assigned")
		return
	}
	if alert.Severity == "" {
		alert.Severity = "warning"
	}
	if alert.Status == "" {
		alert.Status = "firing"
	}
	if alert.Severity != "warning" && alert.Severity != "critical" {
		writeError(w, http.StatusBadRequest, "invalid_severity", "severity must be warning or critical")
		return
	}
	if alert.Status != "firing" && alert.Status != "acknowledged" && alert.Status != "resolved" && alert.Status != "silenced" {
		writeError(w, http.StatusBadRequest, "invalid_status", "unsupported alert status")
		return
	}
	alert.ID = fmt.Sprintf("alert-%d", time.Now().UnixNano())
	alert = s.store.PutAlert(alert)
	s.processAlertEvent(alert, "firing")
	writeJSON(w, http.StatusCreated, alert)
}

func (s *Server) updateAlert(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.store.Alert(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert not found")
		return
	}
	var alert domain.Alert
	if err := readJSON(r, &alert); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if alert.Name == "" || alert.ResourceID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "name and resourceId are required")
		return
	}
	if !s.authorizeResourceTarget(r, "alerts", "update", previous.ResourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "alert resource scope is not assigned")
		return
	}
	if alert.Status != "firing" && alert.Status != "acknowledged" && alert.Status != "resolved" && alert.Status != "silenced" {
		writeError(w, http.StatusBadRequest, "invalid_status", "unsupported alert status")
		return
	}
	if alert.Severity != "warning" && alert.Severity != "critical" {
		writeError(w, http.StatusBadRequest, "invalid_severity", "severity must be warning or critical")
		return
	}
	alert.ID = r.PathValue("id")
	alert.RuleID = previous.RuleID
	alert.ResourceID = previous.ResourceID
	alert = s.store.PutAlert(alert)
	if alert.Status == "resolved" || alert.Status == "silenced" {
		s.clearAlertTracking(previous)
	}
	if alert.Status != previous.Status && (alert.Status == "firing" || alert.Status == "resolved") {
		s.processAlertEvent(alert, alert.Status)
	} else {
		s.recomputeInhibitions()
	}
	writeJSON(w, http.StatusOK, alert)
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	items := []domain.Alert{}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	status, severity := r.URL.Query().Get("status"), r.URL.Query().Get("severity")
	allowed := s.alertAuthorizer(r)
	for _, alert := range s.store.ListAlerts() {
		if allowed(alert) &&
			(query == "" || strings.Contains(strings.ToLower(alert.Name+" "+alert.ResourceID+" "+alert.Summary), query)) &&
			(status == "" || alert.Status == status) && (severity == "" || alert.Severity == severity) {
			items = append(items, alert)
		}
	}
	limit := 200
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, 1000)
	}
	start := 0
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		parts, valid := decodeCursor(cursor, 2)
		if !valid {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor is invalid")
			return
		}
		for start < len(items) && (items[start].UpdatedAt.Format(time.RFC3339Nano) > parts[0] || items[start].UpdatedAt.Format(time.RFC3339Nano) == parts[0] && items[start].ID >= parts[1]) {
			start++
		}
	}
	end := min(start+limit, len(items))
	response := map[string]any{"items": items[start:end], "total": len(items), "limit": limit}
	if end < len(items) {
		last := items[end-1]
		response["nextCursor"] = encodeCursor(last.UpdatedAt.Format(time.RFC3339Nano), last.ID)
	}
	writeJSON(w, http.StatusOK, response)
}
func (s *Server) deleteAlert(w http.ResponseWriter, r *http.Request) {
	alert, ok := s.store.Alert(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert not found")
		return
	}
	if !s.authorizeResourceTarget(r, "alerts", "delete", alert.ResourceID) {
		writeError(w, http.StatusForbidden, "access_denied", "alert resource scope is not assigned")
		return
	}
	if err := s.store.DeleteAlert(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "alert not found")
		return
	}
	s.clearAlertTracking(alert)
	w.WriteHeader(http.StatusNoContent)
}

// getIncident fetches one incident by itself.
//
// A shared link to an incident arrives before the console has loaded any list,
// so a page that could only find an incident among the ones already fetched
// dropped the reader on the dashboard instead. Every view is addressable, and
// that means reachable cold.
func (s *Server) getIncident(w http.ResponseWriter, r *http.Request) {
	incident, ok := s.store.Incident(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	if !s.authorizeAllTargets(r, "incidents", "read", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	writeJSON(w, http.StatusOK, incident)
}

func (s *Server) createIncident(w http.ResponseWriter, r *http.Request) {
	var incident domain.Incident
	if err := readJSON(r, &incident); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.validateIncident(&incident); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_incident", err.Error())
		return
	}
	if !s.authorizeAllTargets(r, "incidents", "create", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	incident.ID = fmt.Sprintf("incident-%d", time.Now().UnixNano())
	incident = s.store.PutIncident(incident)
	s.store.AddIncidentEvent(domain.IncidentEvent{ID: fmt.Sprintf("incident-event-%d", time.Now().UnixNano()), IncidentID: incident.ID, Type: "declared", Actor: s.subjectFromRequest(r), Message: "Incident declared", CreatedAt: time.Now().UTC()})
	writeJSON(w, http.StatusCreated, incident)
}

func (s *Server) updateIncident(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.store.Incident(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	var incident domain.Incident
	if err := readJSON(r, &incident); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.validateIncident(&incident); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_incident", err.Error())
		return
	}
	if !s.authorizeAllTargets(r, "incidents", "update", previous.ResourceIDs) || !s.authorizeAllTargets(r, "incidents", "update", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	incident.ID = r.PathValue("id")
	incident = s.store.PutIncident(incident)
	if previous.Status != incident.Status {
		s.store.AddIncidentEvent(domain.IncidentEvent{ID: fmt.Sprintf("incident-event-%d", time.Now().UnixNano()), IncidentID: incident.ID, Type: "status", Actor: s.subjectFromRequest(r), Message: "Status changed to " + incident.Status, Metadata: map[string]string{"from": previous.Status, "to": incident.Status}, CreatedAt: time.Now().UTC()})
	}
	writeJSON(w, http.StatusOK, incident)
}

func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	allowed := s.resourceAuthorizer(r, "incidents", "read")
	anyAllowed := s.anyTargetAuthorizer(r, "incidents", "read")
	items := []domain.Incident{}
	for _, incident := range s.store.ListIncidents() {
		if !anyAllowed(incident.ResourceIDs) {
			continue
		}
		visibleResources := []string{}
		for _, resourceID := range incident.ResourceIDs {
			if allowed(resourceID) {
				visibleResources = append(visibleResources, resourceID)
			}
		}
		incident.ResourceIDs = visibleResources
		items = append(items, incident)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) deleteIncident(w http.ResponseWriter, r *http.Request) {
	incident, ok := s.store.Incident(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	if !s.authorizeAllTargets(r, "incidents", "delete", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	if err := s.store.DeleteIncident(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Evidence attached to an incident: the handful of log lines someone picked
// out of a read as the reason they concluded what they did.
//
// A read's own output is held for thirty minutes and then let go, which is
// right for a page someone is looking at and wrong for the two lines that
// explain an outage. Those belong to the incident, and they have to outlive
// the read, the node, and the person who found them.
//
// So they are copied into the incident rather than referenced. That means they
// land in the state document, which is rewritten whole every few seconds, so
// what can be attached is an excerpt and not a log: enough to carry a finding,
// not enough to make the document expensive.
const (
	evidenceMaxBytes = 4 << 10
	evidenceMaxLines = 40
)

func validateIncidentEvidence(metadata map[string]string) error {
	excerpt, ok := metadata["excerpt"]
	if !ok {
		return nil
	}
	if strings.TrimSpace(excerpt) == "" {
		return errors.New("excerpt is empty")
	}
	if len(excerpt) > evidenceMaxBytes {
		return fmt.Errorf("excerpt is %d bytes; attach at most %d", len(excerpt), evidenceMaxBytes)
	}
	if lines := strings.Count(excerpt, "\n") + 1; lines > evidenceMaxLines {
		return fmt.Errorf("excerpt is %d lines; attach at most %d", lines, evidenceMaxLines)
	}
	return nil
}

func (s *Server) createIncidentEvent(w http.ResponseWriter, r *http.Request) {
	incident, ok := s.store.Incident(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	if !s.authorizeAnyTarget(r, "incidents", "update", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	var input struct {
		Type     string            `json:"type"`
		Message  string            `json:"message"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Message == "" {
		writeError(w, http.StatusBadRequest, "message_required", "message is required")
		return
	}
	if input.Type == "" {
		input.Type = "note"
	}
	if err := validateIncidentEvidence(input.Metadata); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_evidence", err.Error())
		return
	}
	event := domain.IncidentEvent{ID: fmt.Sprintf("incident-event-%d", time.Now().UnixNano()), IncidentID: r.PathValue("id"), Type: input.Type, Actor: s.subjectFromRequest(r), Message: input.Message, Metadata: input.Metadata, CreatedAt: time.Now().UTC()}
	writeJSON(w, http.StatusCreated, s.store.AddIncidentEvent(event))
}
func (s *Server) listIncidentEvents(w http.ResponseWriter, r *http.Request) {
	incident, ok := s.store.Incident(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "incident not found")
		return
	}
	if !s.authorizeAnyTarget(r, "incidents", "read", incident.ResourceIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "incident resource scope is not assigned")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.IncidentEvents(r.PathValue("id"))})
}

// operationNeedsApproval names the operation types that wait for approval.
// Every action that changes something does: holding a bank's database down,
// promoting a standby and moving a service address are all at least as much a
// decision as a restart, and one of them is harder to take back.
func operationNeedsApproval(operationType string) bool {
	return domain.ActuatorAction(operationType)
}

func (s *Server) createOperation(w http.ResponseWriter, r *http.Request) {
	var operation domain.Operation
	if err := readJSON(r, &operation); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if operation.Type == "" || len(operation.TargetIDs) == 0 || operation.Reason == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "type, targetIds and reason are required")
		return
	}
	if err := s.validateExecutionTarget(operation.TargetIDs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	if !s.authorizeResourceTarget(r, "operations", "create", operation.TargetIDs[0]) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	if !supportedOperationTypes[operation.Type] {
		writeError(w, http.StatusBadRequest, "unsupported_operation", "operation type is not supported")
		return
	}
	if err := validateOperationParameters(operation.Type, operation.Parameters); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameters", err.Error())
		return
	}
	// Never two writers. One operation on one host carries no fence, no
	// declaration and no record, so an action that would let a host write is
	// held to what this server's own records say about whose data it is. See
	// write_ownership.go.
	if code, refusal := s.operationRefused(r.Context(), operation.Type, operation.Parameters, operation.TargetIDs); refusal != "" {
		writeError(w, http.StatusConflict, code, refusal)
		return
	}
	operation.ID = fmt.Sprintf("operation-%d", time.Now().UnixNano())
	operation.RequestedBy = s.subjectFromRequest(r)
	operation.ApprovedBy = ""
	operation.Status = "pending"
	if operationNeedsApproval(operation.Type) {
		operation.Status = "awaiting_approval"
		operation.ApprovedBy = ""
	}
	writeJSON(w, http.StatusCreated, s.store.PutOperation(operation))
}

func (s *Server) listOperations(w http.ResponseWriter, r *http.Request) {
	allowed := s.anyTargetAuthorizer(r, "operations", "read")
	items := []domain.Operation{}
	for _, operation := range s.store.ListOperations() {
		if allowed(operation.TargetIDs) {
			items = append(items, operation)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// getOperationReport returns a log read's full answer.
//
// It does not live in the operation because the operation lives in the state
// document, which is rewritten whole every few seconds and is bounded at four
// kilobytes for that reason. A read of one host's last two hours is eighty-six
// kilobytes, so the operation carries a line saying how much there is and the
// text is held here, in memory, for as long as anyone is likely to be reading
// it.
func (s *Server) getOperationReport(w http.ResponseWriter, r *http.Request) {
	operation, ok := s.store.Operation(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "operation not found")
		return
	}
	// Scope is re-derived from the operation's own targets, not taken from the
	// header, the same way every other read of an operation does it.
	if !s.authorizeAllTargets(r, "operations", "read", operation.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "operation target scope is not assigned")
		return
	}
	text, held := s.store.Report(operation.ID)
	if !held {
		writeError(w, http.StatusNotFound, "report_expired", "the output for this operation is no longer held; run the read again")
		return
	}
	// Masked on the way out for every reader without the raw grant, which is
	// the policy the log page has always held and this route did not. It is
	// the same text from the same hosts; being reached through an operation
	// rather than through the log page is not a reason to see more of it.
	//
	// It matters more now than it did: a recovery captures a log on the
	// operator's behalf on every run, where before a person had to ask for a
	// read deliberately.
	raw := s.canReadRawLogs(r)
	if !raw {
		lines := strings.Split(text, "\n")
		for index := range lines {
			lines[index] = redactSecrets(lines[index])
		}
		text = strings.Join(lines, "\n")
	}
	// raw says which it is, as the log page's answer does, so a reader is
	// never left wondering whether a line simply had no secret in it.
	writeJSON(w, http.StatusOK, map[string]any{"operationId": operation.ID, "text": text, "bytes": len(text), "raw": raw})
}

func (s *Server) approveOperation(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.Operation(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "operation not found")
		return
	}
	if !s.authorizeAllTargets(r, "operations", "approve", current.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "operation target scope is not assigned")
		return
	}
	// Read again here: the primary may have come back since this was asked for,
	// and approving is what sends it.
	if code, refusal := s.operationRefused(r.Context(), current.Type, current.Parameters, current.TargetIDs); refusal != "" {
		writeError(w, http.StatusConflict, code, refusal)
		return
	}
	approver := s.subjectFromRequest(r)
	allowSelf := s.authorizeAllTargets(r, "operations", "approve-self", current.TargetIDs)
	operation, err := s.store.ApproveOperation(r.PathValue("id"), approver, allowSelf)
	if err != nil {
		writeError(w, http.StatusConflict, "operation_not_approved", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

// ruleInput is a rule as a create or an edit sends it, with why.
type ruleInput struct {
	domain.AlertRule
	Reason string `json:"reason"`
}

// readRuleInput reads a rule and the reason it is written.
func readRuleInput(w http.ResponseWriter, r *http.Request) (domain.AlertRule, string, bool) {
	var input ruleInput
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return domain.AlertRule{}, "", false
	}
	reason, err := ruleReason(input.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_reason", err.Error())
		return domain.AlertRule{}, "", false
	}
	return input.AlertRule, reason, true
}

func (s *Server) createAlertRule(w http.ResponseWriter, r *http.Request) {
	rule, reason, ok := readRuleInput(w, r)
	if !ok {
		return
	}
	if err := validateAlertRule(rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "create", rule.ScopePath, rule.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert rule scope is not assigned")
		return
	}
	rule.ID = fmt.Sprintf("alert-rule-%d", time.Now().UnixNano())
	if err := s.checkCollectionLimits(withRule(s.store.ListAlertRules(), rule), rule); err != nil {
		writeCollectionError(w, err)
		return
	}
	stored := s.store.PutAlertRule(rule)
	s.recordRuleChange(r, nil, &stored, reason)
	writeJSON(w, http.StatusCreated, stored)
}
func (s *Server) updateAlertRule(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.store.AlertRule(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert rule not found")
		return
	}
	rule, reason, ok := readRuleInput(w, r)
	if !ok {
		return
	}
	if err := validateAlertRule(rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "update", previous.ScopePath, previous.Selector) || !s.authorizeConfiguredScope(r, "alert-rules", "update", rule.ScopePath, rule.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert rule scope is not assigned")
		return
	}
	rule.ID = r.PathValue("id")
	if err := s.checkCollectionLimits(withRule(s.store.ListAlertRules(), rule), rule); err != nil {
		writeCollectionError(w, err)
		return
	}
	s.deactivateAlertRule(rule.ID)
	stored := s.store.PutAlertRule(rule)
	s.recordRuleChange(r, &previous, &stored, reason)
	writeJSON(w, http.StatusOK, stored)
}
func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	items := []domain.AlertRule{}
	for _, rule := range s.store.ListAlertRules() {
		if s.mayReadAlertRule(r, rule) {
			items = append(items, rule)
		}
	}
	options := s.reportedWatchOptions(r)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "metrics": domain.MetricCatalog, "reportedMetrics": s.reportedFamilyReadings(r), "reportedServices": options.Services, "reportedProcesses": options.Processes, "reportedPorts": options.Ports, "reportedMounts": options.Mounts})
}

func (s *Server) mayReadAlertRule(r *http.Request, rule domain.AlertRule) bool {
	return s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: "alert-rules", Action: "read", ResourcePath: rule.ScopePath, Tags: rule.Selector}).Allowed
}

// reportedFamilyReadings are the per-mount, per-disk and per-NIC names the
// caller's nodes sent in their latest sample, so the rule form can offer
// fs_var_lib_mysql rather than make the operator spell it.
func (s *Server) reportedFamilyReadings(r *http.Request) []string {
	visible := s.visibleResourceIDs(r, "metrics")
	names := map[string]bool{}
	for resourceID, sample := range s.store.LatestMetrics() {
		if !visible[resourceID] {
			continue
		}
		for name := range sample.Values {
			if reading, ok := domain.LookupMetric(name); ok && reading.Family {
				names[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}
func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := s.store.AlertRule(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert rule not found")
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "delete", rule.ScopePath, rule.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert rule scope is not assigned")
		return
	}
	reason, err := ruleReason(r.URL.Query().Get("reason"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_reason", err.Error())
		return
	}
	if err := s.store.DeleteAlertRule(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "alert rule not found")
		return
	}
	s.recordRuleChange(r, &rule, nil, reason)
	s.deactivateAlertRule(rule.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clearAlertTracking(alert domain.Alert) {
	if alert.RuleID == "" {
		return
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	key := alertKey(alert.RuleID, alert.ResourceID, alert.Unit)
	delete(s.activeAlerts, key)
	delete(s.breaches, key)
}

func (s *Server) deactivateAlertRule(ruleID string) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	for _, alert := range s.store.ListAlerts() {
		if alert.RuleID == ruleID && alert.Status != "resolved" && alert.Status != "silenced" {
			alert.Status = "resolved"
			s.store.PutAlert(alert)
		}
	}
	prefix := ruleID + ":"
	for key := range s.activeAlerts {
		if strings.HasPrefix(key, prefix) {
			delete(s.activeAlerts, key)
			delete(s.breaches, key)
		}
	}
}

func (s *Server) createAlertSilence(w http.ResponseWriter, r *http.Request) {
	var silence domain.AlertSilence
	if err := readJSON(r, &silence); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateAlertSilence(silence); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_silence", err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "create", silence.ScopePath, silence.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert silence scope is not assigned")
		return
	}
	if !s.authorizeSilenceResources(w, r, "create", silence) {
		return
	}
	silence.ID = fmt.Sprintf("alert-silence-%d", time.Now().UnixNano())
	silence.CreatedBy = s.subjectFromRequest(r)
	silence = s.store.PutAlertSilence(silence)
	s.applyAlertSilence(silence)
	s.invalidateOverview()
	writeJSON(w, http.StatusCreated, silence)
}

func (s *Server) updateAlertSilence(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.store.AlertSilence(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert silence not found")
		return
	}
	var silence domain.AlertSilence
	if err := readJSON(r, &silence); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateAlertSilence(silence); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_silence", err.Error())
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "update", previous.ScopePath, previous.Selector) || !s.authorizeConfiguredScope(r, "alert-rules", "update", silence.ScopePath, silence.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert silence scope is not assigned")
		return
	}
	if !s.authorizeSilenceResources(w, r, "update", silence) {
		return
	}
	silence.ID = previous.ID
	silence.CreatedBy = previous.CreatedBy
	silence = s.store.PutAlertSilence(silence)
	s.applyAlertSilence(silence)
	s.invalidateOverview()
	writeJSON(w, http.StatusOK, silence)
}

func (s *Server) listAlertSilences(w http.ResponseWriter, r *http.Request) {
	items := []domain.AlertSilence{}
	for _, silence := range s.store.ListAlertSilences() {
		if s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: "alert-rules", Action: "read", ResourcePath: silence.ScopePath, Tags: silence.Selector}).Allowed {
			items = append(items, silence)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// listSilenceAlerts answers what happened under a silence: every alert on a
// resource it covers that was open at some moment of its window, oldest
// first. Their status says which the silence held (silenced) and which it did
// not reach. A rule does not evaluate a silenced resource, so a condition that
// began and ended inside the window raised no alert and is not here.
func (s *Server) listSilenceAlerts(w http.ResponseWriter, r *http.Request) {
	silence, ok := s.store.AlertSilence(r.PathValue("id"))
	if !ok || !s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: "alert-rules", Action: "read", ResourcePath: silence.ScopePath, Tags: silence.Selector}).Allowed {
		writeError(w, http.StatusNotFound, "not_found", "alert silence not found")
		return
	}
	allowed := s.alertAuthorizer(r)
	items := []domain.Alert{}
	for _, alert := range s.store.ListAlerts() {
		if silence.Overlaps(alert) && allowed(alert) && s.silenceCovers(silence, alert.ResourceID) {
			items = append(items, alert)
		}
	}
	slices.SortFunc(items, func(a, b domain.Alert) int { return a.StartedAt.Compare(b.StartedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) deleteAlertSilence(w http.ResponseWriter, r *http.Request) {
	silence, ok := s.store.AlertSilence(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "alert silence not found")
		return
	}
	if !s.authorizeConfiguredScope(r, "alert-rules", "delete", silence.ScopePath, silence.Selector) {
		writeError(w, http.StatusForbidden, "access_denied", "alert silence scope is not assigned")
		return
	}
	if err := s.store.DeleteAlertSilence(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "alert silence not found")
		return
	}
	s.invalidateOverview()
	w.WriteHeader(http.StatusNoContent)
}

// invalidateOverview drops the cached dashboards. A silence puts resources in
// or out of maintenance, which is their health: an operator who just opened
// a window should see it at once, not one cache interval later.
func (s *Server) invalidateOverview() {
	s.overviewCacheMu.Lock()
	s.overviewCache = map[string]overviewCacheEntry{}
	s.overviewCacheMu.Unlock()
}

// authorizeSilenceResources checks each resource a silence names: it must
// exist, and the caller must be able to silence it where it sits. A list of
// IDs is otherwise a way to reach hosts outside the caller's scope.
func (s *Server) authorizeSilenceResources(w http.ResponseWriter, r *http.Request, action string, silence domain.AlertSilence) bool {
	for _, id := range silence.ResourceIDs {
		if _, ok := s.store.Resource(id); !ok {
			writeError(w, http.StatusBadRequest, "invalid_silence", "unknown resource "+id)
			return false
		}
		if !s.authorizeResourceTarget(r, "alert-rules", action, id) {
			writeError(w, http.StatusForbidden, "access_denied", "alert silence resource is not assigned")
			return false
		}
	}
	return true
}

func (s *Server) silenceCovers(silence domain.AlertSilence, resourceID string) bool {
	return silence.Covers(resourceID) && s.store.ResourceMatchesScope(resourceID, silence.ScopePath, silence.Selector)
}

func (s *Server) alertSilenced(resourceID string, now time.Time) bool {
	for _, silence := range s.store.ListAlertSilences() {
		if silence.ActiveAt(now) && s.silenceCovers(silence, resourceID) {
			return true
		}
	}
	return false
}

// inMaintenance is every resource an active silence covers. Planned work is
// shown as planned work: a host being rebooted under a silence would
// otherwise read as an outage on every map.
func (s *Server) inMaintenance(now time.Time) map[string]bool {
	covered := map[string]bool{}
	active := []domain.AlertSilence{}
	for _, silence := range s.store.ListAlertSilences() {
		if silence.ActiveAt(now) {
			active = append(active, silence)
		}
	}
	if len(active) == 0 {
		return covered
	}
	for _, resource := range s.store.ListResources() {
		for _, silence := range active {
			if s.silenceCovers(silence, resource.ID) {
				covered[resource.ID] = true
				break
			}
		}
	}
	return covered
}

func (s *Server) applyAlertSilence(silence domain.AlertSilence) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	now := time.Now().UTC()
	if now.Before(silence.StartsAt) || !now.Before(silence.EndsAt) {
		return
	}
	for _, alert := range s.store.ListAlerts() {
		if alert.Status == "resolved" || alert.Status == "silenced" || !s.silenceCovers(silence, alert.ResourceID) {
			continue
		}
		alert.Status = "silenced"
		s.store.PutAlert(alert)
		delete(s.activeAlerts, alertKey(alert.RuleID, alert.ResourceID, alert.Unit))
	}
}

func (s *Server) createRunbook(w http.ResponseWriter, r *http.Request) {
	var runbook domain.Runbook
	if err := readJSON(r, &runbook); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateRunbook(runbook); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_runbook", err.Error())
		return
	}
	runbook.ID = fmt.Sprintf("runbook-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusCreated, s.store.PutRunbook(runbook))
}
func (s *Server) updateRunbook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.store.Runbook(r.PathValue("id")); !ok {
		writeError(w, http.StatusNotFound, "not_found", "runbook not found")
		return
	}
	var runbook domain.Runbook
	if err := readJSON(r, &runbook); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateRunbook(runbook); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_runbook", err.Error())
		return
	}
	runbook.ID = r.PathValue("id")
	writeJSON(w, http.StatusOK, s.store.PutRunbook(runbook))
}
func (s *Server) listRunbooks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.ListRunbooks()})
}
func (s *Server) deleteRunbook(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteRunbook(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "runbook not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) executeRunbook(w http.ResponseWriter, r *http.Request) {
	runbook, ok := s.store.Runbook(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "runbook not found")
		return
	}
	// A procedure that uses a typed step kind is carried out by the engine,
	// which records a timeline, holds it to its limits and can be stopped.
	// This route has none of that, so it names the one that does rather than
	// running such a procedure with half the guarantees.
	if step, ok := typedStep(runbook); ok {
		writeError(w, http.StatusConflict, "engine_runbook",
			"this procedure has a "+step+" step and is carried out by POST /api/v1/runbook-runs, which records what it did and can be stopped")
		return
	}
	// A restore drill never runs from here. This route has no dry run, no
	// timeline, no idempotency key and no way to stop a step, and a drill
	// writes a copy of real customer data onto a host. A procedure that
	// starts one cannot be stored without an approval step, which is a typed
	// step and so already refused above; this says the same thing in the
	// drill's own words rather than leaving it to that.
	if domain.ProcedureStartsADrill(runbook.Steps) {
		writeError(w, http.StatusConflict, "drill_runbook",
			"this procedure starts a restore drill, which writes a copy of real customer data onto the host. "+
				"It is carried out by POST /api/v1/runbook-runs, which has a dry run, records what it did and can be stopped")
		return
	}
	var input struct {
		TargetIDs []string `json:"targetIds"`
		Reason    string   `json:"reason"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(input.TargetIDs) == 0 || input.Reason == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "targetIds and reason are required")
		return
	}
	if err := s.validateExecutionTarget(input.TargetIDs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	if !s.authorizeResourceTarget(r, "runbooks", "execute", input.TargetIDs[0]) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	// This route has no run to hold a step to, so each one is held to what the
	// same action is as a one-off operation. A procedure saved today cannot
	// reach here with such a step; one an older build stored can.
	for _, step := range runbook.Steps {
		if code, refusal := s.operationRefused(r.Context(), step.Operation, step.Parameters, input.TargetIDs); refusal != "" {
			writeError(w, http.StatusConflict, code, refusal)
			return
		}
	}
	now := time.Now().UTC()
	execution := domain.RunbookExecution{ID: fmt.Sprintf("execution-%d", time.Now().UnixNano()), RunbookID: runbook.ID, RunbookName: runbook.Name, Status: "running", TargetIDs: input.TargetIDs, RequestedBy: s.subjectFromRequest(r), Reason: input.Reason, CreatedAt: now, UpdatedAt: now}
	if runbook.Risk == "high" {
		execution.Status = "awaiting_approval"
	}
	operations := make([]domain.Operation, 0, len(runbook.Steps))
	for index, step := range runbook.Steps {
		status := "blocked"
		if index == 0 && execution.Status == "running" {
			status = "pending"
		}
		operation := domain.Operation{ID: fmt.Sprintf("operation-%d-%d", time.Now().UnixNano(), index), Type: step.Operation, Status: status, TargetIDs: input.TargetIDs, Parameters: step.Parameters, RequestedBy: execution.RequestedBy, Reason: input.Reason, CreatedAt: now, UpdatedAt: now, ExecutionID: execution.ID, StepIndex: index}
		operations = append(operations, operation)
		execution.OperationIDs = append(execution.OperationIDs, operation.ID)
	}
	writeJSON(w, http.StatusCreated, s.store.CreateRunbookExecution(execution, operations))
}

// typedStep names the first step that only the engine carries out, if any. A
// runbook written before the engine has none, so the old route keeps working
// for every runbook that already exists.
func typedStep(runbook domain.Runbook) (string, bool) {
	for _, step := range runbook.Steps {
		if kind := domain.RunStepKind(step); kind != domain.RunStepAction {
			return kind, true
		}
		if step.OnFailure != "" || step.Condition != nil || step.UndoOperation != "" || step.Branch != nil {
			return "typed", true
		}
	}
	return "", false
}

func (s *Server) listRunbookExecutions(w http.ResponseWriter, r *http.Request) {
	allowed := s.anyTargetAuthorizer(r, "runbooks", "read")
	items := []domain.RunbookExecution{}
	for _, execution := range s.store.ListRunbookExecutions() {
		if allowed(execution.TargetIDs) {
			items = append(items, execution)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// executionHasGatedStep reports whether an execution carries a step that would
// wait for approval on its own.
func (s *Server) executionHasGatedStep(execution domain.RunbookExecution) bool {
	for _, id := range execution.OperationIDs {
		if operation, ok := s.store.Operation(id); ok && operationNeedsApproval(operation.Type) {
			return true
		}
	}
	return false
}

func (s *Server) approveRunbookExecution(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.RunbookExecution(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "runbook execution not found")
		return
	}
	if !s.authorizeAllTargets(r, "runbooks", "approve", current.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "runbook target scope is not assigned")
		return
	}
	for _, id := range current.OperationIDs {
		operation, held := s.store.Operation(id)
		if !held {
			continue
		}
		if code, refusal := s.operationRefused(r.Context(), operation.Type, operation.Parameters, operation.TargetIDs); refusal != "" {
			writeError(w, http.StatusConflict, code, refusal)
			return
		}
	}
	// Approving an execution approves its first operation, so a gated step
	// needs that operation's grant too.
	allowSelf := s.authorizeAllTargets(r, "runbooks", "approve-self", current.TargetIDs)
	if allowSelf && s.executionHasGatedStep(current) {
		allowSelf = s.authorizeAllTargets(r, "operations", "approve-self", current.TargetIDs)
	}
	execution, err := s.store.ApproveRunbookExecution(r.PathValue("id"), s.subjectFromRequest(r), allowSelf)
	if err != nil {
		writeError(w, http.StatusConflict, "execution_not_approved", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, execution)
}

func (s *Server) createTerminalSession(w http.ResponseWriter, r *http.Request) {
	var session domain.TerminalSession
	if err := readJSON(r, &session); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if session.TargetID == "" || session.Reason == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "targetId and reason are required")
		return
	}
	target, ok := s.store.Resource(session.TargetID)
	if !ok || target.AgentID == "" {
		writeError(w, http.StatusBadRequest, "target_unavailable", "terminal target must be managed by an agent")
		return
	}
	agent, ok := s.store.Agent(target.AgentID)
	if !ok || agent.NodeID != target.ID {
		writeError(w, http.StatusBadRequest, "target_unavailable", "terminal target must be an agent host node")
		return
	}
	if !s.authorizeResourceTarget(r, "terminal", "create", session.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return
	}
	session.ID = fmt.Sprintf("terminal-%d", time.Now().UnixNano())
	session.RequestedBy = s.subjectFromRequest(r)
	session.Status = "awaiting_approval"
	session.CreatedAt = time.Now().UTC()
	writeJSON(w, http.StatusCreated, s.store.PutTerminal(session))
}
func (s *Server) approveTerminalSession(w http.ResponseWriter, r *http.Request) {
	session, ok := s.store.Terminal(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "terminal session not found")
		return
	}
	if !s.authorizeResourceTarget(r, "terminal", "approve", session.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "terminal target scope is not assigned")
		return
	}
	approver := s.subjectFromRequest(r)
	// Separation of duties: self-approval requires the terminal:approve-self
	// grant, which administrators hold via *:*.
	if approver == session.RequestedBy &&
		!s.authorizeResourceTarget(r, "terminal", "approve-self", session.TargetID) {
		writeError(w, http.StatusConflict, "separation_required", "the requester cannot approve their own session; this needs a second identity, or a role holding terminal:approve-self")
		return
	}
	if session.Status != "awaiting_approval" {
		writeError(w, http.StatusConflict, "invalid_status", "session is not awaiting approval")
		return
	}
	now := time.Now().UTC()
	session.ApprovedBy = approver
	session.Status = "active"
	session.StartedAt = &now
	writeJSON(w, http.StatusOK, s.store.PutTerminal(session))
}
func (s *Server) closeTerminalSession(w http.ResponseWriter, r *http.Request) {
	session, ok := s.store.Terminal(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "terminal session not found")
		return
	}
	if !s.authorizeResourceTarget(r, "terminal", "close", session.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "terminal target scope is not assigned")
		return
	}
	if session.Status == "closed" {
		writeError(w, http.StatusConflict, "invalid_status", "session is already closed")
		return
	}
	s.terminal.closeSession(session.ID)
	writeJSON(w, http.StatusOK, s.endTerminalSession(session, "session closed\n"))
}

// endTerminalSession records that a session is over, and is the only place that
// decides what that means. Both ways one ends come through here: an operator
// closing it, and an operator's console going away. The second was already an
// ending everywhere except the record - the agent tears the shell down and
// takes its background jobs with it - so a session nobody was attached to still
// read as open, its recording never said it stopped, and the audit trail had no
// time against it.
func (s *Server) endTerminalSession(session domain.TerminalSession, note string) domain.TerminalSession {
	if session.Status == "closed" {
		return session
	}
	now := time.Now().UTC()
	session.Status = "closed"
	session.ClosedAt = &now
	s.store.CancelTerminalCommands(session.ID)
	s.store.AppendTerminalRecording(session.ID, session.TargetID, "control", note, now)
	return s.store.PutTerminal(session)
}
func (s *Server) listTerminalSessions(w http.ResponseWriter, r *http.Request) {
	allowed := s.resourceAuthorizer(r, "terminal", "read")
	items := []domain.TerminalSession{}
	for _, session := range s.store.ListTerminals() {
		if allowed(session.TargetID) {
			items = append(items, session)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createTerminalCommand(w http.ResponseWriter, r *http.Request) {
	session, ok := s.store.Terminal(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "terminal session not found")
		return
	}
	if !s.authorizeResourceTarget(r, "terminal", "create", session.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "terminal target scope is not assigned")
		return
	}
	if session.Status != "active" {
		writeError(w, http.StatusConflict, "inactive_session", "terminal session is not active")
		return
	}
	var input struct {
		Command string `json:"command"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.Command = strings.TrimSpace(input.Command)
	if input.Command == "" || len(input.Command) > 4096 {
		writeError(w, http.StatusBadRequest, "invalid_command", "command must contain 1 to 4096 characters")
		return
	}
	if !s.terminalCommandAllowed(input.Command) {
		writeError(w, http.StatusForbidden, "command_blocked", "command blocked by terminal policy")
		return
	}
	command := domain.TerminalCommand{ID: fmt.Sprintf("terminal-command-%d", time.Now().UnixNano()), SessionID: session.ID, TargetID: session.TargetID, Command: input.Command, Status: "queued", RequestedBy: s.subjectFromRequest(r), CreatedAt: time.Now().UTC()}
	writeJSON(w, http.StatusCreated, s.store.PutTerminalCommand(command))
}

func (s *Server) listTerminalCommands(w http.ResponseWriter, r *http.Request) {
	session, ok := s.store.Terminal(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "terminal session not found")
		return
	}
	if !s.authorizeResourceTarget(r, "terminal", "read", session.TargetID) {
		writeError(w, http.StatusForbidden, "access_denied", "terminal target scope is not assigned")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.TerminalCommands(r.PathValue("id"))})
}

func (s *Server) claimTerminalCommand(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.store.Agent(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	command, ok := s.store.ClaimTerminalCommand(agent.NodeID)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, command)
}

func (s *Server) completeTerminalCommand(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status string `json:"status"`
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Status != "succeeded" && input.Status != "failed" {
		writeError(w, http.StatusBadRequest, "invalid_status", "status must be succeeded or failed")
		return
	}
	agent, agentOK := s.store.Agent(r.PathValue("id"))
	if !agentOK {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	command, ok := s.store.CompleteTerminalCommand(r.PathValue("commandId"), agent.NodeID, input.Status, input.Output, input.Error)
	if !ok {
		writeError(w, http.StatusConflict, "command_not_running", "terminal command is not running")
		return
	}
	writeJSON(w, http.StatusOK, command)
}
func (s *Server) listAuditEvents(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, 1000)
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	subject := s.subjectFromRequest(r)
	allowed := s.resourceAuthorizer(r, "audit", "read")
	page, err := s.audit.AuditPage(r.Context(), store.AuditQuery{
		Actor:  r.URL.Query().Get("actor"),
		Action: r.URL.Query().Get("action"),
		Limit:  limit,
		Offset: offset,
		Visible: func(key store.AuditKey) bool {
			if key.ResourceID != "" {
				return allowed(key.ResourceID)
			}
			scope := key.Scope
			if scope == "" {
				scope = "*"
			}
			return s.access.Evaluate(access.Request{SubjectID: subject, Resource: "audit", Action: "read", ResourcePath: scope}).Allowed
		},
	})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable", err.Error())
		return
	}
	response := map[string]any{"items": page.Items, "total": page.Total, "limit": limit, "offset": page.Offset}
	if end := page.Offset + len(page.Items); end < page.Total {
		response["nextOffset"] = end
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) claimOperation(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.store.Agent(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	operation, ok := s.store.ClaimOperation(agent.NodeID)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The last moment before a host acts. An approved stop can wait here for
	// hours, for a host that was away or for its turn in a batch, and the
	// group's primary may have moved onto that host since. A run's own step was
	// read as it was sent, and has its own time limit.
	if operation.RunID == "" {
		claims := stopClaims(operation.Type, operation.Parameters, []string{agent.NodeID})
		if refusal := s.stopRefused(r.Context(), claims, ""); refusal != "" {
			s.store.CompleteOperation(operation.ID, agent.NodeID, "failed", "", "not sent to the host: "+refusal)
			if operation.BatchID != "" {
				s.store.AdvanceBatch(operation.BatchID)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) completeOperation(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.store.Agent(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "agent_not_found", "agent enrollment required")
		return
	}
	// Repeat says the agent was asked for a step it had already finished and
	// is answering from its own ledger rather than acting again. readJSON
	// refuses an unknown field, so this has to be here for a current agent's
	// completion to be accepted at all: the server is deployed before agents.
	var input struct {
		Status, Result, Error string
		Repeat                bool
		// OutcomeUnknown is the agent saying it cannot account for this step:
		// its ledger holds a start and no finish, so it neither ran it again
		// nor reported it as not done.
		OutcomeUnknown bool
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Status != "succeeded" && input.Status != "failed" {
		writeError(w, http.StatusBadRequest, "invalid_status", "status must be succeeded or failed")
		return
	}
	if input.OutcomeUnknown && input.Status != "failed" {
		// "It worked, and I cannot tell whether it worked" is not a sentence
		// the engine has a reading for.
		writeError(w, http.StatusBadRequest, "invalid_status", "an outcome nobody knows is reported with status failed")
		return
	}
	operation, ok := s.store.CompleteOperation(r.PathValue("operationId"), agent.NodeID, input.Status, input.Result, input.Error)
	if !ok {
		writeError(w, http.StatusConflict, "operation_not_running", "operation is not running for this agent")
		return
	}
	if input.OutcomeUnknown {
		// Recorded on the operation itself, which is where the engine reads a
		// dispatched step's answer from, whether it reads it on this request
		// or on the sweep after it.
		operation.OutcomeUnknown = true
		s.store.PutOperation(operation)
	}
	if operation.BatchID != "" {
		s.store.AdvanceBatch(operation.BatchID)
	}
	// A completion of a step the engine sent moves that run. A result for a
	// step the record already closed changes nothing.
	s.runStepCompleted(r.Context(), operation)
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) evaluateAccess(w http.ResponseWriter, r *http.Request) {
	subject := s.subjectFromRequest(r)
	if subject == "" {
		writeError(w, http.StatusUnauthorized, "subject_required", "authenticated subject is required")
		return
	}
	var request access.Request
	if err := readJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if request.SubjectID != subject {
		decision := s.access.Evaluate(access.Request{SubjectID: subject, Resource: "roles", Action: "update", ResourcePath: r.Header.Get("X-KloudView-Scope")})
		if !decision.Allowed {
			writeError(w, http.StatusForbidden, "access_denied", "cross-subject evaluation requires role administration")
			return
		}
	}
	writeJSON(w, http.StatusOK, s.access.Evaluate(request))
}

// evaluateAccessBatch answers several decisions in one round trip, for the
// caller's own subject only: the console asks about every action it can show.
func (s *Server) evaluateAccessBatch(w http.ResponseWriter, r *http.Request) {
	subject := s.subjectFromRequest(r)
	if subject == "" {
		writeError(w, http.StatusUnauthorized, "subject_required", "authenticated subject is required")
		return
	}
	var body struct {
		Requests []access.Request `json:"requests"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(body.Requests) > 200 {
		writeError(w, http.StatusBadRequest, "invalid_request", "at most 200 requests")
		return
	}
	items := make([]access.Decision, 0, len(body.Requests))
	for _, request := range body.Requests {
		request.SubjectID = subject
		items = append(items, s.access.Evaluate(request))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) listRoles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.access.Roles()})
}
func (s *Server) createRole(w http.ResponseWriter, r *http.Request) {
	var role access.Role
	if err := readJSON(r, &role); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateRole(role); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_role", err.Error())
		return
	}
	role.ID = fmt.Sprintf("role-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusCreated, s.access.PutRole(role))
}
func (s *Server) updateRole(w http.ResponseWriter, r *http.Request) {
	var role access.Role
	if err := readJSON(r, &role); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validateRole(role); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_role", err.Error())
		return
	}
	role.ID = r.PathValue("id")
	updated, err := s.access.UpdateRole(role)
	if err != nil {
		writeError(w, http.StatusConflict, "role_not_updated", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
func (s *Server) deleteRole(w http.ResponseWriter, r *http.Request) {
	if err := s.access.DeleteRole(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, "role_not_deleted", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listScopes(w http.ResponseWriter, r *http.Request) {
	items := []access.Scope{}
	for _, scope := range s.access.Scopes() {
		if s.authorizeScopeDefinition(r, "scopes", "read", scope) {
			items = append(items, scope)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) createScope(w http.ResponseWriter, r *http.Request) {
	var scope access.Scope
	if err := readJSON(r, &scope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if scope.Name == "" {
		writeError(w, http.StatusBadRequest, "name_required", "name is required")
		return
	}
	if !s.authorizeScopeDefinition(r, "scopes", "create", scope) {
		writeError(w, http.StatusForbidden, "access_denied", "scope paths are not assigned")
		return
	}
	scope.ID = fmt.Sprintf("scope-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusCreated, s.access.PutScope(scope))
}
func (s *Server) updateScope(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.access.Scope(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "scope_not_found", "scope not found")
		return
	}
	var scope access.Scope
	if err := readJSON(r, &scope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if scope.Name == "" {
		writeError(w, http.StatusBadRequest, "name_required", "name is required")
		return
	}
	if !s.authorizeScopeDefinition(r, "scopes", "update", previous) || !s.authorizeScopeDefinition(r, "scopes", "update", scope) {
		writeError(w, http.StatusForbidden, "access_denied", "scope paths are not assigned")
		return
	}
	scope.ID = r.PathValue("id")
	updated, err := s.access.UpdateScope(scope)
	if err != nil {
		writeError(w, http.StatusNotFound, "scope_not_updated", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
func (s *Server) deleteScope(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.access.Scope(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "scope not found")
		return
	}
	if !s.authorizeScopeDefinition(r, "scopes", "delete", scope) {
		writeError(w, http.StatusForbidden, "access_denied", "scope paths are not assigned")
		return
	}
	if err := s.access.DeleteScope(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listBindings(w http.ResponseWriter, r *http.Request) {
	items := []access.Binding{}
	for _, binding := range s.access.Bindings() {
		if s.authorizeBindingScope(r, "read", binding) {
			items = append(items, binding)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
func (s *Server) createBinding(w http.ResponseWriter, r *http.Request) {
	var binding access.Binding
	if err := readJSON(r, &binding); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if binding.SubjectID == "" || binding.RoleID == "" || binding.ScopeID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "subjectId, roleId and scopeId are required")
		return
	}
	if !s.authorizeBindingScope(r, "create", binding) {
		writeError(w, http.StatusForbidden, "access_denied", "binding scope is not assigned")
		return
	}
	binding.ID = fmt.Sprintf("binding-%d", time.Now().UnixNano())
	created, err := s.access.CreateBinding(binding)
	if err != nil {
		writeError(w, http.StatusBadRequest, "binding_not_created", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}
func (s *Server) updateBinding(w http.ResponseWriter, r *http.Request) {
	previous, ok := s.access.Binding(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "binding_not_found", "binding not found")
		return
	}
	var binding access.Binding
	if err := readJSON(r, &binding); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if binding.SubjectID == "" || binding.RoleID == "" || binding.ScopeID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "subjectId, roleId and scopeId are required")
		return
	}
	if !s.authorizeBindingScope(r, "update", previous) || !s.authorizeBindingScope(r, "update", binding) {
		writeError(w, http.StatusForbidden, "access_denied", "binding scope is not assigned")
		return
	}
	binding.ID = r.PathValue("id")
	updated, err := s.access.UpdateBinding(binding)
	if err != nil {
		writeError(w, http.StatusBadRequest, "binding_not_updated", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
func (s *Server) deleteBinding(w http.ResponseWriter, r *http.Request) {
	binding, ok := s.access.Binding(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "binding not found")
		return
	}
	if !s.authorizeBindingScope(r, "delete", binding) {
		writeError(w, http.StatusForbidden, "access_denied", "binding scope is not assigned")
		return
	}
	if err := s.access.DeleteBinding(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
