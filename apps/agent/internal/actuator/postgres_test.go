package actuator

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// fakeCluster is a PostgreSQL cluster as the promote sees one: a handful of
// answers that change when it is promoted.
type fakeCluster struct {
	inRecovery       bool
	systemIdentifier string
	timeline         string
	receiveLSN       string
	replayLSN        string
	// promoteErr is what pg_promote answers with, for the grant the DBA has
	// not made yet.
	promoteErr error
	// staysInRecovery makes a promote that is accepted and never completes.
	staysInRecovery bool
	// walTimeline is the timeline in force, which is not the one in the
	// control file. A promote moves this one at once and the control file's
	// only at the next checkpoint, which is the real behaviour the promote's
	// evidence used to read the wrong half of.
	walTimeline string
	// writeErr is what pg_current_wal_lsn answers with.
	writeErr error
	queries  []string
	closed   bool
}

func (c *fakeCluster) query(_ context.Context, sql string) ([][]string, error) {
	c.queries = append(c.queries, sql)
	switch {
	case strings.Contains(sql, "pg_control_system()"):
		return [][]string{{boolText(c.inRecovery), c.systemIdentifier, c.timeline, "17.2"}}, nil
	case strings.Contains(sql, "pg_last_wal_receive_lsn"):
		return [][]string{{c.receiveLSN, c.replayLSN}}, nil
	case strings.Contains(sql, "pg_promote"):
		if c.promoteErr != nil {
			return nil, c.promoteErr
		}
		if !c.staysInRecovery {
			c.inRecovery = false
			// The control file is deliberately left on the old timeline: it is
			// rewritten at the next checkpoint and not by the promote.
			c.walTimeline = "2"
		}
		return [][]string{{"t"}}, nil
	case strings.Contains(sql, "pg_is_in_recovery()::text,"):
		return [][]string{{boolText(c.inRecovery), c.timeline}}, nil
	case strings.Contains(sql, "pg_current_wal_lsn"):
		if c.writeErr != nil {
			return nil, c.writeErr
		}
		// 24 hexadecimal characters, the first eight of them the timeline.
		timeline, err := strconv.ParseUint(c.walTimeline, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("the fake cluster is on no timeline: %v", err)
		}
		return [][]string{{"0/4000000", fmt.Sprintf("%08X0000000000000004", timeline)}}, nil
	case strings.Contains(sql, "pg_lsn >="):
		// The comparison the server would make, done the same way here.
		have, want := lsnFromComparison(sql)
		return [][]string{{boolText(lsnLess(want, have) || want == have)}}, nil
	}
	return nil, fmt.Errorf("the fake cluster does not know %q", sql)
}

func (c *fakeCluster) close(context.Context) { c.closed = true }

func boolText(value bool) string {
	if value {
		return "t"
	}
	return "f"
}

// lsnFromComparison pulls the two positions back out of the fixed statement.
func lsnFromComparison(sql string) (string, string) {
	parts := strings.Split(sql, "'")
	if len(parts) < 4 {
		return "", ""
	}
	return parts[1], parts[3]
}

// lsnLess compares two positions the way pg_lsn does.
func lsnLess(a, b string) bool {
	ah, al, _ := strings.Cut(a, "/")
	bh, bl, _ := strings.Cut(b, "/")
	if len(ah) != len(bh) {
		return len(ah) < len(bh)
	}
	if ah != bh {
		return ah < bh
	}
	if len(al) != len(bl) {
		return len(al) < len(bl)
	}
	return al < bl
}

var testCluster = DeclaredCluster{
	Cluster: "pg-main", SystemIdentifier: "7312345678901234567",
	SocketDir: "/var/run/postgresql", Port: 5432, Database: "postgres", User: "kv_promote",
}

func promoteHost(t *testing.T, cluster *fakeCluster) *hostOps {
	t.Helper()
	host, _ := testHostOps(t, newFakeSystemd())
	host.connect = func(context.Context, DeclaredCluster) (pgSession, error) { return cluster, nil }
	return host
}

