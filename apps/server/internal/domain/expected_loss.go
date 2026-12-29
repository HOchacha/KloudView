package domain

import (
	"fmt"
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
	// BehindSeconds is how long ago the last transaction this standby replayed
	// was written on its primary, by the primary's own clock.
	BehindSeconds *int `json:"behindSeconds,omitempty"`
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
	// Known is whether any source here could be placed. False means the whole
	// answer is "it cannot be known", which is an answer and is said as one.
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
	Summary    string    `json:"summary"`
	ObservedAt time.Time `json:"observedAt"`
}

// LossInput is what an expected loss is read from. Everything in it comes from
// records this server already holds; nothing here reads a store or a network.
type LossInput struct {
	Group ProtectionGroup
	// Reports is the latest protection report for each node, by node id.
	Reports map[string]ProtectionReport
	// RecoverySideNodes is the nodes the group would come up on. A source on
	// any other node is the side being left behind, and it is the standby's
	// own position that places a recovery point.
	RecoverySideNodes []string
	Now               time.Time
}

// ReadExpectedLoss is how much recent data may be lost if this group comes up
// on its recovery side now.
func ReadExpectedLoss(input LossInput) ExpectedLoss {
	loss := ExpectedLoss{
		Sources: []SourceLoss{}, Unknowns: []string{},
		RPOMinutes: input.Group.RPOMinutes, ObservedAt: input.Now,
	}
	onRecoverySide := map[string]bool{}
	for _, node := range input.RecoverySideNodes {
		onRecoverySide[node] = true
	}
	replicating := 0
	for _, source := range input.Group.Sources {
		if !source.Kind.IsReplication() {
			continue
		}
		replicating++
		if !onRecoverySide[source.NodeID] {
			// A source on the side being left behind says what that side had,
			// not what the recovery side has. It is not where a recovery point
			// is read from.
			continue
		}
		loss.Sources = append(loss.Sources, readSourceLoss(source, input))
	}
	sort.Slice(loss.Sources, func(i, j int) bool { return loss.Sources[i].Name < loss.Sources[j].Name })
	for _, source := range loss.Sources {
		if !source.Known {
			continue
		}
		loss.Known = true
		if source.BehindSeconds != nil && (loss.WorstBehindSeconds == nil || *source.BehindSeconds > *loss.WorstBehindSeconds) {
			behind := *source.BehindSeconds
			loss.WorstBehindSeconds = &behind
		}
	}
	if loss.RPOMinutes != nil && loss.WorstBehindSeconds != nil {
		loss.OverRPO = *loss.WorstBehindSeconds > *loss.RPOMinutes*60
	}
	loss.Unknowns = lossUnknowns(input, loss, replicating)
	loss.Summary = lossSummary(input.Group, loss)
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
	placed.Known = true
	placed.PendingBytes = standby.PendingReplayBytes
	switch {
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
		unknowns = append(unknowns, "this group's replication is declared on nodes that are not on its recovery side, "+
			"so nothing here reads the copy that would be promoted")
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
	if loss.Known {
		unknowns = append(unknowns,
			"what a standby has received is what its primary managed to send. A primary that was writing when it "+
				"stopped had transactions in flight, and nothing on the recovery side can say how many")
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
	words := "the recovery side"
	if loss.WorstBehindSeconds == nil {
		return words + " is connected to its primary and has replayed everything it received, and there is no " +
			"transaction time to measure the distance against"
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
