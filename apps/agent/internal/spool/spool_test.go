package spool

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

var errDown = errors.New("connection refused")
var errRefused = errors.New("400 Bad Request")

// server stands in for KloudView: up or down, and what it was sent, in order.
type server struct {
	up       bool
	received []Request
}

func (s *server) send(request Request) error {
	if !s.up {
		return errDown
	}
	if request.Stream == "refused" {
		return errRefused
	}
	s.received = append(s.received, request)
	return nil
}

type clock struct{ now time.Time }

func (c *clock) tick(d time.Duration) time.Time { c.now = c.now.Add(d); return c.now }

func newOutbox(t *testing.T, dir string, maxBytes int64, srv *server, c *clock) *Outbox {
	t.Helper()
	kept, err := open(dir, maxBytes, func() time.Time { return c.now })
	if err != nil {
		t.Fatal(err)
	}
	box := NewOutbox(kept, srv.send, func(err error) bool { return errors.Is(err, errDown) })
	box.now = func() time.Time { return c.now }
	box.jitter = func() time.Duration { return 0 }
	return box
}

func sample(at time.Time) Request {
	body, _ := json.Marshal(map[string]any{"timestamp": at})
	return Request{Stream: "metrics", At: at, Body: body}
}

func instants(requests []Request) []time.Time {
	out := make([]time.Time, len(requests))
	for i, request := range requests {
		out[i] = request.At
	}
	return out
}

// Samples taken while the server is away reach it once it is back: every one,
// the past oldest first, the present without waiting for the past.
func TestAnOutageLeavesNoHole(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	srv := &server{up: true}
	box := newOutbox(t, t.TempDir(), 64<<20, srv, c)
	var taken []time.Time
	tick := func() {
		at := c.tick(10 * time.Second)
		taken = append(taken, at)
		box.Ship([]Request{sample(at)})
	}
	tick()
	srv.up = false
	for range 6 {
		tick()
	}
	if len(srv.received) != 1 {
		t.Fatalf("the server received %d samples while it was down", len(srv.received)-1)
	}
	srv.up = true
	tick()
	if got := srv.received[1].At; !got.Equal(taken[7]) {
		t.Fatalf("the first sample after the outage was from %v, want the live one from %v", got, taken[7])
	}
	for box.Spool.Len() > 0 {
		tick()
	}
	want := append([]time.Time{taken[0], taken[7]}, taken[1:7]...)
	got := instants(srv.received)
	if len(got) < len(want) {
		t.Fatalf("delivered %v, want %v first", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("delivery order %v, want %v", got, want)
		}
	}
	if len(srv.received) != len(taken) {
		t.Fatalf("server received %d samples of the %d taken", len(srv.received), len(taken))
	}
}

// A backlog drains a bounded share each tick, and every tick's live sample
// still goes out first, however much is waiting.
func TestReplayDoesNotStarveTheLiveSample(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	srv := &server{}
	box := newOutbox(t, t.TempDir(), 64<<20, srv, c)
	for range 100 {
		box.Ship([]Request{sample(c.tick(10 * time.Second))})
	}
	srv.up = true
	for range 3 {
		before := len(srv.received)
		live := c.tick(10 * time.Second)
		box.Ship([]Request{sample(live)})
		sent := srv.received[before:]
		if !sent[0].At.Equal(live) {
			t.Fatalf("the tick's first delivery was from %v, want the live sample", sent[0].At)
		}
		if len(sent) != 1+ReplayPerTick {
			t.Fatalf("a tick sent %d requests, want the live one and %d kept", len(sent), ReplayPerTick)
		}
	}
}

// Once the server answers, the backlog waits out a random delay, so agents
// that lost the server together do not all resend in the same second.
func TestReplayWaitsOutItsJitter(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	srv := &server{}
	box := newOutbox(t, t.TempDir(), 64<<20, srv, c)
	box.jitter = func() time.Duration { return 15 * time.Second }
	box.Ship([]Request{sample(c.tick(10 * time.Second))})
	srv.up = true
	box.Ship([]Request{sample(c.tick(10 * time.Second))})
	box.Ship([]Request{sample(c.tick(10 * time.Second))})
	if len(srv.received) != 2 {
		t.Fatalf("within the jitter the server received %d, want only the 2 live samples", len(srv.received))
	}
	box.Ship([]Request{sample(c.tick(10 * time.Second))})
	if len(srv.received) != 4 {
		t.Fatalf("after the jitter the server received %d, want 3 live and the kept one", len(srv.received))
	}
}

// The spool stays under its size by giving up its oldest samples, and counts
// what it gave up.
func TestAFullSpoolDropsTheOldest(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	one, _ := json.Marshal(sample(c.now))
	srv := &server{}
	box := newOutbox(t, t.TempDir(), int64(len(one))*5, srv, c)
	var taken []time.Time
	for range 8 {
		at := c.tick(10 * time.Second)
		taken = append(taken, at)
		box.Ship([]Request{sample(at)})
	}
	if got := box.Spool.Drops().Full; got != 3 {
		t.Fatalf("dropped %d for room, want 3", got)
	}
	if box.Spool.Bytes() > int64(len(one))*5 {
		t.Fatalf("spool holds %d bytes, over its %d", box.Spool.Bytes(), len(one)*5)
	}
	srv.up = true
	for box.Spool.Len() > 0 {
		box.Ship([]Request{sample(c.tick(10 * time.Second))})
	}
	kept := instants(srv.received[1:])
	for i, want := range taken[3:] {
		if !kept[i].Equal(want) {
			t.Fatalf("kept %v, want the newest five from %v", kept, taken[3])
		}
	}
}

