package actuator

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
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

// The ways a unit can be held down, which are the ways an unfence can let one
// go. A record names every one this actuator put on, so a release takes off
// exactly those and nothing a person put there.
const (
	// HoldMask is `systemctl mask`: a symlink to /dev/null at
	// /etc/systemd/system/<unit>, written by PID 1 at this helper's request.
	HoldMask = "mask"
	// HoldControlMask is the same symlink one directory higher in systemd's
	// own load path, at /etc/systemd/system.control/<unit>. That directory is
	// the first entry in the table, above /etc/systemd/system, so it is the
	// one place a mask can still be put for a unit whose own file is already
	// where an ordinary mask would go. systemctl has no verb that writes
	// there, so the actuator writes the symlink and asks systemd to read it.
	HoldControlMask = "control-mask"
	// HoldUnknown is what a record that does not read back is treated as. It
	// is never applied and never removed: a record nobody can read says
	// nothing about whose mask is on the unit.
	HoldUnknown = "unknown"
)

// Holds is every hold this build can put on, in the order a fence tries them.
func Holds() []string { return []string{HoldMask, HoldControlMask} }

// FenceRecord is what one fence changed, kept so an unfence can put back
// exactly that and nothing else.
type FenceRecord struct {
	Unit string `json:"unit"`
	// At is when the first fence of this hold ran, LastAt the most recent, and
	// Fences how many have run since. A fence of a unit this actuator already
	// holds keeps the record it finds and adds to these: the state an unfence
	// restores is the state from before the FIRST fence, and a second fence
	// that overwrote it would record its own mask as the operator's.
	At     string `json:"at"`
	LastAt string `json:"lastAt,omitempty"`
	Fences int    `json:"fences,omitempty"`
	// UnitFileState as systemd reported it before the first fence: enabled,
	// disabled, static, masked, and so on.
	WasUnitFileState string `json:"wasUnitFileState"`
	// WasMasked is whether a person had already masked it before the first
	// fence. When true the unit staying masked after an unfence is right.
	WasMasked bool `json:"wasMasked"`
	// Holds is every hold this actuator has put on this unit, in the order it
	// put them on, and the whole of what an unfence takes off.
	Holds []string `json:"holds,omitempty"`
	// MaskedByUs is whether any of the hold is this actuator's. It is derived
	// from Holds and kept because an operator reads it, in the check, in the
	// uninstaller's lines and at every start.
	MaskedByUs bool `json:"maskedByUs"`
	// WasFragmentPath is the file systemd loaded before the first fence, which
	// is what decides which holds are available.
	WasFragmentPath string `json:"wasFragmentPath,omitempty"`
	RunID           string `json:"runId,omitempty"`
	StepID          string `json:"stepId,omitempty"`
}

// hasHold reports whether this record names one hold.
func (r FenceRecord) hasHold(hold string) bool { return slices.Contains(r.Holds, hold) }

// addHold records one more hold, once. A fence that has to put the hold back
// because somebody took it off adds nothing the record already names.
func (r *FenceRecord) addHold(hold string) {
	if !r.hasHold(hold) {
		r.Holds = append(r.Holds, hold)
	}
	r.MaskedByUs = len(r.Holds) > 0
}

// HoldSummary is what holds this unit down, in the words an operator reads.
func (r FenceRecord) HoldSummary() string {
	switch {
	case r.hasHold(HoldUnknown):
		return "unknown (the record of this fence does not read back)"
	case len(r.Holds) == 0 && r.WasMasked:
		return "none (a person had already masked it)"
	case len(r.Holds) == 0:
		return "none"
	}
	return strings.Join(r.Holds, " and ")
}

// settle fills in a record written by an earlier build of this helper, which
// recorded one boolean where this one records which holds it put on. A host
// fenced before an update still has to be releasable by the update.
func settle(record FenceRecord, unit string) FenceRecord {
	if record.Unit == "" {
		record.Unit = unit
	}
	if record.Fences == 0 {
		// No build that writes Fences writes it as zero, so this is a record
		// from the build that held a unit with `systemctl mask` and nothing
		// else, and said so in MaskedByUs alone.
		record.Fences = 1
		if record.Holds == nil && record.MaskedByUs {
			record.Holds = []string{HoldMask}
		}
	}
	if record.LastAt == "" {
		record.LastAt = record.At
	}
	record.MaskedByUs = len(record.Holds) > 0
	return record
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
	return readRecord(raw, unit), true
}

// readRecord is one record file, or the unknown hold when it does not parse.
// A record that does not read back is still a record that a fence was here, so
// it is never answered as absent: that would let an unfence report there was
// nothing to undo about a unit that cannot be started. It is answered as a
// hold whose origin nobody knows, which neither this helper nor anything it
// does will remove, because the mask on that unit may be a person's.
func readRecord(raw []byte, unit string) FenceRecord {
	var record FenceRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return FenceRecord{Unit: unit, WasUnitFileState: "unknown", Holds: []string{HoldUnknown}, MaskedByUs: true, Fences: 1}
	}
	return settle(record, unit)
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
		records = append(records, readRecord(raw, strings.TrimSuffix(entry.Name(), ".json")))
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
