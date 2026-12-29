package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
)

// aStoredReport is one node's evidence as the server keeps it: a primary with
// archiving in the given mode and a counter that climbs on every reading. The
// counter is deliberately outside the signature, so a test can send a report
// that is different without the node's state being different.
func aStoredReport(nodeID string, observedAt, receivedAt time.Time, archiveMode string, archivedCount int64) domain.StoredProtectionReport {
	report := domain.ProtectionReport{
		Schema:      domain.ProtectionSchema,
		ObservedAt:  observedAt,
		Declaration: domain.ProtectionDeclaration{Path: "/etc/kloudview/protection.json", State: "read", Digest: "d41d8c", Sources: 1},
		Databases: []domain.ProtectionDatabase{{
			ProtectionObservation: domain.ProtectionObservation{
				Name: "main", Source: "/var/run/postgresql:5432", ObservedAt: observedAt, DurationMS: 11, State: domain.ProtectionRead,
			},
			Cluster: &domain.ProtectionCluster{
				Role: domain.ProtectionRolePrimary, SystemIdentifier: "7311000000000000000", TimelineID: 1,
				Version: "16.2", ServerVersionNum: 160002, DatabaseName: "postgres",
				Primary: &domain.ProtectionPrimary{
					Standbys: []domain.ProtectionReplica{{ApplicationName: "r1n11", ClientAddress: "192.0.2.11", State: "streaming", SyncState: "async"}},
					Slots:    []domain.ProtectionSlot{{Name: "r1n11", Type: "physical", Active: true, WALStatus: "reserved"}},
					Archive:  domain.ProtectionArchive{Mode: archiveMode, ArchivedCount: archivedCount},
				},
			},
		}},
		Backups: []domain.ProtectionBackup{},
	}
	return domain.StoredProtectionReport{
		NodeID: nodeID, AgentID: "agent-1", ObservedAt: observedAt, ReceivedAt: receivedAt,
		Signature: domain.ProtectionSignature(report), Report: report,
	}
}

