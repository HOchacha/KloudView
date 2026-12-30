package domain

import (
	"strings"
	"testing"
)

// Whose data this is, read from the server's own records. The attacks and the
// routes are tested against a running server in
// apps/server/internal/api/failover_ownership_test.go; these are the readings
// themselves, where a case is easier to build here than to arrange there.

const (
	ownedGroup   = "group-ledger"
	ownedPrimary = "node-01"
	ownedStandby = "node-02"
	ownedUnit    = "ledger-db.service"
)

// ownedRecords is one group of two hosts with a replicated ledger on both and
// the group's unit declared on both, as every real pair is.
func ownedRecords(primaryReports, standbyReports bool) OwnershipRecords {
	group := ProtectionGroup{ID: ownedGroup, Name: "Ledger", Sources: []ProtectionSource{
		{ID: "source-a", Kind: SourcePostgreSQLReplication, NodeID: ownedPrimary, Name: "ledger"},
		{ID: "source-b", Kind: SourcePostgreSQLReplication, NodeID: ownedStandby, Name: "ledger"},
	}}
	records := OwnershipRecords{
		Groups:     []ProtectionGroup{group},
		GroupNodes: map[string][]string{group.ID: {ownedPrimary, ownedStandby}},
		Members: map[string]string{
			ProtectionMemberKey(ownedPrimary, ownedUnit): group.ID,
			ProtectionMemberKey(ownedStandby, ownedUnit): group.ID,
		},
		Reports: map[string]ProtectionReport{},
		Names:   map[string]string{ownedPrimary: "r1n10", ownedStandby: "r2n10"},
	}
	if primaryReports {
		records.Reports[ownedPrimary] = ownedReport("primary")
	}
	if standbyReports {
		records.Reports[ownedStandby] = ownedReport("standby")
	}
	return records
}

func ownedReport(role string) ProtectionReport {
	return ProtectionReport{Schema: 1, Databases: []ProtectionDatabase{{
		ProtectionObservation: ProtectionObservation{Name: "ledger", State: ProtectionRead},
		Engine:                ProtectionEnginePostgreSQL,
		Cluster:               &ProtectionCluster{Role: role, SystemIdentifier: "7312345678901234567"},
	}}}
}

func startOf(node string) WriteClaim {
	return WriteClaim{Kind: ClaimService, Name: ownedUnit, NodeID: node}
}

// A host that has sent nothing is not a host that is not writing. Starting this
// group's database on the standby while the host that could be its primary is
// saying nothing is the second writer this whole rule exists to prevent, and
// the records read it as safe because they looked for a reported primary and
// found none.
func TestAStartOnTheStandbyWhileTheOtherHostIsSilentCannotBePlaced(t *testing.T) {
	ownership := ownedRecords(false, true).OwnershipOf(startOf(ownedStandby), "")
	if ownership.Unknown == "" {
		t.Fatalf("a silent host reads as a host that is not writing: %+v", ownership)
	}
	if !strings.Contains(ownership.Unknown, ownedPrimary) && !strings.Contains(ownership.Unknown, "r1n10") {
		t.Errorf("the reading does not name the host nobody has heard from: %q", ownership.Unknown)
	}
	// And with no run behind it there is nothing that could have settled that
	// host, so the one-off route refuses it.
	if refusal := WriteRefusedWithNoRun(ownership); refusal == "" {
		t.Error("a one-off start on the standby, with the other host silent, goes through")
	}
}

// The case that must not be caught by it: this group's database restarted on
// the host that holds its primary. That is service recovery, it is the
// commonest thing anybody asks of this product, and a sibling going quiet
// anywhere in the group must not refuse it.
func TestARestartWhereThePrimaryIsGoesThroughWhileTheOtherHostIsSilent(t *testing.T) {
	ownership := ownedRecords(true, false).OwnershipOf(startOf(ownedPrimary), "")
	if ownership.Unknown != "" {
		t.Fatalf("ordinary service recovery is held behind another host's silence: %q", ownership.Unknown)
	}
	if refusal := WriteRefusedWithNoRun(ownership); refusal != "" {
		t.Errorf("a restart where the primary is was refused: %s", refusal)
	}
}

// Where a host is known to be writing, that is the answer: it names a host
// instead of a silence, and it is the stricter of the two.
func TestAKnownWriterIsNamedRatherThanASilence(t *testing.T) {
	records := ownedRecords(true, true)
	ownership := records.OwnershipOf(startOf(ownedStandby), "")
	if ownership.Unknown != "" {
		t.Errorf("a known writer was reported as a silence: %q", ownership.Unknown)
	}
	refusal := WriteRefusedWithNoRun(ownership)
	if refusal == "" {
		t.Fatal("a start on the side that does not hold the primary went through")
	}
	if !strings.Contains(refusal, ownedPrimary) && !strings.Contains(refusal, "r1n10") {
		t.Errorf("the refusal does not name the host that is writing: %s", refusal)
	}
}
