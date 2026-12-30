package domain

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// Say what is lost.
//
// Before anybody approves a failover they are told how much recent data may be
// lost, from the evidence, or that it cannot be known. Those are the only two
// answers. A figure this product cannot place is never shown as zero, and a
// figure it can place is never shown without what it does not cover beside it.
//
// Everything here is read from the agents' own protection reports, which
// docs/dr-protection.md sets out, and nothing is inferred from a figure that
// page says cannot carry it. In particular `Seconds_Behind_Source` places
// nothing on MySQL and MariaDB, and a PostgreSQL standby's pending bytes place
// nothing without `upstream.connected` beside them: a standby cut off from its
// primary reports nothing waiting to be replayed, which is the same reading as
// a standby that is byte-for-byte current.

// SourceLoss is how far one replication source is behind, or why that cannot
// be said.
type SourceLoss struct {
	SourceID string               `json:"sourceId"`
	Kind     ProtectionSourceKind `json:"kind"`
	NodeID   string               `json:"nodeId"`
	Name     string               `json:"name"`
	Engine   string               `json:"engine,omitempty"`
	// Known is whether this source's distance from its primary can be placed
	// at all.
	Known bool `json:"known"`
	// PendingBytes is what the standby has received and not replayed, from the
	// cluster's own two positions. Zero means everything it received has been
	// applied, which is not the same as everything the primary wrote.
	PendingBytes *int64 `json:"pendingBytes,omitempty"`
	// UnstoredBytes is what the primary has written and this standby has not
	// stored, in the primary's own reading. Only the way home reads it.
	UnstoredBytes *int64 `json:"unstoredBytes,omitempty"`
	// UpstreamObservedAt is when that primary was read. Nothing written after
	// it is in this figure.
	UpstreamObservedAt *time.Time `json:"upstreamObservedAt,omitempty"`
	// BehindSeconds is how long ago the last transaction this standby replayed
	// was written on its primary, by the primary's own clock.
	BehindSeconds *int `json:"behindSeconds,omitempty"`
	// Synchronous is whether the host that holds this cluster's primary says
	// that a commit it acknowledges waits for this standby. Nil where nothing
	// says, with SyncReason why.
	//
	// It is the one fact here that decides whether nought means nought.
	// PendingBytes and BehindSeconds are both read from the standby, and the
	// standby can only answer for what it received. With asynchronous
	// replication a commit the primary acknowledged to a client need never
	// have left that host, and no reading taken on the recovery side can see
	// it: measured on a real pair, where a planned switch of a healthy group
	// with everything up lost exactly one acknowledged write and every figure
	// on the recovery side read nought. With synchronous replication the
	// primary did not acknowledge it until this standby had it, so nought
	// outstanding here is nothing lost.
	Synchronous *bool  `json:"synchronous,omitempty"`
	SyncReason  string `json:"syncReason,omitempty"`
	// ObservedAt is when the reading was taken on the node, and AgeSeconds how
	// old it was when this was read.
	ObservedAt *time.Time `json:"observedAt,omitempty"`
	AgeSeconds int        `json:"ageSeconds,omitempty"`
	// Reason is why nothing can be placed, where Known is false. It names what
	// would fix it where anything would.
	Reason string `json:"reason,omitempty"`
}

