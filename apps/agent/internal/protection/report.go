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

// Database is one database server the declaration names. Cluster is nil
// when the Observation says unreadable, and is never a zero value standing
// in for one that could not be read.
type Database struct {
	Observation
	// Engine is which database program this reading came from, one of
	// DatabaseEngines. It is absent in a report from an agent older than
	// MySQL support, which read only PostgreSQL, so an empty value reads as
	// postgresql and the PostgreSQL reader leaves it empty for that reason:
	// a report from a PostgreSQL cluster is the same bytes it has always
	// been.
	Engine  string   `json:"engine,omitempty"`
	Cluster *Cluster `json:"cluster,omitempty"`
}

// DatabaseEngines are every value Database.Engine takes. An empty value is
// postgresql and is not in this list, because the list is what a new agent
// writes and the empty value is what an old one wrote.
var DatabaseEngines = []string{"postgresql", "mysql", "mariadb"}

const (
	EnginePostgreSQL = "postgresql"
	EngineMySQL      = "mysql"
	EngineMariaDB    = "mariadb"
)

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
	DatabaseName      string `json:"databaseName"`
	DatabaseSizeBytes *int64 `json:"databaseSizeBytes,omitempty"`
	// Distribution is which build of the engine this is, in the server's own
	// words: "MySQL Community Server - GPL", "mariadb.org binary
	// distribution", "Percona Server". Empty from PostgreSQL, whose
	// distribution is not a fact any rule turns on and which is left out to
	// keep its report the bytes it has always been.
	Distribution string `json:"distribution,omitempty"`
	// DataDirectory is where the server itself says its data is. It settles
	// the one question service discovery cannot: a packaged mysqld is started
	// from a configuration file with no path in its command line, so the node
	// reports a service that holds data and no directory it holds it in. Read
	// from MySQL and MariaDB only; PostgreSQL would answer the same question
	// through pg_read_all_settings and deliberately is not asked, so that a
	// PostgreSQL report does not change at all in this release.
	DataDirectory string `json:"dataDirectory,omitempty"`
	// ReadOnly and SuperReadOnly are whether the server refuses writes.
	// Reported by MySQL and MariaDB, where a replica is only as read-only as
	// somebody remembered to make it: a replica that accepts writes has
	// transactions its source does not, and a failover back loses them. Nil
	// from PostgreSQL, where a standby refuses writes by being a standby.
	ReadOnly      *bool `json:"readOnly,omitempty"`
	SuperReadOnly *bool `json:"superReadOnly,omitempty"`
	// Membership is Group Replication or Galera membership, where the server
	// is in one. It sits here rather than under Primary or Standby because a
	// member of either is replicating whatever its role says, and reading one
	// as a server with no replication at all would report the opposite of the
	// truth.
	Membership *Membership `json:"membership,omitempty"`
	Primary    *Primary    `json:"primary,omitempty"`
	Standby    *Standby    `json:"standby,omitempty"`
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
	// BinaryLog is what Archive is on MySQL and MariaDB, and the two are
	// reported apart because they are not the same thing. PostgreSQL's
	// archiver pushes each segment somewhere else and counts its failures; a
	// binary log is written where the data is and keeps no such count. A
	// reader that took one for the other would report a point-in-time
	// recovery that needs the disk the disaster takes.
	BinaryLog *BinaryLog `json:"binaryLog,omitempty"`
	// SemiSync is the only setting on these engines under which a source
	// waits for a replica before telling a client the commit happened. Nil on
	// PostgreSQL, where Replica.SyncState says the same thing per standby.
	SemiSync *SemiSync `json:"semiSync,omitempty"`
	// GTID is this server's own global transaction identifier state, which is
	// what a replica's position is compared against.
	GTID *GTID `json:"gtid,omitempty"`
	// StandbysReason is why the list of connected replicas is not what this
	// server would say, empty where it is. On MySQL and MariaDB the statement
	// that names each replica needs a privilege this product refuses to ask
	// for -- REPLICATION SLAVE lets an account stream the binary log, which is
	// every row of every table -- so a least-privilege account is answered by
	// a thinner reading or by none. Standbys being empty beside a reason is
	// "nobody told us", and Standbys being empty with no reason is "this
	// server has no replicas". Always empty on PostgreSQL, where pg_monitor
	// answers the question outright.
	StandbysReason string `json:"standbysReason,omitempty"`
}

