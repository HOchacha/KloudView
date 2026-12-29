package actuator

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a power cut must not be able to lose.
//
// These tests hold the mechanism rather than a behaviour, and that is
// deliberate: durability has nothing to observe short of cutting the power to
// the machine. What can be observed is that the bytes were synced and that the
// directory holding them was synced too, before the unit was touched. Those
// two are the whole of the promise, so those two are what is asserted.

// syncWatch records what was synced and in which order, and puts the real
// syncs back when the test ends.
type syncWatch struct {
	mu    sync.Mutex
	files []string
	dirs  []string
	// firstTouch is the first verb the fence ran that changes the host, and
	// touchedAfter how many syncs had already happened by then.
	firstTouch   string
	touchedAfter int
}

func watchSyncs(t *testing.T) *syncWatch {
	t.Helper()
	watch := &syncWatch{}
	previousFile, previousDir := syncFile, syncDirectory
	syncFile = func(file *os.File) error {
		watch.mu.Lock()
		watch.files = append(watch.files, file.Name())
		watch.mu.Unlock()
		return previousFile(file)
	}
	syncDirectory = func(dir string) error {
		watch.mu.Lock()
		watch.dirs = append(watch.dirs, dir)
		watch.mu.Unlock()
		return previousDir(dir)
	}
	t.Cleanup(func() { syncFile, syncDirectory = previousFile, previousDir })
	return watch
}

func (w *syncWatch) syncedFile(suffix string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.files, func(name string) bool { return strings.HasSuffix(name, suffix) })
}

func (w *syncWatch) syncedDir(dir string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Contains(w.dirs, dir)
}

// The record of what a fence is about to change is synced, and so is the
// directory it is renamed into. A fence is followed by the power being cut,
// and a record that was only written is a unit masked with nothing to say who
// masked it.
func TestTheFenceRecordAndItsDirectoryAreSynced(t *testing.T) {
	watch := watchSyncs(t)
	dir := filepath.Join(t.TempDir(), "fenced")
	store := &fenceStore{dir: dir}

	if err := store.put(FenceRecord{Unit: "kv-dract-target.service", At: "2026-12-29T00:00:00Z"}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if !watch.syncedFile("kv-dract-target.service.json.tmp") {
		t.Errorf("the record was written and never synced: %v", watch.files)
	}
	if !watch.syncedDir(dir) {
		t.Errorf("the rename was not followed by a sync of %s: %v", dir, watch.dirs)
	}
	// And nothing half-written is left where the next read would find it.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("%s was left behind", entry.Name())
		}
	}
	if _, held := store.get("kv-dract-target.service"); !held {
		t.Error("the record does not read back")
	}
}

// The journal's line goes to disk before the host is touched, directory entry
// and all. The begin line is the only account of an action that a crash can
// interrupt, so a line that is merely buffered is a line that is not there.
func TestTheJournalLineAndItsDirectoryAreSynced(t *testing.T) {
	watch := watchSyncs(t)
	dir := t.TempDir()
	book := &journal{path: filepath.Join(dir, journalName), now: time.Now}

	if err := book.write(Request{Action: ActionServiceFence, Key: "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0"}, "begin", Response{}, "abc"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !watch.syncedFile(journalName) {
		t.Errorf("the journal line was written and never synced: %v", watch.files)
	}
	if !watch.syncedDir(dir) {
		t.Errorf("the journal's directory was not synced, so the file itself may not survive a power cut: %v", watch.dirs)
	}
}

// The whole order, on one fence: the record is on disk, synced, before
// anything touches the unit. A record written after the mask is a record that
// a crash in between leaves missing for exactly the unit that is now held.
func TestTheRecordIsSyncedBeforeTheUnitIsTouched(t *testing.T) {
	watch := watchSyncs(t)
	systemd := newFakeSystemd()
	systemd.add("kv-dract-target.service", nil)
	host, root := testHostOps(t, systemd)

	// The first thing the fake is asked to change tells us when the host was
	// first touched; every sync up to then happened before it.
	systemd.before = func(verb string) {
		if verb != "show" {
			watch.mu.Lock()
			defer watch.mu.Unlock()
			if watch.firstTouch == "" {
				watch.firstTouch = verb
				watch.touchedAfter = len(watch.files)
			}
		}
	}
	if _, err := host.ServiceFence(context.Background(), declaredUnit("kv-dract-target.service")); err != nil {
		t.Fatalf("fence: %v", err)
	}
	if watch.firstTouch == "" {
		t.Fatal("the fence never touched the unit")
	}
	if watch.touchedAfter == 0 {
		t.Fatalf("the unit was %sed before anything was synced", watch.firstTouch)
	}
	if !watch.syncedDir(filepath.Join(root, fenceName)) {
		t.Errorf("the record's directory was never synced: %v", watch.dirs)
	}
}
