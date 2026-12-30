package domain

import (
	"fmt"
	"sort"
	"time"
)

// The plan.
//
// One protection group, read from what an operator has written down about it,
// becomes one procedure a person can read in full, dry-run, and run. Nothing
// here reads a store or a network: the API gathers the records, this decides,
// and the same input gives the same procedure -- which is what lets a dry run
// and a real run be compared, and what makes every rule below testable without
// a controller, a database or a host in front of it.
//
// Two things it refuses to do. It never writes a step that would let the
// recovery side write without a fence on every path into it, and it never
// produces a plan at all for a group that cannot be fenced. The first is held
// by the same check that holds a hand-written procedure, over this procedure's
// own steps, so the generator has no privilege. The second is the honest
// answer to a group whose old primary cannot be stopped from writing: there is
// no failover, and the page says why.

// FailoverKind is which of the three procedures over one group this is.
const (
	// PlanFailover is the disaster: the primary side is gone or unreachable,
	// and what it had that the recovery side does not is lost.
	PlanFailover = "failover"
	// PlanPlannedSwitch is the same road with no disaster on it: everything is
	// stopped cleanly first and nothing is lost, which is a condition of going
	// on rather than a hope.
	PlanPlannedSwitch = "planned-switch"
	// PlanFailback is the way home, which is not a rewind. The old side is
	// rebuilt as a standby from the side that took over, catches up, and only
	// then is switched back.
	PlanFailback = "failback"
)

// PlanKinds are the three, in the order a console offers them.
func PlanKinds() []string { return []string{PlanFailover, PlanPlannedSwitch, PlanFailback} }

// Gap severities.
const (
	// GapBlocking is something that makes this plan impossible. A plan with
	// one is not offered.
	GapBlocking = "blocking"
	// GapWarning is something an operator should close and that does not stop
	// the plan being run.
	GapWarning = "warning"
)

// Gap codes. Each is one thing an operator can act on, and each has one
// sentence saying how to close it.
const (
	GapNoRecoverySite       = "no-recovery-site"
	GapNoMembers            = "no-members"
	GapMemberSiteUnknown    = "member-site-unknown"
	GapCannotFence          = "cannot-fence"
	GapActuatorMissing      = "actuator-missing"
	GapActuatorUnreported   = "actuator-unreported"
	GapActionNotDeclared    = "action-not-declared"
	GapClusterIdentity      = "cluster-identity-unknown"
	GapNoStandby            = "standby-unknown"
	GapStandbyBehind        = "standby-behind"
	GapNoLossUnprovable     = "no-loss-unprovable"
	GapStandbyNotConnected  = "standby-not-connected"
	GapControllerUnproven   = "controller-unproven"
	GapNoDeclarers          = "no-declarers"
	GapAddressNotDeclared   = "address-not-declared"
	GapAddressAmbiguous     = "address-ambiguous"
	GapAddressHeldOnOldSide = "address-held-on-the-old-side"
	GapTrafficUnset         = "traffic-unset"
	GapNoServiceCheck       = "no-service-check"
	GapEngineHasNoPromotion = "engine-has-no-promotion"
	GapRebuildRequired      = "rebuild-required"
	GapCapacityUnknown      = "capacity-unknown"
	GapKloudViewOnThisSite  = "kloudview-on-this-site"
	GapDependencyNotReady   = "dependency-not-ready"
	GapNobodyTold           = "nobody-told"
)

// FailoverGap is one thing this plan cannot do, or cannot check, and what
// would close it.
type FailoverGap struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	// Subject is what the gap is about: a node, a service, a source, or the
	// group itself.
	Subject string `json:"subject"`
	Problem string `json:"problem"`
	// Close is what an operator does about it. Every gap has one, even where
	// it is "nothing here can close this": a gap with no next step is a screen
	// that tells somebody off.
	Close string `json:"close"`
	// Standing says this gap is on every plan of its kind for ever, because it
	// states something this product does not read or does not do, rather than
	// something an operator left undone. It is still shown on the plan, and it
	// is not what a readiness verdict is made of.
	//
	// Without the distinction every group in the fleet read "a switchover
	// could run, with things its own plan says are still open" and was told to
	// go and close them, on a plan where two of them cannot be closed by
	// anybody -- the same shape of bug as a gap whose own check could never
	// clear it, one layer up.
	Standing bool `json:"standing,omitempty"`
}

// FailoverStepState is where the group is if the run stops after one step.
//
// This exists because a recovery that stops half way through is the ordinary
// case and not the exception, and the one thing the person in front of the
// screen needs then is what is true now and what they must not do next.
type FailoverStepState struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	// After is the group's state if the run stops here.
	After string `json:"after"`
	// Safe and Unsafe are what may and may not be done from that state.
	Safe   string `json:"safe"`
	Unsafe string `json:"unsafe"`
	// NoUndo marks the step after which there is no simple way back: the
	// recovery side has accepted writes, and going home is a failback with its
	// own data loss rather than an undo.
	NoUndo bool `json:"noUndo"`
}

