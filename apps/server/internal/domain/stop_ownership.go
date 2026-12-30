package domain

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// Whose live primary would this stop.
//
// write_ownership.go keeps a second server from writing a group's data. This is
// the other half: a procedure, a one-off operation, a batch or a power cut
// aimed at the host that holds a group's live primary is an outage of that
// group, and it is caused with nobody having declared anything.
//
// The rule, in full:
//
//  1. A host no protection group names is nothing to do with this.
//  2. A group's own declared run may stop that group's hosts. Nothing else may
//     hold a service down on, take a service address off, or cut the power of,
//     a host the records say holds the group's live primary.
//  3. Records that cannot place a group's primary refuse the stop on every host
//     of that group. The host that has said nothing may be the one serving.
//  4. A group's own run may always hold that group's own services down, even on
//     a host it shares with another group. Cutting that host's power stops both,
//     so that is refused until the other group's primary has moved.
//
// Restarting or starting a service is not a stop and is not here.

// StopClaim is one thing that would stop work on one host.
type StopClaim struct {
	NodeID string
	// Unit is the service that would be held down and Address the service
	// address that would be taken off. Both empty for a power cut.
	Unit    string
	Address string
}

// ActionStopClaim is what one agent action would stop on the host it runs on.
func ActionStopClaim(operation string, parameters map[string]string, nodeID string) (StopClaim, bool) {
	switch operation {
	case "service.fence":
		return StopClaim{NodeID: nodeID, Unit: ServiceUnitName(parameters["service"])}, true
	case "vip.remove":
		return StopClaim{NodeID: nodeID, Address: parameters["vip"]}, true
	}
	return StopClaim{}, false
}

// StepStopClaims is everything one step of a procedure would stop, over every
// node it acts on and over its undo as well.
func StepStopClaims(step RunbookStep, runTargets []string) []StopClaim {
	claims := []StopClaim{}
	for _, half := range stepAndUndo(step) {
		for _, node := range StepTargets(step, runTargets) {
			if RunStepKind(half) == RunStepServer {
				if half.Operation == ServerStepPowerFence {
					claims = append(claims, StopClaim{NodeID: node})
				}
				continue
			}
			if claim, ok := ActionStopClaim(half.Operation, half.Parameters, node); ok {
				claims = append(claims, claim)
			}
		}
	}
	return claims
}

// GroupMove is what a group's own declarations say about where its primary is.
type GroupMove struct {
	// Run is the group's own declared run while it is under way.
	Run string
	// Ended is when the last one finished. A reading taken before it describes
	// the group as it was before the run and places nothing.
	Ended time.Time
}

// StopRecords is what the derivation reads, about the groups that name the
// hosts in question and no others.
type StopRecords struct {
	Groups     []ProtectionGroup
	Members    map[string]string
	GroupNodes map[string][]string
	Reports    map[string]ProtectionReport
	Names      map[string]string
	Moves      map[string]GroupMove
	// Unread is what of the above could not be read, empty where all of it was.
	Unread string
}

// StopRefused is why this may not be carried out, empty where it may.
// ownGroupID is the group whose declared run is asking, empty for everything
// that is not one.
func (records StopRecords) StopRefused(claim StopClaim, ownGroupID string) string {
	if ownGroupID != "" && claim.Unit != "" &&
		records.Members[ProtectionMemberKey(claim.NodeID, claim.Unit)] == ownGroupID {
		return ""
	}
	action := "cutting its power"
	switch {
	case claim.Unit != "":
		action = "holding " + claim.Unit + " down on it"
	case claim.Address != "":
		action = "taking the service address " + claim.Address + " off it"
	}
	for _, group := range records.Groups {
		if group.ID == ownGroupID || !slices.Contains(records.GroupNodes[group.ID], claim.NodeID) {
			continue
		}
		if why := records.mayHoldLivePrimary(group, claim.NodeID); why != "" {
			return fmt.Sprintf("%s, and %s could stop %s with nobody having declared it. %s",
				why, action, group.Name, stopWayOut(claim, group.Name, ownGroupID != ""))
		}
	}
	return ""
}

