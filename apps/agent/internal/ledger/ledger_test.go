package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type clock struct{ now time.Time }

func (c *clock) tick(d time.Duration) time.Time { c.now = c.now.Add(d); return c.now }

func newClock() *clock { return &clock{now: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)} }

func newLedger(t *testing.T, dir string, maxRecords int, c *clock) *Ledger {
	t.Helper()
	book, err := open(dir, maxRecords, func() time.Time { return c.now })
	if err != nil {
		t.Fatal(err)
	}
	return book
}

// key is an idempotency key in the shape the contract fixes: 32 lowercase hex
// characters.
func key(n int) string { return fmt.Sprintf("%032x", n) }

// A step the agent finished is answered from its record, with the outcome it
// finished with, so a second delivery learns what the first one did.
func TestAFinishedStepIsFoundByItsKey(t *testing.T) {
	c := newClock()
	book := newLedger(t, t.TempDir(), 10, c)
	stored, err := book.Put(key(1), "operation-1", "succeeded", "nginx restarted", "")
	if err != nil {
		t.Fatal(err)
	}
	found, phase := book.Lookup(key(1))
	if phase != StepFinished {
		t.Fatalf("a finished step reads as %q", phase)
	}
	if found.OperationID != "operation-1" || found.Status != "succeeded" || found.Result != "nginx restarted" || found.Error != "" {
		t.Fatalf("record = %+v, want the outcome it was put with", found)
	}
	if !found.FinishedAt.Equal(stored.FinishedAt) || !found.FinishedAt.Equal(c.now) {
		t.Fatalf("finished at %v, want %v", found.FinishedAt, c.now)
	}
	if found.ResultTruncated {
		t.Error("a short result was reported as cut")
	}
	if _, phase := book.Lookup(key(2)); phase != StepFresh {
		t.Errorf("a key nothing has started reads as %q", phase)
	}
}

// The ledger is the only thing that outlives the process, so everything it
// holds has to be there for the next one.
func TestTheLedgerSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	c := newClock()
	book := newLedger(t, dir, 10, c)
	if _, err := book.Put(key(1), "operation-1", "failed", "", "mount point busy"); err != nil {
		t.Fatal(err)
	}
	reopened := newLedger(t, dir, 10, c)
	found, phase := reopened.Lookup(key(1))
	if phase != StepFinished {
		t.Fatalf("a finished step reads as %q across a restart", phase)
	}
	if found.Status != "failed" || found.Error != "mount point busy" || found.OperationID != "operation-1" {
		t.Fatalf("after a restart the record read back as %+v", found)
	}
	if reopened.Len() != 1 {
		t.Errorf("the reopened ledger holds %d records, want 1", reopened.Len())
	}
}

