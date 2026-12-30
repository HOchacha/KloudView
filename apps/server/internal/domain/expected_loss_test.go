package domain

import (
	"fmt"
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

// Two databases, one of them read as nothing behind and the other not read at
// all. The figure of the first must not stand for the group: the step before a
// promote holds this figure to the limit, and nought is inside every limit.
func TestOneDatabaseNobodyCouldPlaceLeavesTheGroupWithoutAFigure(t *testing.T) {
	input := withReplayAge(lossInput(), 10_000, 0)
	input.Group.Sources = append(input.Group.Sources, ProtectionSource{
		ID: "source-c", Kind: SourcePostgreSQLReplication, NodeID: newPrimary, Name: "reporting",
	})
	loss := ReadExpectedLoss(input)
	if loss.Known || loss.WorstBehindSeconds != nil {
		t.Fatalf("the group reads known=%v, %v behind, and nothing placed one of its databases", loss.Known, loss.WorstBehindSeconds)
	}
	if !strings.Contains(strings.Join(loss.Unknowns, " "), "reporting") {
		t.Fatalf("nothing says which database: %v", loss.Unknowns)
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

// withPrimaryStandbys has the host holding the primary say what its standbys
// are and whether a commit it acknowledges waits for them.
func withPrimaryStandbys(input LossInput, states ...string) LossInput {
	report := input.Reports[oldPrimary]
	replicas := []ProtectionReplica{}
	for i, state := range states {
		replicas = append(replicas, ProtectionReplica{
			ApplicationName: fmt.Sprintf("standby-%d", i), State: "streaming", SyncState: state,
		})
	}
	report.Databases[0].Cluster.Primary = &ProtectionPrimary{CurrentLSN: "0/3000000", Standbys: replicas}
	input.Reports[oldPrimary] = report
	return input
}

// Whether nought means nought is the primary's answer, not the standby's. This
// is the fault that lost an acknowledged write on a real planned switch of a
// healthy group: every figure on the recovery side read nought while the
// primary had already told a client about a commit it never sent.
func TestWhetherACommitWaitedForThisStandbyIsReadFromItsPrimary(t *testing.T) {
	for _, row := range []struct {
		name   string
		states []string
		want   *bool
		says   string
	}{
		{"one synchronous standby", []string{"sync"}, boolAt(true), ""},
		{"a quorum member", []string{"quorum"}, boolAt(true), ""},
		{"every standby synchronous", []string{"sync", "quorum"}, boolAt(true), ""},
		{"asynchronous", []string{"async"}, boolAt(false), "without waiting for any standby"},
		{"a candidate that is not waited for", []string{"potential"}, boolAt(false), "without waiting for any standby"},
		{"some of several", []string{"sync", "async"}, nil, "waits for 1 of its 2 standbys"},
		{"no standby connected at all", []string{}, nil, "reports no connected standby"},
	} {
		t.Run(row.name, func(t *testing.T) {
			loss := ReadExpectedLoss(withPrimaryStandbys(withReplayAge(lossInput(), 0, 0), row.states...))
			if len(loss.Sources) != 1 {
				t.Fatalf("sources = %d", len(loss.Sources))
			}
			got := loss.Sources[0].Synchronous
			switch {
			case row.want == nil && got != nil:
				t.Fatalf("synchronous = %v, want nothing said", *got)
			case row.want != nil && got == nil:
				t.Fatalf("synchronous = nothing said, want %v; reason %q", *row.want, loss.Sources[0].SyncReason)
			case row.want != nil && *got != *row.want:
				t.Fatalf("synchronous = %v, want %v", *got, *row.want)
			}
			if row.says != "" && !strings.Contains(loss.Sources[0].SyncReason, row.says) {
				t.Errorf("the reason does not say %q: %q", row.says, loss.Sources[0].SyncReason)
			}
			if got != nil && *got {
				if NoLossUnproven(loss) != "" {
					t.Errorf("a synchronous standby with nothing outstanding does not prove no loss: %s", NoLossUnproven(loss))
				}
				return
			}
			if NoLossUnproven(loss) == "" {
				t.Error("no loss is called proven on a standby its primary did not wait for")
			}
		})
	}
}

// With nobody reporting a primary of this cluster -- the state every real
// failover is in -- nothing says whether a commit waited, and the standby's own
// position is still read. The figure is not withheld; what it does not cover is
// said beside it.
func TestWithNoPrimaryReportingThePositionIsStillReadAndTheGapIsSaid(t *testing.T) {
	input := withReplayAge(lossInput(), 0, 0)
	delete(input.Reports, oldPrimary)
	loss := ReadExpectedLoss(input)
	if !loss.Known || loss.WorstBehindSeconds == nil || *loss.WorstBehindSeconds != 0 {
		t.Fatalf("the standby's own position was withheld: known=%v behind=%v", loss.Known, loss.WorstBehindSeconds)
	}
	if loss.Sources[0].Synchronous != nil {
		t.Fatal("something claimed to know whether a commit waited, with no primary reporting")
	}
	if NoLossUnproven(loss) == "" {
		t.Error("no loss is called proven with nobody reporting the primary")
	}
	joined := strings.Join(loss.Unknowns, " ")
	if !strings.Contains(joined, "nought outstanding is nothing this reading can see") {
		t.Errorf("the reading does not say what its nought does not cover: %q", joined)
	}
}

// A standby replaying what was already on its disk, before its receiver has
// started, has no comparable pair of positions. It was placed, and the figure
// reached a person deciding whether to promote as a negative byte count.
func TestAStandbyReplayingAheadOfWhatItReceivedPlacesNothing(t *testing.T) {
	loss := ReadExpectedLoss(withReplayAge(lossInput(), 1_000, -9_465_296))
	if len(loss.Sources) != 1 {
		t.Fatalf("sources = %d", len(loss.Sources))
	}
	source := loss.Sources[0]
	if source.Known || source.BehindSeconds != nil || source.PendingBytes != nil {
		t.Fatalf("a standby whose receiver has not started was placed: %+v", source)
	}
	if !strings.Contains(source.Reason, "before its receiver has started") {
		t.Errorf("the reason does not say what the reading means: %q", source.Reason)
	}
	if !strings.Contains(source.Reason, "ago") && !strings.Contains(source.Reason, "future") {
		t.Errorf("the reason does not say how old the reading is: %q", source.Reason)
	}
	if loss.Known {
		t.Error("the group's answer is a figure when its only source placed nothing")
	}
}

func TestAReadingFromTheFutureSaysOneClockIsWrong(t *testing.T) {
	now := planTime()
	if words := AgoWords(now.Add(90*time.Second), now); !strings.Contains(words, "future") {
		t.Errorf("a reading ahead of this server's clock reads %q", words)
	}
	if words := AgoWords(now.Add(-90*time.Second), now); !strings.Contains(words, "ago") {
		t.Errorf("a reading from a minute and a half ago reads %q", words)
	}
	if words := AgoWords(time.Time{}, now); !strings.Contains(words, "did not record") {
		t.Errorf("a reading with no time on it reads %q", words)
	}
}

func boolAt(value bool) *bool { return &value }

// Two hosts claiming the same cluster's primary is the thing this whole product
// exists to prevent, and whichever of them a map happened to yield first must
// never become a figure. The answer is that nothing can say which one this
// standby was following.
func TestTwoHostsClaimingThePrimaryPlaceNoSyncAnswerAtAll(t *testing.T) {
	input := withPrimaryStandbys(withReplayAge(lossInput(), 0, 0), "sync")
	// A third host, reporting itself as a primary of the same cluster, with
	// its own standby synchronous: read alone, either host would answer yes.
	report := input.Reports[oldPrimary]
	second := ProtectionReport{ObservedAt: report.ObservedAt, Databases: []ProtectionDatabase{{
		ProtectionObservation: report.Databases[0].ProtectionObservation,
		Engine:                ProtectionEnginePostgreSQL,
		Cluster: &ProtectionCluster{
			Role: ProtectionRolePrimary, SystemIdentifier: "7312345678901234567",
			Primary: &ProtectionPrimary{CurrentLSN: "0/9000000", Standbys: []ProtectionReplica{
				{ApplicationName: "standby-x", State: "streaming", SyncState: "sync"},
			}},
		},
	}}}
	input.Reports["node-impostor"] = second

	for i := 0; i < 8; i++ {
		loss := ReadExpectedLoss(input)
		if loss.Sources[0].Synchronous != nil {
			t.Fatalf("run %d answered %v with two hosts claiming the primary", i, *loss.Sources[0].Synchronous)
		}
		if !strings.Contains(loss.Sources[0].SyncReason, "each report themselves as this cluster's primary") {
			t.Fatalf("run %d does not say why: %q", i, loss.Sources[0].SyncReason)
		}
		if !strings.Contains(loss.Sources[0].SyncReason, "node-impostor") {
			t.Fatalf("run %d does not name both claimants: %q", i, loss.Sources[0].SyncReason)
		}
	}
	if NoLossUnproven(ReadExpectedLoss(input)) == "" {
		t.Error("no loss is called proven while two hosts claim the primary")
	}
}

// Every branch of the loss sentence has a Korean twin, because an approver
// reading Korean is deciding from this sentence and nothing else on the page
// carries the figure.
func TestTheLossSentenceIsBuiltInKoreanForEveryAnswerItCanGive(t *testing.T) {
	behind := func(seconds int) *int { return &seconds }
	rpo := func(minutes int) *int { return &minutes }
	for _, row := range []struct {
		name string
		loss ExpectedLoss
		want string
	}{
		{"nothing can be known", ExpectedLoss{Known: false}, "알 수 없습니다"},
		{"no transaction time to measure against",
			ExpectedLoss{Known: true}, "견줄 트랜잭션 시각이 없습니다"},
		{"nought behind", ExpectedLoss{Known: true, WorstBehindSeconds: behind(0)}, "모두 재생했으므로"},
		{"behind with no objective",
			ExpectedLoss{Known: true, WorstBehindSeconds: behind(95)}, "복구시점목표가 없습니다"},
		{"behind and inside the objective",
			ExpectedLoss{Known: true, WorstBehindSeconds: behind(95), RPOMinutes: rpo(5)}, "5분 안에 있습니다"},
		{"behind and past the objective",
			ExpectedLoss{Known: true, WorstBehindSeconds: behind(600), RPOMinutes: rpo(5), OverRPO: true},
			"더 뒤처져 있습니다"},
	} {
		t.Run(row.name, func(t *testing.T) {
			korean := LossSummaryKorean(row.loss)
			if !strings.Contains(korean, row.want) {
				t.Errorf("the Korean sentence does not say %q: %q", row.want, korean)
			}
			if latin := longestLatinRun(korean); latin != "" {
				t.Errorf("the Korean sentence carries English: %q in %q", latin, korean)
			}
			// The figure has to reach the reader, not only the frame.
			if row.loss.WorstBehindSeconds != nil && *row.loss.WorstBehindSeconds > 0 &&
				!strings.Contains(korean, "분") && !strings.Contains(korean, "초") {
				t.Errorf("the Korean sentence carries no figure: %q", korean)
			}
		})
	}
}

// longestLatinRun is the same check the consequence list uses, kept here so
// this test does not depend on another file's helper.
func longestLatinRun(line string) string {
	longest, current := "", ""
	for _, r := range line + "\n" {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ' ' || r == ',' {
			current += string(r)
			continue
		}
		if len(strings.TrimSpace(current)) > len(strings.TrimSpace(longest)) {
			longest = current
		}
		current = ""
	}
	if len(strings.TrimSpace(longest)) < 25 {
		return ""
	}
	return strings.TrimSpace(longest)
}

// One server read "1 server is stopped from writing, and stay stopped", in a
// document a regulator reads.
func TestOneServerAgreesBothVerbsOfTheSentenceItIsIn(t *testing.T) {
	for _, row := range []struct{ nodes []string }{{[]string{"node-01"}}, {[]string{"node-01", "node-02"}}} {
		declaration := DisasterDeclaration{GroupName: "Core banking", FenceRequired: row.nodes}
		found := ""
		for _, line := range DeclarationConsequences(declaration, 1) {
			if strings.Contains(line, "stopped from writing") {
				found = line
			}
		}
		if found == "" {
			t.Fatalf("%d servers: no sentence about servers stopped from writing", len(row.nodes))
		}
		want := "1 server is stopped from writing, and stays stopped"
		if len(row.nodes) > 1 {
			want = "2 servers are stopped from writing, and stay stopped"
		}
		if !strings.Contains(found, want) {
			t.Errorf("%d servers: %q, want it to begin %q", len(row.nodes), found, want)
		}
	}
}