// ExpectedLoss is the answer to "how much have we lost", for one group, at one
// moment.
type ExpectedLoss struct {
	// Side is the side the group would come up on: LossSideOriginal on a
	// failback. Empty on a record kept before the field was, which is the
	// recovery side.
	Side string `json:"side,omitempty"`
	// Known is whether every source here could be placed. One database nobody
	// could place makes the whole answer "it cannot be known": the figure of
	// the others beside it would read as the figure for the group.
	Known   bool         `json:"known"`
	Sources []SourceLoss `json:"sources"`
	// WorstBehindSeconds is the furthest behind any source that could be
	// placed, which is what the group's recovery point objective is read
	// against. Nil where nothing could be placed.
	WorstBehindSeconds *int `json:"worstBehindSeconds,omitempty"`
	// RPOMinutes is the group's own target, nil where it has none -- itself
	// something an approver is told rather than left to notice.
	RPOMinutes *int `json:"rpoMinutes,omitempty"`
	// OverRPO is whether what could be placed is already outside that target.
	// It is never true on evidence nobody could read: unknown is not "over".
	OverRPO bool `json:"overRpo"`
	// Unknowns is everything this figure does not cover, each one a sentence.
	// It is never empty: there is always something a position does not say.
	Unknowns []string `json:"unknowns"`
	// Summary is the sentence a console puts in front of an approver, in the
	// API's own words. A console writes its own, because a sentence with a
	// number in it cannot be translated whole.
	Summary string `json:"summary"`
	// SummaryKorean is that same sentence built again in Korean from the same
	// fields, because "a console writes its own" was not enough on its own:
	// every surface that showed this sentence to a Korean reader showed it in
	// English. The server's own Korean consequence list embedded the English
	// summary inside a Korean frame, so the most important sentence before a
	// real failover arrived half translated, and the console rendered the
	// English summary whatever language it was set to. A dictionary cannot
	// hold a sentence with a figure in it, which is what the comment above
	// means; building it twice from the fields is what it asks for.
	SummaryKorean string    `json:"summaryKorean"`
	ObservedAt    time.Time `json:"observedAt"`
}

// The two sides a group can come up on.
const (
	LossSideRecovery = "recovery"
	LossSideOriginal = "original"
)

// SideWords is that side, the way a sentence names it.
func (l ExpectedLoss) SideWords() string {
	if l.Side == LossSideOriginal {
		return "the original side"
	}
	return "the recovery side"
}

func (l ExpectedLoss) sideWordsKorean() string {
	if l.Side == LossSideOriginal {
		return "원래 쪽"
	}
	return "복구 쪽"
}

// LossInput is what an expected loss is read from. Everything in it comes from
// records this server already holds; nothing here reads a store or a network.
type LossInput struct {
	Group ProtectionGroup
	// Reports is the latest protection report for each node, by node id.
	Reports map[string]ProtectionReport
	// Kind is the procedure this figure is for, which says which of the two
	// sides the group would come up on. A source on the other side is the side
	// being left behind, and it is the standby's own position that places a
	// recovery point.
	Kind              string
	PrimarySideNodes  []string
	RecoverySideNodes []string
	Now               time.Time
}

// ReadExpectedLoss is how much recent data may be lost if this group moves now.
func ReadExpectedLoss(input LossInput) ExpectedLoss {
	loss := ExpectedLoss{
		Side: LossSideRecovery, Sources: []SourceLoss{}, Unknowns: []string{},
		RPOMinutes: input.Group.RPOMinutes, ObservedAt: input.Now,
	}
	if input.Kind == PlanFailback {
		loss.Side = LossSideOriginal
	}
	_, starting := PlanSides(input.Kind, input.PrimarySideNodes, input.RecoverySideNodes)
	replicating := 0
	for _, source := range input.Group.Sources {
		if !source.Kind.IsReplication() {
			continue
		}
		replicating++
		if !contains(starting, source.NodeID) {
			// A source on the side being left behind says what that side had,
			// not what the other side has. It is not where a recovery point is
			// read from.
			continue
		}
		loss.Sources = append(loss.Sources, readSourceLoss(source, input))
	}
	sort.Slice(loss.Sources, func(i, j int) bool { return loss.Sources[i].Name < loss.Sources[j].Name })
	loss.Known = len(loss.Sources) > 0
	for _, source := range loss.Sources {
		if !source.Known {
			loss.Known = false
			continue
		}
		if source.BehindSeconds != nil && (loss.WorstBehindSeconds == nil || *source.BehindSeconds > *loss.WorstBehindSeconds) {
			behind := *source.BehindSeconds
			loss.WorstBehindSeconds = &behind
		}
	}
	if loss.RPOMinutes != nil && loss.WorstBehindSeconds != nil {
		loss.OverRPO = *loss.WorstBehindSeconds > *loss.RPOMinutes*60
	}
	// The worst of some of them is not the worst of all of them.
	if slices.ContainsFunc(loss.Sources, func(source SourceLoss) bool { return source.BehindSeconds == nil }) {
		loss.WorstBehindSeconds = nil
	}
	loss.Unknowns = lossUnknowns(input, loss, replicating)
	loss.Summary = lossSummary(input.Group, loss)
	loss.SummaryKorean = LossSummaryKorean(loss)
	return loss
}

