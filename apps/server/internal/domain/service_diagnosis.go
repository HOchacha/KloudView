package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// A diagnosis says what is wrong with one service on one node, in a word an
// operator can act on, with the facts it rests on underneath. It is a pure
// function of ServiceFacts: the API fills that in from one inventory, one
// metric sample and one heartbeat, so nothing here reads a store and every
// rule tests without a server.
//
// Two limits run through the whole of it, and neither may be softened.
//
// Silence is never a verdict. A reading too old to speak for now, a node that
// said nothing, a service nobody would grade: each is unknown, and the summary
// says which, so an operator is never left to read silence as "everything was
// fine".
//
// systemd records what happened, not who did it. An inactive unit with no
// failure recorded covers an operator's systemctl stop, a program that exited
// 0 on its own, a unit that has not been started since boot, and a unit refused
// a start because something it requires failed. The first three are reported as
// stopped, in those words. The fourth is told apart only by the required unit's
// own state, which is why the dependency rule sits above the stopped rule.

// ServiceDiagnosis is the verdict about one service.
type ServiceDiagnosis string

const (
	DiagnosisRunning           ServiceDiagnosis = "running"
	DiagnosisStopped           ServiceDiagnosis = "stopped"
	DiagnosisFailed            ServiceDiagnosis = "failed"
	DiagnosisCrashLoop         ServiceDiagnosis = "crash-loop"
	DiagnosisDependencyDown    ServiceDiagnosis = "dependency-down"
	DiagnosisResourceExhausted ServiceDiagnosis = "resource-exhausted"
	DiagnosisUnknown           ServiceDiagnosis = "unknown"
)

// ServiceDiagnoses lists every verdict, for the documentation and the console.
func ServiceDiagnoses() []ServiceDiagnosis {
	return []ServiceDiagnosis{
		DiagnosisRunning, DiagnosisStopped, DiagnosisFailed, DiagnosisCrashLoop,
		DiagnosisDependencyDown, DiagnosisResourceExhausted, DiagnosisUnknown,
	}
}

// DiagnosisOrigin is where one fact came from. The diagnosis reads nothing
// else.
type DiagnosisOrigin string

const (
	OriginInventory DiagnosisOrigin = "inventory" // the node's service list
	OriginMetrics   DiagnosisOrigin = "metrics"   // a catalog reading
	OriginHeartbeat DiagnosisOrigin = "heartbeat" // the server's own observation
	OriginOperator  DiagnosisOrigin = "operator"  // somebody confirmed it
)

// The facts a diagnosis may rest on, one key per thing read. The list is
// closed so a verdict cannot be supported by something nobody collects, and so
// a screen can hold one row of words per key.
const (
	FactKeyServiceState         = "service_state"
	FactKeyServiceResult        = "service_result"
	FactKeyServiceRestarts      = "service_restarts"
	FactKeyServiceActiveSince   = "service_active_since"
	FactKeyServiceInactiveSince = "service_inactive_since"
	FactKeyUnitFileState        = "unit_file_state"
	FactKeyDependencyState      = "dependency_state"
	FactKeyDependencyMount      = "dependency_mount"
	FactKeyDiskSpace            = "disk_space"
	FactKeyDiskInodes           = "disk_inodes"
	FactKeyMemory               = "memory"
	FactKeyInventoryAge         = "inventory_age"
	FactKeyAgentLastSeen        = "agent_last_seen"
	FactKeyServiceMissing       = "service_missing"
	FactKeyServiceAbsent        = "service_absent"
	FactKeyContainerDetail      = "container_detail"
	FactKeyOperatorConfirmed    = "operator_confirmed"
)

// ServiceDiagnosisFactKeys lists every fact key, in a stable order.
func ServiceDiagnosisFactKeys() []string {
	return []string{
		FactKeyServiceState, FactKeyServiceResult, FactKeyServiceRestarts,
		FactKeyServiceActiveSince, FactKeyServiceInactiveSince, FactKeyUnitFileState,
		FactKeyDependencyState, FactKeyDependencyMount,
		FactKeyDiskSpace, FactKeyDiskInodes, FactKeyMemory,
		FactKeyInventoryAge, FactKeyAgentLastSeen,
		FactKeyServiceMissing, FactKeyServiceAbsent, FactKeyContainerDetail, FactKeyOperatorConfirmed,
	}
}

// DiagnosisEvidence is one fact a verdict rests on, in plain words, with when
// it was observed and whose clock said so.
type DiagnosisEvidence struct {
	Fact   string          `json:"fact"`
	Detail string          `json:"detail"`
	Origin DiagnosisOrigin `json:"origin"`
	// ObservedAt is the server's clock for inventory, metrics and heartbeat.
	ObservedAt time.Time `json:"observedAt"`
	AgeSeconds int       `json:"ageSeconds"`
	// NodeClock is a time the node's own clock said, such as a systemd
	// timestamp. It is never compared with the server's clock to decide
	// anything; it is shown and labelled as the node's.
	NodeClock *time.Time `json:"nodeClock,omitempty"`
}

