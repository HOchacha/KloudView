package actuator

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// A fence has to be undoable exactly, and only exactly. The one thing an
// unfence must never do is put a unit back into a state a person chose: an
// operator who masked a service last week has said something, and a recovery
// that quietly unmasks it has overruled them.
//
// So a fence writes down what the unit's state was before it touched it, and
// what of that it changed. An unfence reads that record and puts back only
// what the fence itself did. A unit that was already masked is recorded as
// such, the fence leaves the mask alone, and the unfence leaves it alone too.

// FenceRecord is what one fence changed, kept so an unfence can put back
// exactly that and nothing else.
type FenceRecord struct {
	Unit string `json:"unit"`
	At   string `json:"at"`
	// UnitFileState as systemd reported it before the fence: enabled,
	// disabled, static, masked, and so on.
	WasUnitFileState string `json:"wasUnitFileState"`
	// WasMasked is whether a person had already masked it. When true the
	// fence masked nothing and the unfence unmasks nothing.
	WasMasked bool `json:"wasMasked"`
	// MaskedByUs is whether this fence is what put the mask there. It is the
	// only thing an unfence removes.
	MaskedByUs bool `json:"maskedByUs"`
	// WasFragmentPath is the file systemd loaded before the fence, which is
	// what says whether a mask could be made at all.
	WasFragmentPath string `json:"wasFragmentPath,omitempty"`
	RunID           string `json:"runId,omitempty"`
	StepID          string `json:"stepId,omitempty"`
}

// fenceStore is the directory of fence records, one file per unit. A unit's
// record is its name, so a fence and its unfence find each other by one open
// rather than a scan, and a crash between the two leaves the record exactly as
// the fence wrote it.
type fenceStore struct{ dir string }

// path is the record file for one unit. A unit name is already held to a shape
// the declaration enforced, so it is a filename and not a path: Base is the
// second lock on that door.
func (s *fenceStore) path(unit string) string {
	return filepath.Join(s.dir, filepath.Base(unit)+".json")
}

// put writes a record before the fence acts, so a kill in the middle leaves
// something an unfence can read. Written to a temporary name, synced, renamed,
// and the directory synced after the rename: a fence is often followed within
// seconds by the power being cut, and a record that reached no further than
// the page cache is a unit masked with nothing to say who masked it.
func (s *fenceStore) put(record FenceRecord) error {
	if err := makeDirDurably(s.dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeDurably(s.path(record.Unit), append(raw, '\n'), 0o600)
}

// get is what a fence of this unit recorded, and false when there is none.
func (s *fenceStore) get(unit string) (FenceRecord, bool) {
	raw, err := os.ReadFile(s.path(unit))
	if err != nil {
		return FenceRecord{}, false
	}
	var record FenceRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		// A record that does not read back is still a record that a fence was
		// here. It is answered as a fence whose details are unknown, because
		// treating it as absent would let an unfence report that there was
		// nothing to undo.
		return FenceRecord{Unit: unit, WasUnitFileState: "unknown", MaskedByUs: true}, true
	}
	return record, true
}

// clear removes the record once the unfence has put the unit back.
func (s *fenceStore) clear(unit string) error {
	err := os.Remove(s.path(unit))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// held lists the units this host still holds down, in a stable order. The
// uninstaller reads it, because a host left with a unit masked and nobody
// told is the worst thing an uninstall can leave behind.
func (s *fenceStore) held() []FenceRecord {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var records []FenceRecord
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			continue
		}
		var record FenceRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			records = append(records, FenceRecord{Unit: entry.Name(), WasUnitFileState: "unknown", MaskedByUs: true})
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Unit < records[j].Unit })
	return records
}

// HeldFences lists the units a host's actuator is holding down, for the
// uninstaller and for `kloudview-actuator actuator check`.
func HeldFences(stateDir string) []FenceRecord {
	if stateDir == "" {
		stateDir = StateDir
	}
	return (&fenceStore{dir: filepath.Join(stateDir, fenceName)}).held()
}

func fenceNow(now func() time.Time) string {
	return now().UTC().Format(time.RFC3339)
}
