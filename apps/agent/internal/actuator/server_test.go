package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeHost records what the actuator asked the machine to do, and answers what
// a test told it to. Nothing in these tests touches a real unit.
type fakeHost struct {
	mu      sync.Mutex
	calls   []string
	facts   map[string]string
	err     error
	hold    chan struct{} // when set, a call blocks until it is closed
	running atomic.Int32
	peak    atomic.Int32
	// holds is what systemd says about holding each unit down, and holdsAsked
	// the units that were asked about. A unit with no entry reads as one an
	// ordinary mask would hold, which is the common case on a host.
	holds      map[string]UnitHold
	holdsAsked []string
}

// UnitHold is a read: it is recorded apart from calls, because a test that
// insists the host was not asked to do anything is asking about actions.
func (h *fakeHost) UnitHold(_ context.Context, unit string) UnitHold {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holdsAsked = append(h.holdsAsked, unit)
	if hold, ok := h.holds[unit]; ok {
		return hold
	}
	return UnitHold{Asked: true, Plan: []string{HoldMask}, Id: unit}
}

func (h *fakeHost) record(name string) (map[string]string, error) {
	current := h.running.Add(1)
	for {
		peak := h.peak.Load()
		if current <= peak || h.peak.CompareAndSwap(peak, current) {
			break
		}
	}
	defer h.running.Add(-1)
	h.mu.Lock()
	h.calls = append(h.calls, name)
	hold, facts, err := h.hold, h.facts, h.err
	h.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if facts == nil {
		facts = map[string]string{"called": name}
	}
	return facts, err
}

func (h *fakeHost) Calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *fakeHost) ServiceRestart(_ context.Context, s DeclaredService) (map[string]string, error) {
	return h.record("restart " + s.Unit)
}
func (h *fakeHost) ServiceStart(_ context.Context, s DeclaredService) (map[string]string, error) {
	return h.record("start " + s.Unit)
}
func (h *fakeHost) ServiceFence(_ context.Context, s DeclaredService) (map[string]string, error) {
	return h.record("fence " + s.Unit)
}
func (h *fakeHost) ServiceUnfence(_ context.Context, s DeclaredService) (map[string]string, error) {
	return h.record("unfence " + s.Unit)
}
func (h *fakeHost) PostgresPromote(_ context.Context, c DeclaredCluster, _ PromoteParameters) (map[string]string, error) {
	return h.record("promote " + c.Cluster)
}
func (h *fakeHost) VIPAdd(_ context.Context, v DeclaredVIP) (map[string]string, error) {
	return h.record("vip.add " + v.Name)
}
func (h *fakeHost) VIPRemove(_ context.Context, v DeclaredVIP) (map[string]string, error) {
	return h.record("vip.remove " + v.Name)
}
func (h *fakeHost) DrillStart(_ context.Context, d DeclaredDrill, _ DrillParameters) (map[string]string, error) {
	return h.record("drill.start " + d.Name)
}
func (h *fakeHost) DrillStatus(_ context.Context, d DeclaredDrill) (map[string]string, error) {
	return h.record("drill.status " + d.Name)
}
func (h *fakeHost) DrillRelease(_ context.Context, d DeclaredDrill) (map[string]string, error) {
	return h.record("drill.release " + d.Name)
}

const testDeclaration = `{"version":1,
 "services":[
   {"unit":"kv-dract-target.service","restart":true,"start":true,"fence":true,"ports":[19443]},
   {"unit":"kv-dract-plain.service","restart":true}
 ],
 "postgres":[{"cluster":"pg-main","systemIdentifier":"7312345678901234567","socketDir":"/var/run/postgresql","user":"kv_promote"}],
 "vips":[{"name":"pg-vip","address":"192.0.2.50/24","interface":"kv-dract-a"}],
 "drills":[
   {"name":"ledger-drill","tool":"pgbackrest","stanza":"ledger","directory":"/var/lib/kv-dract-drill/ledger",
    "account":"kv_drill","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres",
    "systemIdentifier":"7312345678901234567","maxBytes":1073741824,"maxSeconds":600,
    "limits":{"cpuPercent":25,"ioWeight":10,"memoryMaxBytes":536870912}},
   {"name":"files-drill","tool":"restic","directory":"/var/lib/kv-dract-drill/files",
    "account":"kv_drill","repositoryFile":"/etc/restic/repo","passwordFile":"/etc/restic/password",
    "sample":["/srv/ledger/config/ledger.yaml"],"maxBytes":1073741824,"maxSeconds":600,
    "limits":{"cpuPercent":25,"ioWeight":10,"memoryMaxBytes":536870912}}
 ]}`

