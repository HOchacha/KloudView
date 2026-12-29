package protection

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Why this runs on a goroutine of its own.
//
// Everything it reads can hang. A primary under a lock storm answers a
// statistics query in minutes; pgBackRest walks a repository that may be on
// an NFS mount at the other site; restic talks to object storage. The
// agent's main loop sends the heartbeat that decides whether this node
// looks alive at all, and the metrics behind every alert. If a round of
// protection reads happened on that loop, one wedged database would stop
// the node reporting, and a disaster recovery feature would be the thing
// that made the node look down.
//
// So the runner reads on its own schedule and publishes whole rounds. The
// main loop only ever takes the last finished one, which is a map lookup.
// Every read inside a round carries its own deadline, and ObservedAt on
// each finding says how old it is, because a report that is three minutes
// stale and says so is evidence and one that pretends to be current is not.

// Interval is how often a round runs, measured from the end of the last
// one. Replication state moves faster than this, but a reader of the
// evidence wants the state of a node rather than a trace of its LSNs, and
// every finding carries the time it was taken.
const Interval = 2 * time.Minute

// ReadTimeout is the deadline on one source. It is generous because the
// alternative to a slow answer is no evidence at all, and nothing waits on
// this.
const ReadTimeout = 15 * time.Second

// Runner reads the declared sources on a loop and keeps the last finished
// round.
type Runner struct {
	path        string
	interval    time.Duration
	readTimeout time.Duration
	loader      Loader
	postgres    PostgresReader
	mysql       MySQLReader
	backups     BackupReader
	now         func() time.Time

	mu sync.Mutex
	// report is the last finished round, and ready says a round has
	// finished at all. Before the first one the agent reports nothing
	// rather than an empty report, because an empty report is a claim.
	report  Report
	ready   bool
	pending bool
}

// NewRunner reads the host's declaration at the fixed path.
func NewRunner() *Runner { return newRunner(DeclarationPath, Interval, ReadTimeout) }

func newRunner(path string, interval, readTimeout time.Duration) *Runner {
	return &Runner{path: path, interval: interval, readTimeout: readTimeout}
}

// Run reads a round, then another every interval, until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	for {
		r.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.interval):
		}
	}
}

// round reads everything the declaration names and publishes the result as
// one report. A source that fails is in the report as a failure; a round
// never ends early, because the sources that could be read are evidence
// whatever happened to the one that could not.
func (r *Runner) round(ctx context.Context) {
	declared := r.loader.Load(r.path)
	report := Report{
		Schema:     Schema,
		ObservedAt: r.clock(),
		Declaration: Declaration{
			Path: r.path, State: declared.State, Digest: declared.Digest,
			Reason: declared.Reason, Sources: len(declared.Postgres) + len(declared.MySQL) + len(declared.Backups),
		},
		Databases: []Database{},
		Backups:   []Backup{},
	}
	if declared.State != StateRead && declared.State != DeclarationMissing {
		slog.Warn("protection declaration refused", "path", r.path, "state", declared.State, "reason", declared.Reason)
	}
	// Each read gets its own deadline, so one source that hangs costs the
	// round its own slice of time and nothing more. Nothing waits on the
	// round itself: the agent's main loop reads only finished ones.
	for _, source := range declared.Postgres {
		bounded, cancel := context.WithTimeout(ctx, r.readTimeout)
		report.Databases = append(report.Databases, r.postgres.ReadDatabase(bounded, source))
		cancel()
	}
	for _, source := range declared.MySQL {
		bounded, cancel := context.WithTimeout(ctx, r.readTimeout)
		report.Databases = append(report.Databases, r.mysql.ReadDatabase(bounded, source))
		cancel()
	}
	for _, source := range declared.Backups {
		bounded, cancel := context.WithTimeout(ctx, r.readTimeout)
		report.Backups = append(report.Backups, r.backups.Read(bounded, source))
		cancel()
	}
	r.publish(trimToFit(report))
}

func (r *Runner) clock() time.Time {
	if r.now != nil {
		return r.now().UTC()
	}
	return time.Now().UTC()
}

func (r *Runner) publish(report Report) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.report, r.ready, r.pending = report, true, true
}

// Latest is the last finished round, and false until one has finished. The
// agent's main loop calls this; it takes a mutex and copies a struct and
// can never block on a database.
func (r *Runner) Latest() (Report, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report, r.ready
}

// Pending is the last finished round if it has not reached the server
// yet. It does not clear the flag: a round that says archiving has started
// failing must not be lost because the server was restarting, so it stays
// pending until Delivered says it landed.
func (r *Runner) Pending() (Report, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ready || !r.pending {
		return Report{}, false
	}
	return r.report, true
}

// Delivered marks the round observed at this time as sent. It names the
// round so that one finishing while a send was in flight is not cleared
// along with the one that landed.
func (r *Runner) Delivered(observedAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.report.ObservedAt.Equal(observedAt) {
		r.pending = false
	}
}

// Fits says whether a report is inside the size the server takes.
func Fits(report Report) bool {
	body, err := json.Marshal(report)
	return err == nil && len(body) <= MaxReportBytes
}

// trimToFit drops backup copies until the report is inside MaxReportBytes.
//
// The per-source caps do not compose: 32 sources of 64 copies each is
// inside every one of them and well over the body the server takes, and a
// node with several large restic repositories gets there without anything
// being wrong. Refusing the whole report would mean a node that reports
// nothing at all, for as long as it holds that many copies -- the silence
// this collection exists to break.
//
// So copies go instead, newest kept, and each source that loses any says
// so. The newest copy is the one a recovery would use; the hundredth
// oldest is a retention fact. Everything else in the report stays: the
// replication state and every observation, including every failure, is
// what a verdict is made of and none of it is ever dropped.
func trimToFit(report Report) Report {
	// Bounded by construction: each pass halves the longest copy list, so
	// the lists are empty within log2(MaxCopies) passes per source.
	for range MaxBackups * 8 {
		if Fits(report) {
			return report
		}
		longest := -1
		for i, backup := range report.Backups {
			if longest < 0 || len(backup.Copies) > len(report.Backups[longest].Copies) {
				longest = i
			}
		}
		if longest < 0 || len(report.Backups[longest].Copies) == 0 {
			return report
		}
		backup := report.Backups[longest]
		copies := backup.Copies
		// Keep the newer half. A tool that lists oldest first and one that
		// lists newest first disagree, so the order is made here rather
		// than assumed: a copy with no finish time sorts oldest, because an
		// undated copy is not the one to recover from.
		slices.SortStableFunc(copies, func(a, b Copy) int {
			switch {
			case a.FinishedAt == nil && b.FinishedAt == nil:
				return 0
			case a.FinishedAt == nil:
				return -1
			case b.FinishedAt == nil:
				return 1
			}
			return a.FinishedAt.Compare(*b.FinishedAt)
		})
		backup.Copies = copies[len(copies)-len(copies)/2:]
		backup.CopiesTruncated = true
		report.Backups[longest] = backup
	}
	return report
}
