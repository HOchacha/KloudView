package domain

import (
	"fmt"
	"slices"
	"sort"
)

// Whose data is this, and who else could still be writing it.
//
// failover_safety.go holds a run to what the run says about itself: the list of
// servers the group gave it, and the nodes its own fence steps aimed at. Both
// are the run's own word. A hand-written procedure, a run that names no group,
// a one-off operation and a batch each say whatever their author wanted, and
// every one of them could fence a server that has nothing to do with a group
// and then promote that group's standby, move its address or start its unit
// while its primary was up and taking writes on another host.
//
// So before anything is let through, the server derives from its own records
// what the action would write and who else could write the same data, and the
// run is held to that answer whatever it says about itself. The records are the
// protection groups an operator wrote down, the protection reports the agents
// send, and what each host's privileged helper says it would act on. Nothing
// here is derived from the run.
//
// The rule, in full:
//
//  1. Records that place a thing in more than one protection group refuse it.
//     Nothing can then say which group's failover this is.
//  2. Records that place it in exactly one group require, for the three
//     actions that are a failover -- the promote, the address and the traffic
//     switch -- that the run be that group's own failover, failback or planned
//     switch, under a declaration somebody made and a second person approved.
//  3. Whatever the records say about the group, every server they say could
//     still be writing this data must have settled in this run, by a fence that
//     proved it or by two people's word.
//  4. Records that cannot say who else could write refuse it, and the refusal
//     says what would make it answerable. Unknown is not "nobody": a product
//     that cannot see who writes a bank's ledger must not be the one to say
//     nothing does.
//
// Starting or restarting a unit is not in 2. A start is not a failover, and
// holding every start of a group's unit behind a declaration would refuse the
// ordinary service recovery that most of this product is for. It is in 3: a
// group's unit is started only where no other server is reported holding a
// primary of that group's data. That is what makes the same rule allow a
// restart on the side that holds the primary and refuse one on the side that
// does not.

// ClusterPrimary is one node saying its copy of a database cluster is the
// primary: the copy that accepts writes. It is the strongest statement this
// server holds about who could still be writing a group's data, because it is
// the cluster's own answer about itself rather than anybody's configuration.
type ClusterPrimary struct {
	NodeID   string `json:"nodeId"`
	Identity string `json:"identity,omitempty"`
	Name     string `json:"name,omitempty"`
}

// WriteClaimKind is what sort of thing an action would let a host write.
type WriteClaimKind string

const (
	// ClaimCluster is a database cluster, named by a promote.
	ClaimCluster WriteClaimKind = "cluster"
	// ClaimAddress is a service address, named by an address move.
	ClaimAddress WriteClaimKind = "address"
	// ClaimService is one unit, named by a start or a restart.
	ClaimService WriteClaimKind = "service"
	// ClaimTraffic is a group's traffic, which names the group itself.
	ClaimTraffic WriteClaimKind = "traffic"
)

// WriteClaim is what one action would let one host write.
type WriteClaim struct {
	Kind WriteClaimKind `json:"kind"`
	// Name is the cluster, the address or the unit, as the action names it.
	// Empty for traffic, which is the group's own.
	Name string `json:"name,omitempty"`
	// Identity is the cluster's own system identifier, where the action
	// carries one. A standby rebuilt from somewhere else has a different one,
	// which is why a name alone does not say which data this is.
	Identity string `json:"identity,omitempty"`
	// NodeID is the host the action would run on.
	NodeID string `json:"nodeId"`
}

// Words is how a refusal names what would be written.
func (c WriteClaim) Words() string {
	switch c.Kind {
	case ClaimCluster:
		return "the database cluster " + c.Name
	case ClaimAddress:
		return "the service address " + c.Name
	case ClaimService:
		return "the unit " + c.Name
	case ClaimTraffic:
		return "this group's traffic"
	}
	return string(c.Kind)
}

// ActionWriteClaim is what one agent action would let the host it runs on
// write, and false for every action that writes nothing this rule is about.
//
// A start and a restart are claims like the others. Whether either could make a
// second writer is not a question about the action: it is a question about
// whether the unit belongs to a group whose data is live elsewhere, which only
// the records can answer. So the claim is always made and the answer decides.
func ActionWriteClaim(operation string, parameters map[string]string, nodeID string) (WriteClaim, bool) {
	switch operation {
	case "postgres.promote":
		return WriteClaim{Kind: ClaimCluster, Name: parameters["cluster"],
			Identity: parameters["systemIdentifier"], NodeID: nodeID}, true
	case "vip.add":
		return WriteClaim{Kind: ClaimAddress, Name: parameters["vip"], NodeID: nodeID}, true
	case "service.start", "service.restart":
		return WriteClaim{Kind: ClaimService, Name: ServiceUnitName(parameters["service"]), NodeID: nodeID}, true
	}
	return WriteClaim{}, false
}

