package domain

import (
	"strings"
	"testing"
	"time"
)

// Say what is lost. Before anyone approves, the page shows how much recent data
// may be lost, read from the evidence, or that it cannot be known -- and the
// second of those is the ordinary answer on a disaster day. These hold the
// reader to it: nothing is placed from a figure this product has measured to be
// a lie, a disconnected standby places nothing at all, and an answer nobody
// could read is never dressed up as nought.

func lossInput() LossInput {
	plan := postgresPair()
	return LossInput{
		Group: plan.Group, Reports: plan.Reports, RecoverySideNodes: []string{newPrimary}, Now: planTime(),
	}
}

// replayAge sets how long ago the standby last replayed a transaction, which is
// what a recovery point is read from.
func withReplayAge(input LossInput, milliseconds int64, pending int64) LossInput {
	report := input.Reports[newPrimary]
	report.Databases[0].Cluster.Standby.LastTransactionReplayAgeMS = &milliseconds
	report.Databases[0].Cluster.Standby.PendingReplayBytes = &pending
	input.Reports[newPrimary] = report
	return input
}

func TestAConnectedStandbySaysHowFarBehindItIs(t *testing.T) {
	loss := ReadExpectedLoss(withReplayAge(lossInput(), 42_000, 1_048_576))
	if !loss.Known {
		t.Fatalf("a connected standby placed nothing: %+v", loss)
	}
	if loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 42 {
		t.Fatalf("it is 42 seconds behind and the figure reads %v", loss.WorstBehindSeconds)
	}
	if loss.OverRPO {
		t.Fatal("42 seconds is inside a five minute recovery point")
	}
	if !strings.Contains(loss.Summary, "42") {
		t.Fatalf("the summary does not give the figure: %s", loss.Summary)
	}
}

func TestAStandbyFurtherBehindThanTheObjectiveIsSaidToBe(t *testing.T) {
	loss := ReadExpectedLoss(withReplayAge(lossInput(), 15*60*1000, 900_000_000))
	if !loss.Known || !loss.OverRPO {
		t.Fatalf("fifteen minutes behind a five minute objective: known=%v overRPO=%v", loss.Known, loss.OverRPO)
	}
	if !strings.Contains(loss.Summary, "5") {
		t.Fatalf("the summary does not name the objective it is outside: %s", loss.Summary)
	}
}

func TestADisconnectedStandbyPlacesNothingAtAll(t *testing.T) {
	input := withReplayAge(lossInput(), 1_000, 0)
	report := input.Reports[newPrimary]
	// This is the measured ambiguity: cut off from its primary, a standby
	// reports nothing waiting to be replayed, which reads exactly like one that
	// is byte-for-byte current.
	report.Databases[0].Cluster.Standby.Upstream.Connected = false
	input.Reports[newPrimary] = report
	loss := ReadExpectedLoss(input)
	if loss.Known {
		t.Fatal("a standby cut off from its primary was read as a recovery point, and nothing waiting to be " +
			"replayed there means nobody is sending")
	}
	if loss.WorstBehindSeconds != nil {
		t.Fatalf("a figure was placed anyway: %d", *loss.WorstBehindSeconds)
	}
	if len(loss.Unknowns) == 0 {
		t.Fatal("nothing said what could not be known")
	}
	joined := strings.Join(loss.Unknowns, " ")
	if !strings.Contains(joined, "not connected") {
		t.Fatalf("what cannot be known does not say why: %s", joined)
	}
	if loss.OverRPO {
		t.Fatal("a recovery point nobody could place is not outside an objective either: it is not placed")
	}
}

func TestMySQLNeverPlacesARecoveryPoint(t *testing.T) {
	input := lossInput()
	for index := range input.Group.Sources {
		input.Group.Sources[index].Kind = SourceMySQLReplication
	}
	report := input.Reports[newPrimary]
	report.Databases[0].Engine = ProtectionEngineMySQL
	input.Reports[newPrimary] = report
	loss := ReadExpectedLoss(input)
	if loss.Known {
		t.Fatal("a recovery point was placed from Seconds_Behind_Source, which this product has measured reporting " +
			"nought on a severed replica")
	}
	if len(loss.Sources) != 1 || loss.Sources[0].Reason == "" {
		t.Fatalf("the source does not say why it places nothing: %+v", loss.Sources)
	}
	if !strings.Contains(loss.Sources[0].Reason, "by hand") {
		t.Fatalf("the reason does not say what to do instead: %s", loss.Sources[0].Reason)
	}
}

func TestAGroupWithNoEvidenceAtAllSaysSoRatherThanNought(t *testing.T) {
	input := lossInput()
	input.Reports = map[string]ProtectionReport{}
	loss := ReadExpectedLoss(input)
	if loss.Known {
		t.Fatal("a group nobody has heard from placed a recovery point")
	}
	if loss.WorstBehindSeconds != nil {
		t.Fatalf("a figure was placed with no evidence: %d", *loss.WorstBehindSeconds)
	}
	if len(loss.Unknowns) == 0 {
		t.Fatal("what cannot be known is never empty, and here it is everything")
	}
	if strings.Contains(loss.Summary, "0 seconds") {
		t.Fatalf("no evidence was summarised as nothing lost: %s", loss.Summary)
	}
}