// DependencyState is one thing a service needs.
type DependencyState struct {
	// Kind is "service" or "mount".
	Kind string `json:"kind"`
	Name string `json:"name"`
	// State is the service state for a service, or mounted/not-mounted/unknown
	// for a mount.
	State string `json:"state"`
	Down  bool   `json:"down"`
}

// What a mount dependency may be, and what a dependency nobody reported is.
const (
	DependencyStateMounted    = "mounted"
	DependencyStateNotMounted = "not-mounted"
	DependencyStateUnknown    = "unknown"
)

// ResourcePressure is one catalog reading at or past its limit, selected by
// the caller.
type ResourcePressure struct {
	// Kind is "disk", "inodes" or "memory".
	Kind       string  `json:"kind"`
	Metric     string  `json:"metric"`
	Value      float64 `json:"value"`
	Threshold  float64 `json:"threshold"`
	ObservedAt time.Time
	AgeSeconds int
}

// The catalog readings a resource verdict is drawn from. They are names from
// MetricCatalog and nothing else: a rule that invented a name would be a check
// nobody collects. fs_max and inode_max are the fullest local mount rather than
// the root filesystem, because a service's data very often lives somewhere
// else and a full /var/lib with a half-empty / is exactly the case this verdict
// exists for.
const (
	DiagnosisDiskMetric   = "fs_max"
	DiagnosisInodeMetric  = "inode_max"
	DiagnosisMemoryMetric = "memory"
)

// ResourceExhaustedPercent is where a reading stops meaning "busy" and starts
// meaning "a restart cannot work". At 95 % a node is merely busy and a restart
// is still the right move; at 99 % a write of any size fails, so a restart
// cannot succeed and the honest answer is to hand over. It is a named constant
// and not configurable in this item: an operator who could lower it would be
// turning off the one verdict that stops a futile restart.
const ResourceExhaustedPercent = 99.0

// CrashLoopRestarts is how many restarts make a loop. systemd's own default
// start limit is 5 starts in 10 seconds, so 3 calls a loop before systemd
// gives up on it, and 3 is more than a single flap.
const CrashLoopRestarts = 3

// CrashLoopWindow is how recent the last state change has to be for a restart
// count to mean a loop now. NRestarts is cumulative until the unit starts
// cleanly or somebody runs reset-failed, so a count with no recent state
// change is history rather than a live loop. Ten minutes is the same window
// the product already calls a current inventory.
const CrashLoopWindow = 10 * time.Minute

// MaxDependencyDepth caps the walk over reported dependencies. A chain deeper
// than this is a graph nobody reads, and the cap is what makes the walk
// finite whatever the node reported.
const MaxDependencyDepth = 8

// ServiceRuntimeResults is the closed vocabulary of what systemd records for
// the last run. A value outside it is read as nothing reported rather than
// passed through, exactly as the product's other closed vocabularies are.
var ServiceRuntimeResults = []string{
	"success", "protocol", "timeout", "exit-code", "signal", "core-dump",
	"watchdog", "start-limit-hit", "resources", "oom-kill",
}

// ServiceUnitFileStates is the closed vocabulary of UnitFileState.
var ServiceUnitFileStates = []string{
	"enabled", "enabled-runtime", "linked", "linked-runtime", "masked",
	"masked-runtime", "static", "disabled", "indirect", "generated", "transient", "bad",
}

// ValidServiceResult and ValidServiceUnitFileState are the gates a reported
// value passes before it is read at all.
func ValidServiceResult(value string) bool {
	return slices.Contains(ServiceRuntimeResults, value)
}

func ValidServiceUnitFileState(value string) bool {
	return slices.Contains(ServiceUnitFileStates, value)
}

// ServiceFacts is everything a diagnosis is read from. The caller fills it from
// one inventory, one metric sample and one heartbeat, so the rules are a pure
// function of it and test without a server.
type ServiceFacts struct {
	Now    time.Time
	NodeID string
	// Service is the node's latest view of the service. Known is false when the
	// node has reported no service list the engine may read.
	Service     NodeService
	Known       bool
	InventoryAt time.Time
	// MaxInventoryAge is how old the report may be. Zero takes
	// DefaultInventoryMaxAge, which is the window the alerting rules and the
	// engine already hold an inventory to.
	MaxInventoryAge time.Duration
	// Dependencies are the required services and mounts, already resolved
	// against the node's own report and in the order they have to come back in.
	Dependencies []DependencyState
	// DependencyCycle names the units of a cycle in the reported edges, when
	// there is one. The order then falls back to the reported order.
	DependencyCycle []string
	// Resources are the readings at or past their limit, already selected by
	// the caller from the catalog.
	Resources []ResourcePressure
	// AgentSeenAt is when the agent last reported. Zero when never.
	AgentSeenAt time.Time
	// Confirmed is whether an operator has confirmed this service.
	Confirmed bool
}

// maxInventoryAge is what this reading is held current to.
func (f ServiceFacts) maxInventoryAge() time.Duration {
	if f.MaxInventoryAge > 0 {
		return f.MaxInventoryAge
	}
	return DefaultInventoryMaxAge
}