// StepWriteClaims is everything one step of a procedure would let a host write,
// over every node it acts on and over its undo as well. A rule that read only
// the step's own half would be got round by declaring the promote as an undo.
func StepWriteClaims(step RunbookStep, runTargets []string) []WriteClaim {
	claims := []WriteClaim{}
	for _, half := range stepAndUndo(step) {
		if RunStepKind(half) == RunStepServer {
			if half.Operation == ServerStepTrafficSwitch {
				claims = append(claims, WriteClaim{Kind: ClaimTraffic})
			}
			continue
		}
		for _, node := range StepTargets(step, runTargets) {
			if claim, ok := ActionWriteClaim(half.Operation, half.Parameters, node); ok {
				claims = append(claims, claim)
			}
		}
	}
	return claims
}

// WriteOwnership is what the server's own records say about one claim.
type WriteOwnership struct {
	Claim WriteClaim `json:"claim"`
	// GroupID and GroupName are the one protection group the records place
	// this data in. Both empty where they place it in none.
	GroupID   string `json:"groupId,omitempty"`
	GroupName string `json:"groupName,omitempty"`
	// AmbiguousGroups are the groups the records place it in where that is
	// more than one. Nothing can then say which failover this would be.
	AmbiguousGroups []string `json:"ambiguousGroups,omitempty"`
	// Writers is every other server the records say could still be writing
	// this data. Each has to have settled in the run before anything writes.
	Writers []string `json:"writers"`
	// WriterWords names each writer the way a person reads it, in the same
	// order as Writers.
	WriterWords []string `json:"writerWords"`
	// Gone are the writers whose word is in: two people have said in this run
	// that the host is off or cut off, and it has not been heard from since.
	// Only an address is settled this way, because the hosts that declare one
	// are asked of the whole fleet and a run fences only its own.
	Gone []string `json:"gone,omitempty"`
	// Unknown is why the records cannot say who else could write, empty where
	// they can. It is a refusal and never a pass.
	Unknown string `json:"unknown,omitempty"`
	// Unread is why the records themselves could not be read. Unlike Unknown,
	// no fence answers it: the server that has to be stopped may be the one the
	// failed read would have named.
	Unread string `json:"unread,omitempty"`
}

func (o WriteOwnership) unreadWords() string {
	return fmt.Sprintf("%s would be written on %s, and %s could not be read just now, so nothing here can say who "+
		"else is writing it. Try again once KloudView's own database answers", o.Claim.Words(), o.Claim.NodeID, o.Unread)
}

// declarationGated is whether this kind of claim may only be written through a
// group's own failover path. The promote, the address and the traffic switch
// are the three steps a failover is made of; a start is not one of them.
func declarationGated(kind WriteClaimKind) bool {
	return kind == ClaimCluster || kind == ClaimAddress || kind == ClaimTraffic
}

