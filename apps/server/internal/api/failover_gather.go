package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Everything a declaration and a plan are read from, gathered in one place.
//
// The declaration route, the plan route, the dry run and the evidence recheck
// inside a running failover all have to read the same records and reach the
// same answer. Gathering is here, once, so that a plan an approver read and the
// plan a run carries out cannot come from two different readings of the fleet.

// groupSides is which of a group's member nodes are at its primary site, which
// at its recovery site, and which at neither.
type groupSides struct {
	primary   []string
	recovery  []string
	unplaced  []string
	everyNode []string
}

// sidesOf places a group's member and source nodes against its two sites.
//
// A node at neither site is not guessed at. A failover that guessed which side
// a node was on could fence the wrong one, so it is reported as a node whose
// site nobody has said and the plan refuses on it.
func (s *Server) sidesOf(group domain.ProtectionGroup, members []domain.ProtectionMember) groupSides {
	sides := groupSides{primary: []string{}, recovery: []string{}, unplaced: []string{}, everyNode: []string{}}
	nodeSites := s.store.NodeSites()
	seen := map[string]bool{}
	named := []string{}
	for _, member := range members {
		named = append(named, member.NodeID)
	}
	for _, source := range group.Sources {
		named = append(named, source.NodeID)
	}
	for _, node := range named {
		if seen[node] {
			continue
		}
		seen[node] = true
		sides.everyNode = append(sides.everyNode, node)
		switch nodeSites[node] {
		case group.PrimarySiteID:
			sides.primary = append(sides.primary, node)
		case group.RecoverySiteID:
			if group.RecoverySiteID == "" {
				sides.unplaced = append(sides.unplaced, node)
				continue
			}
			sides.recovery = append(sides.recovery, node)
		default:
			sides.unplaced = append(sides.unplaced, node)
		}
	}
	return sides
}

// groupFacts is one reading of everything about a group, used by the plan, the
// declaration and the recheck.
type groupFacts struct {
	group    domain.ProtectionGroup
	members  []domain.ProtectionMember
	sides    groupSides
	reports  map[string]domain.ProtectionReport
	services map[string]domain.ServiceState
	seen     map[string]time.Time
	names    map[string]string
	agents   map[string]domain.AgentStanding
	loss     domain.ExpectedLoss
	evidence domain.DeclarationEvidence
	now      time.Time
}

// readGroupFacts reads a group once, for one kind of procedure: which side the
// expected loss is read on depends on which side the group would come up on.
func (s *Server) readGroupFacts(ctx context.Context, group domain.ProtectionGroup, kind string, now time.Time) groupFacts {
	members := s.store.ProtectionMembers(group.ID)
	facts := groupFacts{
		group: group, members: members, sides: s.sidesOf(group, members),
		reports: map[string]domain.ProtectionReport{}, services: map[string]domain.ServiceState{},
		seen: map[string]time.Time{}, names: map[string]string{},
		agents: map[string]domain.AgentStanding{}, now: now,
	}
	if s.protection != nil {
		found, err := s.protection.ProtectionReports(ctx, facts.sides.everyNode)
		if err != nil {
			// Every node then reads as one whose evidence could not be read,
			// which is unknown everywhere it matters. A read that failed must
			// never be a node that looked fine.
			if ctx.Err() == nil {
				slog.Warn("a group's recovery evidence could not be read", "groupId", group.ID, "error", err)
			}
		} else {
			for _, report := range found {
				facts.reports[report.NodeID] = report.Report
			}
		}
	}
	decisions := s.store.ServiceDecisionsByNode()
	for _, node := range facts.sides.everyNode {
		resource, ok := s.store.Resource(node)
		if !ok {
			continue
		}
		facts.names[node] = resource.DisplayName()
		standing := domain.AgentStanding{Known: resource.AgentID != ""}
		if agent, found := s.store.Agent(resource.AgentID); found {
			standing.LastSeen = agent.LastSeenAt
			standing.Online = !agent.LastSeenAt.IsZero() && now.Sub(agent.LastSeenAt) <= domain.DefaultAgentMaxAge
			for _, capability := range agent.Capabilities {
				switch capability {
				case domain.ActuatorCapability:
					standing.HasActuator = true
				case "runbook_safe":
					standing.HasRunbook = true
				}
			}
			facts.seen[node] = agent.LastSeenAt
		}
		facts.agents[node] = standing
		// Only a report this server could read says what runs on the node now.
		// A list that is stale, missing, or from an agent that does not
		// discover services leaves every question about its members
		// unanswerable rather than answered, which is what an absent fact
		// means further down.
		report, services := s.nodeServicesWith(resource, now, decisions)
		if report.status != serviceStatusOK {
			continue
		}
		for _, service := range services {
			facts.services[domain.ProtectionMemberKey(node, service.Name)] = service.State
		}
	}
	facts.loss = domain.ReadExpectedLoss(domain.LossInput{
		Group: group, Reports: facts.reports, Kind: kind,
		PrimarySideNodes: facts.sides.primary, RecoverySideNodes: facts.sides.recovery, Now: now,
	})
	facts.evidence = domain.ReadDeclarationEvidence(domain.EvidenceInput{
		Group: group, Members: facts.members,
		PrimarySideNodes: facts.sides.primary, RecoverySideNodes: facts.sides.recovery,
		Reports: facts.reports, Services: facts.services, AgentSeen: facts.seen,
		Loss: facts.loss, Now: now,
	})
	return facts
}

