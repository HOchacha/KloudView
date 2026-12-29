package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func controllerRecord(nodeID string) domain.PowerController {
	return domain.PowerController{
		NodeID: nodeID, Kind: domain.ControllerRedfish, Address: "192.0.2.10:443",
		Verify: domain.PowerVerifyCA, CARef: "bmc-ca", ServerName: "bmc.example.com",
		CredentialRef: "bmc-seoul", UpdatedBy: "admin", UpdatedAt: time.Now().UTC(),
	}
}

func word(by string, at time.Time) domain.FenceAttestation {
	return domain.FenceAttestation{
		ID: "attest-" + by, RunID: "run-1", NodeID: "node-01",
		State: domain.AttestStateOff, Method: domain.AttestPDU, Checked: "outlet 14 reads 0 W",
		By: by, At: at, ExpiresAt: at.Add(domain.FenceAttestationValidity),
	}
}

// A controller survives a restart, because the day it is wanted is the day
// nobody has time to write one down.
func TestAPowerControllerSurvivesARestart(t *testing.T) {
	memory := NewMemory()
	memory.PutPowerController(controllerRecord("node-01"))

	path := filepath.Join(t.TempDir(), "state.json")
	if err := memory.Save(path); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	controller, ok := restored.PowerController("node-01")
	if !ok {
		t.Fatal("the controller is gone")
	}
	if controller.Address != "192.0.2.10:443" || controller.CredentialRef != "bmc-seoul" || controller.Verify != domain.PowerVerifyCA {
		t.Fatalf("controller = %+v", controller)
	}
	// The record names its credential and holds nothing of it. This document
	// goes to the recovery site, into every backup, and out of the
	// configuration export, so what it carries about a controller is the whole
	// question of where a controller's login may be kept.
	document, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	text := string(document)
	if !strings.Contains(text, `"credentialRef":"bmc-seoul"`) {
		t.Fatalf("the document does not name the credential: %s", text)
	}
	for _, field := range []string{"password", "username", "secret", "privateKey"} {
		if strings.Contains(strings.ToLower(text), `"`+strings.ToLower(field)+`"`) {
			t.Fatalf("the state document has a %q field: %s", field, text)
		}
	}
}

// The one invariant a restart could break: two people's word is two people's
// word, and one person's word stays one person's, however the document is
// written and read back. The key holds who gave it, which is what makes that
// true rather than hoped for.
func TestTwoPeoplesWordSurvivesARestartAndIsStillTwoPeople(t *testing.T) {
	now := time.Now().UTC()
	memory := NewMemory()
	memory.PutFenceAttestation(word("alice", now.Add(-time.Minute)))
	memory.PutFenceAttestation(word("bob", now))

	path := filepath.Join(t.TempDir(), "state.json")
	if err := memory.Save(path); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	items := restored.FenceAttestations("run-1", "node-01")
	if len(items) != 2 {
		t.Fatalf("%d words came back", len(items))
	}
	verdict := domain.ReadFenceAttestations(items, "run-1", "node-01", now)
	if !verdict.Attested || verdict.Proven {
		t.Fatalf("verdict = %+v", verdict)
	}
	if len(verdict.By) != 2 {
		t.Fatalf("by = %v", verdict.By)
	}
	// And the expiry is the earlier of the two, because a pair is only as
	// fresh as its oldest half.
	if !verdict.ExpiresAt.Equal(items[0].ExpiresAt) {
		t.Fatalf("expiresAt = %s, want the older word's %s", verdict.ExpiresAt, items[0].ExpiresAt)
	}
}

// The same restart with one person who said it twice. A document that turned
// that into a pair would let one person fence a server alone, which is the
// whole thing this guards against.
func TestOnePersonsTwoWordsSurviveARestartAsOnePerson(t *testing.T) {
	now := time.Now().UTC()
	memory := NewMemory()
	memory.PutFenceAttestation(word("alice", now.Add(-time.Minute)))
	second := word("alice", now)
	second.ID = "attest-alice-again"
	second.Method = domain.AttestAtTheRack
	memory.PutFenceAttestation(second)

	path := filepath.Join(t.TempDir(), "state.json")
	if err := memory.Save(path); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	items := restored.FenceAttestations("run-1", "node-01")
	if len(items) != 1 {
		t.Fatalf("%d words came back from one person: %+v", len(items), items)
	}
	if items[0].Method != domain.AttestAtTheRack {
		t.Fatalf("the earlier word won: %+v", items[0])
	}
	if verdict := domain.ReadFenceAttestations(items, "run-1", "node-01", now); verdict.Attested {
		t.Fatalf("one person became a pair across a restart: %+v", verdict)
	}
}

// What has been tried on a server's power is recent history and is deliberately
// not persisted: the audit log is the record, and it is a committing table. This
// says so, so that starting to persist it is a decision somebody makes on
// purpose rather than a line nobody noticed.
func TestWhatWasTriedOnAServersPowerIsNotCarriedAcrossARestart(t *testing.T) {
	memory := NewMemory()
	memory.PutPowerController(controllerRecord("node-01"))
	memory.PutFenceAttempt(domain.FenceAttempt{
		ID: "fence-1", NodeID: "node-01", Action: domain.PowerActionOff,
		Outcome: domain.FenceProven, StartedAt: time.Now().UTC(),
	})
	if len(memory.FenceAttempts("node-01")) != 1 {
		t.Fatal("the attempt was not kept at all")
	}

	path := filepath.Join(t.TempDir(), "state.json")
	if err := memory.Save(path); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	if attempts := restored.FenceAttempts("node-01"); len(attempts) != 0 {
		t.Fatalf("%d attempts crossed the restart; the audit log is the record", len(attempts))
	}
	if _, ok := restored.PowerController("node-01"); !ok {
		t.Fatal("the controller should have survived even though the attempts did not")
	}
}

// A server that has been up for months must not keep a word anybody could
// mistake for a live one.
func TestAWordThatHasRunOutIsDropped(t *testing.T) {
	now := time.Now().UTC()
	memory := NewMemory()
	memory.PutFenceAttestation(word("alice", now.Add(-2*domain.FenceAttestationValidity)))
	memory.PutFenceAttestation(word("bob", now))

	if dropped := memory.PruneFenceAttestations(now); dropped != 1 {
		t.Fatalf("%d words were dropped, want 1", dropped)
	}
	items := memory.FenceAttestations("run-1", "node-01")
	if len(items) != 1 || items[0].By != "bob" {
		t.Fatalf("items = %+v", items)
	}
}

// A controller that is taken away is taken away, and taking away one that was
// never there says so rather than reporting success.
func TestAControllerCanBeTakenAway(t *testing.T) {
	memory := NewMemory()
	memory.PutPowerController(controllerRecord("node-01"))
	if err := memory.DeletePowerController("node-01"); err != nil {
		t.Fatal(err)
	}
	if _, ok := memory.PowerController("node-01"); ok {
		t.Fatal("the controller is still there")
	}
	if err := memory.DeletePowerController("node-01"); err == nil {
		t.Fatal("deleting a controller that is not there reported success")
	}
	if controllers := memory.ListPowerControllers(); len(controllers) != 0 {
		t.Fatalf("controllers = %+v", controllers)
	}
}
