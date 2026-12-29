// Package protection reads the state of what would be needed to recover a
// service on this node: PostgreSQL replication and the backups that have
// been taken. It reports facts and never a verdict. Whether a node is
// protected well enough is decided elsewhere, from this evidence.
//
// Three rules shape every type here.
//
// A reading that could not be taken says so. Every finding carries an
// [Observation], whose State is read or unreadable and whose Reason names
// why. Nothing uses a zero value to mean "fine": a lag that was not
// reported is a nil pointer, not 0, so unreadable never reads as healthy
// and absent never reads as caught up.
//
// Nothing secret is read. The queries name their columns, and the ones
// that carry a password are not among them: pg_stat_wal_receiver.conninfo
// holds primary_conninfo as written, password and all, and archive_command
// holds whatever the repository needs. Neither is selected, reported or
// logged. Source on an observation names where a reading came from in terms
// a person can act on, with no connection string in it.
//
// The agent reads only what the host declares. The declaration is a
// root-owned file on this machine, never something the server sends, so a
// compromised server cannot point this code at another database or another
// command.
package protection

import "time"

// Schema is the report shape this agent writes. The server takes this and
// every older one, so an old server reading a new report and a new server
// reading an old one both work.
const Schema = 1

// Report is one node's protection evidence as of ObservedAt.
type Report struct {
	Schema      int         `json:"schema"`
	ObservedAt  time.Time   `json:"observedAt"`
	Declaration Declaration `json:"declaration"`
	Databases   []Database  `json:"databases"`
	Backups     []Backup    `json:"backups"`
}

// Declaration is the state of the host's declaration file. A file others
// can write is refused rather than read, and the refusal is reported: a
// node whose declaration was tampered with must not look like a node with
// nothing to protect.
type Declaration struct {
	Path string `json:"path"`
	// State is one of DeclarationStates.
	State string `json:"state"`
	// Digest is the first 16 hex digits of the file's SHA-256, so a reader
	// can see the declaration changed without the file being sent anywhere.
	Digest string `json:"digest,omitempty"`
	// Reason says what was wrong with the file, naming no path inside it.
	Reason string `json:"reason,omitempty"`
	// Sources is how many databases and backups the file declares.
	Sources int `json:"sources"`
}

// DeclarationStates are every value Declaration.State takes.
//
// read: the file was read and it is owned by root and writable by nobody
// else. missing: there is no such file, so this node declares nothing.
// unsafe-permissions: the file, or a directory above it, can be written by
// someone other than root. malformed: it is not a document this agent
// reads. too-large: it is over MaxDeclarationBytes.
var DeclarationStates = []string{"read", "missing", "unsafe-permissions", "malformed", "too-large"}

const (
	DeclarationMissing   = "missing"
	DeclarationUnsafe    = "unsafe-permissions"
	DeclarationMalformed = "malformed"
	DeclarationTooLarge  = "too-large"
)

// Observation is when one reading was taken, where it came from, and why it
// could not be taken. Every finding embeds one, so there is exactly one
// place that says whether what follows is evidence.
type Observation struct {
	// Name is the name the declaration gave this source.
	Name string `json:"name"`
	// Source names what was read: a socket directory and port, a host and
	// port, a command, or a file path. Never a connection string.
	Source     string    `json:"source"`
	ObservedAt time.Time `json:"observedAt"`
	// DurationMS is how long the read took, so a near-timeout is visible
	// before it becomes a timeout.
	DurationMS int64 `json:"durationMs"`
	// State is read or unreadable.
	State string `json:"state"`
	// Reason is one of UnreadableReasons, and is set when State is
	// unreadable.
	Reason string `json:"reason,omitempty"`
	// Detail is the tool's or the driver's own words, with nothing secret
	// in it.
	Detail string `json:"detail,omitempty"`
}

// Observation states.
const (
	StateRead       = "read"
	StateUnreadable = "unreadable"
)

// UnreadableReasons are every value Observation.Reason takes. Each says
// something different to whoever has to fix it, which is why there is no
// single "error".
//
// missing: the file or directory is not there. not-configured: the tool is
// installed but this source is not set up in it. no-permission: the agent
// account may not read it. tool-absent: the command is not installed.
// timed-out: the read was cut off at its deadline. unreachable: the
// database or repository did not answer. malformed: the answer is not
// something this agent reads. too-large: the answer is over its cap.
var UnreadableReasons = []string{"missing", "not-configured", "no-permission", "tool-absent", "timed-out", "unreachable", "malformed", "too-large"}

