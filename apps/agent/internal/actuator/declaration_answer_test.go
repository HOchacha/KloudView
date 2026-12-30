package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the server is told about a host's declaration, and what it must never
// be told. The answer exists so a failover plan can say, before the night it
// matters, that the promote it would send is refused on the host; it must do
// that without handing anyone the contents of a root-owned file the agent
// itself cannot read.

// declarationRequest is the read as the agent sends it: no key, no parameters,
// nothing to undo.
func declarationRequest() Request {
	return Request{Protocol: Protocol, Action: ActionDeclarationRead}
}

// answerFor is the declaration answer of one actuator, insisted on.
func answerFor(t *testing.T, act *Actuator) Summary {
	t.Helper()
	answer := ask(t, act, declarationRequest())
	if answer.Status != StatusSucceeded {
		t.Fatalf("status = %q (%s)", answer.Status, answer.Reason)
	}
	if answer.Declared == nil {
		t.Fatal("the answer carries no declaration")
	}
	return *answer.Declared
}

func (s Summary) service(t *testing.T, unit string) SummaryService {
	t.Helper()
	for _, service := range s.Services {
		if service.Unit == unit {
			return service
		}
	}
	t.Fatalf("the answer does not name %s: %+v", unit, s.Services)
	return SummaryService{}
}

// The answer names every declared unit with the verbs it allows, which hold a
// fence of it would get, and the names of the declared clusters and addresses.
// That is what a plan checks a step against.
func TestTheDeclarationAnswerNamesWhatIsDeclared(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.holds = map[string]UnitHold{
		"kv-dract-target.service": {Asked: true, Plan: []string{HoldMask, HoldControlMask}},
	}
	declared := answerFor(t, act)

	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	if declared.Digest == "" {
		t.Error("the answer carries no digest, so nobody can see that the file changed")
	}
	target := declared.service(t, "kv-dract-target.service")
	if strings.Join(target.Verbs, ",") != "restart,start,fence" {
		t.Errorf("verbs = %v", target.Verbs)
	}
	if target.Hold != HoldMask {
		t.Errorf("hold = %q, want %q", target.Hold, HoldMask)
	}
	if target.CannotHold {
		t.Errorf("a unit that can be held says it cannot: %+v", target)
	}
	// A unit declared without a fence gets no hold: there is no fence of it to
	// describe, and a hold said about one would read as a fence it allows.
	plain := declared.service(t, "kv-dract-plain.service")
	if plain.Hold != "" || plain.CannotHold {
		t.Errorf("a unit with no fence carries a hold: %+v", plain)
	}
	if len(host.holdsAsked) != 1 || host.holdsAsked[0] != "kv-dract-target.service" {
		t.Errorf("systemd was asked about %v, want the fenceable unit only", host.holdsAsked)
	}
	if strings.Join(declared.Clusters, ",") != "pg-main" {
		t.Errorf("clusters = %v", declared.Clusters)
	}
	if strings.Join(declared.Addresses, ",") != "pg-vip" {
		t.Errorf("addresses = %v", declared.Addresses)
	}
}

// The redaction is the point. The declaration holds a password file, a socket
// directory, a system identifier, an address and a port, and none of them may
// reach the server: a reader of this answer must not be able to rebuild the
// file from it. The answer carries declared names, verbs, the hold and the
// digest, and nothing that looks like a path at all.
func TestTheDeclarationAnswerCarriesNothingFromTheFile(t *testing.T) {
	act, host, _ := testActuator(t, `{"version":1,
	 "services":[{"unit":"ledger-db.service","restart":true,"fence":true,"ports":[5432,9187]}],
	 "postgres":[{"cluster":"pg-main","systemIdentifier":"7312345678901234567",
	   "socketDir":"/var/run/postgresql","user":"kv_promote","passwordFile":"/etc/kloudview/pgpass"}],
	 "vips":[{"name":"pg-vip","address":"192.0.2.50/24","interface":"eth0"}]}`)
	host.holds = map[string]UnitHold{"ledger-db.service": {
		Asked: true, Plan: []string{HoldControlMask},
		Fragment: "/etc/systemd/system/ledger-db.service", Id: "ledger-db.service",
	}}

	answer := ask(t, act, declarationRequest())
	raw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(raw)
	for _, secret := range []string{
		"7312345678901234567", "/var/run/postgresql", "pgpass", "kv_promote",
		"192.0.2.50", "eth0", "5432", "9187", "/etc/systemd/system",
	} {
		if strings.Contains(wire, secret) {
			t.Errorf("the answer carries %q, which is in the declaration or on the host: %s", secret, wire)
		}
	}
	// Nothing in this answer is a path, so nothing in it can be one. The
	// declared names, the verbs and the hold kinds hold no separator, which is
	// what makes the whole answer checkable with one assertion.
	if strings.Contains(wire, "/") {
		t.Errorf("the answer carries a path separator: %s", wire)
	}
	// And it still says the useful thing.
	if declared := *answer.Declared; declared.service(t, "ledger-db.service").Hold != HoldControlMask {
		t.Errorf("the answer redacted the hold away too: %+v", declared)
	}
}

