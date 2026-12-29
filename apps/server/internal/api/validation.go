package api

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

func validateAgentMetadata(hostname, version, protocol string, capabilities []string, labels map[string]string) error {
	if strings.TrimSpace(hostname) == "" || len(hostname) > 253 || strings.ContainsAny(hostname, "/\\ \t\r\n") {
		return fmt.Errorf("invalid hostname")
	}
	if len(version) > 64 || strings.ContainsAny(version, "\r\n\t") {
		return fmt.Errorf("invalid agent version")
	}
	if protocol != agentProtocolVersion {
		return fmt.Errorf("unsupported agent protocol")
	}
	if len(capabilities) > 16 || len(labels) > 32 {
		return fmt.Errorf("agent metadata exceeds supported limits")
	}
	// Every capability an agent can advertise. A missing name fails the whole
	// heartbeat, freezing the agent record while its other reports continue.
	allowedCapabilities := map[string]bool{"inventory": true, "metrics": true, "terminal": true, "logs": true, "services": true, "protection": true,
		domain.RunbookCapability: true, domain.RunbookSafeCapability: true, domain.ActuatorCapability: true}
	seen := map[string]bool{}
	for _, capability := range capabilities {
		if !allowedCapabilities[capability] || seen[capability] {
			return fmt.Errorf("invalid agent capability")
		}
		seen[capability] = true
	}
	for key, value := range labels {
		if strings.TrimSpace(key) == "" || len(key) > 64 || len(value) > 256 || strings.ContainsAny(key, "=, \t\r\n") || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid agent label")
		}
	}
	return nil
}

// nameLimit is how long any name a person types may be. Long enough for a
// sentence describing what a rule watches, short enough that a table cell and
// an alert summary still read as one.
const nameLimit = 128

// validateName answers for every name a person types. Spaces are not a name:
// one made of them is unfindable in a list, in the alerts it raises and in the
// incidents declared from those.
func validateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("name is required")
	}
	if len(name) > nameLimit {
		return fmt.Errorf("name is longer than %d characters", nameLimit)
	}
	return nil
}

func validateRole(role access.Role) error {
	if err := validateName(role.Name); err != nil {
		return err
	}
	if len(role.Permissions) == 0 {
		return fmt.Errorf("name and permissions are required")
	}
	if len(role.Permissions) > 100 {
		return fmt.Errorf("role exceeds supported limits")
	}
	allowedActions := map[string]bool{
		"*": true, "read": true, "create": true, "update": true, "delete": true,
		"execute": true, "approve": true, "close": true,
		// Ending an execution that is already under way. Kept apart from
		// starting one: stopping is the safe direction, and an operator who
		// may not start a procedure should still be able to end one.
		"stop": true,
		// Signing off a judgement sheet, kept apart from creating one so the
		// person on duty can be the only one who confirms a day.
		"confirm": true,
		// Elevated grant that lets a subject approve its own terminal request.
		"approve-self": true,
		// Cutting a failed server's power, and switching it on again. Two
		// grants, because a power cut is the one thing in this product that
		// cannot be taken back, and a failback is a decision somebody makes on
		// purpose rather than the other half of a fence.
		"fence": true, "power-on": true,
		// Putting your name to a server being off when its power could not be
		// cut or cutting it proved nothing. It is a person's word on the
		// record, so it is not something a read grant carries.
		"attest": true,
		// Changing who may declare a disaster, and anything a declaration would
		// reach: a group's declarers, a node's management controller, a group's
		// traffic settings, the credential references any of them name.
		// Separate from editing the group, because somebody who may correct a
		// group's description is not thereby somebody who may decide which
		// server gets switched off.
		"declare-authority": true,
		// Moving a group's traffic off the failed site, and looking from
		// outside to settle whether it moved. Separate from changing where the
		// traffic is to go, which is declare-authority.
		"switch-traffic": true,
		// Declaring that a group's site or server is lost, and taking a
		// declaration back. Separate from declare-authority, which decides who
		// may declare: being able to say who the two people are is not being
		// one of them.
		"declare": true,
		// Being the second of those two people. Separate from approve, which
		// signs off a step of a procedure somebody has already authorised:
		// agreeing that a step may run is not agreeing that a site is lost.
		"approve-declaration": true,
	}
	seen := map[string]bool{}
	for _, permission := range role.Permissions {
		resource := strings.TrimSpace(permission.Resource)
		action := strings.TrimSpace(permission.Action)
		if resource == "" || len(resource) > 128 || !allowedActions[action] {
			return fmt.Errorf("invalid role permission")
		}
		key := resource + "\x00" + action
		if seen[key] {
			return fmt.Errorf("duplicate role permission")
		}
		seen[key] = true
	}
	return nil
}

func validateAlertRule(rule domain.AlertRule) error {
	if err := validateName(rule.Name); err != nil {
		return err
	}
	if rule.Duration == "" {
		return fmt.Errorf("duration is required")
	}
	duration, err := time.ParseDuration(rule.Duration)
	if err != nil || duration < 0 || duration > 30*24*time.Hour {
		return fmt.Errorf("invalid duration")
	}
	if rule.Severity != "warning" && rule.Severity != "critical" {
		return fmt.Errorf("severity must be warning or critical")
	}
	for key, value := range rule.Selector {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return fmt.Errorf("selector keys and values are required")
		}
	}
	// Each kind's condition is its own field; a rule carrying another kind's
	// would save a condition nothing reads.
	conditions := map[domain.AlertRuleKind]bool{
		domain.RuleKindService: len(rule.Units) > 0,
		domain.RuleKindProcess: len(rule.Processes) > 0,
		domain.RuleKindPort:    len(rule.Ports) > 0,
		domain.RuleKindMount:   len(rule.Mounts) > 0,
		domain.RuleKindSysctl:  len(rule.Sysctls) > 0,
	}
	for kind, set := range conditions {
		if set && kind != rule.Kind {
			return fmt.Errorf("%s targets belong to a %s rule", kind, kind)
		}
	}
	if !rule.IsMetric() && rule.Probe != nil {
		return fmt.Errorf("only a ping_loss_ or ping_rtt_ rule takes a probe")
	}
	if !rule.IsMetric() && (rule.Metric != "" || rule.Operator != "" || rule.Threshold != 0) {
		return fmt.Errorf("a %s rule has no metric, operator or threshold", rule.Kind)
	}
	switch rule.Kind {
	case "", domain.RuleKindMetric:
		return validateMetricCondition(rule)
	case domain.RuleKindService:
		return validateServiceCondition(rule)
	case domain.RuleKindProcess:
		return validateProcessCondition(rule)
	case domain.RuleKindPort:
		return validatePortCondition(rule)
	case domain.RuleKindMount:
		return validateMountCondition(rule)
	case domain.RuleKindSysctl:
		return validateSysctlCondition(rule)
	case domain.RuleKindVMState:
		// The condition is fixed (domain.ObserveVM), so the rule carries none.
		if rule.Metric != "" || rule.Operator != "" || rule.Threshold != 0 || len(rule.Units) > 0 || len(rule.Processes) > 0 || len(rule.Ports) > 0 || len(rule.Mounts) > 0 || len(rule.Sysctls) > 0 {
			return fmt.Errorf("a vm-state rule has no metric, operator, threshold or targets")
		}
		return nil
	default:
		return fmt.Errorf("kind must be metric, service, process, port, mount, sysctl or vm-state")
	}
}