// GroupDependency is another group this one needs first, such as the group
// that carries DNS or authentication. It is one way round: a shared base goes
// first, and a plan that would run them the other way is refused.
type GroupDependency struct {
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	// Why is how this server knows: the dependency an operator wrote down.
	Why string `json:"why"`
	// Ready is whether that group is where it needs to be before this one
	// moves, and Reason why not.
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

// AgentStanding is what this server knows about one node's agent, for the plan.
type AgentStanding struct {
	// Known is whether this node has an agent at all.
	Known bool
	// Online is whether it is being heard from now.
	Online bool
	// LastSeen is when it was last heard, zero for never.
	LastSeen time.Time
	// HasActuator and HasRunbook are the capabilities it reports.
	HasActuator bool
	HasRunbook  bool
}

// ControllerStanding is what this server knows about one node's management
// controller.
type ControllerStanding struct {
	// Recorded is whether a controller is written down for this node at all.
	Recorded bool
	// Proven is whether a check has ever shown the controller answers, its
	// certificate is accepted, its login works and it belongs to this server.
	// A controller nobody has checked is not a fence anybody can rely on.
	Proven bool
	// Reason is what the last check said, where it was not proven.
	Reason string
	// CredentialReadable is whether the server can read the controller's login
	// file. False is a fence that will be refused on the night.
	CredentialReadable bool
	CredentialReason   string
}

// PlanInput is everything a plan is read from.
type PlanInput struct {
	Kind  string
	Group ProtectionGroup
	// Members are the group's services, in no particular order. The plan
	// orders them.
	Members []ProtectionMember
	// PrimarySideNodes are the member nodes at the group's primary site and
	// RecoverySideNodes those at its recovery site. UnplacedNodes are member
	// nodes at neither, which is a member whose site nobody has said.
	PrimarySideNodes  []string
	RecoverySideNodes []string
	UnplacedNodes     []string
	// NodeNames is what an operator calls each node, for the words on a page.
	NodeNames map[string]string
	// Reports is the latest recovery evidence per node, Actuators what each
	// host's privileged helper allows, Agents each agent's standing and
	// Controllers each node's management controller.
	Reports     map[string]ProtectionReport
	Actuators   map[string]ActuatorDeclaration
	Agents      map[string]AgentStanding
	Controllers map[string]ControllerStanding
	// Traffic is the group's traffic settings, nil where none are written.
	Traffic *TrafficSwitch
	// Checks are the service checks this server holds, from either side.
	Checks []ServiceCheck
	// Attesters is how many people hold the grant to say at a rack that a
	// server is off. Two is what an attested fence needs, so a group with
	// fewer and no other way to fence cannot be fenced at all.
	Attesters int
	// Declarers is how many people could declare a disaster for this group
	// right now.
	Declarers int
	// Loss is what ReadExpectedLoss said at this same moment.
	Loss ExpectedLoss
	// DependsOn are the groups this one needs first.
	DependsOn []GroupDependency
	// KloudViewSiteID is the site this server itself runs at, where somebody
	// has said. A failover of a group whose primary site is this one is a
	// failover KloudView may not be there for.
	KloudViewSiteID string
	// Drill is whether the declaration this plan is being read against marks a
	// drill. It changes nothing the plan does and only the word it writes --
	// which matters most on the by-hand copy, the one artefact somebody reads
	// when KloudView is gone and cannot check anything else against a screen.
	Drill bool
	// Declared is whether there is a live declaration to read this plan
	// against at all. A plan can be read before anybody has declared
	// anything, and with Drill false by default such a plan said REAL --
	// a claim nobody had made. It is reachable: marking a drill changes
	// neither the procedure nor its fingerprint, so a by-hand copy printed
	// before declaring stays valid afterwards, and somebody could carry a
	// sheet headed REAL through a drill every screen was calling DRILL.
	Declared bool
	Now      time.Time
}

// FailoverPlan is one group's procedure, its gaps, and what each step leaves
// behind.
type FailoverPlan struct {
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	Kind      string `json:"kind"`
	// Drill and DrillWords are whether this plan was read against a declaration
	// marking a drill, and the word for it. A plan read with no declaration
	// behind it says REAL, which is the safe way round: somebody reading a
	// paper copy with no marking on it treats it as real.
	Drill      bool   `json:"drill"`
	DrillWords string `json:"drillWords"`
	// Fenceable is whether every server that could still be writing this
	// group's data can be stopped from writing. False means there is no plan,
	// and NotFenceable says why in words.
	Fenceable    bool   `json:"fenceable"`
	NotFenceable string `json:"notFenceable,omitempty"`
	// Runnable is whether this plan could be run now: fenceable, and with no
	// blocking gap left open.
	Runnable          bool                `json:"runnable"`
	PrimarySiteID     string              `json:"primarySiteId"`
	RecoverySiteID    string              `json:"recoverySiteId,omitempty"`
	PrimarySideNodes  []string            `json:"primarySideNodes"`
	RecoverySideNodes []string            `json:"recoverySideNodes"`
	TargetIDs         []string            `json:"targetIds"`
	FenceRequired     []string            `json:"fenceRequired"`
	Procedure         []RunbookStep       `json:"procedure"`
	States            []FailoverStepState `json:"states"`
	Gaps              []FailoverGap       `json:"gaps"`
	Loss              ExpectedLoss        `json:"loss"`
	DependsOn         []GroupDependency   `json:"dependsOn"`
	// RTOMinutes and RPOMinutes are what this group committed to, repeated
	// here because they are what the record is measured against.
	RTOMinutes *int `json:"rtoMinutes,omitempty"`
	RPOMinutes *int `json:"rpoMinutes,omitempty"`
	// ByHand is this plan as numbered instructions somebody can follow with no
	// KloudView at all, because KloudView may be on the site that was lost.
	ByHand      []string  `json:"byHand"`
	GeneratedAt time.Time `json:"generatedAt"`
}

// Blocking is every gap that makes this plan impossible.
func (p FailoverPlan) Blocking() []FailoverGap {
	blocking := []FailoverGap{}
	for _, gap := range p.Gaps {
		if gap.Severity == GapBlocking {
			blocking = append(blocking, gap)
		}
	}
	return blocking
}

// PlanSides is the side a procedure stops and the side it starts. A failback
// runs the other way: the recovery side is where the group is now.
func PlanSides(kind string, primarySide, recoverySide []string) (stopping, starting []string) {
	if kind == PlanFailback {
		return recoverySide, primarySide
	}
	return primarySide, recoverySide
}

// BuildFailoverPlan is the whole of it.
func BuildFailoverPlan(input PlanInput) FailoverPlan {
	plan := FailoverPlan{
		GroupID: input.Group.ID, GroupName: input.Group.Name, Kind: input.Kind,
		PrimarySiteID: input.Group.PrimarySiteID, RecoverySiteID: input.Group.RecoverySiteID,
		PrimarySideNodes: sortedCopy(input.PrimarySideNodes), RecoverySideNodes: sortedCopy(input.RecoverySideNodes),
		Procedure: []RunbookStep{}, States: []FailoverStepState{}, Gaps: []FailoverGap{},
		Loss: input.Loss, DependsOn: input.DependsOn, RTOMinutes: input.Group.RTOMinutes,
		RPOMinutes: input.Group.RPOMinutes, ByHand: []string{}, GeneratedAt: input.Now,
	}
	stopping, starting := PlanSides(input.Kind, input.PrimarySideNodes, input.RecoverySideNodes)
	plan.FenceRequired = sortedCopy(stopping)
	plan.TargetIDs = sortedCopy(append(append([]string{}, stopping...), starting...))

	plan.Gaps = append(plan.Gaps, planShapeGaps(input, stopping, starting)...)
	plan.Gaps = append(plan.Gaps, planFenceGaps(input, stopping)...)
	plan.Gaps = append(plan.Gaps, planPromoteGaps(input, starting)...)
	plan.Gaps = append(plan.Gaps, planTrafficGaps(input, stopping, starting)...)
	plan.Gaps = append(plan.Gaps, planStandingGaps(input)...)

	plan.Fenceable, plan.NotFenceable = fenceable(input, stopping)
	if plan.Fenceable {
		plan.Procedure = buildProcedure(input, stopping, starting)
		plan.States = stepStates(input, plan.Procedure)
	}
	plan.Drill, plan.DrillWords = input.Drill, PlanMarkWords(input.Declared, input.Drill)
	plan.ByHand = byHand(input, plan)
	sort.SliceStable(plan.Gaps, func(i, j int) bool {
		if plan.Gaps[i].Severity != plan.Gaps[j].Severity {
			return plan.Gaps[i].Severity == GapBlocking
		}
		if plan.Gaps[i].Code != plan.Gaps[j].Code {
			return plan.Gaps[i].Code < plan.Gaps[j].Code
		}
		return plan.Gaps[i].Subject < plan.Gaps[j].Subject
	})
	plan.Runnable = plan.Fenceable && len(plan.Blocking()) == 0 && len(plan.Procedure) > 0
	// The generator holds no privilege. Its own procedure goes through exactly
	// the check a hand-written one goes through, and a plan that failed it
	// would be a bug in this file rather than something to run.
	for _, violation := range append(UnfencedWrites(plan.Procedure), UnapprovedChanges(plan.Procedure)...) {
		plan.Runnable = false
		plan.Gaps = append(plan.Gaps, FailoverGap{
			Code: GapCannotFence, Severity: GapBlocking, Subject: violation.Name,
			Problem: "this plan was generated with a step that would get round the rule against two writers: " + violation.Reason,
			Close: "this is a fault in KloudView and not in your configuration. Do not run it, and report it with " +
				"this group's id",
		})
	}
	return plan
}

// ---- the gaps ----

// planShapeGaps is everything wrong with the group itself.
func planShapeGaps(input PlanInput, stopping, starting []string) []FailoverGap {
	gaps := []FailoverGap{}
	if input.Group.RecoverySiteID == "" {
		gaps = append(gaps, FailoverGap{
			Code: GapNoRecoverySite, Severity: GapBlocking, Subject: input.Group.ID,
			Problem: "this group has no recovery site, so there is nowhere for it to come back",
			Close:   "choose a recovery site on the group, and put the nodes that would carry it into that site",
		})
	}
	if len(input.Members) == 0 {
		gaps = append(gaps, FailoverGap{
			Code: GapNoMembers, Severity: GapBlocking, Subject: input.Group.ID,
			Problem: "this group has no member services, so there is nothing to bring back",
			Close:   "add the services that fail over together, each with the order it has to start in",
		})
	}
	for _, node := range sortedCopy(input.UnplacedNodes) {
		gaps = append(gaps, FailoverGap{
			Code: GapMemberSiteUnknown, Severity: GapBlocking, Subject: node,
			Problem: fmt.Sprintf("%s carries a member of this group and is in neither its primary nor its recovery site, "+
				"so nothing says which side of this failover it is on", input.name(node)),
			Close: "put this node into one of the two sites. A failover that guessed which side a node was on could " +
				"fence the wrong one",
		})
	}
	if len(starting) == 0 && input.Group.RecoverySiteID != "" {
		gaps = append(gaps, FailoverGap{
			Code: GapNoMembers, Severity: GapBlocking, Subject: input.Group.RecoverySiteID,
			Problem: "no member of this group is on a node at its recovery site, so there is nothing there to start",
			Close:   "add the recovery side's services to this group, each with its start order",
		})
	}
	if len(stopping) == 0 {
		gaps = append(gaps, FailoverGap{
			Code: GapNoMembers, Severity: GapBlocking, Subject: input.Group.PrimarySiteID,
			Problem: "no member of this group is on a node at the side this procedure would stop",
			Close:   "add the side's services to this group",
		})
	}
	if input.Declarers < 1 {
		gaps = append(gaps, FailoverGap{
			Code: GapNoDeclarers, Severity: GapBlocking, Subject: input.Group.ID,
			Problem: "nobody on this group's list of people who may declare a disaster could declare one today: the " +
				"list is empty, or everybody on it has left or been disabled",
			Close: "put people who will be reachable at night on the list. Whoever holds " + DeclareAuthority +
				" can change it, and nobody can add themselves",
		})
	}
	if input.KloudViewSiteID != "" && input.KloudViewSiteID == input.Group.PrimarySiteID && input.Kind != PlanFailback {
		gaps = append(gaps, FailoverGap{
			Code: GapKloudViewOnThisSite, Severity: GapWarning, Subject: input.KloudViewSiteID,
			Problem: "KloudView itself runs at this group's primary site. A disaster that takes that site takes " +
				"KloudView with it, and none of this plan can be run from here",
			Close: "download this plan and keep it where the site's loss cannot reach it, and read the by-hand " +
				"steps. Running KloudView itself at the recovery site, with the credential directory copied there, " +
				"is the other half and is a decision for you",
		})
	}
	for _, dependency := range input.DependsOn {
		if dependency.Ready {
			continue
		}
		// A shared base goes first, and this is where a wrong order is refused.
		// Not a warning: an application brought up against a half-moved
		// directory answers and rejects every login, which is worse than being
		// down because it looks like being up.
		gaps = append(gaps, FailoverGap{
			Code: GapDependencyNotReady, Severity: GapBlocking, Subject: dependency.GroupID,
			Problem: fmt.Sprintf("%s needs %s in place first, and it is not: %s",
				input.Group.Name, dependency.GroupName, dependency.Reason),
			Close: "fail that group over first and wait for its service to be proven, then come back here. If it " +
				"does not actually have to go first, take it off this group's list of what it depends on",
		})
	}
	gaps = append(gaps, FailoverGap{
		Code: GapCapacityUnknown, Severity: GapWarning, Subject: input.Group.ID, Standing: true,
		Problem: "whether the recovery side has the memory, the disk and the connections to carry this group's real " +
			"load is not something this product reads",
		Close: "run a drill under load, and read the recovery side's own figures on the fleet screen while it runs",
	})
	// Nobody downstream is told. This server does deliver notifications, but
	// only the readiness alert path reaches that machinery; no step this
	// planner emits is a notify step, and the one that a hand-written
	// procedure can carry checks its routes exist and sends to none of them.
	// So the whole of this plan can run, moving a core banking service
	// between sites, without one message leaving the building. That is worth
	// a line on the page somebody approves rather than a surprise on the day.
	// Standing, because no setting closes it: it is what this product does
	// not do, and a warning nobody can close would otherwise hold readiness
	// at needs-work for ever.
	gaps = append(gaps, FailoverGap{
		Code: GapNobodyTold, Severity: GapWarning, Subject: input.Group.ID, Standing: true,
		Problem: "nothing in this plan tells anybody it is happening. The people who answer for the service, the " +
			"desk that takes the calls and whoever watches the alerts find out only by being told by hand or by " +
			"noticing",
		Close: "write down who is told and by whom before the first step, and tell them yourself. Alerting on this " +
			"server covers readiness, not a switchover",
	})
	return gaps
}

// planFenceGaps is everything that would stop a side being stopped from
// writing.
func planFenceGaps(input PlanInput, stopping []string) []FailoverGap {
	gaps := []FailoverGap{}
	for _, node := range sortedCopy(stopping) {
		agent := input.Agents[node]
		declaration, reported := input.Actuators[node]
		controller := input.Controllers[node]
		if !agent.HasActuator {
			gaps = append(gaps, FailoverGap{
				Code: GapActuatorMissing, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s has no KloudView actuator, so its services cannot be held down from here. "+
					"Its power, or two people at the rack, is the only way this side is fenced", input.name(node)),
				Close: ActuatorInstallInstruction,
			})
		} else if !reported {
			gaps = append(gaps, FailoverGap{
				Code: GapActuatorUnreported, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s has an actuator and has not said what its declaration allows, so this plan "+
					"cannot tell whether the services it would hold down are declared", input.name(node)),
				Close: "run " + ActuatorCheckCommand + " on that host and read what it prints. An agent too old to " +
					"report its declaration says nothing here, which is not the same as a host that allows nothing",
			})
		} else {
			for _, member := range membersOn(input.Members, node) {
				if refusal := declaration.Allows("service.fence", member.Service); refusal != "" {
					gaps = append(gaps, FailoverGap{
						Code: GapActionNotDeclared, Severity: GapWarning, Subject: node + "/" + member.Service,
						Problem: fmt.Sprintf("%s will not hold %s down: %s", input.name(node), member.Service, refusal),
						Close:   "allow a fence of it in " + declarationPath + " on that host, or accept that this side is fenced by its power or by two people",
					})
				}
			}
		}
		if !controller.Recorded {
			gaps = append(gaps, FailoverGap{
				Code: GapControllerUnproven, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s has no management controller recorded, so its power cannot be cut from here", input.name(node)),
				Close:   "record one and run a check on it. The check is what proves the address, the certificate, the login and the match to the server",
			})
		} else if !controller.Proven {
			gaps = append(gaps, FailoverGap{
				Code: GapControllerUnproven, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s's management controller has not been proven to answer and to belong to it: %s",
					input.name(node), controller.Reason),
				Close: "run a check on it now. A controller nobody has checked is not a fence anybody can rely on at night",
			})
		} else if !controller.CredentialReadable {
			gaps = append(gaps, FailoverGap{
				Code: GapControllerUnproven, Severity: GapBlocking, Subject: node,
				Problem: fmt.Sprintf("%s's controller login cannot be read: %s", input.name(node), controller.CredentialReason),
				Close:   "fix the file, as docs/disaster-switch.md sets out, and run a check on the controller",
			})
		}
	}
	if input.Attesters < FenceAttestationsWanted {
		gaps = append(gaps, FailoverGap{
			Code: GapCannotFence, Severity: GapWarning, Subject: input.Group.ID,
			Problem: fmt.Sprintf("%d people hold the grant to record at a rack that a server is off, and two are "+
				"needed. Two people's word is the last way a fence is settled, and tonight it is not available", input.Attesters),
			Close: "give " + PowerFencingAttestGrant + " to at least two people who will be reachable at night",
		})
	}
	return gaps
}

