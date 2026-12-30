package api

import (
	"context"
	"log/slog"
	"slices"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Reading the server's own records to answer "whose live primary would this
// stop". The rule is domain/stop_ownership.go. Every door that can hold a
// service down or cut a host's power comes through this file.

// groupNodes is every node a group names, in its sources or its members.
func (s *Server) groupNodes(group domain.ProtectionGroup) []string {
	nodes := []string{}
	for _, source := range group.Sources {
		nodes = append(nodes, source.NodeID)
	}
	for _, member := range s.store.ProtectionMembers(group.ID) {
		nodes = append(nodes, member.NodeID)
	}
	slices.Sort(nodes)
	return slices.Compact(nodes)
}

// stopRecords reads the groups that name these hosts. A host in no group costs
// no read of the database, so an unreadable database cannot refuse it.
func (s *Server) stopRecords(ctx context.Context, claims []domain.StopClaim) domain.StopRecords {
	records := domain.StopRecords{
		Members: s.store.ServiceProtectionGroups(), GroupNodes: map[string][]string{},
		Reports: map[string]domain.ProtectionReport{}, Names: map[string]string{}, Moves: map[string]domain.GroupMove{},
	}
	wanted := []string{}
	for _, group := range s.store.ListProtectionGroups() {
		nodes := s.groupNodes(group)
		if !slices.ContainsFunc(claims, func(claim domain.StopClaim) bool { return slices.Contains(nodes, claim.NodeID) }) {
			continue
		}
		records.Groups = append(records.Groups, group)
		records.GroupNodes[group.ID] = nodes
		wanted = append(wanted, nodes...)
		move, err := s.groupMove(ctx, group.ID)
		if err != nil {
			slog.Warn("a group's declarations could not be read", "groupId", group.ID, "error", err)
			records.Unread = "that group's declarations"
		}
		records.Moves[group.ID] = move
	}
	if len(records.Groups) == 0 {
		return records
	}
	for _, node := range wanted {
		records.Names[node] = s.resourceName(node)
	}
	reports, err := s.protection.ProtectionReports(ctx, wanted)
	if err != nil {
		slog.Warn("where a group's primary is could not be read", "error", err)
		records.Unread = "where its primary is"
	}
	for _, report := range reports {
		records.Reports[report.NodeID] = report.Report
	}
	return records
}

// groupMove is whether the group's own declared run is under way, and when the
// last one ended.
func (s *Server) groupMove(ctx context.Context, groupID string) (domain.GroupMove, error) {
	move := domain.GroupMove{}
	if s.declarations == nil {
		return move, nil
	}
	declarations, err := s.declarations.ListDeclarations(ctx, groupID, 0)
	if err != nil {
		return move, err
	}
	for _, declaration := range declarations {
		switch declaration.Status {
		case domain.DeclarationStarted:
			move.Run = declaration.RunID
		case domain.DeclarationSpent:
			if declaration.UpdatedAt.After(move.Ended) {
				move.Ended = declaration.UpdatedAt
			}
		}
	}
	return move, nil
}

// stopRefused is why these stops may not be carried out, empty where they may.
// ownGroupID is the group whose declared run is asking.
func (s *Server) stopRefused(ctx context.Context, claims []domain.StopClaim, ownGroupID string) string {
	if len(claims) == 0 {
		return ""
	}
	records := s.stopRecords(ctx, claims)
	for _, claim := range claims {
		if refusal := records.StopRefused(claim, ownGroupID); refusal != "" {
			return refusal
		}
	}
	return ""
}

// stepStopRefused is the same answer for one step of a run, read as the step
// begins. Only a run under a declaration is a group's own.
func (s *Server) stepStopRefused(ctx context.Context, run domain.RunbookRun, stepIndex int) string {
	return s.stopRefused(ctx, domain.StepStopClaims(run.Procedure[stepIndex], run.TargetIDs), declaredGroup(run))
}

// undoStopRefused is the same answer for a step's undo alone. Lifting a hold
// that did not take is recovery, whatever the step before it was.
func (s *Server) undoStopRefused(ctx context.Context, run domain.RunbookRun, step domain.RunbookStep, targets []string) string {
	return s.stopRefused(ctx, stopClaims(step.UndoOperation, step.UndoParameters, targets), declaredGroup(run))
}

// declaredGroup is the group this run is a declared run of, empty for every
// other run.
func declaredGroup(run domain.RunbookRun) string {
	if run.DeclarationID == "" {
		return ""
	}
	return run.GroupID
}

// stopClaims is what one agent action would stop on each of these hosts.
func stopClaims(operation string, parameters map[string]string, targetIDs []string) []domain.StopClaim {
	claims := []domain.StopClaim{}
	for _, node := range targetIDs {
		if claim, ok := domain.ActionStopClaim(operation, parameters, node); ok {
			claims = append(claims, claim)
		}
	}
	return claims
}

// procedureStopsRefused is every step of a procedure that is nobody's declared
// failover and would stop a group's live primary. It is read before the run
// starts and again when a person approves it.
//
// A group's own run is not read here. Where it shares a host with another
// group its power step is refused as it begins, and by then the run has the
// other two ways to stop that host in front of it.
func (s *Server) procedureStopsRefused(ctx context.Context, steps []domain.RunbookStep, targetIDs []string) []runRefusal {
	refusals := []runRefusal{}
	for _, step := range steps {
		if reason := s.stopRefused(ctx, domain.StepStopClaims(step, targetIDs), ""); reason != "" {
			refusals = append(refusals, runRefusal{Limit: domain.LimitLivePrimaryStop, Reason: "\"" + step.Name + "\": " + reason})
		}
	}
	return refusals
}

// powerCutRefused is why a person may not cut this node's power directly.
// Reading the power and switching it on stop nothing.
func (s *Server) powerCutRefused(ctx context.Context, nodeID, action string) string {
	if action != domain.PowerActionOff {
		return ""
	}
	return s.stopRefused(ctx, []domain.StopClaim{{NodeID: nodeID}}, "")
}

// operationRefused is why one action asked for outside a run may not be carried
// out on these hosts, and the code the API answers it with. Both empty where it
// may.
func (s *Server) operationRefused(ctx context.Context, operation string, parameters map[string]string, targetIDs []string) (string, string) {
	if refusal := s.operationRefusedByOwnership(ctx, operation, parameters, targetIDs); refusal != "" {
		return "write_refused", refusal
	}
	if refusal := s.stopRefused(ctx, stopClaims(operation, parameters, targetIDs), ""); refusal != "" {
		return "stop_refused", refusal
	}
	return "", ""
}
