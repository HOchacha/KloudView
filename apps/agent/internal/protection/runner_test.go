package protection

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func declarationAt(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	// This host's umask leaves t.TempDir() group-writable, which the chain
	// check refuses for the same reason it would refuse it on a real node.
	// /tmp above it passes because it is sticky.
	for at := dir; at != os.TempDir() && at != "/"; at = filepath.Dir(at) {
		if err := os.Chmod(at, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", at, err)
		}
	}
	path := filepath.Join(dir, "protection.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write declaration: %v", err)
	}
	return path
}

// asRoot stands in for the ownership check. These tests run as an ordinary
// account, so every file they write would be refused for its owner before
// anything else about it was read, and a test of what the runner does with
// a declaration would silently become a test of the ownership check.
// declaration_test.go covers the real check, including against a file this
// account really does own.
func asRoot() Loader {
	return Loader{Owner: func(fs.FileInfo) (uint32, bool) { return 0, true }}
}

// The reason this runs apart from the agent's main loop. While a database
// is being read -- and a database under a lock storm can take minutes --
// the agent still has to heartbeat, so nothing on its loop may wait on a
// round in progress.
func TestTheAgentNeverWaitsOnARoundInProgress(t *testing.T) {
	path := declarationAt(t, `{"version": 1, "postgres": [
		{"name": "wedged", "socketDir": "/var/run/postgresql", "port": 5432, "database": "ledger", "user": "kloudview_monitor"}
	]}`)
	// A deadline long enough that a round holding anything the loop needs
	// would hold it far past any tolerance a test could call generous.
	runner := newRunner(path, time.Hour, time.Minute)
	runner.loader = asRoot()
	reached := make(chan struct{})
	runner.postgres = PostgresReader{Connect: func(ctx context.Context, config *pgconn.Config) (*pgconn.PgConn, error) {
		close(reached)
		<-ctx.Done()
		return nil, ctx.Err()
	}}

	// Before any round has finished there is nothing to report. An empty
	// report would be a claim that the node declares nothing.
	if _, ok := runner.Latest(); ok {
		t.Fatal("a report was available before any round finished")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runner.round(ctx); close(done) }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("the round never reached the declared database")
	}

	// The round is now inside a read that will not return for a minute.
	// Every call the agent's loop makes has to come back anyway.
	for name, call := range map[string]func(){
		"Latest":    func() { runner.Latest() },
		"Pending":   func() { runner.Pending() },
		"Delivered": func() { runner.Delivered(time.Now()) },
	} {
		answered := make(chan struct{})
		go func() { call(); close(answered) }()
		select {
		case <-answered:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("%s blocked behind a database being read", name)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the round did not unwind when its context was cancelled")
	}
}

// A read that overruns costs its own deadline and nothing more: the source
// after it is still attempted, and the one that hung is reported as having
// timed out rather than as having found nothing.
func TestAHungDatabaseCostsOnlyItsOwnDeadline(t *testing.T) {
	path := declarationAt(t, `{"version": 1, "postgres": [
		{"name": "wedged", "socketDir": "/var/run/postgresql", "port": 5432, "database": "ledger", "user": "kloudview_monitor"},
		{"name": "also-wedged", "socketDir": "/var/run/postgresql", "port": 5433, "database": "ledger", "user": "kloudview_monitor"}
	]}`)
	runner := newRunner(path, time.Hour, 200*time.Millisecond)
	runner.loader = asRoot()
	var attempts atomic.Int64
	runner.postgres = PostgresReader{Connect: func(ctx context.Context, config *pgconn.Config) (*pgconn.PgConn, error) {
		attempts.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}}

	started := time.Now()
	runner.round(context.Background())
	elapsed := time.Since(started)

	report, ok := runner.Latest()
	if !ok {
		t.Fatal("the round finished and published nothing")
	}
	if len(report.Databases) != 2 {
		t.Fatalf("databases = %+v", report.Databases)
	}
	for _, database := range report.Databases {
		if database.State != StateUnreadable || database.Reason != ReasonTimedOut {
			t.Fatalf("%s read as %q/%q, want unreadable/timed-out", database.Name, database.State, database.Reason)
		}
		if database.Cluster != nil {
			t.Fatalf("%s timed out and carries a cluster", database.Name)
		}
		if database.DurationMS < 150 {
			t.Fatalf("%s reports %d ms for a read that hit a 200 ms deadline", database.Name, database.DurationMS)
		}
	}
	// Both were attempted: one hung source does not silently drop the next.
	if got := attempts.Load(); got != 2 {
		t.Fatalf("%d sources were attempted, want 2", got)
	}
	// And each waited its own deadline rather than sharing one.
	if elapsed < 400*time.Millisecond {
		t.Fatalf("two 200 ms deadlines took %v, so they were not taken one after the other", elapsed)
	}
}