// A unit declared for fencing that systemd cannot hold is named as such, with
// why and what would fix it. That is the one answer an operator can act on
// before a recovery rather than during one.
func TestTheDeclarationAnswerSaysAUnitCannotBeHeld(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.holds = map[string]UnitHold{"kv-dract-target.service": {
		Asked: true, Id: "kv-dract-real.service", Fragment: "/usr/lib/systemd/system/kv-dract-target.service",
		Obstacle: "systemd calls this unit kv-dract-real.service, and a hold put on kv-dract-target.service would leave kv-dract-real.service startable",
		Remedy:   "declare kv-dract-real.service instead",
	}}
	target := answerFor(t, act).service(t, "kv-dract-target.service")
	if !target.CannotHold {
		t.Fatalf("a unit that cannot be held says nothing about it: %+v", target)
	}
	if target.Hold != "" {
		t.Errorf("a unit that cannot be held names a hold %q", target.Hold)
	}
	if !strings.Contains(target.Reason, "kv-dract-real.service") {
		t.Errorf("reason = %q, want the name systemd answers about", target.Reason)
	}
	if !strings.Contains(target.Remedy, "declare kv-dract-real.service instead") {
		t.Errorf("remedy = %q, want what the operator should change", target.Remedy)
	}
}

// systemd could not be asked. Nothing is claimed about the unit: a reading
// that could not be taken is not a reading that found a problem, and a reader
// that took the silence for a refusal would send an operator to fix a file
// that is already right.
func TestAUnitSystemdCouldNotBeAskedAboutClaimsNothing(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.holds = map[string]UnitHold{"kv-dract-target.service": {}}
	target := answerFor(t, act).service(t, "kv-dract-target.service")
	if target.Hold != "" || target.CannotHold || target.Reason != "" {
		t.Errorf("a unit systemd was not asked about carries an answer: %+v", target)
	}
	if !target.Allows(VerbFence) {
		t.Errorf("the declared verbs went missing with the hold: %v", target.Verbs)
	}
}

// A declaration the actuator would not read says which of the five states it
// is in and what to do, and still carries no part of the file. The loader's
// own reason quotes it -- an address it could not parse, a mode, a path -- so
// the reason that travels is the one sentence per state instead.
func TestADeclarationThatWasNotReadSaysWhyWithoutQuotingIt(t *testing.T) {
	act, _, _ := testActuator(t, `{"version":1,"vips":[{"name":"pg-vip","address":"not-an-address","interface":"eth0"}]}`)
	declared := answerFor(t, act)
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
	if declared.Reason == "" {
		t.Error("a declaration that allows nothing says nothing about why")
	}
	if strings.Contains(declared.Reason, "not-an-address") {
		t.Errorf("the reason quotes the file: %s", declared.Reason)
	}
	// The digest still travels: a reader must be able to see that a host's
	// broken declaration has been edited since they last looked.
	if declared.Digest == "" {
		t.Error("a malformed declaration carries no digest")
	}
	if len(declared.Services) != 0 || len(declared.Clusters) != 0 || len(declared.Addresses) != 0 {
		t.Errorf("a declaration that was not read carries entries: %+v", declared)
	}
}

// A host with no declaration at all is the ordinary case, not an error, and it
// is told apart from the four that are.
func TestAMissingDeclarationAnswersMissing(t *testing.T) {
	state := t.TempDir()
	act, err := New(Config{
		StateDir: state, DeclarationPath: filepath.Join(t.TempDir(), "actions.json"),
		Loader: rootOwned(), Host: &fakeHost{}, PeerUID: uint32(os.Getuid()),
	})
	if err != nil {
		t.Fatalf("new actuator: %v", err)
	}
	t.Cleanup(act.Close)
	declared := answerFor(t, act)
	if declared.State != DeclarationMissing {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMissing)
	}
	if declared.Digest != "" {
		t.Errorf("a file that is not there has a digest %q", declared.Digest)
	}
}