// planPromoteGaps is everything that would stop the recovery side coming up.
func planPromoteGaps(input PlanInput, starting []string) []FailoverGap {
	gaps := []FailoverGap{}
	onStartingSide := map[string]bool{}
	for _, node := range starting {
		onStartingSide[node] = true
	}
	// A recovery-side host that has an actuator and has not said what it allows
	// is the one silence this plan reads past everywhere else, and the one
	// place where reading past it changes the procedure instead of only the
	// warnings. The promote is still planned, because a host that has said
	// nothing is not a host that said no -- but the address move is not, and
	// nothing else here says why. A plan that promotes a standby and leaves
	// every client pointed at the old host is not a failover, and an operator
	// reading a procedure with no address move in it has no way to tell that
	// from a group whose clients were never going to reach it by an address.
	//
	// It stays a warning. A group that moves its customers by DNS or by a
	// traffic switch has no address to declare, and this product cannot tell
	// the two apart; what it can do is say so in one sentence.
	for _, node := range sortedCopy(starting) {
		if !input.Agents[node].HasActuator {
			continue // planStandingGaps says what a host with no actuator costs.
		}
		if _, reported := input.Actuators[node]; reported {
			continue
		}
		gaps = append(gaps, FailoverGap{
			Code: GapActuatorUnreported, Severity: GapWarning, Subject: node,
			Problem: fmt.Sprintf("%s has an actuator and has not said what its declaration allows. This plan cannot "+
				"tell whether the promote it would send is declared there, and it adds no service address on that "+
				"host: a procedure with no address move promotes the standby and leaves clients reaching the old "+
				"one", input.name(node)),
			Close: "run " + ActuatorCheckCommand + " on that host and read what it prints. An agent too old to " +
				"report its declaration says nothing here, which is not a host that allows nothing. If this group's " +
				"clients do not reach it by an address, there is nothing to add and this plan is complete",
		})
	}
	promotable := 0
	for _, source := range sortedSources(input.Group.Sources) {
		if !source.Kind.IsReplication() || !onStartingSide[source.NodeID] {
			continue
		}
		if source.Kind == SourceMySQLReplication {
			// Promotion does not exist in the actuator for these engines, and
			// this product will not pretend it does. docs/actuator.md lists
			// every action; there is no mysql.promote, and writing one that
			// ran a statement nobody had proved on a real server would be
			// worse than refusing.
			gaps = append(gaps, FailoverGap{
				Code: GapEngineHasNoPromotion, Severity: GapBlocking, Subject: source.NodeID + "/" + source.Name,
				Problem: "this group's data is protected by MySQL or MariaDB replication, and KloudView cannot promote " +
					"a replica of either. The actuator has no such action, and nothing here will run a promotion it has " +
					"not proved on a real server",
				Close: "promote this replica by hand, as your DBA's procedure says, and use this plan for the rest: " +
					"the fence, the address, the traffic and the proof. Or move this group to PostgreSQL replication, " +
					"which this product does promote",
			})
			continue
		}
		identity, ok := clusterIdentity(input.Reports, source)
		if !ok {
			gaps = append(gaps, FailoverGap{
				Code: GapClusterIdentity, Severity: GapBlocking, Subject: source.NodeID + "/" + source.Name,
				Problem: "this cluster's own system identifier has not reached KloudView, and a promote names it so " +
					"that it cannot run on a host that merely answered",
				Close: "check that the node's /etc/kloudview/protection.json names this cluster and that the agent can " +
					"read it, then wait for its next round. docs/dr-protection.md says what the agent needs",
			})
			continue
		}
		declaration, reported := input.Actuators[source.NodeID]
		if reported {
			if refusal := declaration.Allows("postgres.promote", source.Name); refusal != "" {
				gaps = append(gaps, FailoverGap{
					Code: GapActionNotDeclared, Severity: GapBlocking, Subject: source.NodeID + "/" + source.Name,
					Problem: fmt.Sprintf("%s will not promote %s: %s", input.name(source.NodeID), source.Name, refusal),
					Close:   "add the cluster, with its system identifier " + identity + ", to " + declarationPath + " on that host",
				})
				continue
			}
		}
		standby, connected, found := standbyStanding(input.Reports, source)
		switch {
		case !found && input.Kind == PlanFailback:
			// The honest half of a failback. Going home is not a rewind: the
			// old primary has to become a standby of the side that took over,
			// and getting it there means either pg_rewind or a fresh base
			// backup. Both of those destroy what is on it, which is the only
			// remaining copy of whatever was lost in the failover.
			//
			// This product does not do that. Not because it would be hard, but
			// because the one command that would make a failback automatic is
			// the one command that destroys the evidence of what the failover
			// cost, and a product that ran it would be deciding, on its own,
			// that nobody needs to look at the old primary again. Handing it to
			// a DBA is slower and is the right answer.
			gaps = append(gaps, FailoverGap{
				Code: GapRebuildRequired, Severity: GapBlocking, Subject: source.NodeID + "/" + source.Name,
				Problem: "this cluster is not a standby of the side the group is on now, so there is nothing here to " +
					"catch up and switch back to. A failback is not a rewind of the failover: the old primary has to be " +
					"rebuilt as a standby of the new one first, and KloudView does not do that",
				Close: "have your DBA rebuild it, with pg_rewind or a fresh base backup, and keep a copy of its data " +
					"directory first. Both of those throw away whatever this server had that the new primary does not, " +
					"which is the only record of what the failover cost. When it is a standby and connected, come back " +
					"here: from that point this plan is the whole of the way home",
			})
			continue
		case !found:
			gaps = append(gaps, FailoverGap{
				Code: GapNoStandby, Severity: GapBlocking, Subject: source.NodeID + "/" + source.Name,
				Problem: "this cluster does not say it is a standby, so there is nothing here to promote. A cluster " +
					"that is already a primary is either where this group is now or a second writer",
				Close: "read the group's recovery evidence. If this side is already a primary, this is not the " +
					"procedure you want",
			})
			continue
		case !connected:
			gaps = append(gaps, FailoverGap{
				Code: GapStandbyNotConnected, Severity: GapWarning, Subject: source.NodeID + "/" + source.Name,
				Problem: "this standby is not connected to its primary, so how much was written after it was cut off " +
					"cannot be read from here",
				Close: "read the loss figures beside this plan before anybody approves. On a disaster day this is " +
					"often the truth and not a fault",
			})
		}
		_ = standby
		promotable++
	}
	if promotable == 0 && len(gaps) == 0 {
		gaps = append(gaps, FailoverGap{
			Code: GapNoStandby, Severity: GapBlocking, Subject: input.Group.ID,
			Problem: "this group declares nothing that replicates onto the side it would come up on, so there is no " +
				"copy of its data there to promote",
			Close: "declare what protects this group's data, and on which node, on the group's own screen",
		})
	}
	if input.Loss.OverRPO {
		gaps = append(gaps, FailoverGap{
			Code: GapStandbyBehind, Severity: GapWarning, Subject: input.Group.ID,
			Problem: input.Loss.Summary,
			Close: "this plan stops before the promote and asks a person when the standby is further behind than " +
				"this group's recovery point allows. Whoever answers is deciding to lose that much",
		})
	}
	// A planned switch promises nothing lost, and on this group's evidence it
	// cannot keep that promise. Said here rather than only at the step,
	// because the step runs after the fence: without this, a planned switch of
	// an asynchronous pair takes the service down and then asks a person
	// whether to accept a loss. Nobody should learn that mid-outage.
	if input.Kind == PlanPlannedSwitch {
		if refusal := NoLossUnproven(input.Loss); refusal != "" {
			gaps = append(gaps, FailoverGap{
				Code: GapNoLossUnprovable, Severity: GapWarning, Subject: input.Group.ID,
				Problem: "a planned switch of this group cannot be shown to lose nothing: " + refusal,
				Close: "make this group's replication synchronous before a switch that must lose nothing, so its " +
					"primary does not acknowledge a commit until the recovery side has it. Otherwise this plan " +
					"stops before the promote and whoever answers is accepting whatever the primary had not sent",
			})
		}
	}
	return gaps
}