const (
	ReasonMissing       = "missing"
	ReasonNotConfigured = "not-configured"
	ReasonNoPermission  = "no-permission"
	ReasonToolAbsent    = "tool-absent"
	ReasonTimedOut      = "timed-out"
	ReasonUnreachable   = "unreachable"
	ReasonMalformed     = "malformed"
	ReasonTooLarge      = "too-large"
)

// Database is one PostgreSQL cluster the declaration names. Cluster is nil
// when the Observation says unreadable, and is never a zero value standing
// in for one that could not be read.
type Database struct {
	Observation
	Cluster *Cluster `json:"cluster,omitempty"`
}

// Cluster is what a cluster says about itself. Role decides which of
// Primary and Standby is set; exactly one of them is.
type Cluster struct {
	// Role is primary or standby, from pg_is_in_recovery().
	Role string `json:"role"`
	// SystemIdentifier is the cluster's own identity. A standby that was
	// rebuilt from somewhere else has a different one from its primary, and
	// no amount of replication lag would show that.
	SystemIdentifier string `json:"systemIdentifier"`
	TimelineID       int64  `json:"timelineId"`
	Version          string `json:"version"`
	ServerVersionNum int    `json:"serverVersionNum"`
	// DatabaseName is the database that was connected to, and
	// DatabaseSizeBytes is its size, not the cluster's.
	DatabaseName      string   `json:"databaseName"`
	DatabaseSizeBytes *int64   `json:"databaseSizeBytes,omitempty"`
	Primary           *Primary `json:"primary,omitempty"`
	Standby           *Standby `json:"standby,omitempty"`
}

// Cluster roles.
const (
	RolePrimary = "primary"
	RoleStandby = "standby"
)

// Primary is a primary's view: who is connected to it, what WAL it is
// holding for them, and whether archiving is working.
type Primary struct {
	CurrentLSN string    `json:"currentLsn,omitempty"`
	Standbys   []Replica `json:"standbys"`
	Slots      []Slot    `json:"slots"`
	Archive    Archive   `json:"archive"`
}

// Replica is one connected standby as the primary sees it. The byte
// figures are how far behind the primary's own write position each stage
// is; the lag durations are how long ago the primary sent what the standby
// has now acknowledged, and are nil before the standby has acknowledged
// anything, never 0.
type Replica struct {
	ApplicationName string `json:"applicationName"`
	// ClientAddress is the address the standby connected from, empty for
	// one connected over a local socket.
	ClientAddress     string     `json:"clientAddress,omitempty"`
	State             string     `json:"state"`
	SyncState         string     `json:"syncState"`
	SentLSN           string     `json:"sentLsn,omitempty"`
	WriteLSN          string     `json:"writeLsn,omitempty"`
	FlushLSN          string     `json:"flushLsn,omitempty"`
	ReplayLSN         string     `json:"replayLsn,omitempty"`
	SentBehindBytes   *int64     `json:"sentBehindBytes,omitempty"`
	WriteBehindBytes  *int64     `json:"writeBehindBytes,omitempty"`
	FlushBehindBytes  *int64     `json:"flushBehindBytes,omitempty"`
	ReplayBehindBytes *int64     `json:"replayBehindBytes,omitempty"`
	WriteLagMS        *int64     `json:"writeLagMs,omitempty"`
	FlushLagMS        *int64     `json:"flushLagMs,omitempty"`
	ReplayLagMS       *int64     `json:"replayLagMs,omitempty"`
	ReplyAt           *time.Time `json:"replyAt,omitempty"`
}

// Slot is one replication slot. A slot nothing is using still holds WAL,
// which is how a primary fills its disk after a standby is decommissioned,
// so Active and RetainedBytes are reported whether or not anyone is reading.
type Slot struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Active bool   `json:"active"`
	// WALStatus is reserved, extended, unreserved or lost, as the server
	// gives it. lost means WAL this slot needed is already gone.
	WALStatus        string `json:"walStatus,omitempty"`
	RestartLSN       string `json:"restartLsn,omitempty"`
	RetainedBytes    *int64 `json:"retainedBytes,omitempty"`
	SafeWALSizeBytes *int64 `json:"safeWalSizeBytes,omitempty"`
}