// BinaryLog is the log that makes a point between copies reachable on MySQL
// and MariaDB.
//
// Where it is kept is the question this struct cannot answer and must not
// appear to. The files are on the server's own disk unless something copies
// them elsewhere, and nothing here can see whether anything does. So the
// figures below say how far back this server alone could replay to, and
// whether a copy of that log survives the disaster is a question for the
// backup evidence and the operator's declaration.
type BinaryLog struct {
	// Enabled is log_bin. Off means there is no point between copies to go
	// back to at all: a deletion can only be undone as far as the newest
	// backup.
	Enabled bool `json:"enabled"`
	// Format is ROW, STATEMENT or MIXED. MySQL 8.4 has only ROW; MariaDB
	// still offers all three, and a STATEMENT log cannot always be replayed
	// into the same result it first produced.
	Format string `json:"format,omitempty"`
	// RowImage is FULL, MINIMAL or NOBLOB. A MINIMAL image records only the
	// columns a statement changed, which is enough to replay the change and
	// not enough to read a deleted row back out of.
	RowImage string `json:"rowImage,omitempty"`
	// ExpireSeconds is how long the server keeps a file before purging it.
	// Zero is a figure and not an absence -- it means "keep them forever" --
	// so Expires says which of the two this is.
	ExpireSeconds int64 `json:"expireSeconds"`
	Expires       bool  `json:"expires"`
	// Files, TotalBytes and OldestFile are what the server still holds.
	// OldestFile is as far back as this server alone could replay to.
	Files           int    `json:"files"`
	TotalBytes      *int64 `json:"totalBytes,omitempty"`
	OldestFile      string `json:"oldestFile,omitempty"`
	CurrentFile     string `json:"currentFile,omitempty"`
	CurrentPosition *int64 `json:"currentPosition,omitempty"`
	// SyncBinlog and InnodbFlushLogAtTrxCommit are what the server promises
	// about a commit it has already acknowledged. Only one and one mean an
	// acknowledged commit survives the host losing power; anything else means
	// some acknowledged commits go with the machine, which is a recovery
	// point objective the server chose and nobody declared.
	SyncBinlog                *int64 `json:"syncBinlog,omitempty"`
	InnodbFlushLogAtTrxCommit *int64 `json:"innodbFlushLogAtTrxCommit,omitempty"`
}

// SemiSync is semi-synchronous replication as the source sees it.
//
// It is the only arrangement on these engines that could promise no data
// loss, and it promises it only while every field below holds at once. The
// one that catches people is Status: when the timeout elapses with no
// replica answering, the source falls back to asynchronous replication on
// its own, writes a line in its error log, and goes on accepting commits.
// Nothing tells the application, and nothing tells a monitoring system that
// reads only whether semi-synchronous replication is enabled.
type SemiSync struct {
	// Enabled is rpl_semi_sync_source_enabled, or the _master_ spelling on
	// MariaDB and on MySQL before 8.0.26.
	Enabled bool `json:"enabled"`
	// Status is whether the source is waiting for acknowledgements right now.
	Status bool `json:"status"`
	// WaitPoint is AFTER_SYNC or AFTER_COMMIT. Only AFTER_SYNC withholds a
	// commit from other clients until a replica has it; under AFTER_COMMIT
	// another client can read a transaction that a failover would still lose.
	// MariaDB has no such setting and commits after the wait, which is
	// AFTER_SYNC in effect; it is reported as empty rather than as a value
	// the server did not give.
	WaitPoint string `json:"waitPoint,omitempty"`
	// TimeoutMS is how long the source waits before giving up on a replica
	// and continuing without one.
	TimeoutMS *int64 `json:"timeoutMs,omitempty"`
	// WaitNoReplica says the source keeps waiting when no replica is
	// connected at all. With it off, the last replica disconnecting turns
	// synchronous replication into asynchronous replication and says nothing.
	WaitNoReplica *bool `json:"waitNoReplica,omitempty"`
	// Clients is how many replicas the source counts as semi-synchronous,
	// which is not the same as how many are connected.
	Clients *int64 `json:"clients,omitempty"`
}