// seenAt is when the product read the facts a verdict rests on, on the
// server's clock.
func (f ServiceFacts) seenAt() time.Time {
	if !f.InventoryAt.IsZero() {
		return f.InventoryAt
	}
	return f.Now
}

// ServiceDiagnosisResult is one verdict and everything under it.
type ServiceDiagnosisResult struct {
	NodeID  string           `json:"nodeId"`
	Service string           `json:"service"`
	Verdict ServiceDiagnosis `json:"verdict"`
	// Summary is one sentence a person under pressure reads first.
	Summary  string              `json:"summary"`
	Evidence []DiagnosisEvidence `json:"evidence"`
	// DownSince is what systemd said about when it last went inactive, on the
	// node's clock. Nil when systemd reports no time for it, which is the
	// answer for every unit that has never run and for a unit systemd
	// released.
	DownSince *time.Time `json:"downSince,omitempty"`
	// SeenAt is when the product read the facts this verdict rests on, on the
	// server's clock. This is "failure seen", and it is not when the failure
	// began.
	SeenAt time.Time `json:"seenAt"`
	// Dependencies are the services and mounts this one needs and what each
	// was last seen doing. Present for every verdict, because an operator
	// reads it before approving whatever the verdict was.
	Dependencies []DependencyState `json:"dependencies"`
	// Unknowns names what could not be read, so an operator is never left to
	// infer that silence meant everything was fine.
	Unknowns []string `json:"unknowns"`
}

// RecoverFirst is the first thing this service needs that is not up, which is
// the order to recover in. Empty when everything it needs is up or unknown.
func (r ServiceDiagnosisResult) RecoverFirst() string {
	for _, dependency := range r.Dependencies {
		if dependency.Down {
			return dependency.Name
		}
	}
	return ""
}

// serviceDiagnosisRule is one row of the table. Holds reads the facts and, when
// it holds, answers with the sentence and the evidence that go with it.
type serviceDiagnosisRule struct {
	Verdict ServiceDiagnosis
	// Why names the rule, for the documentation and for a reader working out
	// why it sits where it does.
	Why   string
	Holds func(ServiceFacts) (string, []DiagnosisEvidence, bool)
}

// serviceDiagnosisRules is every rule, in the order they are read: the first
// row whose condition holds is the verdict. A table rather than a chain of
// ifs, so one reader sees every rule at once and each row is one test.
//
// The order is the whole design. Each row says why it is where it is.
var serviceDiagnosisRules = []serviceDiagnosisRule{
	{
		Verdict: DiagnosisUnknown,
		Why:     "the facts are missing or too old to speak for now, so there is nothing to diagnose",
		Holds:   unreadableFacts,
	},
	{
		Verdict: DiagnosisRunning,
		Why:     "it is up, and a service that is up is up whatever else the node is suffering",
		Holds:   serviceIsUp,
	},
	{
		Verdict: DiagnosisResourceExhausted,
		Why: "a reading is at its limit, and a node that cannot write cannot be recovered by " +
			"restarting anything, so every verdict under this one would send an operator at the wrong thing",
		Holds: nodeAtItsLimit,
	},
	{
		Verdict: DiagnosisDependencyDown,
		Why: "something it needs is down, and restarting a service that waits on something else makes " +
			"nothing better; it sits above stopped because a service refused a start is, by its own " +
			"properties alone, identical to one somebody stopped",
		Holds: dependencyIsDown,
	},
	{
		Verdict: DiagnosisCrashLoop,
		Why: "systemd has restarted it over and over; below the two rules above because both of those " +
			"name a cause outside the service, and the restart count stays in the evidence either way",
		Holds: serviceIsLooping,
	},
	{
		Verdict: DiagnosisFailed,
		Why:     "systemd recorded a failure for the last run",
		Holds:   serviceFailed,
	},
	{
		Verdict: DiagnosisStopped,
		Why: "the node no longer lists a service an operator confirmed, and systemd releases a cleanly " +
			"stopped unit nothing references, so the list cannot tell that from the service being gone",
		Holds: confirmedServiceGone,
	},
	{
		Verdict: DiagnosisUnknown,
		Why: "the node does not list it and nobody ever confirmed it, so nothing may claim it is " +
			"stopped rather than never installed",
		Holds: unconfirmedServiceAbsent,
	},
	{
		Verdict: DiagnosisStopped,
		Why:     "it is inactive and systemd recorded no failure, which is every deliberate stop and says nothing about who",
		Holds:   serviceStopped,
	},
}

