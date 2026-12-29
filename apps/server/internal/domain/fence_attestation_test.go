package domain

import (
	"strings"
	"testing"
	"time"
)

func word(by, state string, at time.Time) FenceAttestation {
	return FenceAttestation{
		ID: "fa-" + by, RunID: "run-1", NodeID: "node-01", By: by,
		State: state, Method: AttestAtTheRack, Checked: "the power light is out and the fans have stopped",
		At: at, ExpiresAt: at.Add(FenceAttestationValidity),
	}
}

// Two different people who each looked at the server is what a person's word
// amounts to. It is attested, which is not proven, and every record says so.
func TestTwoDifferentPeopleMakeAnAttestationAndItIsNeverProof(t *testing.T) {
	now := fenceNow
	verdict := ReadFenceAttestations([]FenceAttestation{
		word("kim", AttestStateOff, now.Add(-5*time.Minute)),
		word("lee", AttestStateOff, now.Add(-time.Minute)),
	}, "run-1", "node-01", now)
	if !verdict.Attested {
		t.Fatalf("two people did not make an attestation: %s", verdict.Words)
	}
	if verdict.Proven {
		t.Fatal("an attestation reads as proven")
	}
	if len(verdict.By) != 2 || verdict.By[0] != "kim" || verdict.By[1] != "lee" {
		t.Fatalf("by = %v", verdict.By)
	}
	if !strings.Contains(verdict.Words, "attested") || !strings.Contains(verdict.Words, "not proven") {
		t.Fatalf("words = %q; the sentence has to say attested and not proven", verdict.Words)
	}
	// It runs out when the first of the two does, not when the last does: the
	// pair is only as fresh as its oldest half.
	if !verdict.ExpiresAt.Equal(now.Add(-5 * time.Minute).Add(FenceAttestationValidity)) {
		t.Fatalf("expires at %s, want the first word's expiry", verdict.ExpiresAt)
	}
}

// One person attesting twice is one person. This is the case the whole rule
// exists for: a single operator must not be able to clear a fence alone.
func TestOnePersonAttestingTwiceIsStillOnePerson(t *testing.T) {
	now := fenceNow
	first := word("kim", AttestStateOff, now.Add(-5*time.Minute))
	second := word("kim", AttestStateIsolated, now.Add(-time.Minute))
	second.ID = "fa-kim-2"
	verdict := ReadFenceAttestations([]FenceAttestation{first, second}, "run-1", "node-01", now)
	if verdict.Attested {
		t.Fatal("one person attesting twice made an attestation")
	}
	if !strings.Contains(verdict.Words, "one person") && !strings.Contains(verdict.Words, "1 of the 2") {
		t.Fatalf("words = %q; it does not say how many people have attested", verdict.Words)
	}
}

// A word given about another run, or another server, is not a word about this
// one. An attestation that could be reused is an attestation that proves
// nothing on the day it is used.
func TestAWordGivenAboutAnotherRunOrAnotherServerDoesNotCount(t *testing.T) {
	now := fenceNow
	elsewhere := word("lee", AttestStateOff, now)
	elsewhere.RunID = "run-2"
	otherNode := word("park", AttestStateOff, now)
	otherNode.NodeID = "node-02"
	verdict := ReadFenceAttestations([]FenceAttestation{
		word("kim", AttestStateOff, now),
		elsewhere,
		otherNode,
	}, "run-1", "node-01", now)
	if verdict.Attested {
		t.Fatalf("a word from another run or another server counted: %v", verdict.By)
	}
	if len(verdict.By) != 1 || verdict.By[0] != "kim" {
		t.Fatalf("by = %v, want only the word about this run and this server", verdict.By)
	}
}

// A word runs out. A server somebody looked at an hour ago is a server nobody
// has looked at.
func TestAWordThatHasRunOutDoesNotCount(t *testing.T) {
	now := fenceNow
	stale := word("kim", AttestStateOff, now.Add(-2*FenceAttestationValidity))
	verdict := ReadFenceAttestations([]FenceAttestation{stale, word("lee", AttestStateOff, now)}, "run-1", "node-01", now)
	if verdict.Attested {
		t.Fatalf("an expired word counted: %v", verdict.By)
	}
	if !mentions(verdict.Expired, "kim") {
		t.Fatalf("expired = %v; the record does not say whose word ran out", verdict.Expired)
	}
}

// Off and isolated both mean the server cannot write, so a pair that says one
// of each is a pair. The sentence says which person said which, because they
// are different checks and an auditor reads both.
func TestOffAndIsolatedAreBothAnswersAndTheRecordSaysWhichWasGiven(t *testing.T) {
	now := fenceNow
	off := word("kim", AttestStateOff, now)
	isolated := word("lee", AttestStateIsolated, now)
	isolated.Method = AttestSwitchPort
	isolated.Checked = "the switch ports are shut and the storage zoning is removed"
	verdict := ReadFenceAttestations([]FenceAttestation{off, isolated}, "run-1", "node-01", now)
	if !verdict.Attested {
		t.Fatalf("a pair saying off and isolated was refused: %s", verdict.Words)
	}
	if !strings.Contains(verdict.Words, "off") || !strings.Contains(verdict.Words, "isolated") {
		t.Fatalf("words = %q; it does not say what each person said", verdict.Words)
	}
}

// Nobody has said anything, which is the state every run starts in.
func TestNoWordsAtAllIsNotAnAttestation(t *testing.T) {
	verdict := ReadFenceAttestations(nil, "run-1", "node-01", fenceNow)
	if verdict.Attested || verdict.Proven {
		t.Fatalf("verdict = %+v", verdict)
	}
	if !strings.Contains(verdict.Words, "nobody") {
		t.Fatalf("words = %q", verdict.Words)
	}
}

// What a person may say they checked, and how. Both are closed lists, so a
// record cannot carry a method nobody can read back.
func TestWhatAPersonMaySayIsAClosedList(t *testing.T) {
	for _, state := range []string{AttestStateOff, AttestStateIsolated} {
		if !AttestStateAllowed(state) {
			t.Errorf("%q is not an allowed state", state)
		}
	}
	for _, state := range []string{"", "fenced", "down", "probably off", "*"} {
		if AttestStateAllowed(state) {
			t.Errorf("%q is allowed as a state", state)
		}
	}
	for _, method := range AttestMethods() {
		if !AttestMethodAllowed(method) {
			t.Errorf("%q is listed and not allowed", method)
		}
	}
	for _, method := range []string{"", "i just know", "ssh", "*"} {
		if AttestMethodAllowed(method) {
			t.Errorf("%q is allowed as a method", method)
		}
	}
}