// planInput turns one reading of a group into what the plan generator needs.
//
// The counts of who could declare and who could attest are read here rather
// than in the generator, because both are questions about people and grants
// that only the server can answer, and a generator that could not answer them
// would have to assume -- and the safe assumption in both cases is the one that
// refuses a group that is actually fine.
func (s *Server) planInput(ctx context.Context, facts groupFacts, kind string) domain.PlanInput {
	input := domain.PlanInput{
		Kind: kind, Group: facts.group, Members: facts.members,
		PrimarySideNodes: facts.sides.primary, RecoverySideNodes: facts.sides.recovery,
		UnplacedNodes: facts.sides.unplaced, NodeNames: facts.names,
		Reports: facts.reports, Agents: facts.agents,
		Actuators: map[string]domain.ActuatorDeclaration{}, Controllers: map[string]domain.ControllerStanding{},
		Checks: []domain.ServiceCheck{}, Loss: facts.loss, DependsOn: []domain.GroupDependency{},
		KloudViewSiteID: s.kloudviewSiteID(), Now: facts.now,
	}
	if s.actuatorDeclarations != nil {
		if declarations, err := s.actuatorDeclarations.ActuatorDeclarations(ctx, facts.sides.everyNode); err == nil {
			for _, declaration := range declarations {
				input.Actuators[declaration.NodeID] = declaration
			}
		} else if ctx.Err() == nil {
			slog.Warn("the hosts' actuator declarations could not be read", "groupId", facts.group.ID, "error", err)
		}
	}
	for _, node := range facts.sides.everyNode {
		input.Controllers[node] = s.controllerStanding(ctx, node)
	}
	for _, check := range s.store.ServiceChecks() {
		for _, node := range facts.sides.everyNode {
			if check.NodeID == node {
				input.Checks = append(input.Checks, check)
				break
			}
		}
	}
	if switchRecord, ok := s.store.TrafficSwitch(facts.group.ID); ok {
		input.Traffic = &switchRecord
	}
	input.Declarers = s.declarerCount(facts.group)
	input.Attesters = s.attesterCount()
	input.DependsOn = s.groupDependencies(ctx, facts.group)
	return input
}

// groupDependencies is the groups this one needs in place before it moves, and
// whether each of them is.
//
// A group is ready when nothing is happening to it: no declaration of its own
// stands. It is ready too when its own failover has finished and its service
// was proven, because then it is where it needs to be. It is NOT ready while
// its own failover is declared, approved or running -- bringing an application
// up against a directory that is half moved is how a recovery produces a
// service that answers and rejects every login.
func (s *Server) groupDependencies(ctx context.Context, group domain.ProtectionGroup) []domain.GroupDependency {
	dependencies := []domain.GroupDependency{}
	for _, id := range group.DependsOn {
		dependency := domain.GroupDependency{GroupID: id, GroupName: id,
			Why: group.Name + " needs it in place before it can come up"}
		if base, ok := s.store.ProtectionGroup(id); ok {
			dependency.GroupName = base.Name
		}
		switch {
		case s.declarations == nil:
			dependency.Reason = "this server keeps no declarations, so nothing can say where that group stands"
		default:
			live, found, err := s.declarations.LiveDeclaration(ctx, id)
			switch {
			case err != nil:
				dependency.Reason = "that group's declarations could not be read, so nothing can say where it stands"
			case !found:
				dependency.Ready = true
				dependency.Reason = "nothing is happening to that group"
			case live.Status == domain.DeclarationStarted:
				dependency.Reason = fmt.Sprintf("that group is failing over right now, under %s. Wait for it to "+
					"finish and for its service to be proven", live.RunID)
			default:
				dependency.Reason = fmt.Sprintf("%s declared a disaster for that group at %s and it is %s. That "+
					"group goes first", live.DeclaredBy, live.DeclaredAt.UTC().Format(time.RFC3339), live.Status)
			}
		}
		dependencies = append(dependencies, dependency)
	}
	return dependencies
}