// readSourceLoss places one replication source, or says why it cannot be.
func readSourceLoss(source ProtectionSource, input LossInput) SourceLoss {
	placed := SourceLoss{SourceID: source.ID, Kind: source.Kind, NodeID: source.NodeID, Name: source.Name}
	report, ok := input.Reports[source.NodeID]
	if !ok {
		placed.Reason = "this node has sent no recovery evidence, so nothing here says where its copy of the data has got to"
		return placed
	}
	database, ok := protectionDatabaseNamed(report, source.Name)
	if !ok {
		placed.Reason = fmt.Sprintf("this node's evidence names no database called %q, so its own declaration at "+
			"/etc/kloudview/protection.json may not cover it", source.Name)
		return placed
	}
	placed.Engine = database.engine()
	observed := database.ObservedAt
	if !observed.IsZero() {
		placed.ObservedAt = &observed
		placed.AgeSeconds = int(input.Now.Sub(observed).Round(time.Second).Seconds())
	}
	if database.State != ProtectionRead {
		placed.Reason = fmt.Sprintf("this database could not be read (%s): %s", database.State, database.Reason)
		return placed
	}
	if placed.Engine != ProtectionEnginePostgreSQL {
		// docs/dr-protection.md measures this, on real servers, and it is the
		// reason there is no figure here: a replica cut off entirely reported a
		// small, plausible lag, and in one run reported being exactly nought
		// seconds behind. Nothing in this product places a recovery point from
		// Seconds_Behind_Source.
		placed.Reason = fmt.Sprintf("%s says how far behind a replica is in a figure this product will not place a "+
			"recovery point from: a replica cut off entirely reports a small, plausible lag. Read this one by hand",
			placed.Engine)
		return placed
	}
	cluster := database.Cluster
	if cluster == nil || cluster.Standby == nil {
		placed.Reason = "this cluster is not a standby, so there is no distance from a primary to read"
		return placed
	}
	standby := cluster.Standby
	if !standby.Upstream.Connected {
		// The measured ambiguity from docs/dr-protection.md: a standby cut off
		// from its primary reports nothing waiting to be replayed, which is the
		// same reading as one that is byte-for-byte current.
		placed.Reason = "this standby is not connected to its primary, so nothing waiting to be replayed means " +
			"nobody is sending rather than nothing is left. How much was written after it was cut off cannot be " +
			"read from here"
		if standby.Upstream.LastMessageReceiptAt != nil {
			placed.Reason += fmt.Sprintf(", and the last message it had from its primary was at %s",
				standby.Upstream.LastMessageReceiptAt.UTC().Format(time.RFC3339))
		}
		return placed
	}
	// A standby whose replay position is ahead of what it has received has not
	// started its receiver: recovery replays the WAL already on its disk
	// first, and the agent reports the difference as it stands rather than
	// inventing a floor, which docs/dr-protection.md sets out. The two
	// positions are then not comparable, so nothing here places a distance.
	//
	// It was placed. A failover declared in the two minutes after a standby's
	// agent started was judged on that first report, and the step printed
	// "ledger has -9465296 bytes received and not replayed" to the person
	// deciding whether to promote -- a negative byte count, from a reading
	// that said nothing. Measured on a real pair.
	if standby.PendingReplayBytes != nil && *standby.PendingReplayBytes < 0 {
		placed.Reason = fmt.Sprintf("this standby has replayed further than it has received, which is where a standby "+
			"is before its receiver has started: it is replaying what was already on its disk. Its two positions "+
			"cannot be compared until the receiver is running, so nothing here places how far behind it is. Its own "+
			"reading was taken %s", AgoWords(observed, input.Now))
		return placed
	}
	var leaving leavingView
	if input.Kind == PlanFailback {
		if leaving, placed.Reason = readLeavingSide(source, cluster, observed, input); placed.Reason != "" {
			return placed
		}
		placed.UnstoredBytes, placed.UpstreamObservedAt = leaving.standby.FlushBehindBytes, &leaving.observedAt
	}
	placed.Known = true
	placed.Synchronous, placed.SyncReason = readSyncState(source, cluster.SystemIdentifier, input)
	placed.PendingBytes = standby.PendingReplayBytes
	switch {
	case placed.UnstoredBytes != nil && *placed.UnstoredBytes > 0:
		// Everything received is replayed, and more is still on the other
		// side. Rounded up, because nought here would say nothing is missing.
		if standby.LastTransactionReplayAgeMS == nil {
			placed.Known = false
			placed.Reason = fmt.Sprintf("the side being left has %d bytes this standby has not stored, and this standby "+
				"has replayed no transaction since it started, so there is no time to measure that against. Wait for it "+
				"to catch up, then read this again", *placed.UnstoredBytes)
			return placed
		}
		behind := leaving.missingFor(standby, observed)
		seconds := max(1, int((behind+time.Second-1)/time.Second))
		placed.BehindSeconds = &seconds
	case standby.PendingReplayBytes != nil && *standby.PendingReplayBytes == 0:
		// Nothing received is waiting to be replayed, so nothing committed and
		// sent is missing here: the distance is nought.
		//
		// The age of the last replayed transaction is not that distance. On a
		// group nobody has written to for a few minutes it is the age of the
		// primary's last write, and reading it as a lag said a fully current
		// standby was five minutes behind, over a five-minute objective.
		// Measured on a real pair: a connected standby with nothing pending
		// reported 322 seconds behind and overRPO, and starting a write client
		// took it to nought within one reporting round. The cost of that
		// reading was not a wrong number on a screen -- the plan warned that
		// promoting would lose more than the group committed to, and
		// standby.position would have stopped a real recovery to ask a person
		// about a loss that was not there.
		//
		// What the primary wrote and had not yet sent is still not readable
		// from here, and lossUnknowns says so for every reading.
		zero := 0
		placed.BehindSeconds = &zero
	case standby.LastTransactionReplayAgeMS != nil:
		seconds := int(*standby.LastTransactionReplayAgeMS / 1000)
		placed.BehindSeconds = &seconds
	}
	return placed
}