// planTrafficGaps is everything that would stop customers reaching the
// recovery side, or stop anybody proving they do.
func planTrafficGaps(input PlanInput, stopping, starting []string) []FailoverGap {
	gaps := []FailoverGap{}
	gaps = append(gaps, planAddressHeldGaps(input, stopping, starting)...)
	if input.Traffic == nil {
		gaps = append(gaps, FailoverGap{
			Code: GapTrafficUnset, Severity: GapWarning, Subject: input.Group.ID,
			Problem: "this group has no traffic settings, so nothing here moves customers to the recovery side",
			Close: "write the traffic switch for this group, naming the resolvers your customers use. Without it the " +
				"move is yours to make, and this plan says so where it would have made it",
		})
	}
	for _, node := range sortedCopy(starting) {
		declaration, reported := input.Actuators[node]
		if !reported {
			continue
		}
		switch len(declaration.Addresses) {
		case 0:
			gaps = append(gaps, FailoverGap{
				Code: GapAddressNotDeclared, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s declares no service address, so this plan adds none there, and %s",
					input.name(node), noAddressProbeWords),
				Close: "add the service address, with its interface, to " + declarationPath + " on that host, if this " +
					"group's clients reach it by one. Where this group's clients are moved some other way -- a name, " +
					"a load balancer, anything an agent cannot see -- nothing this product runs will notice the old " +
					"host still serving, and only the people who know that can weigh it",
			})
		case 1:
		default:
			gaps = append(gaps, FailoverGap{
				Code: GapAddressAmbiguous, Severity: GapWarning, Subject: node,
				Problem: fmt.Sprintf("%s declares %d service addresses and nothing says which of them is this group's, "+
					"so this plan adds none, and %s", input.name(node), len(declaration.Addresses), noAddressProbeWords),
				Close: "leave one address declared on the host that carries this group, or add the address move to " +
					"the procedure yourself",
			})
		}
	}
	if len(checksOn(input.Checks, starting)) == 0 {
		side := []string{}
		for _, node := range starting {
			side = append(side, input.name(node))
		}
		gaps = append(gaps, FailoverGap{
			Code: GapNoServiceCheck, Severity: GapWarning, Subject: input.Group.ID,
			Problem: fmt.Sprintf("no service check asks %s whether the service answers there, so this run will have no "+
				"moment the service was confirmed and no recovery time", englishList(side)),
			Close: "write a service check for the side the group will come up on. A listening socket a node reported " +
				"about itself was never a service answering",
		})
	}
	return gaps
}

