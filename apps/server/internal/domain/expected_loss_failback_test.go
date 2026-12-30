package domain

import (
	"strings"
	"testing"
	"time"
)

// comingHome is the pair after a failover and a hand rebuild: newPrimary is
// serving, oldPrimary is its one standby and has replayed all it received.
func comingHome(unstored int64) LossInput {
	plan := postgresPair()
	age, pending := int64(90_500), int64(0)
	standby, serving := plan.Reports[newPrimary], plan.Reports[oldPrimary]
	standby.Databases[0].Cluster.Standby.LastTransactionReplayAgeMS = &age
	standby.Databases[0].Cluster.Standby.PendingReplayBytes = &pending
	serving.Databases[0].Cluster.Primary = &ProtectionPrimary{Standbys: []ProtectionReplica{
		{State: "streaming", SyncState: "async", FlushBehindBytes: &unstored}}}
	return LossInput{
		Group: plan.Group, Kind: PlanFailback, Now: planTime(),
		Reports:          map[string]ProtectionReport{oldPrimary: standby, newPrimary: serving},
		PrimarySideNodes: []string{oldPrimary}, RecoverySideNodes: []string{newPrimary},
	}
}

func (input LossInput) serving() *ProtectionPrimary {
	return input.Reports[newPrimary].Databases[0].Cluster.Primary
}

func TestTheWayHomeReadsTheSideTheGroupIsComingHomeTo(t *testing.T) {
	loss := ReadExpectedLoss(comingHome(0))
	if !loss.Known || loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 0 {
		t.Fatalf("both sides say nothing is missing: %+v", loss)
	}
	if len(loss.Sources) != 1 || loss.Sources[0].NodeID != oldPrimary || loss.Side != LossSideOriginal {
		t.Fatalf("the figure is about another copy: %+v", loss)
	}
	if !strings.Contains(loss.Summary, "the original side") || !strings.Contains(loss.SummaryKorean, "원래 쪽") {
		t.Fatalf("the sentence names the wrong side: %s / %s", loss.Summary, loss.SummaryKorean)
	}
	if synchronous := loss.Sources[0].Synchronous; synchronous == nil || *synchronous {
		t.Fatalf("the side being left says its commits do not wait, and this says %v", synchronous)
	}
}

// A rebuilt standby still catching up has replayed all it received. On its own
// it reads as current while the rows written since the failover are missing.
func TestAStandbyStillCatchingUpIsNotNoughtBehind(t *testing.T) {
	loss := ReadExpectedLoss(comingHome(9_000_000))
	if !loss.Known || loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 91 {
		t.Fatalf("9 MB is only on the side being left and the last replayed write is 90.5s old: %+v", loss)
	}
	input := comingHome(56)
	brief := int64(120)
	input.Reports[oldPrimary].Databases[0].Cluster.Standby.LastTransactionReplayAgeMS = &brief
	if loss := ReadExpectedLoss(input); loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 1 {
		t.Fatalf("something is missing and the figure says nought: %+v", loss)
	}
}

// The two sides are read up to a round apart. What a copy lacks is counted to
// the later of the two readings, and one that is keeping up is not charged for
// the time between them.
func TestWhatTheCopyLacksIsCountedToTheLaterReading(t *testing.T) {
	read := func(change func(standby *ProtectionStandby, replica *ProtectionReplica)) int {
		t.Helper()
		input := comingHome(829_832)
		copied := input.Reports[oldPrimary].Databases[0]
		copied.ObservedAt = planTime().Add(-43 * time.Second)
		input.Reports[oldPrimary].Databases[0] = copied
		standby, replica := copied.Cluster.Standby, &input.serving().Standbys[0]
		standby.ReceiveLSN, replica.FlushLSN = "0/3000000", "0/3000000"
		change(standby, replica)
		loss := ReadExpectedLoss(input)
		if loss.WorstBehindSeconds == nil {
			t.Fatalf("no figure: %+v", loss)
		}
		return *loss.WorstBehindSeconds
	}
	if got := read(func(*ProtectionStandby, *ProtectionReplica) {}); got != 134 {
		t.Fatalf("it took nothing in the 43 seconds between the readings and had last replayed 90.5s before: %d", got)
	}
	live := int64(40)
	if got := read(func(standby *ProtectionStandby, replica *ProtectionReplica) {
		answered := planTime().Add(-20 * time.Millisecond)
		standby.LastTransactionReplayAgeMS, replica.FlushLSN, replica.ReplyAt = &live, "0/3100000", &answered
	}); got != 1 {
		t.Fatalf("a copy keeping up is charged for the time between two readings: %d", got)
	}
	if got := read(func(standby *ProtectionStandby, replica *ProtectionReplica) {
		answered := planTime().Add(-30 * time.Second)
		standby.LastTransactionReplayAgeMS, replica.FlushLSN, replica.ReplyAt = &live, "0/3100000", &answered
	}); got != 30 {
		t.Fatalf("it stopped answering 30 seconds before the later reading: %d", got)
	}
}

func TestTheWayHomeSaysNotKnownWhereNobodyCanSay(t *testing.T) {
	second := ProtectionReplica{State: "streaming", SyncState: "async"}
	for what, row := range map[string]struct {
		unstored int64
		change   func(LossInput)
		says     string
	}{
		"the side being left has not reported": {0, func(i LossInput) { delete(i.Reports, newPrimary) }, "does not report itself"},
		"the side being left is no longer a primary": {0, func(i LossInput) {
			i.Reports[newPrimary].Databases[0].Cluster.Role = ProtectionRoleStandby
		}, "does not report itself"},
		"a third host claims the primary too":     {0, func(i LossInput) { i.Reports["node-third"] = i.Reports[newPrimary] }, "the one primary"},
		"its standby has not connected yet":       {0, func(i LossInput) { i.serving().Standbys = nil }, "no connected standby"},
		"only a base backup is running":           {0, func(i LossInput) { i.serving().Standbys[0].State = "backup" }, "no connected standby"},
		"it may not read what the standby stored": {0, func(i LossInput) { i.serving().Standbys[0].FlushBehindBytes = nil }, "pg_monitor"},
		"two standbys and one is short": {0, func(i LossInput) {
			short := int64(512)
			second.FlushBehindBytes = &short
			i.serving().Standbys = append(i.serving().Standbys, second)
		}, "which of them this is"},
		"the side being left was read long ago": {0, func(i LossInput) {
			i.Reports[newPrimary].Databases[0].ObservedAt = planTime().Add(-10 * time.Minute)
		}, "10 minutes"},
		"the copy was read long ago": {0, func(i LossInput) {
			i.Reports[oldPrimary].Databases[0].ObservedAt = planTime().Add(-10 * time.Minute)
		}, "10 minutes"},
		"something is missing and no write places it": {512, func(i LossInput) {
			i.Reports[oldPrimary].Databases[0].Cluster.Standby.LastTransactionReplayAgeMS = nil
		}, "512 bytes"},
		"the copy is cut off": {0, func(i LossInput) {
			i.Reports[oldPrimary].Databases[0].Cluster.Standby.Upstream.Connected = false
		}, "not connected"},
	} {
		t.Run(what, func(t *testing.T) {
			input := comingHome(row.unstored)
			row.change(input)
			loss := ReadExpectedLoss(input)
			if loss.Known || loss.WorstBehindSeconds != nil {
				t.Fatalf("a figure nobody established: %+v", loss)
			}
			if len(loss.Sources) != 1 || !strings.Contains(loss.Sources[0].Reason, row.says) {
				t.Fatalf("it does not say why: %+v", loss.Sources)
			}
		})
	}
}