// openProtection is a fresh database and its protection store.
func openProtection(t *testing.T) (*Postgres, *PostgresProtection, string) {
	t.Helper()
	databaseURL := pgtest.Fresh(t)
	database, err := OpenPostgres(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return database, database.Protection(), databaseURL
}

// changeHistory is what the change table holds for one node, newest first. The
// history has no read route of its own: it is read from the database by
// whatever turns this evidence into a verdict, so a test reads it the same way.
func changeHistory(t *testing.T, databaseURL, nodeID string) []domain.ProtectionChange {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT node_id, at, signature, report FROM protection_changes WHERE node_id = $1 ORDER BY at DESC`, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	changes := []domain.ProtectionChange{}
	for rows.Next() {
		var change domain.ProtectionChange
		var document []byte
		if err := rows.Scan(&change.NodeID, &change.At, &change.Signature, &document); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(document, &change.Report); err != nil {
			t.Fatal(err)
		}
		changes = append(changes, change)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return changes
}

// A change row per time the state moved, and none for a report that only says
// the same thing again. This is what "since when" is read from, so a row per
// report would make every node's answer "a few seconds ago".
func TestTheChangeHistoryHoldsOneRowPerStateMove(t *testing.T) {
	_, protection, databaseURL := openProtection(t)
	ctx := context.Background()
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)

	var first domain.StoredProtectionReport
	for index := range 3 {
		at := start.Add(time.Duration(index) * time.Minute)
		stored, err := protection.SaveProtectionReport(ctx, aStoredReport("node-01", at, at.Add(time.Second), "on", int64(40+index)))
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			first = stored
		}
		if !stored.Since.Equal(first.Since) {
			t.Fatalf("report %d: since = %v, want %v: the state did not move", index, stored.Since, first.Since)
		}
	}
	changes := changeHistory(t, databaseURL, "node-01")
	if len(changes) != 1 {
		t.Fatalf("three readings of one state left %d change rows, want 1: %+v", len(changes), changes)
	}
	if !changes[0].At.Equal(first.ReceivedAt) || changes[0].Signature != first.Signature {
		t.Errorf("the change row = %+v, want the first report's arrival %v and signature %q", changes[0], first.ReceivedAt, first.Signature)
	}
	// The row is evidence of the moment the state moved, so it holds the
	// reading that moved it and not the newest one: a later report of the same
	// state says what the node looks like now, which the latest row already
	// says.
	if count := changes[0].Report.Databases[0].Cluster.Primary.Archive.ArchivedCount; count != 40 {
		t.Errorf("the change row holds the reading with %d archived, want the first reading's 40", count)
	}

	// Archiving stopped: one more row, and "since" is its own arrival time.
	at := start.Add(3 * time.Minute)
	moved, err := protection.SaveProtectionReport(ctx, aStoredReport("node-01", at, at.Add(time.Second), "off", 43))
	if err != nil {
		t.Fatal(err)
	}
	if moved.Signature == first.Signature {
		t.Fatal("archiving stopped and the signature did not move")
	}
	if !moved.Since.Equal(moved.ReceivedAt) {
		t.Errorf("since = %v, want the arrival time %v of the report that moved it", moved.Since, moved.ReceivedAt)
	}
	changes = changeHistory(t, databaseURL, "node-01")
	if len(changes) != 2 {
		t.Fatalf("one change left %d rows, want 2: %+v", len(changes), changes)
	}
	if changes[0].Signature != moved.Signature || !changes[0].At.Equal(moved.ReceivedAt) {
		t.Errorf("the newest change = %+v, want %q at %v", changes[0], moved.Signature, moved.ReceivedAt)
	}

	// A node's history is its own.
	if other := changeHistory(t, databaseURL, "node-02"); len(other) != 0 {
		t.Errorf("another node has %d change rows", len(other))
	}
}

// A node that flaps would otherwise grow a history without end, so the oldest
// changes are dropped. The newest is never dropped, because "since" is read
// from it.
func TestTheChangeHistoryKeepsTheNewestChangesAndNoMore(t *testing.T) {
	_, protection, databaseURL := openProtection(t)
	ctx := context.Background()
	start := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Millisecond)

	moves := domain.MaxProtectionHistory + 5
	modes := []string{"on", "off"}
	var last domain.StoredProtectionReport
	for index := range moves {
		at := start.Add(time.Duration(index) * time.Minute)
		var err error
		// Alternating the mode moves the signature every time.
		last, err = protection.SaveProtectionReport(ctx, aStoredReport("node-01", at, at.Add(time.Second), modes[index%2], int64(index)))
		if err != nil {
			t.Fatal(err)
		}
	}
	changes := changeHistory(t, databaseURL, "node-01")
	if len(changes) != domain.MaxProtectionHistory {
		t.Fatalf("%d changes left %d rows, want the cap of %d", moves, len(changes), domain.MaxProtectionHistory)
	}
	if !changes[0].At.Equal(last.ReceivedAt) || changes[0].Signature != last.Signature {
		t.Errorf("the newest change = %+v, want the last report's %q at %v", changes[0], last.Signature, last.ReceivedAt)
	}
	if !last.Since.Equal(last.ReceivedAt) {
		t.Errorf("since = %v, want %v", last.Since, last.ReceivedAt)
	}
	// The ones dropped are the oldest, so what is left is the end of the run.
	oldestKept := start.Add(time.Duration(moves-domain.MaxProtectionHistory) * time.Minute).Add(time.Second)
	if !changes[len(changes)-1].At.Equal(oldestKept) {
		t.Errorf("the oldest row kept is %v, want %v", changes[len(changes)-1].At, oldestKept)
	}
}

// A retried report that was delayed must not land on top of a newer one. The
// store keeps the newer reading and says so, so the route can answer with the
// state the server actually holds.
func TestADelayedReportDoesNotOverwriteANewerOne(t *testing.T) {
	_, protection, databaseURL := openProtection(t)
	ctx := context.Background()
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)

	old := aStoredReport("node-01", start, start.Add(time.Second), "on", 40)
	current, err := protection.SaveProtectionReport(ctx, aStoredReport("node-01", start.Add(5*time.Minute), start.Add(5*time.Minute+time.Second), "off", 41))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := protection.SaveProtectionReport(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.ObservedAt.Equal(current.ObservedAt) || stored.Signature != current.Signature || !stored.Since.Equal(current.Since) {
		t.Fatalf("the delayed report left %+v, want the newer reading %v %q since %v", stored, current.ObservedAt, current.Signature, current.Since)
	}
	read, err := protection.ProtectionReports(ctx, []string{"node-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 || !read[0].ObservedAt.Equal(current.ObservedAt) || read[0].Signature != current.Signature {
		t.Fatalf("the node holds %+v, want the newer reading", read)
	}
	if mode := read[0].Report.Databases[0].Cluster.Primary.Archive.Mode; mode != "off" {
		t.Errorf("archive mode = %q, want the newer reading's %q", mode, "off")
	}
	if changes := changeHistory(t, databaseURL, "node-01"); len(changes) != 1 {
		t.Errorf("the delayed report left %d change rows, want 1: %+v", len(changes), changes)
	}
}

// Evidence that does not outlive a restart is not evidence: the question is
// how long a node has been in a state, and a restart would answer "since the
// server came up".
func TestProtectionEvidenceOutlivesARestart(t *testing.T) {
	database, protection, databaseURL := openProtection(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)

	saved, err := protection.SaveProtectionReport(ctx, aStoredReport("node-01", at, at.Add(time.Second), "on", 40))
	if err != nil {
		t.Fatal(err)
	}
	database.Close()

	reopened, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	read, err := reopened.Protection().ProtectionReports(ctx, []string{"node-01", "node-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 {
		t.Fatalf("after a restart the database holds %d reports, want 1", len(read))
	}
	if !read[0].Since.Equal(saved.Since) || read[0].Signature != saved.Signature || !read[0].ObservedAt.Equal(saved.ObservedAt) {
		t.Errorf("after a restart the node reads %+v, want %q since %v", read[0], saved.Signature, saved.Since)
	}
	if read[0].AgentID != "agent-1" || read[0].Report.Declaration.Digest != "d41d8c" {
		t.Errorf("the report came back as %+v", read[0])
	}
	// A report read back has to sign as what it was, or the next report would
	// read as a change that never happened.
	if domain.ProtectionSignature(read[0].Report) != saved.Signature {
		t.Error("the stored report no longer signs as itself")
	}
}

// Nothing is read for a node that never reported, rather than a zero report
// that would read as a node with nothing to protect.
func TestAnUnreportedNodeReadsAsNothing(t *testing.T) {
	_, protection, _ := openProtection(t)
	ctx := context.Background()

	read, err := protection.ProtectionReports(ctx, []string{"node-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 0 {
		t.Fatalf("an unreported node read as %+v", read)
	}
	if read, err := protection.ProtectionReports(ctx, nil); err != nil || len(read) != 0 {
		t.Fatalf("asking for no nodes = %+v, %v", read, err)
	}
}
