// Package ledger remembers the recovery-procedure steps this agent has already
// finished, so a server restart, a lost agent or a duplicate delivery cannot
// run one of them a second time. A step arrives with an idempotency key; a key
// the ledger holds is answered from the record instead of run.
//
// The ledger is the only part of a procedure that outlives the process, so it
// is written the way the metric spool is: one file per record, to a temporary
// name, synced, renamed into place, with the directory synced after. A crash
// leaves either the whole record or none of it, never half of one.
package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// suffix names a finished record. The file is named for the step's key, so a
// redelivered step is answered by one open rather than a scan.
const suffix = ".rec"

const (
	// MaxResultBytes is how much of a step's result the ledger keeps. A
	// logs.capture answers with up to 16 MiB, and 2000 of those would be 32 GiB
	// in a state directory that holds a few megabytes today. 32 KiB is every
	// byte systemctl prints and some hundreds of journal lines, which is enough
	// for an operator to see what the step did. Nothing is lost on the first
	// report: that one carries the whole result, and only a redelivery is
	// answered from the cut copy. At the default bound of 2000 the whole
	// ledger stays under about 72 MiB, the order of the metric spool's 64 MiB.
	MaxResultBytes = 32 << 10
	// MaxErrorBytes bounds the failure text the same way. A failure is a line
	// from systemctl or the executor's own refusal.
	MaxErrorBytes = 4 << 10
)

// Record is one finished step: which step, which operation carried it, how it
// ended and when. It holds everything a completion reports, because a
// redelivery is answered from it alone.
type Record struct {
	Key         string    `json:"key"`
	OperationID string    `json:"operationId"`
	Status      string    `json:"status"`
	Result      string    `json:"result"`
	Error       string    `json:"error"`
	FinishedAt  time.Time `json:"finishedAt"`
	// ResultTruncated says the result is the head of a longer one, and the
	// result itself says so too, since the completion body has nowhere else to
	// carry it.
	ResultTruncated bool `json:"resultTruncated"`
}

// Drops counts the records the ledger gave up on, by reason. Either kind is a
// step a redelivery would run a second time, so neither is silent.
type Drops struct {
	// Full: the oldest, removed to keep the ledger under its bound.
	Full int
	// Corrupt: a file that did not read back as a record.
	Corrupt int
}

// entry is one record's place in the order the steps finished. The bodies stay
// on disk: 2000 results at 32 KiB would be 64 MiB of the agent's memory, for
// records that are read once if they are ever read at all.
type entry struct {
	key        string
	finishedAt time.Time
}

// Ledger is a directory of record files, one per idempotency key, with the
// order they finished in held in memory so the oldest can go first.
type Ledger struct {
	dir        string
	maxRecords int
	entries    []entry
	drops      Drops
	now        func() time.Time
}

// Open loads the ledger in dir, creating it, and fails when dir cannot be
// written or the bound keeps nothing: an agent that cannot record what it ran
// must not claim it can run a procedure.
func Open(dir string, maxRecords int) (*Ledger, error) {
	return open(dir, maxRecords, time.Now)
}