// A sample older than the server accepts is never sent.
func TestASampleOlderThanADayIsDropped(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	srv := &server{}
	box := newOutbox(t, t.TempDir(), 64<<20, srv, c)
	old := c.now
	box.Ship([]Request{sample(old)})
	c.tick(MaxAge + time.Minute)
	srv.up = true
	box.Ship([]Request{sample(c.now)})
	for _, request := range srv.received {
		if request.At.Equal(old) {
			t.Fatal("a sample over a day old was sent")
		}
	}
	if got := box.Spool.Drops().Expired; got != 1 {
		t.Fatalf("expired = %d, want 1", got)
	}
}

// What was kept outlives the agent: a restart sends it, after skipping a
// request whose write a crash cut short.
func TestTheSpoolSurvivesARestartAndATornWrite(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	srv := &server{}
	box := newOutbox(t, dir, 64<<20, srv, c)
	var taken []time.Time
	for range 3 {
		at := c.tick(10 * time.Second)
		taken = append(taken, at)
		box.Ship([]Request{sample(at)})
	}
	// The process dies twice mid-write: once before the rename, leaving a
	// temporary file, and once with a file the disk never finished.
	if err := os.WriteFile(filepath.Join(dir, "123.tmp"), []byte(`{"stream":"met`), 0o600); err != nil {
		t.Fatal(err)
	}
	torn := strconv.FormatInt(c.now.Add(time.Second).UnixNano(), 10) + "-99.req"
	if err := os.WriteFile(filepath.Join(dir, torn), []byte(`{"stream":"metrics","at":"2026-12`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.up = true
	restarted := newOutbox(t, dir, 64<<20, srv, c)
	if _, err := os.Stat(filepath.Join(dir, "123.tmp")); !os.IsNotExist(err) {
		t.Fatal("an unfinished temporary file was left behind")
	}
	restarted.Ship([]Request{sample(c.tick(10 * time.Second))})
	got := instants(srv.received[1:])
	if len(got) != 3 {
		t.Fatalf("after the restart the server received %v, want the 3 kept", got)
	}
	for i := range taken {
		if !got[i].Equal(taken[i]) {
			t.Fatalf("after the restart the server received %v, want %v", got, taken)
		}
	}
	if restarted.Spool.Len() != 0 || restarted.Spool.Drops().Corrupt != 1 {
		t.Fatalf("left %d kept and %d corrupt, want 0 and 1", restarted.Spool.Len(), restarted.Spool.Drops().Corrupt)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("spool directory mode %v, want 0700", info.Mode().Perm())
	}
}

// Requests are kept where only the agent can read them.
func TestKeptRequestsAreOwnerOnly(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	box := newOutbox(t, dir, 64<<20, &server{}, c)
	box.Ship([]Request{sample(c.now)})
	files, _ := filepath.Glob(filepath.Join(dir, "*.req"))
	if len(files) != 1 {
		t.Fatalf("kept %d files, want 1", len(files))
	}
	if info, _ := os.Stat(files[0]); info.Mode().Perm() != 0o600 {
		t.Fatalf("kept file mode %v, want 0600", info.Mode().Perm())
	}
}

// A request the server refuses for what it is cannot pass by being sent
// again: it is dropped, counted, and does not hold up the rest.
func TestARefusedRequestIsNotResentForever(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	srv := &server{}
	box := newOutbox(t, t.TempDir(), 64<<20, srv, c)
	refused := sample(c.tick(time.Second))
	refused.Stream = "refused"
	box.Ship([]Request{refused, sample(c.tick(time.Second))})
	srv.up = true
	box.Ship([]Request{sample(c.tick(time.Second))})
	if box.Spool.Len() != 0 || box.Spool.Drops().Rejected != 1 || len(srv.received) != 2 {
		t.Fatalf("kept %d, rejected %d, delivered %d; want 0, 1, 2", box.Spool.Len(), box.Spool.Drops().Rejected, len(srv.received))
	}
}

// A spool directory the agent cannot write leaves it running without one:
// live samples still go out.
func TestAnUnwritableSpoolStillShipsLive(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through directory permissions")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	if _, err := Open(filepath.Join(parent, "spool"), 64<<20); err == nil {
		t.Fatal("opened a spool under a read-only directory")
	}
	srv := &server{}
	box := NewOutbox(nil, srv.send, func(err error) bool { return errors.Is(err, errDown) })
	box.Ship([]Request{sample(time.Now())})
	srv.up = true
	box.Ship([]Request{sample(time.Now())})
	if len(srv.received) != 1 {
		t.Fatalf("without a spool the server received %d, want the 1 live sample sent while it was up", len(srv.received))
	}
}