// leavingView is the side being left's own reading of the copy the group is
// coming home to.
type leavingView struct {
	standby    ProtectionReplica
	observedAt time.Time
}

// missingFor is how long the side being left has held writes this standby does
// not have, for a standby known to be short.
//
// The standby's own answer is the age of the last write it replayed, as of its
// own reading. Where the other side was read later, a standby that has stopped
// taking anything has fallen further behind by then. Measured on a real pair:
// the copy read 71 seconds behind while the rows it lacked went back 114.
func (v leavingView) missingFor(standby *ProtectionStandby, observed time.Time) time.Duration {
	behind := time.Duration(*standby.LastTransactionReplayAgeMS) * time.Millisecond
	if !v.observedAt.After(observed) {
		return behind
	}
	since := observed.Add(-behind)
	if v.standby.ReplyAt != nil && v.standby.FlushLSN != standby.ReceiveLSN {
		// It moved on after its own reading, so its last answer to the other
		// side is the later of the two.
		since = *v.standby.ReplyAt
	}
	return max(behind, v.observedAt.Sub(since))
}

// readLeavingSide is what the side being left says about this standby, or why
// it cannot say how much of what it has written this standby has not stored.
//
// The way home starts from a standby somebody rebuilt by hand. One still
// catching up has replayed all it received and reads as nought behind on its
// own, while the rows written since the failover are only on the other side.
// That side is up and can be asked, so nought is said only where it says so.
func readLeavingSide(source ProtectionSource, standby *ProtectionCluster, observed time.Time, input LossInput) (leavingView, string) {
	leaving, _ := PlanSides(input.Kind, input.PrimarySideNodes, input.RecoverySideNodes)
	primaries := primariesOf(standby.SystemIdentifier, source.NodeID, input.Reports)
	if standby.SystemIdentifier == "" || len(primaries) != 1 || !contains(leaving, primaries[0].node) {
		return leavingView{}, "the side being left does not report itself as the one primary of this cluster, so nothing here " +
			"can say what it holds that this standby does not"
	}
	primary := primaries[0]
	// Both hosts are up on the way home, so one that missed a whole round of
	// reports is read as saying nothing rather than as still saying nought.
	for _, at := range []time.Time{observed, primary.observedAt} {
		if input.Now.Sub(at) > 2*ProtectionRoundInterval {
			return leavingView{}, fmt.Sprintf("one of the two sides was last read %s, and the side being left has been taking "+
				"writes since", AgoWords(at, input.Now))
		}
	}
	if primary.view == nil {
		return leavingView{}, "the side being left has not reported what its standbys are"
	}
	following := []ProtectionReplica{}
	for _, replica := range primary.view.Standbys {
		// A base backup being taken has a row here too and is not a standby.
		if replica.State != "backup" {
			following = append(following, replica)
		}
	}
	if len(following) == 0 {
		return leavingView{}, "the side being left reports no connected standby, so either this one follows something else or " +
			"that side was read before it connected. Wait for its next report. " + primary.view.StandbysReason
	}
	worst := following[0]
	for _, replica := range following {
		if replica.FlushBehindBytes == nil {
			return leavingView{}, "the side being left does not say how much its standby has stored. Its monitoring account " +
				"needs pg_monitor to read that"
		}
		if *replica.FlushBehindBytes > *worst.FlushBehindBytes {
			worst = replica
		}
	}
	if *worst.FlushBehindBytes > 0 && len(following) > 1 {
		return leavingView{}, fmt.Sprintf("the side being left has %d standbys, at least one of them is %d bytes short, and "+
			"nothing says which of them this is", len(following), *worst.FlushBehindBytes)
	}
	return leavingView{standby: worst, observedAt: primary.observedAt}, ""
}