func validateMetricCondition(rule domain.AlertRule) error {
	if rule.Metric == "" || rule.Operator == "" {
		return fmt.Errorf("metric and operator are required")
	}
	reading, known := domain.LookupMetric(rule.Metric)
	if !known {
		return fmt.Errorf("unsupported metric")
	}
	if err := domain.ValidatePingProbe(rule.Metric, rule.Probe); err != nil {
		return err
	}
	if rule.Operator != ">" && rule.Operator != ">=" && rule.Operator != "<" && rule.Operator != "<=" && rule.Operator != "==" && rule.Operator != domain.OperatorIncreased {
		return fmt.Errorf("unsupported operator")
	}
	// Only a counter that keeps its total rises from one sample to the next;
	// a share or a per-second rate going up is just a higher reading.
	if rule.Operator == domain.OperatorIncreased && !reading.Cumulative {
		return fmt.Errorf("increased applies only to a cumulative reading")
	}
	// A log count is summed over the duration from the day of reports memory
	// holds, and a count over no time at all is always zero.
	if reading.Source == domain.ReadingFromLogs {
		if window, _ := time.ParseDuration(rule.Duration); window < time.Minute || window > 24*time.Hour {
			return fmt.Errorf("a log count is counted over a duration from 1m to 24h")
		}
	}
	// A share cannot exceed 100, nor a link state 1. A rate or a counter has no
	// such ceiling: "the kernel has killed something twice" and "held off the
	// CPU for 4,000,000 microseconds" are both ordinary numbers.
	ceiling, capped := reading.Unit.Ceiling()
	if rule.Threshold < 0 || (capped && rule.Threshold > ceiling) {
		return fmt.Errorf("threshold is outside the metric range")
	}
	return nil
}

// serviceUnitPattern is the character set systemd allows in a unit name.
var serviceUnitPattern = regexp.MustCompile(`^[A-Za-z0-9:_.@\\-]{1,248}$`)

// otherUnitTypes are suffixes of units the agent does not list: it reads
// services only, so a rule on a timer or socket would report it absent forever.
var otherUnitTypes = []string{".socket", ".timer", ".target", ".mount", ".automount", ".path", ".slice", ".scope", ".device", ".swap"}

const maxRuleUnits = 32

func validateServiceCondition(rule domain.AlertRule) error {
	if len(rule.Units) == 0 || len(rule.Units) > maxRuleUnits {
		return fmt.Errorf("a service rule watches 1 to %d units", maxRuleUnits)
	}
	seen := map[string]bool{}
	for _, unit := range rule.Units {
		if !serviceUnitPattern.MatchString(unit) || slices.ContainsFunc(otherUnitTypes, func(suffix string) bool { return strings.HasSuffix(unit, suffix) }) {
			return fmt.Errorf("invalid service unit %q", unit)
		}
		name := domain.ServiceUnitName(unit)
		if seen[name] {
			return fmt.Errorf("service unit %q is listed twice", name)
		}
		seen[name] = true
	}
	return nil
}

// maxRuleTargets bounds a process, port or mount rule as maxRuleUnits bounds a
// service rule: each target is its own alert on every node in scope.
const maxRuleTargets = 32

// maxCommandPattern keeps a process pattern to what an operator would type.
const maxCommandPattern = 256

func validateTargetCount(kind domain.AlertRuleKind, count int) error {
	if count == 0 || count > maxRuleTargets {
		return fmt.Errorf("a %s rule watches 1 to %d targets", kind, maxRuleTargets)
	}
	return nil
}

func validateProcessCondition(rule domain.AlertRule) error {
	if err := validateTargetCount(rule.Kind, len(rule.Processes)); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, target := range rule.Processes {
		switch {
		case (target.Name == "") == (target.Command == ""):
			return fmt.Errorf("a process target has a name or a command pattern, not both")
		case target.Name != "" && (len(target.Name) > 255 || strings.ContainsAny(target.Name, "/\x00") || strings.TrimSpace(target.Name) != target.Name):
			return fmt.Errorf("invalid process name %q", target.Name)
		case target.Command != "":
			if len(target.Command) > maxCommandPattern {
				return fmt.Errorf("a command pattern is at most %d characters", maxCommandPattern)
			}
			if _, err := regexp.Compile(target.Command); err != nil {
				return fmt.Errorf("invalid command pattern %q: %v", target.Command, err)
			}
		}
		if seen[target.Label()] {
			return fmt.Errorf("process %s is listed twice", target.Label())
		}
		seen[target.Label()] = true
	}
	return nil
}

func validatePortCondition(rule domain.AlertRule) error {
	if err := validateTargetCount(rule.Kind, len(rule.Ports)); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, target := range rule.Ports {
		if target.Protocol != "tcp" && target.Protocol != "udp" {
			return fmt.Errorf("a port's protocol is tcp or udp")
		}
		if target.Port < 1 || target.Port > 65535 {
			return fmt.Errorf("a port is 1 to 65535")
		}
		if target.Address != "" {
			address, err := netip.ParseAddr(target.Address)
			if err != nil || address.Zone() != "" || address.String() != target.Address {
				return fmt.Errorf("invalid address %q", target.Address)
			}
		}
		if seen[target.Label()] {
			return fmt.Errorf("port %s is listed twice", target.Label())
		}
		seen[target.Label()] = true
	}
	return nil
}

// pathLimit is how long a path a person types may be: what a Linux path may
// be, so nothing a host can hold is refused for its length alone.
const pathLimit = 4096

