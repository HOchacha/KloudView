package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// When the power cannot be cut, or cutting it proved nothing, two different
// people may say the server is off or isolated and what they checked. It is
// never proof, and every screen and record that carries it says so. The
// arithmetic is tested in the domain; this is what the API does with it.

// attestFixture is a run in progress, two people, and a node with no reachable
// controller -- the state this exists for.
type attestFixture struct {
	*engineFixture
	run runView
}

func newAttestFixture(t *testing.T) *attestFixture {
	t.Helper()
	f := newEngineFixture(t)
	run := f.start(f.procedure("high", stepApproval), "alice")
	return &attestFixture{engineFixture: f, run: run}
}

func (f *attestFixture) attest(subject, body string) (int, string) {
	f.t.Helper()
	return send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+f.run.ID+"/fence-attestations", subject, "", body))
}

// word is one person's attestation about the node this run is working on.
func word(state, method, checked string) string {
	return fmt.Sprintf(`{"nodeId":%q,"state":%q,"method":%q,"checked":%q}`, engineNode, state, method, checked)
}

func (f *attestFixture) verdict(subject string) fenceAttestationBody {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+f.run.ID+"/fence-attestations?nodeId="+engineNode, subject, "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("reading the attestations = %d %s", code, raw)
	}
	var body fenceAttestationBody
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		f.t.Fatalf("%v in %s", err, raw)
	}
	return body
}

// Two different people, each with what they checked. The answer says attested
// and says, in words, that it is not proof.
func TestTwoPeopleMayAttestAndTheAnswerNeverCallsItProof(t *testing.T) {
	f := newAttestFixture(t)
	if code, raw := f.attest("alice", word("off", "pdu", "PDU outlet 14 in rack B7 reads 0 W and its breaker is open")); code != http.StatusCreated {
		t.Fatalf("alice = %d %s", code, raw)
	}
	before := f.verdict("alice")
	if before.Attested {
		t.Fatalf("one person's word was taken as an attestation: %+v", before)
	}
	if !strings.Contains(before.Words, "one") && !strings.Contains(before.Words, "second") {
		t.Fatalf("words = %q; a reader is not told what is missing", before.Words)
	}

	if code, raw := f.attest("bob", word("off", "at-the-rack", "the chassis lights are out and the PSU fans are stopped")); code != http.StatusCreated {
		t.Fatalf("bob = %d %s", code, raw)
	}
	after := f.verdict("alice")
	if !after.Attested {
		t.Fatalf("two people's word was not an attestation: %+v", after)
	}
	if after.Proven {
		t.Fatal("an attestation was reported as proven")
	}
	if !strings.Contains(after.Words, "attested") || !strings.Contains(after.Words, "not proven") {
		t.Fatalf("words = %q; it does not read differently from a proven fence", after.Words)
	}
	if len(after.By) != 2 {
		t.Fatalf("by = %v", after.By)
	}
	// A reader has to be able to see when it stops counting without working it
	// out from a duration.
	if after.ExpiresAt.IsZero() || after.ExpiresAt.After(time.Now().UTC().Add(domain.FenceAttestationValidity+time.Minute)) {
		t.Fatalf("expiresAt = %s", after.ExpiresAt)
	}
}

// One person twice is one person. Saying it again at the rack does not make a
// second person, and the API says so rather than counting it.
func TestOnePersonAttestingTwiceIsStillOnePerson(t *testing.T) {
	f := newAttestFixture(t)
	if code, _ := f.attest("alice", word("off", "pdu", "outlet 14 reads 0 W")); code != http.StatusCreated {
		t.Fatal("the first word was refused")
	}
	code, raw := f.attest("alice", word("off", "at-the-rack", "and the lights are out"))
	if code != http.StatusCreated {
		t.Fatalf("alice could not correct her own word: %d %s", code, raw)
	}
	verdict := f.verdict("alice")
	if verdict.Attested {
		t.Fatalf("one person attesting twice was taken as two people: %+v", verdict)
	}
	if len(verdict.By) != 1 || verdict.By[0] != "alice" {
		t.Fatalf("by = %v", verdict.By)
	}
	// The newer word is the one that stands, so a correction is a correction
	// and not a second entry nobody can reconcile.
	if len(verdict.Attestations) != 1 || verdict.Attestations[0].Method != domain.AttestAtTheRack {
		t.Fatalf("attestations = %+v", verdict.Attestations)
	}
}