// reportedPrimary is one host saying it holds a cluster's primary.
type reportedPrimary struct {
	node       string
	observedAt time.Time
	view       *ProtectionPrimary
}

// primariesOf is every host but one that reports a primary of this cluster, in
// a fixed order: reports arrive in a map, and an answer that depended on its
// order would change from one reading to the next.
func primariesOf(identity, except string, reports map[string]ProtectionReport) []reportedPrimary {
	found := []reportedPrimary{}
	for node, report := range reports {
		if node == except {
			continue
		}
		for _, database := range report.Databases {
			cluster := database.Cluster
			if cluster == nil || cluster.Role != ProtectionRolePrimary || cluster.SystemIdentifier != identity {
				continue
			}
			found = append(found, reportedPrimary{node: node, observedAt: database.ObservedAt, view: cluster.Primary})
			break
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].node < found[j].node })
	return found
}

// readSyncState is whether the host that holds this cluster's primary says a
// commit it acknowledges waits for this standby, read from that host's own
// report of its connected standbys.
//
// It answers true only where every standby the primary has is synchronous. The
// alternative would be matching one replica row to one node, and nothing in
// either reading reliably does that: application_name is whatever an operator
// put in primary_conninfo, and a client address is a route rather than an
// identity. Where every standby is synchronous, whichever one this is, it is
// synchronous -- which is the question, answered without guessing which row is
// this host.
//
// The primary is found by system identifier and not by name. A standby and its
// primary share one, and a cluster of the same name on another host is a
// different database whose position says nothing about this one.
func readSyncState(source ProtectionSource, identity string, input LossInput) (*bool, string) {
	if identity == "" {
		return nil, "this standby does not report its cluster's own identity, so the host holding the primary cannot be found to ask"
	}
	// Two hosts claiming one cluster's primary is an answer of its own: nothing
	// here can say which of them this standby follows.
	found := primariesOf(identity, source.NodeID, input.Reports)
	switch len(found) {
	case 0:
		return nil, "no host is reporting a primary of this cluster, so nothing says whether the commits it " +
			"acknowledged waited for this standby. Whatever it wrote and had not sent is not readable from the " +
			"recovery side"
	case 1:
		if found[0].view == nil {
			return nil, "the host holding this cluster's primary has not reported what its standbys are"
		}
		return syncStateOfStandbys(found[0].view)
	default:
		names := []string{}
		for _, primary := range found {
			names = append(names, primary.node)
		}
		return nil, fmt.Sprintf("%s each report themselves as this cluster's primary, so nothing here can say which "+
			"of them this standby was following, let alone whether its commits waited", englishList(names))
	}
}