// WriteRefusedByOwnership is why this run may not carry out an action on this
// claim now, empty where it may. It reads the server's own records and nothing
// the run says about itself.
//
// settled is what the run has actually stopped from writing, which is
// SettledFences read from the run's record.
func WriteRefusedByOwnership(run RunbookRun, ownership WriteOwnership, settled []FenceSettlement) string {
	claim := ownership.Claim
	if ownership.Unread != "" {
		return ownership.unreadWords()
	}
	if len(ownership.AmbiguousGroups) > 1 {
		return fmt.Sprintf("%s is named by %s, and nothing says which of them this would be a failover of. "+
			"Leave it named by one group, or do this through the group whose data it is",
			claim.Words(), englishList(ownership.AmbiguousGroups))
	}
	if ownership.GroupID != "" && declarationGated(claim.Kind) {
		if run.GroupID != ownership.GroupID {
			return fmt.Sprintf("%s belongs to %s, and this run is not that group's failover. A group's data is "+
				"written through that group's own failover, failback or planned switch, which somebody declares and "+
				"a second person approves. A procedure that reached the same end by another road would be a recovery "+
				"with nobody's name on it", claim.Words(), ownership.groupWords())
		}
		if run.DeclarationID == "" {
			return fmt.Sprintf("%s belongs to %s, and no declaration authorises this run. Nothing writes a group's "+
				"data until somebody has declared a disaster, a drill or a planned switch for it and a second person "+
				"has approved it", claim.Words(), ownership.groupWords())
		}
	}
	held := map[string]bool{}
	for _, fence := range settled {
		held[fence.NodeID] = true
	}
	missing := []string{}
	for index, writer := range ownership.Writers {
		if held[writer] || slices.Contains(ownership.Gone, writer) {
			continue
		}
		name := writer
		if index < len(ownership.WriterWords) && ownership.WriterWords[index] != "" {
			name = ownership.WriterWords[index]
		}
		missing = append(missing, name)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Sprintf("%s would be written on %s while %s could still be writing the same data, and nothing in "+
			"this run has stopped %s. %s", claim.Words(), claim.NodeID, englishList(missing),
			pluralThem(len(missing)), writerWayOut(claim.Kind))
	}
	if ownership.Unknown != "" {
		// Nothing here can place this data at all. Stopping every server this
		// run touches is then the whole of what a run can do about it, and a
		// run that left one of its own servers writing has not done it.
		//
		// This is where the rule stops short of refusing outright, and it is a
		// deliberate stop. A customer whose cluster is not in a protection
		// group yet still has the hand-written procedure this product shipped
		// before groups existed, and that procedure fences the old primary
		// before it promotes. Refusing it would be refusing on no evidence
		// rather than on evidence of danger. What is NOT let through is the
		// same procedure with another of its own servers left alone, which is
		// how an unrelated fence stands in for the real one.
		others := []string{}
		for _, node := range run.TargetIDs {
			if node != claim.NodeID && !held[node] {
				others = append(others, node)
			}
		}
		if len(others) > 0 {
			sort.Strings(others)
			return fmt.Sprintf("%s would be written on %s, and %s Until then every other server this run names has "+
				"to have been stopped from writing, and %s %s not. %s", claim.Words(), claim.NodeID,
				ownership.Unknown, englishList(others), wasOrWere(len(others)), fenceWayOut())
		}
	}
	return ""
}

// writerWayOut is what a refusal over an unsettled writer ends on. A host that
// only declares an address may be gone for good, and no fence reaches it.
func writerWayOut(kind WriteClaimKind) string {
	if kind != ClaimAddress {
		return fenceWayOut()
	}
	return fenceWayOut() + " A host that is gone for good stops counting once somebody removes it from KloudView. For one " +
		"that is only off, two people can record that in this run, and this step can then be sent again. A host nobody " +
		"has heard from is not one of these: it may still hold the address"
}

func wasOrWere(count int) string {
	if count == 1 {
		return "was"
	}
	return "were"
}

// WriteRefusedWithNoRun is why an action asked for outside a procedure may not
// be carried out: a one-off operation, or a batch.
//
// There is no run, so there is no fence to read, no declaration and no record
// of what settled. Every writer the records name is therefore unsettled, and a
// claim the records place in a group is refused outright, with the failover
// path named. What is left through is the case the records can answer safely:
// data in no group that nothing else could be writing.
func WriteRefusedWithNoRun(ownership WriteOwnership) string {
	claim := ownership.Claim
	if ownership.Unread != "" {
		return ownership.unreadWords()
	}
	if len(ownership.AmbiguousGroups) > 1 {
		return fmt.Sprintf("%s is named by %s, and nothing says whose data this is",
			claim.Words(), englishList(ownership.AmbiguousGroups))
	}
	// The declaration gate, and only for the three actions that are a
	// failover. A start is not one, here as everywhere else: holding every
	// one-off start of a protected unit behind a declaration would refuse the
	// ordinary service recovery most of this product is for -- a group's
	// database restarted on the side that holds its primary, which is the
	// commonest thing anybody does with this route.
	//
	// A start is held to the writers below instead, which is the same rule it
	// is held to inside a run.
	if ownership.GroupID != "" && declarationGated(claim.Kind) {
		return fmt.Sprintf("%s belongs to %s. One operation on one host carries no declaration, no approval and no "+
			"fence, so there is nothing here to hold it to. Start this group's failover, failback or planned switch "+
			"from the group itself, where a person declares it, a second person approves it and every server that "+
			"could still write is stopped first", claim.Words(), ownership.groupWords())
	}
	if ownership.Unknown != "" {
		return fmt.Sprintf("%s would be written on %s, and %s One operation on one host fences nothing, so there is "+
			"no way to settle it here", claim.Words(), claim.NodeID, ownership.Unknown)
	}
	if len(ownership.Writers) > 0 {
		words := ownership.WriterWords
		if len(words) != len(ownership.Writers) {
			words = ownership.Writers
		}
		return fmt.Sprintf("%s would be written on %s while %s could still be writing the same data. One operation "+
			"on one host fences nothing, so there is no way to stop %s first. A host that is gone for good stops "+
			"counting once somebody removes it from KloudView",
			claim.Words(), claim.NodeID, englishList(words), pluralThem(len(words)))
	}
	return ""
}

