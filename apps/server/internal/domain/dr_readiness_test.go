package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// These tests are the product's own standard of honesty. A false "ready" is
// the worst thing a disaster recovery product can do, so every one of them
// asks the same question from a different angle: does the engine ever say
// something is recoverable when the evidence does not say so?
//
// They assert what a reader of the answer would check -- the verdict, the
// codes, the subject each finding is about, and the evidence it was read from
// -- and never how the engine arrived at it.

func readinessNow() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) }

func bytesOf(value int64) *int64  { return &value }
func millisOf(value int64) *int64 { return &value }
func timeOf(value time.Time) *time.Time {
	return &value
}

// The fixture's own names, so a test that asserts a subject or hunts for a
// node in a finding is reading the same string the fixture wrote.
const (
	readyGroupID    = "pg-1"
	readyPrimary    = "node-r1n10"
	readyBackup     = "node-r1n20"
	readyService    = "postgresql.service"
	readyDataPath   = "/var/lib/postgresql/16/main"
	readyConfigPath = "/etc/postgresql/16/main"
	readySystemID   = "7180000000000000001"
	readySeoul      = "site-seoul"
	readyBusan      = "site-busan"
)

// healthyReadiness is a group a bank would be glad to see: a primary whose
// data path is covered by a pgBackRest repository on another node in another
// site, a caught-up standby there too, a restic copy of the configuration,
// archiving on and working, and every copy verified and located. Nothing is
// wrong with it except that nobody has rehearsed a recovery, which is the one
// finding it is meant to raise.
//
// Every other test in this file is this input with one thing taken away, so
// each asserts the consequence of exactly that one thing.
func healthyReadiness() ReadinessInput {
	now := readinessNow()
	profile, _ := Profile(ProfileFinance, 1)
	return ReadinessInput{
		Group: ProtectionGroup{
			ID: readyGroupID, Name: "Core banking",
			PrimarySiteID: readySeoul, RecoverySiteID: readyBusan,
			ProfileID: ProfileFinance, ProfileVersion: 1, Tier: "core",
			CoreBusinessFunction: true,
			RTOMinutes:           minutes(180), RPOMinutes: minutes(60),
			Sources: []ProtectionSource{
				{ID: "src-main", Kind: SourcePgBackRest, NodeID: readyBackup, Name: "main",
					Paths: []string{readyDataPath}, Database: "ledger", RetentionDays: 28},
				{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
					Paths: []string{"/etc/postgresql"}},
				{ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyBackup, Name: "ledger",
					Paths: []string{readyDataPath}},
			},
		},
		Members: []ProtectionMember{
			{GroupID: readyGroupID, NodeID: readyPrimary, Service: readyService, StartOrder: 1},
		},
		Profile: profile, ProfileKnown: true,
		Services: map[string]NodeService{
			ProtectionMemberKey(readyPrimary, readyService): {
				Name: readyService, Kind: ServiceUnit,
				StatefulCandidate: StatefulYes, StatefulReason: "postgres-data",
				Database:    "postgres",
				DataPaths:   []ServicePath{{Path: readyDataPath, Signal: "postgres-data"}},
				ConfigPaths: []ServicePath{{Path: readyConfigPath, Signal: "unit-config"}},
			},
		},
		Nodes: map[string]ReadinessNode{
			readyPrimary: {ID: readyPrimary, Name: "r1n10", SiteID: readySeoul, SiteName: "Seoul", ServicesReadable: true},
			readyBackup:  {ID: readyBackup, Name: "r1n20", SiteID: readyBusan, SiteName: "Busan", ServicesReadable: true},
		},
		Evidence: map[string]ReadinessNodeEvidence{
			readyPrimary: {Status: "ok", Online: true, Report: readyPrimaryReport(now)},
			readyBackup:  {Status: "ok", Online: true, Report: readyBackupReport(now)},
		},
		Now: now,
	}
}

// readyPrimaryReport is the primary's own evidence: a cluster that is a
// primary, archiving that works, a standby it can see, and the restic copy of
// the configuration directory.
func readyPrimaryReport(now time.Time) *StoredProtectionReport {
	observed := now.Add(-1 * time.Minute)
	return &StoredProtectionReport{
		NodeID: readyPrimary, AgentID: "agent-r1n10",
		ObservedAt: observed, ReceivedAt: observed.Add(2 * time.Second),
		Report: ProtectionReport{
			Schema: 1, ObservedAt: observed,
			Declaration: ProtectionDeclaration{
				Path: "/etc/kloudview/protection.json", State: "read",
				Digest: "0123456789abcdef", Sources: 2,
			},
			Databases: []ProtectionDatabase{{
				ProtectionObservation: ProtectionObservation{
					Name: "ledger", Source: "/var/run/postgresql:5432",
					ObservedAt: observed, State: ProtectionRead,
				},
				Cluster: &ProtectionCluster{
					Role: ProtectionRolePrimary, SystemIdentifier: readySystemID,
					TimelineID: 1, Version: "17.2", DatabaseName: "ledger",
					Primary: &ProtectionPrimary{
						CurrentLSN: "0/42000000",
						Standbys: []ProtectionReplica{{
							ApplicationName: "ledger", State: "streaming", SyncState: "async",
							ReplayBehindBytes: bytesOf(0), ReplyAt: timeOf(observed),
						}},
						Archive: ProtectionArchive{
							Mode: "on", ArchivedCount: 1024,
							LastArchivedWAL: "000000010000000000000042",
							LastArchivedAt:  timeOf(now.Add(-2 * time.Minute)),
						},
					},
				},
			}},
			Backups: []ProtectionBackup{{
				ProtectionObservation: ProtectionObservation{
					Name: "files", Source: "/etc/restic/repo",
					ObservedAt: observed, State: ProtectionRead,
				},
				Tool: "restic", Repository: "the declared repository",
				Copies: []ProtectionCopy{{
					ID: "snap-7f3a1c", Type: "full",
					StartedAt:  timeOf(now.Add(-35 * time.Minute)),
					FinishedAt: timeOf(now.Add(-20 * time.Minute)),
					SizeBytes:  bytesOf(2 << 30), Result: "succeeded",
					Covers:       ProtectionCovers{Paths: []string{"/etc/postgresql"}},
					Location:     ProtectionLocation{Site: readyBusan, Medium: "object-store"},
					Verification: &ProtectionVerification{Result: "passed", At: timeOf(now.Add(-15 * time.Minute))},
				}},
			}},
		},
	}
}

// readyBackupReport is the other node's evidence: the standby, caught up and
// connected, and the pgBackRest repository that holds the data copies.
func readyBackupReport(now time.Time) *StoredProtectionReport {
	observed := now.Add(-1 * time.Minute)
	return &StoredProtectionReport{
		NodeID: readyBackup, AgentID: "agent-r1n20",
		ObservedAt: observed, ReceivedAt: observed.Add(2 * time.Second),
		Report: ProtectionReport{
			Schema: 1, ObservedAt: observed,
			Declaration: ProtectionDeclaration{
				Path: "/etc/kloudview/protection.json", State: "read",
				Digest: "fedcba9876543210", Sources: 2,
			},
			Databases: []ProtectionDatabase{{
				ProtectionObservation: ProtectionObservation{
					Name: "ledger", Source: "/var/run/postgresql:5432",
					ObservedAt: observed, State: ProtectionRead,
				},
				Cluster: &ProtectionCluster{
					Role: ProtectionRoleStandby, SystemIdentifier: readySystemID,
					TimelineID: 1, Version: "17.2", DatabaseName: "ledger",
					Standby: &ProtectionStandby{
						ReceiveLSN: "0/42000000", ReplayLSN: "0/42000000",
						PendingReplayBytes: bytesOf(0),
						// Deliberately old: an idle primary writes no
						// transactions, so this figure climbs on a standby
						// that is byte-for-byte current.
						LastTransactionReplayAt:    timeOf(now.Add(-40 * time.Minute)),
						LastTransactionReplayAgeMS: millisOf(40 * 60 * 1000),
						Upstream: ProtectionUpstream{
							Configured: true, Connected: true, Status: "streaming",
							SenderHost: "192.0.2.10", SenderPort: 5432, SlotName: "ledger",
							LatestEndAt: timeOf(observed),
						},
					},
				},
			}},
			Backups: []ProtectionBackup{{
				ProtectionObservation: ProtectionObservation{
					Name: "main", Source: "pgbackrest info --output=json --stanza=ledger",
					ObservedAt: observed, State: ProtectionRead,
				},
				Tool: "pgbackrest", Repository: "repo1",
				Copies: []ProtectionCopy{{
					ID: "20261229-110000F", Type: "full",
					StartedAt:  timeOf(now.Add(-70 * time.Minute)),
					FinishedAt: timeOf(now.Add(-30 * time.Minute)),
					SizeBytes:  bytesOf(800 << 30), Result: "succeeded",
					Covers:       ProtectionCovers{Paths: []string{readyDataPath}, Database: "ledger"},
					Location:     ProtectionLocation{Site: readyBusan, Medium: "nfs"},
					Verification: &ProtectionVerification{Result: "passed", At: timeOf(now.Add(-25 * time.Minute))},
				}},
			}},
		},
	}
}

// lonelyReadiness is the same member with nothing but one restic repository on
// its own node, and a copy that does not say where it is kept. It is the
// fixture for the location questions, which are about what the evidence does
// not say rather than about anything being broken.
func lonelyReadiness() ReadinessInput {
	in := healthyReadiness()
	now := in.Now
	observed := now.Add(-1 * time.Minute)
	in.Group.Sources = []ProtectionSource{
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{readyDataPath, "/etc/postgresql"}},
	}
	delete(in.Nodes, readyBackup)
	delete(in.Evidence, readyBackup)
	report := readyPrimaryReport(now)
	report.Report.Backups[0].Copies[0].Covers = ProtectionCovers{Paths: []string{readyDataPath, "/etc/postgresql"}}
	report.Report.Backups[0].Copies[0].Location = ProtectionLocation{}
	report.Report.ObservedAt = observed
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	return in
}

// The helpers below read an answer the way the console and the API will.

func readinessEventOf(t *testing.T, result GroupReadiness, event RecoveryEvent) EventReadiness {
	t.Helper()
	found, ok := result.Event(event)
	if !ok {
		t.Fatalf("the answer carries no %s event, only %v", event, readinessEventNames(result))
	}
	return found
}

func readinessEventNames(result GroupReadiness) []string {
	names := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		names = append(names, string(event.Event))
	}
	return names
}

func readinessItemOf(t *testing.T, result GroupReadiness, event RecoveryEvent, item ReadinessItem) ItemReadiness {
	t.Helper()
	found, ok := readinessEventOf(t, result, event).Item(item)
	if !ok {
		t.Fatalf("%s carries no %s item", event, item)
	}
	return found
}

// readinessFindingOf is the one finding of a code under an event, or a failure
// naming every code the answer does carry.
func readinessFindingOf(t *testing.T, result GroupReadiness, event RecoveryEvent, code string) ReadinessFinding {
	t.Helper()
	for _, item := range readinessEventOf(t, result, event).Items {
		for _, finding := range item.Findings {
			if finding.Code == code {
				return finding
			}
		}
	}
	t.Fatalf("no %s finding under %s, only:\n%s", code, event, strings.Join(readinessCodes(result), "\n"))
	return ReadinessFinding{}
}

func readinessHas(result GroupReadiness, event RecoveryEvent, code string) bool {
	for _, found := range result.Events {
		if found.Event != event {
			continue
		}
		for _, item := range found.Items {
			for _, finding := range item.Findings {
				if finding.Code == code {
					return true
				}
			}
		}
	}
	return false
}

// readinessCodes is every finding in the answer as "event item code subject",
// sorted, for a failure message that says what the engine actually found.
func readinessCodes(result GroupReadiness) []string {
	lines := []string{}
	for _, event := range result.Events {
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				lines = append(lines, fmt.Sprintf("  %s %s %s %q (%s)",
					event.Event, item.Item, finding.Code, finding.Subject, finding.Verdict))
			}
		}
	}
	sort.Strings(lines)
	return lines
}

// readinessFindings is every finding in the answer, whatever event it is under.
func readinessFindings(result GroupReadiness) []ReadinessFinding {
	findings := []ReadinessFinding{}
	for _, event := range result.Events {
		for _, item := range event.Items {
			findings = append(findings, item.Findings...)
		}
	}
	return findings
}

// ---------------------------------------------------------------------------
// The fixture itself, and the fence that keeps every group off "ready".
// ---------------------------------------------------------------------------

// The healthy input has to raise exactly the fences and nothing else, or every
// test below that takes one thing away from it is proving nothing.
//
// Three fences, not one. Nothing in the fixture records a restore drill, a
// switch of this group, or a reading of whether a switch could run -- and all
// three are deliberately not answerable from the evidence a healthy group's
// agents report, which is the whole reason they are separate questions.
var readinessFences = map[string]bool{
	"restore-test.not-recorded":   true,
	"failover-drill.not-recorded": true,
	"failover-path.not-read":      true,
}

func TestReadinessAHealthyGroupRaisesOnlyTheFencingRules(t *testing.T) {
	result := EvaluateReadiness(healthyReadiness())
	for _, finding := range readinessFindings(result) {
		if !readinessFences[finding.Code] {
			t.Fatalf("the healthy fixture raised more than the fences:\n%s", strings.Join(readinessCodes(result), "\n"))
		}
	}
	// Each fence fires once per event its own rule is asked on. The restore
	// drill is asked of all three; the two switchover questions only of the
	// two a switchover answers, because a deleted row replicates and switching
	// over reaches the same deletion at the other site.
	want := 0
	for code := range readinessFences {
		rule, found := ReadinessRuleFor(code)
		if !found {
			t.Fatalf("%s is not a rule of this engine", code)
		}
		if len(rule.Events) == 0 {
			want += len(RecoveryEvents)
			continue
		}
		want += len(rule.Events)
	}
	if got := len(readinessFindings(result)); got != want {
		t.Fatalf("the fences fired %d times, want %d: %s", got, want,
			strings.Join(readinessCodes(result), "\n"))
	}
}

// A group nobody has drilled is not ready, whatever else is in order. Nothing
// has read a copy of it back, so nothing here can answer whether it recovers,
// and that is unknown rather than needs-work: see the rule's own comment, which
// is about this engine's one law that taking evidence away never improves an
// answer.
func TestReadinessNothingIsReadyWithoutARestoreTest(t *testing.T) {
	result := EvaluateReadiness(healthyReadiness())
	if result.Verdict == ReadinessReady {
		t.Fatal("a group with no recorded restore test was called ready")
	}
	if result.Verdict != ReadinessUnknown {
		t.Fatalf("a group whose only gap is the drill is %q, want unknown", result.Verdict)
	}
	for _, event := range RecoveryEvents {
		finding := readinessFindingOf(t, result, event, "restore-test.not-recorded")
		if finding.Item != ItemRestoreTest || finding.Verdict != ReadinessUnknown {
			t.Fatalf("%s: the fence is %s/%s, want restore-test/unknown", event, finding.Item, finding.Verdict)
		}
		if readinessItemOf(t, result, event, ItemRestoreTest).Verdict == ReadinessReady {
			t.Fatalf("%s: the restore test item reads ready with no drill recorded", event)
		}
		if readinessEventOf(t, result, event).Verdict == ReadinessReady {
			t.Fatalf("%s reads ready with no drill recorded", event)
		}
	}
	// The next step names the drill this group's own profile asks for.
	finding := readinessFindingOf(t, result, EventServerFailure, "restore-test.not-recorded")
	if !strings.Contains(finding.NextStep, "제23조제10항") {
		t.Fatalf("the fence's next step does not name the finance profile's drill: %q", finding.NextStep)
	}
}

// The worst item decides the event and the worst event decides the group, and
// nothing that fired stops being visible because something worse fired too.
func TestReadinessTheWorstItemWinsAndTheRestStayVisible(t *testing.T) {
	in := healthyReadiness()
	// One thing that cannot be recovered, one that needs work, and the fence,
	// all under data damage at once.
	in.Group.Sources[0].Paths = []string{"/srv/elsewhere"}
	in.Group.Sources[0].Database = ""
	in.Group.Sources[2].Paths = []string{"/srv/elsewhere"}
	report := readyBackupReport(in.Now)
	report.Report.Backups[0].Copies[0].FinishedAt = timeOf(in.Now.Add(-5 * time.Hour))
	report.Report.Backups[0].Copies[0].Verification = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	event := readinessEventOf(t, result, EventDataDamage)
	if event.Verdict != ReadinessNotRecoverable {
		t.Fatalf("data damage is %q, want the worst item's not-recoverable:\n%s",
			event.Verdict, strings.Join(readinessCodes(result), "\n"))
	}
	if result.Verdict != ReadinessNotRecoverable {
		t.Fatalf("the group is %q, want the worst event's not-recoverable", result.Verdict)
	}
	// Everything that fired is still there, under its own item, with its own
	// verdict. A reader fixing this needs all of it, not just the worst.
	want := map[ReadinessItem]ReadinessVerdict{
		ItemCoverage:    ReadinessNotRecoverable,
		ItemIntegrity:   ReadinessNeedsWork,
		ItemRestoreTest: ReadinessUnknown,
	}
	for item, verdict := range want {
		if found := readinessItemOf(t, result, EventDataDamage, item); found.Verdict != verdict {
			t.Fatalf("%s is %q, want %q:\n%s", item, found.Verdict, verdict, strings.Join(readinessCodes(result), "\n"))
		}
	}
	if !readinessHas(result, EventDataDamage, "coverage.data-path-uncovered") ||
		!readinessHas(result, EventDataDamage, "integrity.none-verified") ||
		!readinessHas(result, EventDataDamage, "restore-test.not-recorded") {
		t.Fatalf("a finding disappeared behind a worse one:\n%s", strings.Join(readinessCodes(result), "\n"))
	}
}

// ---------------------------------------------------------------------------
// Honest evidence: a reading that could not be taken never reads as a pass.
// ---------------------------------------------------------------------------

// A node whose agent does not read protection at all is not a node with
// nothing to protect. It is a node nobody asked.
func TestReadinessAnAgentThatDoesNotReadProtectionIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "not-reported", Online: true}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "evidence.agent-not-reporting")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("an agent that reads no protection is %q, want unknown", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, "r1n10") {
		t.Fatalf("the finding does not name the node it is about: %q", finding.Subject)
	}
	if result.Verdict != ReadinessUnknown {
		t.Fatalf("the group is %q, want unknown", result.Verdict)
	}
}

// An agent that reads protection and has sent nothing yet is a question, not
// an answer.
func TestReadinessAnAgentThatHasSentNothingYetIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "awaiting-report", Online: true}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "evidence.no-report"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("a node that has reported nothing is %q, want unknown", finding.Verdict)
	}
}