// controllerStanding is what this server knows about one node's management
// controller: whether one is recorded, whether a check has ever proven it
// answers and belongs to this node, and whether its login can be read.
//
// A controller nobody has checked is not a fence anybody can rely on at night,
// which is why "recorded" and "proven" are two fields and not one.
func (s *Server) controllerStanding(ctx context.Context, nodeID string) domain.ControllerStanding {
	controller, ok := s.store.PowerController(nodeID)
	if !ok {
		return domain.ControllerStanding{Reason: "no management controller is recorded for this node"}
	}
	standing := domain.ControllerStanding{Recorded: true,
		Reason: "nobody has ever run a check on this controller, so nothing has proven it answers, that its " +
			"certificate is accepted, that the login works, or that it belongs to this node"}
	// A check is a read and leaves an attempt behind like every other thing
	// this server asks a controller, so the most recent read is what says where
	// the controller stands.
	attempts, err := s.fenceAttempts.FenceAttempts(ctx, nodeID)
	if err != nil {
		standing.Reason = "the record of checks on this controller could not be read just now, so nothing here can say " +
			"whether it was ever proven"
	}
	for _, attempt := range attempts {
		if attempt.Action != domain.PowerActionRead {
			continue
		}
		if attempt.Outcome == domain.FenceProven || attempt.Outcome == domain.FencePoweredOn {
			standing.Proven, standing.Reason = true, ""
		} else {
			standing.Proven = false
			standing.Reason = attempt.Reason
			if standing.Reason == "" {
				standing.Reason = "the last check on this controller did not prove it"
			}
		}
		break
	}
	credential := s.credentials.describe(controller.CredentialRef)
	standing.CredentialReadable = credential.Resolves
	standing.CredentialReason = credential.Problem
	return standing
}

// declarerCount is how many people could declare a disaster for this group at
// this moment. It is a count and not a list because the plan only needs to know
// whether there is anybody, and a plan carrying a list of named people would be
// a plan that leaks who is on call to anybody who may read a group.
func (s *Server) declarerCount(group domain.ProtectionGroup) int {
	count := 0
	for _, declarer := range group.Declarers {
		standing := s.declarerStanding(declarer)
		if !standing.MayDeclare {
			continue
		}
		if declarer.Kind == domain.PrincipalTeam {
			count += len(standing.Members)
			continue
		}
		count++
	}
	return count
}

// attesterCount is how many active accounts hold the grant to record at a rack
// that a server is off. Two is what an attested fence needs, and a site whose
// two people are one person is a site that cannot settle a fence that way.
func (s *Server) attesterCount() int {
	count := 0
	for _, user := range s.store.ListUsers() {
		if !userActive(user) {
			continue
		}
		if s.access.Evaluate(access.Request{
			SubjectID: user.ID, Resource: powerFencingResource, Action: powerFencingAttest,
		}).Allowed {
			count++
		}
	}
	return count
}

// kloudviewSiteID is the site this server itself runs at, where somebody has
// said so. Empty where nobody has, and the plan then says nothing about it
// rather than guessing.
func (s *Server) kloudviewSiteID() string { return s.selfSiteID }

// WithSelfSite says which site this KloudView server runs at. A failover of a
// group whose primary site is this one is a failover KloudView may not be there
// for, and the plan says so.
func (s *Server) WithSelfSite(siteID string) *Server {
	s.selfSiteID = siteID
	return s
}
