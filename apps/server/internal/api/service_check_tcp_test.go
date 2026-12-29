package api

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A TCP check is the weakest reading this server takes, and the record it
// produces has to say so: something accepted a connection on this port. It is
// what is left when a service speaks a protocol this server does not.

// A connection accepted and held open. That is an answer to the only question
// a TCP check asks, and the record is loud about how little it means.
func TestATCPCheckAgainstAPortThatAcceptsAndSaysNothingAnswers(t *testing.T) {
	address := startTCPFake(t, func(conn net.Conn) {
		time.Sleep(2 * time.Second)
		_ = conn.Close()
	})
	f := newCheckFixture(t, nil)
	check := f.declare(tcpCheckBody(f, address, 3))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	joined := strings.Join(result.NotProven, " ")
	if !strings.Contains(joined, "protocol") && !strings.Contains(joined, "answer") {
		t.Fatalf("not proven = %v, which does not say a connection is not an answer", result.NotProven)
	}
}

// Nothing listening. The host sent back a refusal, which is a host that is up
// with nothing on that port: the one case where no answer is itself a finding
// rather than an unknown.
func TestATCPCheckAgainstARefusedPortIsNotAnAnswer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	// Closed on purpose: the port is now one this host refuses.
	_ = listener.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(tcpCheckBody(f, address, 3))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckNotAsExpected {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "refus") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// A connection accepted and dropped at once. Nothing was read and nothing can
// be concluded, so it is unknown rather than an answer: a service that closes
// on every connection is a service in trouble, and calling that "answered"
// would be the worst reading this check could take.
func TestATCPCheckAgainstAPortThatClosesAtOnceIsUnknown(t *testing.T) {
	address := startTCPFake(t, func(conn net.Conn) { _ = conn.Close() })
	f := newCheckFixture(t, nil)
	check := f.declare(tcpCheckBody(f, address, 3))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "closed") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// A port that greets the connection, as a database or an SMTP server does.
// Bytes arriving are more than a connection and the record says how many.
func TestATCPCheckRecordsThatSomethingSpokeFirst(t *testing.T) {
	address := startTCPFake(t, func(conn net.Conn) {
		_, _ = conn.Write([]byte("220 kloudview.example.invalid ESMTP\r\n"))
		time.Sleep(time.Second)
		_ = conn.Close()
	})
	f := newCheckFixture(t, nil)
	check := f.declare(tcpCheckBody(f, address, 3))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if reading(result, "firstBytes") == "" {
		t.Fatalf("readings = %+v, which does not record that something spoke first", result.Readings)
	}
}

// An address stored before the rules refused it -- a name whose answer changed,
// or a record restored from an older state document -- is refused at the
// moment of dialling too. The declaration check is the early word, not the
// only one.
func TestARunRefusesAnAddressTheRulesWouldNotDial(t *testing.T) {
	f := newCheckFixture(t, nil)
	f.server.outbound = newOutboundGuard()
	stored := f.memory.PutServiceCheck(domain.ServiceCheck{
		ID: "sc-stored", NodeID: f.nodeA, Service: "mysql", Name: "stored",
		Kind: domain.ServiceCheckTCP, Address: "169.254.169.254", Port: 80, TimeoutSeconds: 2,
	})
	result := f.run(stored.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(result.Summary, "link-local") {
		t.Fatalf("summary = %q, which does not name the rule that refused it", result.Summary)
	}
}

// A check switched off is not run. A gap an operator has recorded is better
// on the screen than deleted, and a procedure must not read a check nobody
// can run right now as a pass.
func TestASwitchedOffCheckIsNotRun(t *testing.T) {
	address := startTCPFake(t, func(conn net.Conn) { time.Sleep(time.Second); _ = conn.Close() })
	f := newCheckFixture(t, nil)
	host, port := splitFakeAddress(t, address)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"off","kind":"tcp","address":%q,"port":%d,"disabled":true}`, f.nodeA, host, port))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "switched off") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// Nobody may ask this server to dial something no declaration names.
func TestRunningACheckNeedsTheGrantForItsNode(t *testing.T) {
	f := newCheckFixture(t, nil)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"192.0.2.10","port":80}`, f.nodeA))
	got := f.as("stranger", http.MethodPost, "/api/v1/service-checks/"+check.ID+"/run", "")
	if got.Code != http.StatusForbidden && got.Code != http.StatusUnauthorized {
		t.Fatalf("a stranger ran a check: %d %s", got.Code, got.Body.String())
	}
	missing := f.call(http.MethodPost, "/api/v1/service-checks/sc-nothing/run", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a check that does not exist = %d %s", missing.Code, missing.Body.String())
	}
}

// ---- helpers ----

func tcpCheckBody(f *checkFixture, address string, timeout int) string {
	f.t.Helper()
	host, port := splitFakeAddress(f.t, address)
	return fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"port","kind":"tcp","address":%q,"port":%d,"timeoutSeconds":%d}`,
		f.nodeA, host, port, timeout)
}

// startTCPFake accepts connections on loopback and hands each to serve. It is
// how a test says "something is listening and this is what it does".
func startTCPFake(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return listener.Addr().String()
}

// startHalfAnswer writes raw bytes and then drops the connection, which is how
// a test produces a response whose body never finishes.
func startHalfAnswer(t *testing.T, answer string) string {
	t.Helper()
	return "http://" + startTCPFake(t, func(conn net.Conn) {
		buffer := make([]byte, 4096)
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = conn.Read(buffer)
		_, _ = conn.Write([]byte(answer))
		_ = conn.Close()
	})
}