// A report older than five of the agent's rounds is not judged from. Yesterday
// is not evidence about now.
func TestReadinessAStaleReportIsNotJudgedFrom(t *testing.T) {
	in := healthyReadiness()
	report := readyPrimaryReport(in.Now)
	report.ObservedAt = in.Now.Add(-ReadinessEvidenceMaxAge - time.Minute)
	report.Report.ObservedAt = report.ObservedAt
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "evidence.report-stale")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a stale report is %q, want unknown", finding.Verdict)
	}
	if len(finding.Evidence) == 0 || finding.Evidence[0].ObservedAt == nil {
		t.Fatal("the finding does not carry the time of the reading it is about")
	}
	limit := int64(ReadinessEvidenceMaxAge / time.Minute)
	if got := finding.Figures["ageMinutes"]; got <= limit {
		t.Fatalf("the finding says the report is %d minutes old, want more than the %d minute limit", got, limit)
	}
	if finding.Figures["limitMinutes"] != limit {
		t.Fatalf("the finding says the limit is %d minutes, want %d", finding.Figures["limitMinutes"], limit)
	}
}

// readinessContractPath finds docs/contracts/agent-server.json by walking up
// from the working directory, as the api package's contract test does.
func readinessContractPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Never skip: an unfindable contract means the two sides are unchecked.
	t.Fatal("docs/contracts/agent-server.json not found; the agent and server round timing is unverified")
	return ""
}