// A declaration the agent will not trust must be reported as refused, and
// nothing may be read on its say-so.
func TestARefusedDeclarationReadsNothing(t *testing.T) {
	body := `{"version": 1, "postgres": [{"name": "ledger", "socketDir": "/var/run/postgresql", "port": 5432, "database": "ledger", "user": "x"}]}`
	// Both ways a declaration is refused, because either one on its own
	// would leave the test passing for the other's reason: anyone may write
	// it, and somebody other than root owns it.
	for name, loader := range map[string]Loader{"anyone may write it": asRoot(), "root does not own it": {}} {
		t.Run(name, func(t *testing.T) {
			path := declarationAt(t, body)
			if err := os.Chmod(path, 0o666); err != nil {
				t.Fatalf("chmod: %v", err)
			}
			runner := newRunner(path, time.Hour, time.Second)
			runner.loader = loader
			connected := false
			runner.postgres = PostgresReader{Connect: func(ctx context.Context, config *pgconn.Config) (*pgconn.PgConn, error) {
				connected = true
				return nil, context.Canceled
			}}
			runner.round(context.Background())

			report, ok := runner.Latest()
			if !ok {
				t.Fatal("no report")
			}
			if report.Declaration.State != DeclarationUnsafe {
				t.Fatalf("declaration state = %q, want %q", report.Declaration.State, DeclarationUnsafe)
			}
			if report.Declaration.Path != path {
				t.Fatalf("declaration path = %q", report.Declaration.Path)
			}
			if connected {
				t.Fatal("the agent connected to a database a refused declaration named")
			}
			if len(report.Databases) != 0 || len(report.Backups) != 0 {
				t.Fatalf("a refused declaration produced %d databases and %d backups", len(report.Databases), len(report.Backups))
			}
		})
	}
}

// A node with no declaration declares nothing, which is a different thing
// from a node whose declaration could not be read.
func TestAMissingDeclarationIsNotARefusal(t *testing.T) {
	runner := newRunner(filepath.Join(t.TempDir(), "absent.json"), time.Hour, time.Second)
	runner.round(context.Background())
	report, _ := runner.Latest()
	if report.Declaration.State != DeclarationMissing {
		t.Fatalf("declaration state = %q", report.Declaration.State)
	}
	if report.Schema != Schema || report.ObservedAt.IsZero() {
		t.Fatalf("report = %+v", report)
	}
	if report.Databases == nil || report.Backups == nil {
		t.Fatal("the report carries null lists, which read as unknown rather than none")
	}
}

// A round stays pending until the server has it: one that says archiving
// started failing must not be lost because the server was restarting.
func TestAReportStaysPendingUntilItLands(t *testing.T) {
	runner := newRunner(filepath.Join(t.TempDir(), "absent.json"), time.Hour, time.Second)
	if _, ok := runner.Pending(); ok {
		t.Fatal("something was pending before a round ran")
	}
	runner.round(context.Background())
	first, ok := runner.Pending()
	if !ok {
		t.Fatal("a finished round is not pending")
	}
	if again, ok := runner.Pending(); !ok || !again.ObservedAt.Equal(first.ObservedAt) {
		t.Fatal("a round stopped being pending without being delivered")
	}
	runner.Delivered(first.ObservedAt)
	if _, ok := runner.Pending(); ok {
		t.Fatal("a delivered round is still pending")
	}

	// A round that finishes while a send is in flight is not cleared by the
	// send that landed.
	runner.round(context.Background())
	inFlight, _ := runner.Pending()
	time.Sleep(time.Millisecond)
	runner.round(context.Background())
	runner.Delivered(inFlight.ObservedAt)
	if _, ok := runner.Pending(); !ok {
		t.Fatal("delivering an older round cleared a newer one")
	}
}