// groupWords names the group the way a person reads it.
func (o WriteOwnership) groupWords() string {
	if o.GroupName != "" {
		return fmt.Sprintf("the protection group %s", o.GroupName)
	}
	return fmt.Sprintf("the protection group %s", o.GroupID)
}

func pluralThem(count int) string {
	if count == 1 {
		return "it"
	}
	return "them"
}

// ---- reading the records ----

// OwnershipRecords is everything the derivation reads. It is one struct so that
// the plan route, the engine and the one-off operation route read the same
// records and reach the same answer, and so that the rule itself can be read
// and tested without a server.
type OwnershipRecords struct {
	// Groups is every protection group this server holds.
	Groups []ProtectionGroup
	// Members is every service's group, by ProtectionMemberKey.
	Members map[string]string
	// GroupNodes is every node each group names, by group id.
	GroupNodes map[string][]string
	// Reports is the latest protection report for the nodes the groups name.
	// It answers what each of a group's own hosts says about itself.
	Reports map[string]ProtectionReport
	// Primaries is every node in the fleet whose own reading says it holds a
	// primary of one of the clusters being claimed, which is the one question
	// that cannot be answered from a group's nodes alone: a host in no group at
	// all can be holding the primary of a cluster a group's standby is about to
	// be promoted into.
	Primaries []ClusterPrimary
	// Actuators is what the privileged helper says on every host in the fleet
	// that declares an address being claimed.
	Actuators map[string]ActuatorDeclaration
	// Names is each node as a person reads it.
	Names map[string]string
	// Traffic is each group's traffic switch, by group id.
	Traffic map[string]TrafficSwitch
	// Unread is what of the above could not be read, empty where all of it
	// was. A list that could not be read is not an empty list, so every claim
	// is refused until it can be.
	Unread string
}

// OwnershipOf is what the records say about one claim.
func (records OwnershipRecords) OwnershipOf(claim WriteClaim, runGroupID string) WriteOwnership {
	switch claim.Kind {
	case ClaimCluster:
		return records.clusterOwnership(claim)
	case ClaimAddress:
		return records.addressOwnership(claim)
	case ClaimService:
		return records.serviceOwnership(claim)
	case ClaimTraffic:
		return records.trafficOwnership(claim, runGroupID)
	}
	return WriteOwnership{Claim: claim, Writers: []string{}, WriterWords: []string{}}
}

// clusterOwnership is whose database cluster this is.
//
// The group is the one that declares a replicated source of this name. The
// servers that could still be writing it are every other node that group
// declares the same source on -- which covers a primary that has stopped
// reporting entirely, the case of the night -- and every node anywhere whose
// own reading says it holds a primary of this exact cluster identity.
func (records OwnershipRecords) clusterOwnership(claim WriteClaim) WriteOwnership {
	ownership := records.blank(claim)
	named := []string{}
	writers := map[string]bool{}
	for _, group := range records.Groups {
		holds := false
		for _, source := range group.Sources {
			if !source.Kind.IsReplication() || source.Name != claim.Name {
				continue
			}
			holds = true
			if source.NodeID != claim.NodeID {
				writers[source.NodeID] = true
			}
		}
		if holds {
			named = append(named, group.Name)
			ownership.GroupID, ownership.GroupName = group.ID, group.Name
		}
	}
	placed := false
	for _, primary := range records.Primaries {
		if claim.Identity != "" && primary.Identity != claim.Identity && primary.Name != claim.Name {
			continue
		}
		if claim.Identity == "" && primary.Name != claim.Name {
			continue
		}
		placed = true
		if primary.NodeID != claim.NodeID {
			writers[primary.NodeID] = true
		}
	}
	if len(named) > 1 {
		sort.Strings(named)
		ownership.AmbiguousGroups = named
		ownership.GroupID, ownership.GroupName = "", ""
	}
	// Only a primary places an ungrouped cluster. A standby's own report says
	// the cluster exists, and leaves its primary on a host nobody has heard from.
	if len(named) == 0 && !placed {
		ownership.Unknown = fmt.Sprintf("no protection group declares a replicated source named %s and no host has "+
			"reported holding the primary of that cluster, so nothing here can say which server could still be "+
			"writing it. Put this cluster in a protection group, on both the host that holds it and the host that "+
			"would take it over, and this becomes a question KloudView can answer.", claim.Name)
	}
	return records.withWriters(ownership, writers)
}