// The read changes nothing and records nothing. It carries no idempotency key
// because there is nothing to be idempotent about, it takes no lock because it
// moves nothing, and it writes no journal line because the agent asks for it
// on a cycle and a line per cycle is a journal nobody can read.
func TestADeclarationReadRecordsNothing(t *testing.T) {
	act, host, state := testActuator(t, testDeclaration)
	answerFor(t, act)
	if calls := host.Calls(); len(calls) != 0 {
		t.Errorf("the read asked the host to do %v", calls)
	}
	raw, err := os.ReadFile(filepath.Join(state, journalName))
	if err == nil && strings.Contains(string(raw), ActionDeclarationRead) {
		t.Errorf("the read was journalled: %s", raw)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if act.book.Len() != 0 {
		t.Errorf("the read was recorded in the ledger (%d entries)", act.book.Len())
	}
}

// A unit this actuator is holding stopped right now says so, because a plan
// that is about to fence it is about to find it already down.
func TestTheDeclarationAnswerSaysWhichUnitsAreHeld(t *testing.T) {
	act, host, _ := testActuator(t, testDeclaration)
	host.facts = map[string]string{"outcome": "fenced"}
	if answer := ask(t, act, serviceRequest(ActionServiceFence, "kv-dract-target.service", 7)); answer.Status != StatusSucceeded {
		t.Fatalf("fence -> %s (%s)", answer.Status, answer.Reason)
	}
	// The fake host records nothing in the fence store, so the record is
	// written here: what is under test is that the answer reads it.
	if err := act.fences.put(FenceRecord{Unit: "kv-dract-target.service", Holds: []string{HoldMask}}); err != nil {
		t.Fatal(err)
	}
	declared := answerFor(t, act)
	if !declared.service(t, "kv-dract-target.service").Held {
		t.Error("a unit this actuator is holding down does not say so")
	}
	if declared.service(t, "kv-dract-plain.service").Held {
		t.Error("a unit nothing is holding says it is held")
	}
}

// ---- the agent's side ----

// An actuator built before this read existed refuses it by name. That is
// "nobody has said what this host allows", which is not "this host allows
// nothing": the first is a helper to update and the second is a file to write,
// and a plan that confused them would send an operator to the wrong place. So
// the agent is given an error of its own and no declaration at all.
func TestAnActuatorTooOldToAnswerIsNotReportedAsAllowingNothing(t *testing.T) {
	// The exact answer a build without this action gives.
	old := refused("%q is not an action this actuator carries out; it carries out %v",
		ActionDeclarationRead, []string{ActionServiceRestart, ActionServiceStart})
	client := NewClient("/run/does-not-matter.sock")
	client.dial = func(context.Context) (net.Conn, error) { return answeringConnection(t, old), nil }

	declared, err := client.Declaration(context.Background())
	var notAnswered NotAnswered
	if !errors.As(err, &notAnswered) {
		t.Fatalf("err = %v (%T), want NotAnswered", err, err)
	}
	if declared.State != "" {
		t.Fatalf("state = %q; a helper that did not answer must not read as a declaration", declared.State)
	}
	for _, wrong := range []string{DeclarationMissing, DeclarationMalformed, DeclarationUnsafe, DeclarationTooLarge} {
		if declared.State == wrong {
			t.Fatalf("a helper that did not answer reads as %q", wrong)
		}
	}
	// And the error says what to do about it.
	if !strings.Contains(err.Error(), "actuator") {
		t.Errorf("the error does not name what to update: %s", err)
	}
}

// A helper that cannot be reached at all is the same kind of silence.
func TestAnActuatorThatCannotBeReachedIsNotReportedAsAllowingNothing(t *testing.T) {
	client := NewClient("/run/kv-dract-nothing-here.sock")
	client.dial = func(context.Context) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: errors.New("no such file or directory")}
	}
	declared, err := client.Declaration(context.Background())
	var notAnswered NotAnswered
	if !errors.As(err, &notAnswered) {
		t.Fatalf("err = %v (%T), want NotAnswered", err, err)
	}
	if declared.State != "" {
		t.Fatalf("state = %q, want nothing said", declared.State)
	}
}

// The ordinary case: the helper answers and the agent has something to report.
func TestTheClientReadsTheDeclarationAnswer(t *testing.T) {
	answer := Response{Protocol: Protocol, Status: StatusSucceeded, Declared: &Summary{
		State: DeclarationRead, Digest: "9b1d4e2f7a0c8351",
		Services:  []SummaryService{{Unit: "ledger-db.service", Verbs: []string{VerbRestart, VerbFence}, Hold: HoldMask}},
		Clusters:  []string{"pg-main"},
		Addresses: []string{"pg-vip"},
	}}
	client := NewClient("/run/does-not-matter.sock")
	client.dial = func(context.Context) (net.Conn, error) { return answeringConnection(t, answer), nil }

	declared, err := client.Declaration(context.Background())
	if err != nil {
		t.Fatalf("declaration: %v", err)
	}
	if declared.State != DeclarationRead || declared.Digest != "9b1d4e2f7a0c8351" {
		t.Fatalf("declared = %+v", declared)
	}
	if len(declared.Services) != 1 || declared.Services[0].Hold != HoldMask {
		t.Fatalf("services = %+v", declared.Services)
	}
}
