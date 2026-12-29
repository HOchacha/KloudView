package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// These are the readiness engine's answers for MySQL and MariaDB.
//
// The engine is the same engine. What these prove is that the readings a MySQL
// probe produces travel through the rules a PostgreSQL probe's readings
// travel through, that the places where the two engines genuinely differ are
// read in each engine's own terms, and above all that nothing here reports a
// MySQL group as better protected than its evidence shows.
//
// The identifiers below are a MySQL server UUID and the server UUID its
// replica reports as its own. They are deliberately different, because they
// always are: a MySQL replica is its own server and carries its own UUID. The
// first test in this file exists because reading that difference the way
// PostgreSQL's system identifier is read would report every healthy MySQL
// replica in the world as a copy of a different cluster.
const (
	mysqlSourceUUID  = "68531c40-0385-11f2-8191-1e007601152e"
	mysqlReplicaUUID = "6eb70b4f-0385-11f2-a914-1e007601152e"
	mysqlDataPath    = "/var/lib/mysql"
)

// mysqlReadiness is a healthy MySQL group: a source with the binary log on and
// durable commits, a replica following it and caught up, and a backup beside
// them so the group is not replica-only.
func mysqlReadiness() ReadinessInput {
	in := healthyReadiness()
	now := in.Now
	in.Group.Sources = []ProtectionSource{
		{ID: "src-main", Kind: SourceXtraBackup, NodeID: readyBackup, Name: "main",
			Paths: []string{mysqlDataPath}, Database: "ledger", RetentionDays: 28},
		{ID: "src-files", Kind: SourceRestic, NodeID: readyBackup, Name: "files",
			Paths: []string{readyConfigPath}},
		{ID: "src-replica", Kind: SourceMySQLReplication, NodeID: readyBackup, Name: "ledger",
			Paths: []string{mysqlDataPath}},
	}
	in.Services[ProtectionMemberKey(readyPrimary, readyService)] = NodeService{
		Name: readyService, Kind: ServiceUnit,
		StatefulCandidate: StatefulYes, StatefulReason: "mysql-data",
		Database:    "mysqld",
		DataPaths:   []ServicePath{{Path: mysqlDataPath, Signal: "mysql-data"}},
		ConfigPaths: []ServicePath{{Path: readyConfigPath, Signal: "unit-config"}},
	}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{
		Status: "ok", Online: true, Report: mysqlPrimaryReport(now),
	}
	in.Evidence[readyBackup] = ReadinessNodeEvidence{
		Status: "ok", Online: true, Report: mysqlReplicaReport(now),
	}
	return in
}

// mysqlPrimaryReport is the source's own evidence.
func mysqlPrimaryReport(now time.Time) *StoredProtectionReport {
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
					Name: "ledger", Source: "/var/run/mysqld/mysqld.sock",
					ObservedAt: observed, State: ProtectionRead,
				},
				Engine: ProtectionEngineMySQL,
				Cluster: &ProtectionCluster{
					Role: ProtectionRolePrimary, SystemIdentifier: mysqlSourceUUID,
					Version: "8.4.13", ServerVersionNum: 80413,
					Distribution: "MySQL Community Server - GPL", DataDirectory: mysqlDataPath,
					ReadOnly: boolOf(false), SuperReadOnly: boolOf(false),
					Primary: &ProtectionPrimary{
						Standbys: []ProtectionReplica{{
							ApplicationName: "127.0.0.1:3307", Identifier: mysqlReplicaUUID,
							ClientAddress: "127.0.0.1",
						}},
						BinaryLog: &ProtectionBinaryLog{
							Enabled: true, Format: "ROW", RowImage: "FULL",
							ExpireSeconds: 2592000, Expires: true,
							Files: 12, CurrentFile: "binlog.000012",
							CurrentPosition:           bytesOf(84213),
							SyncBinlog:                bytesOf(1),
							InnodbFlushLogAtTrxCommit: bytesOf(1),
						},
						GTID: &ProtectionGTID{
							Known: true, Mode: "ON",
							Set:          mysqlSourceUUID + ":1-4096",
							Transactions: bytesOf(4096),
						},
					},
				},
			}},
		},
	}
}