// A word given during another run does not carry into this one. A server that
// was off an hour ago during last week's test is not off now.
func TestAWordGivenForAnotherRunDoesNotCount(t *testing.T) {
	f := newAttestFixture(t)
	// A second recovery, on a second server, where two people give their word
	// about this run's server. One node carries out one procedure at a time, so
	// the other run has to have a target of its own.
	f.memory.UpsertResource(domain.Resource{ID: "node-two", Name: "node-two", Type: domain.ResourceNode, AgentID: "agent-two"})
	f.memory.UpsertAgent(domain.Agent{ID: "agent-two", NodeID: "node-two", Hostname: "node-two", Status: "online",
		Capabilities: []string{"inventory", "metrics", "services", domain.RunbookCapability, "runbook_safe"}, LastSeenAt: time.Now().UTC()})
	_, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":["node-two"],"reason":"the other gateway is down too"}`, f.procedure("high", stepApproval))))
	other := decodeRun(t, raw)
	for _, who := range []string{"alice", "bob"} {
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+other.ID+"/fence-attestations", who, "",
			word("off", "pdu", "outlet 14 reads 0 W")))
		if code != http.StatusCreated {
			t.Fatalf("%s on the other run = %d %s", who, code, raw)
		}
	}
	if verdict := f.verdict("alice"); verdict.Attested {
		t.Fatalf("another run's words counted for this one: %+v", verdict)
	}
	if !strings.Contains(f.verdict("alice").Words, "nobody") {
		t.Fatalf("words = %q", f.verdict("alice").Words)
	}
}

// A word about another server does not count either, however many people gave
// it.
func TestAWordAboutAnotherServerDoesNotCount(t *testing.T) {
	f := newAttestFixture(t)
	f.memory.UpsertResource(domain.Resource{ID: "node-other", Name: "node-other", Type: domain.ResourceNode, AgentID: "agent-other"})
	for _, who := range []string{"alice", "bob"} {
		body := `{"nodeId":"node-other","state":"off","method":"pdu","checked":"outlet 2 reads 0 W"}`
		if code, raw := f.attest(who, body); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	if verdict := f.verdict("alice"); verdict.Attested {
		t.Fatalf("another server's words counted: %+v", verdict)
	}
}

// A word has an hour of relevance at most, because the server it is about can
// be switched on by somebody who does not know a recovery is running. An
// expired word does not count and the record says whose it was.
func TestAnExpiredWordDoesNotCountAndTheRecordSaysWhose(t *testing.T) {
	f := newAttestFixture(t)
	for _, who := range []string{"alice", "bob"} {
		if code, raw := f.attest(who, word("off", "pdu", "outlet 14 reads 0 W")); code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, code, raw)
		}
	}
	if !f.verdict("alice").Attested {
		t.Fatal("two words were not an attestation")
	}
	// Age alice's word past its validity, as the clock would.
	for _, stored := range f.memory.FenceAttestations(f.run.ID, engineNode) {
		if stored.By != "alice" {
			continue
		}
		stored.At = stored.At.Add(-domain.FenceAttestationValidity - time.Minute)
		stored.ExpiresAt = stored.At.Add(domain.FenceAttestationValidity)
		f.memory.PutFenceAttestation(stored)
	}
	verdict := f.verdict("alice")
	if verdict.Attested {
		t.Fatalf("an expired word still counted: %+v", verdict)
	}
	if len(verdict.Expired) != 1 || !strings.Contains(verdict.Expired[0], "alice") {
		t.Fatalf("expired = %v", verdict.Expired)
	}
	if !strings.Contains(verdict.Words, "alice") {
		t.Fatalf("words = %q; a reader is not told whose word has gone stale", verdict.Words)
	}
}