// A crash during a write leaves a temporary file, never half a record: the
// record is written to a temporary name and renamed into place, so the next
// start finds either all of it or none of it.
func TestACrashMidWriteLeavesNoHalfRecord(t *testing.T) {
	dir := t.TempDir()
	c := newClock()
	book := newLedger(t, dir, 10, c)
	if _, err := book.Put(key(1), "operation-1", "succeeded", "done", ""); err != nil {
		t.Fatal(err)
	}
	half, err := os.CreateTemp(dir, "*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := half.WriteString(`{"key":"` + key(2) + `","status":"succ`); err != nil {
		t.Fatal(err)
	}
	half.Close()

	reopened := newLedger(t, dir, 10, c)
	if _, phase := reopened.Lookup(key(2)); phase != StepFresh {
		t.Errorf("a step whose record never finished writing reads as %q", phase)
	}
	if _, phase := reopened.Lookup(key(1)); phase != StepFinished {
		t.Errorf("the finished record reads as %q after an unfinished write beside it", phase)
	}
	if drops := reopened.Drops(); drops.Corrupt != 0 {
		t.Errorf("drops = %+v: an unfinished write is not a corrupt record", drops)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the directory holds %d files, want only the finished record", len(entries))
	}
}

// The ledger cannot grow without bound on a host that runs procedures for
// years. Past its bound the oldest go -- but only ones the server can no
// longer be delivering, because a dropped record reads as a step nobody has
// run and the next delivery carries it out again.
func TestOnlyRecordsPastTheRetentionWindowAreDroppedForRoom(t *testing.T) {
	c := newClock()
	book := newLedger(t, t.TempDir(), 3, c)
	for i := range 2 {
		c.tick(time.Minute)
		if _, err := book.Put(key(i), fmt.Sprintf("operation-%d", i), "succeeded", "done", ""); err != nil {
			t.Fatal(err)
		}
	}
	// Two days on, those two are past anything the server could redeliver.
	c.tick(2 * RetentionWindow)
	for i := 2; i < 5; i++ {
		c.tick(time.Minute)
		if _, err := book.Put(key(i), fmt.Sprintf("operation-%d", i), "succeeded", "done", ""); err != nil {
			t.Fatal(err)
		}
	}
	if book.Len() != 3 {
		t.Fatalf("the ledger holds %d records, its bound is 3", book.Len())
	}
	if drops := book.Drops(); drops.Full != 2 {
		t.Fatalf("drops = %+v, want 2 dropped for room", drops)
	}
	for _, i := range []int{0, 1} {
		if _, phase := book.Lookup(key(i)); phase != StepFresh {
			t.Errorf("step %d is a day past the window and is still held", i)
		}
	}
	for _, i := range []int{2, 3, 4} {
		if _, phase := book.Lookup(key(i)); phase != StepFinished {
			t.Errorf("step %d reads as %q, want the record it was put with", i, phase)
		}
	}
}

// The rule that keeps a drop from resurrecting a step: a full ledger of
// records too recent to drop refuses the next step rather than making room.
// A refused step is a recovery that stops and asks; a dropped record is a
// restart nobody asked for.
func TestAFullLedgerOfRecentRecordsRefusesTheStepRatherThanDropOne(t *testing.T) {
	c := newClock()
	dir := t.TempDir()
	book := newLedger(t, dir, 2, c)
	for i := range 2 {
		c.tick(time.Minute)
		if _, err := book.Put(key(i), fmt.Sprintf("operation-%d", i), "succeeded", "done", ""); err != nil {
			t.Fatal(err)
		}
	}
	err := book.Begin(key(9), "operation-9")
	if err == nil {
		t.Fatal("a full ledger of records from a minute ago took another step")
	}
	if !strings.Contains(err.Error(), RetentionWindow.String()) {
		t.Errorf("the refusal does not say how old a record has to be to go: %v", err)
	}
	if drops := book.Drops(); drops.Full != 0 || drops.Refused != 1 {
		t.Errorf("drops = %+v, want nothing dropped and one step refused", drops)
	}
	// The whole point: both records are still there to answer a redelivery.
	for i := range 2 {
		if _, phase := book.Lookup(key(i)); phase != StepFinished {
			t.Errorf("step %d reads as %q after the ledger refused a new step", i, phase)
		}
	}
	if _, phase := book.Lookup(key(9)); phase != StepFresh {
		t.Errorf("the refused step reads as %q, want no record at all", phase)
	}
	// Once they are old enough to go, the step is taken.
	c.tick(RetentionWindow + time.Minute)
	if err := book.Begin(key(9), "operation-9"); err != nil {
		t.Fatalf("a ledger of day-old records refused a step: %v", err)
	}
	if _, phase := book.Lookup(key(9)); phase != StepStarted {
		t.Errorf("the step reads as %q after it was begun", phase)
	}
}

// One unreadable file is a lost record, not a dead agent: the agent that
// cannot start is a node nothing can recover.
func TestAnUnreadableRecordIsIgnoredNotFatal(t *testing.T) {
	dir := t.TempDir()
	c := newClock()
	book := newLedger(t, dir, 10, c)
	if _, err := book.Put(key(1), "operation-1", "succeeded", "done", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, key(2)+suffix), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := open(dir, 10, func() time.Time { return c.now })
	if err != nil {
		t.Fatalf("one unreadable record stopped the agent: %v", err)
	}
	if drops := reopened.Drops(); drops.Corrupt != 1 {
		t.Errorf("drops = %+v, want one corrupt record counted", drops)
	}
	// Unreadable is not "never happened". The file was written before the step
	// ran, so the step reads as started and nobody runs it again.
	if _, phase := reopened.Lookup(key(2)); phase != StepStarted {
		t.Errorf("an unreadable record reads as %q, want a step whose outcome is unknown", phase)
	}
	if _, phase := reopened.Lookup(key(1)); phase != StepFinished {
		t.Errorf("a good record reads as %q beside a bad one", phase)
	}
	if _, err := os.Stat(filepath.Join(dir, key(2)+suffix)); err != nil {
		t.Errorf("the unreadable record was removed, so the step reads as fresh on the next start: %v", err)
	}
}

// logs.capture answers with up to 16 MiB. The ledger keeps the head of it and
// says it was cut, rather than filling the state directory with 2000 of them.
func TestAnOversizedResultIsCutAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	book := newLedger(t, dir, 10, newClock())
	huge := strings.Repeat("a", 4<<20)
	stored, err := book.Put(key(1), "operation-1", "succeeded", huge, strings.Repeat("b", 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if !stored.ResultTruncated {
		t.Error("a cut result did not say it was cut")
	}
	if !strings.HasPrefix(stored.Result, strings.Repeat("a", MaxResultBytes)) {
		t.Errorf("the kept result is %d bytes, want the first %d of the original", len(stored.Result), MaxResultBytes)
	}
	// The caps bound the text that is kept; what is kept then says it was cut,
	// which is a line, not another kilobyte.
	if !strings.HasPrefix(stored.Error, strings.Repeat("b", MaxErrorBytes)) || len(stored.Error) > MaxErrorBytes+256 {
		t.Errorf("the kept error is %d bytes, want the first %d and a note", len(stored.Error), MaxErrorBytes)
	}
	if len(stored.Result) > MaxResultBytes+256 {
		t.Errorf("the kept result is %d bytes, want the first %d and a note", len(stored.Result), MaxResultBytes)
	}
	info, err := os.Stat(filepath.Join(dir, key(1)+suffix))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 2*(MaxResultBytes+MaxErrorBytes) {
		t.Errorf("a %d byte result wrote a %d byte record", len(huge), info.Size())
	}
	found, phase := book.Lookup(key(1))
	if phase != StepFinished || !found.ResultTruncated || found.Result != stored.Result {
		t.Errorf("the cut record read back as %v, %v", found.ResultTruncated, phase)
	}
}

// The key comes from the server and becomes a file name. Anything but the 32
// lowercase hex characters the contract fixes is refused, so no claim can
// write outside the ledger's own directory.
func TestAKeyOutsideTheContractIsRefused(t *testing.T) {
	dir := t.TempDir()
	book := newLedger(t, dir, 10, newClock())
	for _, bad := range []string{
		"",
		"../../../etc/passwd",
		strings.Repeat("A", 32),
		strings.Repeat("a", 31),
		strings.Repeat("a", 33),
		strings.Repeat("g", 32),
		"a/" + strings.Repeat("a", 30),
		strings.Repeat("a", 16) + ".." + strings.Repeat("a", 14),
	} {
		if _, err := book.Put(bad, "operation-1", "succeeded", "done", ""); err == nil {
			t.Errorf("key %q was recorded", bad)
		}
		if err := book.Begin(bad, "operation-1"); err == nil {
			t.Errorf("key %q was recorded as started", bad)
		}
		if _, phase := book.Lookup(bad); phase != StepFresh {
			t.Errorf("key %q reads as %q", bad, phase)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("refused keys left %d files behind", len(entries))
	}
}

// A ledger that cannot keep anything is no ledger at all: the caller has to
// hear that, because an agent with no ledger must not claim it can run a
// procedure.
func TestALedgerThatCannotKeepAnythingIsNotOpened(t *testing.T) {
	if _, err := Open(t.TempDir(), 0); err == nil {
		t.Error("a bound of zero opened a ledger")
	}
	blocked := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(blocked, "ledger"), 10); err == nil {
		t.Error("a directory that cannot exist opened a ledger")
	}
}