func TestWhatCannotBeKnownIsNeverEmpty(t *testing.T) {
	// Even on the happiest reading there is something a reader has to be told,
	// because a recovery point read from a standby is what reached the standby
	// and never what the primary had.
	loss := ReadExpectedLoss(withReplayAge(lossInput(), 1_000, 0))
	if len(loss.Unknowns) == 0 {
		t.Fatalf("nothing was said about what this figure does not cover: %+v", loss)
	}
}

func TestOnlyTheRecoverySideIsReadForARecoveryPoint(t *testing.T) {
	// The primary's own source says what the primary had, which is the thing
	// being lost, not the thing being kept.
	input := withReplayAge(lossInput(), 7_000, 0)
	loss := ReadExpectedLoss(input)
	for _, source := range loss.Sources {
		if source.NodeID != newPrimary {
			t.Fatalf("a recovery point was read from %s, which is the side being left behind", source.NodeID)
		}
	}
	if len(loss.Sources) != 1 {
		t.Fatalf("%d sources read, and one is on the recovery side: %+v", len(loss.Sources), loss.Sources)
	}
}

func TestTheWorstSourceIsTheOneReported(t *testing.T) {
	input := withReplayAge(lossInput(), 10_000, 0)
	// A second database on the same node, much further behind. A group is as
	// current as its worst member, not its average.
	//
	// It has bytes received and not replayed, because that is what being
	// behind is. A standby with nothing pending has replayed everything it was
	// sent, whatever the age of the last transaction in it.
	report := input.Reports[newPrimary]
	behind := int64(600_000)
	pending := int64(512_000_000)
	report.Databases = append(report.Databases, ProtectionDatabase{
		ProtectionObservation: ProtectionObservation{Name: "reporting", State: ProtectionRead, ObservedAt: planTime()},
		Engine:                ProtectionEnginePostgreSQL,
		Cluster: &ProtectionCluster{Role: "standby", SystemIdentifier: "7399999999999999999",
			Standby: &ProtectionStandby{
				Upstream:                   ProtectionUpstream{Configured: true, Connected: true},
				LastTransactionReplayAgeMS: &behind, PendingReplayBytes: &pending,
			}},
	})
	input.Reports[newPrimary] = report
	input.Group.Sources = append(input.Group.Sources, ProtectionSource{
		ID: "source-c", Kind: SourcePostgreSQLReplication, NodeID: newPrimary, Name: "reporting",
	})
	loss := ReadExpectedLoss(input)
	if loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 600 {
		t.Fatalf("the worst source is 600 seconds behind and the group reads %v", loss.WorstBehindSeconds)
	}
	if !loss.OverRPO {
		t.Fatal("ten minutes behind a five minute objective is outside it")
	}
}

func TestEvidenceThatIsOldIsReportedWithItsAge(t *testing.T) {
	input := lossInput()
	stale := planTime().Add(-9 * time.Minute)
	report := input.Reports[newPrimary]
	report.Databases[0].ObservedAt = stale
	input.Reports[newPrimary] = report
	loss := ReadExpectedLoss(withReplayAge(input, 1_000, 0))
	if len(loss.Sources) != 1 {
		t.Fatalf("%d sources", len(loss.Sources))
	}
	if loss.Sources[0].AgeSeconds != 540 {
		t.Fatalf("evidence read nine minutes ago reports an age of %d seconds", loss.Sources[0].AgeSeconds)
	}
}

// Found by running the product. A connected standby with nothing waiting to be
// replayed reported 322 seconds behind over a five-minute objective, because
// the age of the last replayed transaction on a group nobody has written to
// for a few minutes is the age of the primary's last write and not a lag.
// Starting a write client took it to nought within one reporting round.
func TestAStandbyWithNothingPendingIsNotBehindHoweverOldItsLastTransactionIs(t *testing.T) {
	loss := ReadExpectedLoss(withReplayAge(lossInput(), 322_000, 0))
	if !loss.Known {
		t.Fatalf("a connected standby placed nothing: %+v", loss)
	}
	if loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 0 {
		t.Fatalf("it has replayed everything it received and the figure reads %v", loss.WorstBehindSeconds)
	}
	if loss.OverRPO {
		t.Fatal("a standby that is missing nothing was called further behind than the objective, which is how a " +
			"real recovery stops to ask a person about a loss that is not there")
	}
	if !strings.Contains(loss.Summary, "replayed everything") {
		t.Errorf("the summary does not say what it read: %q", loss.Summary)
	}
	// And the caveat is still there, because what the primary had written and
	// not yet sent is not readable from here.
	found := false
	for _, unknown := range loss.Unknowns {
		if strings.Contains(unknown, "managed to send") {
			found = true
		}
	}
	if !found {
		t.Errorf("nothing says what a standby's position does not cover: %+v", loss.Unknowns)
	}
}