// addressOwnership is whose service address this is.
//
// An address is a thing exactly one host may answer for, so every other host
// whose privileged helper declares an address of this name is a host that could
// be answering for it now. A name no host declares at all cannot be placed, and
// is refused rather than guessed at.
func (records OwnershipRecords) addressOwnership(claim WriteClaim) WriteOwnership {
	ownership := records.blank(claim)
	writers := map[string]bool{}
	declaring := []string{}
	for node, declaration := range records.Actuators {
		if declaration.State != ActuatorDeclarationRead || !slices.Contains(declaration.Addresses, claim.Name) {
			continue
		}
		declaring = append(declaring, node)
		if node != claim.NodeID {
			writers[node] = true
		}
	}
	if len(declaring) == 0 {
		ownership.Unknown = fmt.Sprintf("no host's privileged helper has told this server that it declares an "+
			"address named %s, so nothing here can say which other host could be answering for it. The hosts that "+
			"may hold this address have to declare it before KloudView will move it.", claim.Name)
		return records.withWriters(ownership, writers)
	}
	named := records.groupsOfNodes(declaring)
	switch len(named) {
	case 0:
	case 1:
		ownership.GroupID, ownership.GroupName = named[0].ID, named[0].Name
	default:
		for _, group := range named {
			ownership.AmbiguousGroups = append(ownership.AmbiguousGroups, group.Name)
		}
		sort.Strings(ownership.AmbiguousGroups)
	}
	return records.withWriters(ownership, writers)
}

// serviceOwnership is whose unit this is.
//
// A unit no group names is one host's own service and nothing here is about it.
// A unit a group names may be started only where no other server is reported
// holding a primary of that group's data: a database unit whose data directory
// holds no standby signal comes up as a primary, and an application unit starts
// writing the moment its own scheduled jobs do.
func (records OwnershipRecords) serviceOwnership(claim WriteClaim) WriteOwnership {
	ownership := records.blank(claim)
	groupID := ""
	for key, id := range records.Members {
		if key == ProtectionMemberKey(claim.NodeID, claim.Name) {
			groupID = id
			break
		}
	}
	if groupID == "" {
		return ownership
	}
	group, ok := records.group(groupID)
	if !ok {
		return ownership
	}
	ownership.GroupID, ownership.GroupName = group.ID, group.Name
	clusters := map[string]bool{}
	for _, source := range group.Sources {
		if source.Kind.IsReplication() {
			clusters[source.Name] = true
		}
	}
	writers := map[string]bool{}
	silent := []string{}
	for _, node := range records.GroupNodes[group.ID] {
		if node == claim.NodeID {
			continue
		}
		report, reported := records.Reports[node]
		if !reported {
			// A host that has sent nothing is not a host that is not writing.
			// Collected rather than skipped: see below.
			silent = append(silent, node)
			continue
		}
		for _, database := range report.Databases {
			if database.Cluster == nil || database.Cluster.Role != ProtectionRolePrimary {
				continue
			}
			if len(clusters) > 0 && !clusters[database.Name] {
				continue
			}
			writers[node] = true
		}
	}
	// A silent host only matters where nothing else in this group is known to
	// be writing. Where one is, that is the stricter and the more specific
	// answer, and it names a host instead of a silence.
	//
	// And it does not matter at all where the host being started on holds the
	// primary itself: that is this group's database being restarted where its
	// primary is, which is service recovery and the commonest thing anybody
	// asks of this product. Holding it behind a sibling's silence would refuse
	// ordinary recovery every time an agent went quiet anywhere in the group.
	//
	// What is left is the case that matters: a start on a host that is not the
	// primary, while a host that could be is saying nothing. That is not a
	// host that has stopped writing. It is a host nobody has heard from.
	if len(writers) == 0 && len(silent) > 0 && !records.holdsPrimary(claim.NodeID, group, clusters) {
		sort.Strings(silent)
		ownership.Unknown = fmt.Sprintf("%s belongs to %s, this host does not hold that group's primary, and %s %s "+
			"sent no recovery evidence, so nothing here can say whether %s is still writing this group's data",
			claim.Words(), group.Name, englishList(silent), hasHave(len(silent)), theyIt(len(silent)))
	}
	return records.withWriters(ownership, writers)
}