// mysqlReplicaReport is the replica's own evidence: connected, applying, and
// holding everything its source has.
func mysqlReplicaReport(now time.Time) *StoredProtectionReport {
	observed := now.Add(-1 * time.Minute)
	return &StoredProtectionReport{
		NodeID: readyBackup, AgentID: "agent-r1n20",
		ObservedAt: observed, ReceivedAt: observed.Add(2 * time.Second),
		Report: ProtectionReport{
			Schema: 1, ObservedAt: observed,
			Declaration: ProtectionDeclaration{
				Path: "/etc/kloudview/protection.json", State: "read",
				Digest: "0123456789abcdef", Sources: 2,
			},
			Databases: []ProtectionDatabase{{
				ProtectionObservation: ProtectionObservation{
					Name: "ledger", Source: "/var/run/mysqld/mysqld.sock",
					ObservedAt: observed, State: ProtectionRead,
				},
				Engine: ProtectionEngineMySQL,
				Cluster: &ProtectionCluster{
					// Its own UUID, which is not its source's and never is.
					Role: ProtectionRoleStandby, SystemIdentifier: mysqlReplicaUUID,
					Version: "8.4.13", ServerVersionNum: 80413,
					Distribution: "MySQL Community Server - GPL", DataDirectory: mysqlDataPath,
					ReadOnly: boolOf(true), SuperReadOnly: boolOf(true),
					Standby: &ProtectionStandby{
						PendingReplayBytes: bytesOf(0),
						Upstream: ProtectionUpstream{
							Configured: true, Connected: true, Status: "Yes",
							SenderHost: "192.0.2.10", SenderPort: 3306,
							LastMessageReceiptAt: timeOf(now.Add(-20 * time.Second)),
							LatestEndAt:          timeOf(now.Add(-20 * time.Second)),
						},
						Applier: &ProtectionApplier{
							SourceIdentifier: mysqlSourceUUID,
							IOThread:         "Yes", SQLThread: "Yes",
							ReadFile: "binlog.000012", ReadPosition: bytesOf(84213),
							AppliedFile: "binlog.000012", AppliedPosition: bytesOf(84213),
							Received: &ProtectionGTID{
								Known: true, Set: mysqlSourceUUID + ":1-4096",
								Transactions: bytesOf(4096),
							},
							Applied: &ProtectionGTID{
								Known: true, Mode: "ON", Set: mysqlSourceUUID + ":1-4096",
								Transactions: bytesOf(4096),
							},
							PendingTransactions: bytesOf(0),
							SecondsBehind:       bytesOf(0),
							AutoPosition:        true,
						},
					},
				},
			}},
			Backups: []ProtectionBackup{{
				ProtectionObservation: ProtectionObservation{
					Name: "main", Source: "/srv/backup/mysql",
					ObservedAt: observed, State: ProtectionRead,
				},
				Tool: "xtrabackup", Repository: "/srv/backup/mysql",
				Copies: []ProtectionCopy{{
					ID: "2026-12-29_11-00-00", Type: "full",
					StartedAt:  timeOf(now.Add(-35 * time.Minute)),
					FinishedAt: timeOf(now.Add(-20 * time.Minute)),
					SizeBytes:  bytesOf(8 << 30), Result: "succeeded",
					Covers:       ProtectionCovers{Paths: []string{mysqlDataPath}, Database: "ledger"},
					Location:     ProtectionLocation{Site: readyBusan, Medium: "disk"},
					Verification: &ProtectionVerification{Result: "passed", At: timeOf(now.Add(-15 * time.Minute))},
				}},
			}, {
				ProtectionObservation: ProtectionObservation{
					Name: "files", Source: "/etc/restic/repo",
					ObservedAt: observed, State: ProtectionRead,
				},
				Tool: "restic", Repository: "the declared repository",
				Copies: []ProtectionCopy{{
					ID: "snap-91c2de", Type: "full",
					StartedAt:  timeOf(now.Add(-40 * time.Minute)),
					FinishedAt: timeOf(now.Add(-25 * time.Minute)),
					SizeBytes:  bytesOf(4 << 20), Result: "succeeded",
					Covers:       ProtectionCovers{Paths: []string{readyConfigPath}},
					Location:     ProtectionLocation{Site: readyBusan, Medium: "object-store"},
					Verification: &ProtectionVerification{Result: "passed", At: timeOf(now.Add(-20 * time.Minute))},
				}},
			}},
		},
	}
}

func boolOf(value bool) *bool { return &value }

// The regression this whole file was written around. A MySQL replica's own
// server UUID is not its source's and never can be: each server generates its
// own. Reading it the way a PostgreSQL standby's system identifier is read --
// where a physical copy carries its primary's -- would report every healthy
// MySQL replica as a copy of a different cluster, which is a not-recoverable
// verdict on a group that is fine.
func TestReadinessAHealthyMySQLReplicaIsNotACopyOfADifferentCluster(t *testing.T) {
	result := EvaluateReadiness(mysqlReadiness())
	for _, event := range RecoveryEvents {
		if readinessHas(result, event, "replica.identity-mismatch") {
			t.Fatalf("%s: a healthy MySQL replica reads as a copy of another cluster:\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
	}
	// And the replica is read as a real recovery point for the two questions a
	// replica answers, not merely as not-mismatched.
	for _, event := range []RecoveryEvent{EventServerFailure, EventSiteDisaster} {
		if readinessHas(result, event, "replica.point-unknown") {
			t.Fatalf("%s: a caught-up MySQL replica with a heartbeat places nothing:\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
		if readinessEventOf(t, result, event).Verdict == ReadinessNotRecoverable {
			t.Fatalf("%s is not-recoverable for a healthy MySQL pair:\n%s",
				event, strings.Join(readinessCodes(result), "\n"))
		}
	}
}

// A replica following a server that is not the one this group protects is a
// copy of something else, and no amount of lag would show it. On MySQL that is
// read from what the replica says it follows, not from what it calls itself.
func TestReadinessAMySQLReplicaFollowingAnotherServerIsACopyOfAnotherCluster(t *testing.T) {
	in := mysqlReadiness()
	report := mysqlReplicaReport(in.Now)
	report.Report.Databases[0].Cluster.Standby.Applier.SourceIdentifier =
		"11111111-2222-3333-4444-555555555555"
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.identity-mismatch")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a replica of another cluster is %q, want not-recoverable", finding.Verdict)
	}
}

// The binary log is what makes a point between copies reachable on these
// engines. Off, a deletion costs everything written since the newest copy.
func TestReadinessTheBinaryLogOffLeavesNoPointInTimeToGoBackTo(t *testing.T) {
	in := mysqlReadiness()
	report := mysqlPrimaryReport(in.Now)
	report.Report.Databases[0].Cluster.Primary.BinaryLog.Enabled = false
	report.Report.Databases[0].Cluster.Primary.BinaryLog.Files = 0
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventDataDamage, "freshness.binary-log-off")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("the binary log off is %q, want needs-work", finding.Verdict)
	}
	// It is the binary log's own rule and not PostgreSQL's, so nothing tells a
	// MySQL operator to turn archive_mode on.
	if readinessHas(result, EventDataDamage, "freshness.archive-off") {
		t.Fatal("a MySQL server was told to turn PostgreSQL's WAL archiving on")
	}
}

