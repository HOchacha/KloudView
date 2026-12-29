// Package ledger remembers the recovery-procedure steps this agent has started
// and the ones it finished, so a server restart, a lost agent or a duplicate
// delivery cannot run one of them a second time. A step arrives with an
// idempotency key; a key the ledger holds is answered from the record instead
// of run.
//
// A record is written in two parts. Begin writes that the step is about to be
// carried out, before anything touches the host; Put replaces it with how the
// step ended. The order is what makes the ledger worth having: a record
// written only after the action is missing in exactly the window that needs
// it, between the restart taking effect and the report reaching the server. A
// step with a start and no finish is a step whose outcome nobody knows, and
// the one thing it must never read as is "not done".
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

// Phase is how far a step got, as this agent's own record of it reads.
type Phase string

const (
	// StepFresh: no record. Nothing has been started under this key, so it is
	// safe to carry out.
	StepFresh Phase = ""
	// StepStarted: the agent recorded that it was about to carry the step out
	// and never recorded how it ended. Whether the host was touched, and with
	// what effect, is unknown. A record that does not read back counts as this
	// too: a file that is there at all was written by Begin.
	StepStarted Phase = "started"
	// StepFinished: the step ran and the record says how it ended.
	StepFinished Phase = "finished"
)

// RetentionWindow is how long a record is kept before the ledger may drop it
// to make room. It has to outlast every window in which the server could
// deliver the same key again, because a key whose record has been dropped
// reads as fresh and runs a second time.
//
// A key names one step of one run, and the server stops delivering it when the
// run ends. A run is capped at four hours from when it started, and a step
// inside it at five minutes, so four hours is the longest a key can be live.
// Twenty-four hours is six times that, which also covers an agent whose clock
// is adrift by hours and a server somebody restored from a snapshot of this
// morning.
//
// When nothing is old enough to drop and the ledger is full, Begin refuses the
// step rather than making room. A refused step is a recovery that stops and
// asks; a dropped record is a restart nobody asked for.
const RetentionWindow = 24 * time.Hour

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
	Phase       Phase     `json:"phase"`
	Status      string    `json:"status"`
	Result      string    `json:"result"`
	Error       string    `json:"error"`
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt"`
	// ResultTruncated says the result is the head of a longer one, and the
	// result itself says so too, since the completion body has nowhere else to
	// carry it.
	ResultTruncated bool `json:"resultTruncated"`
}

// Drops counts the records the ledger gave up on, by reason. Either kind is a
// step a redelivery would run a second time, so neither is silent.
type Drops struct {
	// Full: the oldest, removed to keep the ledger under its bound. Only a
	// record past RetentionWindow is ever dropped this way.
	Full int
	// Corrupt: a file that did not read back as a record. The file is kept
	// where it is and the step it names reads as started, because a file that
	// exists at all was written before the step ran.
	Corrupt int
	// Refused: steps Begin turned away because the ledger was full of records
	// too recent to drop. Each is a step that did not run.
	Refused int
}

// entry is one record's place in the order the steps finished. The bodies stay
// on disk: 2000 results at 32 KiB would be 64 MiB of the agent's memory, for
// records that are read once if they are ever read at all.
type entry struct {
	key string
	// at is when the record was last written: a step's finish, or its start
	// while it has not finished. It orders the drops and is what
	// RetentionWindow is measured against.
	at time.Time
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
		// A file that does not read back is still a step that was started:
		// Begin wrote it before anything touched the host. It is kept, counted
		// and held in the order its file was last written, so it answers a
		// redelivery with "nobody knows" rather than disappearing and letting
		// the step run again.
		record, err := l.read(key)
		at := record.at()
		if err != nil {
			if info, statErr := file.Info(); statErr == nil {
				at = info.ModTime().UTC()
			} else {
				at = l.now().UTC()
			}
		}
		l.entries = append(l.entries, entry{key: key, at: at})
	}
	l.sortEntries()
	l.trim(0)
	return l, nil
}