// DiagnoseService reads the rule table top to bottom and answers with the first
// row that holds. The fallthrough is never silent.
func DiagnoseService(facts ServiceFacts) ServiceDiagnosisResult {
	result := ServiceDiagnosisResult{
		NodeID:       facts.NodeID,
		Service:      facts.Service.Name,
		SeenAt:       facts.seenAt(),
		Dependencies: facts.Dependencies,
		Unknowns:     serviceUnknowns(facts),
	}
	if result.Dependencies == nil {
		result.Dependencies = []DependencyState{}
	}
	if facts.Service.Runtime.InactiveEnterAt != nil {
		down := *facts.Service.Runtime.InactiveEnterAt
		result.DownSince = &down
	}
	for _, rule := range serviceDiagnosisRules {
		summary, evidence, holds := rule.Holds(facts)
		if !holds {
			continue
		}
		result.Verdict, result.Summary = rule.Verdict, summary
		result.Evidence = append(evidence, serviceContext(facts, rule.Verdict)...)
		return result
	}
	// Nothing above held. The summary says which facts were read and that none
	// of them decided it, because an operator told "unknown" with no account
	// of what was looked at has been told nothing.
	result.Verdict = DiagnosisUnknown
	result.Evidence = append([]DiagnosisEvidence{
		serviceStateEvidence(facts),
	}, serviceContext(facts, DiagnosisUnknown)...)
	read := make([]string, 0, len(result.Evidence))
	for _, item := range result.Evidence {
		read = append(read, item.Fact)
	}
	result.Summary = fmt.Sprintf("%s is %s on %s and none of the facts read decided what is wrong with it: %s",
		facts.Service.Name, facts.Service.State, facts.NodeID, strings.Join(read, ", "))
	return result
}

// ---- the rules ----

// unreadableFacts is the first row for a reason: a verdict read off a report
// that stopped arriving is worse than no verdict at all.
func unreadableFacts(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	switch {
	case !facts.Known:
		return fmt.Sprintf("%s has reported no service list this product may read, so nothing is known about %s",
				facts.NodeID, facts.Service.Name),
			[]DiagnosisEvidence{{
				Fact:       FactKeyInventoryAge,
				Detail:     fmt.Sprintf("%s has reported no service list, so what runs on it now is not known", facts.NodeID),
				Origin:     OriginInventory,
				ObservedAt: facts.Now,
			}}, true
	case facts.AgentSeenAt.IsZero() || facts.Now.Sub(facts.AgentSeenAt) > DefaultAgentMaxAge:
		return fmt.Sprintf("the agent on %s has stopped reporting, so what %s is doing now is not known",
				facts.NodeID, facts.Service.Name),
			[]DiagnosisEvidence{agentEvidence(facts)}, true
	case facts.InventoryAt.IsZero() || facts.Now.Sub(facts.InventoryAt) > facts.maxInventoryAge():
		age := facts.Now.Sub(facts.InventoryAt)
		return fmt.Sprintf("the last report from %s is %s old, past the %s a report speaks for, so what %s is doing now is not known",
				facts.NodeID, ageWords(age), ageWords(facts.maxInventoryAge()), facts.Service.Name),
			[]DiagnosisEvidence{{
				Fact: FactKeyInventoryAge,
				Detail: fmt.Sprintf("the node's report is %s old, past the %s a report speaks for",
					ageWords(age), ageWords(facts.maxInventoryAge())),
				Origin:     OriginInventory,
				ObservedAt: facts.InventoryAt,
				AgeSeconds: int(age.Seconds()),
			}}, true
	case facts.Service.State == ServiceStateUnknown:
		return fmt.Sprintf("%s listed %s without saying whether it is running, so nothing is known about it",
				facts.NodeID, facts.Service.Name),
			[]DiagnosisEvidence{{
				Fact:       FactKeyServiceState,
				Detail:     fmt.Sprintf("%s listed %s and did not say whether it is running", facts.NodeID, facts.Service.Name),
				Origin:     OriginInventory,
				ObservedAt: facts.seenAt(),
				AgeSeconds: facts.age(facts.seenAt()),
			}}, true
	}
	return "", nil, false
}

func serviceIsUp(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	if facts.Service.State != ServiceActive {
		return "", nil, false
	}
	evidence := []DiagnosisEvidence{serviceStateEvidence(facts)}
	// A service that is up but flapping has to be visible, so the restart
	// count and the moment it came up travel under this verdict too.
	evidence = append(evidence, restartEvidence(facts)...)
	evidence = append(evidence, activeSinceEvidence(facts)...)
	return fmt.Sprintf("%s is running on %s", facts.Service.Name, facts.NodeID), evidence, true
}

func nodeAtItsLimit(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	if len(facts.Resources) == 0 {
		return "", nil, false
	}
	evidence := make([]DiagnosisEvidence, 0, len(facts.Resources)+2)
	names := make([]string, 0, len(facts.Resources))
	for _, pressure := range facts.Resources {
		evidence = append(evidence, DiagnosisEvidence{
			Fact: resourceFactKey(pressure.Kind),
			Detail: fmt.Sprintf("%s on %s is %s%%, at or past the %s%% where a write of any size fails",
				pressure.Metric, facts.NodeID, trimFloat(pressure.Value), trimFloat(pressure.Threshold)),
			Origin:     OriginMetrics,
			ObservedAt: pressure.ObservedAt,
			AgeSeconds: pressure.AgeSeconds,
		})
		names = append(names, pressure.Metric)
	}
	evidence = append(evidence, serviceStateEvidence(facts))
	// The restart count stays under this verdict, so a crash loop on a full
	// disk is reported as a fact under the verdict that names its cause.
	evidence = append(evidence, restartEvidence(facts)...)
	return fmt.Sprintf("%s is out of %s, so restarting %s cannot work until that is dealt with",
		facts.NodeID, strings.Join(names, " and "), facts.Service.Name), evidence, true
}

