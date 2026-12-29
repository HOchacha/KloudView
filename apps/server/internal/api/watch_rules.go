package api

import (
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// watchObservation is what a node's latest inventory says about one target a
// rule watches: a service unit, a process, a port, a mount or a kernel
// parameter. Expected and Actual are a kernel parameter's two values.
type watchObservation struct {
	Target   string `json:"target"`
	State    string `json:"state"`
	Healthy  bool   `json:"healthy"`
	Summary  string `json:"summary"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
	// Reason says why an unknown target the agent was to collect is
	// missing: see explainNotCollected.
	Reason string `json:"reason,omitempty"`
}

// watchUnknown is the state of a target the inventory cannot judge. It
// neither raises nor resolves an alert.
const watchUnknown = "unknown"

// observeWatches reads each target a rule watches from an inventory. The
// second result is false when the inventory carries no list for the rule's
// kind: an older agent, or one that could not read it. That is unknown, not
// every target gone.
func observeWatches(rule domain.AlertRule, data map[string]any) ([]watchObservation, bool) {
	switch rule.Kind {
	case domain.RuleKindService:
		return observeServices(rule.Units, data)
	case domain.RuleKindProcess:
		return observeProcesses(rule.Processes, data)
	case domain.RuleKindPort:
		return observePorts(rule.Ports, data)
	case domain.RuleKindMount:
		return observeMounts(rule.Mounts, data)
	case domain.RuleKindSysctl:
		return observeSysctls(rule.Sysctls, data), true
	}
	return nil, false
}

// presence is a process, port or mount's observation: it is there or not.
func presence(kind, target string, present bool) watchObservation {
	state := "absent"
	if present {
		state = "present"
	}
	return watchObservation{Target: target, State: state, Healthy: present, Summary: fmt.Sprintf("%s %s is %s", kind, target, state)}
}

// reportedRows is one list from an inventory. A missing or null list is
// unknown; an empty one is a node with nothing of the kind.
func reportedRows(data map[string]any, key string) ([]map[string]any, bool) {
	raw, ok := data[key].([]any)
	if !ok {
		return nil, false
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows, true
}

// reportedUnit is one row of the agent's systemctl list-units report.
type reportedUnit struct {
	load, active, sub string
}

// reportedUnits reads the service list from an inventory, keyed by unit name.
// An empty list means systemctl could not be read, so it is unknown too.
//
// A container rides the same list with kind "container", and is left out here:
// it is not a systemd unit. A rule naming one would have ServiceUnitName turn
// it into "<name>.service", find no such unit and report it absent forever,
// which is the mistake validateServiceCondition already refuses for a timer or
// a socket, arriving by a newer door.
func reportedUnits(data map[string]any) (map[string]reportedUnit, bool) {
	rows, _ := reportedRows(data, "services")
	units := make(map[string]reportedUnit, len(rows))
	for _, row := range rows {
		name, _ := row["name"].(string)
		if name == "" || domain.ServiceKind(stringField(row, "kind")) == domain.ServiceContainer {
			continue
		}
		load, _ := row["load"].(string)
		active, _ := row["active"].(string)
		sub, _ := row["sub"].(string)
		units[name] = reportedUnit{load: load, active: active, sub: sub}
	}
	return units, len(units) > 0
}

func observeServices(watched []string, data map[string]any) ([]watchObservation, bool) {
	units, ok := reportedUnits(data)
	if !ok {
		return nil, false
	}
	out := make([]watchObservation, 0, len(watched))
	for _, unit := range watched {
		name := domain.ServiceUnitName(unit)
		row, present := units[name]
		state, summary := serviceSummary(name, row, present)
		out = append(out, watchObservation{Target: name, State: string(state), Healthy: state == domain.ServiceActive, Summary: summary})
	}
	return out, true
}

// serviceSummary says what a unit is doing, adding systemd's own words where
// they say more than the state: "inactive (activating/auto-restart)".
func serviceSummary(name string, unit reportedUnit, present bool) (domain.ServiceState, string) {
	state := domain.ServiceAbsent
	if present {
		state = domain.ObserveService(unit.load, unit.active)
	}
	detail := []string{}
	if state != domain.ServiceAbsent && unit.active != string(state) {
		detail = append(detail, unit.active)
	}
	if state != domain.ServiceAbsent && unit.sub != "" && unit.sub != unit.active {
		detail = append(detail, unit.sub)
	}
	if len(detail) == 0 {
		return state, fmt.Sprintf("%s is %s", name, state)
	}
	return state, fmt.Sprintf("%s is %s (%s)", name, state, strings.Join(detail, "/"))
}

// reportedProcess is one row of the agent's process table.
type reportedProcess struct {
	name, executable, commandLine string
}

// reportedProcesses reads the process table, leaving out zombies: a process
// that has exited and waits to be reaped is not running. The second result
// is whether the table was cut short, in which case a process missing from
// it may still run.
func reportedProcesses(data map[string]any) ([]reportedProcess, bool, bool) {
	rows, ok := reportedRows(data, "processes")
	if !ok {
		return nil, false, false
	}
	out := make([]reportedProcess, 0, len(rows))
	for _, row := range rows {
		if state, _ := row["state"].(string); strings.HasPrefix(state, "Z") {
			continue
		}
		name, _ := row["name"].(string)
		command, _ := row["command"].(string)
		args, _ := row["args"].([]any)
		words := make([]string, 0, len(args))
		for _, arg := range args {
			if word, ok := arg.(string); ok {
				words = append(words, word)
			}
		}
		out = append(out, reportedProcess{name: name, executable: path.Base(command), commandLine: strings.Join(words, " ")})
	}
	truncated, _ := data["processesTruncated"].(bool)
	return out, truncated, true
}

// matches says whether a process is the one a target names. The kernel
// keeps only the first 15 bytes of a process name, so a name also matches
// the file the process was started from: cloudstack-agent is listed as
// cloudstack-agen but runs /usr/bin/cloudstack-agent. A pattern is matched
// against the whole command line, as ps -ef prints it.
func (p reportedProcess) matches(target domain.ProcessTarget) bool {
	if target.Name != "" {
		return p.name == target.Name || p.executable == target.Name
	}
	pattern := commandPattern(target.Command)
	return pattern != nil && pattern.MatchString(p.commandLine)
}

// commandPatterns holds each process rule's pattern compiled once, rather
// than on every heartbeat. Patterns only come from saved rules.
var commandPatterns sync.Map

func commandPattern(expr string) *regexp.Regexp {
	if cached, ok := commandPatterns.Load(expr); ok {
		return cached.(*regexp.Regexp)
	}
	pattern, err := regexp.Compile(expr)
	if err != nil {
		return nil
	}
	commandPatterns.Store(expr, pattern)
	return pattern
}

func observeProcesses(targets []domain.ProcessTarget, data map[string]any) ([]watchObservation, bool) {
	processes, truncated, ok := reportedProcesses(data)
	if !ok {
		return nil, false
	}
	out := make([]watchObservation, 0, len(targets))
	for _, target := range targets {
		running := slices.ContainsFunc(processes, func(p reportedProcess) bool { return p.matches(target) })
		if !running && truncated {
			continue
		}
		out = append(out, presence("process", target.Label(), running))
	}
	return out, true
}

// reportedListener is one listening socket: a TCP socket in LISTEN, or a
// bound UDP socket with no peer.
type reportedListener struct {
	protocol string
	address  netip.Addr
	port     int
}

// reportedListeners reads the listening sockets. The second result is
// whether the list stopped at the agent's cap, in which case a port missing
// from it may still be open.
func reportedListeners(data map[string]any) ([]reportedListener, bool, bool) {
	rows, ok := reportedRows(data, "listeners")
	if !ok {
		return nil, false, false
	}
	out := make([]reportedListener, 0, len(rows))
	for _, row := range rows {
		protocol, _ := row["protocol"].(string)
		text, _ := row["address"].(string)
		address, err := netip.ParseAddr(text)
		port, portErr := strconv.Atoi(fmt.Sprint(row["port"]))
		if err != nil || portErr != nil {
			continue
		}
		out = append(out, reportedListener{protocol: protocol, address: address.Unmap(), port: port})
	}
	truncated, _ := data["listenersTruncated"].(bool)
	return out, truncated, true
}

// serves says whether a listener answers on a target's port. A socket bound
// to 0.0.0.0 answers on every IPv4 address and one bound to :: on every
// address, so either serves a target that names one.
func (l reportedListener) serves(target domain.PortTarget) bool {
	if l.protocol != target.Protocol || l.port != target.Port {
		return false
	}
	if target.Address == "" {
		return true
	}
	want, err := netip.ParseAddr(target.Address)
	if err != nil {
		return false
	}
	want = want.Unmap()
	switch {
	case l.address == want:
		return true
	case l.address == netip.IPv6Unspecified():
		return true
	case l.address == netip.IPv4Unspecified():
		return want.Is4()
	}
	return false
}

func observePorts(targets []domain.PortTarget, data map[string]any) ([]watchObservation, bool) {
	listeners, truncated, ok := reportedListeners(data)
	if !ok {
		return nil, false
	}
	out := make([]watchObservation, 0, len(targets))
	for _, target := range targets {
		open := slices.ContainsFunc(listeners, func(l reportedListener) bool { return l.serves(target) })
		if !open && truncated {
			continue
		}
		out = append(out, presence("port", target.Label(), open))
	}
	return out, true
}

// reportedMounts is what an inventory says of a node's mounts.
type reportedMounts struct {
	paths map[string]bool
	// truncated says the list stopped at the agent's cap, so a path missing
	// from it may still be mounted.
	truncated bool
	// hidden are directories the agent could not see mounts at or below: its
	// systemd unit lays empty mounts over /home, /tmp and others in its own
	// namespace, and it reads that one when the host's is closed to it.
	hidden []string
}

func readReportedMounts(data map[string]any) (reportedMounts, bool) {
	rows, ok := reportedRows(data, "mounts")
	if !ok {
		return reportedMounts{}, false
	}
	out := reportedMounts{paths: make(map[string]bool, len(rows))}
	for _, row := range rows {
		if mountPath, _ := row["path"].(string); mountPath != "" {
			out.paths[mountPath] = true
		}
	}
	out.truncated, _ = data["mountsTruncated"].(bool)
	hidden, _ := data["mountsHidden"].([]any)
	for _, item := range hidden {
		if dir, ok := item.(string); ok && dir != "" {
			out.hidden = append(out.hidden, dir)
		}
	}
	return out, true
}

// known says whether the inventory can tell if a path is mounted.
func (m reportedMounts) known(target string) bool {
	if !m.paths[target] && m.truncated {
		return false
	}
	return !slices.ContainsFunc(m.hidden, func(dir string) bool {
		return target == dir || strings.HasPrefix(target, strings.TrimSuffix(dir, "/")+"/")
	})
}

func observeMounts(targets []string, data map[string]any) ([]watchObservation, bool) {
	mounts, ok := readReportedMounts(data)
	if !ok {
		return nil, false
	}
	out := make([]watchObservation, 0, len(targets))
	for _, target := range targets {
		if mounts.known(target) {
			out = append(out, presence("mount", target, mounts.paths[target]))
		}
	}
	return out, true
}

// reportedSysctl is what the agent read of one kernel parameter: its value,
// or why there is none. absent is a key this kernel does not have;
// unreadable is one the agent may not read or that is too long to send.
type reportedSysctl struct {
	value, err string
}

func readReportedSysctls(data map[string]any) map[string]reportedSysctl {
	rows, _ := reportedRows(data, "sysctls")
	out := make(map[string]reportedSysctl, len(rows))
	for _, row := range rows {
		key, _ := row["key"].(string)
		value, _ := row["value"].(string)
		err, _ := row["error"].(string)
		if key != "" {
			out[key] = reportedSysctl{value: value, err: err}
		}
	}
	return out
}

// observeSysctls compares each watched parameter with what the agent read.
// A key the inventory does not carry was never asked of the agent, or the
// agent is older than sysctl rules: it is unknown, never a mismatch. So is
// one the agent could not read. A key the kernel does not have is absent,
// which fires: the module or feature the rule relies on is missing.
func observeSysctls(targets []domain.SysctlTarget, data map[string]any) []watchObservation {
	reported := readReportedSysctls(data)
	out := make([]watchObservation, 0, len(targets))
	for _, target := range targets {
		seen := watchObservation{Target: target.Key, Expected: domain.NormalizeSysctlValue(target.Expected)}
		row, found := reported[target.Key]
		switch {
		case !found:
			seen.State, seen.Reason, seen.Summary = watchUnknown, reasonNotCollected, fmt.Sprintf("sysctl %s was not collected", target.Key)
		case row.err == "absent":
			seen.State, seen.Summary = "absent", fmt.Sprintf("sysctl %s is not in this kernel, expected %s", target.Key, seen.Expected)
		case row.err != "":
			seen.State, seen.Summary = watchUnknown, fmt.Sprintf("sysctl %s is unreadable", target.Key)
		default:
			seen.Actual = domain.NormalizeSysctlValue(row.value)
			seen.Healthy = domain.SysctlMatches(target.Expected, row.value)
			seen.State = map[bool]string{true: "match", false: "mismatch"}[seen.Healthy]
			seen.Summary = fmt.Sprintf("sysctl %s is %s, expected %s", target.Key, seen.Actual, seen.Expected)
		}
		out = append(out, seen)
	}
	return out
}

// reportedUnreadable maps each reading the agent says can never arrive to the
// mount it would be read at: the agent's namespace hides that mount and
// init's root is refused to it. An inventory without the list, from an agent
// older than it, lists none, and its metric rules are judged as before.
func reportedUnreadable(data map[string]any) map[string]string {
	rows, _ := reportedRows(data, "unreadable")
	out := map[string]string{}
	for _, row := range rows {
		mount, _ := row["path"].(string)
		readings, _ := row["readings"].([]any)
		for _, item := range readings {
			if name, ok := item.(string); ok && mount != "" {
				out[name] = mount
			}
		}
	}
	return out
}

// inventoryStaleAfter is twice the agent's five-minute inventory cadence. An
// older inventory means the agent's reports stopped arriving, or are refused
// while its heartbeats still are not, and its lists say nothing of now.
const inventoryStaleAfter = 10 * time.Minute

func inventoryStale(inventory domain.AgentInventory, now time.Time) bool {
	return now.Sub(inventory.ObservedAt) > inventoryStaleAfter
}

// evaluateWatchRules checks what service, process, port, mount and sysctl
// rules watch against the agent's latest inventory. It runs when an inventory arrives,
// which is when a state can change, and on every heartbeat, which is when a
// duration can run out: inventory comes every five minutes, so a 1m rule
// would otherwise wait for the next one. A node whose agent is offline is left
// alone; its own offline alert says more than a stale inventory can. So is a
// node whose latest inventory is past inventoryStaleAfter: no alert is raised
// or resolved on it.
func (s *Server) evaluateWatchRules(agentID string, now time.Time) {
	rules := slices.DeleteFunc(s.store.ListAlertRules(), func(rule domain.AlertRule) bool {
		return !rule.Enabled || !rule.WatchesInventory()
	})
	if len(rules) == 0 {
		return
	}
	agent, ok := s.store.Agent(agentID)
	if !ok || !agentOnline(agent, now) {
		return
	}
	inventory, ok := s.store.Inventory(agentID)
	if !ok || inventoryStale(inventory, now) {
		return
	}
	nodeID := inventory.NodeID
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if s.alertSilenced(nodeID, now) {
		return
	}
	for _, rule := range rules {
		if !s.store.ResourceMatchesScope(nodeID, rule.ScopePath, rule.Selector) {
			continue
		}
		observations, ok := observeWatches(rule, inventory.Data)
		if !ok {
			continue
		}
		for _, seen := range observations {
			if seen.State == watchUnknown {
				continue
			}
			s.observeCondition(rule, nodeID, seen.Target, !seen.Healthy, seen.Summary, now)
		}
	}
}

// watchedTarget is one row of a node's watch list: a target, the rule that
// watches it, and whether that rule's alert is firing or its clock running.
// A metric rule has a row only when its reading is for a mount the agent
// cannot read; Metric names that reading.
type watchedTarget struct {
	RuleID   string               `json:"ruleId"`
	RuleName string               `json:"ruleName"`
	Kind     domain.AlertRuleKind `json:"kind"`
	Severity string               `json:"severity"`
	Duration string               `json:"duration"`
	Metric   string               `json:"metric,omitempty"`
	watchObservation
	Firing bool       `json:"firing"`
	Since  *time.Time `json:"since,omitempty"`
}

// listResourceWatches is what the node's enabled rules watch on it and what
// its latest inventory shows of each. A rule whose list the inventory lacks
// is one row in state unknown, as is every rule when the inventory is stale.
// A metric rule on a reading the agent lists as unreadable is one row in
// state unreadable: it can neither fire nor resolve on this node. Only rules
// the caller may read are listed.
func (s *Server) listResourceWatches(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.store.Resource(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if !s.authorizeResourceTarget(r, "resources", "read", resource.ID) {
		writeError(w, http.StatusForbidden, "access_denied", "resource scope is not assigned")
		return
	}
	inventory, _ := s.store.Inventory(resource.AgentID)
	data := inventory.Data
	if inventoryStale(inventory, time.Now().UTC()) {
		data = nil
	}
	unreadable := reportedUnreadable(data)
	items := []watchedTarget{}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	progress := func(row watchedTarget, key string) watchedTarget {
		_, row.Firing = s.activeAlerts[key]
		row.Since = nil
		if started, running := s.breaches[key]; running {
			row.Since = &started
		}
		return row
	}
	for _, rule := range s.store.ListAlertRules() {
		if !rule.Enabled || !s.store.ResourceMatchesScope(resource.ID, rule.ScopePath, rule.Selector) || !s.mayReadAlertRule(r, rule) {
			continue
		}
		row := watchedTarget{RuleID: rule.ID, RuleName: rule.Name, Kind: rule.Kind, Severity: rule.Severity, Duration: rule.Duration}
		if mount, found := unreadable[rule.Metric]; found && rule.IsMetric() {
			row.Kind, row.Metric = domain.RuleKindMetric, rule.Metric
			row.watchObservation = watchObservation{Target: mount, State: "unreadable", Summary: fmt.Sprintf("%s has no reading: the agent cannot read %s", rule.Metric, mount)}
			items = append(items, progress(row, alertKey(rule.ID, resource.ID, "")))
			continue
		}
		if rule.Probe != nil && data != nil {
			if seen, listed := s.pingWatch(rule, resource.ID, data); listed {
				row.Kind, row.Metric, row.watchObservation = domain.RuleKindMetric, rule.Metric, seen
				items = append(items, progress(row, alertKey(rule.ID, resource.ID, "")))
			}
			continue
		}
		if !rule.WatchesInventory() {
			continue
		}
		observations, ok := observeWatches(rule, data)
		if !ok {
			row.State = watchUnknown
			items = append(items, row)
			continue
		}
		for _, seen := range observations {
			if seen.Reason == reasonNotCollected && data != nil {
				seen = s.explainNotCollected(seen, "sysctl "+seen.Target, 1, resource.ID, data)
			}
			row.watchObservation = seen
			items = append(items, progress(row, alertKey(rule.ID, resource.ID, seen.Target)))
		}
	}
	var observedAt *time.Time
	if !inventory.ObservedAt.IsZero() {
		observedAt = &inventory.ObservedAt
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "observedAt": observedAt})
}

// watchOptions are the targets the caller's nodes reported in their latest
// inventory, for the rule form to offer: service names without .service,
// process names, ports as tcp/443, and mount paths.
type watchOptions struct {
	Services  []string `json:"reportedServices"`
	Processes []string `json:"reportedProcesses"`
	Ports     []string `json:"reportedPorts"`
	Mounts    []string `json:"reportedMounts"`
}

func (s *Server) reportedWatchOptions(r *http.Request) watchOptions {
	services, processes, ports, mounts := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, inventory := range s.store.Inventories() {
		if !s.authorizeResourceTarget(r, "resources", "read", inventory.NodeID) {
			continue
		}
		units, _ := reportedUnits(inventory.Data)
		for name, unit := range units {
			if unit.load != "not-found" {
				services[strings.TrimSuffix(name, ".service")] = true
			}
		}
		// A kernel thread has no command line and nothing to watch for.
		running, _, _ := reportedProcesses(inventory.Data)
		for _, process := range running {
			if process.commandLine != "" {
				processes[process.name] = true
			}
		}
		listeners, _, _ := reportedListeners(inventory.Data)
		for _, listener := range listeners {
			ports[domain.PortTarget{Protocol: listener.protocol, Port: listener.port}.Label()] = true
		}
		reported, _ := readReportedMounts(inventory.Data)
		maps.Copy(mounts, reported.paths)
	}
	return watchOptions{Services: slices.Sorted(maps.Keys(services)), Processes: slices.Sorted(maps.Keys(processes)), Ports: slices.Sorted(maps.Keys(ports)), Mounts: slices.Sorted(maps.Keys(mounts))}
}