// stopWayOut is what a refusal ends on: the road that works, and the one that
// works when there is no time for it.
func stopWayOut(claim StopClaim, groupName string, ownRun bool) string {
	if claim.Address != "" {
		return fmt.Sprintf("Move it through the protection group %s: declare there and start that group's own failover, "+
			"failback or planned switch. If it cannot wait, take the address off on the host itself. That needs nothing "+
			"from KloudView", groupName)
	}
	road := fmt.Sprintf("Declare it on the protection group %s and start that group's own failover, failback or "+
		"planned switch: that run stops this host itself. ", groupName)
	if ownRun {
		road = fmt.Sprintf("This run may still hold its own group's services down here, which leaves %s alone. To cut "+
			"the power, switch %s over first. ", groupName, groupName)
	}
	return road + "If it cannot wait, switch the server off at the rack, at the power strip or on its controller's own " +
		"screen. That needs nothing from KloudView. Two people can then record what they saw in the recovery's run"
}

// primaryReading is one database reading of a group, as a host reported it.
type primaryReading struct {
	node, name, identity string
	timeline             int64
	primary              bool
}

// mayHoldLivePrimary is why this host must be taken as holding the group's live
// primary, empty where the records say it does not.
func (records StopRecords) mayHoldLivePrimary(group ProtectionGroup, nodeID string) string {
	host := records.Names[nodeID]
	if host == "" {
		host = nodeID
	}
	if records.Unread != "" {
		return fmt.Sprintf("%s belongs to the protection group %s, and %s could not be read just now, so nothing here "+
			"can say whether it holds that group's live primary", host, group.Name, records.Unread)
	}
	move := records.Moves[group.ID]
	if move.Run != "" {
		return fmt.Sprintf("%s belongs to the protection group %s, whose own run %s is still under way, so its live "+
			"primary may be on any of its hosts", host, group.Name, move.Run)
	}
	readings := records.readingsOf(group, move.Ended)
	clusters, declared := declaredDatabases(group)
	unplaced := false
	for _, cluster := range clusters {
		here, elsewhere, standby := false, false, false
		for _, reading := range readings {
			if cluster != "" && reading.name != cluster {
				continue
			}
			live := reading.primary && !superseded(reading, readings)
			here = here || live && reading.node == nodeID
			elsewhere = elsewhere || live && reading.node != nodeID
			standby = standby || !reading.primary && reading.node == nodeID
		}
		if here {
			return fmt.Sprintf("%s holds the live primary of the protection group %s", host, group.Name)
		}
		unplaced = unplaced || !elsewhere && !standby
	}
	if declared && unplaced {
		return fmt.Sprintf("%s belongs to the protection group %s, and no host of that group has reported holding its "+
			"primary since it last moved, so nothing here can say it is not this one", host, group.Name)
	}
	return ""
}

// readingsOf is every reading the group's hosts sent that still describes it.
func (records StopRecords) readingsOf(group ProtectionGroup, since time.Time) []primaryReading {
	readings := []primaryReading{}
	for _, node := range records.GroupNodes[group.ID] {
		report, reported := records.Reports[node]
		if !reported || report.ObservedAt.Before(since) {
			continue
		}
		for _, database := range report.Databases {
			if database.Cluster == nil {
				continue
			}
			readings = append(readings, primaryReading{
				node: node, name: database.Name, identity: database.Cluster.SystemIdentifier,
				timeline: database.Cluster.TimelineID, primary: database.Cluster.Role == ProtectionRolePrimary,
			})
		}
	}
	return readings
}

// superseded is whether another host reports the same cluster as a primary on
// a later timeline. A promote starts a new timeline, so the host left on the
// earlier one is the old primary and not the live one.
func superseded(reading primaryReading, readings []primaryReading) bool {
	return slices.ContainsFunc(readings, func(other primaryReading) bool {
		return other.primary && other.node != reading.node && reading.identity != "" &&
			other.identity == reading.identity && other.timeline > reading.timeline
	})
}

// declaredDatabases is the clusters a group names, and whether it declares a
// database at all. A group protected by copies alone names none, so the one
// empty name stands for any database its hosts report.
func declaredDatabases(group ProtectionGroup) ([]string, bool) {
	names, declared := []string{}, false
	for _, source := range group.Sources {
		switch {
		case source.Kind.IsReplication():
			declared = true
			names = append(names, source.Name)
		case source.Kind == SourcePgBackRest, source.Kind == SourceXtraBackup:
			declared = true
		}
	}
	if len(names) == 0 {
		return []string{""}, declared
	}
	sort.Strings(names)
	return slices.Compact(names), declared
}