func dependencyIsDown(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	down := []DependencyState{}
	for _, dependency := range facts.Dependencies {
		if dependency.Down {
			down = append(down, dependency)
		}
	}
	if len(down) == 0 {
		return "", nil, false
	}
	evidence := make([]DiagnosisEvidence, 0, len(down)+2)
	for _, dependency := range down {
		fact, detail := FactKeyDependencyState, fmt.Sprintf("%s needs %s, which %s last reported as %s",
			facts.Service.Name, dependency.Name, facts.NodeID, dependency.State)
		if dependency.Kind == "mount" {
			fact = FactKeyDependencyMount
			detail = fmt.Sprintf("%s needs %s mounted, and %s last reported it %s",
				facts.Service.Name, dependency.Name, facts.NodeID, dependency.State)
		}
		evidence = append(evidence, DiagnosisEvidence{
			Fact: fact, Detail: detail, Origin: OriginInventory,
			ObservedAt: facts.seenAt(), AgeSeconds: facts.age(facts.seenAt()),
		})
	}
	evidence = append(evidence, serviceStateEvidence(facts))
	// The sharpest limit in the product, said out loud under the verdict that
	// rests on it.
	evidence = append(evidence, DiagnosisEvidence{
		Fact: FactKeyServiceResult,
		Detail: fmt.Sprintf("systemd records no failure for the last run of %s and does not record who stopped it, "+
			"so a service refused a start because %s failed looks exactly like one somebody stopped; "+
			"only %s's own state tells the two apart", facts.Service.Name, down[0].Name, down[0].Name),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
	})
	return fmt.Sprintf("%s needs %s, which is %s, so recover %s first",
		facts.Service.Name, down[0].Name, down[0].State, down[0].Name), evidence, true
}

func serviceIsLooping(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	runtime := facts.Service.Runtime
	if runtime.Restarts == nil || *runtime.Restarts < CrashLoopRestarts {
		return "", nil, false
	}
	// A unit between attempts reads activating/auto-restart, which
	// ObserveService maps to inactive: the sub state is the only thing that
	// says it is looping right now, and it needs no window.
	looping := facts.Service.Sub == "auto-restart"
	changed := lastStateChange(runtime)
	if !looping {
		// This window crosses the two clocks: facts.Now is the server's and
		// the stamp is the node's, so a node whose clock has drifted can put a
		// recent change outside the window or an old one inside it. It is left
		// uncorrected because what it gates is narrow -- a unit actively
		// between attempts never reaches here, the sub state above answers it
		// without a window, so only a stale cumulative count is judged.
		//
		// The cost of getting it wrong is bounded on both sides. Reading a
		// live loop as failed proposes a restart, and two things still hold
		// after that: the cap on actions per target per hour, and the watch
		// step, which sees the service die again and hands over instead of
		// calling it recovered. Reading history as a live loop proposes the
		// crash-loop procedure, which restarts nothing at all.
		if changed == nil || facts.Now.Sub(*changed) > CrashLoopWindow {
			// A cumulative count with no recent state change is history, not a
			// live loop: NRestarts stays where it is until the unit starts
			// cleanly or somebody runs reset-failed.
			return "", nil, false
		}
	}
	evidence := []DiagnosisEvidence{{
		Fact: FactKeyServiceRestarts,
		Detail: fmt.Sprintf("systemd has restarted %s %d times since it last started cleanly, which is %d or more",
			facts.Service.Name, *runtime.Restarts, CrashLoopRestarts),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
	}, serviceStateEvidence(facts)}
	if changed != nil {
		evidence = append(evidence, DiagnosisEvidence{
			Fact: FactKeyServiceInactiveSince,
			Detail: fmt.Sprintf("its last state change was at %s by the node's own clock, inside the %s a restart count still means a live loop",
				changed.UTC().Format(time.RFC3339), ageWords(CrashLoopWindow)),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
			NodeClock:  changed,
		})
	}
	evidence = append(evidence, resultEvidence(facts)...)
	return fmt.Sprintf("%s is being restarted over and over on %s; restarting it again would only join in",
		facts.Service.Name, facts.NodeID), evidence, true
}

func serviceFailed(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	runtime := facts.Service.Runtime
	recorded := ValidServiceResult(runtime.Result) && runtime.Result != "success"
	if facts.Service.State != ServiceFailed && !(facts.Service.State == ServiceInactive && recorded) {
		return "", nil, false
	}
	evidence := []DiagnosisEvidence{serviceStateEvidence(facts)}
	if recorded {
		evidence = append(evidence, DiagnosisEvidence{
			Fact:       FactKeyServiceResult,
			Detail:     fmt.Sprintf("systemd recorded %q for the last run of %s", runtime.Result, facts.Service.Name),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		})
	} else {
		evidence = append(evidence, DiagnosisEvidence{
			Fact: FactKeyServiceResult,
			Detail: fmt.Sprintf("%s reported %s as failed and reported nothing about how the last run ended",
				facts.NodeID, facts.Service.Name),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		})
	}
	evidence = append(evidence, inactiveSinceEvidence(facts)...)
	evidence = append(evidence, restartEvidence(facts)...)
	return fmt.Sprintf("%s failed on %s and systemd recorded why", facts.Service.Name, facts.NodeID), evidence, true
}