// absolutePath is the rule for every path a person types, whether it is a
// mount a rule watches or a data path an operator says must be protected: it
// is absolute and already clean, so "/var/lib/mysql/" and "/var/lib/./mysql"
// cannot be stored as two names for one directory. The two callers share it so
// the answer cannot drift between the places a path is typed.
func absolutePath(value string) bool {
	return strings.HasPrefix(value, "/") && path.Clean(value) == value && len(value) <= pathLimit
}

func validateMountCondition(rule domain.AlertRule) error {
	if err := validateTargetCount(rule.Kind, len(rule.Mounts)); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, mount := range rule.Mounts {
		if !absolutePath(mount) {
			return fmt.Errorf("invalid mount path %q: give an absolute path such as /var/lib/mysql", mount)
		}
		if seen[mount] {
			return fmt.Errorf("mount %s is listed twice", mount)
		}
		seen[mount] = true
	}
	return nil
}

// maxSysctlExpected bounds an expected value: the longest the kernel prints
// for a parameter worth comparing, such as tcp_rmem's three numbers, is far
// shorter.
const maxSysctlExpected = 256

func validateSysctlCondition(rule domain.AlertRule) error {
	if err := validateTargetCount(rule.Kind, len(rule.Sysctls)); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, target := range rule.Sysctls {
		if !domain.ValidSysctlKey(target.Key) {
			return fmt.Errorf("invalid sysctl key %q: give one dotted key such as vm.swappiness; wildcards, kernel.random, keys naming a secret and keys ending in _key are refused", target.Key)
		}
		expected := domain.NormalizeSysctlValue(target.Expected)
		if expected == "" || len(target.Expected) > maxSysctlExpected || strings.ContainsFunc(expected, unicode.IsControl) {
			return fmt.Errorf("sysctl %s needs an expected value of at most %d characters", target.Key, maxSysctlExpected)
		}
		if seen[target.Key] {
			return fmt.Errorf("sysctl %s is listed twice", target.Key)
		}
		seen[target.Key] = true
	}
	return nil
}

// silenceReasonLimit bounds a silence's reason in bytes: a sentence or two
// about the work, not a runbook.
const silenceReasonLimit = 1000

func validateAlertSilence(silence domain.AlertSilence) error {
	if err := validateName(silence.Name); err != nil {
		return err
	}
	if silence.StartsAt.IsZero() || silence.EndsAt.IsZero() || !silence.EndsAt.After(silence.StartsAt) {
		return fmt.Errorf("valid start and end times are required")
	}
	if silence.EndsAt.Sub(silence.StartsAt) > 30*24*time.Hour {
		return fmt.Errorf("silence duration cannot exceed 30 days")
	}
	for key, value := range silence.Selector {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return fmt.Errorf("selector keys and values are required")
		}
	}
	// Optional here so the scripts that open silences keep working; the
	// console asks for a reason every time.
	if len(silence.Reason) > silenceReasonLimit {
		return fmt.Errorf("reason is longer than %d characters", silenceReasonLimit)
	}
	if len(silence.NoticeID) > nameLimit {
		return fmt.Errorf("notice id is longer than %d characters", nameLimit)
	}
	if len(silence.ResourceIDs) > 500 {
		return fmt.Errorf("a silence names at most 500 resources")
	}
	seen := map[string]bool{}
	for _, id := range silence.ResourceIDs {
		if strings.TrimSpace(id) == "" || seen[id] {
			return fmt.Errorf("resource ids must be non-empty and unique")
		}
		seen[id] = true
	}
	return nil
}

func (s *Server) authorizeResourceTarget(r *http.Request, resourceName, action, targetID string) bool {
	paths, tags, ok := s.store.ResourceAccessContext(targetID)
	return s.authorizeWithContext(s.subjectFromRequest(r), resourceName, action, store.AccessContext{Paths: paths, Tags: tags}, ok)
}

// resourceAuthorizer answers for one resource at a time but resolves the whole
// fleet's scopes once up front. Handlers that filter a collection must use this
// rather than authorizeResourceTarget in a loop: that call scans every
// membership and relation, so per-row it is quadratic in the fleet size.
func (s *Server) resourceAuthorizer(r *http.Request, resourceName, action string) func(string) bool {
	return s.resourceAuthorizerWith(r, resourceName, action, s.store.ResourceScopes())
}

func (s *Server) resourceAuthorizerWith(r *http.Request, resourceName, action string, scopes map[string]store.ResourceScope) func(string) bool {
	subject := s.subjectFromRequest(r)
	return func(resourceID string) bool {
		scope, known := scopes[resourceID]
		return s.authorizeWithContext(subject, resourceName, action, scope.AccessContext, known)
	}
}

// anyTargetAuthorizer is the bulk form of authorizeAnyTarget, for lists whose
// rows each name several targets.
func (s *Server) anyTargetAuthorizer(r *http.Request, resourceName, action string) func([]string) bool {
	allowed := s.resourceAuthorizer(r, resourceName, action)
	return func(targetIDs []string) bool {
		return s.anyTargetAllowed(r, resourceName, action, targetIDs, allowed)
	}
}

// anyTargetAllowed applies an already-prepared authorizer to a row's targets,
// keeping authorizeAnyTarget's rule that a row naming nothing falls back to the
// subject's configured scope.
func (s *Server) anyTargetAllowed(r *http.Request, resourceName, action string, targetIDs []string, allowed func(string) bool) bool {
	if len(targetIDs) == 0 {
		return s.authorizeConfiguredScope(r, resourceName, action, "", nil)
	}
	return slices.ContainsFunc(targetIDs, allowed)
}

// entityAuthorizer is resourceAuthorizer for collections that name resources and
// groups alike, such as relations. Decisions are memoized because a relation
// list references the same few hosts over and over.
func (s *Server) entityAuthorizer(r *http.Request, resourceName, action string) func(string) bool {
	subject := s.subjectFromRequest(r)
	scopes := s.store.ResourceScopes()
	decided := map[string]bool{}
	return func(entityID string) bool {
		if allowed, ok := decided[entityID]; ok {
			return allowed
		}
		allowed := false
		if scope, isResource := scopes[entityID]; isResource {
			allowed = s.authorizeWithContext(subject, resourceName, action, scope.AccessContext, true)
		} else {
			allowed = s.authorizeGroupTarget(r, resourceName, action, entityID)
		}
		decided[entityID] = allowed
		return allowed
	}
}

// authorizeWithContext is authorizeResourceTarget with the scope context already
// resolved. A fleet-wide read resolves every context in one pass and calls this,
// rather than paying a full scope resolution per row.
func (s *Server) authorizeWithContext(subject, resourceName, action string, context store.AccessContext, known bool) bool {
	if !known {
		return s.access.Evaluate(access.Request{SubjectID: subject, Resource: resourceName, Action: action, ResourcePath: ""}).Allowed
	}
	for _, path := range context.Paths {
		decision := s.access.Evaluate(access.Request{SubjectID: subject, Resource: resourceName, Action: action, ResourcePath: path, Tags: context.Tags})
		if decision.Allowed {
			return true
		}
	}
	return false
}

