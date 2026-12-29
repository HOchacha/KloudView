package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The secret a check can reach is the one thing that must never come back out
// of it. This renders everything one check produces -- the answer, the stored
// record, the state document, every audit record and every refusal -- and
// looks for the password in all of it.

const checkSecret = "Sgk8s!ecret-no-one-may-read"

func TestNothingACheckProducesCarriesTheSecretItUsed(t *testing.T) {
	fake := startPGFakeTLS(t, pgAnswer,
		[]string{"in_recovery", "transaction_read_only", "server_version"},
		[]string{"false", "off", "PostgreSQL 17.2"}, true)
	f := newCheckFixture(t, map[string]string{
		"db-login": "username = kloudview-check\npassword = " + checkSecret + "\n",
		"db-ca":    string(fake.CAPEM),
	})
	host, port := splitFakeAddress(t, fake.Address)
	rendered := []string{}

	// A declaration naming the credential. The answer is the first thing that
	// could carry it.
	created := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"postgresql","address":%q,"port":%d,"timeoutSeconds":5,"database":{"database":"core","credentialRef":"db-login","trust":{"mode":"ca","caRef":"db-ca","serverName":%q}}}`,
		f.nodeA, host, port, fake.ServerName))
	if created.Code != http.StatusCreated {
		t.Fatalf("declare = %d %s", created.Code, created.Body.String())
	}
	rendered = append(rendered, created.Body.String())
	check := decodeCheck(t, created)

	// The reading itself, and the list the console draws from.
	rendered = append(rendered, f.call(http.MethodPost, "/api/v1/service-checks/"+check.ID+"/run", "").Body.String())
	rendered = append(rendered, f.call(http.MethodGet, "/api/v1/service-checks?nodeId="+f.nodeA+"&service=mysql", "").Body.String())

	// A refusal: the password is in the file and the check has no TLS, which
	// is refused by name and must not quote what it refused.
	rendered = append(rendered, f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"plain","kind":"postgresql","address":%q,"port":%d,"database":{"database":"core","credentialRef":"db-login"}}`, f.nodeA, host, port)).Body.String())

	// A reading taken after the credential went away, which is the error path
	// most likely to quote the file.
	broken := f.memory.PutServiceCheck(domain.ServiceCheck{
		ID: "sc-broken", NodeID: f.nodeA, Service: "mysql", Name: "broken", Kind: domain.ServiceCheckPostgreSQL,
		Address: host, Port: port, TimeoutSeconds: 2,
		Database: &domain.DatabaseServiceCheck{Database: "core", CredentialRef: "db-login"},
	})
	rendered = append(rendered, f.call(http.MethodPost, "/api/v1/service-checks/"+broken.ID+"/run", "").Body.String())

	// What is written down and what is kept.
	state, err := f.memory.MarshalState(true)
	if err != nil {
		t.Fatal(err)
	}
	rendered = append(rendered, string(state))
	events, err := json.Marshal(f.memory.Audit())
	if err != nil {
		t.Fatal(err)
	}
	rendered = append(rendered, string(events))
	stored, _ := f.memory.ServiceCheck(check.ID)
	rendered = append(rendered, fmt.Sprintf("%+v", stored))

	for index, text := range rendered {
		if strings.Contains(text, checkSecret) {
			t.Fatalf("output %d carries the password: %s", index, text)
		}
		// The same for the word a credential file uses for it, as a value.
		if strings.Contains(text, "password = ") {
			t.Fatalf("output %d carries a credential file's line: %s", index, text)
		}
	}
	// And the reference itself is in there, because that is what an operator
	// needs to fix a credential that will not resolve.
	if !strings.Contains(strings.Join(rendered, " "), "db-login") {
		t.Fatal("no output names the credential by reference")
	}
}