func standby() *fakeCluster {
	return &fakeCluster{inRecovery: true, systemIdentifier: "7312345678901234567", timeline: "1", walTimeline: "1",
		receiveLSN: "0/3000000", replayLSN: "0/3000000"}
}

// A standby is promoted, waited for, and the answer says the new timeline and
// that it takes writes.
func TestPromoteWaitsUntilTheClusterTakesWrites(t *testing.T) {
	cluster := standby()
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	if err != nil {
		t.Fatalf("promote: %v (%v)", err, facts)
	}
	if facts["outcome"] != "promoted" {
		t.Fatalf("facts = %v", facts)
	}
	if facts["timelineBefore"] != "1" || facts["timelineAfter"] != "2" {
		t.Errorf("timelines = %q -> %q", facts["timelineBefore"], facts["timelineAfter"])
	}
	if facts["currentWalLsn"] == "" || facts["inRecoveryAfter"] != "false" {
		t.Errorf("facts = %v", facts)
	}
}

// Never on a primary. There is no parameter, flag or declaration entry that
// gets past this.
func TestPromoteRefusesAPrimary(t *testing.T) {
	cluster := standby()
	cluster.inRecovery = false
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["outcome"] != "not-promoted" {
		t.Fatalf("facts = %v", facts)
	}
	for _, sql := range cluster.queries {
		if strings.Contains(sql, "pg_promote") {
			t.Fatal("pg_promote was called on a primary")
		}
	}
}

// A standby whose system identifier is not the one the procedure named is a
// different database. Promoting it would make a second cluster that accepts
// writes.
func TestPromoteRefusesAnotherCluster(t *testing.T) {
	cluster := standby()
	cluster.systemIdentifier = "7399999999999999999"
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["outcome"] != "not-promoted" {
		t.Fatalf("facts = %v", facts)
	}
	for _, sql := range cluster.queries {
		if strings.Contains(sql, "pg_promote") {
			t.Fatal("pg_promote was called on the wrong cluster")
		}
	}
}

// A standby that is behind the floor the procedure set is not promoted: doing
// it would lose exactly what it has not received.
func TestPromoteRefusesAStandbyBehindTheFloor(t *testing.T) {
	cluster := standby()
	cluster.receiveLSN = "0/2000000"
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster,
		PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier, MinReceiveLSN: "0/3000000"})
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["outcome"] != "not-promoted" || facts["receiveLsn"] != "0/2000000" {
		t.Fatalf("facts = %v", facts)
	}
}

func TestPromoteAcceptsAStandbyAtOrPastTheFloor(t *testing.T) {
	for _, received := range []string{"0/3000000", "0/4000000"} {
		cluster := standby()
		cluster.receiveLSN = received
		host := promoteHost(t, cluster)
		facts, err := host.PostgresPromote(context.Background(), testCluster,
			PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier, MinReceiveLSN: "0/3000000"})
		if err != nil {
			t.Fatalf("received %s: %v (%v)", received, err, facts)
		}
	}
}

// The grant the DBA has not made yet. The refusal names what to grant, since
// the person reading it is the only one who can.
func TestPromoteSaysWhatTheDBAHasToGrant(t *testing.T) {
	cluster := standby()
	cluster.promoteErr = &pgconn.PgError{Code: "42501", Message: "permission denied for function pg_promote"}
	host := promoteHost(t, cluster)
	_, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	if err == nil {
		t.Fatal("a refused pg_promote was reported as a success")
	}
	if !strings.Contains(err.Error(), "EXECUTE on pg_promote") {
		t.Fatalf("the failure does not say what to grant: %v", err)
	}
}

// A promote that was accepted and never completed is not a promotion. The
// answer says how far it got rather than claiming a primary.
func TestPromoteThatNeverCompletesSaysSo(t *testing.T) {
	cluster := standby()
	cluster.staysInRecovery = true
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	if err == nil {
		t.Fatal("a promote that never completed was reported as a success")
	}
	if facts["outcome"] != "promote-not-complete" {
		t.Fatalf("facts = %v", facts)
	}
}