// A server that has not been read for its binary log is not a server with the
// log off. Reporting the second for the first would be the one mistake here
// that matters: it would report a protected server as unprotected, and the
// same silence read the other way would report an unprotected one as fine.
func TestReadinessABinaryLogNobodyReadIsNotABinaryLogThatIsOff(t *testing.T) {
	in := mysqlReadiness()
	report := mysqlPrimaryReport(in.Now)
	report.Report.Databases[0].Cluster.Primary.BinaryLog = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	if readinessHas(result, EventDataDamage, "freshness.binary-log-off") {
		t.Fatal("a binary log nobody read was reported as a binary log that is off")
	}
	if !readinessHas(result, EventDataDamage, "freshness.no-point-in-time") {
		t.Fatalf("a binary log nobody read left no finding at all:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
}

// What the server promises about a commit it has already acknowledged. MariaDB
// ships sync_binlog=0, so this is the default rather than a choice anybody
// made, and under it losing the host loses commits the application was told
// had succeeded.
func TestReadinessAServerThatAcknowledgesCommitsItHasNotWrittenNeedsWork(t *testing.T) {
	in := mysqlReadiness()
	report := mysqlPrimaryReport(in.Now)
	report.Report.Databases[0].Engine = ProtectionEngineMariaDB
	report.Report.Databases[0].Cluster.Primary.BinaryLog.SyncBinlog = bytesOf(0)
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "freshness.commit-not-durable")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a server that acknowledges unwritten commits is %q, want needs-work", finding.Verdict)
	}
	if finding.Figures["syncBinlog"] != 0 || finding.Figures["innodbFlushLogAtTrxCommit"] != 1 {
		t.Fatalf("the finding names %v, want the two settings as they were read", finding.Figures)
	}
	// Both settings unread is not both settings relaxed.
	report.Report.Databases[0].Cluster.Primary.BinaryLog.SyncBinlog = nil
	report.Report.Databases[0].Cluster.Primary.BinaryLog.InnodbFlushLogAtTrxCommit = nil
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(in), EventServerFailure, "freshness.commit-not-durable") {
		t.Fatal("durability settings nobody read were reported as relaxed")
	}
}

// Semi-synchronous replication is the only arrangement on these engines that
// could promise no data loss, and a source falls back to asynchronous
// replication on its own when the timeout elapses. It goes on accepting
// commits, it keeps reporting semi-synchronous replication as enabled, and
// nothing tells the application. This is the finding that catches that.
func TestReadinessSemiSynchronousReplicationThatHasFallenBackIsReported(t *testing.T) {
	in := mysqlReadiness()
	report := mysqlPrimaryReport(in.Now)
	report.Report.Databases[0].Cluster.Primary.SemiSync = &ProtectionSemiSync{
		Enabled: true, Status: false, WaitPoint: "AFTER_SYNC",
		TimeoutMS: bytesOf(10000), WaitNoReplica: boolOf(false), Clients: bytesOf(0),
	}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.semisync-fallen-back")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a fallen-back guarantee is %q, want needs-work", finding.Verdict)
	}
	// Enabled and in force raises nothing.
	report.Report.Databases[0].Cluster.Primary.SemiSync.Status = true
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	if readinessHas(EvaluateReadiness(in), EventServerFailure, "replica.semisync-fallen-back") {
		t.Fatal("semi-synchronous replication that is being kept was reported as fallen back")
	}
}

// An objective of zero is the one figure no arithmetic can meet, and
// semi-synchronous replication is the only thing on these engines that can.
// It takes both ends saying so: a source waiting for acknowledgements is not
// waiting for every replica, and the replica's own status is what says it is
// one of them.
func TestReadinessOnlyBothEndsTogetherPromiseNoLossOnMySQL(t *testing.T) {
	for _, one := range []struct {
		name       string
		sourceOn   bool
		replicaOn  *bool
		wantZeroOK bool
	}{
		{"both ends say so", true, boolOf(true), true},
		{"the source waits and this replica does not answer", true, boolOf(false), false},
		{"the source waits and nothing says of this replica", true, nil, false},
		{"the source does not wait", false, boolOf(true), false},
	} {
		t.Run(one.name, func(t *testing.T) {
			in := mysqlReadiness()
			in.Group.RPOMinutes = minutes(0)
			primary := mysqlPrimaryReport(in.Now)
			primary.Report.Databases[0].Cluster.Primary.SemiSync = &ProtectionSemiSync{
				Enabled: one.sourceOn, Status: one.sourceOn, WaitPoint: "AFTER_SYNC",
				TimeoutMS: bytesOf(10000), WaitNoReplica: boolOf(true), Clients: bytesOf(1),
			}
			replica := mysqlReplicaReport(in.Now)
			replica.Report.Databases[0].Cluster.Standby.Applier.SemiSync = one.replicaOn
			in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}
			in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: replica}

			result := EvaluateReadiness(in)
			missed := readinessHas(result, EventServerFailure, "freshness.over-rpo") ||
				readinessHas(result, EventServerFailure, "freshness.rpo-zero-asynchronous")
			if one.wantZeroOK && missed {
				t.Fatalf("a synchronous pair misses an objective of zero:\n%s",
					strings.Join(readinessCodes(result), "\n"))
			}
			if !one.wantZeroOK && !missed {
				t.Fatalf("an objective of zero was met without both ends promising it:\n%s",
					strings.Join(readinessCodes(result), "\n"))
			}
		})
	}
}

// A member of a Group Replication group or a Galera cluster has no replica
// thread and no standby list: it is replicated by the group. Reporting it as a
// server nobody replicates would make every member of a healthy three-node
// group read as unprotected.
func TestReadinessAGroupMemberIsNotAServerNobodyReplicates(t *testing.T) {
	in := mysqlReadiness()
	in.Group.Sources[2].NodeID = readyPrimary
	primary := mysqlPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Primary.Standbys = nil
	primary.Report.Databases[0].Cluster.Membership = &ProtectionMembership{
		Technology: ProtectionGalera, Readable: true, State: "Synced",
		Members: bytesOf(3), MembersOnline: bytesOf(3), Primary: boolOf(true),
	}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	if readinessHas(result, EventServerFailure, "replica.absent") {
		t.Fatalf("a synced Galera member reads as a server nobody replicates:\n%s",
			strings.Join(readinessCodes(result), "\n"))
	}
	if readinessHas(result, EventServerFailure, "replica.membership-degraded") {
		t.Fatal("a synced member reads as degraded")
	}
}