// The server half of protectionTiming in docs/contracts/agent-server.json. The
// agent half is apps/agent/internal/protection/contract_test.go. Neither module
// can import the other, so the file is the only thing holding the two sides
// together -- and this engine's staleness limit is derived from these two
// figures rather than chosen, so a change to either has to reach here.
func TestReadinessTheRoundTimingMatchesTheContract(t *testing.T) {
	raw, err := os.ReadFile(readinessContractPath(t))
	if err != nil {
		t.Fatalf("reading the contract: %v", err)
	}
	var contract struct {
		ProtectionTiming struct {
			RoundIntervalSeconds     int64 `json:"roundIntervalSeconds"`
			SourceReadTimeoutSeconds int64 `json:"sourceReadTimeoutSeconds"`
		} `json:"protectionTiming"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parsing the contract: %v", err)
	}
	timing := contract.ProtectionTiming
	if timing.RoundIntervalSeconds == 0 || timing.SourceReadTimeoutSeconds == 0 {
		t.Fatal("the contract carries no protectionTiming; the two sides are unchecked")
	}
	if want := time.Duration(timing.RoundIntervalSeconds) * time.Second; ProtectionRoundInterval != want {
		t.Fatalf("a round runs every %s here and every %s in the contract", ProtectionRoundInterval, want)
	}
	if want := time.Duration(timing.SourceReadTimeoutSeconds) * time.Second; ProtectionSourceReadTimeout != want {
		t.Fatalf("a source is cut off after %s here and after %s in the contract", ProtectionSourceReadTimeout, want)
	}
}

// The staleness limit is derived from the caps and the round timing, never
// chosen. The agent reads its declared sources one after another and stamps
// observedAt when the round starts, so a node whose every source times out
// publishes a report that is already a whole round old, and the report after
// it does not arrive for another round plus the interval between them.
//
// A limit shorter than that reports such a node as a node nobody read, which
// is the wrong reason on the screen in the one place this product has to be
// exact. An agent that has actually stopped is caught by its heartbeat
// instead, and much sooner, which is what lets this limit be generous.
func TestReadinessTheStalenessLimitOutlastsTheWorstRound(t *testing.T) {
	worstRound := time.Duration(MaxProtectionDatabases+MaxProtectionBackups) * ProtectionSourceReadTimeout
	// Round one stamps its start and publishes a whole round later. Round two
	// starts an interval after that and publishes a round later again, and
	// until it does, the newest report the server holds is round one's.
	oldest := 2*worstRound + ProtectionRoundInterval
	if ReadinessEvidenceMaxAge < oldest {
		t.Fatalf("a healthy node's newest report reaches %s and the limit is %s, so a node whose sources all time out reads as a node nobody read",
			oldest, ReadinessEvidenceMaxAge)
	}

	// And the behaviour, not just the arithmetic: that node is judged from.
	in := healthyReadiness()
	report := readyPrimaryReport(in.Now)
	report.ObservedAt = in.Now.Add(-oldest)
	report.Report.ObservedAt = report.ObservedAt
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(in), EventServerFailure, "evidence.report-stale") {
		t.Fatalf("a report %s old was refused, and a node whose every source times out can be that old", oldest)
	}
}

// An offline agent says nothing about now, whatever its last report said.
func TestReadinessAnOfflineNodeIsUnknown(t *testing.T) {
	in := healthyReadiness()
	evidence := in.Evidence[readyPrimary]
	evidence.Online = false
	in.Evidence[readyPrimary] = evidence

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "evidence.node-offline"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("an offline node is %q, want unknown", finding.Verdict)
	}
	// And no item of any event reads ready off the back of evidence nobody
	// could read. An item nothing judged that shows as a pass is the same lie
	// as a false ready, told one level down where it is harder to see.
	for _, event := range RecoveryEvents {
		for _, item := range readinessEventOf(t, result, event).Items {
			if item.Verdict == ReadinessReady {
				t.Fatalf("%s/%s reads ready although the node it is about could not be read", event, item.Item)
			}
		}
	}
}

// A clock ahead of the server's makes every time in the report worthless, and
// a copy that finished after the reading that found it is not a copy anybody
// can date. Neither is a failure of the backup; both are a failure to know.
func TestReadinessClockSkewAndAFutureDatedCopy(t *testing.T) {
	skewed := healthyReadiness()
	report := readyPrimaryReport(skewed.Now)
	report.ObservedAt = skewed.Now.Add(ReadinessClockSkewLimit + time.Minute)
	report.Report.ObservedAt = report.ObservedAt
	skewed.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(skewed)
	if finding := readinessFindingOf(t, result, EventServerFailure, "evidence.clock-skew"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("a node whose clock is ahead of the server's is %q, want unknown", finding.Verdict)
	}
	if result.Verdict != ReadinessUnknown {
		t.Fatalf("the group is %q, want unknown", result.Verdict)
	}

	// Ordinary scheduling jitter is not a wrong clock.
	jitter := healthyReadiness()
	report = readyPrimaryReport(jitter.Now)
	report.ObservedAt = jitter.Now.Add(ReadinessClockSkewLimit - time.Second)
	report.Report.ObservedAt = report.ObservedAt
	jitter.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(jitter), EventServerFailure, "evidence.clock-skew") {
		t.Fatal("a reading inside the skew limit was reported as a wrong clock")
	}

	// A copy dated after the reading that found it.
	future := healthyReadiness()
	backup := readyBackupReport(future.Now)
	backup.Report.Backups[0].Copies[0].FinishedAt = timeOf(future.Now.Add(time.Hour))
	future.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result = EvaluateReadiness(future)
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.future-dated")
	if finding.Verdict != ReadinessUnknown || finding.Item != ItemFreshness {
		t.Fatalf("a future-dated copy is %s/%s, want freshness/unknown", finding.Item, finding.Verdict)
	}
	if !strings.Contains(finding.Subject, "20261229-110000F") {
		t.Fatalf("the finding does not name the copy it is about: %q", finding.Subject)
	}
	// And it is no longer a recovery point. Against data damage that leaves
	// nothing at all, because the caught-up standby that answers for the other
	// two events is no recovery point for a deletion.
	if !readinessHas(result, EventDataDamage, "freshness.no-usable-copy") {
		t.Fatalf("a future-dated copy was still counted as a recovery point:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// A declaration that is missing, that others may write, or that cannot be
// parsed is refused rather than read. A node whose declaration was tampered
// with must not look like a node with nothing to protect.
func TestReadinessADeclarationThatCannotBeTrustedIsNotReadAsNothingToProtect(t *testing.T) {
	for state, code := range map[string]string{
		"missing":            "evidence.declaration-missing",
		"unsafe-permissions": "evidence.declaration-unsafe",
		"malformed":          "evidence.declaration-malformed",
		"too-large":          "evidence.declaration-malformed",
	} {
		in := healthyReadiness()
		report := readyPrimaryReport(in.Now)
		report.Report.Declaration.State = state
		report.Report.Declaration.Reason = "for the test"
		in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

		result := EvaluateReadiness(in)
		finding := readinessFindingOf(t, result, EventServerFailure, code)
		if finding.Verdict != ReadinessUnknown {
			t.Fatalf("a %s declaration is %q, want unknown", state, finding.Verdict)
		}
		if result.Verdict != ReadinessUnknown {
			t.Fatalf("a %s declaration leaves the group %q, want unknown", state, result.Verdict)
		}
	}
}

// A source an operator declared and no report mentions is a gap in the
// evidence, not a gap in the cover: something claims to protect this and
// nobody can see it.
func TestReadinessADeclaredSourceWithNoObservationIsUnknown(t *testing.T) {
	in := healthyReadiness()
	report := readyBackupReport(in.Now)
	report.Report.Backups = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "evidence.source-not-reported")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a source nothing reported is %q, want unknown", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, "main") {
		t.Fatalf("the finding does not name the source: %q", finding.Subject)
	}
}

// An unreadable source carries the reason it could not be read, because that
// is what whoever has to fix it needs.
func TestReadinessAnUnreadableSourceCarriesItsReason(t *testing.T) {
	in := healthyReadiness()
	report := readyBackupReport(in.Now)
	report.Report.Backups[0].State = ProtectionUnreadable
	report.Report.Backups[0].Reason = "tool-absent"
	report.Report.Backups[0].Detail = "pgbackrest is not installed"
	report.Report.Backups[0].Copies = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "evidence.source-unreadable")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("an unreadable source is %q, want unknown", finding.Verdict)
	}
	if len(finding.Evidence) == 0 || !strings.Contains(finding.Evidence[0].Detail, "tool-absent") {
		t.Fatalf("the finding does not carry why the source could not be read: %+v", finding.Evidence)
	}
	// And the engine does not then call the data uncovered: a source that
	// could not be read still covers what it was declared to cover.
	if readinessHas(result, EventServerFailure, "coverage.data-path-uncovered") {
		t.Fatal("an unreadable source was read as no cover at all")
	}
	// Nor does it call the group unrecoverable because the copies it could not
	// read are not among the usable ones. "We could not read the repository"
	// and "the repository is empty" must never reach the same verdict.
	if readinessHas(result, EventDataDamage, "freshness.no-usable-copy") {
		t.Fatalf("an unreadable repository was reported as a repository with nothing in it:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessItemOf(t, result, EventDataDamage, ItemFreshness).Verdict != ReadinessUnknown {
		t.Fatalf("freshness is %q with a repository nobody could read, want unknown",
			readinessItemOf(t, result, EventDataDamage, ItemFreshness).Verdict)
	}

	// A tool that answered with an error about the whole repository and listed
	// nothing is a repository nobody read, whatever the observation says.
	errored := healthyReadiness()
	erroredReport := readyBackupReport(errored.Now)
	erroredReport.Report.Backups[0].ToolError = "stanza 'ledger' does not exist"
	erroredReport.Report.Backups[0].Copies = nil
	errored.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: erroredReport}
	if !readinessHas(EvaluateReadiness(errored), EventServerFailure, "evidence.source-unreadable") {
		t.Fatal("a repository the tool itself could not open was read as a repository with no copies in it")
	}
}

// A node whose service list is stale or absent says nothing about what runs on
// it, so nothing is concluded about its members either.
func TestReadinessAStaleServiceListIsUnknown(t *testing.T) {
	in := healthyReadiness()
	node := in.Nodes[readyPrimary]
	node.ServicesReadable = false
	in.Nodes[readyPrimary] = node

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "evidence.services-unreadable"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("an unreadable service list is %q, want unknown", finding.Verdict)
	}
	// It must not also guess that the member is gone.
	if readinessHas(result, EventServerFailure, "coverage.member-missing") {
		t.Fatal("a node with no readable service list was read as a node whose service is gone")
	}
}

// A group pinned to a profile version this server no longer defines is
// readable and unjudgeable. Nothing is judged against figures nobody has.
func TestReadinessAProfileVersionNobodyDefinesIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.ProfileKnown = false
	in.Profile = CriteriaProfile{}
	in.Group.ProfileVersion = 99

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "evidence.profile-unknown"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("an unknown profile version is %q, want unknown", finding.Verdict)
	}
	if result.Verdict != ReadinessUnknown {
		t.Fatalf("the group is %q, want unknown", result.Verdict)
	}
}

// ---------------------------------------------------------------------------
// coverage: is anything declared to protect this at all?
// ---------------------------------------------------------------------------

// A group that holds data and declares nothing that protects it is the
// plainest case there is.
func TestReadinessAGroupWithNoSourceAndDataIsNotRecoverable(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = nil

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "coverage.no-sources")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a group with no source is %q, want not-recoverable", finding.Verdict)
	}
	if finding.Subject != "Core banking" {
		t.Fatalf("the finding is about %q, want the group", finding.Subject)
	}
	if result.Verdict != ReadinessNotRecoverable {
		t.Fatalf("the group is %q, want not-recoverable", result.Verdict)
	}
	// One finding about the group, not one per path: it is the same news.
	if readinessHas(result, EventServerFailure, "coverage.data-path-uncovered") {
		t.Fatal("a group with no source at all also reported each path uncovered")
	}
}

// A stateful member whose data path no source covers cannot be recovered, and
// the finding names the path so somebody can declare a source for it.
func TestReadinessADataPathNoSourceCoversIsNotRecoverable(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources[0].Paths = []string{"/srv/elsewhere"}
	in.Group.Sources[0].Database = ""
	in.Group.Sources[2].Paths = []string{"/srv/elsewhere"}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "coverage.data-path-uncovered")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("an uncovered data path is %q, want not-recoverable", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, readyDataPath) {
		t.Fatalf("the finding does not name the path: %q", finding.Subject)
	}
	// A path under a declared path is covered: a source that covers a
	// directory covers what is in it.
	under := healthyReadiness()
	under.Group.Sources[0].Paths = []string{"/var/lib/postgresql"}
	if readinessHas(EvaluateReadiness(under), EventServerFailure, "coverage.data-path-uncovered") {
		t.Fatal("a path under a declared directory was read as uncovered")
	}
}

// Configuration is not the data, so losing it is not "not recoverable". It is
// still work somebody has to do.
func TestReadinessAConfigPathNoSourceCoversNeedsWork(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources[1].Paths = []string{"/srv/elsewhere"}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "coverage.config-path-uncovered")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("an uncovered config path is %q, want needs-work", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, readyConfigPath) {
		t.Fatalf("the finding does not name the path: %q", finding.Subject)
	}
}

// A database whose data directory nothing found holds its data somewhere, and
// only the operator can say where. That is a question, never a pass.
func TestReadinessADatabaseWhoseDataDirectoryNothingFoundIsUnknown(t *testing.T) {
	in := healthyReadiness()
	service := in.Services[ProtectionMemberKey(readyPrimary, readyService)]
	service.Database = "mysqld"
	service.DatabaseDataUnknown = true
	service.DataPaths = nil
	in.Services[ProtectionMemberKey(readyPrimary, readyService)] = service

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "coverage.data-directory-unknown"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("a database whose data directory nothing found is %q, want unknown", finding.Verdict)
	}

	// A service nothing could be read of is the same question.
	open := healthyReadiness()
	service = open.Services[ProtectionMemberKey(readyPrimary, readyService)]
	service.StatefulCandidate = StatefulUnknown
	service.Database = ""
	open.Services[ProtectionMemberKey(readyPrimary, readyService)] = service
	if !readinessHas(EvaluateReadiness(open), EventServerFailure, "coverage.data-directory-unknown") {
		t.Fatal("a service whose stateful verdict is unknown was answered rather than asked about")
	}
}

// A member the node's service list does not name may have been renamed, moved
// or stopped being installed. Nobody can say it is protected.
func TestReadinessAMemberTheServiceListDoesNotNameIsUnknown(t *testing.T) {
	in := healthyReadiness()
	delete(in.Services, ProtectionMemberKey(readyPrimary, readyService))

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "coverage.member-missing")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a member nothing lists is %q, want unknown", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, readyService) || !strings.Contains(finding.Subject, "r1n10") {
		t.Fatalf("the finding does not name the service and its node: %q", finding.Subject)
	}

	// A confirmed service the current inventory does not list is the same news.
	gone := healthyReadiness()
	service := gone.Services[ProtectionMemberKey(readyPrimary, readyService)]
	service.Missing = true
	gone.Services[ProtectionMemberKey(readyPrimary, readyService)] = service
	if !readinessHas(EvaluateReadiness(gone), EventServerFailure, "coverage.member-missing") {
		t.Fatal("a service the inventory stopped listing was read as present")
	}
}

// The heart of it. A replica copies a deletion as faithfully as it copies
// everything else, so a group whose only cover is replication cannot be
// recovered from data damage -- however healthy the replication is.
func TestReadinessAReplicaAloneIsNotRecoverableFromDeletion(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{{
		ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyBackup,
		Name: "ledger", Paths: []string{readyDataPath, "/etc/postgresql"},
	}}
	report := readyPrimaryReport(in.Now)
	report.Report.Backups = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventDataDamage, "coverage.replica-only")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a replica-only group is %q against deletion, want not-recoverable", finding.Verdict)
	}
	if readinessEventOf(t, result, EventDataDamage).Verdict != ReadinessNotRecoverable {
		t.Fatal("data damage is survivable with nothing but a replica")
	}
	if result.Verdict != ReadinessNotRecoverable {
		t.Fatalf("the group is %q, want not-recoverable", result.Verdict)
	}
	// The same replica does answer the other two questions, and the answer
	// there is not not-recoverable. A replica is a real protection against
	// losing the server; it is no protection against losing the data.
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if readinessHas(result, event, "coverage.replica-only") {
			t.Fatalf("%s: a replica was discounted where it is real cover", event)
		}
		if readinessEventOf(t, result, event).Verdict == ReadinessNotRecoverable {
			t.Fatalf("%s is not-recoverable with a healthy standby:\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
	}
	// And there is no recovery point for data damage at all, which is a
	// different question from what covers it.
	if !readinessHas(result, EventDataDamage, "freshness.no-usable-copy") {
		t.Fatalf("a replica was counted as a recovery point for data damage:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessItemOf(t, result, EventDataDamage, ItemFreshness).Verdict == ReadinessReady {
		t.Fatal("freshness reads ready for data damage with nothing but a replica")
	}
}

// Something an operator keeps outside this product is recorded so the cover is
// written down in full. It is cover this product cannot read, and it says so.
func TestReadinessASourceThisProductCannotReadNeedsWork(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{{
		ID: "src-tape", Kind: SourceOther, NodeID: readyPrimary, Name: "the tape robot",
		Paths: []string{readyDataPath, "/etc/postgresql"}, Note: "Commvault, run by the storage team",
	}}
	report := readyPrimaryReport(in.Now)
	report.Report.Backups = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "coverage.source-other")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a source outside this product is %q, want needs-work", finding.Verdict)
	}
	// It satisfies coverage: the data is not undeclared, it is unreadable.
	if readinessHas(result, EventServerFailure, "coverage.data-path-uncovered") {
		t.Fatal("a declared outside source was read as no cover at all")
	}
	// And no report is ever expected for it.
	if readinessHas(result, EventServerFailure, "evidence.source-not-reported") {
		t.Fatal("an outside source was expected to report evidence")
	}
}

// ---------------------------------------------------------------------------
// freshness: how far back would a recovery have to go?
// ---------------------------------------------------------------------------

// Nobody has said how much data this group may lose, so nothing can say
// whether the newest copy is recent enough.
func TestReadinessAGroupWithNoRecoveryPointObjectiveIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.Group.RPOMinutes = nil

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "freshness.no-rpo"); finding.Verdict != ReadinessUnknown {
		t.Fatalf("a group with no recovery point objective is %q, want unknown", finding.Verdict)
	}
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") {
		t.Fatal("a copy was compared against a recovery point nobody set")
	}
}

// No usable copy and no caught-up standby is nothing to recover from.
func TestReadinessNoUsableCopyIsNotRecoverable(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies = nil
	backup.Report.Databases = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "freshness.no-usable-copy")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("nothing to recover from is %q, want not-recoverable", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, readyService) {
		t.Fatalf("the finding does not name the member: %q", finding.Subject)
	}
}

// A recovery point older than the objective is the one verdict that is about
// the target rather than about the evidence, and it carries both figures.
func TestReadinessARecoveryPointOlderThanTheObjectiveMissesTheTarget(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies[0].FinishedAt = timeOf(in.Now.Add(-100 * time.Minute))
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "freshness.over-rpo")
	if finding.Verdict != ReadinessMissesTarget {
		t.Fatalf("a recovery point past the objective is %q, want misses-target", finding.Verdict)
	}
	if finding.Figures["ageMinutes"] != 100 || finding.Figures["rpoMinutes"] != 60 {
		t.Fatalf("the finding carries %v, want ageMinutes 100 and rpoMinutes 60", finding.Figures)
	}
	carried := false
	for _, evidence := range finding.Evidence {
		if evidence.Kind == EvidenceCopy && evidence.Name == "20261229-110000F" && evidence.ObservedAt != nil {
			carried = true
		}
	}
	if !carried {
		t.Fatalf("the finding does not carry the copy it read the recovery point from: %+v", finding.Evidence)
	}
}

// Without WAL archiving the only point to go back to is the last copy, so a
// deletion ten minutes after it takes ten minutes of work with it.
func TestReadinessArchivingOffLeavesNoPointInTimeToGoBackTo(t *testing.T) {
	in := healthyReadiness()
	report := readyPrimaryReport(in.Now)
	report.Report.Databases[0].Cluster.Primary.Archive = ProtectionArchive{Mode: "off"}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventDataDamage, "freshness.archive-off")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("archiving off is %q, want needs-work", finding.Verdict)
	}
	// It is a question about going back to a point in time, which only data
	// damage asks. Losing the server loses nothing the copy does not hold.
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if readinessHas(result, event, "freshness.archive-off") {
			t.Fatalf("%s was judged on point-in-time recovery", event)
		}
	}
}

// Archiving that is on and failing is worse than archiving that is off,
// because somebody believes it works.
func TestReadinessFailingArchivingNeedsWork(t *testing.T) {
	in := healthyReadiness()
	report := readyPrimaryReport(in.Now)
	archive := &report.Report.Databases[0].Cluster.Primary.Archive
	archive.FailedCount = 12
	archive.LastFailedWAL = "000000010000000000000043"
	archive.LastFailedAt = timeOf(in.Now.Add(-1 * time.Minute))
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventDataDamage, "freshness.archive-failing"); finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("failing archiving is %q, want needs-work", finding.Verdict)
	}

	// A failure older than the last success is a failure that was fixed.
	fixed := healthyReadiness()
	report = readyPrimaryReport(fixed.Now)
	archive = &report.Report.Databases[0].Cluster.Primary.Archive
	archive.FailedCount = 12
	archive.LastFailedAt = timeOf(fixed.Now.Add(-3 * time.Hour))
	fixed.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(fixed), EventDataDamage, "freshness.archive-failing") {
		t.Fatal("archiving that has succeeded since its last failure was reported as failing")
	}
}

// A copy with nothing to prove WAL archiving works is a copy that is the only
// point to go back to, whether or not anybody meant it that way.
func TestReadinessACopyWithNothingProvingArchivingWorksNeedsWork(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	report := readyPrimaryReport(in.Now)
	report.Report.Databases = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventDataDamage, "freshness.no-point-in-time")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a copy with no proof of archiving is %q, want needs-work", finding.Verdict)
	}
	// Archiving that demonstrably works is not this finding.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventDataDamage, "freshness.no-point-in-time") {
		t.Fatal("a primary archiving successfully was reported as having no point in time")
	}
}

// ---------------------------------------------------------------------------
// integrity: is the copy sound, and does anybody know?
// ---------------------------------------------------------------------------

// A backup nobody has read back is not known to restore.
func TestReadinessACopyNobodyHasReadBackNeedsWork(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].Verification = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "integrity.none-verified")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("an unverified source is %q, want needs-work", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, "main") {
		t.Fatalf("the finding does not name the source: %q", finding.Subject)
	}
	// Replication produces no copies, so it is never asked this question.
	for _, found := range readinessFindings(result) {
		if found.Code == "integrity.none-verified" && strings.Contains(found.Subject, "ledger") {
			t.Fatalf("a replication source was asked for a verified copy: %q", found.Subject)
		}
	}
}

// The newest copy failing is the one that matters, whatever the older ones
// did: it is the one somebody would reach for.
func TestReadinessTheNewestCopyFailingNeedsWork(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	first := backup.Report.Backups[0].Copies[0]
	failed := first
	failed.ID = "20261229-113000F"
	failed.FinishedAt = timeOf(in.Now.Add(-10 * time.Minute))
	failed.Result = "failed"
	failed.Error = "repository is full"
	backup.Report.Backups[0].Copies = []ProtectionCopy{first, failed}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "integrity.latest-failed"); finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a failed newest copy is %q, want needs-work", finding.Verdict)
	}
	// The failed copy is no evidence, so the recovery point is the older one.
	if !readinessHas(result, EventServerFailure, "copy.failed") {
		t.Fatal("a failed copy was not excluded from the evidence")
	}
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") {
		t.Fatal("the older copy stopped being a recovery point")
	}
}

// A copy under half the median of the earlier ones of its source is evidence
// that something stopped being copied. Compression and a quiet day move a
// backup by tens of percent; a halving does not.
func TestReadinessACopyUnderHalfTheMedianNeedsWork(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	template := backup.Report.Backups[0].Copies[0]
	copies := []ProtectionCopy{}
	for index, size := range []int64{800, 780, 820} {
		earlier := template
		earlier.ID = fmt.Sprintf("2026122%d-110000F", index+5)
		earlier.FinishedAt = timeOf(in.Now.Add(-time.Duration(index+2) * 24 * time.Hour))
		earlier.SizeBytes = bytesOf(size << 30)
		copies = append(copies, earlier)
	}
	newest := template
	newest.SizeBytes = bytesOf(100 << 30)
	backup.Report.Backups[0].Copies = append(copies, newest)
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "integrity.size-drop")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a copy at an eighth of the usual size is %q, want needs-work", finding.Verdict)
	}
	if finding.Figures["sizeBytes"] != 100<<30 || finding.Figures["earlierSizeBytes"] != 800<<30 {
		t.Fatalf("the finding carries %v, want the copy's size and the median of the earlier ones", finding.Figures)
	}

	// Two earlier copies are not a trend, so nothing is concluded from them.
	short := healthyReadiness()
	backup = readyBackupReport(short.Now)
	backup.Report.Backups[0].Copies = append(copies[:2:2], newest)
	short.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	if readinessHas(EvaluateReadiness(short), EventServerFailure, "integrity.size-drop") {
		t.Fatalf("a drop was called against fewer than %d earlier copies", ReadinessSizeDropMinCopies)
	}
}

// ---------------------------------------------------------------------------
// The usability filter: every exclusion names itself.
// ---------------------------------------------------------------------------

// A copy with no finish time cannot be placed in time, so it cannot be a
// recovery point.
func TestReadinessAnUndatedCopyIsNotEvidence(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies[0].FinishedAt = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "copy.undated"); finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("an undated copy is %q, want needs-work", finding.Verdict)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("an undated copy was still counted as a recovery point")
	}
}

// A copy the tool says failed is not a copy.
func TestReadinessAFailedCopyIsNotEvidence(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies[0].Result = "failed"
	backup.Report.Backups[0].Copies[0].Error = "connection reset by peer"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.failed")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a failed copy is %q, want needs-work", finding.Verdict)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("a failed copy was still counted as a recovery point")
	}
	if !strings.Contains(finding.Reason, "failed") {
		t.Fatalf("the reason does not carry the tool's own word for the result: %q", finding.Reason)
	}
}

// readinessWithCopyResult is the healthy group with one word written as the
// backup tool's own result, and nothing else to recover the data from.
func readinessWithCopyResult(result string) ReadinessInput {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies[0].Result = result
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	return in
}

// A copy's result is the backup tool's own word and not a vocabulary this
// product set, so there are three readings and not two. A word this product
// does not recognise is never read as a success, because that is a false
// ready; and never reported as a copy that failed either, because the tool did
// not say that, and telling an operator their backup failed when it wrote
// "complete" sends them to look at a backup that worked.
func TestReadinessACopyResultThisProductDoesNotRecogniseIsNeitherPassNorFail(t *testing.T) {
	result := EvaluateReadiness(readinessWithCopyResult("complete"))
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.result-unrecognised")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("an unrecognised result is %q, want unknown: nobody can tell whether this copy worked", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "complete") {
		t.Fatalf("the reason does not quote the word the tool wrote: %q", finding.Reason)
	}
	for _, word := range []string{"succeeded", "ok", "failed"} {
		if !strings.Contains(finding.NextStep, word) {
			t.Fatalf("the next step does not name %q among the words this product reads: %q", word, finding.NextStep)
		}
	}
	// It is not reported as a failure, by either rule that would say so.
	if readinessHas(result, EventServerFailure, "copy.failed") {
		t.Fatal("a word this product does not recognise was reported as a copy the tool said had failed")
	}
	if readinessHas(result, EventServerFailure, "integrity.latest-failed") {
		t.Fatal("the newest copy was called failed on the strength of a word this product does not recognise")
	}
	// And it is excluded from the usable evidence exactly as a failure is, so
	// an unreadable word can never read better than a readable one.
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatalf("an unrecognised result was still counted as a recovery point:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// Absent is not failure. pgBackRest reports a copy's trouble in its own error
// field and restic reports no per-copy result at all, so a copy with no result
// is the normal case for both real tools, and reading it as a failure would
// call every group either of them protects unrecoverable.
func TestReadinessACopyWithNoResultIsTheNormalCaseForTheRealTools(t *testing.T) {
	for _, word := range append([]string{}, ProtectionCopySucceeded...) {
		result := EvaluateReadiness(readinessWithCopyResult(word))
		for _, code := range []string{"copy.failed", "copy.result-unrecognised", "freshness.no-usable-copy"} {
			if readinessHas(result, EventServerFailure, code) {
				t.Fatalf("a copy whose result is %q raised %s, and this product reads that word as a success", word, code)
			}
		}
	}
	// Case and spaces are the tool's, not the operator's problem.
	for _, word := range []string{"OK", "Succeeded", " ok ", "SUCCESS"} {
		if readinessHas(EvaluateReadiness(readinessWithCopyResult(word)), EventServerFailure, "copy.result-unrecognised") {
			t.Fatalf("a copy whose result is %q was not recognised; the comparison ignores case and trims spaces", word)
		}
	}
	// And every word the contract reads as a failure is read as one.
	for _, word := range append([]string{}, ProtectionCopyFailed...) {
		if !readinessHas(EvaluateReadiness(readinessWithCopyResult(word)), EventServerFailure, "copy.failed") {
			t.Fatalf("a copy whose result is %q was not read as a copy the tool said had failed", word)
		}
	}
}

// pgBackRest sets no result on any copy and reports a copy's trouble in its
// own error field alone, so for the flagship backup tool the error is the only
// thing that ever says a copy went wrong. A copy carrying one is not evidence
// of a recovery.
func TestReadinessACopyTheToolRecordedAnErrorAgainstIsNotEvidence(t *testing.T) {
	in := readinessWithCopyResult("")
	backup := in.Evidence[readyBackup].Report
	backup.Report.Backups[0].Copies[0].Error = "pgbackrest recorded an error in this backup"

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.errored")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a copy the tool recorded an error against is %q, want needs-work", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "pgbackrest recorded an error in this backup") {
		t.Fatalf("the reason does not carry the tool's own error: %q", finding.Reason)
	}
	if !strings.Contains(finding.Subject, "20261229-110000F") {
		t.Fatalf("the finding does not name the copy it is about: %q", finding.Subject)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatalf("a copy with an error against it was still counted as a recovery point:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}

	// The error wins over the result. A copy that says it succeeded and
	// carries an error is contradictory evidence, and the only safe reading of
	// a contradiction is the one that does not promise a recovery.
	contradictory := readinessWithCopyResult("succeeded")
	report := contradictory.Evidence[readyBackup].Report
	report.Report.Backups[0].Copies[0].Error = "checksum mismatch on 3 files"
	if !readinessHas(EvaluateReadiness(contradictory), EventServerFailure, "copy.errored") {
		t.Fatal("a copy that claimed success and carried an error was read as a copy that worked")
	}

	// A copy the tool itself called failed is not reported twice. The result
	// word and the error are the same news there, so the tool's own verdict is
	// what is reported, carrying the error it came with.
	both := readinessWithCopyResult("failed")
	report = both.Evidence[readyBackup].Report
	report.Report.Backups[0].Copies[0].Error = "repository is full"
	failed := EvaluateReadiness(both)
	if readinessHas(failed, EventServerFailure, "copy.errored") {
		t.Fatal("a copy the tool called failed was reported as both failed and errored")
	}
	if !strings.Contains(readinessFindingOf(t, failed, EventServerFailure, "copy.failed").Reason, "repository is full") {
		t.Fatal("the failed copy's finding dropped the error the tool reported with it")
	}

	// An unrecognised word and an error are different news asking for
	// different things, so both are reported.
	muddled := readinessWithCopyResult("complete")
	report = muddled.Evidence[readyBackup].Report
	report.Report.Backups[0].Copies[0].Error = "tar exited 2"
	muddy := EvaluateReadiness(muddled)
	if !readinessHas(muddy, EventServerFailure, "copy.errored") ||
		!readinessHas(muddy, EventServerFailure, "copy.result-unrecognised") {
		t.Fatalf("an unrecognised word with an error against it reported only one of the two:\n%s",
			strings.Join(readinessCodes(muddy), "\n"))
	}
}

// A standby with replay paused is deliberately not applying what it receives,
// so it is not current however few bytes are waiting. Pause an idle primary's
// standby and it reports zero pending for as long as the primary stays idle,
// which is the same reading as a byte-for-byte current one.
func TestReadinessAStandbyWithReplayPausedIsNotCurrent(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{{
		ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyBackup,
		Name: "ledger", Paths: []string{readyDataPath, "/etc/postgresql"},
	}}
	primary := readyPrimaryReport(in.Now)
	primary.Report.Backups = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}
	standby := readyBackupReport(in.Now)
	standby.Report.Databases[0].Cluster.Standby.ReplayPaused = true
	standby.Report.Databases[0].Cluster.Standby.ReplayPausedState = "paused"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: standby}

	result := EvaluateReadiness(in)
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if readinessItemOf(t, result, event, ItemFreshness).Verdict == ReadinessReady {
			t.Fatalf("%s: freshness reads ready with a standby that is not applying what it receives", event)
		}
		if readinessItemOf(t, result, event, ItemLocation).Verdict == ReadinessReady {
			t.Fatalf("%s: a paused standby was counted as a cover in another place", event)
		}
	}
	if result.Verdict == ReadinessReady {
		t.Fatal("a group whose only cover has replay paused reads ready")
	}
}

// A copy states what it would restore. Where what it states does not reach the
// data its source is declared to protect, the tool is contradicting the
// declaration, and the tool is the one that did the copying.
func TestReadinessACopyThatStatesItRestoresSomewhereElseIsNotEvidenceHere(t *testing.T) {
	in := readinessWithCopyResult("succeeded")
	backup := in.Evidence[readyBackup].Report
	backup.Report.Backups[0].Copies[0].Covers = ProtectionCovers{Paths: []string{"/srv/other"}}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.covers-elsewhere")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a copy that restores somewhere else is %q, want needs-work on the finding", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "/srv/other") || !strings.Contains(finding.Reason, readyDataPath) {
		t.Fatalf("the reason does not say what the copy restores and what it should: %q", finding.Reason)
	}
	// The composition, not the finding, is what makes it not-recoverable: the
	// source yields this member no recovery point at all.
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatalf("a copy of somewhere else was still counted as this member's recovery point:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessEventOf(t, result, EventDataDamage).Verdict != ReadinessNotRecoverable {
		t.Fatal("a group whose only copy restores somewhere else is recoverable from a deletion")
	}
	// Nor does it place the data: a copy of somewhere else is not this
	// member's cover wherever it is kept.
	if readinessItemOf(t, result, EventSiteDisaster, ItemLocation).Verdict == ReadinessReady {
		t.Fatal("a copy of somewhere else was counted as this member's off-site cover")
	}

	// pgBackRest sets no covers on any copy, so an empty set states nothing
	// and must change nothing. This is the normal case, not a corner.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventServerFailure, "copy.covers-elsewhere") {
		t.Fatal("a copy that states nothing about what it restores was read as restoring somewhere else")
	}
	// And a copy covering a directory covers what is in it.
	under := readinessWithCopyResult("succeeded")
	under.Evidence[readyBackup].Report.Report.Backups[0].Copies[0].Covers =
		ProtectionCovers{Paths: []string{"/var/lib/postgresql"}}
	if readinessHas(EvaluateReadiness(under), EventServerFailure, "copy.covers-elsewhere") {
		t.Fatal("a copy stating a directory above the data was read as restoring somewhere else")
	}
}

// RA-SS-R8 is the only reference this engine cites that quantifies anything at
// all, and what it quantifies is this: validate at least once a year. A copy
// that restored three years ago is not evidence that today's copy restores.
func TestReadinessAVerificationOlderThanAYearIsNotEvidenceTheSourceRestores(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{
		Result: "passed", At: timeOf(in.Now.Add(-400 * 24 * time.Hour)),
	}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "integrity.verification-stale")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a verification from over a year ago is %q, want needs-work", finding.Verdict)
	}
	if finding.Figures["ageDays"] != 400 || finding.Figures["limitDays"] != 365 {
		t.Fatalf("the finding carries %v, want 400 days against a limit of 365", finding.Figures)
	}
	// Never verified and verified too long ago are different news with
	// different next steps, so they are never the same finding.
	if readinessHas(result, EventServerFailure, "integrity.none-verified") {
		t.Fatal("a source that was verified was also reported as never verified")
	}
	cited := false
	for _, basis := range finding.Basis {
		if basis.Article == "RA-SS-R8" {
			cited = true
		}
	}
	if !cited {
		t.Fatalf("the one reference that names a period is not cited for the period: %+v", finding.Basis)
	}

	// A verification inside the year is evidence, and the healthy group's is.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventServerFailure, "integrity.verification-stale") {
		t.Fatal("a verification from a quarter of an hour ago was called stale")
	}
	// A verification with no date cannot be shown to be inside any period.
	undated := healthyReadiness()
	backup = readyBackupReport(undated.Now)
	backup.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{Result: "passed"}
	undated.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	if !readinessHas(EvaluateReadiness(undated), EventServerFailure, "integrity.verification-stale") {
		t.Fatal("a verification that records no date was read as one inside the year")
	}
}

// The operator declares how often a backup should write a result, the agent
// measures the file against that window, and this is that measurement being
// read. It is their own expectation being missed, not this product's.
func TestReadinessAResultFileOutsideItsOwnWindowSaysTheBackupStoppedRunning(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Tool = "result-file"
	backup.Report.Backups[0].File = &ProtectionFile{
		State: "stale", Version: 1,
		WrittenAt:  timeOf(in.Now.Add(-50 * time.Hour)),
		AgeSeconds: millisOf(50 * 3600), MaxAgeSeconds: 93600,
	}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "freshness.result-file-stale")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a result file outside its own window is %q, want needs-work", finding.Verdict)
	}
	if finding.Figures["limitMinutes"] != 1560 {
		t.Fatalf("the finding carries %v, want the window the node declared", finding.Figures)
	}

	// It is a different claim from the recovery point objective and stands
	// whether that objective is loose, tight or unset.
	for _, rpo := range []*int{nil, minutes(10080)} {
		loose := healthyReadiness()
		loose.Group.RPOMinutes = rpo
		report := readyBackupReport(loose.Now)
		report.Report.Backups[0].Tool = "result-file"
		report.Report.Backups[0].File = &ProtectionFile{State: "stale", Version: 1, MaxAgeSeconds: 93600}
		loose.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		if !readinessHas(EvaluateReadiness(loose), EventServerFailure, "freshness.result-file-stale") {
			t.Fatal("a stale result file was suppressed by the group's recovery point objective")
		}
	}
	// A file inside its window says nothing.
	current := healthyReadiness()
	report := readyBackupReport(current.Now)
	report.Report.Backups[0].File = &ProtectionFile{State: "current", Version: 1, MaxAgeSeconds: 93600}
	current.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(current), EventServerFailure, "freshness.result-file-stale") {
		t.Fatal("a result file inside its declared window was reported as stale")
	}
}

// Being in pg_stat_replication is being connected and is not being caught up.
// A standby in startup or catchup can report nothing behind while holding none
// of the recent data, which is the byte count lying exactly as a cut-off
// standby's does.
func TestReadinessAStandbyThePrimarySaysIsNotStreamingIsNotCurrent(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources[2].NodeID = readyPrimary
	primary := readyPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Primary.Standbys[0].State = "catchup"
	primary.Report.Databases[0].Cluster.Primary.Standbys[0].ReplayBehindBytes = bytesOf(0)
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}
	standby := readyBackupReport(in.Now)
	standby.Report.Databases = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: standby}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.catching-up")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a standby that is not streaming is %q, want needs-work", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "catchup") {
		t.Fatalf("the reason does not name the state the primary reported: %q", finding.Reason)
	}
	// Data damage is not judged on a replica at all, as for every replica rule.
	if readinessHas(result, EventDataDamage, "replica.catching-up") {
		t.Fatal("data damage was judged on a replica")
	}
	// A streaming standby is not this finding.
	streaming := healthyReadiness()
	streaming.Group.Sources[2].NodeID = readyPrimary
	quiet := readyBackupReport(streaming.Now)
	quiet.Report.Databases = nil
	streaming.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: quiet}
	if readinessHas(EvaluateReadiness(streaming), EventServerFailure, "replica.catching-up") {
		t.Fatal("a standby the primary reports as streaming was called not caught up")
	}
}

// pgBackRest never writes a result word, so keying the source-level sentence on
// the word alone left it silently unavailable for the flagship tool of the
// database this product is built around.
func TestReadinessTheNewestCopyGoingWrongIsReportedOnEitherChannel(t *testing.T) {
	for _, channel := range []struct {
		name   string
		result string
		fault  string
	}{
		{"the tool's result word", "failed", ""},
		{"the tool's error channel", "", "pgbackrest recorded an error in this backup"},
	} {
		in := healthyReadiness()
		backup := readyBackupReport(in.Now)
		first := backup.Report.Backups[0].Copies[0]
		newest := first
		newest.ID = "20261229-113000F"
		newest.FinishedAt = timeOf(in.Now.Add(-10 * time.Minute))
		newest.Result = channel.result
		newest.Error = channel.fault
		backup.Report.Backups[0].Copies = []ProtectionCopy{first, newest}
		in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

		if !readinessHas(EvaluateReadiness(in), EventServerFailure, "integrity.latest-failed") {
			t.Fatalf("a newest copy that went wrong on %s was not reported at the source", channel.name)
		}
	}
	// And a word this product does not recognise is still not a failure here.
	odd := healthyReadiness()
	backup := readyBackupReport(odd.Now)
	backup.Report.Backups[0].Copies[0].Result = "complete"
	odd.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	if readinessHas(EvaluateReadiness(odd), EventServerFailure, "integrity.latest-failed") {
		t.Fatal("a copy whose result word is merely unrecognised was reported as one that went wrong")
	}
}

// The label-before-the-underscore convention is pgBackRest's alone. restic
// reports every snapshot as "snapshot" and a result file's type is the
// operator's own word, so neither can be read with pgBackRest's label parsing.
func TestReadinessOnlyPgBackRestCopiesAreReadForAMissingBase(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Tool = "result-file"
	backup.Report.Backups[0].Copies[0].Type = "incr"
	backup.Report.Backups[0].Copies[0].ID = "nightly-incremental"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	if readinessHas(EvaluateReadiness(in), EventServerFailure, "copy.base-missing") {
		t.Fatal("a result file whose own word for its type is \"incr\" had pgBackRest's label parsing applied to it")
	}
}

// The server half of protectionCopyResults in docs/contracts/agent-server.json.
// The lists are a reading of an open vocabulary rather than the vocabulary
// itself, and they live in the contract because the script that writes a result
// file, the documented example and whatever judges the evidence have already
// drifted apart once.
func TestReadinessTheCopyResultReadingMatchesTheContract(t *testing.T) {
	raw, err := os.ReadFile(readinessContractPath(t))
	if err != nil {
		t.Fatalf("reading the contract: %v", err)
	}
	var contract struct {
		CopyResults map[string][]string `json:"protectionCopyResults"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parsing the contract: %v", err)
	}
	if len(contract.CopyResults) == 0 {
		t.Fatal("the contract carries no protectionCopyResults; this reading and the script can drift again")
	}
	for name, mine := range map[string][]string{
		"succeeded": ProtectionCopySucceeded,
		"failed":    ProtectionCopyFailed,
	} {
		document, listed := contract.CopyResults[name]
		if !listed {
			t.Fatalf("the contract has no %q list of copy results", name)
		}
		if strings.Join(mine, ",") != strings.Join(document, ",") {
			t.Errorf("this server reads %v as %s and the contract says %v", mine, name, document)
		}
	}
	// A word in both lists would make the reading depend on which is checked
	// first, and the one that can produce a false ready must not be reachable
	// by accident.
	for _, word := range ProtectionCopySucceeded {
		if slices.Contains(ProtectionCopyFailed, word) {
			t.Errorf("%q is read as both a success and a failure", word)
		}
	}
	// "done" and "completed" are excluded on purpose: a run can complete with
	// errors, and this is the only list that can produce a false ready.
	for _, word := range []string{"done", "completed", "complete", "partial", "warning"} {
		if slices.Contains(ProtectionCopySucceeded, word) {
			t.Errorf("%q is read as a success, and it can be written of a run that completed with errors", word)
		}
	}
}