func (s *Server) authorizeGroupTarget(r *http.Request, resourceName, action, targetID string) bool {
	path, tags, ok := s.store.GroupAccessContext(targetID)
	if !ok {
		return false
	}
	return s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: resourceName, Action: action, ResourcePath: path, Tags: tags}).Allowed
}

func (s *Server) authorizeEntityTarget(r *http.Request, resourceName, action, targetID string) bool {
	if s.store.HasResource(targetID) {
		return s.authorizeResourceTarget(r, resourceName, action, targetID)
	}
	return s.authorizeGroupTarget(r, resourceName, action, targetID)
}

func (s *Server) visibleResourceIDs(r *http.Request, resourceName string) map[string]bool {
	return s.visibleResourceIDsWith(r, resourceName, s.store.ResourceScopes())
}

func (s *Server) visibleResourceIDsWith(r *http.Request, resourceName string, scopes map[string]store.ResourceScope) map[string]bool {
	subject := s.subjectFromRequest(r)
	visible := map[string]bool{}
	authorize := func(resourceID string) {
		if visible[resourceID] {
			return
		}
		scope, known := scopes[resourceID]
		if s.authorizeWithContext(subject, resourceName, "read", scope.AccessContext, known) {
			visible[resourceID] = true
		}
	}
	for _, resource := range s.store.ListLiveResources() {
		authorize(resource.ID)
	}
	// A sample can outlive the resource it came from, so metrics are a second
	// source of ids rather than a subset of the first.
	for resourceID := range s.store.LatestMetrics() {
		authorize(resourceID)
	}
	return visible
}

func (s *Server) authorizeAnyTarget(r *http.Request, resourceName, action string, targetIDs []string) bool {
	if len(targetIDs) == 0 {
		return s.authorizeConfiguredScope(r, resourceName, action, "", nil)
	}
	for _, targetID := range targetIDs {
		if s.authorizeResourceTarget(r, resourceName, action, targetID) {
			return true
		}
	}
	return false
}

func (s *Server) authorizeAllTargets(r *http.Request, resourceName, action string, targetIDs []string) bool {
	if len(targetIDs) == 0 {
		return s.authorizeConfiguredScope(r, resourceName, action, "", nil)
	}
	for _, targetID := range targetIDs {
		if !s.authorizeResourceTarget(r, resourceName, action, targetID) {
			return false
		}
	}
	return true
}

func (s *Server) validateIncident(incident *domain.Incident) error {
	if strings.TrimSpace(incident.Title) == "" {
		return fmt.Errorf("title is required")
	}
	if incident.Severity != "warning" && incident.Severity != "critical" {
		return fmt.Errorf("severity must be warning or critical")
	}
	if incident.Status == "" {
		incident.Status = "declared"
	}
	validStatus := map[string]bool{"declared": true, "investigating": true, "mitigating": true, "monitoring": true, "resolved": true}
	if !validStatus[incident.Status] {
		return fmt.Errorf("unsupported incident status")
	}
	resourceIDs := map[string]bool{}
	for _, resourceID := range incident.ResourceIDs {
		if !s.store.HasResource(resourceID) {
			return fmt.Errorf("resource %s not found", resourceID)
		}
		resourceIDs[resourceID] = true
	}
	for _, alertID := range incident.AlertIDs {
		alert, ok := s.store.Alert(alertID)
		if !ok {
			return fmt.Errorf("alert %s not found", alertID)
		}
		resourceIDs[alert.ResourceID] = true
	}
	if len(resourceIDs) == 0 {
		return fmt.Errorf("at least one resource or alert is required")
	}
	incident.ResourceIDs = incident.ResourceIDs[:0]
	for resourceID := range resourceIDs {
		incident.ResourceIDs = append(incident.ResourceIDs, resourceID)
	}
	sort.Strings(incident.ResourceIDs)
	return nil
}

func (s *Server) authorizeConfiguredScope(r *http.Request, resourceName, action, path string, tags map[string]string) bool {
	return s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: resourceName, Action: action, ResourcePath: path, Tags: tags}).Allowed
}

func (s *Server) authorizeScopeDefinition(r *http.Request, resourceName, action string, scope access.Scope) bool {
	paths := scope.Paths
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, path := range paths {
		if !s.authorizeConfiguredScope(r, resourceName, action, path, scope.Tags) {
			return false
		}
	}
	return true
}

// scopingTagRefused says why the caller may not change a resource's tags from
// before to after, or "" when they may. Tags decide access in two places:
//
//   - A scope may select on a tag. A key that any scope selects on is changed
//     only by who may change every such scope.
//   - A dynamic group takes in what matches its selector and passes its path
//     on to it. A change that moves the resource into or out of the group is a
//     membership change, and needs groups:update on that group, as adding a
//     static member does. A change that leaves the match as it was needs
//     nothing more.
//
// Any other tag is the resource's own, and resources:update is enough.
func (s *Server) scopingTagRefused(r *http.Request, before, after map[string]string) string {
	for _, scope := range s.access.Scopes() {
		for key := range scope.Tags {
			was, had := before[key]
			now, has := after[key]
			if had == has && was == now {
				continue
			}
			if !s.authorizeScopeDefinition(r, "scopes", "update", scope) {
				return fmt.Sprintf("tag %q decides who may act on a resource; changing it needs scopes:update", key)
			}
		}
	}
	for _, group := range s.store.ListGroups() {
		if group.Mode != "dynamic" || len(group.Selector) == 0 {
			continue
		}
		if selects(before, group.Selector) == selects(after, group.Selector) {
			continue
		}
		if !s.authorizeGroupTarget(r, "groups", "update", group.ID) {
			return fmt.Sprintf("this change moves the resource into or out of dynamic group %q; that needs groups:update on it", group.Name)
		}
	}
	return ""
}

// protectedTagKeys are the keys that decide access: those any scope or any
// dynamic group selects on.
func (s *Server) protectedTagKeys() map[string]bool {
	keys := map[string]bool{}
	for _, scope := range s.access.Scopes() {
		for key := range scope.Tags {
			keys[key] = true
		}
	}
	for _, group := range s.store.ListGroups() {
		if group.Mode == "dynamic" {
			for key := range group.Selector {
				keys[key] = true
			}
		}
	}
	return keys
}

