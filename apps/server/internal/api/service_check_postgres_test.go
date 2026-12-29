package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What a database check proves and what it does not. The question a recovery
// asks is not "is the port open" and not even "does it answer": it is "would a
// write be accepted". That is answered without writing, because a write would
// be a change this product made to a bank's data to satisfy its own
// curiosity, and on a disaster day it could be a change to the wrong copy.

// The one that matters, against a real PostgreSQL: a primary that is not in
// recovery and whose sessions are not read-only.
//
// The connection carries no secret at all. The credential names a user and
// nothing else, and the database decides by its own host-based rules whether
// this server may connect, which is the shape to prefer over a stored
// password.
func TestAPostgreSQLCheckAgainstARealPrimaryProvesTheSessionWouldAcceptAWrite(t *testing.T) {
	host, port, user, database := testDatabase(t)
	f := newCheckFixture(t, map[string]string{"db-login": "username = " + user + "\n"})
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"postgresql","address":%q,"port":%d,"timeoutSeconds":10,"database":{"database":%q,"credentialRef":"db-login"}}`,
		f.nodeA, host, port, database))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s (%v)", result.Outcome, result.Summary, result.Readings)
	}
	if reading(result, "inRecovery") != "false" || reading(result, "transactionReadOnly") != "off" {
		t.Fatalf("readings = %+v", result.Readings)
	}
	if reading(result, "serverVersion") == "" {
		t.Fatalf("readings = %+v, which does not say which server answered", result.Readings)
	}
	// What was proved and what was not, in so many words. A reader who takes
	// "answered" for "the database is well" is the failure this record exists
	// to prevent.
	proven, notProven := strings.Join(result.Proven, " "), strings.Join(result.NotProven, " ")
	if !strings.Contains(proven, "write") {
		t.Fatalf("proven = %v", result.Proven)
	}
	for _, left := range []string{"no write", "disk", "privileg"} {
		if !strings.Contains(strings.ToLower(notProven), left) {
			t.Fatalf("not proven = %v, which does not mention %q", result.NotProven, left)
		}
	}
}

// A standby, or a primary whose sessions are read-only. It answered, and the
// answer is that a write would be refused -- which on a disaster day is the
// difference between a service that is back and a service that is only up.
func TestAPostgreSQLCheckAgainstAStandbyIsNotAnAnswer(t *testing.T) {
	fake := startPGFake(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"true", "on", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 5))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckNotAsExpected {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "recovery") {
		t.Fatalf("summary = %q", result.Summary)
	}
	if reading(result, "inRecovery") != "true" {
		t.Fatalf("readings = %+v", result.Readings)
	}
}

// A primary that is not in recovery but refuses writes anyway, which is what
// a failover leaves behind when somebody set the database read-only by hand.
func TestAPostgreSQLPrimaryWithReadOnlySessionsIsNotAnAnswer(t *testing.T) {
	fake := startPGFake(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "on", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 5))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckNotAsExpected {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "read-only") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// A database that takes the connection and never answers the query. This is
// what a server whose storage has gone looks like from outside, and it is
// exactly the case a port check calls healthy.
func TestAPostgreSQLThatNeverAnswersIsUnknown(t *testing.T) {
	fake := startPGFake(t, pgSilent,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 1))
	started := time.Now()
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if waited := time.Since(started); waited > 10*time.Second {
		t.Fatalf("a one-second check took %s", waited)
	}
	if fake.Connections.Load() == 0 {
		t.Fatal("the check never connected")
	}
}

// A database that dies half way through the reply. Nothing came back whole, so
// nothing is concluded.
func TestAPostgreSQLThatDiesMidQueryIsUnknown(t *testing.T) {
	fake := startPGFake(t, pgDieMidQuery,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 5))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
}

// A credential that will not resolve is unknown and never a failure: this
// server could not ask, so it learned nothing about the database.
func TestADatabaseCheckWhoseCredentialWillNotResolveIsUnknown(t *testing.T) {
	fake := startPGFake(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 5))
	// The file goes away after the declaration, which is what rotation done
	// badly looks like.
	if err := os.Remove(f.server.credentials.dir + "/db-login"); err != nil {
		t.Fatal(err)
	}
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(result.Summary, "db-login") {
		t.Fatalf("summary = %q, which does not name the credential that would not resolve", result.Summary)
	}
}

// The shape to prefer where the database asks for proof of who is connecting:
// a client certificate from the credential directory, and no password
// anywhere.
func TestAPostgreSQLCheckPresentsAClientCertificateWhenOneIsNamed(t *testing.T) {
	fake := startPGFakeTLS(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"}, true)
	f := newCheckFixture(t, map[string]string{
		"db-login": "username = kloudview\n",
		"db-cert":  clientCertificatePEM(t),
		"db-ca":    string(fake.CAPEM),
	})
	host, port := splitFakeAddress(t, fake.Address)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"cert","kind":"postgresql","address":%q,"port":%d,"timeoutSeconds":10,"database":{"database":"core","credentialRef":"db-login","clientCertificateRef":"db-cert","trust":{"mode":"ca","caRef":"db-ca","serverName":%q}}}`,
		f.nodeA, host, port, fake.ServerName))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if fake.ClientCertificates.Load() != 1 {
		t.Fatalf("the server saw %d client certificates", fake.ClientCertificates.Load())
	}
}

