package api

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Reading the server's own records to answer "whose data is this, and who else
// could still be writing it".
//
// The rule itself is domain/write_ownership.go. This file is the one place that
// fills it in from what this server holds, so the engine, the one-off operation
// route and the batch route all reach the same answer, and so a record added
// here cannot be read by one door and not another.
//
// It is read again at every step rather than once at the start. A group edited
// after an approval, a declaration withdrawn, a host that started reporting a
// primary a minute ago -- each of them changes the answer, and a derivation made
// once and carried would be a derivation made before the thing it was meant to
// catch.

// ownershipRecords reads everything the derivation needs for these claims.
//
// Reports are read for the nodes a claim is about and the nodes the groups name.
// Who holds a primary, and who declares an address, are asked of the whole
// fleet, because the host that matters may be in no group.
func (s *Server) ownershipRecords(ctx context.Context, claims []domain.WriteClaim) domain.OwnershipRecords {
	records := domain.OwnershipRecords{
		Groups: s.store.ListProtectionGroups(), Members: s.store.ServiceProtectionGroups(),
		GroupNodes: map[string][]string{}, Reports: map[string]domain.ProtectionReport{},
		Actuators: map[string]domain.ActuatorDeclaration{}, Names: map[string]string{},
		Traffic: map[string]domain.TrafficSwitch{},
	}
	wanted := map[string]bool{}
	for _, claim := range claims {
		if claim.NodeID != "" {
			wanted[claim.NodeID] = true
		}
	}
	for _, group := range records.Groups {
		records.GroupNodes[group.ID] = s.groupNodes(group)
		for _, node := range records.GroupNodes[group.ID] {
			wanted[node] = true
		}
		if switchRecord, ok := s.store.TrafficSwitch(group.ID); ok {
			records.Traffic[group.ID] = switchRecord
		}
	}
	nodes := make([]string, 0, len(wanted))
	for node := range wanted {
		nodes = append(nodes, node)
		records.Names[node] = s.resourceName(node)
	}
	identities, names, addresses := []string{}, []string{}, []string{}
	for _, claim := range claims {
		if claim.Kind == domain.ClaimAddress {
			addresses = append(addresses, claim.Name)
		}
		if claim.Kind != domain.ClaimCluster {
			continue
		}
		if claim.Identity != "" {
			identities = append(identities, claim.Identity)
		}
		if claim.Name != "" {
			names = append(names, claim.Name)
		}
	}
	if s.protection != nil {
		// Who holds a primary of these clusters, asked of the whole fleet. A
		// host in no group can be holding the primary of a cluster a group's
		// standby is about to be promoted into, and no list of a group's own
		// nodes would ever name it.
		if found, err := s.protection.ClusterPrimaries(ctx, identities, names); err == nil {
			records.Primaries = found
		} else {
			records.Unread = "which hosts hold a primary of it"
			slog.Warn("which hosts hold a primary could not be read", "error", err)
		}
		if found, err := s.protection.ProtectionReports(ctx, nodes); err == nil {
			for _, report := range found {
				records.Reports[report.NodeID] = report.Report
			}
		} else if ctx.Err() == nil {
			// Every node then reads as one whose evidence could not be read.
			// That is unknown, which this rule refuses, and refusing a write
			// because the records could not be read is the right way round.
			slog.Warn("the records that say who could still be writing could not be read", "error", err)
		}
	}
	if s.actuatorDeclarations != nil && len(addresses) > 0 {
		found, err := s.actuatorDeclarations.AddressDeclarations(ctx, addresses)
		if err != nil {
			records.Unread = "which hosts declare it"
			slog.Warn("which hosts declare an address could not be read", "error", err)
		}
		for _, declaration := range found {
			// Somebody with the grant removed this host, and what it last said
			// outlives it. Silence alone never gets a host here, and one that
			// enrols again counts again.
			if _, held := s.store.Resource(declaration.NodeID); !held {
				continue
			}
			records.Actuators[declaration.NodeID] = declaration
			records.Names[declaration.NodeID] = s.resourceName(declaration.NodeID)
		}
	}
	return records
}

// writeRefused is why this run may not carry out the step at stepIndex now,
// empty where it may. It is the whole of "never two writers" at the moment of
// the write: what this run itself did, and what this server's records say about
// whose data this is. A step runs only by satisfying both.
//
// Every door that reaches a step through the engine comes through here, so
// neither half can be left out at one of them.
func (s *Server) writeRefused(ctx context.Context, run domain.RunbookRun, stepIndex int) string {
	if refusal := domain.WriteRefusedByRecord(run, stepIndex); refusal != "" {
		return refusal
	}
	if len(domain.StepWriteClaims(run.Procedure[stepIndex], run.TargetIDs)) > 0 {
		if refusal := s.fencedServerReturned(run); refusal != "" {
			return refusal
		}
	}
	return s.writeRefusedByOwnership(ctx, run, stepIndex)
}