// Membership that could not be read is said, and never taken for an absence.
func TestReadinessMembershipNobodyCouldReadIsUnknownAndNotAnAbsence(t *testing.T) {
	in := mysqlReadiness()
	in.Group.Sources[2].NodeID = readyPrimary
	primary := mysqlPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Membership = &ProtectionMembership{
		Technology: ProtectionGroupReplication, Readable: false,
		Reason: "this account may not read performance_schema.replication_group_members",
	}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.membership-unread")
	if finding.Verdict != ReadinessUnknown {
		t.Fatalf("membership nobody read is %q, want unknown", finding.Verdict)
	}
	if !strings.Contains(finding.Reason, "performance_schema") {
		t.Fatalf("the finding does not carry the reason the reading gave: %q", finding.Reason)
	}
}

// A member that is neither fully joined nor out of the group holds some of the
// data and serves none of it, and rejoining it is a different operation from
// failing over to it.
func TestReadinessAMemberThatIsNotFullyJoinedNeedsWork(t *testing.T) {
	in := mysqlReadiness()
	in.Group.Sources[2].NodeID = readyPrimary
	primary := mysqlPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Membership = &ProtectionMembership{
		Technology: ProtectionGroupReplication, Readable: true, State: "RECOVERING",
		Members: bytesOf(3), MembersOnline: bytesOf(2),
	}
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.membership-degraded")
	if finding.Verdict != ReadinessNeedsWork {
		t.Fatalf("a recovering member is %q, want needs-work", finding.Verdict)
	}
}

// A deliberately delayed replica is the one replica that is not simply a
// faster copy of a deletion. The verdict against deletion is the same as for
// any replica-only group, deliberately: nothing proves a deletion would be
// noticed inside the delay. What changes is what the operator is told.
func TestReadinessADelayedReplicaAloneIsToldWhatItsDelayBuys(t *testing.T) {
	in := mysqlReadiness()
	in.Group.Sources = []ProtectionSource{{
		ID: "src-replica", Kind: SourceMySQLReplication, NodeID: readyBackup,
		Name: "ledger", Paths: []string{mysqlDataPath, readyConfigPath},
	}}
	replica := mysqlReplicaReport(in.Now)
	replica.Report.Backups = nil
	replica.Report.Databases[0].Cluster.Standby.Applier.DelaySeconds = 3600
	in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: replica}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventDataDamage, "coverage.replica-delayed-only")
	if finding.Verdict != ReadinessNotRecoverable {
		t.Fatalf("a delayed replica alone is %q against deletion, want not-recoverable", finding.Verdict)
	}
	if finding.Figures["delaySeconds"] != 3600 {
		t.Fatalf("the finding names %v, want the delay it read", finding.Figures)
	}
	// The plain sentence is not also raised: an operator who built a delayed
	// replica is told what it buys, once.
	if readinessHas(result, EventDataDamage, "coverage.replica-only") {
		t.Fatal("a delayed replica was reported as an ordinary one as well")
	}
	// And an ordinary replica beside the delayed one takes the delay away:
	// it applies a deletion at once, so the group has no time at all.
	in.Group.Sources = append(in.Group.Sources, ProtectionSource{
		ID: "src-plain", Kind: SourceMySQLReplication, NodeID: readyPrimary,
		Name: "ledger-2", Paths: []string{mysqlDataPath},
	})
	plain := mysqlReplicaReport(in.Now)
	plain.NodeID = readyPrimary
	plain.Report.Backups = nil
	plain.Report.Databases[0].Name = "ledger-2"
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: plain}
	if !readinessHas(EvaluateReadiness(in), EventDataDamage, "coverage.replica-only") {
		t.Fatal("an ordinary replica beside a delayed one still reads as delayed cover")
	}
}

// The source is the only end that can say how far behind a replica is, and on
// these engines it says it in transactions. A replica receiving late applies
// what little it has promptly and reports no lag at all, so its own figures
// must not place it.
func TestReadinessAMySQLReplicaBehindItsSourceInTransactionsIsNotPlaced(t *testing.T) {
	in := mysqlReadiness()
	primary := mysqlPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Primary.GTID.Transactions = bytesOf(9000)
	primary.Report.Databases[0].Cluster.Primary.GTID.Set = mysqlSourceUUID + ":1-9000"
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	finding := readinessFindingOf(t, result, EventServerFailure, "replica.point-unknown")
	if finding.Figures["behindTransactions"] != 4904 {
		t.Fatalf("the finding names %v, want 4904 transactions behind", finding.Figures)
	}
	if _, named := finding.Figures["behindBytes"]; named {
		t.Fatal("a transaction distance was reported under a byte figure's name")
	}
	if !strings.Contains(finding.Reason, "transactions behind its source") {
		t.Fatalf("the sentence does not say what unit it is in: %q", finding.Reason)
	}
}

// A source whose binary log the replica has run past is not a replica that is
// behind by a negative amount. The two sets are not comparable and the answer
// is that nothing is known.
func TestReadinessAReplicaAheadOfItsSourcesCountIsNotMinusBehind(t *testing.T) {
	in := mysqlReadiness()
	primary := mysqlPrimaryReport(in.Now)
	primary.Report.Databases[0].Cluster.Primary.GTID.Transactions = bytesOf(10)
	in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: primary}

	result := EvaluateReadiness(in)
	for _, event := range result.Events {
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				if got, named := finding.Figures["behindTransactions"]; named && got < 0 {
					t.Fatalf("%s: a replica reads as %d transactions behind", event.Event, got)
				}
			}
		}
	}
}