// noAddressProbeWords is what a procedure with no address move gives up, and
// it is a safety matter rather than a convenience.
//
// When an agent is asked to add a service address it first probes for that
// address and refuses where another host answers for it. That probe is the
// only step in a generated procedure that asks the network whether a host this
// run is supposed to have stopped is still serving. The service check at the
// end does not cover it, and says so itself: its own evidence states that
// another server may be answering the same way at another address and that
// this check cannot see it. So the step disclaims exactly the case this gap is
// about, every time it runs.
//
// Measured, with a controller that accepted the request to cut the power,
// discarded it and reported the power off anyway: all three controller-facing
// legs of the fence were satisfied, the fourth was satisfied by a stopped
// agent, the fence read proven, and the promote went ahead while the old
// primary was alive, answering queries and holding the service address. What
// stopped two hosts serving at once was the probe refusing the address move,
// several steps after a second primary already existed. A group whose clients
// are moved by anything an agent cannot probe has nothing in that position.
const noAddressProbeWords = "no step of this procedure asks the network whether the old host is still serving: " +
	"the probe an agent makes before it adds an address is the only one that does, and the fence itself rests on " +
	"what a controller said and on this server hearing nothing"

// planAddressHeldGaps says that nothing in this procedure takes the service
// address off the host being stopped.
//
// Found by running a failover with the old host alive. The actuator on the
// recovery side probes for the address before it adds it, found the old host
// still answering for it, and refused -- correctly, and that refusal is the
// thing standing between this product and two hosts on one address. But no
// step anywhere takes it off, so the run stopped and asked a person, and
// nothing had said beforehand that it would.
//
// No generated plan writes a vip.remove. The rule is that this product only
// ever lifts what the same run put down, so that a procedure cannot take away
// an address or a hold somebody placed by hand, and a step that removed an
// address the plan merely assumes is this group's would break it. Saying so is
// what is left, and for a planned switch, a failback or a drill it is not a
// maybe: the old host is alive by definition, so this happens every time.
func planAddressHeldGaps(input PlanInput, stopping, starting []string) []FailoverGap {
	taking := map[string]bool{}
	for _, node := range starting {
		if declaration, ok := input.Actuators[node]; ok && len(declaration.Addresses) == 1 {
			taking[declaration.Addresses[0]] = true
		}
	}
	if len(taking) == 0 {
		return nil
	}
	certain := input.Kind != PlanFailover || input.Drill
	gaps := []FailoverGap{}
	for _, node := range sortedCopy(stopping) {
		declaration, ok := input.Actuators[node]
		if !ok {
			continue
		}
		for _, address := range declaration.Addresses {
			if !taking[address] {
				continue
			}
			will := "if that host is still answering for it, the move is refused on purpose and this run stops and " +
				"asks a person"
			if certain {
				will = "that host is alive through this whole procedure, so the move will be refused and this run " +
					"will stop and ask a person"
			}
			gaps = append(gaps, FailoverGap{
				Code: GapAddressHeldOnOldSide, Severity: GapWarning, Subject: node, Standing: true,
				Problem: fmt.Sprintf("%s declares the same service address the recovery side would take, and no step "+
					"here takes it off that host: %s", input.name(node), will),
				Close: "take the address off that host yourself before answering, and then choose to send the move " +
					"again. On a host whose power is off the address went with it and there is nothing to do. This " +
					"product removes only what the same run added, so no procedure it writes takes an address away",
			})
			break
		}
	}
	return gaps
}