// syncStateOfStandbys reads one primary's view of every standby it has.
func syncStateOfStandbys(primary *ProtectionPrimary) (*bool, string) {
	if len(primary.Standbys) == 0 {
		if primary.StandbysReason != "" {
			return nil, "the host holding the primary could not say what its standbys are: " + primary.StandbysReason
		}
		return nil, "the host holding the primary reports no connected standby at all, so nothing there is waiting " +
			"for this one"
	}
	synchronous, asynchronous := 0, 0
	for _, replica := range primary.Standbys {
		if replicaIsSynchronous(replica.SyncState) {
			synchronous++
			continue
		}
		asynchronous++
	}
	yes, no := true, false
	switch {
	case asynchronous == 0:
		return &yes, ""
	case synchronous == 0:
		return &no, "the host holding the primary acknowledges a commit without waiting for any standby, so a commit " +
			"it has already told a client about need never have left it"
	default:
		return nil, fmt.Sprintf("the host holding the primary waits for %d of its %d standbys and nothing in either "+
			"reading says which of them this is", synchronous, len(primary.Standbys))
	}
}

// replicaIsSynchronous is the sync states in which a commit waited. quorum is
// PostgreSQL's word for a standby in an ANY set, where the commit waited for
// some of a set this one belongs to; potential is a standby that would become
// synchronous if one ahead of it stopped, and has not, so a commit did not
// wait for it.
func replicaIsSynchronous(state string) bool {
	return state == "sync" || state == "quorum"
}

// protectionDatabaseNamed finds one database reading in a report by its name.
func protectionDatabaseNamed(report ProtectionReport, name string) (ProtectionDatabase, bool) {
	for _, database := range report.Databases {
		if database.Name == name {
			return database, true
		}
	}
	return ProtectionDatabase{}, false
}

// lossUnknowns is everything this figure does not cover. It is never empty,
// because a replication position never covers everything, and a screen that
// showed a figure with nothing beside it would be read as the whole answer.
func lossUnknowns(input LossInput, loss ExpectedLoss, replicating int) []string {
	unknowns := []string{}
	if replicating == 0 {
		unknowns = append(unknowns, "this group declares nothing that replicates, so there is no running copy of its "+
			"data to read a recovery point from. What a restore from a backup would lose is the backup's own age")
	} else if len(loss.Sources) == 0 {
		unknowns = append(unknowns, "this group's replication is declared on nodes that are not on "+loss.SideWords()+
			", so nothing here reads the copy that would be promoted")
	}
	for _, source := range loss.Sources {
		if !source.Known {
			unknowns = append(unknowns, fmt.Sprintf("%s: %s", source.Name, source.Reason))
			continue
		}
		if source.BehindSeconds == nil {
			unknowns = append(unknowns, fmt.Sprintf("%s has replayed no transaction since it started, so there is no "+
				"time to measure its distance against", source.Name))
		}
		if time.Duration(source.AgeSeconds)*time.Second > ProtectionRoundInterval {
			unknowns = append(unknowns, fmt.Sprintf("%s's reading is %s old, and the primary may have written more "+
				"since it was taken", source.Name, ageWords(time.Duration(source.AgeSeconds)*time.Second)))
		}
	}
	if loss.Known && loss.Side == LossSideOriginal {
		for _, source := range loss.Sources {
			if source.UpstreamObservedAt != nil {
				unknowns = append(unknowns, fmt.Sprintf("%s: the side being left was last read %s. What it accepts "+
					"between that reading and being stopped is not in this figure", source.Name,
					AgoWords(*source.UpstreamObservedAt, input.Now)))
			}
		}
	} else if loss.Known {
		unknowns = append(unknowns,
			"what a standby has received is what its primary managed to send. A primary that was writing when it "+
				"stopped had transactions in flight, and nothing on the recovery side can say how many")
	}
	for _, source := range loss.Sources {
		if !source.Known {
			continue
		}
		switch {
		case source.Synchronous == nil:
			unknowns = append(unknowns, fmt.Sprintf("%s: whether a commit its primary acknowledged waited for this "+
				"standby is not known here, so nought outstanding is nothing this reading can see rather than "+
				"nothing lost -- %s", source.Name, source.SyncReason))
		case !*source.Synchronous:
			unknowns = append(unknowns, fmt.Sprintf("%s replicates asynchronously, so a commit its primary already "+
				"told a client about need never have reached it. Measured on a real pair: a planned switch of a "+
				"healthy group lost one acknowledged write while every figure on the recovery side read nought",
				source.Name))
		}
	}
	if input.Group.RPOMinutes == nil {
		unknowns = append(unknowns, "this group has no recovery point objective, so there is no figure to read this against")
	}
	return unknowns
}