// What was checked is the whole value of the record, so there is no attesting
// without saying it, and the state and the method are closed lists.
func TestAnAttestationMustSayWhatWasCheckedAndHow(t *testing.T) {
	f := newAttestFixture(t)
	refused := []string{
		word("off", "pdu", ""),
		word("off", "pdu", "  "),
		word("", "pdu", "outlet 14 reads 0 W"),
		word("down", "pdu", "outlet 14 reads 0 W"),
		word("off", "", "outlet 14 reads 0 W"),
		word("off", "i had a look", "outlet 14 reads 0 W"),
		word("off", "pdu", strings.Repeat("x", 4000)),
		`{"state":"off","method":"pdu","checked":"outlet 14 reads 0 W"}`,
		`{"nodeId":"node-nowhere","state":"off","method":"pdu","checked":"outlet 14 reads 0 W"}`,
	}
	for _, body := range refused {
		if code, raw := f.attest("alice", body); code != http.StatusBadRequest && code != http.StatusNotFound {
			t.Errorf("%s was accepted: %d %s", body, code, raw)
		}
	}
	// Both answers the product recognises, and what each means is in the
	// record rather than in the reader's head.
	for _, state := range []string{domain.AttestStateOff, domain.AttestStateIsolated} {
		if code, raw := f.attest("alice", word(state, "storage-fabric", "both fabric ports for this host are administratively down")); code != http.StatusCreated {
			t.Errorf("%s was refused: %d %s", state, code, raw)
		}
	}
}

// Attesting is a grant of its own. Somebody who may read a run may not put
// their name to a server being dead.
func TestAttestingIsAGrantOfItsOwn(t *testing.T) {
	f := newAttestFixture(t)
	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "role-run-reader", Name: "Run reader", Permissions: []access.Permission{
		{Resource: "runbook-runs", Action: "read"}, {Resource: powerFencingResource, Action: powerFencingRead},
		{Resource: "resources", Action: "read"},
	}})
	engine.PutBinding(access.Binding{ID: "binding-run-reader", SubjectID: "dave", RoleID: role.ID, ScopeID: "scope-global"})
	if code, raw := f.attest("dave", word("off", "pdu", "outlet 14 reads 0 W")); code != http.StatusForbidden {
		t.Fatalf("a run reader attested: %d %s", code, raw)
	}
	// And they may still read what other people have attested, because the
	// whole point is that it is on every later screen.
	if verdict := f.verdict("dave"); verdict.Attested {
		t.Fatalf("%+v", verdict)
	}
}

// Every word is audited, with who gave it and what they checked, because this
// is the part of a recovery that rests on a person rather than on a reading.
func TestEveryAttestationIsAudited(t *testing.T) {
	f := newAttestFixture(t)
	if code, raw := f.attest("alice", word("isolated", "switch-port", "ports 1/0/14 and 1/0/15 are shut on both switches")); code != http.StatusCreated {
		t.Fatalf("alice = %d %s", code, raw)
	}
	_, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/audit-events?limit=200", "alice", "", ""))
	for _, want := range []string{"fence-attestation", "switch-port", "1/0/14", domain.AttestStateIsolated} {
		if !strings.Contains(raw, want) {
			t.Fatalf("the audit log does not carry %q: %s", want, raw)
		}
	}
}

// A run that has finished takes no more words: an attestation is about a
// recovery that is happening, and one recorded afterwards could only be read
// as covering something that already went wrong.
func TestARunThatHasFinishedTakesNoMoreWords(t *testing.T) {
	f := newAttestFixture(t)
	f.stop(f.run.ID)
	if code, raw := f.attest("alice", word("off", "pdu", "outlet 14 reads 0 W")); code != http.StatusConflict {
		t.Fatalf("a finished run took a word: %d %s", code, raw)
	}
}