func open(dir string, maxRecords int, now func() time.Time) (*Ledger, error) {
	if maxRecords <= 0 {
		return nil, errors.New("ledger size must be positive")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// A record names what ran on this host and what it printed: the agent's
	// alone.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	probe, err := os.CreateTemp(dir, "probe-*.tmp")
	if err != nil {
		return nil, err
	}
	probe.Close()
	os.Remove(probe.Name())
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	l := &Ledger{dir: dir, maxRecords: maxRecords, now: now}
	for _, file := range files {
		name := file.Name()
		// A temporary file is a record whose write never finished, which means
		// the step it belongs to was never reported as finished either.
		if strings.HasSuffix(name, ".tmp") {
			os.Remove(filepath.Join(dir, name))
			continue
		}
		key, ok := strings.CutSuffix(name, suffix)
		if !ok || !validKey(key) {
			continue
		}
		record, err := l.read(key)
		if err != nil {
			continue
		}
		l.entries = append(l.entries, entry{key: key, finishedAt: record.FinishedAt})
	}
	l.sortEntries()
	l.trim(0)
	return l, nil
}

// Len is how many finished steps the ledger holds.
func (l *Ledger) Len() int { return len(l.entries) }

// Drops is how many records the ledger has given up on since it was opened.
func (l *Ledger) Drops() Drops { return l.drops }

// Lookup is the record of a finished step, if this agent holds one. It reads
// the file rather than a copy in memory, because the file is what survived the
// crash and it is the whole answer a completion needs.
func (l *Ledger) Lookup(key string) (Record, bool) {
	if !validKey(key) {
		return Record{}, false
	}
	record, err := l.read(key)
	if err != nil {
		return Record{}, false
	}
	return record, true
}

// Put records a finished step and returns what was stored, which is what a
// redelivery of the same step will be answered with.
func (l *Ledger) Put(key, operationID, status, result, failure string) (Record, error) {
	if !validKey(key) {
		return Record{}, fmt.Errorf("idempotency key is not 32 hex characters: %q", key)
	}
	if status == "" {
		return Record{}, errors.New("a finished step has a status")
	}
	record := Record{Key: key, OperationID: operationID, Status: status, FinishedAt: l.now().UTC()}
	record.Result, record.ResultTruncated = cut(result, MaxResultBytes)
	record.Error, _ = cut(failure, MaxErrorBytes)
	data, err := json.Marshal(record)
	if err != nil {
		return Record{}, err
	}
	held := l.holds(key)
	if !held {
		l.trim(1)
	}
	if err := l.write(key, data); err != nil {
		return Record{}, err
	}
	if held {
		l.forget(key)
	}
	l.entries = append(l.entries, entry{key: key, finishedAt: record.FinishedAt})
	l.sortEntries()
	return record, nil
}

// read loads one record. A file that parses as nothing is removed and counted:
// it answers for no step, and leaving it would have every later start count it
// again. A file that could not be read at all is left where it is, because the
// next start may well read it.
func (l *Ledger) read(key string) (Record, error) {
	path := filepath.Join(l.dir, key+suffix)
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			l.drops.Corrupt++
		}
		return Record{}, err
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil || record.Key != key || record.Status == "" {
		os.Remove(path)
		l.forget(key)
		l.drops.Corrupt++
		return Record{}, fmt.Errorf("record %s did not read back", key)
	}
	return record, nil
}

func (l *Ledger) write(key string, data []byte) error {
	file, err := os.CreateTemp(l.dir, "*.tmp")
	if err != nil {
		return err
	}
	// os.CreateTemp makes the file 0o600, which is what the record keeps.
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(file.Name(), filepath.Join(l.dir, key+suffix))
	}
	if err != nil {
		os.Remove(file.Name())
		return err
	}
	// The rename is only durable once the directory is.
	if dir, err := os.Open(l.dir); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

// trim drops the oldest finished steps until room more records fit under the
// bound.
func (l *Ledger) trim(room int) {
	for len(l.entries) > 0 && len(l.entries)+room > l.maxRecords {
		oldest := l.entries[0]
		os.Remove(filepath.Join(l.dir, oldest.key+suffix))
		l.entries = l.entries[1:]
		l.drops.Full++
	}
}

func (l *Ledger) holds(key string) bool {
	return slices.ContainsFunc(l.entries, func(held entry) bool { return held.key == key })
}

func (l *Ledger) forget(key string) {
	if at := slices.IndexFunc(l.entries, func(held entry) bool { return held.key == key }); at >= 0 {
		l.entries = slices.Delete(l.entries, at, at+1)
	}
}

// sortEntries puts the oldest first, which is the order they are dropped in.
// Steps that finished in the same instant are ordered by key, so the drop is
// the same on every host and in every process.
func (l *Ledger) sortEntries() {
	sort.Slice(l.entries, func(i, j int) bool {
		if !l.entries[i].finishedAt.Equal(l.entries[j].finishedAt) {
			return l.entries[i].finishedAt.Before(l.entries[j].finishedAt)
		}
		return l.entries[i].key < l.entries[j].key
	})
}

// cut keeps at most limit bytes of text and says whether it had to. What it
// keeps says so in its own words, because the completion body carries a result
// and nothing beside it. It stops on a rune boundary, so the kept text is
// still the text the step printed.
func cut(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	kept := text[:limit]
	for len(kept) > 0 && !utf8.ValidString(kept) {
		kept = kept[:len(kept)-1]
	}
	return fmt.Sprintf("%s\n[kloudview: the agent kept only the first %d bytes]", kept, len(kept)), true
}

// validKey is the contract's idempotency key: exactly 32 lowercase hex
// characters. The key arrives from the server and becomes a file name, so
// nothing else is accepted -- a key carrying a slash or a dot would name a file
// outside the ledger.
func validKey(key string) bool {
	if len(key) != 32 {
		return false
	}
	for _, c := range []byte(key) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