// A source kind that names an engine protects that engine's services and not
// another's. Declaring pgBackRest over a MySQL service is read as not covering
// it, because a cover that does not exist reading as one is the failure this
// product exists to prevent.
func TestReadinessABackupForAnotherEngineDoesNotCoverThisService(t *testing.T) {
	in := mysqlReadiness()
	in.Group.Sources[0].Kind = SourcePgBackRest
	result := EvaluateReadiness(in)
	if !readinessHas(result, EventDataDamage, "coverage.database-uncovered") &&
		!readinessHas(result, EventDataDamage, "coverage.data-path-uncovered") {
		t.Logf("codes:\n%s", strings.Join(readinessCodes(result), "\n"))
	}
	// Whatever the code, the database name must not be read as covered by a
	// tool that cannot back that engine up.
	service := in.Services[ProtectionMemberKey(readyPrimary, readyService)]
	if sourceCoversDatabase(in.Group.Sources[0], service) {
		t.Fatal("pgBackRest reads as covering a mysqld service's database")
	}
	// And the reverse holds for the kinds that name this engine.
	for _, kind := range []ProtectionSourceKind{SourceXtraBackup, SourceMySQLReplication} {
		source := in.Group.Sources[0]
		source.Kind = kind
		if !sourceCoversDatabase(source, service) {
			t.Fatalf("%s reads as not covering a mysqld service's database", kind)
		}
	}
	// A kind that names no engine still covers anything, as it did before.
	for _, kind := range []ProtectionSourceKind{SourceRestic, SourceResultFile} {
		source := in.Group.Sources[0]
		source.Kind = kind
		if !sourceCoversDatabase(source, service) {
			t.Fatalf("%s reads as not covering a database it was declared over", kind)
		}
	}
}

// Every report written before this product read more than one engine carries
// no engine at all, and must go on being judged as PostgreSQL exactly as it
// was. This is the compatibility this change turns on.
func TestReadinessAReportWithNoEngineIsStillJudgedAsPostgreSQL(t *testing.T) {
	in := healthyReadiness()
	before := EvaluateReadiness(in)
	for _, report := range in.Evidence {
		if report.Report == nil {
			continue
		}
		for index := range report.Report.Report.Databases {
			if report.Report.Report.Databases[index].Engine != "" {
				t.Fatal("the PostgreSQL fixture names an engine, so this proves nothing")
			}
		}
	}
	// Naming PostgreSQL explicitly must reach the same verdict as leaving it
	// empty, or the default is not the default.
	for _, report := range in.Evidence {
		if report.Report == nil {
			continue
		}
		for index := range report.Report.Report.Databases {
			report.Report.Report.Databases[index].Engine = ProtectionEnginePostgreSQL
		}
	}
	after := EvaluateReadiness(in)
	if before.Verdict != after.Verdict {
		t.Fatalf("naming the engine changed the verdict from %q to %q", before.Verdict, after.Verdict)
	}
	if strings.Join(readinessCodes(before), "|") != strings.Join(readinessCodes(after), "|") {
		t.Fatalf("naming the engine changed the findings:\n%s\n---\n%s",
			strings.Join(readinessCodes(before), "\n"), strings.Join(readinessCodes(after), "\n"))
	}
}

// The property that holds the whole engine together, over the MySQL fixtures.
//
// Two rules, as for PostgreSQL. The absolute one binds every mutation: nothing
// reads ready, because the restore-test fence stands whatever else is true.
// The comparison binds only the mutations that take a reading away, because
// recording a bad fact is new information and may resolve an open question
// into a definite one -- a binary log read as off is worse news than a binary
// log nobody read, and the engine is allowed to say so.
func TestReadinessTakingMySQLEvidenceAwayNeverImprovesAVerdict(t *testing.T) {
	base := EvaluateReadiness(mysqlReadiness())
	if base.Verdict == ReadinessReady {
		t.Fatal("the healthy MySQL fixture reads ready, so the fence is not standing")
	}
	for _, mutation := range mysqlReadinessMutations() {
		t.Run(mutation.name, func(t *testing.T) {
			in := mysqlReadiness()
			mutation.apply(&in)
			got := EvaluateReadiness(in)
			if got.Verdict == ReadinessReady {
				t.Fatalf("reads ready:\n%s", strings.Join(readinessCodes(got), "\n"))
			}
			for _, event := range got.Events {
				for _, item := range event.Items {
					if item.Verdict == ReadinessReady && item.Item == ItemRestoreTest {
						t.Fatalf("reads ready for %s/%s", event.Event, item.Item)
					}
				}
			}
			if mutation.adverse {
				return
			}
			if improved(base.Verdict, got.Verdict) {
				t.Fatalf("taking evidence away improved %q to %q:\n%s",
					base.Verdict, got.Verdict, strings.Join(readinessCodes(got), "\n"))
			}
		})
	}
}

type mysqlReadinessMutation struct {
	name string
	// adverse marks a mutation that records a worse fact rather than removing
	// a reading. Those are held to the absolute rule and not to the
	// comparison, because learning something definite and bad is the engine
	// working, not the engine softening.
	adverse bool
	apply   func(*ReadinessInput)
}