// confirmedServiceGone is finding 6 of the real capture: systemd releases a
// cleanly stopped unit that is not enabled and that nothing references, so it
// drops out of the node's list entirely. A service an operator confirmed and
// the node no longer lists is therefore stopped, and the evidence says the
// list cannot tell that from the service having been removed.
func confirmedServiceGone(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	if facts.Service.State != ServiceAbsent || !(facts.Confirmed || facts.Service.Confirmed) {
		return "", nil, false
	}
	return fmt.Sprintf("%s no longer lists %s, which somebody confirmed runs there, so it is stopped",
			facts.NodeID, facts.Service.Name),
		[]DiagnosisEvidence{{
			Fact: FactKeyServiceMissing,
			Detail: fmt.Sprintf("%s no longer lists %s. systemd releases a cleanly stopped unit that is not enabled and "+
				"that nothing references, so from the node's list alone \"stopped\" and \"no longer installed\" "+
				"cannot be told apart", facts.NodeID, facts.Service.Name),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		}, {
			Fact:       FactKeyOperatorConfirmed,
			Detail:     fmt.Sprintf("an operator confirmed that %s runs on %s", facts.Service.Name, facts.NodeID),
			Origin:     OriginOperator,
			ObservedAt: facts.confirmedAt(),
		}}, true
}

func unconfirmedServiceAbsent(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	if facts.Service.State != ServiceAbsent {
		return "", nil, false
	}
	return fmt.Sprintf("%s does not list %s and nobody has confirmed that it runs there, so whether it is stopped or was never installed is not known",
			facts.NodeID, facts.Service.Name),
		[]DiagnosisEvidence{{
			Fact: FactKeyServiceAbsent,
			Detail: fmt.Sprintf("%s does not list %s. It may never have been installed, or it may have been stopped "+
				"cleanly and released by systemd, and nobody has confirmed which", facts.NodeID, facts.Service.Name),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		}}, true
}

func serviceStopped(facts ServiceFacts) (string, []DiagnosisEvidence, bool) {
	if facts.Service.State != ServiceInactive {
		return "", nil, false
	}
	evidence := []DiagnosisEvidence{serviceStateEvidence(facts), {
		Fact: FactKeyServiceResult,
		Detail: fmt.Sprintf("systemd records no failure for the last run of %s, and does not record who stopped it "+
			"or whether anybody did: an operator's systemctl stop, a program that exited cleanly on its own, "+
			"and a unit nobody has started since boot all read the same", facts.Service.Name),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
	}}
	evidence = append(evidence, inactiveSinceEvidence(facts)...)
	return fmt.Sprintf("%s is stopped on %s and systemd recorded no failure for its last run",
		facts.Service.Name, facts.NodeID), evidence, true
}

// ---- the evidence every verdict carries ----

// serviceContext is what rides under every verdict whatever decided it: the
// unit file state an operator reads, the note that a container carries fewer
// facts, and the heartbeat that says the node was answering at all.
func serviceContext(facts ServiceFacts, verdict ServiceDiagnosis) []DiagnosisEvidence {
	context := []DiagnosisEvidence{}
	if ValidServiceUnitFileState(facts.Service.Runtime.UnitFileState) {
		context = append(context, DiagnosisEvidence{
			Fact: FactKeyUnitFileState,
			Detail: fmt.Sprintf("the unit file is %s. A unit with no install section reports static whatever it is doing, "+
				"and a running service can report disabled, so this is something to read rather than to act on",
				facts.Service.Runtime.UnitFileState),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		})
	}
	if facts.Service.Kind == ServiceContainer {
		context = append(context, DiagnosisEvidence{
			Fact: FactKeyContainerDetail,
			Detail: fmt.Sprintf("%s is a container, and a container row carries none of the systemd properties: "+
				"how often it has been restarted, how its last run ended and since when it has been up are "+
				"not known for it", facts.Service.Name),
			Origin:     OriginInventory,
			ObservedAt: facts.seenAt(),
			AgeSeconds: facts.age(facts.seenAt()),
		})
	}
	if verdict != DiagnosisUnknown && !facts.AgentSeenAt.IsZero() {
		context = append(context, agentEvidence(facts))
	}
	return context
}

func serviceStateEvidence(facts ServiceFacts) DiagnosisEvidence {
	detail := fmt.Sprintf("%s last reported %s as %s", facts.NodeID, facts.Service.Name, facts.Service.State)
	if facts.Service.Sub != "" {
		detail += fmt.Sprintf(" (%s)", facts.Service.Sub)
	}
	return DiagnosisEvidence{
		Fact: FactKeyServiceState, Detail: detail, Origin: OriginInventory,
		ObservedAt: facts.seenAt(), AgeSeconds: facts.age(facts.seenAt()),
	}
}