// Archive is pg_stat_archiver together with archive_mode. The command
// itself is never read: it carries repository credentials on many hosts.
type Archive struct {
	// Mode is off, on or always.
	Mode            string     `json:"mode"`
	ArchivedCount   int64      `json:"archivedCount"`
	LastArchivedWAL string     `json:"lastArchivedWal,omitempty"`
	LastArchivedAt  *time.Time `json:"lastArchivedAt,omitempty"`
	FailedCount     int64      `json:"failedCount"`
	LastFailedWAL   string     `json:"lastFailedWal,omitempty"`
	LastFailedAt    *time.Time `json:"lastFailedAt,omitempty"`
	StatsResetAt    *time.Time `json:"statsResetAt,omitempty"`
}

// Standby is a standby's view of how far behind it is.
//
// Telling "idle and caught up" from "behind" is the whole reason these
// fields are kept apart. The obvious measure,
// now() - pg_last_xact_replay_timestamp(), grows without bound on a standby
// whose primary is simply not writing, because that timestamp is the time
// of the last transaction replayed and an idle primary produces none. It
// reports an hour of lag on a standby that is byte-for-byte current.
//
// The facts that settle it:
//
//   - PendingReplayBytes is ReceiveLSN minus ReplayLSN. Zero means
//     everything this standby has received has been applied.
//   - Upstream.Connected and Upstream.Status say whether the sender is
//     still there, so "nothing arrived" is told apart from "nothing was
//     sent".
//   - Upstream.LatestEndAt is when the primary last sent anything, which
//     does advance on an idle primary because of keepalives.
//   - LastTransactionReplayAt is reported as the timestamp it is, with its
//     age beside it, so a reader can see the age is large and the pending
//     bytes are zero at the same time.
type Standby struct {
	ReceiveLSN string `json:"receiveLsn,omitempty"`
	ReplayLSN  string `json:"replayLsn,omitempty"`
	// PendingReplayBytes is what has been received and not yet replayed.
	PendingReplayBytes *int64 `json:"pendingReplayBytes,omitempty"`
	ReplayPaused       bool   `json:"replayPaused"`
	// ReplayPausedState is not paused, pause requested or paused.
	ReplayPausedState string `json:"replayPausedState,omitempty"`
	// LastTransactionReplayAt is nil on a standby that has replayed no
	// transaction since it started, which is not the same as one that
	// replayed its last transaction long ago.
	LastTransactionReplayAt    *time.Time `json:"lastTransactionReplayAt,omitempty"`
	LastTransactionReplayAgeMS *int64     `json:"lastTransactionReplayAgeMs,omitempty"`
	Upstream                   Upstream   `json:"upstream"`
}

// Upstream is the WAL receiver's state. Configured says primary_conninfo
// has a value, without saying what it is: that string holds the replication
// password on most installations and is never read.
type Upstream struct {
	Configured bool `json:"configured"`
	// Connected says pg_stat_wal_receiver has a row, which it does only
	// while a receiver process is running.
	Connected bool `json:"connected"`
	// Status is streaming, catchup, startup or stopping, as the server
	// gives it.
	Status               string     `json:"status,omitempty"`
	SenderHost           string     `json:"senderHost,omitempty"`
	SenderPort           int        `json:"senderPort,omitempty"`
	SlotName             string     `json:"slotName,omitempty"`
	LatestEndLSN         string     `json:"latestEndLsn,omitempty"`
	LatestEndAt          *time.Time `json:"latestEndAt,omitempty"`
	LastMessageSendAt    *time.Time `json:"lastMessageSendAt,omitempty"`
	LastMessageReceiptAt *time.Time `json:"lastMessageReceiptAt,omitempty"`
}

// Backup is one backup source the declaration names: a pgBackRest stanza, a
// restic repository, or a result file a backup tool or script wrote after a
// run.
type Backup struct {
	Observation
	// Tool is one of BackupTools.
	Tool string `json:"tool"`
	// Repository is the repository label, as the tool gives it.
	Repository string `json:"repository,omitempty"`
	// ToolError is the error state the tool reported about the source as a
	// whole, in its own words. A tool that answered with an error about a
	// repository is still a read: the answer is the evidence.
	ToolError string `json:"toolError,omitempty"`
	// File is set for a result file and says what the times in it mean.
	File   *ResultFile `json:"file,omitempty"`
	Copies []Copy      `json:"copies"`
	// CopiesTruncated says the source has more copies than MaxCopies and
	// the newest were kept.
	CopiesTruncated bool `json:"copiesTruncated,omitempty"`
}