// A copy of nothing is not a copy, whatever the tool called it.
func TestReadinessAnEmptyCopyIsNotEvidence(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies[0].SizeBytes = bytesOf(0)
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "copy.size-zero"); finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a copy of zero bytes is %q, want needs-work", finding.Verdict)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("an empty copy was still counted as a recovery point")
	}
}

// An incremental restores nothing without the full backup it was taken
// against, so a repository that has expired the base has expired the
// increments with it.
func TestReadinessAPgBackRestIncrementalWhoseBaseIsGone(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = in.Group.Sources[:2]
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	incremental := backup.Report.Backups[0].Copies[0]
	incremental.ID = "20261220-110000F_20261229-110000I"
	incremental.Type = "incr"
	backup.Report.Backups[0].Copies = []ProtectionCopy{incremental}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "copy.base-missing")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("an incremental with no base is %q, want needs-work", finding.Verdict)
	}
	if !strings.Contains(finding.Subject, "20261220-110000F_20261229-110000I") {
		t.Fatalf("the finding does not name the copy: %q", finding.Subject)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("an incremental whose base is gone was counted as a recovery point")
	}

	// With the base in the repository it is a copy like any other.
	whole := healthyReadiness()
	whole.Group.Sources = whole.Group.Sources[:2]
	backup = readyBackupReport(whole.Now)
	backup.Report.Databases = nil
	base := backup.Report.Backups[0].Copies[0]
	base.ID = "20261220-110000F"
	base.FinishedAt = timeOf(whole.Now.Add(-9 * 24 * time.Hour))
	backup.Report.Backups[0].Copies = []ProtectionCopy{base, incremental}
	whole.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	if readinessHas(EvaluateReadiness(whole), EventServerFailure, "copy.base-missing") {
		t.Fatal("an incremental whose base is in the repository was excluded")
	}
}

// The measurement the docs prove: an idle primary writes no transactions, so a
// standby that is byte-for-byte current reports an age that climbs without
// bound. And a standby cut off from its primary reports nothing waiting
// either, which is the same reading as a perfectly current one until you look
// at whether a receiver is running.
func TestReadinessAnIdleCaughtUpStandbyIsCurrentAndADisconnectedOneIsNot(t *testing.T) {
	// The fixture's standby has replayed nothing for forty minutes and is
	// caught up. It is current, and the group's recovery point is now.
	in := healthyReadiness()
	in.Group.RPOMinutes = minutes(5)
	in.Group.Sources = []ProtectionSource{{
		ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyBackup,
		Name: "ledger", Paths: []string{readyDataPath, "/etc/postgresql"},
	}}
	report := readyPrimaryReport(in.Now)
	report.Report.Backups = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("an idle, caught-up standby was read as forty minutes behind:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("a caught-up standby was not counted as a recovery point for losing the server")
	}
	if readinessHas(result, EventServerFailure, "replica.disconnected") {
		t.Fatal("a connected standby was reported disconnected")
	}

	// Now cut it off, and change nothing else. Its byte counts still say
	// caught up, which is exactly the trap.
	cut := in
	standby := readyBackupReport(cut.Now)
	standby.Report.Databases[0].Cluster.Standby.Upstream.Connected = false
	standby.Report.Databases[0].Cluster.Standby.Upstream.Status = ""
	cut.Evidence = map[string]ReadinessNodeEvidence{
		readyPrimary: cut.Evidence[readyPrimary],
		readyBackup:  {Status: "ok", Online: true, Report: standby},
	}

	result = EvaluateReadiness(cut)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.disconnected")
	if finding.Verdict != ReadinessNeedsWork || finding.Item != ItemFreshness {
		t.Fatalf("a disconnected standby is %s/%s, want freshness/needs-work", finding.Item, finding.Verdict)
	}
	if !readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatalf("a disconnected standby was counted as a recovery point:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessItemOf(t, result, EventServerFailure, ItemFreshness).Verdict == ReadinessReady {
		t.Fatal("freshness reads ready with a standby that is cut off")
	}

	// A standby that is connected and behind is behind, and says by how much.
	//
	// The primary in this fixture reports it as nothing behind, which is the
	// contradiction: one of the two readings is stale and nothing says which, so
	// the worse of them stands. The answer is that nothing places this standby's
	// recovery point, not that there is no recovery point -- the standby is
	// there and holds data, and "nothing usable covers this member" would be a
	// sentence about a standby that exists.
	behind := in
	standby = readyBackupReport(behind.Now)
	standby.Report.Databases[0].Cluster.Standby.PendingReplayBytes = bytesOf(4 << 30)
	behind.Evidence = map[string]ReadinessNodeEvidence{
		readyPrimary: behind.Evidence[readyPrimary],
		readyBackup:  {Status: "ok", Online: true, Report: standby},
	}
	waiting := EvaluateReadiness(behind)
	unplaced := readinessFindingOf(t, waiting, EventServerFailure, "replica.point-unknown")
	if unplaced.Figures["behindBytes"] != 4<<30 {
		t.Fatalf("the finding carries %v, want the four gigabytes the standby reported waiting", unplaced.Figures)
	}
	if got := readinessItemOf(t, waiting, EventServerFailure, ItemFreshness).Verdict; got != ReadinessUnknown {
		t.Fatalf("freshness reads %q for a standby with four gigabytes waiting to be replayed, want unknown\n%s",
			got, strings.Join(readinessCodes(waiting), "\n"))
	}
}

// Positive evidence that what an operator believes protects them is a copy of
// something else. It is not "we could not tell"; it is "we told you, and it is
// not yours".
func TestReadinessAReplicaWhoseSystemIdentifierDiffersFromItsPrimarys(t *testing.T) {
	in := healthyReadiness()
	standby := readyBackupReport(in.Now)
	standby.Report.Databases[0].Cluster.SystemIdentifier = "7180000000000000999"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: standby}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.identity-mismatch")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a standby of another cluster is %q, want not-recoverable", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "7180000000000000999") || !strings.Contains(finding.Reason, readySystemID) {
		t.Fatalf("the reason does not carry both identifiers: %q", finding.Reason)
	}
	if readinessEventOf(t, result, EventServerFailure).Verdict != ReadinessNotRecoverable {
		t.Fatal("losing the server is survivable with a standby of a different cluster")
	}
	// Data damage is not judged on a replica at all, so a broken replica does
	// not make a sound backup unrecoverable.
	if readinessHas(result, EventDataDamage, "replica.identity-mismatch") {
		t.Fatal("data damage was judged on a replica, which is no part of recovering it")
	}
	if readinessEventOf(t, result, EventDataDamage).Verdict == ReadinessNotRecoverable {
		t.Fatalf("a sound backup stopped covering data damage because a replica is broken:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// A replica an operator declared and nobody can see is reported, because they
// believe it is there.
func TestReadinessAReplicaNobodyCanSeeIsReportedMissing(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources[2].NodeID = readyPrimary
	in.Group.Sources[2].Name = "ledger"
	report := readyPrimaryReport(in.Now)
	report.Report.Databases[0].Cluster.Primary.Standbys = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	standby := readyBackupReport(in.Now)
	standby.Report.Databases = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: standby}

	result := EvaluateReadiness(in)
	if finding := readinessFindingOf(t, result, EventServerFailure, "replica.absent"); finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a replica nobody can see is %q, want needs-work", finding.Verdict)
	}
	// A standby the primary can see is not absent, whatever it is called.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventServerFailure, "replica.absent") {
		t.Fatal("a standby reporting for itself was called absent")
	}
}

// ---------------------------------------------------------------------------
// location: this product never says a copy is in the wrong place.
// ---------------------------------------------------------------------------

// A pgBackRest repository on an NFS mount and one on the node's own disk read
// identically from the node, so "not recoverable" would be a guess. The answer
// is that nobody has said where the copy is kept.
func TestReadinessACoverOnlyOnTheMembersOwnNodeIsUnknownForServerFailure(t *testing.T) {
	result := EvaluateReadiness(lonelyReadiness())
	finding := readinessFindingOf(t, result, EventServerFailure, "location.off-server-unknown")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a cover nobody has placed is %q, want unknown", finding.Verdict)
	}
	if !strings.Contains(finding.NextStep, "location") {
		t.Fatalf("the next step does not say what to record: %q", finding.NextStep)
	}
	// A copy that names the member's own site says nothing about which server
	// it is on, so it does not answer this question either.
	named := lonelyReadiness()
	report := named.Evidence[readyPrimary].Report
	report.Report.Backups[0].Copies[0].Location = ProtectionLocation{Site: readySeoul, Medium: "disk"}
	if !readinessHas(EvaluateReadiness(named), EventServerFailure, "location.off-server-unknown") {
		t.Fatal("a site name was read as proof the copy is off the server")
	}
	// A source on another node is: the repository this product can see is at
	// least not the member's own disk.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventServerFailure, "location.off-server-unknown") {
		t.Fatal("a repository on another node was not counted as off the server")
	}
}

// Nothing in the evidence says any copy is anywhere but here.
func TestReadinessNoCopyNamingWhereItIsKeptIsUnknownForSiteDisaster(t *testing.T) {
	result := EvaluateReadiness(lonelyReadiness())
	finding := readinessFindingOf(t, result, EventSiteDisaster, "location.off-site-unknown")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a copy nobody has placed is %q, want unknown for a site disaster", finding.Verdict)
	}
	if readinessItemOf(t, result, EventSiteDisaster, ItemLocation).Verdict == ReadinessReady {
		t.Fatal("the location of a copy nobody has placed reads ready")
	}
	// Data damage does not ask: a copy on the same server still undoes a
	// deletion.
	if _, ok := readinessEventOf(t, result, EventDataDamage).Item(ItemLocation); ok {
		t.Fatal("data damage was judged on where the copy is")
	}
}