// lossSummary is the sentence an approver reads first.
func lossSummary(group ProtectionGroup, loss ExpectedLoss) string {
	if !loss.Known {
		return "how much recent data may be lost cannot be known from the evidence this group has. " +
			"Whoever approves this is deciding without that figure, and the record will say so"
	}
	words := loss.SideWords()
	if loss.WorstBehindSeconds == nil {
		return words + " is connected to its primary and has replayed everything it received, and there is no " +
			"transaction time to measure the distance against"
	}
	if *loss.WorstBehindSeconds == 0 && loss.Side == LossSideOriginal {
		return words + " has replayed everything it received, and the side being left had nothing it had not already " +
			"stored there when it was last read. What is written after that reading is not in this figure"
	}
	if *loss.WorstBehindSeconds == 0 {
		return words + " has replayed everything its primary sent it, so nothing that was committed and sent is " +
			"missing there. What the primary had written and not yet sent is not readable from here"
	}
	behind := ageWords(time.Duration(*loss.WorstBehindSeconds) * time.Second)
	if group.RPOMinutes == nil {
		return fmt.Sprintf("%s last replayed a transaction written %s ago, and this group has no recovery point "+
			"objective to read that against", words, behind)
	}
	if loss.OverRPO {
		return fmt.Sprintf("%s last replayed a transaction written %s ago, which is further behind than this group's "+
			"recovery point objective of %s. Promoting it now loses more than this group committed to",
			words, behind, Duration(*group.RPOMinutes))
	}
	return fmt.Sprintf("%s last replayed a transaction written %s ago, inside this group's recovery point objective of %s",
		words, behind, Duration(*group.RPOMinutes))
}

