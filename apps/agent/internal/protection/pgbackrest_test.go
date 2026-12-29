package protection_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

var corebank = protection.DeclaredBackup{Name: "core-banking", Tool: "pgbackrest", Stanza: "corebank"}

func TestPgBackRestSaysWhatItHolds(t *testing.T) {
	reader := answering(fixture(t, "pgbackrest/info.json"), nil, nil)

	backup := reader.Read(context.Background(), corebank)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q detail %q, want read", backup.State, backup.Reason, backup.Detail)
	}
	if backup.Name != "core-banking" || backup.Tool != protection.ToolPgBackRest {
		t.Errorf("name %q tool %q", backup.Name, backup.Tool)
	}
	if want := "/usr/bin/pgbackrest info --output=json --stanza=corebank"; backup.Source != want {
		t.Errorf("source %q, want %q", backup.Source, want)
	}
	if backup.Repository != "repo1" {
		t.Errorf("repository %q, want repo1", backup.Repository)
	}
	if backup.ToolError != "" {
		t.Errorf("tool error %q on a stanza pgbackrest called ok", backup.ToolError)
	}
	if len(backup.Copies) != 2 || backup.CopiesTruncated {
		t.Fatalf("%d copies, truncated %v, want 2 and false", len(backup.Copies), backup.CopiesTruncated)
	}

	// Newest first, so the copy a reader looks at first is the one a
	// recovery would start from.
	newest := backup.Copies[0]
	if newest.ID != "20261226-220001F_20261227-220501I" || newest.Type != "incr" {
		t.Errorf("newest copy is %q of type %q", newest.ID, newest.Type)
	}
	if got := timeText(newest.StartedAt); got != "2026-12-27T22:05:01Z" {
		t.Errorf("newest copy started %q", got)
	}
	if got := timeText(newest.FinishedAt); got != "2026-12-27T22:05:19Z" {
		t.Errorf("newest copy finished %q", got)
	}
	if newest.SizeBytes == nil || *newest.SizeBytes != 2897525 {
		t.Errorf("newest copy size %v, want the space it takes in the repository", newest.SizeBytes)
	}
	if newest.Repository != "repo1" {
		t.Errorf("newest copy is in %q", newest.Repository)
	}
	if !strings.Contains(newest.Error, "recorded an error") {
		t.Errorf("newest copy error %q, want pgbackrest's own error flag in words", newest.Error)
	}

	oldest := backup.Copies[1]
	if oldest.ID != "20261226-220001F" || oldest.Type != "full" {
		t.Errorf("oldest copy is %q of type %q", oldest.ID, oldest.Type)
	}
	if got := timeText(oldest.FinishedAt); got != "2026-12-26T22:01:03Z" {
		t.Errorf("oldest copy finished %q", got)
	}
	if oldest.Error != "" {
		t.Errorf("oldest copy error %q, want none", oldest.Error)
	}
	if oldest.Deletable != nil {
		t.Errorf("deletable %v, want nothing: pgbackrest does not say", *oldest.Deletable)
	}
	if oldest.Verification != nil {
		t.Errorf("verification %+v, want nothing: pgbackrest does not say", *oldest.Verification)
	}
}

// A stanza pgBackRest has nothing for still answers, and the answer is the
// evidence: the stanza is declared and was never set up.
func TestAStanzaThatIsNotSetUpIsAReadWithAToolError(t *testing.T) {
	reader := answering(fixture(t, "pgbackrest/missing-stanza.json"), nil, nil)

	backup := reader.Read(context.Background(), corebank)

	if backup.State != protection.StateRead || backup.Reason != "" {
		t.Fatalf("state %q reason %q, want read: the tool answered", backup.State, backup.Reason)
	}
	if !strings.Contains(backup.ToolError, "missing stanza path") {
		t.Errorf("tool error %q, want what pgbackrest said about the stanza", backup.ToolError)
	}
	if len(backup.Copies) != 0 {
		t.Errorf("%d copies on a stanza with none", len(backup.Copies))
	}
}

func TestAnAnswerAboutAnotherStanzaIsNotThisStanzasEvidence(t *testing.T) {
	reader := answering([]byte(`[{"name":"cardledger","status":{"code":0,"message":"ok"},"backup":[],"repo":[{"key":1}]}]`), nil, nil)

	backup := reader.Read(context.Background(), corebank)

	if backup.State != protection.StateUnreadable || backup.Reason != protection.ReasonNotConfigured {
		t.Fatalf("state %q reason %q, want unreadable and not-configured", backup.State, backup.Reason)
	}
}

func TestCopiesStopAtTheCapAndKeepTheNewest(t *testing.T) {
	const extra = 6
	reader := answering(manyBackupsJSON(protection.MaxCopies+extra), nil, nil)

	backup := reader.Read(context.Background(), corebank)

	if len(backup.Copies) != protection.MaxCopies || !backup.CopiesTruncated {
		t.Fatalf("%d copies, truncated %v, want %d and true", len(backup.Copies), backup.CopiesTruncated, protection.MaxCopies)
	}
	newest := fmt.Sprintf("backup-%03d", protection.MaxCopies+extra-1)
	if backup.Copies[0].ID != newest {
		t.Errorf("newest kept copy is %q, want %q", backup.Copies[0].ID, newest)
	}
	oldestKept := fmt.Sprintf("backup-%03d", extra)
	if last := backup.Copies[len(backup.Copies)-1].ID; last != oldestKept {
		t.Errorf("oldest kept copy is %q, want %q", last, oldestKept)
	}
}

// manyBackupsJSON is one stanza with n backups, oldest first, the order
// pgBackRest prints them in.
func manyBackupsJSON(n int) []byte {
	var b strings.Builder
	b.WriteString(`[{"name":"corebank","status":{"code":0,"message":"ok"},"repo":[{"key":1}],"backup":[`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		start := 1798322401 + int64(i)*3600
		fmt.Fprintf(&b, `{"label":"backup-%03d","type":"incr","timestamp":{"start":%d,"stop":%d},"info":{"repository":{"size":1024}},"database":{"id":1,"repo-key":1},"error":false}`, i, start, start+60)
	}
	b.WriteString(`]}]`)
	return []byte(b.String())
}

// timeText is how a time is compared here: a copy with no time at all is
// the empty string and never a zero time that reads as 1970.
func timeText(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}