// BackupTools are every value Backup.Tool takes.
var BackupTools = []string{"pgbackrest", "restic", "result-file"}

const (
	ToolPgBackRest = "pgbackrest"
	ToolRestic     = "restic"
	ToolResultFile = "result-file"
)

// Copy is one backup copy. Every time is as the tool recorded it, and a
// time the tool did not record is nil rather than the zero time.
type Copy struct {
	ID string `json:"id"`
	// Type is the tool's own word for what kind of copy this is: full,
	// diff, incr for pgBackRest, snapshot for restic, whatever a result
	// file says.
	Type       string     `json:"type,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	SizeBytes  *int64     `json:"sizeBytes,omitempty"`
	Repository string     `json:"repository,omitempty"`
	// Result is the tool's own word for how the run ended.
	Result string `json:"result,omitempty"`
	// Error is the tool's error for this copy, if it gave one.
	Error    string   `json:"error,omitempty"`
	Covers   Covers   `json:"covers"`
	Location Location `json:"location"`
	// Deletable says whether this copy may be removed, when the tool or the
	// file says. Nil means nothing said, which is not the same as no.
	Deletable    *bool         `json:"deletable,omitempty"`
	Verification *Verification `json:"verification,omitempty"`
}

// Covers is what a copy would restore.
type Covers struct {
	Paths    []string `json:"paths,omitempty"`
	Database string   `json:"database,omitempty"`
}

// Location is where the copy is, in the site's own words. A copy on the
// same disk as the thing it protects is not a disaster recovery copy, and
// only the site can say which is which.
type Location struct {
	Site   string `json:"site,omitempty"`
	Medium string `json:"medium,omitempty"`
}

// Verification is whether the copy was checked after it was written, and
// when. A backup nobody has read back is not known to restore.
type Verification struct {
	// Result is passed, failed or none, as the tool or the file gives it.
	Result string     `json:"result"`
	At     *time.Time `json:"at,omitempty"`
}

// ResultFile says what a result file's own times mean. It is set only when
// the file was read: a file that is missing or malformed is an unreadable
// Observation, because there is no content to date.
type ResultFile struct {
	// State is one of ResultFileStates.
	State string `json:"state"`
	// Version is the file format version the file declared.
	Version int `json:"version"`
	// WrittenAt is the run's finish time, which is what age is measured
	// from.
	WrittenAt  *time.Time `json:"writtenAt,omitempty"`
	AgeSeconds *int64     `json:"ageSeconds,omitempty"`
	// MaxAgeSeconds is the window the declaration gave for this source. A
	// file older than it is stale: a backup that should run nightly and
	// last wrote three days ago is evidence of a backup that stopped.
	MaxAgeSeconds int64 `json:"maxAgeSeconds,omitempty"`
}

// ResultFileStates are every value ResultFile.State takes.
//
// current: the file's finish time is inside the declared window.
// stale: it is older than the window. future-dated: it is ahead of the
// agent's clock, so a clock somewhere is wrong and no time in the file can
// be trusted. undated: the file gave no finish time, so its age is unknown.
var ResultFileStates = []string{"current", "stale", "future-dated", "undated"}

const (
	FileCurrent     = "current"
	FileStale       = "stale"
	FileFutureDated = "future-dated"
	FileUndated     = "undated"
)

// Caps on one node's report. The agent holds itself to these and the
// server refuses a report past them, so a node cannot grow the body
// without bound and a node with hundreds of snapshots still reports its
// newest ones rather than nothing. Each cap that bites is reported:
// Backup.CopiesTruncated says copies were dropped.
const (
	MaxDatabases        = 16
	MaxBackups          = 32
	MaxCopies           = 64
	MaxStandbys         = 32
	MaxSlots            = 32
	MaxPaths            = 16
	MaxNameChars        = 64
	MaxTextChars        = 256
	MaxDeclarationBytes = 64 << 10
	// MaxToolBytes is the most of a backup tool's output the agent reads. A
	// longer answer is reported as too-large rather than parsed in part.
	MaxToolBytes = 4 << 20
	// MaxResultFileBytes is the most of a result file the agent reads. The
	// format is a few dozen fields.
	MaxResultFileBytes = 256 << 10
	// MaxReportBytes is the most the agent sends and the server takes.
	MaxReportBytes = 512 << 10
)