func restartEvidence(facts ServiceFacts) []DiagnosisEvidence {
	if facts.Service.Runtime.Restarts == nil {
		return nil
	}
	return []DiagnosisEvidence{{
		Fact: FactKeyServiceRestarts,
		Detail: fmt.Sprintf("systemd has restarted %s %d times since it last started cleanly",
			facts.Service.Name, *facts.Service.Runtime.Restarts),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
	}}
}

func resultEvidence(facts ServiceFacts) []DiagnosisEvidence {
	if !ValidServiceResult(facts.Service.Runtime.Result) {
		return nil
	}
	return []DiagnosisEvidence{{
		Fact:       FactKeyServiceResult,
		Detail:     fmt.Sprintf("systemd recorded %q for the last run of %s", facts.Service.Runtime.Result, facts.Service.Name),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
	}}
}

func activeSinceEvidence(facts ServiceFacts) []DiagnosisEvidence {
	stamp := facts.Service.Runtime.ActiveEnterAt
	if stamp == nil {
		return nil
	}
	return []DiagnosisEvidence{{
		Fact: FactKeyServiceActiveSince,
		Detail: fmt.Sprintf("it entered active at %s, which is the node's own clock and not this server's",
			stamp.UTC().Format(time.RFC3339)),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
		NodeClock:  stamp,
	}}
}

func inactiveSinceEvidence(facts ServiceFacts) []DiagnosisEvidence {
	stamp := facts.Service.Runtime.InactiveEnterAt
	if stamp == nil {
		return nil
	}
	return []DiagnosisEvidence{{
		Fact: FactKeyServiceInactiveSince,
		Detail: fmt.Sprintf("it entered inactive at %s, which is the node's own clock and not this server's",
			stamp.UTC().Format(time.RFC3339)),
		Origin:     OriginInventory,
		ObservedAt: facts.seenAt(),
		AgeSeconds: facts.age(facts.seenAt()),
		NodeClock:  stamp,
	}}
}

func agentEvidence(facts ServiceFacts) DiagnosisEvidence {
	if facts.AgentSeenAt.IsZero() {
		return DiagnosisEvidence{
			Fact: FactKeyAgentLastSeen, Origin: OriginHeartbeat, ObservedAt: facts.Now,
			Detail: fmt.Sprintf("no agent has ever reported for %s", facts.NodeID),
		}
	}
	return DiagnosisEvidence{
		Fact:   FactKeyAgentLastSeen,
		Origin: OriginHeartbeat,
		Detail: fmt.Sprintf("the agent on %s last reported %s ago",
			facts.NodeID, ageWords(facts.Now.Sub(facts.AgentSeenAt))),
		ObservedAt: facts.AgentSeenAt,
		AgeSeconds: facts.age(facts.AgentSeenAt),
	}
}

func (f ServiceFacts) age(at time.Time) int {
	if at.IsZero() {
		return 0
	}
	return int(f.Now.Sub(at).Seconds())
}

func (f ServiceFacts) confirmedAt() time.Time {
	if f.Service.ConfirmedAt != nil {
		return *f.Service.ConfirmedAt
	}
	return f.seenAt()
}

func resourceFactKey(kind string) string {
	switch kind {
	case "inodes":
		return FactKeyDiskInodes
	case "memory":
		return FactKeyMemory
	default:
		return FactKeyDiskSpace
	}
}

// lastStateChange is the later of the two systemd timestamps, on the node's own
// clock. It is the only thing that says whether a cumulative restart count is
// about now.
func lastStateChange(runtime ServiceRuntime) *time.Time {
	switch {
	case runtime.ActiveEnterAt == nil:
		return runtime.InactiveEnterAt
	case runtime.InactiveEnterAt == nil:
		return runtime.ActiveEnterAt
	case runtime.InactiveEnterAt.After(*runtime.ActiveEnterAt):
		return runtime.InactiveEnterAt
	default:
		return runtime.ActiveEnterAt
	}
}

// serviceUnknowns names, in plain words, every question this reading leaves
// open. It is built for every verdict including running: an operator approving
// a recovery reads what is not known before they read what is.
func serviceUnknowns(facts ServiceFacts) []string {
	unknowns := []string{}
	runtime := facts.Service.Runtime
	if !runtime.Reported {
		if facts.Service.Kind == ServiceContainer {
			unknowns = append(unknowns, "a container carries none of the systemd properties, so how often it has been restarted and how its last run ended are not known")
		} else {
			unknowns = append(unknowns, "the node reported none of the systemd properties for this unit, so how often it has been restarted and how its last run ended are not known")
		}
	} else {
		if runtime.Restarts == nil {
			unknowns = append(unknowns, "systemd did not say how many times it has been restarted")
		}
		if !ValidServiceResult(runtime.Result) {
			unknowns = append(unknowns, "systemd did not say how the last run ended, which is not the same as saying it ended well")
		}
		if runtime.InactiveEnterAt == nil {
			unknowns = append(unknowns, "systemd reports no time for when it last went down: a unit that has never run has none, and systemd releases the state of a stopped unit nothing references")
		}
		if runtime.ActiveEnterAt == nil {
			unknowns = append(unknowns, "systemd reports no time for when it last came up")
		}
	}
	unknowns = append(unknowns, "systemd does not record who stopped a service, or whether anybody did")
	for _, dependency := range facts.Dependencies {
		if dependency.State == DependencyStateUnknown {
			unknowns = append(unknowns, fmt.Sprintf("%s needs %s and the node reported nothing about it, so whether it is up is not known",
				facts.Service.Name, dependency.Name))
		}
	}
	if len(facts.DependencyCycle) > 0 {
		named := slices.Clone(facts.DependencyCycle)
		sort.Strings(named)
		unknowns = append(unknowns, fmt.Sprintf("these units require each other in a circle, so there is no order to recover them in: %s",
			strings.Join(named, ", ")))
	}
	return unknowns
}

