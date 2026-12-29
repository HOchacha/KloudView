package domain

import (
	"strings"
	"testing"
	"time"
)

func observedDatabase() ProtectionDatabase {
	size := int64(1 << 30)
	return ProtectionDatabase{
		ProtectionObservation: ProtectionObservation{Name: "ledger", Source: "/var/run/postgresql:5432", ObservedAt: time.Unix(1700000000, 0).UTC(), State: ProtectionRead},
		Cluster: &ProtectionCluster{
			Role: ProtectionRolePrimary, SystemIdentifier: "7312", TimelineID: 3, Version: "16.4", ServerVersionNum: 160004,
			DatabaseName: "ledger", DatabaseSizeBytes: &size,
			Primary: &ProtectionPrimary{
				CurrentLSN: "0/5000000",
				Standbys:   []ProtectionReplica{{ApplicationName: "dr-01", ClientAddress: "192.0.2.21", State: "streaming", SyncState: "async"}},
				Slots:      []ProtectionSlot{{Name: "dr_01", Type: "physical", Active: true, WALStatus: "reserved"}},
				Archive:    ProtectionArchive{Mode: "on", ArchivedCount: 418},
			},
		},
	}
}

func readReport() ProtectionReport {
	return ProtectionReport{
		Schema:      ProtectionSchema,
		ObservedAt:  time.Unix(1700000000, 0).UTC(),
		Declaration: ProtectionDeclaration{Path: "/etc/kloudview/protection.json", State: "read", Digest: "a1b2c3d4e5f60718", Sources: 2},
		Databases:   []ProtectionDatabase{observedDatabase()},
		Backups: []ProtectionBackup{{
			ProtectionObservation: ProtectionObservation{Name: "ledger", Source: "pgbackrest info --stanza=ledger", ObservedAt: time.Unix(1700000000, 0).UTC(), State: ProtectionRead},
			Tool:                  "pgbackrest",
			Copies:                []ProtectionCopy{{ID: "20261228-010000F", Type: "full", FinishedAt: ptr(time.Unix(1699990000, 0).UTC())}},
		}},
	}
}

func ptr[T any](value T) *T { return &value }

// A reader asks "how long has it been like this", so the signature must
// stand still while the numbers underneath it move. Every figure here
// changes on a healthy node every few minutes; a signature that followed
// them would make the change history a sample log and "since" always mean
// "just now".
func TestProtectionSignatureIgnoresFiguresThatMoveOnTheirOwn(t *testing.T) {
	before := readReport()
	signature := ProtectionSignature(before)
	after := readReport()
	after.ObservedAt = after.ObservedAt.Add(5 * time.Minute)
	after.Databases[0].ObservedAt = after.ObservedAt
	after.Databases[0].DurationMS = 93
	after.Databases[0].Cluster.Primary.CurrentLSN = "0/7A00000"
	after.Databases[0].Cluster.Primary.Archive.ArchivedCount = 511
	after.Databases[0].Cluster.Primary.Archive.LastArchivedAt = ptr(after.ObservedAt)
	after.Databases[0].Cluster.Primary.Standbys[0].ReplayBehindBytes = ptr(int64(4096))
	after.Databases[0].Cluster.Primary.Standbys[0].ReplayLagMS = ptr(int64(12))
	after.Databases[0].Cluster.Primary.Slots[0].RetainedBytes = ptr(int64(1 << 24))
	after.Databases[0].Cluster.DatabaseSizeBytes = ptr(int64(2 << 30))
	after.Backups[0].Copies[0].SizeBytes = ptr(int64(9 << 20))
	if moved := ProtectionSignature(after); moved != signature {
		t.Fatalf("signature moved on figures alone: %s then %s", signature, moved)
	}
}