// MySQL is a kind an operator may write down and this server cannot yet read.
// The record keeps the declaration so the gap is on a screen, and every
// reading of it says nothing was checked rather than reading as fine.
func TestAMySQLCheckIsRecordedAndSaysItWasNotChecked(t *testing.T) {
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"mysql","address":"192.0.2.10","port":3306,"database":{"credentialRef":"db-login"}}`, f.nodeA))
	if check.Kind != domain.ServiceCheckMySQL {
		t.Fatalf("check = %+v", check)
	}
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "not checked") {
		t.Fatalf("summary = %q", result.Summary)
	}
	if len(result.Proven) != 0 {
		t.Fatalf("a check that ran nothing proved %v", result.Proven)
	}
}

// A check is a read and may be repeated. Two runs of the same check against
// the same server agree, and neither leaves anything behind.
func TestRunningACheckTwiceGivesTheSameAnswerAndStoresNothing(t *testing.T) {
	fake := startPGFake(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"})
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(pgCheckBody(f, fake.Address, 5))
	first, second := f.run(check.ID), f.run(check.ID)
	if first.Outcome != domain.ServiceCheckAnswered || second.Outcome != first.Outcome {
		t.Fatalf("%s then %s", first.Outcome, second.Outcome)
	}
	// A result is returned and never stored: the answer to "was this true a
	// minute ago" is to ask again, and a stored verdict would be a second
	// place that could disagree with the service. Two readings leave the
	// declaration exactly as it was.
	stored, ok := f.memory.ServiceCheck(check.ID)
	if !ok {
		t.Fatal("the check is gone")
	}
	if !stored.UpdatedAt.Equal(check.UpdatedAt) {
		t.Fatalf("taking a reading changed the declaration: %s, was %s", stored.UpdatedAt, check.UpdatedAt)
	}
	written, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"outcome", "proven", "transactionReadOnly", "startedAt"} {
		if strings.Contains(string(written), leak) {
			t.Fatalf("the stored declaration holds %q, so a reading was recorded on it", leak)
		}
	}
	// The one place a reading is written down is the audit log, and it is
	// written once the reading has finished.
	readings := 0
	for _, event := range f.memory.Audit() {
		if event.Action == domain.AuditServiceCheckRun && event.Metadata["checkId"] == check.ID {
			readings++
			if event.Metadata["outcome"] != string(domain.ServiceCheckAnswered) {
				t.Fatalf("an audited reading says %q", event.Metadata["outcome"])
			}
		}
	}
	if readings != 2 {
		t.Fatalf("two readings were audited %d times", readings)
	}
}

// ---- helpers ----

func pgCheckBody(f *checkFixture, address string, timeout int) string {
	f.t.Helper()
	host, port := splitFakeAddress(f.t, address)
	return fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"postgresql","address":%q,"port":%d,"timeoutSeconds":%d,"database":{"database":"core","credentialRef":"db-login"}}`,
		f.nodeA, host, port, timeout)
}

// testDatabase is the local PostgreSQL the test suite already runs against,
// read from the one setting that names it.
func testDatabase(t *testing.T) (string, int, string, string) {
	t.Helper()
	raw := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("KLOUDVIEW_TEST_DATABASE_URL is not a URL: %v", err)
	}
	host, port := splitFakeAddress(t, parsed.Host)
	user := parsed.User.Username()
	if user == "" {
		user = "postgres"
	}
	return host, port, user, strings.TrimPrefix(parsed.Path, "/")
}

// A database client puts the user it tried to connect as into its own error
// text. A user name is a field of a credential file, and what this server may
// say about a credential is its reference and whether it resolves, so the name
// is taken out of every reading it would otherwise reach.
func TestADatabaseReadingNeverCarriesTheUserItConnectedAs(t *testing.T) {
	// A port that accepts and hangs up, so the client fails during the
	// handshake and says so in its own words.
	address := startTCPFake(t, func(conn net.Conn) { _ = conn.Close() })
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview-check-account\n"})
	check := f.declare(pgCheckBody(f, address, 3))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	rendered := fmt.Sprintf("%+v", result)
	if strings.Contains(rendered, "kloudview-check-account") {
		t.Fatalf("the reading carries the user it connected as: %s", rendered)
	}
	if !strings.Contains(rendered, "db-login") && !strings.Contains(result.Summary, splitHostOnly(t, address)) {
		t.Fatalf("the reading names neither the credential nor the target: %s", rendered)
	}
}

func splitHostOnly(t *testing.T, address string) string {
	t.Helper()
	host, _ := splitFakeAddress(t, address)
	return host
}