// labelTags merges what an agent reports about its host into the host's tags.
// A label never sets, changes or clears a protected key: that would let the
// host place itself in, or take itself out of, someone's scope. The value an
// operator gave such a key stays. Each refused label is logged once per agent
// and key.
func (s *Server) labelTags(agentID string, current, labels map[string]string) map[string]string {
	tags := make(map[string]string, len(current)+len(labels))
	for key, value := range current {
		tags[key] = value
	}
	protected := s.protectedTagKeys()
	for key, value := range labels {
		if protected[key] {
			if current[key] != value {
				if _, seen := s.ignoredLabels.LoadOrStore(agentID+"\x00"+key, true); !seen {
					slog.Warn("agent label ignored: the key decides access", "agent", agentID, "key", key)
				}
			}
			continue
		}
		tags[key] = value
	}
	return tags
}

func selects(tags, selector map[string]string) bool {
	for key, value := range selector {
		if tags[key] != value {
			return false
		}
	}
	return true
}

func (s *Server) authorizeBindingScope(r *http.Request, action string, binding access.Binding) bool {
	scope, ok := s.access.Scope(binding.ScopeID)
	return ok && s.authorizeScopeDefinition(r, "bindings", action, scope)
}

func validateGroup(group *domain.Group) (string, error) {
	if err := validateName(group.Name); err != nil {
		return "fields_required", err
	}
	if group.Type == "" {
		return "fields_required", fmt.Errorf("type is required")
	}
	if group.Mode == "" {
		group.Mode = "static"
	}
	if group.Mode != "static" && group.Mode != "dynamic" {
		return "invalid_mode", fmt.Errorf("mode must be static or dynamic")
	}
	if group.Mode == "dynamic" && len(group.Selector) == 0 {
		return "selector_required", fmt.Errorf("dynamic group requires selector")
	}
	for key, value := range group.Selector {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return "invalid_selector", fmt.Errorf("selector keys and values are required")
		}
	}
	return "", nil
}

// siteNodeLimit is how many nodes one site may name. The fleet is tens of
// hosts; this is room for every node a site could hold and a bound on what one
// request can write.
const siteNodeLimit = 500

// siteTagLimit and siteDescriptionLimit bound what rides a site record, as
// every other operator record on the state document is bounded.
const (
	siteTagLimit         = 32
	siteDescriptionLimit = 1000
)

// validateSite answers for a site an operator wrote and the nodes it names. An
// empty role is refused rather than defaulted: a site's role says where
// recovery would go, and nothing should guess that on an operator's behalf.
func validateSite(site *domain.Site, nodeIDs []string) (string, error) {
	site.Name = strings.TrimSpace(site.Name)
	if err := validateName(site.Name); err != nil {
		return "fields_required", err
	}
	if !site.Role.Valid() {
		return "invalid_role", fmt.Errorf("role must be %s or %s", domain.SitePrimary, domain.SiteRecovery)
	}
	site.Description = strings.TrimSpace(site.Description)
	if len(site.Description) > siteDescriptionLimit {
		return "invalid_description", fmt.Errorf("description is longer than %d characters", siteDescriptionLimit)
	}
	if len(site.Tags) > siteTagLimit {
		return "invalid_tags", fmt.Errorf("a site carries at most %d tags", siteTagLimit)
	}
	for key, value := range site.Tags {
		if strings.TrimSpace(key) == "" || len(key) > 64 || len(value) > 256 {
			return "invalid_tags", fmt.Errorf("tag keys are required and at most 64 characters, values at most 256")
		}
	}
	if len(nodeIDs) > siteNodeLimit {
		return "too_many_nodes", fmt.Errorf("a site names at most %d nodes", siteNodeLimit)
	}
	seen := map[string]bool{}
	for _, nodeID := range nodeIDs {
		if strings.TrimSpace(nodeID) == "" || seen[nodeID] {
			return "invalid_nodes", fmt.Errorf("node ids must be non-empty and unique")
		}
		seen[nodeID] = true
	}
	return "", nil
}

func validateResource(resource *domain.Resource) error {
	if err := validateName(resource.Name); err != nil {
		return err
	}
	resource.Alias = strings.TrimSpace(resource.Alias)
	if len(resource.Alias) > nameLimit {
		return fmt.Errorf("alias is longer than %d characters", nameLimit)
	}
	switch resource.Type {
	case domain.ResourceNode, domain.ResourceHypervisor, domain.ResourceVM, domain.ResourceContainer, domain.ResourceProcess:
	default:
		return fmt.Errorf("unsupported resource type")
	}
	if resource.Health == "" {
		resource.Health = domain.HealthUnknown
	}
	switch resource.Health {
	case domain.HealthHealthy, domain.HealthWarning, domain.HealthCritical, domain.HealthUnknown, domain.HealthMaintenance:
	default:
		return fmt.Errorf("unsupported health")
	}
	return nil
}

// A named reading is bounded in count and in name, because the map is written
// by whatever the agent sends and lands in every stored sample. A misbehaving
// or compromised agent should cost one rejected sample, not an unbounded row
// repeated every ten seconds.
const metricValueLimit = 64

func validateMetricSample(sample domain.MetricSample, now time.Time) error {
	for name, value := range map[string]float64{"cpu": sample.CPU, "memory": sample.Memory, "disk": sample.Disk} {
		if value < 0 || value > 100 {
			return fmt.Errorf("%s must be between 0 and 100", name)
		}
	}
	if len(sample.Values) > metricValueLimit {
		return fmt.Errorf("a sample carries %d named readings; at most %d", len(sample.Values), metricValueLimit)
	}
	for name, value := range sample.Values {
		if !domain.ValidReadingName(name) {
			return fmt.Errorf("metric name %q is not a lowercase identifier of at most %d characters", name, domain.ReadingNameMaxLength)
		}
		// A rule compares a number; NaN compares false against everything and
		// an infinity compares true against everything, so neither is a
		// reading anyone can act on.
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("metric %q is not a finite number", name)
		}
	}
	if !sample.Timestamp.IsZero() && (sample.Timestamp.After(now.Add(domain.ClockSkewTolerance)) || sample.Timestamp.Before(now.Add(-domain.MetricSampleMaxAge))) {
		return fmt.Errorf("timestamp is outside the accepted clock window")
	}
	return nil
}