// Every copy that names a site names this one. That is not "we cannot tell
// where it is"; it is "it is here", and here is what the disaster takes.
func TestReadinessEveryCopyNamingTheMembersOwnSiteIsUnknown(t *testing.T) {
	in := lonelyReadiness()
	report := in.Evidence[readyPrimary].Report
	report.Report.Backups[0].Copies[0].Location = ProtectionLocation{Site: readySeoul, Medium: "disk"}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventSiteDisaster, "location.same-site")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a copy at the member's own site is %q, want unknown", finding.Verdict)
	}
	if readinessHas(result, EventSiteDisaster, "location.off-site-unknown") {
		t.Fatal("a copy that names its site was also reported as unplaced")
	}
	// A standby in another site answers the question outright.
	if readinessHas(EvaluateReadiness(healthyReadiness()), EventSiteDisaster, "location.same-site") {
		t.Fatal("a standby in another site was not counted as off site")
	}
}

// ---------------------------------------------------------------------------
// Composition, and the invariants everything above rests on.
// ---------------------------------------------------------------------------

// A group is judged over every source it has, and one sound source does not
// answer for a broken one.
func TestReadinessTwoSourcesWhereOneIsGoodAndOneIsNot(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].Verification = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	subjects := []string{}
	for _, finding := range readinessFindings(result) {
		if finding.Code == "integrity.none-verified" {
			subjects = append(subjects, finding.Subject)
		}
	}
	if len(subjects) == 0 {
		t.Fatalf("the unverified source was not reported:\n%s", strings.Join(readinessCodes(result), "\n"))
	}
	for _, subject := range subjects {
		if strings.Contains(subject, "files") {
			t.Fatalf("the verified source was reported too: %q", subject)
		}
		if !strings.Contains(subject, "main") {
			t.Fatalf("the finding names %q, want the pgBackRest source", subject)
		}
	}
	// The sound source still carries the group's recovery point, so freshness
	// is not dragged down with integrity.
	if readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
		t.Fatal("an unverified copy stopped being a recovery point")
	}
}

// A finding whose code is not in the table is a bug: the table is what the
// docs page and the console render from, and a code nothing defines carries no
// verdict, no basis and no next step.
func TestReadinessEveryCodeAFindingCarriesResolvesInTheRules(t *testing.T) {
	for _, in := range readinessMutations() {
		result := EvaluateReadiness(in.input)
		for _, finding := range readinessFindings(result) {
			rule, ok := ReadinessRuleFor(finding.Code)
			if !ok {
				t.Fatalf("%s: finding %q is in no rule of the table", in.name, finding.Code)
			}
			if rule.Item != finding.Item || rule.Verdict != finding.Verdict {
				t.Fatalf("%s: finding %q is %s/%s and its rule is %s/%s",
					in.name, finding.Code, finding.Item, finding.Verdict, rule.Item, rule.Verdict)
			}
			// The rule table's own event column, held to on every screen: a
			// rule about losing the server must not appear under a deletion.
			if len(rule.Events) > 0 && !slices.Contains(rule.Events, finding.Event) {
				t.Fatalf("%s: finding %q is under %s and its rule fires on %v",
					in.name, finding.Code, finding.Event, rule.Events)
			}
			if finding.Reason == "" || finding.NextStep == "" {
				t.Fatalf("%s: finding %q has no reason or no next step", in.name, finding.Code)
			}
			if len(finding.Basis) == 0 {
				t.Fatalf("%s: finding %q carries no basis at all", in.name, finding.Code)
			}
			if len(finding.Evidence) == 0 {
				t.Fatalf("%s: finding %q carries nothing it was read from", in.name, finding.Code)
			}
		}
	}
}

// The API shows a reader the group's real verdict and removes the findings
// about nodes they may not see, so every finding has to say which nodes it is
// about in a field rather than in its prose.
func TestReadinessEveryFindingNamesTheNodeItIsAbout(t *testing.T) {
	names := map[string]string{"r1n10": readyPrimary, "r1n20": readyBackup}
	for _, in := range readinessMutations() {
		for _, finding := range readinessFindings(EvaluateReadiness(in.input)) {
			for name, id := range names {
				if !strings.Contains(finding.Subject, name) && !strings.Contains(finding.Reason, name) {
					continue
				}
				carried := false
				for _, evidence := range finding.Evidence {
					if evidence.NodeID == id {
						carried = true
					}
				}
				if !carried {
					t.Fatalf("%s: finding %q names %s and carries no evidence from it: %+v",
						in.name, finding.Code, name, finding.Evidence)
				}
			}
		}
	}
}

// Every rule fires on an event that asks its item. A location rule under data
// damage would be a row nothing can ever read.
func TestReadinessEveryRuleFiresOnAnEventThatJudgesItsItem(t *testing.T) {
	for _, rule := range ReadinessRules {
		events := rule.Events
		if len(events) == 0 {
			events = RecoveryEvents
		}
		for _, event := range events {
			items, ok := EventItems[event]
			if !ok {
				t.Fatalf("rule %s fires on %q, which is no recovery event", rule.Code, event)
			}
			found := false
			for _, item := range items {
				if item == rule.Item {
					found = true
				}
			}
			if !found {
				t.Fatalf("rule %s is a %s rule and fires on %s, which does not judge %s",
					rule.Code, rule.Item, event, rule.Item)
			}
		}
		if !rule.Verdict.Valid() || rule.Verdict == ReadinessReady {
			t.Fatalf("rule %s carries verdict %q: a rule that fires is never ready", rule.Code, rule.Verdict)
		}
		if rule.Summary == "" || rule.NextStep == "" {
			t.Fatalf("rule %s has no summary or no next step", rule.Code)
		}
	}
}

// A rule has to say what it rests on whichever profile the group chose, or a
// customer on one profile reads a verdict with nothing behind it. Where that
// is this product's own rule it says so, and is never dressed as a standard.
func TestReadinessEveryRuleKeepsABasisForEveryProfile(t *testing.T) {
	for _, rule := range ReadinessRules {
		if len(rule.Basis) == 0 {
			t.Fatalf("rule %s rests on nothing at all", rule.Code)
		}
		for _, id := range ProfileIDs() {
			kept := 0
			for _, basis := range rule.Basis {
				if len(basis.Profiles) == 0 {
					kept++
					continue
				}
				for _, allowed := range basis.Profiles {
					if allowed == id {
						kept++
					}
				}
			}
			if kept == 0 {
				t.Fatalf("rule %s rests on nothing a %s group may be shown", rule.Code, id)
			}
		}
		for _, basis := range rule.Basis {
			if basis.ProductRule() != (basis.Document == "") {
				t.Fatalf("rule %s has a basis that is unclear about whether it is this product's own", rule.Code)
			}
			if basis.Document == "" && basis.Article != "" {
				t.Fatalf("rule %s cites an article of no document: %q", rule.Code, basis.Article)
			}
		}
	}
}

// The Korean finance articles bind banks and nobody else, so a group on
// another profile is never shown one.
func TestReadinessAFinanceArticleIsNeverShownToAnotherProfilesGroup(t *testing.T) {
	in := healthyReadiness()
	in.Group.ProfileID = ProfileGeneral
	in.Group.ProfileVersion = 1
	in.Group.Tier = "a2"
	in.Group.CoreBusinessFunction = false
	in.Profile, _ = Profile(ProfileGeneral, 1)
	in.Group.Sources = nil

	for _, finding := range readinessFindings(EvaluateReadiness(in)) {
		for _, basis := range finding.Basis {
			if strings.Contains(basis.Document, "전자금융감독규정") {
				t.Fatalf("finding %q cites %s to a public-sector group", finding.Code, basis.Article)
			}
		}
	}

	// And the finance profile's own group is shown them.
	cited := false
	for _, finding := range readinessFindings(EvaluateReadiness(healthyReadiness())) {
		for _, basis := range finding.Basis {
			if strings.Contains(basis.Document, "전자금융감독규정") {
				cited = true
			}
		}
	}
	if !cited {
		t.Fatal("a finance group was shown no article of its own regulation")
	}
}

// No freshness rule may cite the finance regulation: it names no recovery
// point anywhere, and quoting an obligation that does not exist is the same
// kind of lie as a false ready.
func TestReadinessNoFreshnessRuleCitesTheFinanceRegulationForARecoveryPoint(t *testing.T) {
	for _, rule := range ReadinessRules {
		if rule.Item != ItemFreshness {
			continue
		}
		for _, basis := range rule.Basis {
			if strings.Contains(basis.Document, "전자금융감독규정") {
				t.Fatalf("freshness rule %s cites %s of a regulation that names no recovery point",
					rule.Code, basis.Article)
			}
		}
	}
}

// A question nobody runs is listed on every group and never counted as
// passed. A check that reads as a pass is the one thing this product must
// never do.
func TestReadinessTheNotCheckedListIsNeverCountedAsPassed(t *testing.T) {
	result := EvaluateReadiness(healthyReadiness())
	want := []string{
		"unchecked.capacity", "unchecked.config-drift", "unchecked.deletion-protection",
		"unchecked.encryption-keys",
	}
	codes := []string{}
	for _, unchecked := range result.NotChecked {
		if unchecked.Text == "" {
			t.Fatalf("%s says nothing about what is not checked", unchecked.Code)
		}
		codes = append(codes, unchecked.Code)
	}
	sort.Strings(codes)
	if strings.Join(codes, ",") != strings.Join(want, ",") {
		t.Fatalf("the not-checked list is %v, want %v", codes, want)
	}
	for _, finding := range readinessFindings(result) {
		if strings.HasPrefix(finding.Code, "unchecked.") {
			t.Fatalf("%s was reported as a finding, which would read as a check that ran", finding.Code)
		}
	}
	if result.Verdict == ReadinessReady {
		t.Fatal("a group with five unanswered questions reads ready")
	}
}

// The order of the verdicts is this product's own, and everything above rests
// on it.
func TestReadinessTheWorseOfTwoVerdictsIsTheWorseOne(t *testing.T) {
	for index, verdict := range ReadinessVerdicts {
		if verdict.Rank() != index {
			t.Fatalf("%s ranks %d, want %d", verdict, verdict.Rank(), index)
		}
		if !verdict.Valid() {
			t.Fatalf("%s is not a verdict", verdict)
		}
	}
	if ReadinessVerdicts[0] != ReadinessNotRecoverable || ReadinessVerdicts[len(ReadinessVerdicts)-1] != ReadinessReady {
		t.Fatalf("the verdicts run %v, want the worst first and ready last", ReadinessVerdicts)
	}
	if WorseOf(ReadinessReady, ReadinessUnknown) != ReadinessUnknown {
		t.Fatal("ready beat unknown")
	}
	if WorseOf(ReadinessUnknown, ReadinessNeedsWork) != ReadinessUnknown {
		t.Fatal("a question this product cannot answer read better than work somebody has to do")
	}
	if WorseOf(ReadinessNotRecoverable, ReadinessUnknown) != ReadinessNotRecoverable {
		t.Fatal("unknown beat not-recoverable")
	}
	if ReadinessVerdict("invented").Valid() {
		t.Fatal("a verdict nothing defines is valid")
	}
}

// ---------------------------------------------------------------------------
// The property this whole engine exists to have.
// ---------------------------------------------------------------------------

type readinessMutation struct {
	name string
	// change is kept as a function so mutations compose. The property test
	// applies one on top of another, which is the only way to compare two
	// inputs that both already hold less than the healthy fixture.
	change func(in *ReadinessInput)
	input  ReadinessInput
	// premise marks a mutation that changes what is being asked rather than
	// what is known about it: the group's own declaration, not the evidence
	// gathered against it.
	//
	// Losing the service list means nothing says whether this member holds
	// data at all, so "nothing usable covers its data" stops being a sentence
	// with a subject. Dropping a declared source is the same move one step
	// out: a group that no longer claims a standby has no unanswered question
	// about that standby, so "could not read it" correctly stops being the
	// answer -- the group is protected worse and described completely, and
	// those are different axes.
	//
	// Monotonicity is a statement about evidence, so it does not apply to
	// these pairs and they are never used as the second of a pair. They are
	// still used as the first, where the question they pose is the fixed one.
	premise bool
	// replicaOnly marks a mutation that touches nothing but a standby's own
	// reported position. Data damage must be blind to every one of them.
	replicaOnly bool
	// touches names the one piece of evidence a mutation writes, where more
	// than one mutation writes it. Two mutations of the same field are
	// alternatives and not a composition: the second simply overwrites the
	// first, so the pair holds no less evidence than either -- a copy recorded
	// as "failed" says more than one recorded with a word nobody reads, and
	// reading the definite failure as the better-informed answer is correct.
	// Pairs that share a key are not compared.
	touches string
	// adverse marks a mutation that records a bad fact rather than taking a
	// good one away: a standby reported disconnected, a copy the tool called
	// failed, an error written against a repository.
	//
	// The distinction matters in one direction only. Taking evidence away can
	// never make this product more certain, so an item reading "unknown"
	// before a removal must read "unknown" after it -- anything else is
	// inferring from absence. Recording a bad fact is the opposite: it is new
	// information, and it is allowed and expected to resolve an open question
	// into a definite one. So the unknown-persistence assertion runs on
	// removals and this flag is what keeps the adverse ones out of it.
	adverse bool
}

// readinessMutations is one thing taken away or aged, once for each thing.
// Each is a real way evidence goes missing at a site.
func readinessMutations() []readinessMutation {
	mutations := []readinessMutation{{
		name: "nothing changed", change: func(*ReadinessInput) {}, input: healthyReadiness(),
	}}
	add := func(name string, change func(in *ReadinessInput)) {
		in := healthyReadiness()
		change(&in)
		mutations = append(mutations, readinessMutation{name: name, change: change, input: in})
	}
	addPremise := func(name string, change func(in *ReadinessInput)) {
		add(name, change)
		mutations[len(mutations)-1].premise = true
	}
	addReplica := func(name string, change func(in *ReadinessInput)) {
		add(name, change)
		mutations[len(mutations)-1].replicaOnly = true
	}
	// In place, on whatever report the input already holds, so that two
	// mutations of the same report compose instead of the second discarding
	// the first. Status and Online are left as they are for the same reason.
	withReport := func(in *ReadinessInput, nodeID string, fresh func(time.Time) *StoredProtectionReport,
		change func(report *StoredProtectionReport)) {
		evidence := in.Evidence[nodeID]
		if evidence.Report == nil {
			evidence.Report = fresh(in.Now)
		}
		change(evidence.Report)
		in.Evidence[nodeID] = evidence
	}
	withBackup := func(in *ReadinessInput, change func(report *StoredProtectionReport)) {
		withReport(in, readyBackup, readyBackupReport, change)
	}
	withPrimary := func(in *ReadinessInput, change func(report *StoredProtectionReport)) {
		withReport(in, readyPrimary, readyPrimaryReport, change)
	}

	add("drop a copy", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) { report.Report.Backups[0].Copies = nil })
	})
	addPremise("drop a source", func(in *ReadinessInput) {
		in.Group.Sources = in.Group.Sources[:1]
	})
	addPremise("drop every source", func(in *ReadinessInput) { in.Group.Sources = nil })
	addReplica("drop a replica", func(in *ReadinessInput) {
		// Only the standby's observation: this node's backups are a separate
		// list and are left alone, so data damage must not notice.
		withBackup(in, func(report *StoredProtectionReport) { report.Report.Databases = nil })
	})
	add("age the report past the limit", func(in *ReadinessInput) {
		withPrimary(in, func(report *StoredProtectionReport) {
			report.ObservedAt = in.Now.Add(-ReadinessEvidenceMaxAge - time.Minute)
			report.Report.ObservedAt = report.ObservedAt
		})
	})
	add("take the node offline", func(in *ReadinessInput) {
		evidence := in.Evidence[readyPrimary]
		evidence.Online = false
		in.Evidence[readyPrimary] = evidence
	})
	add("blank a location", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Location = ProtectionLocation{}
		})
	})
	// Moving a copy closer to the event is the other direction the property runs
	// in, and it is the one the survival rules were written for: a copy that
	// moves to the site the disaster takes, or a standby that moves to the
	// server that fails, can only make the answer worse or leave it alone.
	add("move the copy to the member's own site", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Location.Site = readySeoul
		})
	})
	add("move the other node to the member's own site", func(in *ReadinessInput) {
		node := in.Nodes[readyBackup]
		node.SiteID = readySeoul
		in.Nodes[readyBackup] = node
	})
	add("blank a verification", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Verification = nil
		})
	})
	add("zero a size", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].SizeBytes = bytesOf(0)
		})
	})
	addReplica("disconnect the upstream", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.Standby.Upstream.Connected = false
		})
	})
	add("turn archiving off", func(in *ReadinessInput) {
		withPrimary(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.Primary.Archive = ProtectionArchive{Mode: "off"}
		})
	})
	add("unset the recovery point objective", func(in *ReadinessInput) { in.Group.RPOMinutes = nil })
	add("forget the profile version", func(in *ReadinessInput) {
		in.ProfileKnown = false
		in.Profile = CriteriaProfile{}
	})
	addPremise("lose the service list", func(in *ReadinessInput) {
		node := in.Nodes[readyPrimary]
		node.ServicesReadable = false
		in.Nodes[readyPrimary] = node
	})
	add("lose the declaration", func(in *ReadinessInput) {
		withPrimary(in, func(report *StoredProtectionReport) { report.Report.Declaration.State = "missing" })
	})
	add("write a result word nobody reads", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Result = "complete"
		})
	})
	add("record an error against the copy", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Error = "pgbackrest recorded an error in this backup"
		})
	})
	addReplica("pause the standby's replay", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.Standby.ReplayPaused = true
		})
	})
	add("fail the copy", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Result = "failed"
		})
	})
	add("state that the copy restores somewhere else", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Covers = ProtectionCovers{Paths: []string{"/srv/other"}}
		})
	})
	add("age the verification past a year", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{
				Result: "passed", At: timeOf(in.Now.Add(-400 * 24 * time.Hour)),
			}
		})
	})
	add("take the date off the verification", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{Result: "passed"}
		})
	})
	add("let the result file go stale", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].File = &ProtectionFile{
				State: "stale", Version: 1, MaxAgeSeconds: 93600,
				AgeSeconds: millisOf(50 * 3600),
			}
		})
	})
	addReplica("report the standby as still catching up", func(in *ReadinessInput) {
		withPrimary(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.Primary.Standbys[0].State = "catchup"
		})
	})
	add("record an error against the newest copy only", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			copies := report.Report.Backups[0].Copies
			copies[len(copies)-1].Error = "pgbackrest recorded an error in this backup"
		})
	})
	add("undate the copy", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].FinishedAt = nil
		})
	})
	add("age the copy past the objective", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].FinishedAt = timeOf(in.Now.Add(-10 * time.Hour))
		})
	})
	addReplica("change the standby's identity", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.SystemIdentifier = "7180000000000000999"
		})
	})
	add("make the source unreadable", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].State = ProtectionUnreadable
			report.Report.Backups[0].Reason = "no-permission"
			report.Report.Backups[0].Copies = nil
		})
	})
	addPremise("forget the member", func(in *ReadinessInput) {
		delete(in.Services, ProtectionMemberKey(readyPrimary, readyService))
	})
	addPremise("forget the member's site", func(in *ReadinessInput) {
		node := in.Nodes[readyPrimary]
		node.SiteID, node.SiteName = "", ""
		in.Nodes[readyPrimary] = node
	})
	addPremise("forget the group's primary site", func(in *ReadinessInput) {
		in.Group.PrimarySiteID = ""
	})
	addPremise("forget which node a source is on", func(in *ReadinessInput) {
		in.Group.Sources[0].NodeID = ""
	})
	addReplica("blank the standby's position", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Databases[0].Cluster.Standby.PendingReplayBytes = nil
		})
	})
	add("date the backup's reading in the future", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].ObservedAt = in.Now.Add(10 * 24 * time.Hour)
		})
	})
	add("truncate the copy list", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].CopiesTruncated = true
		})
	})
	add("leave the node awaiting its first report", func(in *ReadinessInput) {
		evidence := in.Evidence[readyBackup]
		evidence.Status, evidence.Report = "awaiting-report", nil
		in.Evidence[readyBackup] = evidence
	})
	add("leave the node not reporting", func(in *ReadinessInput) {
		evidence := in.Evidence[readyBackup]
		evidence.Status, evidence.Report = "not-reported", nil
		in.Evidence[readyBackup] = evidence
	})
	add("archive nothing for three weeks", func(in *ReadinessInput) {
		withPrimary(in, func(report *StoredProtectionReport) {
			archive := &report.Report.Databases[0].Cluster.Primary.Archive
			archive.ArchivedCount, archive.FailedCount = 1024, 0
			archive.LastArchivedAt = timeOf(in.Now.Add(-21 * 24 * time.Hour))
		})
	})
	add("error the repository beside its copies", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].ToolError = "WAL segment 000000010000000000000042 is missing from the repository"
		})
	})
	add("fail the read-back", func(in *ReadinessInput) {
		withBackup(in, func(report *StoredProtectionReport) {
			report.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{
				Result: "failed", At: timeOf(in.Now.Add(-25 * time.Minute)),
			}
		})
	})
	addPremise("take every path off the member", func(in *ReadinessInput) {
		in.Services[ProtectionMemberKey(readyPrimary, readyService)] = NodeService{
			Name: readyService, Kind: ServiceUnit,
			StatefulCandidate: StatefulYes, StatefulReason: "postgres-data",
		}
	})

	for _, name := range []string{
		"disconnect the upstream",
		"turn archiving off",
		"write a result word nobody reads",
		"record an error against the copy",
		"pause the standby's replay",
		"fail the copy",
		"state that the copy restores somewhere else",
		"age the verification past a year",
		"let the result file go stale",
		"report the standby as still catching up",
		"record an error against the newest copy only",
		"age the copy past the objective",
		"change the standby's identity",
		"zero a size",
		// A report that is still "read" and lists no copies is the tool
		// asserting the repository is empty, not the tool declining to say.
		// integrity.no-copies and freshness.no-usable-copy are definite
		// findings off a definite fact, which is why this belongs here and not
		// with the mutations that withhold.
		"drop a copy",
		"archive nothing for three weeks",
		"error the repository beside its copies",
		"fail the read-back",
		"date the backup's reading in the future",
	} {
		found := false
		for i := range mutations {
			if mutations[i].name == name {
				mutations[i].adverse, found = true, true
			}
		}
		if !found {
			panic("readinessMutations: no mutation named " + name)
		}
	}
	// The switchover half, as one premise. Every rule of it fires on a group
	// that has nothing recorded, so a fixture with a clean switch and a clean
	// plan is a different question rather than more evidence about the same
	// one -- which is what premise means here. The absolute rule still binds
	// it: no pair ever reads ready.
	//
	// Monotonicity over the switchover's own evidence is held separately, by
	// TestTakingAPieceOffASwitchNeverImprovesAVerdict, for the same reason the
	// restore-test rules are: these mutations take a piece off a record the
	// healthy fixture does not have, so inside this harness they would be
	// adding evidence and taking it away in one move. The first version of
	// them did exactly that, and this property test caught it.
	addPremise("record a clean switchover and a clean plan", func(in *ReadinessInput) {
		in.FailoverPath = &FailoverPathReading{TakenAt: in.Now, Runnable: true, Gaps: []FailoverGap{}}
		in.FailoverDrills = []FailoverDrillRecord{standingFailoverDrill(in.Now.Add(-30 * 24 * time.Hour))}
	})
	// Where two mutations write one field, they are alternatives rather than
	// things that can both be true, so the pairwise property skips the pair.
	for key, names := range map[string][]string{
		"copy result":      {"write a result word nobody reads", "fail the copy"},
		"copy finish time": {"undate the copy", "age the copy past the objective"},
		"copy verification": {"blank a verification", "age the verification past a year",
			"take the date off the verification", "fail the read-back"},
		"backup reading": {"date the backup's reading in the future", "make the source unreadable"},
		"copy error":     {"record an error against the copy", "record an error against the newest copy only"},
		"copy location":  {"blank a location", "move the copy to the member's own site"},
	} {
		for _, name := range names {
			found := false
			for i := range mutations {
				if mutations[i].name == name {
					mutations[i].touches, found = key, true
				}
			}
			if !found {
				panic("readinessMutations: no mutation named " + name)
			}
		}
	}
	return mutations
}