// Everything an operator would be called about has to move the signature,
// or the history cannot say when it started.
func TestProtectionSignatureFollowsEveryStateWorthACall(t *testing.T) {
	base := ProtectionSignature(readReport())
	cases := map[string]func(*ProtectionReport){
		"the declaration was tampered with": func(r *ProtectionReport) {
			r.Declaration.State, r.Declaration.Reason = "unsafe-permissions", "writable by group kloudview"
		},
		"the declaration changed": func(r *ProtectionReport) { r.Declaration.Digest = "ffffffffffffffff" },
		"the database went unreadable": func(r *ProtectionReport) {
			r.Databases[0].State, r.Databases[0].Reason, r.Databases[0].Cluster = ProtectionUnreadable, "unreachable", nil
		},
		"the cluster changed side": func(r *ProtectionReport) {
			r.Databases[0].Cluster.Role = ProtectionRoleStandby
			r.Databases[0].Cluster.Primary = nil
			r.Databases[0].Cluster.Standby = &ProtectionStandby{Upstream: ProtectionUpstream{Configured: true, Connected: true, Status: "streaming"}}
		},
		"the standby disconnected": func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Standbys = nil },
		"the standby stopped streaming": func(r *ProtectionReport) {
			r.Databases[0].Cluster.Primary.Standbys[0].State = "catchup"
		},
		"the standby went async":    func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Standbys[0].SyncState = "sync" },
		"a slot was dropped":        func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Slots = nil },
		"a slot went inactive":      func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Slots[0].Active = false },
		"a slot lost its WAL":       func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Slots[0].WALStatus = "lost" },
		"archiving was turned off":  func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Archive.Mode = "off" },
		"archiving started failing": func(r *ProtectionReport) { r.Databases[0].Cluster.Primary.Archive.FailedCount = 1 },
		"a system was rebuilt elsewhere": func(r *ProtectionReport) {
			r.Databases[0].Cluster.SystemIdentifier = "7313"
		},
		"the cluster was promoted onto a new timeline": func(r *ProtectionReport) { r.Databases[0].Cluster.TimelineID = 4 },
		"the backup tool started erroring":             func(r *ProtectionReport) { r.Backups[0].ToolError = "repo1: missing" },
		"a new copy was taken": func(r *ProtectionReport) {
			r.Backups[0].Copies = append(r.Backups[0].Copies, ProtectionCopy{ID: "20261229-010000F", FinishedAt: ptr(time.Unix(1700076400, 0).UTC())})
		},
		"the result file went stale": func(r *ProtectionReport) {
			r.Backups[0].File = &ProtectionFile{State: "stale", Version: 1}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			report := readReport()
			mutate(&report)
			if moved := ProtectionSignature(report); moved == base {
				t.Fatalf("signature did not move when %s", name)
			}
		})
	}
}

// A report the server cannot read must be refused whole. A partly accepted
// one is evidence with a hole in it that nothing names.
func TestCheckProtectionReportRefusesWhatItCannotRead(t *testing.T) {
	cases := map[string]func(*ProtectionReport){
		"a schema from the future":         func(r *ProtectionReport) { r.Schema = ProtectionSchema + 1 },
		"no observedAt":                    func(r *ProtectionReport) { r.ObservedAt = time.Time{} },
		"a declaration state nobody wrote": func(r *ProtectionReport) { r.Declaration.State = "fine" },
		"an observation state nobody wrote": func(r *ProtectionReport) {
			r.Databases[0].State = "healthy"
		},
		"an unreadable reason nobody wrote": func(r *ProtectionReport) {
			r.Databases[0].State, r.Databases[0].Reason, r.Databases[0].Cluster = ProtectionUnreadable, "broken", nil
		},
		"a role nobody wrote": func(r *ProtectionReport) { r.Databases[0].Cluster.Role = "witness" },
		"a tool nobody wrote": func(r *ProtectionReport) { r.Backups[0].Tool = "tar" },
		"a result file state nobody wrote": func(r *ProtectionReport) {
			r.Backups[0].File = &ProtectionFile{State: "ok"}
		},
		"more databases than the cap": func(r *ProtectionReport) {
			for range MaxProtectionDatabases + 1 {
				r.Databases = append(r.Databases, observedDatabase())
			}
		},
		"more copies than the cap": func(r *ProtectionReport) {
			for range MaxProtectionCopies + 1 {
				r.Backups[0].Copies = append(r.Backups[0].Copies, ProtectionCopy{ID: "x"})
			}
		},
		"a nameless source":           func(r *ProtectionReport) { r.Databases[0].Name = "" },
		"a source with no observedAt": func(r *ProtectionReport) { r.Databases[0].ObservedAt = time.Time{} },
		// The three below are the ones that would let unreadable read as
		// healthy, or the reverse.
		"a reading that is both read and unreadable":  func(r *ProtectionReport) { r.Databases[0].Reason = "timed-out" },
		"a database read with nothing to show for it": func(r *ProtectionReport) { r.Databases[0].Cluster = nil },
		"an unreadable database carrying a cluster anyway": func(r *ProtectionReport) {
			r.Databases[0].State, r.Databases[0].Reason = ProtectionUnreadable, "timed-out"
		},
		"a primary carrying a standby section": func(r *ProtectionReport) {
			r.Databases[0].Cluster.Standby = &ProtectionStandby{}
		},
		"a standby carrying a primary section": func(r *ProtectionReport) {
			r.Databases[0].Cluster.Role = ProtectionRoleStandby
			r.Databases[0].Cluster.Standby = &ProtectionStandby{}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			report := readReport()
			mutate(&report)
			if err := CheckProtectionReport(report); err == nil {
				t.Fatalf("a report with %s was accepted", name)
			}
		})
	}
	if err := CheckProtectionReport(readReport()); err != nil {
		t.Fatalf("a report this server reads was refused: %v", err)
	}
}

// A node writes the names in its own declaration, so a long one must not
// end up whole in the server's log.
func TestCheckProtectionReportClipsWhatANodeWrote(t *testing.T) {
	report := readReport()
	report.Databases[0].Name = strings.Repeat("n", 4096)
	err := CheckProtectionReport(report)
	if err == nil {
		t.Fatal("an over-long name was accepted")
	}
	if len(err.Error()) > 2*MaxProtectionName {
		t.Fatalf("the error carries %d characters of what the node wrote", len(err.Error()))
	}
}
