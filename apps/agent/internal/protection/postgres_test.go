package protection

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func read(t *testing.T, declared DeclaredPostgres) Database {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return PostgresReader{}.ReadDatabase(ctx, declared)
}

func mustRead(t *testing.T, declared DeclaredPostgres) Database {
	t.Helper()
	database := read(t, declared)
	if database.State != StateRead {
		t.Fatalf("%s was unreadable: %s %s", declared.Name, database.Reason, database.Detail)
	}
	if database.Cluster == nil {
		t.Fatal("a read database carries no cluster")
	}
	return database
}

// What a primary says about the standby attached to it, and about the WAL
// it is keeping for it.
func TestPrimarySeesItsStandby(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.exec(c.primaryURL("postgres"), "CREATE TABLE ledger(id int)", "INSERT INTO ledger SELECT generate_series(1, 100)")
	c.waitReplayed()

	cluster := mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")).Cluster
	if cluster.Role != RolePrimary {
		t.Fatalf("role = %q", cluster.Role)
	}
	if cluster.Standby != nil {
		t.Fatal("a primary reported a standby section")
	}
	if cluster.SystemIdentifier == "" || cluster.TimelineID == 0 || cluster.Version == "" {
		t.Fatalf("cluster identity is incomplete: %+v", cluster)
	}
	if cluster.DatabaseSizeBytes == nil || *cluster.DatabaseSizeBytes <= 0 {
		t.Fatal("the database size was not reported")
	}
	if len(cluster.Primary.Standbys) != 1 {
		t.Fatalf("standbys = %+v", cluster.Primary.Standbys)
	}
	replica := cluster.Primary.Standbys[0]
	if replica.ApplicationName != "dr-01" || replica.State != "streaming" || replica.SyncState != "async" {
		t.Fatalf("standby = %+v", replica)
	}
	if replica.ReplayBehindBytes == nil || *replica.ReplayBehindBytes != 0 {
		t.Fatalf("a caught-up standby is %v bytes behind", replica.ReplayBehindBytes)
	}
	if replica.SentLSN == "" || replica.ReplayLSN == "" {
		t.Fatalf("the standby's positions were not reported: %+v", replica)
	}
	if len(cluster.Primary.Slots) != 1 {
		t.Fatalf("slots = %+v", cluster.Primary.Slots)
	}
	slot := cluster.Primary.Slots[0]
	if slot.Name != "dr_01" || slot.Type != "physical" || !slot.Active {
		t.Fatalf("slot = %+v", slot)
	}
	if cluster.Primary.Archive.Mode != "off" {
		t.Fatalf("archive mode = %q", cluster.Primary.Archive.Mode)
	}
}

// The case this whole shape exists for. A standby whose primary writes
// nothing keeps reporting a larger and larger age for its last replayed
// transaction, because an idle primary produces none. The reading that
// settles it is that nothing is waiting to be replayed and the sender is
// still there.
func TestStandbyIsCaughtUpWhileItsPrimaryIsIdle(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.exec(c.primaryURL("postgres"), "CREATE TABLE ledger(id int)", "INSERT INTO ledger VALUES (1)")
	c.waitReplayed()
	// Nothing is written from here on. This is an idle primary.
	time.Sleep(2 * time.Second)

	standby := mustRead(t, c.declaredStandby("ledger-dr", "kloudview_monitor")).Cluster.Standby
	if standby == nil {
		t.Fatal("a standby reported no standby section")
	}
	if standby.PendingReplayBytes == nil || *standby.PendingReplayBytes != 0 {
		t.Fatalf("pending replay bytes = %v, want 0 on a caught-up standby", standby.PendingReplayBytes)
	}
	if !standby.Upstream.Configured || !standby.Upstream.Connected || standby.Upstream.Status != "streaming" {
		t.Fatalf("upstream = %+v", standby.Upstream)
	}
	if standby.ReceiveLSN == "" || standby.ReceiveLSN != standby.ReplayLSN {
		t.Fatalf("receive %q and replay %q differ on a caught-up standby", standby.ReceiveLSN, standby.ReplayLSN)
	}
	// And the trap itself: the age is real and it is large, and nothing in
	// the report treats it as the measure of how far behind this node is.
	if standby.LastTransactionReplayAgeMS == nil {
		t.Fatal("the age of the last replayed transaction was not reported")
	}
	if *standby.LastTransactionReplayAgeMS < 1500 {
		t.Fatalf("the idle primary did not leave an age to be misread: %d ms", *standby.LastTransactionReplayAgeMS)
	}
	if standby.ReplayPaused {
		t.Fatal("replay reported as paused on a running standby")
	}
}

