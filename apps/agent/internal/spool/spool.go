// Package spool keeps the metric requests the server did not take, on disk,
// so an outage leaves no hole in the charts once they are sent again.
package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxAge is how long a request is worth keeping. The server refuses a sample
// taken more than a day before it arrives, so an older one is never sent.
const MaxAge = 24 * time.Hour

// Request is one metrics POST: the endpoint under the agent's path, when its
// readings were taken, and the body. The agent ID is left out: re-enrolling
// can change it while a request waits, and the request goes to whoever the
// agent is when it is sent.
type Request struct {
	Stream string          `json:"stream"`
	At     time.Time       `json:"at"`
	Body   json.RawMessage `json:"body"`
	// FactsToken is the token the agent held when it took these readings. It
	// travels with the request rather than being set when the request is sent,
	// because it says when the readings were collected, and a request held
	// here through an outage is sent long after that. A request written before
	// this field carries none, which claims nothing.
	FactsToken string `json:"factsToken,omitempty"`
}

// Drops counts the requests the spool gave up on, by reason.
type Drops struct {
	// Full: the oldest, removed to keep the spool under its size.
	Full int
	// Expired: older than MaxAge, which the server would refuse.
	Expired int
	// Corrupt: a file that did not read back as a request.
	Corrupt int
	// Rejected: refused by the server for a reason a resend cannot change.
	Rejected int
}

// entry is one request file, named so that names sort oldest first:
// the instant its readings were taken, then the order it was kept in.
type entry struct {
	name string
	at   time.Time
	size int64
}

// Spool is a directory of request files, one per request, each written to a
// temporary name, synced and renamed into place, so a crash leaves either the
// whole request or none of it. Delivering a request removes its file.
type Spool struct {
	dir      string
	maxBytes int64
	entries  []entry
	bytes    int64
	seq      uint64
	drops    Drops
	now      func() time.Time
}

const suffix = ".req"

// Open loads the spool in dir, creating it, and fails when dir cannot be
// written: a spool that cannot keep anything is no spool at all.
func Open(dir string, maxBytes int64) (*Spool, error) {
	return open(dir, maxBytes, time.Now)
}

func open(dir string, maxBytes int64, now func() time.Time) (*Spool, error) {
	if maxBytes <= 0 {
		return nil, errors.New("spool size must be positive")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Samples name the host's processes and guests: the agent's alone.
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
	s := &Spool{dir: dir, maxBytes: maxBytes, now: now}
	for _, file := range files {
		name := file.Name()
		// A temporary file is a request whose write never finished.
		if strings.HasSuffix(name, ".tmp") {
			os.Remove(filepath.Join(dir, name))
			continue
		}
		var nanos int64
		var seq uint64
		if _, err := fmt.Sscanf(name, "%d-%d"+suffix, &nanos, &seq); err != nil || !strings.HasSuffix(name, suffix) {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		s.entries = append(s.entries, entry{name: name, at: time.Unix(0, nanos).UTC(), size: info.Size()})
		s.bytes += info.Size()
		s.seq = max(s.seq, seq+1)
	}
	sort.Slice(s.entries, func(i, j int) bool { return s.entries[i].name < s.entries[j].name })
	s.expire()
	s.trim(0)
	return s, nil
}

// Len is how many requests wait.
func (s *Spool) Len() int { return len(s.entries) }

// Bytes is how much of the disk they take.
func (s *Spool) Bytes() int64 { return s.bytes }

// Drops is how many requests the spool has given up on since it was opened.
func (s *Spool) Drops() Drops { return s.drops }

// Add keeps a request, removing the oldest ones it has to for room.
func (s *Spool) Add(request Request) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	s.expire()
	size := int64(len(data))
	if s.now().Sub(request.At) > MaxAge {
		s.drops.Expired++
		return nil
	}
	if size > s.maxBytes {
		s.drops.Full++
		return nil
	}
	s.trim(size)
	name := fmt.Sprintf("%020d-%020d%s", request.At.UnixNano(), s.seq, suffix)
	s.seq++
	if err := s.write(name, data); err != nil {
		return err
	}
	added := entry{name: name, at: request.At, size: size}
	index := sort.Search(len(s.entries), func(i int) bool { return s.entries[i].name > name })
	s.entries = append(s.entries, entry{})
	copy(s.entries[index+1:], s.entries[index:])
	s.entries[index] = added
	s.bytes += size
	return nil
}

func (s *Spool) write(name string, data []byte) error {
	file, err := os.CreateTemp(s.dir, "*.tmp")
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(file.Name(), filepath.Join(s.dir, name))
	}
	if err != nil {
		os.Remove(file.Name())
		return err
	}
	// The rename is only durable once the directory is.
	if dir, err := os.Open(s.dir); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

// Peek is the oldest request still worth sending. A file that does not read
// back as one is removed and counted.
func (s *Spool) Peek() (Request, bool) {
	s.expire()
	for len(s.entries) > 0 {
		data, err := os.ReadFile(filepath.Join(s.dir, s.entries[0].name))
		var request Request
		if err == nil {
			err = json.Unmarshal(data, &request)
		}
		if err == nil && request.Stream != "" {
			return request, true
		}
		s.removeOldest()
		s.drops.Corrupt++
	}
	return Request{}, false
}

// Pop removes the oldest request, delivered.
func (s *Spool) Pop() {
	if len(s.entries) > 0 {
		s.removeOldest()
	}
}

// Reject removes the oldest request, refused for good.
func (s *Spool) Reject() {
	if len(s.entries) > 0 {
		s.removeOldest()
		s.drops.Rejected++
	}
}

func (s *Spool) expire() {
	cutoff := s.now().Add(-MaxAge)
	for len(s.entries) > 0 && s.entries[0].at.Before(cutoff) {
		s.removeOldest()
		s.drops.Expired++
	}
}

// trim removes the oldest requests until incoming more bytes fit.
func (s *Spool) trim(incoming int64) {
	for len(s.entries) > 0 && s.bytes+incoming > s.maxBytes {
		s.removeOldest()
		s.drops.Full++
	}
}

func (s *Spool) removeOldest() {
	oldest := s.entries[0]
	os.Remove(filepath.Join(s.dir, oldest.name))
	s.entries = s.entries[1:]
	s.bytes -= oldest.size
}
