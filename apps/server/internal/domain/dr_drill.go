package domain

import (
	"strings"
	"time"
)

// What a restore drill leaves behind.
//
// A drill is one host restoring one backup into a dedicated directory, starting
// the database from it, asking it whether the data came back, measuring how
// long each part took and removing it again. This is the record of that, as the
// agent sends it and as the readiness engine reads it.
//
// It is deliberately not the recovery drill a financial regulator asks for.
// That one switches operations to a recovery centre with people following a
// written procedure, and nothing here does any of that. Everywhere this record
// is shown says so, because a bank told its yearly obligation is met when it is
// not is worse off than a bank told nothing.

// Drill statuses, as the agent records them.
const (
	DrillPassed  = "passed"
	DrillFailed  = "failed"
	DrillRefused = "refused"
	DrillRunning = "running"
)

// Drill clean-up outcomes.
const (
	DrillCleanupRemoved = "removed"
	DrillCleanupFailed  = "failed"
	DrillCleanupPending = "pending"
)

// DrillCheck is one question asked of what came back, and what the answer
// proves. Detail is the agent's own sentence: it says what the check proves
// and what it does not, and it is shown as it is.
type DrillCheck struct {
	Check  string `json:"check"`
	Target string `json:"target"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// DrillRecord is one drill, start to finish.
type DrillRecord struct {
	ID      string `json:"id"`
	GroupID string `json:"groupId"`
	// Node is where the drill ran, which is not where the data normally lives:
	// a drill on the recovery site's own host proves more than one beside the
	// primary, and the readiness engine reads the difference.
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName,omitempty"`
	SiteID   string `json:"siteId,omitempty"`
	SiteName string `json:"siteName,omitempty"`
	// OnRecoverySite is whether the host this ran on is at the group's recovery
	// site. Decided by the server from the site the node is in, not by the
	// agent: a host does not know what it is a recovery site for.
	OnRecoverySite bool `json:"onRecoverySite"`

	// Drill is the declared entry's name; Tool is pgbackrest or restic; Source
	// is the stanza or repository it restored from; Copy is the backup or
	// snapshot it restored.
	Drill  string `json:"drill"`
	Tool   string `json:"tool"`
	Source string `json:"source"`
	Copy   string `json:"copy,omitempty"`

	// Who asked for it and who approved it. A drill writes a copy of real
	// customer data onto a host, so both are part of the record and neither is
	// optional in a procedure that could store one.
	RequestedBy string `json:"requestedBy,omitempty"`
	ApprovedBy  string `json:"approvedBy,omitempty"`
	RunID       string `json:"runId,omitempty"`
	StepID      string `json:"stepId,omitempty"`
	// CustomerDataBasisRequired is whether this group's profile asks for one
	// at all, decided by the server from the group's own profile as
	// OnRecoverySite is. Without it a record with no basis would read the same
	// whether none was asked for or none was given, and those are different
	// answers: the first is a group the rule does not speak to, the second is a
	// drill an auditor has to ask about.
	CustomerDataBasisRequired bool `json:"customerDataBasisRequired,omitempty"`
	// CustomerDataBasis is what the person who asked for this drill recorded
	// about why a copy of real customer data may be restored, where the group
	// follows a profile whose rules speak about customer information in a
	// test. The server takes it off the run and the host never sees it: a host
	// that could set it would be writing its own permission. Empty where none
	// was asked for, and empty on a drill that did not come from a run.
	CustomerDataBasis string `json:"customerDataBasis,omitempty"`

	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Status     string     `json:"status"`
	Stage      string     `json:"stage,omitempty"`
	Reason     string     `json:"reason,omitempty"`

	// Seconds is each measured stage: prepare, restore, recover, checks,
	// cleanup, total.
	Seconds   map[string]float64 `json:"seconds,omitempty"`
	DataBytes int64              `json:"dataBytes,omitempty"`

	// What the restored cluster said about itself.
	SystemIdentifier string     `json:"systemIdentifier,omitempty"`
	ServerVersion    string     `json:"serverVersion,omitempty"`
	PointLSN         string     `json:"pointLsn,omitempty"`
	PointAt          *time.Time `json:"pointAt,omitempty"`

	Checks   []DrillCheck `json:"checks,omitempty"`
	Disabled []string     `json:"disabled,omitempty"`

	Cleanup      string `json:"cleanup"`
	CleanupProof string `json:"cleanupProof,omitempty"`

	// Target is what the group had signed up to when this drill was first
	// reported. The server writes it and never takes it from the host.
	Target *RecoveryTarget `json:"target,omitempty"`

	ReceivedAt time.Time `json:"receivedAt"`
}