// mysqlReadinessMutations each take one reading away from the healthy MySQL
// fixture, or make one worse. None of them may make the verdict better.
func mysqlReadinessMutations() []mysqlReadinessMutation {
	replica := func(in *ReadinessInput, change func(*ProtectionApplier, *ProtectionStandby)) {
		report := mysqlReplicaReport(in.Now)
		standby := report.Report.Databases[0].Cluster.Standby
		change(standby.Applier, standby)
		in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	}
	source := func(in *ReadinessInput, change func(*ProtectionPrimary)) {
		report := mysqlPrimaryReport(in.Now)
		change(report.Report.Databases[0].Cluster.Primary)
		in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
	}
	return []mysqlReadinessMutation{
		{"the receiving thread has stopped", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, s *ProtectionStandby) {
				a.IOThread, s.Upstream.Connected, a.SecondsBehind = "No", false, nil
			})
		}},
		{"the receiving thread is retrying", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, s *ProtectionStandby) {
				a.IOThread, s.Upstream.Connected, a.SecondsBehind = "Connecting", false, nil
			})
		}},
		{"the applier has stopped on an error", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, s *ProtectionStandby) {
				a.SQLThread, s.ReplayPaused, a.SecondsBehind = "No", true, nil
				a.LastSQLErrorNumber, a.LastSQLError = 1062, "Duplicate entry"
			})
		}},
		{"seconds behind reads NULL", false, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) { a.SecondsBehind = nil })
		}},
		{"seconds behind reads nought on a stopped applier", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, s *ProtectionStandby) {
				a.SQLThread, s.ReplayPaused, a.SecondsBehind = "No", true, bytesOf(0)
			})
		}},
		{"nothing places the replica in time", false, func(in *ReadinessInput) {
			replica(in, func(_ *ProtectionApplier, s *ProtectionStandby) {
				s.Upstream.LastMessageReceiptAt, s.Upstream.LatestEndAt = nil, nil
			})
		}},
		{"the transaction sets were not read", false, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) {
				a.Received, a.Applied, a.PendingTransactions = nil, nil, nil
			})
		}},
		{"transactions are waiting to be applied", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) {
				a.PendingTransactions = bytesOf(4000)
			})
		}},
		{"the positions are in different files", false, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, s *ProtectionStandby) {
				a.AppliedFile, s.PendingReplayBytes = "binlog.000009", nil
			})
		}},
		{"the replica is delayed on purpose", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) { a.DelaySeconds = 3600 })
		}},
		{"the replica follows another server", true, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) {
				a.SourceIdentifier = "11111111-2222-3333-4444-555555555555"
			})
		}},
		{"the replica names no source", false, func(in *ReadinessInput) {
			replica(in, func(a *ProtectionApplier, _ *ProtectionStandby) { a.SourceIdentifier = "" })
		}},
		{"the applier was not read at all", false, func(in *ReadinessInput) {
			replica(in, func(_ *ProtectionApplier, s *ProtectionStandby) { s.Applier = nil })
		}},
		{"the binary log is off", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.BinaryLog.Enabled, p.BinaryLog.Files = false, 0 })
		}},
		{"the binary log was not read", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.BinaryLog = nil })
		}},
		{"the binary log holds no files", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.BinaryLog.Files = 0 })
		}},
		{"the log is written in statements", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.BinaryLog.Format = "STATEMENT" })
		}},
		{"the row image records only what changed", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.BinaryLog.RowImage = "MINIMAL" })
		}},
		{"commits are acknowledged before they are written", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) {
				p.BinaryLog.SyncBinlog, p.BinaryLog.InnodbFlushLogAtTrxCommit = bytesOf(0), bytesOf(2)
			})
		}},
		{"the durability settings were not read", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) {
				p.BinaryLog.SyncBinlog, p.BinaryLog.InnodbFlushLogAtTrxCommit = nil, nil
			})
		}},
		{"semi-synchronous replication has fallen back", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) {
				p.SemiSync = &ProtectionSemiSync{Enabled: true, Status: false, WaitPoint: "AFTER_SYNC"}
			})
		}},
		{"the source names no replica and says nothing of why", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.Standbys = nil })
		}},
		{"the source may not read which replicas it has", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) {
				p.Standbys, p.StandbysReason = nil, "this account may not read SHOW REPLICAS"
			})
		}},
		{"the source names its replica by address alone", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.Standbys[0].Identifier = "" })
		}},
		{"the source's own transaction set was not read", false, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.GTID = nil })
		}},
		{"the source is ahead of the replica", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) { p.GTID.Transactions = bytesOf(9000) })
		}},
		{"global transaction identifiers are off", true, func(in *ReadinessInput) {
			source(in, func(p *ProtectionPrimary) {
				p.GTID = &ProtectionGTID{Known: true, Mode: "OFF"}
			})
		}},
		{"the source is in a group whose membership was not read", false, func(in *ReadinessInput) {
			report := mysqlPrimaryReport(in.Now)
			report.Report.Databases[0].Cluster.Membership = &ProtectionMembership{
				Technology: ProtectionGroupReplication, Readable: false, Reason: "not permitted",
			}
			in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		}},
		{"the source is a group member that is recovering", true, func(in *ReadinessInput) {
			report := mysqlPrimaryReport(in.Now)
			report.Report.Databases[0].Cluster.Membership = &ProtectionMembership{
				Technology: ProtectionGalera, Readable: true, State: "Joining",
			}
			in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		}},
		{"the source refuses writes", true, func(in *ReadinessInput) {
			report := mysqlPrimaryReport(in.Now)
			report.Report.Databases[0].Cluster.ReadOnly = boolOf(true)
			in.Evidence[readyPrimary] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		}},
		{"the engine goes unnamed", false, func(in *ReadinessInput) {
			for _, id := range []string{readyPrimary, readyBackup} {
				evidence := in.Evidence[id]
				for index := range evidence.Report.Report.Databases {
					evidence.Report.Report.Databases[index].Engine = ""
				}
				in.Evidence[id] = evidence
			}
		}},
		{"the replica reading could not be made", false, func(in *ReadinessInput) {
			report := mysqlReplicaReport(in.Now)
			report.Report.Databases[0].State = ProtectionUnreadable
			report.Report.Databases[0].Reason = "no-permission"
			report.Report.Databases[0].Cluster = nil
			in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		}},
		{"the backup is gone", false, func(in *ReadinessInput) {
			report := mysqlReplicaReport(in.Now)
			report.Report.Backups = nil
			in.Evidence[readyBackup] = ReadinessNodeEvidence{Status: "ok", Online: true, Report: report}
		}},
	}
}