// GTID is global transaction identifier state.
//
// MySQL has a gtid_mode that can be off, and a server with it off can only
// be followed by a file name and a byte offset, which no second source can
// be repointed at. MariaDB always carries identifiers and has no such
// setting. Known says whether the server has the setting at all, so "off"
// and "this engine has no such thing" are not the same answer.
type GTID struct {
	Known bool   `json:"known"`
	Mode  string `json:"mode,omitempty"`
	// Set is the identifiers themselves, as the server writes them. It is
	// clipped: a server that has followed many sources has an unbounded set,
	// and the whole of it is not what any verdict turns on.
	Set          string `json:"set,omitempty"`
	SetTruncated bool   `json:"setTruncated,omitempty"`
	// Transactions is how many transactions Set names, counted before it was
	// clipped. It is the one figure here that means the same thing on both
	// engines and that two of these can be subtracted from one another. Nil
	// where the set would not parse, never 0.
	Transactions *int64 `json:"transactions,omitempty"`
}

// Replica is one connected standby as the primary sees it. The byte
// figures are how far behind the primary's own write position each stage
// is; the lag durations are how long ago the primary sent what the standby
// has now acknowledged, and are nil before the standby has acknowledged
// anything, never 0.
type Replica struct {
	ApplicationName string `json:"applicationName"`
	// Identifier is the replica's own identity as the source reports it:
	// Replica_UUID on MySQL, the server id on MariaDB. It is what ties a
	// source's view of a replica to that replica's own report, because MySQL
	// and MariaDB have nothing an operator can set to the name this product
	// knows the source by, the way application_name is set in a PostgreSQL
	// standby's primary_conninfo. Empty on PostgreSQL, where
	// ApplicationName does that job.
	Identifier string `json:"identifier,omitempty"`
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
	// Applier is a MySQL or MariaDB replica's own view of how far behind it
	// is, which is what the LSN fields above are on PostgreSQL. Nil on
	// PostgreSQL.
	Applier *Applier `json:"applier,omitempty"`
}

// Applier is a MySQL or MariaDB replica's own view of how far behind it is.
//
// The reading everybody reaches for is SecondsBehind, and it is the figure
// most likely to mislead a reader in this whole report. What it can and
// cannot prove is written on the field itself, and the reason the positions
// and the identifier sets are beside it is that none of them is enough
// alone.
type Applier struct {
	// SourceIdentifier is the server this replica believes it is following:
	// Source_UUID on MySQL, Source_Server_Id on MariaDB. A replica following
	// a server that is not the one this group declares is a copy of
	// something else, and no amount of lag would show that.
	SourceIdentifier string `json:"sourceIdentifier,omitempty"`
	// IOThread and SQLThread are the server's own words for whether each
	// thread is running: Yes, No, or Connecting. They are kept as the words
	// they are because Connecting is neither of the other two: a replica that
	// is retrying is not cut off for good and is not receiving either.
	IOThread  string `json:"ioThread,omitempty"`
	SQLThread string `json:"sqlThread,omitempty"`
	// ReadFile and ReadPosition are how far this replica has read from the
	// source's binary log; AppliedFile and AppliedPosition how far it has
	// applied. Both pairs are in the source's own coordinates, so they can be
	// subtracted from one another only while the file names agree.
	ReadFile        string `json:"readFile,omitempty"`
	ReadPosition    *int64 `json:"readPosition,omitempty"`
	AppliedFile     string `json:"appliedFile,omitempty"`
	AppliedPosition *int64 `json:"appliedPosition,omitempty"`
	// Received is every transaction this replica has taken from its source,
	// and Applied every one it has run. PendingTransactions is how many are
	// in the first and not the second, which is the only figure here that
	// means the same thing on both engines and across a change of source.
	// Nil, never 0, where either set was absent or would not parse.
	Received            *GTID  `json:"received,omitempty"`
	Applied             *GTID  `json:"applied,omitempty"`
	PendingTransactions *int64 `json:"pendingTransactions,omitempty"`
	// SecondsBehind is Seconds_Behind_Source exactly as the server gives it,
	// and nil for NULL, which is a different answer from 0.
	//
	// What it proves: that the transaction this replica applied last was
	// written on its source about this long ago, by the replica's own clock
	// against a timestamp its source wrote.
	//
	// What it does not prove, which is most of what people read into it:
	//
	//   - It is measured against what this replica has received, not against
	//     what the source has written. A replica whose receiving thread has
	//     fallen behind applies what little it has promptly and reports a
	//     small figure while being far behind its source.
	//   - NULL where either thread is not running. A replica that stopped an
	//     hour ago reports no figure at all rather than a large one.
	//   - 0 on an idle source, which is right, and 0 the moment a stopped
	//     applier is started again before it has applied anything, which is
	//     not.
	//   - On a deliberately delayed replica it counts the delay, so a replica
	//     working perfectly reports its whole delay as lag.
	//   - It is the replica's clock minus a timestamp from the source's
	//     clock, so two hosts whose clocks disagree move it by the
	//     difference.
	//
	// So it is reported, and nothing in a verdict places a recovery point
	// from it alone.
	SecondsBehind *int64 `json:"secondsBehind,omitempty"`
	// DelaySeconds is SOURCE_DELAY: a replica told to stay this far behind
	// its source on purpose. It is the one kind of replica that stands
	// between a deletion and the data, for as long as the delay lasts.
	DelaySeconds int64 `json:"delaySeconds"`
	// RemainingDelaySeconds is how much of the delay is left on a transaction
	// the replica is holding back right now, and nil when it is holding none.
	RemainingDelaySeconds *int64 `json:"remainingDelaySeconds,omitempty"`
	// The replica's own words about why a thread stopped, with the numbers
	// the server gave. An applier stopped on an error stays stopped until
	// somebody acts, whatever its positions say.
	LastIOErrorNumber  int64  `json:"lastIoErrorNumber,omitempty"`
	LastIOError        string `json:"lastIoError,omitempty"`
	LastSQLErrorNumber int64  `json:"lastSqlErrorNumber,omitempty"`
	LastSQLError       string `json:"lastSqlError,omitempty"`
	// AutoPosition says this replica follows identifiers rather than a file
	// name and an offset, which is what lets it be pointed at another source
	// without being rebuilt.
	AutoPosition bool `json:"autoPosition,omitempty"`
	// SemiSync is whether this replica acknowledges a transaction before its
	// source commits, as the replica itself reports it.
	SemiSync *bool `json:"semiSync,omitempty"`
}