// A check is a read. The server restarting in the middle of one leaves nothing
// half-done, because there is nothing to leave: no result is written anywhere,
// and the check is simply run again on the server that comes back.
func TestAServerRestartingMidCheckLeavesNothingHalfDone(t *testing.T) {
	// A service that hangs on the first request and answers afterwards, so the
	// first reading is the one that never finished.
	var calls atomic.Int64
	release := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-release
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	host, port := splitFakeAddress(t, fake.URL)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"front door","kind":"http","address":%q,"port":%d,"timeoutSeconds":1,"http":{"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok"}}`,
		f.nodeA, host, port))

	// The reading that never finished. Its own timeout ends it; a restart
	// would end it the same way, with the request never answered.
	cut := f.run(check.ID)
	if cut.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("the interrupted reading = %s: %s", cut.Outcome, cut.Summary)
	}
	close(release)

	// The server stops and comes back from its own state document, as a
	// restart does.
	state, err := f.memory.MarshalState(true)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	again := New(restored, "test-token", "")
	again.outbound = loopbackGuard()
	kept, ok := restored.ServiceCheck(check.ID)
	if !ok {
		t.Fatal("the declaration did not survive the restart")
	}
	if kept.Address != check.Address || kept.Port != check.Port || kept.TimeoutSeconds != check.TimeoutSeconds {
		t.Fatalf("restored = %+v, declared = %+v", kept, check)
	}
	// The declaration came back untouched: a reading does not write to it, so
	// there is no half-written one to find.
	if !kept.UpdatedAt.Equal(check.UpdatedAt) {
		t.Fatalf("the declaration moved: %s, was %s", kept.UpdatedAt, check.UpdatedAt)
	}
	// Nowhere does the state document keep a reading of its own.
	if strings.Contains(string(state), "serviceCheckResults") {
		t.Fatalf("the state document keeps readings")
	}
	// What the interrupted reading did leave is one audit record, written
	// after it ended, saying that nothing was concluded.
	audited := 0
	for _, event := range f.memory.Audit() {
		if event.Action == domain.AuditServiceCheckRun && event.Metadata["checkId"] == check.ID {
			audited++
			if event.Metadata["outcome"] != string(domain.ServiceCheckUnknown) {
				t.Fatalf("the interrupted reading was audited as %q", event.Metadata["outcome"])
			}
		}
	}
	if audited != 1 {
		t.Fatalf("the interrupted reading was audited %d times", audited)
	}
	// And the check runs again on the server that came back, with nothing to
	// undo first.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/service-checks/"+check.ID+"/run", nil)
	request.Header.Set("X-KloudView-Subject", "admin")
	recorder := httptest.NewRecorder()
	again.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("run after the restart = %d %s", recorder.Code, recorder.Body.String())
	}
	if decodeResult(t, recorder).Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("after the restart = %s", recorder.Body.String())
	}
}

// This server runs a bounded number of checks at once. A procedure walking a
// group of fifty services must not become a load generator against a database
// that is still replaying its log, so the rest queue.
func TestTheServerRunsOnlyAFewChecksAtOnce(t *testing.T) {
	var peak atomic.Int64
	address := startTCPFake(t, holdUntilClosed(&peak))
	f := newCheckFixture(t, nil)
	host, port := splitFakeAddress(t, address)
	ids := []string{}
	for i := range domain.ServiceChecksPerService {
		check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"port %d","kind":"tcp","address":%q,"port":%d,"timeoutSeconds":20}`, f.nodeA, i, host, port))
		ids = append(ids, check.ID)
	}
	for i := range domain.ServiceChecksPerService {
		check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"redis","name":"port %d","kind":"tcp","address":%q,"port":%d,"timeoutSeconds":20}`, f.nodeB, i, host, port))
		ids = append(ids, check.ID)
	}
	var wait sync.WaitGroup
	for _, id := range ids {
		wait.Add(1)
		go func() {
			defer wait.Done()
			f.call(http.MethodPost, "/api/v1/service-checks/"+id+"/run", "")
		}()
	}
	wait.Wait()
	if peak.Load() > domain.ServiceChecksAtOnce {
		t.Fatalf("%d checks ran at once, and the bound is %d", peak.Load(), domain.ServiceChecksAtOnce)
	}
	if peak.Load() == 0 {
		t.Fatal("no check ran")
	}
}

// Two runs of the same check never overlap. Asking the same recovering
// database the same question twice at the same moment is the load this bound
// exists to stop.
func TestTwoRunsOfOneCheckDoNotOverlap(t *testing.T) {
	var peak atomic.Int64
	address := startTCPFake(t, holdUntilClosed(&peak))
	f := newCheckFixture(t, nil)
	check := f.declare(tcpCheckBody(f, address, 20))
	var wait sync.WaitGroup
	for range 3 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			f.call(http.MethodPost, "/api/v1/service-checks/"+check.ID+"/run", "")
		}()
	}
	wait.Wait()
	if peak.Load() != 1 {
		t.Fatalf("%d readings of one check overlapped", peak.Load())
	}
}

// holdUntilClosed counts the connections open at one moment, which is how many
// readings are in flight: a reading holds its connection until it returns, and
// a handler that lingered after the client left would count readings that had
// already finished.
func holdUntilClosed(peak *atomic.Int64) func(net.Conn) {
	var open atomic.Int64
	var mu sync.Mutex
	return func(conn net.Conn) {
		now := open.Add(1)
		mu.Lock()
		if now > peak.Load() {
			peak.Store(now)
		}
		mu.Unlock()
		// Nothing is ever sent, so this returns when the far end closes, which
		// a reading does as it finishes.
		_, _ = io.Copy(io.Discard, conn)
		open.Add(-1)
		_ = conn.Close()
	}
}

// A password added to a credential file after the check was saved. The rule
// that a password never crosses a connection nothing encrypted is checked
// where the password is in hand, not only where the check was written: a
// credential is a file on this host, and the person who edits one is not
// always the person who wrote the check.
func TestAPasswordAddedAfterTheCheckWasSavedStillWillNotCrossInTheOpen(t *testing.T) {
	// A credential with a username and no password, and a check with no TLS,
	// which is allowed on purpose: the database decides by its own host-based
	// rules and nothing secret is on the wire.
	f := newCheckFixture(t, map[string]string{"db-login": "username=kloudview\n"})
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"postgresql","address":"192.0.2.60","port":5432,"timeoutSeconds":5,"database":{"database":"core","credentialRef":"db-login"}}`, f.nodeA))

	// Somebody adds a password to the file afterwards.
	if err := os.WriteFile(filepath.Join(f.server.credentials.dir, "db-login"), []byte("username=kloudview\npassword=s3cret-after-the-fact\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := f.call(http.MethodPost, "/api/v1/service-checks/"+check.ID+"/run", "")
	body := got.Body.String()
	if !strings.Contains(body, "no TLS") {
		t.Fatalf("the check did not refuse to send the password in the open: %d %s", got.Code, body)
	}
	if strings.Contains(body, "s3cret-after-the-fact") {
		t.Fatalf("the answer carries the password: %s", body)
	}
}