// testActuator builds an actuator over a temporary state directory and a
// declaration the test wrote, with the machine faked.
func testActuator(t *testing.T, declaration string) (*Actuator, *fakeHost, string) {
	t.Helper()
	state := t.TempDir()
	path := writeDeclaration(t, declaration)
	host := &fakeHost{}
	act, err := New(Config{
		StateDir:        state,
		DeclarationPath: path,
		Loader:          rootOwned(),
		Host:            host,
		PeerUID:         uint32(os.Getuid()),
	})
	if err != nil {
		t.Fatalf("new actuator: %v", err)
	}
	t.Cleanup(act.Close)
	return act, host, state
}

func key(n int) string { return fmt.Sprintf("%032x", n) }

func ask(t *testing.T, act *Actuator, request Request) Response {
	t.Helper()
	if request.Protocol == 0 {
		request.Protocol = Protocol
	}
	return act.Handle(context.Background(), request, uint32(os.Getuid()))
}

func serviceRequest(action, unit string, n int) Request {
	return Request{Protocol: Protocol, Action: action, Key: key(n), RunID: "run-1", StepID: "step-1",
		Parameters: json.RawMessage(`{"unit":` + jsonString(unit) + `}`)}
}

// The declaration is the whole limit: an action on a unit it does not name is
// refused, and the machine is never asked.
func TestAnUndeclaredUnitIsRefusedAndNothingIsDone(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	answer := ask(t, act, serviceRequest(ActionServiceRestart, "sshd.service", 1))
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
	if !strings.Contains(answer.Reason, DeclarationPath) && !strings.Contains(answer.Reason, "actions.json") {
		t.Errorf("the refusal does not name the file to change: %s", answer.Reason)
	}
}

