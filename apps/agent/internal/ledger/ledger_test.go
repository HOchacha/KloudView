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
	found, ok := book.Lookup(key(1))
	if !ok {
		t.Fatal("a finished step was not found by its key")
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
	if _, ok := book.Lookup(key(2)); ok {
		t.Error("a key nothing has finished was answered from the ledger")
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
	found, ok := reopened.Lookup(key(1))
	if !ok {
		t.Fatal("a finished step was lost across a restart")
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
	if _, ok := reopened.Lookup(key(2)); ok {
		t.Error("a step whose record never finished writing was answered as finished")
	}
	if _, ok := reopened.Lookup(key(1)); !ok {
		t.Error("the finished record was lost with the unfinished one")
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
// years. Past its bound the oldest finished steps go, and the count says how
// many, because a dropped record is a step that could run twice.
func TestTheOldestFinishedStepsAreDroppedPastTheBound(t *testing.T) {
	c := newClock()
	book := newLedger(t, t.TempDir(), 3, c)
	for i := range 5 {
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
		if _, ok := book.Lookup(key(i)); ok {
			t.Errorf("step %d is past the bound and is still held", i)
		}
	}
	for _, i := range []int{2, 3, 4} {
		if _, ok := book.Lookup(key(i)); !ok {
			t.Errorf("step %d was dropped before older steps", i)
		}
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
	if _, ok := reopened.Lookup(key(2)); ok {
		t.Error("an unreadable record answered for a step")
	}
	if _, ok := reopened.Lookup(key(1)); !ok {
		t.Error("a good record was lost with the bad one")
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
	found, ok := book.Lookup(key(1))
	if !ok || !found.ResultTruncated || found.Result != stored.Result {
		t.Errorf("the cut record read back as %v, %v", found.ResultTruncated, ok)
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
		if _, ok := book.Lookup(bad); ok {
			t.Errorf("key %q was answered from the ledger", bad)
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