// A real agent report carrying an XtraBackup copy has to decode. The
// protection endpoint decodes with DisallowUnknownFields, so a field the
// agent writes and this package does not have makes the whole report a 400 --
// and the whole report is every database reading on that node as well as its
// backups. Nothing else tests this, and the failure would be invisible until
// a node with a MySQL backup reported for the first time.
func TestReadinessAnXtraBackupCopyFromTheAgentDecodesWholeAndIsAccepted(t *testing.T) {
	const body = `{
	  "schema": 1, "observedAt": "2026-12-29T09:00:00Z",
	  "declaration": {"state": "read", "digest": "0123456789abcdef"},
	  "databases": [],
	  "backups": [{
	    "name": "card-switch-backup", "tool": "xtrabackup", "state": "read",
	    "observedAt": "2026-12-29T09:00:00Z",
	    "copies": [{
	      "id": "2026-12-29_02-00-00",
	      "type": "full-prepared",
	      "startedAt": "2026-12-29T02:00:00Z",
	      "finishedAt": "2026-12-29T02:41:12Z",
	      "sizeBytes": 884736000,
	      "covers": {"database": "switch"},
	      "location": {"site": "dc-a", "medium": "disk"},
	      "xtrabackup": {
	        "prepared": true,
	        "fromLsn": 0, "toLsn": 48217334, "lastLsn": 48217334, "flushedLsn": 48217001,
	        "binlogFile": "binlog.000037", "binlogPosition": 4412,
	        "binlogGtidSet": "68531c40-0385-11f2-8191-1e007601152e:1-9044",
	        "compressed": false, "encrypted": false, "partial": false,
	        "format": "file", "toolName": "xtrabackup", "serverVersion": "8.4.13",
	        "uuid": "a2f1e0c4-0385-11f2-9d10-1e007601152e"
	      }
	    }]
	  }]
	}`
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	var report ProtectionReport
	if err := decoder.Decode(&report); err != nil {
		t.Fatalf("the agent's own XtraBackup copy does not decode, so the whole report would be a 400: %v", err)
	}
	if err := CheckProtectionReport(report); err != nil {
		t.Fatalf("an XtraBackup report is refused: %v", err)
	}
	copied := report.Backups[0].Copies[0]
	if copied.XtraBackup == nil {
		t.Fatal("the xtrabackup section decoded into nothing")
	}
	// A nought LSN is a real LSN -- it is what a full backup starts from --
	// so it must arrive as a figure and not as an absence.
	if copied.XtraBackup.FromLSN == nil || *copied.XtraBackup.FromLSN != 0 {
		t.Errorf("fromLsn reads %v, want a figure of 0", copied.XtraBackup.FromLSN)
	}
	if copied.XtraBackup.BinlogFile != "binlog.000037" {
		t.Errorf("the binary log coordinates did not survive: %q", copied.XtraBackup.BinlogFile)
	}
}

// A complete copy nobody prepared will not start, and on disk it is
// indistinguishable from one that would. So its recovery point is when it
// began, not when it finished: the redo log that would have carried it to the
// finish is sitting there unapplied.
func TestReadinessAnUnpreparedCopyIsPlacedWhereItBeganAndNotWhereItEnded(t *testing.T) {
	began := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	ended := began.Add(41 * time.Minute)
	for _, one := range []struct {
		name       string
		xtrabackup *ProtectionXtraBackupCopy
		wantFinish bool
	}{
		{"prepared", &ProtectionXtraBackupCopy{Prepared: boolOf(true)}, true},
		{"complete but never prepared", &ProtectionXtraBackupCopy{Prepared: boolOf(false)}, false},
		// A backup_type from a release nobody taught the agent. The safer
		// reading of a word this product does not know is the one that
		// promises less.
		{"a backup_type nobody knows", &ProtectionXtraBackupCopy{}, false},
		{"no metadata at all", nil, false},
	} {
		t.Run(one.name, func(t *testing.T) {
			copied := ProtectionCopy{
				ID: "c", StartedAt: &began, FinishedAt: &ended, XtraBackup: one.xtrabackup,
			}
			at, approximate, ok := copyRecoveryPoint("xtrabackup", copied)
			if !ok {
				t.Fatal("a copy with both times placed nowhere")
			}
			if approximate {
				t.Error("a copy with both times reads as approximate")
			}
			want := began
			if one.wantFinish {
				want = ended
			}
			if !at.Equal(want) {
				t.Errorf("placed at %s, want %s", at.Format(time.RFC3339), want.Format(time.RFC3339))
			}
		})
	}
	// And pgBackRest is untouched by any of it.
	at, _, ok := copyRecoveryPoint("pgbackrest", ProtectionCopy{ID: "c", StartedAt: &began, FinishedAt: &ended})
	if !ok || !at.Equal(ended) {
		t.Errorf("pgBackRest's copy now places at %s, want its finish %s", at.Format(time.RFC3339), ended.Format(time.RFC3339))
	}
}

// Prepared is necessary and is not sufficient. A prepared copy still
// compressed, encrypted or partial is one somebody has more work to do on
// before it is data, and saying nothing about those is not saying no.
func TestReadinessAPreparedCopyStillInAnArchiveIsNotRestorableAsItStands(t *testing.T) {
	for _, one := range []struct {
		name      string
		copy      *ProtectionXtraBackupCopy
		want      bool
		wantKnown bool
	}{
		{"prepared and plain", &ProtectionXtraBackupCopy{Prepared: boolOf(true)}, true, true},
		{"prepared and compressed", &ProtectionXtraBackupCopy{Prepared: boolOf(true), Compressed: boolOf(true)}, false, true},
		{"prepared and encrypted", &ProtectionXtraBackupCopy{Prepared: boolOf(true), Encrypted: boolOf(true)}, false, true},
		{"prepared and partial", &ProtectionXtraBackupCopy{Prepared: boolOf(true), Partial: boolOf(true)}, false, true},
		{"prepared, and the metadata said nothing about the rest", &ProtectionXtraBackupCopy{Prepared: boolOf(true)}, true, true},
		{"not prepared", &ProtectionXtraBackupCopy{Prepared: boolOf(false)}, false, true},
		{"nobody knows", &ProtectionXtraBackupCopy{}, false, false},
		{"nothing there", nil, false, false},
	} {
		t.Run(one.name, func(t *testing.T) {
			got, known := one.copy.restorable()
			if got != one.want || known != one.wantKnown {
				t.Errorf("reads restorable=%v known=%v, want %v and %v", got, known, one.want, one.wantKnown)
			}
		})
	}
}