// Membership is Group Replication or Galera membership.
//
// A member of either is replicating whether or not it has a replica thread,
// so a reading that found no replica thread must never be reported as a
// server nobody replicates. Where the membership itself could not be read,
// Readable is false and Reason says why, and that is reported rather than
// taken for an absence.
type Membership struct {
	// Technology is group-replication or galera.
	Technology string `json:"technology"`
	Readable   bool   `json:"readable"`
	Reason     string `json:"reason,omitempty"`
	// State is the server's own word for this member's state: ONLINE,
	// RECOVERING, ERROR, OFFLINE for Group Replication; Synced, Donor,
	// Joining for Galera.
	State string `json:"state,omitempty"`
	// Members and MembersOnline are how many the server counts. A member of
	// a group that has lost quorum is still a member.
	Members       *int64 `json:"members,omitempty"`
	MembersOnline *int64 `json:"membersOnline,omitempty"`
	// Primary says this member accepts writes, where the technology has one
	// that does.
	Primary *bool `json:"primary,omitempty"`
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

// BackupTools are every value Backup.Tool takes. One value covers Percona
// XtraBackup and mariabackup: the two write the same metadata under two
// spellings of the same file names, so which of them took a copy is read
// from the copy rather than declared, and an operator cannot get it wrong.
var BackupTools = []string{"pgbackrest", "restic", "result-file", "xtrabackup"}

const (
	ToolPgBackRest = "pgbackrest"
	ToolRestic     = "restic"
	ToolResultFile = "result-file"
	ToolXtraBackup = "xtrabackup"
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
	// XtraBackup is what an XtraBackup or mariabackup copy's own metadata
	// says, and is set by no other tool.
	XtraBackup *XtraBackupCopy `json:"xtrabackup,omitempty"`
}

// XtraBackupCopy is a physical copy of a MySQL or MariaDB data directory, as
// the copy's own xtrabackup_checkpoints and xtrabackup_info describe it.
// mariabackup writes the same two documents and sets the same fields here.
//
// The distinction this exists for is Prepared. A copy that has been taken
// and not prepared is a complete directory of data files that InnoDB will
// refuse to open, because the redo log written during the copy has not been
// applied to it yet. On disk it is the same size, the same shape and the
// same files as a copy that would start, so nothing but this says which it
// is, and a node holding nothing but unprepared copies has no recovery its
// operator could perform today.
type XtraBackupCopy struct {
	// Prepared says the redo log has been applied, from backup_type:
	// full-prepared and log-applied say it has, full-backuped and
	// incremental say it has not. It is what the tool recorded and nothing
	// more: a prepared copy still has to be whole, decompressed, decrypted
	// and complete to restore, so this being true is necessary and is not
	// sufficient. Nil on a backup_type from a release this agent was not
	// written against, never false, because reading an unknown word as
	// prepared would report a copy as better than it is.
	Prepared *bool `json:"prepared,omitempty"`
	// FromLSN and ToLSN are the log sequence numbers this copy spans. They
	// are how a chain is checked: an incremental's FromLSN is its base's
	// ToLSN, so a chain with a copy missing from the middle is a chain no
	// copy ends where the next one begins. LastLSN is where the log had
	// reached when the copy finished, and FlushedLSN where it had reached
	// when the copy began. Nil where the metadata gave no such figure,
	// never 0, which is a real LSN: it is what a full backup starts from.
	FromLSN    *int64 `json:"fromLsn,omitempty"`
	ToLSN      *int64 `json:"toLsn,omitempty"`
	LastLSN    *int64 `json:"lastLsn,omitempty"`
	FlushedLSN *int64 `json:"flushedLsn,omitempty"`
	// BinlogFile, BinlogPosition and BinlogGTIDSet are where in the binary
	// log this copy ends, which is what makes a point between copies
	// reachable: a recovery replays the log from here. They are coordinates
	// and not secrets, and they are the only part of the line the tool wrote
	// them on that is reported.
	BinlogFile     string `json:"binlogFile,omitempty"`
	BinlogPosition *int64 `json:"binlogPosition,omitempty"`
	BinlogGTIDSet  string `json:"binlogGtidSet,omitempty"`
	// Compressed, Encrypted and Partial each say the copy cannot be restored
	// as it stands even when Prepared is true. A compressed or encrypted
	// copy has to be turned back into data files first, and a partial one
	// holds some of the server's databases and the metadata does not say
	// which. Nil where the metadata said nothing, which is not the same as
	// no.
	Compressed *bool `json:"compressed,omitempty"`
	Encrypted  *bool `json:"encrypted,omitempty"`
	Partial    *bool `json:"partial,omitempty"`
	// Format is file or xbstream. An xbstream copy is one archive and not a
	// directory of data files, so it has to be extracted before it can be
	// prepared at all.
	Format string `json:"format,omitempty"`
	// ToolName is xtrabackup or mariabackup, as the copy records it. A copy
	// mariabackup took is prepared with mariabackup, and the two tools are
	// not interchangeable, so this decides which command an operator runs.
	ToolName string `json:"toolName,omitempty"`
	// ServerVersion is the server the copy was taken from. A copy does not
	// restore onto an older server, and a MariaDB copy does not restore onto
	// MySQL at all.
	ServerVersion string `json:"serverVersion,omitempty"`
	// UUID is the tool's own identifier for this copy, which survives the
	// directory being renamed or moved. Copy.ID is the directory, because
	// that is what an operator restores from.
	UUID string `json:"uuid,omitempty"`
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
	// MaxBackupMetadataBytes is the most of one backup's own metadata file
	// the agent reads. A real xtrabackup_checkpoints is five lines and an
	// xtrabackup_info twenty, so anything near this is not one of them and is
	// reported as too-large rather than read in part.
	MaxBackupMetadataBytes = 64 << 10
	// MaxBackupDirectories is how many entries the agent reads from a backup
	// directory before calling it too-large. Which copies are the newest is
	// only knowable from the metadata inside them, so a directory this agent
	// cannot read through is refused rather than answered from the first
	// MaxCopies names it happened to see. The bound is a decade of daily
	// copies, well past any retention a site keeps on one disk.
	MaxBackupDirectories = 4096
	// MaxReportBytes is the most the agent sends and the server takes.
	MaxReportBytes = 512 << 10
)