// Taking evidence away never improves an answer. This is the property the
// whole engine exists to have: if it can be broken, some arrangement of
// missing evidence reads better than the truth, and a false "ready" is the
// worst thing this product can do.
func TestReadinessTakingEvidenceAwayNeverImprovesAVerdict(t *testing.T) {
	// Pairwise, not against the healthy fixture.
	//
	// Anchoring this at healthyReadiness() made it vacuous: that fixture raises
	// nothing but the fencing rule, so eleven of its fourteen items sit at
	// "ready" and the other three are the fence, a constant. "Improved" is
	// unrepresentable at the maximum. The only assertion that could still fire
	// was "lost its item altogether", and the non-monotonicity this engine
	// actually had lived in the interior -- an unreadable replica position
	// softening data damage from not-recoverable to unknown, which is two
	// mutations deep and invisible from the top.
	//
	// So each mutation is applied on top of each other mutation, and the pair
	// is compared against the first alone. Less evidence, never a better
	// answer, from wherever you start.
	mutations := readinessMutations()
	for _, first := range mutations {
		base := EvaluateReadiness(first.input)
		for _, second := range mutations {
			if second.name == "nothing changed" || second.premise {
				continue
			}
			if first.touches != "" && first.touches == second.touches {
				continue
			}
			in, buildable := composeReadiness(first, second)
			if !buildable {
				// The pair cannot be built -- the second mutation needs
				// something the first removed. Not a counterexample.
				continue
			}
			name := first.name + ", then " + second.name
			after := EvaluateReadiness(in)
			// The absolute rule binds every pair, comparable or not.
			if after.Verdict == ReadinessReady {
				t.Fatalf("%s reads ready", name)
			}
			for _, event := range after.Events {
				for _, item := range event.Items {
					if item.Verdict == ReadinessReady && item.Item == ItemRestoreTest {
						t.Fatalf("%s reads ready for %s/%s", name, event.Event, item.Item)
					}
				}
			}
			// Recording a bad fact is new information and is allowed to resolve
			// an open question into a definite one. Only removals are held to
			// the comparison.
			if second.adverse {
				continue
			}
			if improved(base.Verdict, after.Verdict) {
				t.Fatalf("%s improved the group from %s to %s", name, base.Verdict, after.Verdict)
			}
			for _, event := range RecoveryEvents {
				before := readinessEventOf(t, base, event)
				now := readinessEventOf(t, after, event)
				if improved(before.Verdict, now.Verdict) {
					t.Fatalf("%s improved %s from %s to %s",
						name, event, before.Verdict, now.Verdict)
				}
				for _, item := range before.Items {
					found, ok := now.Item(item.Item)
					if !ok {
						t.Fatalf("%s: %s lost its %s item altogether", name, event, item.Item)
					}
					if improved(item.Verdict, found.Verdict) {
						t.Fatalf("%s improved %s/%s from %s to %s",
							name, event, item.Item, item.Verdict, found.Verdict)
					}
				}
			}
		}
	}
}

// improved is a verdict getting better on strictly less evidence, which is the
// thing that must never happen.
//
// It permits exactly one move, and only in one direction: into "unknown". An
// answer becoming unknown on less evidence is the engine declining to claim a
// gap it can no longer see -- a source read and empty says there is no copy,
// the same source unreadable says nothing at all, and calling the second an
// improvement would force it to keep asserting the first. "unknown" ranks worse
// than needs-work on purpose, since a bank can act on one and not the other, so
// that move shows up as a rank increase while describing a site nobody can
// vouch for.
//
// The other direction is a fault and is checked: unknown becoming an answer on
// less evidence means something inferred from absence. Taking evidence away
// cannot make this product more certain. (unknown becoming not-recoverable is
// not that -- it is a rank decrease, the engine learning something definite and
// worse -- so it is not caught here and should not be.)
//
// What remains outside this is the class where evidence that was never germane
// goes missing and softens the answer anyway, which lands inside the permitted
// move. TestReadinessReplicaEvidenceNeverChangesTheDataDamageAnswer holds that
// one directly rather than this pretending to.
func improved(before, after ReadinessVerdict) bool {
	if after.Rank() <= before.Rank() {
		return false
	}
	return after != ReadinessUnknown
}

// Data damage is judged on copies alone. A replica holds the current state of
// the data, and the current state of the data is what the damage is, so no
// figure about a standby may move that answer in either direction -- which is
// the general form of the fault where an unreadable standby position softened
// a group with no usable ledger backup from not-recoverable to unknown.
func TestReadinessReplicaEvidenceNeverChangesTheDataDamageAnswer(t *testing.T) {
	baseline := readinessEventOf(t, EvaluateReadiness(healthyReadiness()), EventDataDamage)
	for _, mutation := range readinessMutations() {
		if !mutation.replicaOnly {
			continue
		}
		for _, other := range readinessMutations() {
			if other.replicaOnly || other.premise {
				continue
			}
			with, ok := composeReadiness(other, mutation)
			if !ok {
				continue
			}
			without, ok := composeReadiness(other, readinessMutation{
				name: "nothing changed", change: func(*ReadinessInput) {},
			})
			if !ok {
				continue
			}
			name := other.name + ", then " + mutation.name
			got := readinessEventOf(t, EvaluateReadiness(with), EventDataDamage)
			want := readinessEventOf(t, EvaluateReadiness(without), EventDataDamage)
			if got.Verdict != want.Verdict {
				t.Fatalf("%s moved the data damage answer from %s to %s on replica evidence alone",
					name, want.Verdict, got.Verdict)
			}
		}
	}
	if baseline.Verdict == "" {
		t.Fatal("the healthy group has no data damage answer to compare against")
	}
}

// composeReadiness applies two mutations in order to one healthy input. It
// reports false where building the pair panics, which happens when the second
// mutation reaches for evidence the first took away -- that is a test fixture
// that cannot exist, not a property violation. A panic inside
// EvaluateReadiness is never swallowed here: this recovers only around the
// construction.
func composeReadiness(first, second readinessMutation) (in ReadinessInput, buildable bool) {
	defer func() {
		if recover() != nil {
			buildable = false
		}
	}()
	in = healthyReadiness()
	first.change(&in)
	second.change(&in)
	return in, true
}

// The answer is the same every time it is asked of the same evidence. The
// store writes a change row when the signature moves, so an answer that
// shuffled would read as a group whose readiness changed every minute.
func TestReadinessTheSameEvidenceIsJudgedTheSameWayTwice(t *testing.T) {
	for _, mutation := range readinessMutations() {
		first := readinessCodes(EvaluateReadiness(mutation.input))
		for attempt := 0; attempt < 3; attempt++ {
			if again := readinessCodes(EvaluateReadiness(mutation.input)); strings.Join(again, "\n") != strings.Join(first, "\n") {
				t.Fatalf("%s was judged differently on attempt %d:\n%s\n---\n%s",
					mutation.name, attempt+2, strings.Join(first, "\n"), strings.Join(again, "\n"))
			}
		}
	}
}

// Every event is judged, over its own items, in the order the console shows
// them. A group whose answer is missing an event would read as an event
// nothing is wrong with.
func TestReadinessEveryEventIsJudgedOverItsOwnItems(t *testing.T) {
	result := EvaluateReadiness(healthyReadiness())
	if len(result.Events) != len(RecoveryEvents) {
		t.Fatalf("the answer carries %v, want every recovery event", readinessEventNames(result))
	}
	for index, event := range RecoveryEvents {
		if result.Events[index].Event != event {
			t.Fatalf("event %d is %s, want %s", index, result.Events[index].Event, event)
		}
		items := EventItems[event]
		if len(result.Events[index].Items) != len(items) {
			t.Fatalf("%s is judged on %d items, want %d", event, len(result.Events[index].Items), len(items))
		}
		for position, item := range items {
			if result.Events[index].Items[position].Item != item {
				t.Fatalf("%s item %d is %s, want %s", event, position,
					result.Events[index].Items[position].Item, item)
			}
		}
	}
	if result.GroupID != readyGroupID || result.GroupName != "Core banking" {
		t.Fatalf("the answer is about %q/%q, want the group it judged", result.GroupID, result.GroupName)
	}
	if !result.EvaluatedAt.Equal(readinessNow()) {
		t.Fatalf("the answer is dated %s, want the clock it was given", result.EvaluatedAt)
	}
	// The evaluator leaves since and the signature to the store.
	if !result.Since.IsZero() || result.Signature != "" {
		t.Fatal("the evaluator filled in a field the store owns")
	}
}

// A group with no members at all is not a group with nothing wrong with it.
func TestReadinessAGroupWithNoMembersIsStillFenced(t *testing.T) {
	in := healthyReadiness()
	in.Members = nil

	result := EvaluateReadiness(in)
	if result.Verdict == ReadinessReady {
		t.Fatal("a group with no members reads ready")
	}
	if !readinessHas(result, EventServerFailure, "restore-test.not-recorded") {
		t.Fatal("the fence does not apply to a group with no members")
	}
}

// ---------------------------------------------------------------------------
// Probes written from an independent audit's measured repros. Each names the
// verdict it got and the verdict it wanted.
// ---------------------------------------------------------------------------