// ---- resolving what a service needs ----

// ServiceGraph is what the node reported about its own units and mounts. A
// dependency is resolved against it and against nothing else: a required unit
// the node did not report is unknown, never down, because reading it as down
// would send an operator at a unit nobody said anything about.
type ServiceGraph struct {
	// Services is every unit the node's list carried, by unit name. The names
	// are the full unit names systemd prints, so nothing here appends
	// ".service" to a .target or a .mount.
	Services      map[string]NodeService
	ServicesKnown bool
	// Mounts is every path the node reported mounted. MountsKnown is false
	// when the node reported no mount table, which is not an empty one.
	Mounts      map[string]bool
	MountsKnown bool
}

// ResolveDependencies answers with the services and mounts this one needs, in
// the order they have to come back in, and the units of a cycle when the
// reported edges hold one.
//
// The order is a post-order walk over the reported Requires= edges, so the
// thing at the bottom of a chain comes first: that is the first thing that is
// not up, and it is where a recovery starts. The walk reads only units the
// node reported, is capped at MaxDependencyDepth, and reports a cycle as a
// cycle rather than looping or silently dropping a unit -- in which case the
// order falls back to the order the node reported.
func ResolveDependencies(service NodeService, graph ServiceGraph) ([]DependencyState, []string) {
	ordered, cycle := walkDependencies(service, graph)
	if len(cycle) > 0 {
		ordered = slices.Clone(service.DependsOn)
	}
	dependencies := make([]DependencyState, 0, len(ordered)+len(service.NeedsMounts))
	for _, unit := range ordered {
		dependencies = append(dependencies, serviceDependency(unit, graph))
	}
	for _, path := range service.NeedsMounts {
		dependencies = append(dependencies, mountDependency(path, graph))
	}
	return dependencies, cycle
}

// walkDependencies is the post-order walk, bounded and cycle-aware.
func walkDependencies(service NodeService, graph ServiceGraph) ([]string, []string) {
	ordered, seen, onPath, cycle := []string{}, map[string]bool{}, map[string]bool{}, []string(nil)
	var visit func(name string, depth int)
	visit = func(name string, depth int) {
		if depth > MaxDependencyDepth || seen[name] {
			return
		}
		if onPath[name] {
			if !slices.Contains(cycle, name) {
				cycle = append(cycle, name)
			}
			return
		}
		onPath[name] = true
		for _, next := range graph.Services[name].DependsOn {
			visit(next, depth+1)
		}
		onPath[name] = false
		seen[name] = true
		ordered = append(ordered, name)
	}
	onPath[service.Name] = true
	for _, unit := range service.DependsOn {
		visit(unit, 1)
	}
	if len(cycle) > 0 {
		// Name the service itself when it is part of the circle, so the
		// message reads as the circle it is rather than as one unit in it.
		for _, unit := range service.DependsOn {
			if slices.Contains(cycle, unit) || graphRequires(graph, unit, service.Name) {
				if !slices.Contains(cycle, service.Name) {
					cycle = append(cycle, service.Name)
				}
				if !slices.Contains(cycle, unit) {
					cycle = append(cycle, unit)
				}
			}
		}
	}
	if len(ordered) > MaxDependencyDepth {
		ordered = ordered[:MaxDependencyDepth]
	}
	return ordered, cycle
}

func graphRequires(graph ServiceGraph, unit, wanted string) bool {
	return slices.Contains(graph.Services[unit].DependsOn, wanted)
}

func serviceDependency(unit string, graph ServiceGraph) DependencyState {
	reported, ok := graph.Services[unit]
	if !ok || !graph.ServicesKnown || reported.State == ServiceStateUnknown {
		return DependencyState{Kind: "service", Name: unit, State: DependencyStateUnknown}
	}
	return DependencyState{
		Kind: "service", Name: unit, State: string(reported.State),
		Down: reported.State != ServiceActive,
	}
}

func mountDependency(path string, graph ServiceGraph) DependencyState {
	switch {
	case !graph.MountsKnown:
		return DependencyState{Kind: "mount", Name: path, State: DependencyStateUnknown}
	case graph.Mounts[path]:
		return DependencyState{Kind: "mount", Name: path, State: DependencyStateMounted}
	default:
		return DependencyState{Kind: "mount", Name: path, State: DependencyStateNotMounted, Down: true}
	}
}
