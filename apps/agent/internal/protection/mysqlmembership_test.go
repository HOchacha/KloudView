package protection

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Group Replication and Galera membership, against a scripted server.
//
// This is the one reading in the MySQL probe with no real server behind it.
// Standing up a Group Replication group or a Galera cluster needs three nodes
// of each, and a Galera node needs a wsrep provider library that neither
// upstream tarball carries; neither could be had here without installing
// system packages, which this work may not do. So these are fixtures, and
// what they fix is the shape each technology answers in -- the column names
// and the state words are the ones each product documents, not ones invented
// here.
//
// What they do prove is the thing that matters most and does not need a real
// cluster to go wrong: that a member of either is never reported as a server
// nobody replicates, and that a membership nobody could read is never
// reported as a membership that is absent. A reading that found no replica
// thread on a Galera node is the single most dangerous false negative this
// probe could produce, because every member of a healthy cluster would read
// as unprotected.

// readMembershipOver runs the membership reading against a server that answers
// one statement with one result, so the reader's own handling of each answer
// is what is under test.
func readMembershipOver(t *testing.T, engine string, settings, counters map[string]string,
	answer func() [][]byte) (*Membership, error) {
	t.Helper()
	server := newScriptedServer(t, greetingNaming(authNative), func(n int, _ []byte) [][]byte {
		if n == 0 {
			return [][]byte{okPacket()}
		}
		return answer()
	})
	conn, err := dialScripted(t, server)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return readMembership(ctx, conn, engine, settings, counters)
}

// A Galera node that can see its whole cluster. wsrep_cluster_size is how
// many this node can see and not how many the cluster has, so it is reported
// as the members online with the total left unsaid: a node partitioned off a
// three-node cluster reports 1 and is not wrong about what it can see.
func TestAGaleraNodeReportsWhatItCanSeeAndNotWhatItCannot(t *testing.T) {
	for _, one := range []struct {
		name         string
		status       string
		ready        string
		state        string
		wantOnline   int64
		wantWrites   bool
		wantHealthy  bool
		wantTotalNil bool
	}{
		{"synced in the primary component", "Primary", "ON", "Synced", 3, true, true, true},
		{"donating to a joiner", "Primary", "OFF", "Donor/Desynced", 3, false, false, true},
		{"joining", "Primary", "OFF", "Joining", 3, false, false, true},
		// The case that matters: a node cut off from the cluster still says
		// wsrep_ready in some builds, and it accepts nothing. Reading
		// wsrep_ready alone would call it a writer.
		{"partitioned off the cluster", "non-Primary", "ON", "Initialized", 1, false, false, true},
		{"disconnected", "Disconnected", "OFF", "Initialized", 1, false, false, true},
	} {
		t.Run(one.name, func(t *testing.T) {
			membership, err := readMembershipOver(t, EngineMariaDB,
				map[string]string{"wsrep_on": "ON"},
				map[string]string{
					"wsrep_cluster_size":        strconv.FormatInt(one.wantOnline, 10),
					"wsrep_cluster_status":      one.status,
					"wsrep_ready":               one.ready,
					"wsrep_local_state_comment": one.state,
				},
				func() [][]byte { return [][]byte{errPacket(1146, "no such table")} })
			if err != nil {
				t.Fatalf("read the membership: %v", err)
			}
			if membership == nil {
				t.Fatal("a node with wsrep on reports no membership at all, so it would read as a server nobody replicates")
			}
			if membership.Technology != GaleraCluster || !membership.Readable {
				t.Fatalf("membership reads %+v", membership)
			}
			if membership.State != one.state {
				t.Errorf("state reads %q, want the server's own word %q", membership.State, one.state)
			}
			if membership.MembersOnline == nil || *membership.MembersOnline != one.wantOnline {
				t.Errorf("members online reads %v, want %d", membership.MembersOnline, one.wantOnline)
			}
			if one.wantTotalNil && membership.Members != nil {
				t.Errorf("the cluster's total members reads %d, and nothing this node can read knows it",
					*membership.Members)
			}
			if membership.Primary == nil || *membership.Primary != one.wantWrites {
				t.Errorf("accepting writes reads %v, want %v", membership.Primary, one.wantWrites)
			}
		})
	}
}

// A server with wsrep off is not in a Galera cluster, which is a different
// answer from a membership nobody read.
func TestAServerWithoutGaleraReportsNoMembershipRatherThanAnEmptyOne(t *testing.T) {
	membership, err := readMembershipOver(t, EngineMariaDB,
		map[string]string{"wsrep_on": "OFF"}, map[string]string{},
		func() [][]byte { return [][]byte{okPacket()} })
	if err != nil {
		t.Fatalf("read the membership: %v", err)
	}
	if membership != nil {
		t.Fatalf("a server with wsrep off reports %+v, want no membership at all", membership)
	}
}