// A cluster that came out of recovery and will not report a write position
// has not been proved to accept writes, which is the thing a recovery needs.
func TestPromoteWithoutAProvenWriteFails(t *testing.T) {
	cluster := standby()
	cluster.writeErr = errors.New("cannot execute pg_current_wal_lsn() during recovery")
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	if err == nil {
		t.Fatal("an unproven promote was reported as a success")
	}
	if facts["outcome"] != "promote-not-complete" {
		t.Fatalf("facts = %v", facts)
	}
}

// A cluster that cannot be reached is a refusal: nothing was promoted.
func TestPromoteRefusesWhenTheClusterCannotBeReached(t *testing.T) {
	host, _ := testHostOps(t, newFakeSystemd())
	host.connect = func(context.Context, DeclaredCluster) (pgSession, error) {
		return nil, errors.New("no such socket")
	}
	_, err := host.PostgresPromote(context.Background(), testCluster, PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
}

// The one statement that changes a cluster, held to its exact arguments.
// PostgreSQL checks wait_seconds before it reads wait, and raises
// 22003 "wait_seconds must not be negative or zero" on a zero -- so
// pg_promote(false, 0) fails on every standby and promotes nothing. This was
// in the first build of this helper and a real standby on PostgreSQL 17.2
// found it, not a fake: the fakes here match on the function name and never
// look at the arguments, which is exactly why this test reads the text.
func TestThePromoteStatementAsksForAWaitPostgresAccepts(t *testing.T) {
	if !strings.Contains(promoteStatement, "pg_promote(false, 1)") {
		t.Fatalf("the promote statement is %q; a zero wait_seconds is refused by PostgreSQL 13 through 17", promoteStatement)
	}
}

// And the helper really does run that statement, rather than one built
// somewhere else on the way.
func TestThePromoteRunsThatStatement(t *testing.T) {
	cluster := standby()
	host := promoteHost(t, cluster)
	if _, err := host.PostgresPromote(context.Background(), testCluster,
		PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier}); err != nil {
		t.Fatalf("promote: %v", err)
	}
	ran := false
	for _, sql := range cluster.queries {
		if sql == promoteStatement {
			ran = true
		}
	}
	if !ran {
		t.Errorf("the promote ran %v, none of which is %q", cluster.queries, promoteStatement)
	}
}

// The promote's evidence has to say the timeline the cluster is really on, and
// it read the control file, which a promote does not rewrite until its next
// checkpoint. Measured on a real pair: a promote that moved the cluster to
// timeline 2, with the standby's own next report agreeing, was recorded as
// having left it on timeline 1 -- on the one step there is no way back from.
func TestThePromoteRecordsTheTimelineItIsReallyOnAndNotTheControlFiles(t *testing.T) {
	cluster := standby()
	host := promoteHost(t, cluster)
	facts, err := host.PostgresPromote(context.Background(), testCluster,
		PromoteParameters{Cluster: "pg-main", SystemIdentifier: testCluster.SystemIdentifier})
	if err != nil {
		t.Fatalf("promote: %v (%v)", err, facts)
	}
	if facts["timelineAfter"] != "2" {
		t.Fatalf("timelineAfter = %q, and the cluster is writing on timeline 2", facts["timelineAfter"])
	}
	// And the control file is still on the old one, which is the whole point:
	// a reading of it here would have answered 1.
	if cluster.timeline != "1" {
		t.Fatalf("the fake rewrote the control file, so this test proves nothing: %q", cluster.timeline)
	}
}

func TestAWalFileNameThatIsNotOneIsNotReadAsATimeline(t *testing.T) {
	for _, name := range []string{"", "000000020000000000000004extra", "00000002000000000000000", "ZZZZZZZZ0000000000000004"} {
		if timeline, err := walFileTimeline(name); err == nil {
			t.Errorf("%q was read as timeline %s", name, timeline)
		}
	}
	timeline, err := walFileTimeline("0000000A0000000000000004")
	if err != nil || timeline != "10" {
		t.Errorf("timeline 10 in hexadecimal read as %q, %v", timeline, err)
	}
}