// A verb the declaration does not grant on a unit it does name is refused too.
func TestAnUndeclaredVerbIsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	answer := ask(t, act, serviceRequest(ActionServiceFence, "kv-dract-plain.service", 2))
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q", answer.Status)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// Only the agent's account is served. Peer credentials are the check: a
// connection is answered on who opened it, not on what it says it is.
func TestOnlyTheAgentAccountIsServed(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	answer := act.Handle(context.Background(), serviceRequest(ActionServiceRestart, "kv-dract-target.service", 3), uint32(os.Getuid())+1)
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q", answer.Status)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// root is served too: the installer's own check runs as root, and refusing it
// would mean the operator could not test the socket they just installed.
func TestRootIsServed(t *testing.T) {
	act, _, _ := testActuator(t, testDeclaration)
	answer := act.Handle(context.Background(), serviceRequest(ActionServiceRestart, "kv-dract-target.service", 4), 0)
	if answer.Status != StatusSucceeded {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
}

func TestAnUnknownActionIsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	answer := ask(t, act, Request{Action: "service.delete", Key: key(5)})
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q", answer.Status)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// The two binaries are updated separately, so a request from a build that
// speaks another version is refused with the fix rather than half-read.
func TestAProtocolMismatchIsRefused(t *testing.T) {
	act, _, _ := testActuator(t, testDeclaration)
	answer := act.Handle(context.Background(), Request{Protocol: Protocol + 1, Action: ActionServiceRestart, Key: key(6)}, uint32(os.Getuid()))
	if answer.Status != StatusRefused || !strings.Contains(answer.Reason, "protocol") {
		t.Fatalf("status = %q reason = %q", answer.Status, answer.Reason)
	}
}

// A parameter key the action does not take is refused. There is no action that
// carries free text, and this is what keeps one from being added by accident.
func TestAnUnknownParameterKeyIsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	answer := ask(t, act, Request{Action: ActionServiceRestart, Key: key(7),
		Parameters: json.RawMessage(`{"unit":"kv-dract-target.service","command":"rm -rf /"}`)})
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q", answer.Status)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// Every action needs a key. Without one the actuator cannot record a start,
// and an action nobody recorded is one a redelivery does again.
func TestAnActionWithoutAKeyIsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	for _, k := range []string{"", "short", strings.Repeat("z", 32)} {
		answer := ask(t, act, Request{Action: ActionServiceRestart, Key: k,
			Parameters: json.RawMessage(`{"unit":"kv-dract-target.service"}`)})
		if answer.Status != StatusRefused {
			t.Errorf("key %q: status = %q", k, answer.Status)
		}
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// The request is written down before it is carried out, and its result after.
// An action with no line before it is an action nobody could account for.
func TestTheRequestIsJournalledBeforeAndAfter(t *testing.T) {
	act, _, state := testActuator(t, testDeclaration)
	if answer := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 8)); answer.Status != StatusSucceeded {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
	lines := journalLines(t, state)
	if len(lines) != 2 {
		t.Fatalf("journal holds %d lines, want 2: %v", len(lines), lines)
	}
	if lines[0]["phase"] != "begin" || lines[1]["phase"] != "end" {
		t.Fatalf("phases = %v, %v", lines[0]["phase"], lines[1]["phase"])
	}
	for _, field := range []string{"runId", "stepId", "key", "action"} {
		if lines[0][field] == "" {
			t.Errorf("the begin line says nothing about %s", field)
		}
	}
	if lines[1]["status"] != StatusSucceeded {
		t.Errorf("the end line says status %v", lines[1]["status"])
	}
}

// A refusal is written down too. A host where the declaration keeps refusing
// something is a host somebody has to look at, and the journal is where they
// look.
func TestARefusalIsJournalled(t *testing.T) {
	act, _, state := testActuator(t, testDeclaration)
	ask(t, act, serviceRequest(ActionServiceRestart, "sshd.service", 9))
	lines := journalLines(t, state)
	if len(lines) == 0 || lines[len(lines)-1]["status"] != StatusRefused {
		t.Fatalf("journal = %v", lines)
	}
}

// A full disk. The start cannot be written, so the action does not run: an
// action the host cannot account for is worse than a recovery that stops.
func TestAJournalThatCannotBeWrittenRefusesTheAction(t *testing.T) {
	act, host, state := testActuator(t, testDeclaration)
	// A directory in place of the journal file is a write that always fails,
	// which is what a full disk looks like from here.
	if err := os.Remove(filepath.Join(state, journalName)); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove: %v", err)
	}
	if err := os.Mkdir(filepath.Join(state, journalName), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	answer := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 10))
	if answer.Status != StatusRefused {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v with no journal", host.Calls())
	}
}

// A key already finished is answered from the record. Nothing on the host
// moves a second time.
func TestARepeatedKeyIsAnsweredFromTheRecord(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	first := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 11))
	if first.Status != StatusSucceeded || first.Repeat {
		t.Fatalf("first = %+v", first)
	}
	second := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 11))
	if second.Status != StatusSucceeded || !second.Repeat {
		t.Fatalf("second = %+v", second)
	}
	if calls := host.Calls(); len(calls) != 1 {
		t.Fatalf("the host was asked %d times: %v", len(calls), calls)
	}
}

// A key whose record says it started and never finished is the case this
// whole scheme exists for: a killed actuator in the middle of an action. It
// is never carried out again, and the answer says nobody knows.
func TestAKilledActionIsNeverDoneAgain(t *testing.T) {
	act, host, state := testActuator(t, testDeclaration)
	// The record a kill leaves behind: a start with no finish.
	if err := act.book.Begin(key(12), "op-12"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	answer := ask(t, act, serviceRequest(ActionServiceFence, "kv-dract-target.service", 12))
	if answer.Status != StatusUnknown {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("a killed action was carried out again: %v", host.Calls())
	}
	lines := journalLines(t, state)
	if len(lines) == 0 || lines[len(lines)-1]["status"] != StatusUnknown {
		t.Fatalf("the unknown outcome was not journalled: %v", lines)
	}
}

// An action that reports a refusal from the host is refused, not failed: the
// difference is whether the host was touched, and a reader needs it.
func TestAHostRefusalComesBackAsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.err = Refusal{Reason: "this cluster is a primary"}
	answer := ask(t, act, Request{Action: ActionPostgresPromote, Key: key(13),
		Parameters: json.RawMessage(`{"cluster":"pg-main","systemIdentifier":"7312345678901234567"}`)})
	if answer.Status != StatusRefused || answer.Reason != "this cluster is a primary" {
		t.Fatalf("answer = %+v", answer)
	}
}