// at is when this record was last written. A finished record is held by when
// it finished; one that only started, by when it started.
func (r Record) at() time.Time {
	if !r.FinishedAt.IsZero() {
		return r.FinishedAt
	}
	return r.StartedAt
}

// Phase is how far the step this record names got. A record from before the
// agent wrote starts has no phase and does have a status, which is a finish.
func (r Record) phase() Phase {
	if r.Phase == StepFinished || (r.Phase == "" && r.Status != "") {
		return StepFinished
	}
	return StepStarted
}

// Len is how many finished steps the ledger holds.
func (l *Ledger) Len() int { return len(l.entries) }

// Drops is how many records the ledger has given up on since it was opened.
func (l *Ledger) Drops() Drops { return l.drops }

// Lookup is what this agent recorded about a step: nothing, that it started,
// or how it finished. It reads the file rather than a copy in memory, because
// the file is what survived the crash and a finished record is the whole
// answer a completion needs.
//
// A file that is there but does not read back answers StepStarted. It was
// written before the step ran, and the host may have been touched; reading it
// as StepFresh would run the step a second time, which is the one outcome a
// recovery product cannot have.
func (l *Ledger) Lookup(key string) (Record, Phase) {
	if !validKey(key) {
		return Record{}, StepFresh
	}
	record, err := l.read(key)
	if err != nil {
		if os.IsNotExist(err) {
			return Record{}, StepFresh
		}
		return Record{Key: key}, StepStarted
	}
	return record, record.phase()
}

// Begin records that a step is about to be carried out, before anything
// touches the host. An error means nothing was written, and the caller must
// not run the step: an action nobody recorded is an action a redelivery runs
// again.
func (l *Ledger) Begin(key, operationID string) error {
	if !validKey(key) {
		return fmt.Errorf("idempotency key is not 32 hex characters: %q", key)
	}
	record := Record{Key: key, OperationID: operationID, Phase: StepStarted, StartedAt: l.now().UTC()}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if !l.holds(key) {
		// Room for this one, from records old enough that the server cannot
		// still be delivering them. If there is none, the step does not run.
		if l.trim(1); len(l.entries)+1 > l.maxRecords {
			l.drops.Refused++
			return fmt.Errorf("the ledger holds %d steps, its limit, and none is older than %s, so there is no room to record this one",
				len(l.entries), RetentionWindow)
		}
	}
	if err := l.write(key, data); err != nil {
		return err
	}
	l.forget(key)
	l.entries = append(l.entries, entry{key: key, at: record.StartedAt})
	l.sortEntries()
	return nil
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
	record := Record{Key: key, OperationID: operationID, Phase: StepFinished, Status: status, FinishedAt: l.now().UTC()}
	// Keep the start, so the record says how long the step held the host and
	// a reader can tell a finish from the start it replaced.
	if started, err := l.read(key); err == nil {
		record.StartedAt = started.StartedAt
	}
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
	l.entries = append(l.entries, entry{key: key, at: record.FinishedAt})
	l.sortEntries()
	return record, nil
}

// read loads one record. A file that does not parse, or that names another
// key, is counted and left exactly where it is: removing it would turn a step
// that was started into a step that reads as never attempted, and the next
// delivery would carry it out on a host it may already have changed. What the
// file cannot say is how the step ended, so the caller reads it as started.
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
	if err := json.Unmarshal(data, &record); err != nil || record.Key != key {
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

// trim makes room for room more records by dropping the oldest, and drops only
// records the server can no longer be delivering: ones older than
// RetentionWindow. A newer record is kept even though the ledger is over its
// bound, because dropping it would make a step the server may redeliver look
// like a step nobody has run. Begin refuses rather than making room that way.
func (l *Ledger) trim(room int) {
	cutoff := l.now().UTC().Add(-RetentionWindow)
	for len(l.entries) > 0 && len(l.entries)+room > l.maxRecords {
		oldest := l.entries[0]
		if !oldest.at.Before(cutoff) {
			return
		}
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
		if !l.entries[i].at.Equal(l.entries[j].at) {
			return l.entries[i].at.Before(l.entries[j].at)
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