// Every per-source cap can be satisfied at once and still make a body the
// server will not take, so a node that holds that many copies must lose
// copies rather than lose its whole report. The replication state and
// every observation survive: those are what a verdict is made of.
func TestANodeWithTooManyCopiesStillReportsItsState(t *testing.T) {
	report := Report{
		Schema: Schema, ObservedAt: time.Now().UTC(),
		Declaration: Declaration{Path: DeclarationPath, State: StateRead, Sources: MaxBackups + 1},
		Databases: []Database{{
			Observation: Observation{Name: "ledger", Source: "local:/var/run/postgresql:5432", ObservedAt: time.Now().UTC(), State: StateUnreadable, Reason: ReasonUnreachable},
		}},
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for source := range MaxBackups {
		backup := Backup{
			Observation: Observation{Name: "bulk", Source: "/usr/bin/restic snapshots", ObservedAt: time.Now().UTC(), State: StateRead},
			Tool:        ToolRestic,
		}
		for copyIndex := range MaxCopies {
			paths := make([]string, MaxPaths)
			for i := range paths {
				paths[i] = "/srv/" + strings.Repeat("deep-directory-name/", 11)
			}
			finished := base.Add(time.Duration(copyIndex) * time.Hour)
			backup.Copies = append(backup.Copies, Copy{
				ID:         fmt.Sprintf("%02d-%04x%04x", source, copyIndex, copyIndex),
				FinishedAt: &finished,
				Covers:     Covers{Paths: paths},
			})
		}
		report.Backups = append(report.Backups, backup)
	}
	if Fits(report) {
		t.Fatal("a report at every cap at once fits, so there is nothing to trim and this test proves nothing")
	}

	trimmed := trimToFit(report)
	if !Fits(trimmed) {
		body, _ := json.Marshal(trimmed)
		t.Fatalf("the trimmed report is still %d bytes, over %d", len(body), MaxReportBytes)
	}
	if len(trimmed.Databases) != 1 || trimmed.Databases[0].Reason != ReasonUnreachable {
		t.Fatalf("trimming dropped the database finding: %+v", trimmed.Databases)
	}
	if len(trimmed.Backups) != MaxBackups {
		t.Fatalf("trimming dropped backup sources: %d of %d left", len(trimmed.Backups), MaxBackups)
	}
	kept := 0
	for _, backup := range trimmed.Backups {
		if !backup.CopiesTruncated {
			t.Fatalf("source %q lost copies and does not say so", backup.Name)
		}
		if backup.State != StateRead {
			t.Fatalf("trimming changed a source's state to %q", backup.State)
		}
		kept += len(backup.Copies)
		// Whatever is left has to be the copies a recovery would use.
		for i := 1; i < len(backup.Copies); i++ {
			if backup.Copies[i-1].FinishedAt.After(*backup.Copies[i].FinishedAt) {
				t.Fatal("the kept copies are not in order, so the newest cannot be read off the end")
			}
		}
		if len(backup.Copies) > 0 && backup.Copies[len(backup.Copies)-1].FinishedAt.Before(base.Add((MaxCopies-1)*time.Hour)) {
			t.Fatalf("the newest copy was trimmed away and an older one kept: %v", backup.Copies[len(backup.Copies)-1].FinishedAt)
		}
	}
	if kept == 0 {
		t.Fatal("every copy was trimmed away")
	}
}

// A report that already fits is not touched, so nothing says truncated
// when nothing was.
func TestAReportThatFitsIsNotTrimmed(t *testing.T) {
	finished := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	report := Report{
		Schema: Schema, ObservedAt: time.Now().UTC(),
		Backups: []Backup{{
			Observation: Observation{Name: "tape", State: StateRead},
			Tool:        ToolResultFile,
			Copies:      []Copy{{ID: "a", FinishedAt: &finished}, {ID: "b"}},
		}},
	}
	trimmed := trimToFit(report)
	if trimmed.Backups[0].CopiesTruncated {
		t.Fatal("a report that fits was reported as truncated")
	}
	if len(trimmed.Backups[0].Copies) != 2 || trimmed.Backups[0].Copies[0].ID != "a" {
		t.Fatalf("a report that fits was reordered or shortened: %+v", trimmed.Backups[0].Copies)
	}
}