// A standby that cannot reach its primary also reports nothing waiting to
// be replayed: there is nothing waiting because nothing is arriving. Only
// the receiver's absence separates it from the case above, which is why it
// is read every time.
func TestStandbyCutOffFromItsPrimaryIsNotCaughtUp(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.exec(c.primaryURL("postgres"), "CREATE TABLE ledger(id int)", "INSERT INTO ledger VALUES (1)")
	c.waitReplayed()
	caughtUp := mustRead(t, c.declaredStandby("ledger-dr", "kloudview_monitor")).Cluster.Standby

	c.stop(c.primary)
	deadline := time.Now().Add(15 * time.Second)
	var cut *Standby
	for time.Now().Before(deadline) {
		cut = mustRead(t, c.declaredStandby("ledger-dr", "kloudview_monitor")).Cluster.Standby
		if !cut.Upstream.Connected {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if cut.Upstream.Connected {
		t.Fatal("the receiver is still reported as connected with the primary stopped")
	}
	if !cut.Upstream.Configured {
		t.Fatal("primary_conninfo is set and was reported as unset")
	}
	// The reading an operator would reach for first says the same thing in
	// both states, which is the point.
	if cut.PendingReplayBytes == nil || *cut.PendingReplayBytes != 0 || caughtUp.PendingReplayBytes == nil || *caughtUp.PendingReplayBytes != 0 {
		t.Fatalf("pending bytes caught up %v, cut off %v", caughtUp.PendingReplayBytes, cut.PendingReplayBytes)
	}
	if !caughtUp.Upstream.Connected {
		t.Fatal("the caught-up reading did not have a connected receiver to be told apart from")
	}
}

// A standby that is genuinely behind reports the bytes it has received and
// not applied.
func TestStandbyBehindReportsWhatItHasNotApplied(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.exec(c.primaryURL("postgres"), "CREATE TABLE ledger(id int)", "INSERT INTO ledger VALUES (1)")
	c.waitReplayed()
	c.exec(c.standbyURL("postgres"), "SELECT pg_wal_replay_pause()")
	c.exec(c.primaryURL("postgres"), "INSERT INTO ledger SELECT generate_series(1, 50000)")
	time.Sleep(time.Second)

	standby := mustRead(t, c.declaredStandby("ledger-dr", "kloudview_monitor")).Cluster.Standby
	if standby.PendingReplayBytes == nil || *standby.PendingReplayBytes <= 0 {
		t.Fatalf("pending replay bytes = %v on a standby that is behind", standby.PendingReplayBytes)
	}
	if !standby.ReplayPaused || standby.ReplayPausedState != "paused" {
		t.Fatalf("replay paused = %v, state = %q", standby.ReplayPaused, standby.ReplayPausedState)
	}
	if standby.ReceiveLSN == standby.ReplayLSN {
		t.Fatalf("receive and replay are both %q on a standby that is behind", standby.ReceiveLSN)
	}
	// And the primary says the same thing from its side.
	primary := mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")).Cluster.Primary
	if len(primary.Standbys) != 1 || primary.Standbys[0].ReplayBehindBytes == nil || *primary.Standbys[0].ReplayBehindBytes <= 0 {
		t.Fatalf("the primary reports its standby as %+v", primary.Standbys)
	}
	c.exec(c.standbyURL("postgres"), "SELECT pg_wal_replay_resume()")
}

// A standby that has been stopped leaves the primary with nothing
// connected and a slot nobody is reading, which is a primary that will
// fill its disk rather than a primary that is fine.
func TestStoppedStandbyLeavesThePrimaryWithNoneConnected(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.waitReplayed()
	c.stop(c.standby)
	time.Sleep(time.Second)

	primary := mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")).Cluster.Primary
	if len(primary.Standbys) != 0 {
		t.Fatalf("standbys = %+v with the standby stopped", primary.Standbys)
	}
	if len(primary.Slots) != 1 {
		t.Fatalf("slots = %+v", primary.Slots)
	}
	if primary.Slots[0].Active {
		t.Fatal("the slot is reported active with nothing reading it")
	}
	if primary.Slots[0].RestartLSN == "" {
		t.Fatal("the slot is holding WAL from an unreported position")
	}
	// A reading of the stopped standby itself is unreachable, not empty.
	stopped := read(t, c.declaredStandby("ledger-dr", "kloudview_monitor"))
	if stopped.State != StateUnreadable || stopped.Reason != ReasonUnreachable {
		t.Fatalf("the stopped standby read as %q/%q", stopped.State, stopped.Reason)
	}
	if stopped.Cluster != nil {
		t.Fatal("an unreadable standby carries a cluster")
	}
}

// Archiving that is failing is the difference between a database that can
// be restored to this minute and one that can be restored to whenever the
// last base backup was.
func TestFailingArchivingIsReported(t *testing.T) {
	c := newCluster(t, "archive_mode = on\narchive_command = '/bin/false'\n")
	c.grantMonitor()
	c.exec(c.primaryURL("postgres"), "SELECT pg_switch_wal()", "CREATE TABLE ledger(id int)", "SELECT pg_switch_wal()")
	deadline := time.Now().Add(20 * time.Second)
	var archive Archive
	for time.Now().Before(deadline) {
		archive = mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")).Cluster.Primary.Archive
		if archive.FailedCount > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if archive.Mode != "on" {
		t.Fatalf("archive mode = %q", archive.Mode)
	}
	if archive.FailedCount == 0 {
		t.Fatal("archiving failed and the failure count is zero")
	}
	if archive.LastFailedWAL == "" || archive.LastFailedAt == nil {
		t.Fatalf("the failure was counted but not named: %+v", archive)
	}
	if archive.ArchivedCount != 0 || archive.LastArchivedWAL != "" {
		t.Fatalf("nothing was archived and something is reported as archived: %+v", archive)
	}
	if archive.LastArchivedAt != nil {
		t.Fatalf("nothing was archived and a time is reported for it: %v", archive.LastArchivedAt)
	}
}

// A figure the server answered NULL for has to arrive absent. Zero is a
// measurement -- zero bytes behind, archived at the epoch -- and the
// server saying nothing is not one. This is the mechanism the whole shape
// rests on, so it is tested against real NULLs rather than assumed from
// the types.
func TestANullFigureArrivesAbsentRatherThanAsZero(t *testing.T) {
	c := newCluster(t, "archive_mode = on\narchive_command = '/bin/false'\n")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.waitReplayed()

	// What this server actually answers NULL for, read before the reader is.
	nulls := c.query(c.primaryURL("kloudview_monitor"),
		`SELECT (SELECT count(*)::text FROM pg_replication_slots WHERE slot_name = 'dr_01' AND safe_wal_size IS NULL),
			(SELECT count(*)::text FROM pg_stat_archiver WHERE last_archived_time IS NULL)`)
	if nulls[0].textAt(0) != "1" || nulls[0].textAt(1) != "1" {
		t.Skipf("this server answers neither safe_wal_size nor last_archived_time as NULL (%v), so there is no NULL to carry", nulls[0])
	}

	primary := mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")).Cluster.Primary
	if len(primary.Slots) != 1 {
		t.Fatalf("slots = %+v", primary.Slots)
	}
	if primary.Slots[0].SafeWALSizeBytes != nil {
		t.Fatalf("the server answered NULL and the slot reports %d safe WAL bytes", *primary.Slots[0].SafeWALSizeBytes)
	}
	if primary.Archive.LastArchivedAt != nil {
		t.Fatalf("the server answered NULL and the archive reports a last-archived time of %v", primary.Archive.LastArchivedAt)
	}
	// And the reverse, so the test cannot pass by reporting nothing at all.
	if primary.Slots[0].RetainedBytes == nil {
		t.Fatal("the slot is retaining WAL and the figure is absent")
	}
	if primary.Archive.LastFailedWAL == "" {
		t.Fatal("archiving is failing and no failed WAL is named, so no non-NULL column was carried")
	}
}

// The reading that would be most dangerous to get wrong. An unprivileged
// role is answered rather than refused, and the answer looks like a
// reading with nothing in it.
func TestARoleWithoutMonitorIsUnreadableRatherThanEmpty(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "")
	c.waitReplayed()

	// The trap, measured on this server before the reader is asked. The
	// plain role sees the standby's row and none of its figures, and it can
	// read the cluster identity perfectly well -- so a reader that took the
	// answer at face value would publish a healthy-looking cluster with a
	// standby whose state and positions are simply absent.
	hidden := c.query(c.url("kloudview_plain", primaryPort),
		`SELECT count(*)::text, coalesce(max(application_name), '-'), coalesce(max(state), '-'), coalesce(max(sent_lsn::text), '-') FROM pg_stat_replication`)
	if len(hidden) != 1 || hidden[0].textAt(0) != "1" || hidden[0].textAt(1) != "dr-01" {
		t.Fatalf("the plain role was answered %v, so this test is not testing what it says", hidden)
	}
	if hidden[0].textAt(2) != "-" || hidden[0].textAt(3) != "-" {
		t.Fatalf("the plain role can read state %q and sent_lsn %q, so there is nothing being hidden", hidden[0].textAt(2), hidden[0].textAt(3))
	}
	if identity := c.query(c.url("kloudview_plain", primaryPort), `SELECT system_identifier::text FROM pg_control_system()`); identity[0].textAt(0) == "" {
		t.Fatal("the plain role cannot read the cluster identity, so the gate is not what stops it")
	}
	if shown := c.query(c.primaryURL("kloudview_monitor"), `SELECT coalesce(max(state), '-') FROM pg_stat_replication`); shown[0].textAt(0) != "streaming" {
		t.Fatalf("the monitor role sees state %q, so there is nothing being hidden", shown[0].textAt(0))
	}

	plain := read(t, c.declaredPrimary("ledger", "kloudview_plain"))
	if plain.State != StateUnreadable || plain.Reason != ReasonNoPermission {
		t.Fatalf("a role that cannot read the statistics gave %q/%q", plain.State, plain.Reason)
	}
	if plain.Cluster != nil {
		t.Fatalf("a cluster was reported from a role whose answers cannot be trusted: %+v", plain.Cluster)
	}
	if !strings.Contains(plain.Detail, "pg_monitor") {
		t.Fatalf("the detail does not name what to grant: %q", plain.Detail)
	}
}

// A password in primary_conninfo must reach neither the report nor the
// log. The reader asks the server for a boolean instead of the setting, so
// the value is never sent over the socket at all.
func TestNoSecretIsReportedOrLogged(t *testing.T) {
	const secret = "hunter2-should-never-appear"
	c := newCluster(t, "")
	c.grantMonitor()
	c.addStandby("dr-01", "password="+secret)
	c.waitReplayed()

	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	findings := []Database{
		mustRead(t, c.declaredStandby("ledger-dr", "kloudview_monitor")),
		mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")),
		read(t, c.declaredPrimary("ledger", "kloudview_plain")),
		read(t, DeclaredPostgres{Name: "gone", SocketDir: c.socketDir, Port: 5999, Database: "postgres", User: "kloudview_monitor"}),
	}
	if !findings[0].Cluster.Standby.Upstream.Configured {
		t.Fatal("the standby's upstream is configured with a password and was reported as unconfigured")
	}
	body, err := json.Marshal(findings)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for name, haystack := range map[string]string{"the report": string(body), "the log": logged.String()} {
		for _, needle := range []string{secret, "password", "conninfo"} {
			if strings.Contains(haystack, needle) {
				t.Fatalf("%s carries %q", name, needle)
			}
		}
	}
}

// Each way a read can fail is a different job for whoever is on call, so
// each has to arrive as itself.
func TestEachFailureArrivesAsItself(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()

	t.Run("no database at that socket", func(t *testing.T) {
		database := read(t, DeclaredPostgres{Name: "gone", SocketDir: c.socketDir, Port: 5999, Database: "postgres", User: "kloudview_monitor"})
		if database.State != StateUnreadable || database.Reason != ReasonUnreachable {
			t.Fatalf("got %q/%q", database.State, database.Reason)
		}
	})
	t.Run("a role that does not exist", func(t *testing.T) {
		declared := c.declaredPrimary("ledger", "kloudview_absent")
		database := read(t, declared)
		if database.State != StateUnreadable || database.Reason != ReasonNoPermission {
			t.Fatalf("got %q/%q: %s", database.State, database.Reason, database.Detail)
		}
	})
	t.Run("a database that does not exist", func(t *testing.T) {
		declared := c.declaredPrimary("ledger", "kloudview_monitor")
		declared.Database = "no_such_database"
		database := read(t, declared)
		if database.State != StateUnreadable || database.Reason != ReasonNotConfigured {
			t.Fatalf("got %q/%q: %s", database.State, database.Reason, database.Detail)
		}
	})
	t.Run("a deadline that has already passed", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer cancel()
		database := PostgresReader{}.ReadDatabase(ctx, c.declaredPrimary("ledger", "kloudview_monitor"))
		if database.State != StateUnreadable || database.Reason != ReasonTimedOut {
			t.Fatalf("got %q/%q: %s", database.State, database.Reason, database.Detail)
		}
	})
	t.Run("a declaration naming nothing to connect to", func(t *testing.T) {
		database := read(t, DeclaredPostgres{Name: "nowhere", Database: "postgres", User: "kloudview_monitor"})
		if database.State != StateUnreadable || database.Reason != ReasonNotConfigured {
			t.Fatalf("got %q/%q", database.State, database.Reason)
		}
	})
}

// Nothing this package runs may change the database it reads. The session
// is opened read-only, so the server refuses a write whatever the SQL says.
func TestTheSessionCannotWrite(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	config, err := postgresConfig(c.declaredPrimary("ledger", "kloudview_monitor"))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if config.Password != "" {
		t.Fatal("the agent built a configuration holding a password")
	}
	ctx := context.Background()
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if result := conn.ExecParams(ctx, "CREATE TABLE written_by_the_agent(id int)", nil, nil, nil, nil).Read(); result.Err == nil {
		t.Fatal("the agent's session created a table")
	}
	if rows, err := queryRows(ctx, conn, "SELECT current_setting('default_transaction_read_only')"); err != nil || len(rows) != 1 || rows[0].textAt(0) != "on" {
		t.Fatalf("the session is not read-only: %v %v", rows, err)
	}
}

// Every reading a report can carry must be observed at a time and from a
// named source, or a reader cannot say how old the evidence is.
func TestEveryFindingSaysWhenAndWhereFrom(t *testing.T) {
	c := newCluster(t, "")
	c.grantMonitor()
	for _, database := range []Database{
		mustRead(t, c.declaredPrimary("ledger", "kloudview_monitor")),
		read(t, DeclaredPostgres{Name: "gone", SocketDir: c.socketDir, Port: 5999, User: "kloudview_monitor"}),
	} {
		if database.Name == "" || database.Source == "" || database.ObservedAt.IsZero() {
			t.Fatalf("a finding does not say when or where from: %+v", database.Observation)
		}
		if !strings.Contains(database.Source, c.socketDir) {
			t.Fatalf("the source does not name the socket it read: %q", database.Source)
		}
		if database.State == StateUnreadable && database.Reason == "" {
			t.Fatal("an unreadable finding gives no reason")
		}
	}
}