// planStandingGaps is what the agents themselves cannot do.
func planStandingGaps(input PlanInput) []FailoverGap {
	gaps := []FailoverGap{}
	for _, node := range sortedCopy(append(append([]string{}, input.PrimarySideNodes...), input.RecoverySideNodes...)) {
		agent, ok := input.Agents[node]
		if !ok || !agent.Known {
			gaps = append(gaps, FailoverGap{
				Code: GapActuatorMissing, Severity: GapBlocking, Subject: node,
				Problem: fmt.Sprintf("%s is not managed by a KloudView agent, so no step of this plan can reach it", input.name(node)),
				Close:   "install the agent on it, with --actuator",
			})
			continue
		}
		if !agent.HasRunbook {
			gaps = append(gaps, FailoverGap{
				Code: GapActuatorMissing, Severity: GapBlocking, Subject: node,
				Problem: fmt.Sprintf("the agent on %s does not record a step before it runs it, so a step it was "+
					"already given could be run twice", input.name(node)),
				Close: "upgrade the agent on that host",
			})
		}
	}
	return gaps
}

// fenceable is whether every server on the side being stopped can be stopped
// from writing at all, and why not where one cannot.
//
// Three ways, and a group needs one of them for every such server: its service
// held down by its own actuator, its power cut and proven, or two people's
// word. A group with none has no failover, and saying so is more use than a
// plan whose first step cannot run.
func fenceable(input PlanInput, stopping []string) (bool, string) {
	if len(stopping) == 0 {
		return false, "no member of this group is on a node at the side this procedure would stop, so there is " +
			"nothing to fence and nothing to fail over"
	}
	attestable := input.Attesters >= FenceAttestationsWanted
	for _, node := range sortedCopy(stopping) {
		if fenceWays(input, node) == 0 && !attestable {
			return false, fmt.Sprintf("%s could still be writing this group's data and there is no way to stop it: "+
				"its host has no actuator entry that would hold its services down, it has no management controller "+
				"whose power cut could be proven, and fewer than two people hold %s. Until one of those three is "+
				"true this group has no failover, because the first thing a failover does is make sure only one "+
				"server can write", input.name(node), PowerFencingAttestGrant)
		}
	}
	return true, ""
}

// fenceWays is how many of the two measured ways this server could fence one
// node. Two people's word is counted separately, because it is the group's
// grant and not the node's.
func fenceWays(input PlanInput, node string) int {
	ways := 0
	if declaration, ok := input.Actuators[node]; ok && input.Agents[node].HasActuator {
		for _, member := range membersOn(input.Members, node) {
			if declaration.Allows("service.fence", member.Service) == "" {
				ways++
				break
			}
		}
	} else if input.Agents[node].HasActuator {
		// An actuator that has not said what it allows is not a way this plan
		// can count on, and not a way it can rule out either. It is counted,
		// and the gap beside it says the plan could not check.
		ways++
	}
	if controller := input.Controllers[node]; controller.Recorded && controller.CredentialReadable {
		ways++
	}
	return ways
}

// ---- the procedure ----

// buildProcedure writes the steps. Reading it is the fastest way to see what a
// failover is: approve, check the evidence has not moved, stop every server
// that could write, read how far behind the copy is, promote it, start what
// depends on it in order, take the address, move the traffic, and prove from
// outside that the service answers.
func buildProcedure(input PlanInput, stopping, starting []string) []RunbookStep {
	steps := []RunbookStep{{
		Name:      approvalStepName(input.Kind),
		Kind:      RunStepApproval,
		OnFailure: OnFailureHandover,
	}, {
		Name:      "Check the evidence still says what it said",
		Kind:      RunStepServer,
		Operation: ServerStepEvidenceRecheck,
		OnFailure: OnFailureHandover,
	}}

	// Every server that could still write, stopped first, in the reverse of
	// the order they start in: what depends on the database goes down before
	// the database does.
	//
	// Each server's block ends where the next server's begins, and only the
	// last one jumps to the position check. Getting that wrong is how a plan
	// fences one server, finds it held, and walks straight past the second
	// server that is still writing -- so the blocks are built first and wired
	// afterwards, from the name of the block that actually follows, rather than
	// from a name written out twice.
	fenceJoin := "Read how far behind the copy is"
	blocks := [][]RunbookStep{}
	for _, node := range fenceOrder(input, stopping) {
		if block := fenceSteps(input, node); len(block) > 0 {
			blocks = append(blocks, block)
		}
	}
	for index, block := range blocks {
		join := fenceJoin
		if index+1 < len(blocks) {
			join = blocks[index+1][0].Name
		}
		for position := range block {
			if block[position].Branch != nil {
				block[position].Branch.OnTrue = join
			}
		}
		steps = append(steps, block...)
	}

	steps = append(steps, RunbookStep{
		Name:       fenceJoin,
		Kind:       RunStepServer,
		Operation:  ServerStepStandbyPosition,
		Parameters: positionParameters(input),
		OnFailure:  OnFailureHandover,
	})

	// The promote. From the moment it finishes, the recovery side can accept
	// writes and there is no simple way back.
	for _, source := range sortedSources(input.Group.Sources) {
		if !source.Kind.IsReplication() || source.Kind == SourceMySQLReplication || !contains(starting, source.NodeID) {
			continue
		}
		identity, ok := clusterIdentity(input.Reports, source)
		if !ok {
			continue
		}
		steps = append(steps, RunbookStep{
			Name:      "Promote " + source.Name + " on " + input.name(source.NodeID),
			TargetID:  source.NodeID,
			Operation: "postgres.promote",
			Parameters: map[string]string{
				"cluster": source.Name, "systemIdentifier": identity,
			},
			OnFailure: OnFailureHandover,
		})
	}

	// What depends on it, in the order the operator wrote down.
	for _, member := range startOrder(input.Members, starting) {
		steps = append(steps, RunbookStep{
			Name:       "Start " + member.Service + " on " + input.name(member.NodeID),
			TargetID:   member.NodeID,
			Operation:  "service.start",
			Parameters: map[string]string{"service": member.Service},
			OnFailure:  OnFailureHandover,
		})
	}

	// The address, on the one host that declares exactly one. Where a host
	// declares none or more than one, the plan adds nothing and the gap beside
	// it says so: an address this product guessed at is an address two hosts
	// could end up holding.
	for _, node := range sortedCopy(starting) {
		declaration, ok := input.Actuators[node]
		if !ok || len(declaration.Addresses) != 1 {
			continue
		}
		steps = append(steps, RunbookStep{
			Name:       "Add the service address on " + input.name(node),
			TargetID:   node,
			Operation:  "vip.add",
			Parameters: map[string]string{"vip": declaration.Addresses[0]},
			OnFailure:  OnFailureHandover,
		})
	}

	if input.Traffic != nil {
		steps = append(steps, RunbookStep{
			Name:      "Move the traffic to the recovery side",
			Kind:      RunStepServer,
			Operation: ServerStepTrafficSwitch,
			OnFailure: OnFailureHandover,
		})
	}
	if len(checksOn(input.Checks, starting)) > 0 {
		steps = append(steps, RunbookStep{
			Name:      "Prove the service answers from outside",
			Kind:      RunStepServer,
			Operation: ServerStepServiceProve,
			OnFailure: OnFailureHandover,
		})
	}
	return steps
}