func validateRelationTypes(relation domain.Relation, source, target domain.Resource) error {
	if relation.Type == "depends_on" {
		return nil
	}
	rank := map[domain.ResourceType]int{
		domain.ResourceNode: 0, domain.ResourceHypervisor: 1, domain.ResourceVM: 2,
		domain.ResourceContainer: 3, domain.ResourceProcess: 4,
	}
	sourceRank, sourceOK := rank[source.Type]
	targetRank, targetOK := rank[target.Type]
	if !sourceOK || !targetOK || sourceRank >= targetRank {
		return fmt.Errorf("relation must point from a parent resource to a lower hierarchy level")
	}
	if relation.Type == "hosts" && target.Type != domain.ResourceHypervisor && target.Type != domain.ResourceVM {
		return fmt.Errorf("hosts target must be a hypervisor or vm")
	}
	if relation.Type == "runs" && target.Type != domain.ResourceContainer && target.Type != domain.ResourceProcess {
		return fmt.Errorf("runs target must be a container or process")
	}
	return nil
}

func scopeInheritingRelationType(relationType string) bool {
	return relationType == "hosts" || relationType == "runs" || relationType == "contains"
}

func validateRunbook(runbook domain.Runbook) error {
	if err := validateName(runbook.Name); err != nil {
		return err
	}
	if len(runbook.Steps) == 0 {
		return fmt.Errorf("at least one step is required")
	}
	if runbook.Risk != "low" && runbook.Risk != "medium" && runbook.Risk != "high" {
		return fmt.Errorf("risk must be low, medium, or high")
	}
	if len(runbook.Steps) > RunbookStepLimit {
		return fmt.Errorf("runbook supports at most %d steps", RunbookStepLimit)
	}
	named := map[string]bool{}
	for _, step := range runbook.Steps {
		if err := validateName(step.Name); err != nil {
			return fmt.Errorf("step %s", err)
		}
		// A branch names the step it goes to, so two steps sharing a name
		// would leave a procedure that cannot say where it is going.
		if named[step.Name] {
			return fmt.Errorf("two steps are both called %q", step.Name)
		}
		named[step.Name] = true
		if err := validateRunbookStep(runbook, step); err != nil {
			return err
		}
	}
	if err := validateRunbookBranches(runbook.Steps); err != nil {
		return err
	}
	return validateRunbookSafety(runbook.Steps)
}

// validateRunbookSafety is the first of the three places this product keeps its
// one promise. A procedure that could let the recovery side write with nothing
// fenced, or change something nobody approved, is not stored at all. The same
// gate holds the restore drill's own rule, because that rule too is about the
// paths through a procedure.
//
// It is checked over the whole procedure rather than step by step, because the
// rules are about the paths through it and not about one step: a branch whose
// one arm skips the fence is how an edited or copied procedure gets round a
// rule read down the page. See domain/failover_safety.go.
//
// The branch check runs first, because a procedure whose branch points at a
// step that does not exist has no paths to read.
func validateRunbookSafety(steps []domain.RunbookStep) error {
	if violations := domain.UnapprovedChanges(steps); len(violations) > 0 {
		return fmt.Errorf("%q: %s", violations[0].Name, violations[0].Reason)
	}
	if violations := domain.UnfencedWrites(steps); len(violations) > 0 {
		return fmt.Errorf("%q: %s", violations[0].Name, violations[0].Reason)
	}
	// A restore drill is the one action here that writes a copy of real
	// customer data onto a host, so it is held to an approval step a run
	// cannot reach it without. This too reads the order of the steps and where
	// the branches go, so it belongs with the others and not on one step.
	if reason := domain.DrillApprovalRefusal(steps); reason != "" {
		return fmt.Errorf("%s", reason)
	}
	return nil
}

// runbookStepTimeoutLimit bounds a step's own time limit. An hour is the whole
// run's limit, so a step may not ask for more than the run can give.
const runbookStepTimeoutLimit = 3600

// validateRunbookStep is everything one step must satisfy to be stored. The
// three action checks are exactly the ones a runbook has always had; the rest
// cover the kinds the execution engine added.
func validateRunbookStep(runbook domain.Runbook, step domain.RunbookStep) error {
	kind := domain.RunStepKind(step)
	if step.TimeoutSeconds < 0 || step.TimeoutSeconds > runbookStepTimeoutLimit {
		return fmt.Errorf("a step's time limit must be between 1 and %d seconds", runbookStepTimeoutLimit)
	}
	// Which node a step acts on. The id itself cannot be checked here -- a
	// procedure is written long before it is run against anything -- so what is
	// held is its shape, and the run is refused at the door when it names a node
	// that run does not carry.
	if step.TargetID != "" {
		switch kind {
		case domain.RunStepApproval, domain.RunStepNotify:
			return fmt.Errorf("a %s step waits for people and acts on no node, so it does not name one", kind)
		}
		if strings.ContainsAny(step.TargetID, "/\\ \t\r\n") || len(step.TargetID) > 128 {
			return fmt.Errorf("the node this step acts on is not a node id")
		}
	}
	switch kind {
	case domain.RunStepAction:
		// logs.capture joins the three a runbook has always allowed. Those
		// three date from before the engine, when a log capture was not a step
		// anybody could write, and the omission stopped an operator copying
		// any built-in recovery procedure as one of their own: every one of
		// them captures the service's logs before it touches anything.
		//
		// It is a read. It changes nothing on the node, every parameter it
		// takes is a closed vocabulary or a bounded number, the agent reads
		// only the fixed sources in its own allow list, and the captured text
		// is masked on the way out for a reader without the raw grant. A
		// stored runbook may already hold service.restart, so allowing the
		// restart while refusing the read was backwards.
		if !domain.RunbookActionAllowed(step.Operation) {
			return fmt.Errorf("unsupported operation")
		}
		// Every action that changes something is high risk. Risk is what the
		// console shows an approver above the steps, so a procedure that stops
		// a bank's database must not be storable as a low-risk one.
		if domain.ActuatorAction(step.Operation) && runbook.Risk != "high" {
			return fmt.Errorf("%s requires high risk", step.Operation)
		}
		if err := validateOperationParameters(step.Operation, step.Parameters); err != nil {
			return err
		}
		// Every parameter key an action takes is declared. A key that is not
		// declared is refused, so a command, a script or any other free text
		// cannot be stored in a procedure under a name nobody reads.
		if err := domain.CheckActionParameters(step.Operation, step.Parameters); err != nil {
			return err
		}
	case domain.RunStepWait, domain.RunStepVerify:
		if step.Condition == nil {
			return fmt.Errorf("a %s step has to say what it checks", kind)
		}
		if err := validateRunCondition(*step.Condition); err != nil {
			return err
		}
	case domain.RunStepBranch:
		if step.Branch == nil {
			return fmt.Errorf("a branch step has to say where it goes")
		}
		if step.Condition != nil {
			if err := validateRunCondition(*step.Condition); err != nil {
				return err
			}
		}
	case domain.RunStepApproval:
		if step.Operation != "" || step.Condition != nil {
			return fmt.Errorf("an approval step waits for a person and does nothing else")
		}
	case domain.RunStepNotify:
		if len(step.NotifyRouteIDs) == 0 || len(step.NotifyRouteIDs) > 16 {
			return fmt.Errorf("a notify step names between 1 and 16 notification routes")
		}
		if len(step.NotifyMessage) > ruleValueLimit {
			return fmt.Errorf("the message is longer than %d characters", ruleValueLimit)
		}
	case domain.RunStepServer:
		// Work the KloudView server does itself, from outside a host that may
		// not be answering, named in the step's operation field. The vocabulary
		// and the parameter checks are in domain/runbook_server_steps.go.
		return domain.ValidateServerStep(step)
	default:
		return fmt.Errorf("%s is not a step kind", kind)
	}

	switch domain.RunStepFailurePolicy(step) {
	case domain.OnFailureHandover, domain.OnFailureStop:
		if step.UndoOperation != "" {
			return fmt.Errorf("an undo is declared on a step that would not run one")
		}
	case domain.OnFailureUndo:
		if step.UndoOperation == "" {
			return fmt.Errorf("a step that undoes itself has to say what its undo is")
		}
		if !domain.RunbookActionAllowed(step.UndoOperation) {
			return fmt.Errorf("unsupported undo operation")
		}
		if domain.ActuatorAction(step.UndoOperation) && runbook.Risk != "high" {
			return fmt.Errorf("%s requires high risk", step.UndoOperation)
		}
		// A promote is never an undo. Demoting a cluster that has accepted
		// writes is not putting something back, it is a second decision with
		// its own data loss, and a procedure that offered one as an undo would
		// be offering something this product cannot do safely.
		if step.UndoOperation == "postgres.promote" {
			return fmt.Errorf("a promote cannot be an undo: a cluster that has accepted writes cannot be put back")
		}
		if err := validateOperationParameters(step.UndoOperation, step.UndoParameters); err != nil {
			return err
		}
		if err := domain.CheckActionParameters(step.UndoOperation, step.UndoParameters); err != nil {
			return err
		}
	default:
		return fmt.Errorf("on failure must be stop, handover or undo")
	}
	return nil
}