// An action that tried and did not get there is failed, and its facts still
// come back: a fence that did not hold has to say what is still alive.
func TestAFailedActionStillReportsItsFacts(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.err = errors.New("the port is still open")
	host.facts = map[string]string{"portsOpen": "19443"}
	answer := ask(t, act, serviceRequest(ActionServiceFence, "kv-dract-target.service", 14))
	if answer.Status != StatusFailed {
		t.Fatalf("status = %q", answer.Status)
	}
	if answer.Facts["portsOpen"] != "19443" {
		t.Fatalf("facts = %v", answer.Facts)
	}
}

// Two requests at once do not interleave on the host. One procedure per node
// is the engine's rule, but two agents, or an operator and an agent, are not,
// and two actions half-done on one machine is the state nobody can recover
// from.
func TestRequestsDoNotInterleaveOnTheHost(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.hold = make(chan struct{})
	var wait sync.WaitGroup
	answers := make([]Response, 4)
	for i := range answers {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			answers[i] = ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 20+i))
		}(i)
	}
	// Wait until one of them has reached the host. Each request syncs a
	// journal line and a record before it gets there, so how long that takes
	// is the disk's business and not this test's.
	deadline := time.Now().Add(10 * time.Second)
	for host.running.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// And then give the other three their chance to get there too.
	time.Sleep(300 * time.Millisecond)
	if peak := host.peak.Load(); peak != 1 {
		t.Errorf("%d actions were on the host at once", peak)
	}
	close(host.hold)
	wait.Wait()
	for i, answer := range answers {
		if answer.Status != StatusSucceeded {
			t.Errorf("answer %d = %+v", i, answer)
		}
	}
	if peak := host.peak.Load(); peak != 1 {
		t.Errorf("%d actions were on the host at once", peak)
	}
}

// The declaration is read for every request. An operator who narrows the file
// has narrowed it from the next request, without restarting anything.
func TestTheDeclarationIsReadEveryRequest(t *testing.T) {
	act, _, _ := testActuator(t, testDeclaration)
	if answer := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 30)); answer.Status != StatusSucceeded {
		t.Fatalf("before = %+v", answer)
	}
	if err := os.WriteFile(act.declarationPath, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if answer := ask(t, act, serviceRequest(ActionServiceRestart, "kv-dract-target.service", 31)); answer.Status != StatusRefused {
		t.Fatalf("after = %+v", answer)
	}
}

// Over the socket, end to end, with the peer credential read from the
// connection rather than taken from the request.
func TestServeOverTheSocket(t *testing.T) {
	act, _, _ := testActuator(t, testDeclaration)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go act.Serve(ctx, listener)

	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	request := serviceRequest(ActionServiceRestart, "kv-dract-target.service", 40)
	request.Protocol = Protocol
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		t.Fatalf("send: %v", err)
	}
	var answer Response
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if answer.Status != StatusSucceeded {
		t.Fatalf("answer = %+v", answer)
	}
}

// Very long input over the socket: the reader stops rather than growing to fit
// whatever is sent.
func TestAnOversizedRequestIsRefused(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go act.Serve(ctx, listener)

	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	body := `{"protocol":1,"action":"service.restart","key":"` + key(41) + `","parameters":{"unit":"kv-dract-target.service"},"pad":"` + strings.Repeat("x", MaxRequestBytes+100) + `"}`
	if _, err := conn.Write([]byte(body + "\n")); err != nil {
		t.Fatalf("send: %v", err)
	}
	var answer Response
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if answer.Status != StatusRefused {
		t.Fatalf("answer = %+v", answer)
	}
	if len(host.Calls()) != 0 {
		t.Fatalf("the host was asked to do %v", host.Calls())
	}
}

// journalLines reads the actuator's journal as a list of objects.
func journalLines(t *testing.T, state string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(state, journalName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read journal: %v", err)
	}
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("journal line %q: %v", line, err)
		}
		lines = append(lines, entry)
	}
	return lines
}