// fenceSteps are the three ways one server is stopped from writing, in the
// order that is safest, with a branch after each that skips the rest once one
// of them has worked.
//
// The order is the one docs/disaster-switch.md sets out and it is not a
// preference: holding the service down is the gentlest and only works while
// the host answers; cutting the power works when it does not; two people's
// word is the last way and the only one that works when neither does. A
// failed or unproven fence hands the run to a person, who reads what was
// found and decides whether to go on to the next way.
func fenceSteps(input PlanInput, node string) []RunbookStep {
	steps := []RunbookStep{}
	name := input.name(node)
	declaration, reported := input.Actuators[node]
	held := []string{}
	if input.Agents[node].HasActuator {
		for _, member := range reverseStartOrder(input.Members, []string{node}) {
			if reported && declaration.Allows("service.fence", member.Service) != "" {
				continue
			}
			steps = append(steps, RunbookStep{
				Name:       "Hold " + member.Service + " down on " + name,
				TargetID:   node,
				Operation:  "service.fence",
				Parameters: map[string]string{"service": member.Service},
				OnFailure:  OnFailureHandover,
			})
			held = append(held, member.Service)
		}
	}
	if len(held) > 0 {
		steps = append(steps, RunbookStep{
			Name:      "Is " + name + " held down",
			Kind:      RunStepBranch,
			OnFailure: OnFailureHandover,
			Branch:    &RunbookBranch{},
		})
	}
	if controller := input.Controllers[node]; controller.Recorded {
		steps = append(steps, RunbookStep{
			Name:      "Cut " + name + "'s power",
			TargetID:  node,
			Kind:      RunStepServer,
			Operation: ServerStepPowerFence,
			OnFailure: OnFailureHandover,
		}, RunbookStep{
			Name:      "Does the controller report " + name + "'s power off",
			Kind:      RunStepBranch,
			OnFailure: OnFailureHandover,
			Branch:    &RunbookBranch{},
		})
	}
	steps = append(steps, RunbookStep{
		Name:       "Two people say " + name + " is off",
		TargetID:   node,
		Kind:       RunStepServer,
		Operation:  ServerStepFenceAttested,
		Parameters: map[string]string{},
		OnFailure:  OnFailureHandover,
	})
	return steps
}

// positionParameters is what the standby's position step is held to. A planned
// switch is held to nothing lost at all, which is the whole difference between
// it and a failover: it is a switch made on purpose, so there is no reason to
// accept a loss.
func positionParameters(input PlanInput) map[string]string {
	if input.Kind == PlanPlannedSwitch {
		return map[string]string{"maxBehindSeconds": "0"}
	}
	return map[string]string{}
}

// approvalStepName says which of the three this is, in the step's own name, so
// an approver reads it on the screen above the steps.
func approvalStepName(kind string) string {
	switch kind {
	case PlanPlannedSwitch:
		return "Approve this planned switch, which loses nothing or stops"
	case PlanFailback:
		return "Approve this failback to the original side"
	default:
		return "Approve this failover"
	}
}

// ---- what each step leaves behind ----

// stepStates is, for every step, where the group is if the run stops there,
// what is safe to do next and what is not.
func stepStates(input PlanInput, steps []RunbookStep) []FailoverStepState {
	states := make([]FailoverStepState, 0, len(steps))
	writing := false
	for index, step := range steps {
		state := FailoverStepState{Index: index, Name: step.Name}
		switch {
		case RunStepKind(step) == RunStepApproval:
			state.After = "nothing has been touched. This group is where it was"
			state.Safe = "anything, including withdrawing the declaration"
			state.Unsafe = "nothing"
		case step.Operation == ServerStepEvidenceRecheck:
			state.After = "nothing has been touched, and the evidence has been read again"
			state.Safe = "anything, including withdrawing the declaration"
			state.Unsafe = "nothing"
		case step.Operation == "service.fence":
			state.After = "this service is held down on the old side and cannot be started by systemd, by a timer, " +
				"by something that needs it, or by a reboot. The rest of that host is untouched, and its data " +
				"directory may still be reachable from somewhere else"
			state.Safe = "going on with the fence, or letting the service go again with an unfence followed by a start"
			state.Unsafe = "starting the same service anywhere else until every server that could write is settled. " +
				"The hold stops systemd, not a person with root"
		case step.Operation == ServerStepPowerFence:
			state.After = "this server's controller has twice reported its power off, or it has not and the run has stopped to ask. Nothing here reads the server itself. " +
				"Read the step: proven and unknown are different words here"
			state.Safe = "going on where it is proven. Switching the server back on is a decision of its own, with " +
				"its own grant, and it comes back believing it is still in charge"
			state.Unsafe = "promoting anything on an unknown. A person carrying on past an unproven fence is somebody " +
				"taking responsibility, and this product will still not promote behind it"
		case step.Operation == ServerStepFenceAttested:
			state.After = "two people have said this server is off or cut off, under their own accounts, or they " +
				"have not and the run has stopped to ask. This is attested, never proven: nothing measured it"
			state.Safe = "going on, with their names on the record"
			state.Unsafe = "reading this as a proof. If they were looking at the wrong rack, nothing here would know"
		case step.Operation == ServerStepStandbyPosition:
			state.After = "how far behind the copy is has been read and written down. Nothing has changed"
			state.Safe = "anything"
			state.Unsafe = "nothing"
		case step.Operation == "postgres.promote":
			writing = true
			state.NoUndo = true
			state.After = "this cluster is a primary and accepts writes. Whatever its old primary had and it did " +
				"not is lost, and the record says how much could be measured"
			state.Safe = "going on: starting what depends on it, taking the address, moving the traffic"
			state.Unsafe = "any attempt to go back. There is no demote in this product, and demoting a cluster that " +
				"has accepted writes is not an undo of a promote: it is a second decision with its own data loss. " +
				"The way home is a failback, which rebuilds the old side from this one"
		case step.Operation == "service.start":
			state.After = "this service is running on the recovery side. The ones after it in the start order are not"
			state.Safe = "going on, or stopping and reading its own log"
			state.Unsafe = "letting the old side's copy of this service start. Check its boot-time units, its " +
				"address and its scheduled jobs before that server is ever switched on"
		case step.Operation == "vip.add":
			state.After = "the service address answers on the recovery side. Whoever already had it in their " +
				"neighbour cache may still be sending to the old one until it ages out"
			state.Safe = "going on, or taking the address off again"
			state.Unsafe = "leaving the address in the old side's own network configuration. A reboot there would " +
				"put it back, and an address two hosts both claim is a split brain waiting for a reboot"
		case step.Operation == ServerStepTrafficSwitch:
			state.After = "the switch has been sent. Whether customers have moved is often not known yet, and " +
				"unknown is the ordinary answer while they may still hold the old address"
			state.Safe = "looking again, with the group's traffic screen. The answer changes as caches expire"
			state.Unsafe = "sending the switch a second time on an unknown. The first one may have been applied, " +
				"and this product refuses the second for that reason"
		case step.Operation == ServerStepServiceProve:
			state.After = "the service has been asked from outside every host whether it answers and whether it " +
				"accepts writes, and the answer is on the record"
			state.Safe = "telling the people waiting what is proven and what is not, in those words"
			state.Unsafe = "reading an answer of unknown as the service being up. A timeout says you were not told"
		default:
			state.After = "see the step's own record"
			state.Safe = "reading what the step said"
			state.Unsafe = "assuming anything the step did not say"
		}
		if writing && step.Operation != "postgres.promote" {
			state.NoUndo = true
		}
		states = append(states, state)
	}
	return states
}