// validateRunCondition refuses a condition the engine could not read. A fact
// outside the closed list, or one missing the field it rests on, would be
// stored as a check that is always unknown.
func validateRunCondition(condition domain.RunCondition) error {
	if condition.MaxAgeSeconds < 0 || condition.MaxAgeSeconds > runbookStepTimeoutLimit {
		return fmt.Errorf("a reading may be held current for between 1 and %d seconds", runbookStepTimeoutLimit)
	}
	switch condition.Fact {
	case domain.FactServiceState:
		if strings.TrimSpace(condition.Unit) == "" {
			return fmt.Errorf("a service check has to name a unit")
		}
		if err := validateOperationParameters("service.status", map[string]string{"service": condition.Unit}); err != nil {
			return err
		}
		switch domain.ServiceState(condition.Expect) {
		case domain.ServiceActive, domain.ServiceInactive, domain.ServiceFailed, domain.ServiceAbsent:
		default:
			return fmt.Errorf("a service check expects active, inactive, failed or absent")
		}
	case domain.FactServiceActiveFor:
		if strings.TrimSpace(condition.Unit) == "" {
			return fmt.Errorf("a check that a service stayed up has to name a unit")
		}
		if err := validateOperationParameters("service.status", map[string]string{"service": condition.Unit}); err != nil {
			return err
		}
		// A watch longer than a step may run could never hold, so it is
		// refused here rather than stored as a step that always times out.
		if condition.ForSeconds < 0 || condition.ForSeconds > runbookStepTimeoutLimit {
			return fmt.Errorf("a service has to stay up for between 1 and %d seconds, or 0 for the default of %d",
				runbookStepTimeoutLimit, domain.DefaultServiceWatchSeconds)
		}
	case domain.FactPortListening:
		if condition.Port < 1 || condition.Port > 65535 {
			return fmt.Errorf("a port check has to name a port between 1 and 65535")
		}
	case domain.FactMetricThreshold:
		if _, ok := domain.LookupMetric(condition.Metric); !ok {
			return fmt.Errorf("%s is not a reading the product collects", condition.Metric)
		}
		switch condition.Compare {
		case domain.CompareAbove, domain.CompareBelow, domain.CompareEquals:
		default:
			return fmt.Errorf("a reading is compared above, below or equals")
		}
	case domain.FactAgentOnline:
	default:
		return fmt.Errorf("%s is not a fact the engine reads", condition.Fact)
	}
	if condition.TargetID != "" && strings.ContainsAny(condition.TargetID, "/\\ \t\r\n") {
		return fmt.Errorf("the node a check names is not a node id")
	}
	return nil
}

// validateRunbookBranches refuses a branch that points anywhere but forward.
// Forward only is what makes a procedure end: a branch that could point back
// would let a recovery loop over a node for as long as its limits allowed.
func validateRunbookBranches(steps []domain.RunbookStep) error {
	for index, step := range steps {
		if step.Branch == nil {
			continue
		}
		for _, target := range []string{step.Branch.OnTrue, step.Branch.OnFalse, step.Branch.OnUnknown} {
			if target == "" {
				continue
			}
			at, ok := domain.StepIndexByName(steps, target)
			if !ok {
				return fmt.Errorf("%q names a step called %q, which this procedure does not have", step.Name, target)
			}
			if at <= index {
				return fmt.Errorf("%q branches back to %q; a branch only goes forward, so a procedure always ends", step.Name, target)
			}
		}
	}
	return nil
}

// logCaptureSources mirrors the agent's allowlist so an unknown source is
// refused before it reaches a host.
var logCaptureSources = map[string]bool{
	"syslog": true, "auth": true, "kernel": true, "journal": true,
	"host": true, "container": true,
}

// logCapturePriorities mirrors the agent's allowlist of severity bands. Empty
// is the source's own range. The live view carries named senders rather than a
// severity range, so a band is something only a read can ask for.
var logCapturePriorities = map[string]bool{
	"": true, "error": true, "warning": true,
	"notice": true, "info": true, "debug": true, "routine": true,
}