// A replica can never be a recovery point for data damage, so an unreadable
// replica position is not a reason to soften the data-damage answer. Removing
// the standby's position must not improve the verdict.
func TestReadinessAnUnreadableReplicaPositionDoesNotSoftenDataDamage(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].Result = "failed"
	backup.Report.Databases[0].Cluster.Standby.PendingReplayBytes = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if got := readinessEventOf(t, result, EventDataDamage).Verdict; got != ReadinessNotRecoverable {
		t.Fatalf("data damage reads %q, want not-recoverable: the only copy of the ledger failed and no replica could answer this question anyway\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
	if !readinessHas(result, EventDataDamage, "freshness.no-usable-copy") {
		t.Fatal("a group with no usable copy of its data was not told so")
	}
	// And it is the same answer with the position present, which is what makes
	// the absent one a monotonicity violation rather than a judgement call.
	withPosition := healthyReadiness()
	report := readyBackupReport(withPosition.Now)
	report.Report.Backups[0].Copies[0].Result = "failed"
	report.Report.Databases[0].Cluster.Standby.PendingReplayBytes = bytesOf(0)
	withPosition.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if got := readinessEventOf(t, EvaluateReadiness(withPosition), EventDataDamage).Verdict; got != ReadinessNotRecoverable {
		t.Fatalf("the control case reads %q, want not-recoverable", got)
	}
}

// A source declared on another node places nothing until it is read and yields
// something. Where it was read and holds no copies, nothing covering this
// member is anywhere but the member's own server.
func TestReadinessASourceOnAnotherNodeThatHoldsNoCopiesPlacesNothing(t *testing.T) {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{
		{ID: "src-main", Kind: SourcePgBackRest, NodeID: readyBackup, Name: "main",
			Paths: []string{readyDataPath}, Database: "ledger", RetentionDays: 28},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{readyDataPath}},
	}
	primary := readyPrimaryReport(in.Now)
	primary.Report.Backups = []ProtectionBackup{{
		ProtectionObservation: ProtectionObservation{
			Name: "files", Source: "restic snapshots", ObservedAt: in.Now.Add(-time.Minute),
			State: ProtectionRead,
		},
		Tool: "restic", Repository: "local",
		Copies: []ProtectionCopy{{
			ID: "snap-1", Type: "snapshot", FinishedAt: timeOf(in.Now.Add(-20 * time.Minute)),
			SizeBytes: bytesOf(500 << 30), Result: "succeeded",
		}},
	}}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}
	backup := readyBackupReport(in.Now)
	backup.Report.Databases = nil
	backup.Report.Backups[0].Copies = nil
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if got := readinessItemOf(t, result, EventServerFailure, ItemLocation).Verdict; got == ReadinessReady {
		t.Fatalf("the location item reads %q off a repository on another node that holds no copies at all\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
	if !readinessHas(result, EventServerFailure, "location.off-server-unknown") {
		t.Fatal("nothing told the operator that every cover read is on the member's own server")
	}
}

// Where nothing records which site the member is at, nothing can say a copy is
// at another one. The missing fact must not produce a guess of "fine".
func TestReadinessACopyElsewhereProvesNothingWhenTheMembersSiteIsUnknown(t *testing.T) {
	in := healthyReadiness()
	in.Group.PrimarySiteID = ""
	in.Nodes[readyPrimary] = ReadinessNode{ID: readyPrimary, Name: "r1n10", ServicesReadable: true}

	result := EvaluateReadiness(in)
	if got := readinessItemOf(t, result, EventSiteDisaster, ItemLocation).Verdict; got == ReadinessReady {
		t.Fatalf("the location item reads %q when nothing says which site the member is at, so nothing can say the copy is at another one\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
	if !readinessHas(result, EventSiteDisaster, "location.member-site-unknown") {
		t.Fatal("nothing told the operator that the member's own site is unrecorded")
	}
}

// The agent's per-observation stamp bounds a copy's finish time, and a stamp
// from the future must not raise that bound past the reading of a wrong clock.
func TestReadinessAFutureDatedObservationDoesNotShieldAFutureDatedCopy(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].ObservedAt = in.Now.Add(10 * 24 * time.Hour)
	backup.Report.Backups[0].Copies[0].FinishedAt = timeOf(in.Now.Add(9 * 24 * time.Hour))
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if !readinessHas(result, EventDataDamage, "copy.future-dated") {
		t.Fatalf("a copy finishing nine days from now was accepted as the newest recovery point\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if got := readinessItemOf(t, result, EventDataDamage, ItemFreshness).Verdict; got == ReadinessReady {
		t.Fatalf("freshness reads %q off a recovery point in the future, which satisfies any objective by arithmetic", got)
	}
}

// Every other integrity judgement reads the copies the filter kept. A
// verification on a copy it threw out is not evidence the source restores.
func TestReadinessAVerificationOnAnUnusableCopyIsNotEvidence(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies = []ProtectionCopy{{
		ID: "20270105-110000F", Type: "full",
		FinishedAt: timeOf(in.Now.Add(7 * 24 * time.Hour)),
		SizeBytes:  bytesOf(800 << 30), Result: "succeeded",
		Covers:       ProtectionCovers{Paths: []string{readyDataPath}, Database: "ledger"},
		Location:     ProtectionLocation{Site: readyBusan, Medium: "nfs"},
		Verification: &ProtectionVerification{Result: "passed", At: timeOf(in.Now.Add(-25 * time.Minute))},
	}}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if got := readinessItemOf(t, result, EventDataDamage, ItemIntegrity).Verdict; got == ReadinessReady {
		t.Fatalf("integrity reads %q for a repository in which no copy is usable, off a verification on the copy that was thrown out\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
}

// An archive_command that hangs or writes nowhere increments neither counter,
// so the last archived time is the only evidence that archiving still runs.
func TestReadinessAnArchiverThatHasArchivedNothingInWeeksIsNotWorking(t *testing.T) {
	in := healthyReadiness()
	primary := readyPrimaryReport(in.Now)
	archive := &primary.Report.Databases[0].Cluster.Primary.Archive
	archive.Mode = "on"
	archive.ArchivedCount = 1024
	archive.FailedCount = 0
	archive.LastArchivedAt = timeOf(in.Now.Add(-21 * 24 * time.Hour))
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	if !readinessHas(result, EventDataDamage, "freshness.archive-stalled") {
		t.Fatalf("archiving that last succeeded three weeks ago raised nothing, so point-in-time recovery reads as working\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// A tool that answers with an error about the repository is reporting a problem
// whether or not it still manages to list copies.
func TestReadinessARepositoryErrorIsReportedEvenWhenCopiesAreListed(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].ToolError = "WAL segment 000000010000000000000042 is missing from the repository"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if !readinessHas(result, EventDataDamage, "evidence.source-errored") {
		t.Fatalf("a repository reporting a missing WAL segment raised nothing at all\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// A failed read-back is affirmative evidence of a bad copy. Silence and a
// failed restore are not the same news and must not share a sentence.
func TestReadinessAFailedReadBackIsNotTheSameNewsAsNoReadBack(t *testing.T) {
	in := healthyReadiness()
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].Verification = &ProtectionVerification{
		Result: "failed", At: timeOf(in.Now.Add(-25 * time.Minute)),
	}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}

	result := EvaluateReadiness(in)
	if readinessHas(result, EventDataDamage, "integrity.none-verified") {
		t.Fatal("a copy that was read back and failed was reported as one that was never read back")
	}
	finding := readinessFindingOf(t, result, EventDataDamage, "integrity.verification-failed")
	if finding.Verdict.Rank() >= ReadinessNeedsWork.Rank() {
		t.Fatalf("a failed read-back is %q, want worse than needs-work", finding.Verdict)
	}
}

// A pass obtained by having nothing to check is the thing this product must
// never do.
func TestReadinessCoverageWithNothingToCheckIsNotReady(t *testing.T) {
	bare := healthyReadiness()
	bare.Members = nil
	bare.Services = map[string]NodeService{}
	if got := readinessItemOf(t, EvaluateReadiness(bare), EventServerFailure, ItemCoverage).Verdict; got == ReadinessReady {
		t.Fatalf("coverage reads %q for a group with no members at all", got)
	}

	empty := healthyReadiness()
	empty.Services[ProtectionMemberKey(readyPrimary, readyService)] = NodeService{
		Name: readyService, Kind: ServiceUnit,
		StatefulCandidate: StatefulYes, StatefulReason: "postgres-data",
	}
	result := EvaluateReadiness(empty)
	if got := readinessItemOf(t, result, EventServerFailure, ItemCoverage).Verdict; got == ReadinessReady {
		t.Fatalf("coverage reads %q for a stateful member with no data path, no config path and no database\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
}

// The recovery point objective is a number this product is sold on, so it is
// compared exactly rather than in whole minutes.
func TestReadinessTheRecoveryPointIsComparedAgainstTheObjectiveExactly(t *testing.T) {
	in := healthyReadiness()
	in.Group.RPOMinutes = minutes(60)
	backup := readyBackupReport(in.Now)
	backup.Report.Backups[0].Copies[0].FinishedAt = timeOf(in.Now.Add(-(60*time.Minute + 59*time.Second)))
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: backup}
	standby := in.Evidence[readyBackup].Report
	standby.Report.Databases[0].Cluster.Standby.Upstream.Connected = false

	if !readinessHas(EvaluateReadiness(in), EventDataDamage, "freshness.over-rpo") {
		t.Fatal("a recovery point 60m59s old read as inside a 60 minute objective")
	}
}

// ---------------------------------------------------------------------------
// When a copy's recovery point actually is.
// ---------------------------------------------------------------------------

// fileBackupReadiness is the healthy group with the member's data covered by one
// file-copying repository at the other site, so the only thing under test is
// what the tool promises about the moment its copy would restore to.
func fileBackupReadiness(tool string, started, finished *time.Time) ReadinessInput {
	in := healthyReadiness()
	now := in.Now
	in.Group.Sources = []ProtectionSource{
		{ID: "src-main", Kind: SourceRestic, NodeID: readyBackup, Name: "main",
			Paths: []string{readyDataPath}, RetentionDays: 28},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{"/etc/postgresql"}},
	}
	report := readyBackupReport(now)
	// No standby here: the question is about a copy's own times, and a replica
	// would answer the freshness question before the copy got the chance.
	report.Report.Databases = nil
	backup := &report.Report.Backups[0]
	backup.Tool = tool
	backup.Copies[0].StartedAt, backup.Copies[0].FinishedAt = started, finished
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	return in
}

// A copy of files is a copy of the files as they were when it started. restic
// walks a tree while the tree changes and a result file is a script's own word,
// so data written after the copy began may not be in it, and the finish time is
// a recovery point that is newer than anything the copy can deliver.
func TestReadinessAFileCopysRecoveryPointIsWhenItStarted(t *testing.T) {
	now := readinessNow()
	started, finished := timeOf(now.Add(-90*time.Minute)), timeOf(now.Add(-30*time.Minute))

	for _, tool := range []string{"restic", "result-file"} {
		in := fileBackupReadiness(tool, started, finished)
		result := EvaluateReadiness(in)
		finding := readinessFindingOf(t, result, EventDataDamage, "freshness.over-rpo")
		if finding.Figures["ageMinutes"] != 90 {
			t.Fatalf("%s: the recovery point is %d minutes old, want the 90 minutes since the copy started\n%s",
				tool, finding.Figures["ageMinutes"], strings.Join(readinessCodes(result), "\n"))
		}
	}

	// pgBackRest is the exception, and the reason is the tool's own promise: a
	// backup carries the write-ahead log needed to make the cluster consistent
	// at its stop point, so a restore of it lands on the moment it finished.
	result := EvaluateReadiness(fileBackupReadiness("pgbackrest", started, finished))
	if readinessHas(result, EventDataDamage, "freshness.over-rpo") {
		t.Fatalf("a pgBackRest copy that finished 30 minutes ago read as past a 60 minute objective\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessHas(result, EventDataDamage, "freshness.point-approximate") {
		t.Fatal("a pgBackRest copy's recovery point was called approximate")
	}
}

// A copy that records only when it finished cannot be placed exactly, because
// the point it would restore to is earlier than that by however long it ran and
// nothing says how long that was. The point is still shown, and it is said to be
// approximate rather than quietly taken as exact.
func TestReadinessACopyWithOnlyAFinishTimeIsAnApproximatePoint(t *testing.T) {
	now := readinessNow()
	in := fileBackupReadiness("restic", nil, timeOf(now.Add(-30*time.Minute)))
	result := EvaluateReadiness(in)

	finding := readinessFindingOf(t, result, EventDataDamage, "freshness.point-approximate")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("an approximate recovery point reads %q, want unknown", finding.Verdict)
	}
	if got := readinessItemOf(t, result, EventDataDamage, ItemFreshness).Verdict; got != ReadinessUnknown {
		t.Fatalf("freshness reads %q for a point nobody can place exactly, want unknown\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}
	// Still shown: the finish time is the only reading there is, and a reader
	// needs the number even when it is a bound rather than a point.
	if !readinessHas(result, EventDataDamage, "freshness.point-approximate") {
		t.Fatal("nothing said the point was approximate")
	}
}

// A start time ahead of the reading that found it is a wrong clock, exactly as a
// finish time ahead of it is, and now that the start time is a recovery point it
// has to be caught by the same rule.
func TestReadinessACopyThatStartedAfterTheReadingThatFoundItIsNotEvidence(t *testing.T) {
	now := readinessNow()
	in := fileBackupReadiness("restic", timeOf(now.Add(10*24*time.Hour)), timeOf(now.Add(-30*time.Minute)))
	result := EvaluateReadiness(in)

	if !readinessHas(result, EventDataDamage, "copy.future-dated") {
		t.Fatalf("a copy that started ten days from now was read as evidence\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// ---------------------------------------------------------------------------
// How far behind a standby really is.
// ---------------------------------------------------------------------------

// replicaReadiness is the healthy group with the member's data covered by
// replication alone, so the standby's own position is what decides how far back
// a recovery would have to go. The copies are gone on purpose: a backup would
// answer the freshness question before the replica got the chance.
func replicaReadiness() ReadinessInput {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{
		{ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyBackup, Name: "ledger",
			Paths: []string{readyDataPath}},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{"/etc/postgresql"}},
	}
	backup := in.Evidence[readyBackup].Report
	backup.Report.Backups = nil
	return in
}

// standbyView is the standby's own report of itself, to be written in place.
func standbyView(in ReadinessInput) *ProtectionStandby {
	return in.Evidence[readyBackup].Report.Report.Databases[0].Cluster.Standby
}

// primaryView is the primary's report of that standby, to be written in place.
func primaryView(in ReadinessInput) *ProtectionReplica {
	return &in.Evidence[readyPrimary].Report.Report.Databases[0].Cluster.Primary.Standbys[0]
}

// observedAtOf dates one node's whole reading, report and observations together,
// because the two nodes report at different moments and the gap is evidence.
func observedAtOf(in ReadinessInput, nodeID string, at time.Time) {
	report := in.Evidence[nodeID].Report
	report.ObservedAt, report.Report.ObservedAt = at, at
	for index := range report.Report.Databases {
		report.Report.Databases[index].ObservedAt = at
	}
	for index := range report.Report.Backups {
		report.Report.Backups[index].ObservedAt = at
	}
}

// unreadablePrimary is a primary whose cluster could not be read: the standby is
// up and reporting, and the node that would say how far behind it is says
// nothing. It is the commonest shape of "the primary is down".
func unreadablePrimary(in ReadinessInput) {
	database := &in.Evidence[readyPrimary].Report.Report.Databases[0]
	database.State, database.Reason, database.Cluster = ProtectionUnreadable, "unreachable", nil
}

// A standby over a slow link replays everything it receives and receives almost
// nothing, so its own figures read exactly like a current standby's. Only the
// primary can see the distance, and a byte distance is not a time: nothing here
// turns one into the other, and the answer says so rather than guessing.
func TestReadinessAStandbyBehindOnASlowLinkIsNotCurrent(t *testing.T) {
	in := replicaReadiness()
	standby := standbyView(in)
	standby.PendingReplayBytes = bytesOf(0)
	standby.Upstream.LastMessageReceiptAt = timeOf(in.Now.Add(-5 * time.Second))
	view := primaryView(in)
	view.ReplayBehindBytes, view.ReplayLagMS = bytesOf(1<<30), nil

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.point-unknown")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("a standby a gigabyte behind reads %q, want unknown", finding.Verdict)
	}
	if finding.Figures["behindBytes"] != 1<<30 {
		t.Fatalf("the finding carries %v, want the byte distance the primary reported", finding.Figures)
	}
	if got := readinessItemOf(t, result, EventServerFailure, ItemFreshness).Verdict; got != ReadinessUnknown {
		t.Fatalf("freshness reads %q for a standby nothing places in time, want unknown\n%s",
			got, strings.Join(readinessCodes(result), "\n"))
	}

	// With the primary's own measurement of the delay in time, the standby is
	// placed and judged like any other recovery point.
	view.ReplayLagMS = millisOf(90 * 60 * 1000)
	timed := EvaluateReadiness(in)
	over := readinessFindingOf(t, timed, EventServerFailure, "freshness.over-rpo")
	if over.Figures["ageMinutes"] != 91 {
		t.Fatalf("the recovery point is %d minutes old, want 91: ninety minutes of lag measured a minute ago\n%s",
			over.Figures["ageMinutes"], strings.Join(readinessCodes(timed), "\n"))
	}
	if readinessHas(timed, EventServerFailure, "replica.point-unknown") {
		t.Fatal("a standby whose lag the primary measured was still reported as unplaced")
	}
}

// With no primary to ask, a standby that has applied everything it received and
// is still hearing from its primary is current, however long ago its last
// transaction was: an idle primary writes none. A standby with something still
// waiting to be replayed is not current, and nothing on the standby says how far
// behind in time that leaves it.
func TestReadinessAStandbyAloneIsJudgedOnWhatItCanActuallyShow(t *testing.T) {
	idle := replicaReadiness()
	unreadablePrimary(idle)
	standby := standbyView(idle)
	standby.PendingReplayBytes = bytesOf(0)
	standby.LastTransactionReplayAt = timeOf(idle.Now.Add(-40 * time.Minute))
	standby.Upstream.LastMessageReceiptAt = timeOf(idle.Now.Add(-5 * time.Second))

	result := EvaluateReadiness(idle)
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") ||
		readinessHas(result, EventServerFailure, "replica.point-unknown") {
		t.Fatalf("an idle, caught-up standby was not read as current\n%s", strings.Join(readinessCodes(result), "\n"))
	}

	busy := replicaReadiness()
	unreadablePrimary(busy)
	behind := standbyView(busy)
	behind.PendingReplayBytes = bytesOf(4 << 20)
	behind.Upstream.LastMessageReceiptAt = timeOf(busy.Now.Add(-5 * time.Second))

	waiting := EvaluateReadiness(busy)
	if !readinessHas(waiting, EventServerFailure, "replica.point-unknown") {
		t.Fatalf("a standby with four megabytes waiting to be replayed, and no primary to ask, was placed in time anyway\n%s",
			strings.Join(readinessCodes(waiting), "\n"))
	}

	// And a connected standby that says nothing about when it last heard from
	// its primary is not claimed to be current either.
	silent := replicaReadiness()
	unreadablePrimary(silent)
	quiet := standbyView(silent)
	quiet.PendingReplayBytes = bytesOf(0)
	quiet.Upstream.LastMessageReceiptAt = nil

	if !readinessHas(EvaluateReadiness(silent), EventServerFailure, "replica.point-unknown") {
		t.Fatal("a standby that never said when it last heard from its primary was read as current")
	}
}

// The two nodes report at different moments, and the gap is part of the answer.
// A lag measured three minutes ago places the recovery point three minutes ago,
// and a primary position read after the standby's own reading proves nothing:
// the standby may have caught up in between.
func TestReadinessTheTwoNodesReportAtDifferentMoments(t *testing.T) {
	apart := replicaReadiness()
	apart.Group.RPOMinutes = minutes(1)
	observedAtOf(apart, readyPrimary, apart.Now.Add(-3*time.Minute))
	observedAtOf(apart, readyBackup, apart.Now.Add(-1*time.Minute))
	view := primaryView(apart)
	view.ReplayBehindBytes, view.ReplayLagMS = bytesOf(0), millisOf(0)
	standby := standbyView(apart)
	standby.PendingReplayBytes = bytesOf(0)
	standby.Upstream.LastMessageReceiptAt = timeOf(apart.Now.Add(-1 * time.Minute))

	result := EvaluateReadiness(apart)
	over := readinessFindingOf(t, result, EventServerFailure, "freshness.over-rpo")
	if over.Figures["ageMinutes"] != 3 {
		t.Fatalf("the recovery point is %d minutes old, want the 3 minutes since the primary last reported\n%s",
			over.Figures["ageMinutes"], strings.Join(readinessCodes(result), "\n"))
	}

	// The primary read after the standby: its position being ahead says nothing
	// about the standby, which had two more minutes to catch up.
	later := replicaReadiness()
	observedAtOf(later, readyPrimary, later.Now.Add(-1*time.Minute))
	observedAtOf(later, readyBackup, later.Now.Add(-3*time.Minute))
	ahead := primaryView(later)
	ahead.ReplayBehindBytes, ahead.ReplayLagMS = nil, nil
	later.Evidence[readyPrimary].Report.Report.Databases[0].Cluster.Primary.CurrentLSN = "0/50000000"
	caught := standbyView(later)
	caught.ReceiveLSN, caught.ReplayLSN = "0/42000000", "0/42000000"
	caught.PendingReplayBytes = bytesOf(0)
	caught.Upstream.LastMessageReceiptAt = timeOf(later.Now.Add(-3 * time.Minute))

	if readinessHas(EvaluateReadiness(later), EventServerFailure, "replica.point-unknown") {
		t.Fatal("a primary position read after the standby's own reading was treated as a gap the standby still had")
	}

	// The same positions the other way round: the primary already held write-ahead
	// log the standby had not received as of the standby's own, later, reading.
	earlier := replicaReadiness()
	observedAtOf(earlier, readyPrimary, earlier.Now.Add(-3*time.Minute))
	observedAtOf(earlier, readyBackup, earlier.Now.Add(-1*time.Minute))
	gap := primaryView(earlier)
	gap.ReplayBehindBytes, gap.ReplayLagMS = nil, nil
	earlier.Evidence[readyPrimary].Report.Report.Databases[0].Cluster.Primary.CurrentLSN = "0/50000000"
	missing := standbyView(earlier)
	missing.ReceiveLSN, missing.ReplayLSN = "0/42000000", "0/42000000"
	missing.PendingReplayBytes = bytesOf(0)
	missing.Upstream.LastMessageReceiptAt = timeOf(earlier.Now.Add(-1 * time.Minute))

	behind := EvaluateReadiness(earlier)
	finding := readinessFindingOf(t, behind, EventServerFailure, "replica.point-unknown")
	if finding.Figures["behindBytes"] != 0xE000000 {
		t.Fatalf("the finding carries %v, want the distance between 0/50000000 and 0/42000000\n%s",
			finding.Figures, strings.Join(readinessCodes(behind), "\n"))
	}
}

// busyPairReadiness is the healthy group with its primary under write load: a
// little always in flight, the delay measured in milliseconds, and both nodes
// read twenty seconds ago. It is the shape of every real site, and it used to
// read as a group with no usable recovery point at all.
func busyPairReadiness(syncState string) ReadinessInput {
	in := healthyReadiness()
	observedAtOf(in, readyPrimary, in.Now.Add(-20*time.Second))
	observedAtOf(in, readyBackup, in.Now.Add(-20*time.Second))
	view := primaryView(in)
	view.State, view.SyncState = "streaming", syncState
	view.SentBehindBytes, view.WriteBehindBytes = bytesOf(12<<20), bytesOf(9<<20)
	view.FlushBehindBytes, view.ReplayBehindBytes = bytesOf(8<<20), bytesOf(8<<20)
	view.ReplayLagMS = millisOf(200)
	standby := standbyView(in)
	standby.PendingReplayBytes = bytesOf(1 << 20)
	standby.LastTransactionReplayAt = timeOf(in.Now.Add(-21 * time.Second))
	standby.Upstream.LastMessageReceiptAt = timeOf(in.Now.Add(-2 * time.Second))
	return in
}

// A busy primary nearly always has bytes in flight. The group's recovery point
// is now minus the real delay, and a recovery point of zero is the one figure
// that cannot be met by arithmetic: only synchronous replication promises it.
func TestReadinessABusyReplicaIsJudgedOnItsRealLag(t *testing.T) {
	for _, syncState := range []string{"async", "sync"} {
		for _, rpo := range []int{1, 60} {
			in := busyPairReadiness(syncState)
			in.Group.RPOMinutes = minutes(rpo)
			result := EvaluateReadiness(in)
			if readinessHas(result, EventServerFailure, "freshness.over-rpo") ||
				readinessHas(result, EventServerFailure, "replica.point-unknown") ||
				readinessHas(result, EventServerFailure, "freshness.no-usable-copy") {
				t.Fatalf("a healthy %s pair missed a %d minute recovery point\n%s",
					syncState, rpo, strings.Join(readinessCodes(result), "\n"))
			}
		}
	}

	// Zero means no loss at all, and an asynchronous standby cannot promise it
	// however small the delay happens to be right now.
	async := busyPairReadiness("async")
	async.Group.RPOMinutes = minutes(0)
	result := EvaluateReadiness(async)
	finding := readinessFindingOf(t, result, EventServerFailure, "freshness.rpo-zero-asynchronous")
	if finding.Verdict != ReadinessMissesTarget {
		t.Fatalf("an asynchronous standby against a zero recovery point reads %q, want misses-target", finding.Verdict)
	}
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("the zero rule and the arithmetic both fired, which tells an operator the same thing twice\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}

	// And synchronous replication does promise it.
	sync := busyPairReadiness("sync")
	sync.Group.RPOMinutes = minutes(0)
	synchronous := EvaluateReadiness(sync)
	for _, code := range []string{"freshness.rpo-zero-asynchronous", "freshness.over-rpo", "replica.point-unknown"} {
		if readinessHas(synchronous, EventServerFailure, code) {
			t.Fatalf("a synchronous standby against a zero recovery point raised %s\n%s",
				code, strings.Join(readinessCodes(synchronous), "\n"))
		}
	}
}

// readinessChangeKey is the part of an answer a person would call a change:
// every verdict and every finding, by code and subject. It is what
// store.ReadinessSignature hashes, and the store writes a change row -- and the
// alert layer sends a notification -- exactly when it moves.
func readinessChangeKey(result GroupReadiness) string {
	lines := []string{"group " + string(result.Verdict)}
	for _, event := range result.Events {
		lines = append(lines, fmt.Sprintf("%s %s", event.Event, event.Verdict))
		for _, item := range event.Items {
			lines = append(lines, fmt.Sprintf("%s %s %s", event.Event, item.Item, item.Verdict))
			for _, finding := range item.Findings {
				lines = append(lines, fmt.Sprintf("%s %s %s", event.Event, finding.Code, finding.Subject))
			}
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// Ten readings of a healthy busy pair, each one a little different from the
// last, are one verdict and one piece of news. A verdict that moved on normal
// traffic would send an alert every time, and an operator who is alerted for
// nothing stops reading the alerts.
func TestReadinessAHealthyBusyPairIsOneVerdictOverTenEvaluations(t *testing.T) {
	in := busyPairReadiness("async")
	var previous *GroupReadiness
	first := ""
	changes := 0
	for pass := 0; pass < 10; pass++ {
		reading := busyPairReadiness("async")
		reading.Now = in.Now.Add(time.Duration(pass) * time.Minute)
		// The agent reports every two minutes, so half these passes judge the
		// same reading again and half judge a new one, with the byte counts and
		// the delay moving the way a busy pair's do.
		round := reading.Now.Add(-time.Duration(pass%2) * time.Minute).Add(-20 * time.Second)
		observedAtOf(reading, readyPrimary, round)
		observedAtOf(reading, readyBackup, round)
		view := primaryView(reading)
		view.ReplayBehindBytes = bytesOf(int64(4<<20) + int64(pass)*(1<<20))
		view.ReplayLagMS = millisOf(120 + int64(pass)*37)
		standby := standbyView(reading)
		standby.PendingReplayBytes = bytesOf(int64(pass) * (256 << 10))
		standby.Upstream.LastMessageReceiptAt = timeOf(round.Add(18 * time.Second))
		reading.Previous = previous

		result := EvaluateReadiness(reading)
		key := readinessChangeKey(result)
		if pass == 0 {
			first = key
		} else if key != first {
			changes++
			t.Errorf("pass %d read differently:\n%s\n--- first ---\n%s", pass, key, first)
		}
		if result.Verdict != ReadinessUnknown {
			t.Fatalf("pass %d reads %q, want the undrilled group's unknown and nothing worse\n%s",
				pass, result.Verdict, strings.Join(readinessCodes(result), "\n"))
		}
		copied := result
		previous = &copied
	}
	if changes != 0 {
		t.Fatalf("a healthy busy pair was news %d times over ten readings, want once", changes+1)
	}
}

// Getting worse is never delayed, and getting better is not believed on the
// first reading that crosses back: a recovery point that has come back inside
// the objective by less than one agent round has not demonstrably moved.
func TestReadinessAPairThatGetsWorseIsReportedAtOnceAndWithdrawnOnlyOnceClear(t *testing.T) {
	lagging := func(previous *GroupReadiness, lag time.Duration) GroupReadiness {
		in := busyPairReadiness("async")
		in.Group.RPOMinutes = minutes(10)
		in.Previous = previous
		primaryView(in).ReplayLagMS = millisOf(lag.Milliseconds())
		return EvaluateReadiness(in)
	}

	healthy := lagging(nil, 200*time.Millisecond)
	if readinessHas(healthy, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("a pair 200ms behind missed a ten minute objective\n%s", strings.Join(readinessCodes(healthy), "\n"))
	}

	// Worse, and reported on the very next evaluation.
	worse := lagging(&healthy, 30*time.Minute)
	if !readinessHas(worse, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("a pair that fell half an hour behind was not reported at once\n%s",
			strings.Join(readinessCodes(worse), "\n"))
	}

	// Back inside the objective, but by less than one agent round: still
	// reported, because that much movement is what a reading jitters by.
	edge := lagging(&worse, 9*time.Minute)
	if !readinessHas(edge, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("a missed objective was withdrawn on a point nine minutes inside a ten minute objective\n%s",
			strings.Join(readinessCodes(edge), "\n"))
	}

	// Clear of it, and withdrawn.
	clear := lagging(&edge, 2*time.Minute)
	if readinessHas(clear, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("a pair two minutes behind a ten minute objective is still reported as missing it\n%s",
			strings.Join(readinessCodes(clear), "\n"))
	}
	// And the hold is not a latch: a group with no previous answer reads the
	// evidence in front of it.
	if readinessHas(lagging(nil, 9*time.Minute), EventServerFailure, "freshness.over-rpo") {
		t.Fatal("a point inside the objective was reported as missing it with nothing held over from before")
	}
}

// ---------------------------------------------------------------------------
// Whether a copy is still there after the event it is judged against.
// ---------------------------------------------------------------------------

// readinessCopy is one sound, verified pgBackRest copy of the member's data,
// finished at a given moment and kept at a given site.
func readinessCopy(id string, at time.Time, site string) ProtectionCopy {
	return ProtectionCopy{
		ID: id, Type: "full",
		StartedAt: timeOf(at.Add(-10 * time.Minute)), FinishedAt: timeOf(at),
		SizeBytes: bytesOf(800 << 30), Result: "succeeded",
		Covers:       ProtectionCovers{Paths: []string{readyDataPath}, Database: "ledger"},
		Location:     ProtectionLocation{Site: site, Medium: "nfs"},
		Verification: &ProtectionVerification{Result: "passed", At: timeOf(at.Add(5 * time.Minute))},
	}
}

// twoCopyReadiness is the group with one repository holding the copies given,
// oldest first, and no standby. It is the shape the engine used to get wrong:
// the newest copy anywhere read as the recovery point for every event, whatever
// the event itself would have done to that copy.
func twoCopyReadiness(copies ...ProtectionCopy) ReadinessInput {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{
		{ID: "src-main", Kind: SourcePgBackRest, NodeID: readyBackup, Name: "main",
			Paths: []string{readyDataPath}, Database: "ledger", RetentionDays: 28},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{"/etc/postgresql"}},
	}
	report := in.Evidence[readyBackup].Report
	report.Report.Databases = nil
	report.Report.Backups[0].Copies = copies
	return in
}

// nearCopyReadiness is the group with the member's data covered by one
// repository on the member's own node, holding one copy placed as the test says.
func nearCopyReadiness(copies ...ProtectionCopy) ReadinessInput {
	in := healthyReadiness()
	in.Group.Sources = []ProtectionSource{
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{readyDataPath, "/etc/postgresql"}},
	}
	delete(in.Nodes, readyBackup)
	delete(in.Evidence, readyBackup)
	report := in.Evidence[readyPrimary].Report
	report.Report.Backups[0].Copies = copies
	return in
}

// An hour-old copy at the site the disaster takes, beside a ten-day-old copy at
// the other site, used to read as a group well inside its objective for every
// event. A site disaster leaves the ten-day-old one, and that is what a bank
// would actually be recovering from.
func TestReadinessACopyTheDisasterTakesIsNoRecoveryPointForIt(t *testing.T) {
	now := readinessNow()
	in := twoCopyReadiness(
		readinessCopy("20261219-120000F", now.Add(-10*24*time.Hour), readyBusan),
		readinessCopy("20261229-113000F", now.Add(-30*time.Minute), readySeoul),
	)

	result := EvaluateReadiness(in)
	// Losing the server leaves both: the repository is read from the other node.
	if readinessHas(result, EventServerFailure, "freshness.over-rpo") {
		t.Fatalf("a copy read from another node was not counted against losing the server\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	// Losing the site leaves the ten-day-old one.
	over := readinessFindingOf(t, result, EventSiteDisaster, "freshness.over-rpo")
	if over.Figures["ageMinutes"] != 10*24*60 {
		t.Fatalf("the surviving recovery point is %d minutes old, want the ten days of the copy at the other site\n%s",
			over.Figures["ageMinutes"], strings.Join(readinessCodes(result), "\n"))
	}
	if got := readinessEventOf(t, result, EventSiteDisaster).Verdict; got.Rank() > ReadinessMissesTarget.Rank() {
		t.Fatalf("a site disaster reads %q on a group whose surviving copy is ten days old", got)
	}
}

// The same fault one event along: a recent copy in a repository on the member's
// own node, and the only copy read from anywhere else ten days old. Nobody can
// say a repository on that node is not on that node's own disk, so the recent
// copy is a question and the ten-day-old one is the answer.
func TestReadinessACopyOnTheMembersOwnNodeIsNoCertainRecoveryPointForLosingIt(t *testing.T) {
	now := readinessNow()
	in := twoCopyReadiness(readinessCopy("20261219-120000F", now.Add(-10*24*time.Hour), readyBusan))
	in.Group.Sources = append(in.Group.Sources, ProtectionSource{
		ID: "src-near", Kind: SourceRestic, NodeID: readyPrimary, Name: "near",
		Paths: []string{readyDataPath},
	})
	near := readinessCopy("20261229-113000F", now.Add(-30*time.Minute), "")
	near.Location = ProtectionLocation{}
	primary := in.Evidence[readyPrimary].Report
	nearBackup := primary.Report.Backups[0]
	nearBackup.Name, nearBackup.Tool = "near", "restic"
	nearBackup.Copies = []ProtectionCopy{near}
	primary.Report.Backups = append(primary.Report.Backups, nearBackup)

	result := EvaluateReadiness(in)
	over := readinessFindingOf(t, result, EventServerFailure, "freshness.over-rpo")
	if over.Figures["ageMinutes"] != 10*24*60 {
		t.Fatalf("the certain recovery point is %d minutes old, want the ten days of the copy on the other node\n%s",
			over.Figures["ageMinutes"], strings.Join(readinessCodes(result), "\n"))
	}
	// And the nearer copy is a stated question rather than a silent assumption
	// in either direction.
	question := readinessFindingOf(t, result, EventServerFailure, "freshness.survival-unknown")
	if question.Verdict != ReadinessUnknown {
		t.Fatalf("an unplaced copy reads %q, want unknown", question.Verdict)
	}
}

// A copy nobody has placed is not a copy that survives, and it is not a copy
// that is gone either. Reading it as gone would tell a bank with a good copy
// that it cannot be recovered at all.
func TestReadinessACopyNobodyHasPlacedIsNeitherSurvivingNorGone(t *testing.T) {
	now := readinessNow()
	unplaced := readinessCopy("20261229-113000F", now.Add(-30*time.Minute), "")
	unplaced.Location = ProtectionLocation{}
	result := EvaluateReadiness(nearCopyReadiness(unplaced))

	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if readinessHas(result, event, "freshness.no-usable-copy") {
			t.Fatalf("%s: a copy nobody has placed was read as no copy at all\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
		finding := readinessFindingOf(t, result, event, "freshness.survival-unknown")
		if finding.Verdict != ReadinessUnknown {
			t.Fatalf("%s: an unplaced copy reads %q, want unknown", event, finding.Verdict)
		}
		if got := readinessItemOf(t, result, event, ItemFreshness).Verdict; got != ReadinessUnknown {
			t.Fatalf("%s: freshness reads %q with nothing known to survive it, want unknown\n%s",
				event, got, strings.Join(readinessCodes(result), "\n"))
		}
	}
	// Data damage does not ask where a copy is kept: a copy on the same disk
	// still undoes a deletion.
	if readinessHas(result, EventDataDamage, "freshness.survival-unknown") {
		t.Fatal("where a copy is kept was asked of a deletion, which takes the data and not the hardware")
	}
}

// A verified copy at the site the disaster takes does not vouch for the
// unverified one at the other site. A rule that reads a whole repository at once
// hides exactly that, and it is the one copy a bank would actually reach for.
func TestReadinessAVerifiedCopyTheDisasterTakesDoesNotVouchForTheSurvivingOne(t *testing.T) {
	now := readinessNow()
	far := readinessCopy("20261229-111000F", now.Add(-50*time.Minute), readyBusan)
	far.Verification = nil
	in := twoCopyReadiness(far, readinessCopy("20261229-113000F", now.Add(-30*time.Minute), readySeoul))

	result := EvaluateReadiness(in)
	if readinessHas(result, EventServerFailure, "integrity.none-verified") {
		t.Fatalf("a repository holding a verified copy on another node was called unverified for losing the server\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	finding := readinessFindingOf(t, result, EventSiteDisaster, "integrity.none-verified")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("the only surviving copy being unread-back reads %q", finding.Verdict)
	}
}

// A member and its standby on one server go down together, and a member and its
// standby at one site go down together. Neither is a recovery point for the
// event that takes both.
func TestReadinessAStandbyBesideItsMemberIsNoRecoveryPointForLosingThem(t *testing.T) {
	in := healthyReadiness()
	now := in.Now
	in.Group.Sources = []ProtectionSource{
		{ID: "src-standby", Kind: SourcePostgreSQLReplication, NodeID: readyPrimary, Name: "ledger-dr",
			Paths: []string{readyDataPath}},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyPrimary, Name: "files",
			Paths: []string{"/etc/postgresql"}},
	}
	beside := readyBackupReport(now).Report.Databases[0]
	beside.Name = "ledger-dr"
	report := in.Evidence[readyPrimary].Report
	report.Report.Databases = append(report.Report.Databases, beside)
	delete(in.Nodes, readyBackup)
	delete(in.Evidence, readyBackup)

	result := EvaluateReadiness(in)
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if !readinessHas(result, event, "freshness.no-usable-copy") {
			t.Fatalf("%s: a standby on the member's own node and at its own site was counted as surviving it\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
	}
}

// Taking away a copy the event would have left behind never makes the answer
// better. It is the property test's rule on the one axis the property test
// cannot reach, because the healthy fixture holds one copy and this needs two.
func TestReadinessRemovingASurvivingCopyNeverImprovesAVerdict(t *testing.T) {
	now := readinessNow()
	near := readinessCopy("20261229-113000F", now.Add(-30*time.Minute), readySeoul)
	far := readinessCopy("20261229-111000F", now.Add(-50*time.Minute), readyBusan)

	before := EvaluateReadiness(twoCopyReadiness(far, near))
	after := EvaluateReadiness(twoCopyReadiness(near))
	if improved(before.Verdict, after.Verdict) {
		t.Fatalf("dropping the copy at the other site improved the group from %s to %s",
			before.Verdict, after.Verdict)
	}
	for _, event := range RecoveryEvents {
		was := readinessEventOf(t, before, event)
		now := readinessEventOf(t, after, event)
		if improved(was.Verdict, now.Verdict) {
			t.Fatalf("dropping the copy at the other site improved %s from %s to %s",
				event, was.Verdict, now.Verdict)
		}
		for _, item := range was.Items {
			found, ok := now.Item(item.Item)
			if !ok {
				t.Fatalf("%s lost its %s item", event, item.Item)
			}
			if improved(item.Verdict, found.Verdict) {
				t.Fatalf("dropping the copy at the other site improved %s/%s from %s to %s",
					event, item.Item, item.Verdict, found.Verdict)
			}
		}
	}
}