// A Group Replication member names its own state out of the group's rows, by
// matching its own server UUID.
func TestAGroupReplicationMemberFindsItselfAmongTheMembers(t *testing.T) {
	const own = "68531c40-0385-11f2-8191-1e007601152e"
	const other = "6eb70b4f-0385-11f2-a914-1e007601152e"
	membership, err := readMembershipOver(t, EngineMySQL,
		map[string]string{"server_uuid": own}, map[string]string{},
		func() [][]byte {
			return resultPackets(
				[]string{"MEMBER_STATE", "MEMBER_ROLE", "MEMBER_ID"},
				[][]*string{
					{text("ONLINE"), text("SECONDARY"), text(own)},
					{text("ONLINE"), text("PRIMARY"), text(other)},
					{text("RECOVERING"), text("SECONDARY"), text("3c1a0000-0000-0000-0000-000000000000")},
				})
		})
	if err != nil {
		t.Fatalf("read the membership: %v", err)
	}
	if membership == nil || !membership.Readable || membership.Technology != GroupReplication {
		t.Fatalf("membership reads %+v", membership)
	}
	if membership.State != "ONLINE" {
		t.Errorf("state reads %q, want this member's own state ONLINE", membership.State)
	}
	if membership.Primary == nil || *membership.Primary {
		t.Error("a secondary reads as the member that accepts writes")
	}
	if membership.Members == nil || *membership.Members != 3 {
		t.Errorf("members reads %v, want 3", membership.Members)
	}
	// A member that is recovering is a member, and it is not online. Both
	// figures are reported because a group that has lost one is still a group.
	if membership.MembersOnline == nil || *membership.MembersOnline != 2 {
		t.Errorf("members online reads %v, want 2", membership.MembersOnline)
	}
}

// A server with no replication_group_members table is not in a group. A
// server that could not be asked is a different answer, and the difference is
// the whole reason this field carries a reason.
func TestAMembershipNobodyCouldReadIsNeverReportedAsAnAbsentOne(t *testing.T) {
	for _, one := range []struct {
		name       string
		answer     [][]byte
		wantNil    bool
		wantReason string
	}{
		{"the table is not there", [][]byte{errPacket(errNoSuchTable, "Table 'performance_schema.replication_group_members' doesn't exist")}, true, ""},
		{"the group is empty", resultPackets([]string{"MEMBER_STATE", "MEMBER_ROLE", "MEMBER_ID"}, nil), true, ""},
		{"the account may not read it", [][]byte{errPacket(1142, "SELECT command denied")}, false, "performance_schema"},
	} {
		t.Run(one.name, func(t *testing.T) {
			membership, err := readMembershipOver(t, EngineMySQL,
				map[string]string{"server_uuid": "x"}, map[string]string{},
				func() [][]byte { return one.answer })
			if err != nil {
				t.Fatalf("read the membership: %v", err)
			}
			if one.wantNil {
				if membership != nil {
					t.Fatalf("reads %+v, want no membership at all", membership)
				}
				return
			}
			if membership == nil {
				t.Fatal("a membership that could not be read reads as no membership at all, which is an absence it is not")
			}
			if membership.Readable {
				t.Error("a membership that could not be read reads as readable")
			}
			if !strings.Contains(membership.Reason, one.wantReason) {
				t.Errorf("the reason is %q and does not name %q", membership.Reason, one.wantReason)
			}
		})
	}
}

// The reading that did not happen for any other cause is a failure and not an
// absence. A deadline or a dropped connection reported as "not in a group"
// would turn a Group Replication member into a server nobody replicates.
func TestAGroupReadingThatFailedForAnotherCauseIsAFailure(t *testing.T) {
	_, err := readMembershipOver(t, EngineMySQL,
		map[string]string{"server_uuid": "x"}, map[string]string{},
		func() [][]byte { return [][]byte{errPacket(1053, "Server shutdown in progress")} })
	if err == nil {
		t.Fatal("a server shutting down mid-reading reads as a server that is not in a group")
	}
}

// A replica that cannot connect gets the replication account handed back to
// it inside its own error text. Source_User is dropped from every reading on
// purpose, so letting it in through Last_IO_Error would undo that for exactly
// the reading an operator takes most often: the one where replication is
// broken.
//
// The messages below are the shapes MySQL 8.4 and MariaDB 11.8 write, kept
// verbatim but for the account names.
func TestTheReplicationAccountNeverComesBackInsideAnErrorMessage(t *testing.T) {
	for _, one := range []struct {
		name    string
		message string
		want    string
	}{{
		name:    "MySQL names the account and the host it dialled",
		message: "error connecting to master 'kvrepl@127.0.0.1:36989' - retry-time: 60 retries: 1 message: Access denied for user 'kvrepl'@'localhost' (using password: YES)",
		want:    "error connecting to master [account] - retry-time: 60 retries: 1 message: Access denied for user [account] (using password: YES)",
	}, {
		name:    "MariaDB writes the same name without the quotes",
		message: "Error: connecting slave: Access denied for user 'repl_user'@'db02.example.test' (using password: YES) errno: 1045",
		want:    "Error: connecting slave: Access denied for user [account] (using password: YES) errno: 1045",
	}, {
		name:    "a form neither engine writes today is still taken out",
		message: "fatal error: could not reach kvrepl@%@db02:3306, giving up",
		want:    "fatal error: could not reach [account], giving up",
	}, {
		name:    "an applier error with no account in it is left whole",
		message: "Could not execute Delete_rows event on table shop.orders; Can't find record in 'orders', Error_code: 1032; handler error HA_ERR_KEY_NOT_FOUND",
		want:    "Could not execute Delete_rows event on table shop.orders; Can't find record in 'orders', Error_code: 1032; handler error HA_ERR_KEY_NOT_FOUND",
	}, {
		name:    "nothing to say stays nothing to say",
		message: "",
		want:    "",
	}} {
		t.Run(one.name, func(t *testing.T) {
			got := withoutCredentials(one.message)
			if got != one.want {
				t.Errorf("reads\n  %q\nwant\n  %q", got, one.want)
			}
			// The point of the whole exercise, asserted on its own so a
			// change to the wording above cannot quietly weaken it.
			for _, secret := range []string{"kvrepl", "repl_user", "@localhost", "@db02"} {
				if strings.Contains(got, secret) && !strings.Contains(one.want, secret) {
					t.Errorf("the message still carries %q", secret)
				}
			}
		})
	}
}