// Passed is the only reading of this record that counts as a drill that
// worked: the restore succeeded, every check passed, and what it restored was
// removed from the host afterwards. A drill that worked and left a copy of a
// bank's data on a host is not a drill anybody should be told passed.
func (r DrillRecord) Passed() bool {
	if r.Status != DrillPassed || r.Cleanup != DrillCleanupRemoved {
		return false
	}
	for _, check := range r.Checks {
		if !check.Passed {
			return false
		}
	}
	return len(r.Checks) > 0
}

// RestoreSeconds is how long the restore itself took, which is the figure a
// recovery time is compared with. Zero when the drill never got that far.
func (r DrillRecord) RestoreSeconds() float64 { return r.Seconds["restore"] }

// TotalSeconds is the whole drill, restore, recovery, checks and clean-up.
func (r DrillRecord) TotalSeconds() float64 { return r.Seconds["total"] }

// MeasuredSeconds is what this drill measured of a recovery: the restore and
// the recovery that follows it, without the checks a real recovery would not
// run or the clean-up it would not do.
func (r DrillRecord) MeasuredSeconds() float64 {
	return r.Seconds["restore"] + r.Seconds["recover"]
}

// MajorVersion is the database major version this copy restored under, read
// from what the restored cluster reported. Empty for a file drill and for a
// drill that never started anything.
func (r DrillRecord) MajorVersion() string {
	major, _, found := strings.Cut(r.ServerVersion, ".")
	if !found {
		return strings.TrimSpace(r.ServerVersion)
	}
	return strings.TrimSpace(major)
}

// PointMeasured is whether this drill read a moment in time out of the
// restored cluster, rather than only a write-ahead log position. A backup
// whose own log carries no commit has a position and no moment, and no data
// loss can be measured against it.
func (r DrillRecord) PointMeasured() bool { return r.PointAt != nil }

// Age is how long ago this drill finished, or since it started for one that
// never finished.
func (r DrillRecord) Age(now time.Time) time.Duration {
	at := r.StartedAt
	if r.FinishedAt != nil {
		at = *r.FinishedAt
	}
	if at.IsZero() || now.Before(at) {
		return 0
	}
	return now.Sub(at)
}

// FailedChecks are the questions this drill asked and got the wrong answer to,
// which is what a reader of a failed drill wants first.
func (r DrillRecord) FailedChecks() []DrillCheck {
	var failed []DrillCheck
	for _, check := range r.Checks {
		if !check.Passed {
			failed = append(failed, check)
		}
	}
	return failed
}

// NewestPassedDrill is the newest drill of these that counts as one that
// worked, and NewestDrill the newest of any kind. Both read the list the store
// returns and neither assumes it is sorted.
func NewestPassedDrill(records []DrillRecord) (DrillRecord, bool) {
	return newestDrill(records, func(record DrillRecord) bool { return record.Passed() })
}

// NewestFinishedDrill is the newest drill that came to an end, passed or
// failed. A drill still running is not evidence of anything yet.
func NewestFinishedDrill(records []DrillRecord) (DrillRecord, bool) {
	return newestDrill(records, func(record DrillRecord) bool {
		return record.Status == DrillPassed || record.Status == DrillFailed
	})
}

func newestDrill(records []DrillRecord, wanted func(DrillRecord) bool) (DrillRecord, bool) {
	var newest DrillRecord
	found := false
	for _, record := range records {
		if !wanted(record) {
			continue
		}
		if !found || drillAt(record).After(drillAt(newest)) {
			newest, found = record, true
		}
	}
	return newest, found
}

func drillAt(record DrillRecord) time.Time {
	if record.FinishedAt != nil {
		return *record.FinishedAt
	}
	return record.StartedAt
}