// ---- the paper copy ----

// byHand is this plan as numbered instructions somebody can follow with no
// KloudView at all.
//
// KloudView may be on the site that was lost. This product does not solve that
// here, and the least it can do is hand over a document that does not need it.
func byHand(input PlanInput, plan FailoverPlan) []string {
	lines := []string{
		fmt.Sprintf("%s of %s. %s. Generated %s.",
			planWords(input.Kind), input.Group.Name, PlanMarkWords(input.Declared, input.Drill),
			input.Now.UTC().Format(time.RFC3339)),
		"This is what KloudView would do. If KloudView is not there, this is the order to do it in by hand. " +
			"Nothing below may be done out of order: the fence comes before the promote, every time.",
	}
	if !plan.Fenceable {
		return append(lines, "THERE IS NO PLAN FOR THIS GROUP: "+plan.NotFenceable)
	}
	for index, step := range plan.Procedure {
		state := FailoverStepState{}
		if index < len(plan.States) {
			state = plan.States[index]
		}
		line := fmt.Sprintf("%d. %s", index+1, step.Name)
		if step.Operation != "" {
			line += fmt.Sprintf(" [%s]", step.Operation)
		}
		if step.TargetID != "" {
			line += " on " + input.name(step.TargetID)
		}
		if state.NoUndo {
			line += " -- past this point there is no simple way back"
		}
		lines = append(lines, line)
	}
	lines = append(lines,
		"If a step's outcome is not known, stop. Unknown never means fine and never means down.",
		"Two servers writing to one set of data is worse than one server down. Do not start the recovery side "+
			"until every server that could still write is off, held down, or two people have each seen it and "+
			"written down what they saw.")
	return lines
}

// planWords is the kind in the words a page uses.
func planWords(kind string) string {
	switch kind {
	case PlanPlannedSwitch:
		return "Planned switch"
	case PlanFailback:
		return "Failback"
	default:
		return "Failover"
	}
}

// ---- reading the records ----

// name is what an operator calls a node.
func (i PlanInput) name(node string) string {
	if name, ok := i.NodeNames[node]; ok && name != "" {
		return name
	}
	return node
}

func membersOn(members []ProtectionMember, node string) []ProtectionMember {
	on := []ProtectionMember{}
	for _, member := range members {
		if member.NodeID == node {
			on = append(on, member)
		}
	}
	sort.SliceStable(on, func(a, b int) bool { return on[a].StartOrder < on[b].StartOrder })
	return on
}

// startOrder is every member on these nodes, in the order the operator said
// they have to start in, with the service name breaking a tie so the procedure
// is the same procedure every time it is generated.
func startOrder(members []ProtectionMember, nodes []string) []ProtectionMember {
	on := []ProtectionMember{}
	for _, member := range members {
		if contains(nodes, member.NodeID) {
			on = append(on, member)
		}
	}
	sort.SliceStable(on, func(a, b int) bool {
		if on[a].StartOrder != on[b].StartOrder {
			return on[a].StartOrder < on[b].StartOrder
		}
		if on[a].NodeID != on[b].NodeID {
			return on[a].NodeID < on[b].NodeID
		}
		return on[a].Service < on[b].Service
	})
	return on
}

// reverseStartOrder is the order to stop them in: what needs the database goes
// down before the database.
func reverseStartOrder(members []ProtectionMember, nodes []string) []ProtectionMember {
	ordered := startOrder(members, nodes)
	for left, right := 0, len(ordered)-1; left < right; left, right = left+1, right-1 {
		ordered[left], ordered[right] = ordered[right], ordered[left]
	}
	return ordered
}

// fenceOrder is the nodes to stop, in the reverse of the order their first
// member starts in, so a node carrying something that depends on the database
// is stopped before the node carrying the database.
func fenceOrder(input PlanInput, stopping []string) []string {
	ordered := sortedCopy(stopping)
	first := map[string]int{}
	for _, node := range ordered {
		first[node] = 1 << 30
		for _, member := range membersOn(input.Members, node) {
			if member.StartOrder < first[node] {
				first[node] = member.StartOrder
			}
		}
	}
	sort.SliceStable(ordered, func(a, b int) bool {
		if first[ordered[a]] != first[ordered[b]] {
			return first[ordered[a]] > first[ordered[b]]
		}
		return ordered[a] < ordered[b]
	})
	return ordered
}

// clusterIdentity is one declared cluster's own system identifier, as the node
// reported it.
func clusterIdentity(reports map[string]ProtectionReport, source ProtectionSource) (string, bool) {
	report, ok := reports[source.NodeID]
	if !ok {
		return "", false
	}
	database, ok := protectionDatabaseNamed(report, source.Name)
	if !ok || database.Cluster == nil || database.Cluster.SystemIdentifier == "" {
		return "", false
	}
	return database.Cluster.SystemIdentifier, true
}

// standbyStanding is whether one declared cluster says it is a standby and
// whether that standby is connected to its primary.
func standbyStanding(reports map[string]ProtectionReport, source ProtectionSource) (ProtectionStandby, bool, bool) {
	report, ok := reports[source.NodeID]
	if !ok {
		return ProtectionStandby{}, false, false
	}
	database, ok := protectionDatabaseNamed(report, source.Name)
	if !ok || database.Cluster == nil || database.Cluster.Standby == nil {
		return ProtectionStandby{}, false, false
	}
	return *database.Cluster.Standby, database.Cluster.Standby.Upstream.Connected, true
}

// checksOn is the service checks that ask one of these nodes.
func checksOn(checks []ServiceCheck, nodes []string) []ServiceCheck {
	on := []ServiceCheck{}
	for _, check := range checks {
		if contains(nodes, check.NodeID) {
			on = append(on, check)
		}
	}
	return on
}

func sortedSources(sources []ProtectionSource) []ProtectionSource {
	ordered := append([]ProtectionSource{}, sources...)
	sort.SliceStable(ordered, func(a, b int) bool { return ordered[a].Name < ordered[b].Name })
	return ordered
}

func sortedCopy(values []string) []string {
	ordered := append([]string{}, values...)
	sort.Strings(ordered)
	return ordered
}

func contains(values []string, value string) bool {
	for _, held := range values {
		if held == value {
			return true
		}
	}
	return false
}
