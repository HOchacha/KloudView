package domain

import (
	"fmt"
	"sort"
	"time"
)

// What a declaration rests on, read from the records this server already
// holds. Nothing here reads a store or a network: the API gathers, this
// decides, and the same input gives the same facts, which is what makes the
// comparison between what was approved and what is true now mean anything.

// EvidenceInput is everything the facts are read from.
type EvidenceInput struct {
	Group   ProtectionGroup
	Members []ProtectionMember
	// PrimarySideNodes is the group's member nodes at its primary site, and
	// RecoverySideNodes those at its recovery site. A node in neither is a
	// member whose site nobody has said, and it is reported as such rather
	// than guessed at: a failover that guessed which side a node was on could
	// fence the wrong one.
	PrimarySideNodes  []string
	RecoverySideNodes []string
	// Reports is the latest protection report per node.
	Reports map[string]ProtectionReport
	// Services is each member service's state, keyed by ProtectionMemberKey.
	Services map[string]ServiceState
	// AgentSeen is when each node's agent was last heard. A zero time is a
	// node this server has never heard from.
	AgentSeen map[string]time.Time
	// Loss is what ReadExpectedLoss said at this same moment, which is where
	// the recovery-point fact comes from.
	Loss ExpectedLoss
	Now  time.Time
}

// Fact states. Each one is a word a person reads, and "unknown" is one of them
// everywhere: a fact nobody could read is never reported as its safe-looking
// opposite.
const (
	StateReporting = "reporting"
	StateSilent    = "silent"
	StateUnknown   = "unknown"
	StateYes       = "yes"
	StateNo        = "no"
)

// ReadDeclarationEvidence is the handful of facts a declaration is made on.
func ReadDeclarationEvidence(input EvidenceInput) DeclarationEvidence {
	evidence := DeclarationEvidence{ObservedAt: input.Now, Facts: []DeclarationFact{}}
	nodes := append(append([]string{}, input.PrimarySideNodes...), input.RecoverySideNodes...)
	sort.Strings(nodes)
	seen := map[string]bool{}
	for _, node := range nodes {
		if seen[node] {
			continue
		}
		seen[node] = true
		evidence.Facts = append(evidence.Facts, agentFact(node, input))
	}
	members := append([]ProtectionMember{}, input.Members...)
	sort.Slice(members, func(i, j int) bool {
		if members[i].NodeID != members[j].NodeID {
			return members[i].NodeID < members[j].NodeID
		}
		return members[i].Service < members[j].Service
	})
	for _, member := range members {
		state, ok := input.Services[ProtectionMemberKey(member.NodeID, member.Service)]
		word := string(state)
		if !ok || word == "" {
			word = StateUnknown
		}
		evidence.Facts = append(evidence.Facts, DeclarationFact{
			Subject: member.NodeID + "/" + member.Service, Name: FactMemberService, State: word,
		})
	}
	sources := append([]ProtectionSource{}, input.Group.Sources...)
	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })
	for _, source := range sources {
		if !source.Kind.IsReplication() {
			continue
		}
		evidence.Facts = append(evidence.Facts, clusterFacts(source, input)...)
	}
	evidence.Facts = append(evidence.Facts, DeclarationFact{
		Subject: input.Group.ID, Name: FactWithinRPO, State: withinRPOState(input.Loss),
		Detail: input.Loss.Summary,
	})
	evidence.Fingerprint = evidence.Fingerprint16()
	return evidence
}

// agentFact is whether a node is still being heard from. It never says a
// server is off: silence says only that nothing is arriving, which is the
// first line of docs/disaster-switch.md and the mistake this product is most
// careful about.
func agentFact(node string, input EvidenceInput) DeclarationFact {
	fact := DeclarationFact{Subject: node, Name: FactAgentReporting, State: StateUnknown}
	seen, ok := input.AgentSeen[node]
	if !ok || seen.IsZero() {
		fact.Detail = "this server has never been heard from"
		fact.State = StateSilent
		return fact
	}
	age := input.Now.Sub(seen)
	fact.Detail = fmt.Sprintf("last heard %s ago, at %s", ageWords(age), seen.UTC().Format(time.RFC3339))
	if age <= DefaultAgentMaxAge {
		fact.State = StateReporting
	} else {
		fact.State = StateSilent
	}
	return fact
}

// clusterFacts are what one declared replication source's cluster says about
// itself: which role it is in, and whether a standby is connected upstream.
//
// The role is the fact a failover turns on hardest. A standby that has become
// a primary between the approval and the start is either a second writer
// already or a failover somebody else is half way through, and either way the
// one thing that must not happen next is a promote.
func clusterFacts(source ProtectionSource, input EvidenceInput) []DeclarationFact {
	subject := source.NodeID + "/" + source.Name
	report, ok := input.Reports[source.NodeID]
	if !ok {
		return []DeclarationFact{{Subject: subject, Name: FactClusterRole, State: StateUnknown,
			Detail: "this node has sent no recovery evidence"}}
	}
	database, ok := protectionDatabaseNamed(report, source.Name)
	if !ok {
		return []DeclarationFact{{Subject: subject, Name: FactClusterRole, State: StateUnknown,
			Detail: "this node's evidence names no database of that name"}}
	}
	if database.State != ProtectionRead || database.Cluster == nil {
		return []DeclarationFact{{Subject: subject, Name: FactClusterRole, State: StateUnknown,
			Detail: fmt.Sprintf("%s: %s", database.State, database.Reason)}}
	}
	facts := []DeclarationFact{{
		Subject: subject, Name: FactClusterRole, State: database.Cluster.Role,
		Detail: fmt.Sprintf("read at %s", database.ObservedAt.UTC().Format(time.RFC3339)),
	}}
	if standby := database.Cluster.Standby; standby != nil {
		state := StateNo
		if standby.Upstream.Connected {
			state = StateYes
		}
		detail := "pg_stat_wal_receiver has no row, so no receiver process is running"
		if standby.Upstream.Connected {
			detail = "pg_stat_wal_receiver has a row, so a receiver process is running"
		}
		facts = append(facts, DeclarationFact{
			Subject: subject, Name: FactUpstreamConnected, State: state, Detail: detail,
		})
	}
	return facts
}

// withinRPOState is whether the recovery point this product can place is
// inside the group's own objective. Unknown where nothing could be placed, or
// where the group named no objective: neither of those is "yes".
func withinRPOState(loss ExpectedLoss) string {
	if !loss.Known || loss.RPOMinutes == nil || loss.WorstBehindSeconds == nil {
		return StateUnknown
	}
	if loss.OverRPO {
		return StateNo
	}
	return StateYes
}