// fencedServerReturned is why a power fence this run proved no longer speaks for
// its server, empty where every one still does.
//
// The fence rested on the server having gone quiet. One that has reported since
// is running, whatever its controller said. And silence counts only while this
// server was up to hear it, so after a restart it has to listen for as long as
// the fence itself did.
//
// A server two people attested, or one whose service is held down, may go on
// reporting, so neither is read here.
func (s *Server) fencedServerReturned(run domain.RunbookRun) string {
	for _, fence := range domain.SettledFences(run) {
		if fence.How != domain.SettledProven {
			continue
		}
		name := s.resourceName(fence.NodeID)
		resource, _ := s.store.Resource(fence.NodeID)
		agent, ok := s.store.Agent(resource.AgentID)
		if ok && agent.LastSeenAt.After(fence.At) {
			return fmt.Sprintf("%s has reported since its power was fenced, at %s, so it is running and could be writing "+
				"the same data. Nothing else may start writing. Stop this run, make sure %s is off, and declare again",
				name, agent.LastSeenAt.UTC().Format(time.RFC3339), name)
		}
		if heard := time.Since(s.startedAt); s.startedAt.After(fence.At) && heard < domain.FenceSilenceWanted {
			return fmt.Sprintf("KloudView started again after %s was fenced and has not listened long enough to say it "+
				"is still silent. Look at the server, then send this step again after %s", name,
				s.startedAt.Add(domain.FenceSilenceWanted).UTC().Format(time.RFC3339))
		}
	}
	return ""
}

// writeRefusedByOwnership is why this run may not carry out the step at
// stepIndex now, as far as the server's own records are concerned. Empty where
// they allow it.
//
// It is the companion of domain.WriteRefusedByRecord and not a replacement for
// it: that one holds the run to what it said about itself, this one to what the
// records say.
func (s *Server) writeRefusedByOwnership(ctx context.Context, run domain.RunbookRun, stepIndex int) string {
	if stepIndex < 0 || stepIndex >= len(run.Procedure) {
		return ""
	}
	claims := domain.StepWriteClaims(run.Procedure[stepIndex], run.TargetIDs)
	if len(claims) == 0 {
		return ""
	}
	records := s.ownershipRecords(ctx, claims)
	settled := domain.SettledFences(run)
	for _, claim := range claims {
		ownership := records.OwnershipOf(claim, run.GroupID)
		if claim.Kind == domain.ClaimAddress {
			ownership.Gone = s.attestedGone(run.ID, ownership.Writers)
		}
		if refusal := domain.WriteRefusedByOwnership(run, ownership, settled); refusal != "" {
			return refusal
		}
	}
	return ""
}

// attestedGone is which of these hosts two people have said, in this run, are
// off or cut off. A host that has reported since the first of those words is
// running, so they no longer speak for it.
func (s *Server) attestedGone(runID string, nodes []string) []string {
	gone := []string{}
	for _, node := range nodes {
		verdict := domain.ReadFenceAttestations(s.store.FenceAttestations(runID, node), runID, node, time.Now().UTC())
		if !verdict.Attested {
			continue
		}
		resource, _ := s.store.Resource(node)
		agent, _ := s.store.Agent(resource.AgentID)
		if !slices.ContainsFunc(verdict.Counted, func(word domain.FenceAttestation) bool { return agent.LastSeenAt.After(word.At) }) {
			gone = append(gone, node)
		}
	}
	return gone
}

// operationRefusedByOwnership is why one action asked for outside a procedure
// may not be carried out on these hosts. Empty where it may.
//
// A one-off operation and a batch carry no fence, no declaration and no record,
// so there is nothing to hold them to. What they would write is derived exactly
// as it is for a run, and a claim the records place in a protection group is
// refused with the failover path named.
func (s *Server) operationRefusedByOwnership(ctx context.Context, operation string,
	parameters map[string]string, targetIDs []string) string {
	claims := []domain.WriteClaim{}
	for _, node := range targetIDs {
		if claim, ok := domain.ActionWriteClaim(operation, parameters, node); ok {
			claims = append(claims, claim)
		}
	}
	if len(claims) == 0 {
		return ""
	}
	records := s.ownershipRecords(ctx, claims)
	for _, claim := range claims {
		if refusal := domain.WriteRefusedWithNoRun(records.OwnershipOf(claim, "")); refusal != "" {
			return refusal
		}
	}
	return ""
}