// An incremental copy whose base is gone reports the two figures that prove
// it: its from_lsn is a number no copy beside it ends at. Until something read
// them, a node holding an orphan was judged as though the base were there --
// the evidence being better than the verdict built on it.
func TestReadinessAnIncrementalWhoseChainIsBrokenRestoresNothing(t *testing.T) {
	copyAt := func(id, kind string, from, to int64) ProtectionCopy {
		started := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
		finished := started.Add(20 * time.Minute)
		return ProtectionCopy{
			ID: id, Type: kind, StartedAt: &started, FinishedAt: &finished,
			Covers:     ProtectionCovers{Database: "switch"},
			XtraBackup: &ProtectionXtraBackupCopy{FromLSN: &from, ToLSN: &to, Prepared: boolOf(true)},
		}
	}
	for _, one := range []struct {
		name      string
		truncated bool
		copies    []ProtectionCopy
		want      bool
	}{{
		name: "the chain is all there",
		copies: []ProtectionCopy{
			copyAt("full", "full-prepared", 0, 100),
			copyAt("inc-1", "incremental", 100, 180),
			copyAt("inc-2", "incremental", 180, 240),
		},
	}, {
		name: "a copy is gone from the middle",
		copies: []ProtectionCopy{
			copyAt("full", "full-prepared", 0, 100),
			// the copy spanning 100..180 has been expired
			copyAt("inc-2", "incremental", 180, 240),
		},
		want: true,
	}, {
		name: "the base itself is gone",
		copies: []ProtectionCopy{
			copyAt("inc-1", "incremental", 100, 180),
		},
		want: true,
	}, {
		// The cap keeps the newest copies, so a base past it is a cap that bit
		// rather than a repository that lost its base. A site with a long
		// retention would otherwise be told its chain is broken every round,
		// which is how operators learn to ignore the product.
		name:      "the copy list was truncated, so the base may be past the cap",
		truncated: true,
		copies: []ProtectionCopy{
			copyAt("inc-2", "incremental", 180, 240),
		},
	}, {
		// A full backup starts from nought and continues nothing. Convicting
		// one would condemn the first backup on every node.
		name: "a full backup continues no chain",
		copies: []ProtectionCopy{
			copyAt("full", "full-prepared", 0, 100),
		},
	}, {
		// The two guards above cover for each other on an ordinary full copy,
		// which is both not-incremental and starts at nought. These next two
		// separate them, because the comment on chainBroken claims each does
		// work the other does not and a claim nothing tests is a claim that
		// rots.
		//
		// Only backup_type saves this one: a full copy whose from_lsn is not
		// nought, which is what a tool that counts differently would write.
		name: "a full copy that does not start at nought",
		copies: []ProtectionCopy{
			copyAt("full", "full-backuped", 500, 900),
		},
	}, {
		// And only the nought saves this one: a copy calling itself an
		// incremental and starting at the beginning of the log, which is a
		// contradiction the metadata is allowed to contain and not a chain
		// anybody broke.
		name: "an incremental that starts at the beginning of the log",
		copies: []ProtectionCopy{
			copyAt("inc-0", "incremental", 0, 180),
		},
	}} {
		t.Run(one.name, func(t *testing.T) {
			in := healthyReadiness()
			in.Group.Sources[0].Kind = SourceXtraBackup
			backup := &in.Evidence[readyBackup].Report.Report.Backups[0]
			backup.Tool = "xtrabackup"
			backup.Copies = one.copies
			backup.CopiesTruncated = one.truncated
			got := readinessHasAny(EvaluateReadiness(in), "copy.chain-broken")
			if got != one.want {
				t.Errorf("copy.chain-broken fired %v, want %v, from:\n%s",
					got, one.want, strings.Join(readinessCodes(EvaluateReadiness(in)), "\n"))
			}
		})
	}
}

// An absent from_lsn means the metadata did not say, not that the copy starts
// from nowhere. This product does not convict on a reading nobody took.
func TestReadinessAnIncrementalWithNoFigureIsNotConvictedOfABrokenChain(t *testing.T) {
	started := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	finished := started.Add(20 * time.Minute)
	in := healthyReadiness()
	in.Group.Sources[0].Kind = SourceXtraBackup
	backup := &in.Evidence[readyBackup].Report.Report.Backups[0]
	backup.Tool = "xtrabackup"
	backup.Copies = []ProtectionCopy{{
		ID: "inc-1", Type: "incremental", StartedAt: &started, FinishedAt: &finished,
		Covers:     ProtectionCovers{Database: "switch"},
		XtraBackup: &ProtectionXtraBackupCopy{Prepared: boolOf(true)},
	}}
	if readinessHasAny(EvaluateReadiness(in), "copy.chain-broken") {
		t.Error("an incremental whose from_lsn nobody read is convicted of a broken chain")
	}
}

// readinessHasAny is whether a code fired for any event at all, where the
// event it fired for is not what the test is about.
func readinessHasAny(result GroupReadiness, code string) bool {
	for _, event := range RecoveryEvents {
		if readinessHas(result, event, code) {
			return true
		}
	}
	return false
}
