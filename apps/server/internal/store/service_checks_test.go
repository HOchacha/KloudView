package store

import (
	"errors"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A check is what a person wrote down about one service, so it has to come
// back after a restart exactly as it was written. The credential it names is
// a reference; the credential itself is never in this document, which is why
// a check may ride it at all.
func TestAServiceCheckSurvivesARestart(t *testing.T) {
	memory := NewMemory()
	written := memory.PutServiceCheck(domain.ServiceCheck{
		ID: "sc-1", NodeID: "node-01", Service: "postgresql", Name: "accepts writes",
		Kind: domain.ServiceCheckPostgreSQL, Address: "192.0.2.10", Port: 5432, TimeoutSeconds: 5,
		Database: &domain.DatabaseServiceCheck{Database: "core", CredentialRef: "db-login"},
	})
	state, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	read, ok := restored.ServiceCheck("sc-1")
	if !ok {
		t.Fatal("the check did not survive")
	}
	if read.Address != written.Address || read.Port != written.Port || !read.UpdatedAt.Equal(written.UpdatedAt) {
		t.Fatalf("restored = %+v, written = %+v", read, written)
	}
	if read.Database == nil || read.Database.CredentialRef != "db-login" {
		t.Fatalf("restored database = %+v", read.Database)
	}
}

// A state document written before checks existed restores without one, and the
// first check written to it still lands.
func TestAStateDocumentWithNoChecksRestores(t *testing.T) {
	memory := NewMemory()
	memory.PutGroup(domain.Group{ID: "rack-01", Name: "Rack 01", Type: "rack"})
	state, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(state)
	if err != nil {
		t.Fatal(err)
	}
	if checks := restored.ServiceChecks(); len(checks) != 0 {
		t.Fatalf("a document with no checks restored %d", len(checks))
	}
	restored.PutServiceCheck(domain.ServiceCheck{ID: "sc-1", NodeID: "node-01", Service: "redis", Name: "port", Kind: domain.ServiceCheckTCP})
	if _, ok := restored.ServiceCheck("sc-1"); !ok {
		t.Fatal("the first check written after a restore is not there")
	}
}

// A service's checks are found in one lookup, which is the question the
// console and a recovery procedure both ask.
func TestOneServicesChecksAreFoundTogether(t *testing.T) {
	memory := NewMemory()
	for _, check := range []domain.ServiceCheck{
		{ID: "sc-1", NodeID: "node-01", Service: "postgresql", Name: "b", Kind: domain.ServiceCheckTCP},
		{ID: "sc-2", NodeID: "node-01", Service: "postgresql", Name: "a", Kind: domain.ServiceCheckTCP},
		{ID: "sc-3", NodeID: "node-01", Service: "redis", Name: "a", Kind: domain.ServiceCheckTCP},
		{ID: "sc-4", NodeID: "node-02", Service: "postgresql", Name: "a", Kind: domain.ServiceCheckTCP},
	} {
		memory.PutServiceCheck(check)
	}
	found := memory.ServiceChecksOf("node-01", "postgresql")
	if len(found) != 2 {
		t.Fatalf("found %d of one service's checks", len(found))
	}
	// In a fixed order, so two reads of a list agree.
	if found[0].Name != "a" || found[1].Name != "b" {
		t.Fatalf("found %s then %s", found[0].Name, found[1].Name)
	}
	if all := memory.ServiceChecks(); len(all) != 4 {
		t.Fatalf("the fleet has %d checks", len(all))
	}
}

// A check written over a check somebody else already changed is refused, so
// two consoles editing one check do not write over each other.
func TestAServiceCheckEditedFromAStaleReadIsRefused(t *testing.T) {
	memory := NewMemory()
	written := memory.PutServiceCheck(domain.ServiceCheck{ID: "sc-1", NodeID: "node-01", Service: "redis", Name: "port", Kind: domain.ServiceCheckTCP, Port: 6379})
	stale := written.UpdatedAt.Add(-1)
	if _, err := memory.UpdateServiceCheck(written, stale); !errors.Is(err, ErrChanged) {
		t.Fatalf("a stale edit = %v", err)
	}
	written.Port = 6380
	updated, err := memory.UpdateServiceCheck(written, written.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Port != 6380 || !updated.CreatedAt.Equal(written.CreatedAt) {
		t.Fatalf("updated = %+v", updated)
	}
	if err := memory.DeleteServiceCheck("sc-1"); err != nil {
		t.Fatal(err)
	}
	if err := memory.DeleteServiceCheck("sc-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice = %v", err)
	}
}