// holdsPrimary reports whether one node's own evidence says it holds a primary
// of this group's data.
func (records OwnershipRecords) holdsPrimary(nodeID string, group ProtectionGroup, clusters map[string]bool) bool {
	report, reported := records.Reports[nodeID]
	if !reported {
		return false
	}
	for _, database := range report.Databases {
		if database.Cluster == nil || database.Cluster.Role != ProtectionRolePrimary {
			continue
		}
		if len(clusters) > 0 && !clusters[database.Name] {
			continue
		}
		return true
	}
	return false
}

// hasHave and theyIt keep one silent host reading as one host.
func hasHave(count int) string {
	if count == 1 {
		return "has"
	}
	return "have"
}

func theyIt(count int) string {
	if count == 1 {
		return "it"
	}
	return "they"
}

// trafficOwnership is the group whose traffic this is, which is the run's own
// group: a traffic switch is a group step and a run that names no group is
// refused before it starts. What could still be writing is every other node of
// that group whose own reading says it holds a primary.
func (records OwnershipRecords) trafficOwnership(claim WriteClaim, runGroupID string) WriteOwnership {
	ownership := records.blank(claim)
	if runGroupID == "" {
		ownership.Unknown = "this run names no protection group, so nothing here can say whose traffic this is."
		return ownership
	}
	group, ok := records.group(runGroupID)
	if !ok {
		ownership.Unknown = fmt.Sprintf("this run names the protection group %s, which this server no longer "+
			"holds, so nothing here can say whose traffic this is.", runGroupID)
		return ownership
	}
	ownership.GroupID, ownership.GroupName = group.ID, group.Name
	if switchRecord, held := records.Traffic[group.ID]; held && switchRecord.GroupID != group.ID {
		ownership.Unknown = fmt.Sprintf("the traffic switch this server holds for %s names the group %s instead, "+
			"so nothing here can say whose traffic would move.", group.Name, switchRecord.GroupID)
		return ownership
	}
	return ownership
}

func (records OwnershipRecords) blank(claim WriteClaim) WriteOwnership {
	return WriteOwnership{Claim: claim, Writers: []string{}, WriterWords: []string{}, Unread: records.Unread}
}

// withWriters puts the writers on the answer in one order, with the names a
// person reads beside the ids.
func (records OwnershipRecords) withWriters(ownership WriteOwnership, writers map[string]bool) WriteOwnership {
	for node := range writers {
		ownership.Writers = append(ownership.Writers, node)
	}
	sort.Strings(ownership.Writers)
	for _, node := range ownership.Writers {
		name := records.Names[node]
		if name == "" {
			name = node
		}
		ownership.WriterWords = append(ownership.WriterWords, name)
	}
	return ownership
}

func (records OwnershipRecords) group(id string) (ProtectionGroup, bool) {
	for _, group := range records.Groups {
		if group.ID == id {
			return group, true
		}
	}
	return ProtectionGroup{}, false
}

// groupsOfNodes is every group that names any of these nodes, counted once.
func (records OwnershipRecords) groupsOfNodes(nodes []string) []ProtectionGroup {
	seen := map[string]bool{}
	named := []ProtectionGroup{}
	for _, group := range records.Groups {
		for _, node := range records.GroupNodes[group.ID] {
			if !slices.Contains(nodes, node) || seen[group.ID] {
				continue
			}
			seen[group.ID] = true
			named = append(named, group)
		}
	}
	sort.Slice(named, func(i, j int) bool { return named[i].ID < named[j].ID })
	return named
}