func validateOperationParameters(operationType string, parameters map[string]string) error {
	if operationType == "logs.capture" {
		if !logCaptureSources[strings.TrimSpace(parameters["source"])] {
			return fmt.Errorf("unsupported log source")
		}
		// The band becomes a journalctl argument on the node, so it is refused
		// here rather than on the host.
		if !logCapturePriorities[strings.TrimSpace(parameters["priority"])] {
			return fmt.Errorf("unsupported log priority")
		}
		for _, key := range []string{"since", "until"} {
			value := strings.TrimSpace(parameters[key])
			if value == "" {
				continue
			}
			if _, err := time.Parse(time.RFC3339, value); err != nil {
				return fmt.Errorf("%s must be an RFC3339 timestamp", key)
			}
		}
		return nil
	}
	// The two actions that name a declared entry rather than a unit. The names
	// are matched against /etc/kloudview/actions.json on the host, so they are
	// held to the same shape the declaration holds them to: a value that could
	// not be an entry there is refused here, where the message can say so.
	switch operationType {
	case "postgres.promote":
		if !declaredEntryName.MatchString(strings.TrimSpace(parameters["cluster"])) {
			return fmt.Errorf("cluster must name an entry in the host's /etc/kloudview/actions.json (lower case letters, digits, - and _)")
		}
		// The identifier the procedure believes it is promoting. The host
		// reads the cluster's own and refuses a mismatch, which is what keeps
		// a promote off a database that is not the one it was written for, so
		// a procedure that does not name one cannot be stored.
		if !postgresSystemIdentifier.MatchString(strings.TrimSpace(parameters["systemIdentifier"])) {
			return fmt.Errorf("systemIdentifier is required and is the cluster's own system identifier, as SELECT system_identifier FROM pg_control_system() reports it")
		}
		if value := strings.TrimSpace(parameters["minReceiveLsn"]); value != "" && !walPosition.MatchString(value) {
			return fmt.Errorf("minReceiveLsn must be a write-ahead log position such as 0/3000000")
		}
		return nil
	case "vip.add", "vip.remove":
		if !declaredEntryName.MatchString(strings.TrimSpace(parameters["vip"])) {
			return fmt.Errorf("vip must name an entry in the host's /etc/kloudview/actions.json (lower case letters, digits, - and _)")
		}
		return nil
	case "drill.start", "drill.status", "drill.release":
		if !declaredEntryName.MatchString(strings.TrimSpace(parameters["drill"])) {
			return fmt.Errorf("drill must name an entry in the host's /etc/kloudview/actions.json (lower case letters, digits, - and _)")
		}
		// A drill of a database names the cluster it believes the backup is
		// of, as a promote does. The host reads the restored cluster's own
		// and fails the drill on a mismatch, which is what keeps a copy of
		// another database from being counted as this group's passed drill.
		// A file drill has no cluster, so it names none.
		if value := strings.TrimSpace(parameters["systemIdentifier"]); value != "" && !postgresSystemIdentifier.MatchString(value) {
			return fmt.Errorf("systemIdentifier is the cluster's own system identifier, as SELECT system_identifier FROM pg_control_system() reports it")
		}
		// The group this drill is evidence about. Required on the step that
		// starts one: a drill nobody can file is a restore of real customer
		// data that proves nothing, and the operator who wrote the procedure
		// is the only one who knows which group it is for.
		group := strings.TrimSpace(parameters["group"])
		if operationType == "drill.start" && group == "" {
			return fmt.Errorf("group is required and names the protection group this drill is evidence about")
		}
		if group != "" && !identifierParameter.MatchString(group) {
			return fmt.Errorf("group must be a protection group id")
		}
		return nil
	}
	if !domain.ServiceUnitAction(operationType) && operationType != "service.status" {
		return nil
	}
	service := strings.TrimSpace(parameters["service"])
	if service == "" {
		return fmt.Errorf("service parameter is required")
	}
	if len(service) > 128 || strings.ContainsAny(service, "/\\ \t\r\n") {
		return fmt.Errorf("service parameter contains invalid characters")
	}
	return nil
}

// The shapes the host's declaration holds its own entries to. Checked here as
// well so a procedure that could never match an entry is refused when it is
// written rather than on every run.
var (
	declaredEntryName        = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	postgresSystemIdentifier = regexp.MustCompile(`^[0-9]{1,20}$`)
	walPosition              = regexp.MustCompile(`^[0-9A-Fa-f]{1,8}/[0-9A-Fa-f]{1,8}$`)
	// A group id as this product writes them, checked here so a procedure
	// that could never name a real group is refused where it is written.
	identifierParameter = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// RunbookStepLimit is how long one procedure may be.
//
// Twenty was the limit while every procedure here was one a person wrote by
// hand, and twenty is about as much as a person writes. A failover plan is
// generated from a group, and a group of eight services across two sites needs
// more than twenty before anybody has written anything unusual: three fence
// steps and two branches for each server being stopped, then the position
// check, the promote, a start for each service, the address, the traffic and
// the proof. Sixty is what that needs with room to spare, and it is still a
// procedure somebody reads in one sitting, which is the point of having a
// limit at all.
const RunbookStepLimit = 60

// RunTargetLimit bounds how many nodes one run may carry. A group's failover
// is one procedure over its members' hosts, so a run is no longer about one
// node -- but a procedure touching more hosts than this is a site-wide
// operation nobody can follow on a screen at three in the morning, and this
// product would rather refuse it than render it.
const RunTargetLimit = 32

// validateRunTargets holds the nodes a run was asked for. Each has to be
// managed by an agent, because a step the engine sends has nowhere to go
// otherwise, and a run with none would be a procedure about nothing.
func (s *Server) validateRunTargets(targetIDs []string) error {
	if len(targetIDs) == 0 {
		return fmt.Errorf("a run names at least one node")
	}
	if len(targetIDs) > RunTargetLimit {
		return fmt.Errorf("a run names at most %d nodes", RunTargetLimit)
	}
	seen := map[string]bool{}
	for _, id := range targetIDs {
		if seen[id] {
			return fmt.Errorf("%s is named twice", id)
		}
		seen[id] = true
		resource, ok := s.store.Resource(id)
		if !ok || resource.AgentID == "" {
			return fmt.Errorf("%s must be managed by an agent", id)
		}
	}
	return nil
}

func (s *Server) validateExecutionTarget(targetIDs []string) error {
	if len(targetIDs) != 1 {
		return fmt.Errorf("exactly one target is required per execution")
	}
	resource, ok := s.store.Resource(targetIDs[0])
	if !ok || resource.AgentID == "" {
		return fmt.Errorf("target must be managed by an agent")
	}
	return nil
}