// LossSummaryKorean is lossSummary again in Korean, built from the same fields
// rather than translated from the finished English sentence.
//
// It takes the loss alone and not the group, because every figure it needs is
// already on the loss: the group's recovery point objective is copied onto it
// when it is worked out, for exactly this reason.
func LossSummaryKorean(loss ExpectedLoss) string {
	if !loss.Known {
		return "이 그룹이 가진 증거로는 최근 데이터가 얼마나 손실될 수 있는지 알 수 없습니다. " +
			"이것을 승인하는 사람은 그 수치 없이 결정하는 것이고, 기록에도 그렇게 남습니다"
	}
	side := loss.sideWordsKorean()
	if loss.WorstBehindSeconds == nil {
		return side + "은 주 서버에 연결되어 있고 받은 것을 모두 재생했으며, " +
			"그 거리를 견줄 트랜잭션 시각이 없습니다"
	}
	if *loss.WorstBehindSeconds == 0 && loss.Side == LossSideOriginal {
		return side + "은 받은 것을 모두 재생했고, 떠나는 쪽을 마지막으로 읽었을 때 원래 쪽에 저장되지 않은 것은 없었습니다. " +
			"그 뒤에 쓰인 것은 이 수치에 들어 있지 않습니다"
	}
	if *loss.WorstBehindSeconds == 0 {
		return "복구 쪽은 주 서버가 보낸 것을 모두 재생했으므로, 커밋되어 전송된 것 가운데 그쪽에 없는 것은 없습니다. " +
			"주 서버가 쓰고 아직 보내지 않은 것은 여기서 읽을 수 없습니다"
	}
	behind := ageWordsKorean(time.Duration(*loss.WorstBehindSeconds) * time.Second)
	if loss.RPOMinutes == nil {
		return fmt.Sprintf("%s이 마지막으로 재생한 트랜잭션은 %s 전에 쓰인 것이고, "+
			"이 그룹에는 그것을 견줄 복구시점목표가 없습니다", side, behind)
	}
	if loss.OverRPO {
		return fmt.Sprintf("%s이 마지막으로 재생한 트랜잭션은 %s 전에 쓰인 것으로, "+
			"이 그룹의 복구시점목표 %s보다 더 뒤처져 있습니다. 지금 승격하면 이 그룹이 약속한 것보다 더 많이 잃습니다",
			side, behind, DurationKorean(*loss.RPOMinutes))
	}
	return fmt.Sprintf("%s이 마지막으로 재생한 트랜잭션은 %s 전에 쓰인 것으로, "+
		"이 그룹의 복구시점목표 %s 안에 있습니다", side, behind, DurationKorean(*loss.RPOMinutes))
}

// ageWordsKorean is ageWords in Korean. Korean agrees no verb with a count, so
// there is no plural to get wrong here.
func ageWordsKorean(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%d초", int(d.Seconds()))
	}
	return fmt.Sprintf("%d분 %d초", int(d.Minutes()), int(d.Seconds())%60)
}

// DurationKorean is Duration in Korean, to the same breaks.
func DurationKorean(minutes int) string {
	switch {
	case minutes == 0:
		return "0분"
	case minutes%(24*60) == 0:
		return fmt.Sprintf("%d일", minutes/(24*60))
	case minutes%60 == 0:
		return fmt.Sprintf("%d시간", minutes/60)
	default:
		return fmt.Sprintf("%d분", minutes)
	}
}

// NoLossUnproven is why this reading does not prove that nothing was lost,
// empty where it does.
//
// A procedure that holds the standby to nought seconds behind is promising
// that nothing has to be lost, and that is the one promise a reading taken on
// the recovery side cannot keep by itself: see the comment on
// SourceLoss.Synchronous. It is kept where the host holding the primary says a
// commit it acknowledges waits for this standby, and nowhere else.
func NoLossUnproven(loss ExpectedLoss) string {
	for _, source := range loss.Sources {
		if !source.Known {
			continue
		}
		if source.Synchronous == nil {
			return fmt.Sprintf("this step allows nothing to be lost, and nothing here can say that nothing would be. "+
				"Every figure it reads is taken on the recovery side, and the recovery side can only answer for what "+
				"it received: %s. Whether to promote on that is a person's decision", source.SyncReason)
		}
		if !*source.Synchronous {
			return fmt.Sprintf("this step allows nothing to be lost, and %s replicates asynchronously: its primary "+
				"acknowledges a commit without waiting for this standby, so a commit a client was already told about "+
				"need never have reached it. The recovery side reading nought behind cannot see such a commit, and "+
				"on a real pair exactly that lost one acknowledged write on a planned switch of a healthy group. "+
				"Whether to promote anyway is a person's decision", source.Name)
		}
	}
	return ""
}

// AgoWords is how long before now a reading was taken, for a sentence that has
// to say how old its evidence is. A reading from the future -- a node whose
// clock is ahead -- says so rather than reading as nought seconds old.
func AgoWords(at, now time.Time) string {
	if at.IsZero() {
		return "at a time it did not record"
	}
	if at.After(now) {
		return fmt.Sprintf("%s in the future by this server's clock, so one of the two clocks is wrong",
			TrafficDuration(int(at.Sub(now).Seconds())))
	}
	return TrafficDuration(int(now.Sub(at).Seconds())) + " ago"
}
