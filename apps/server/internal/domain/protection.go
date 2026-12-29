package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A node's protection evidence: the state of PostgreSQL replication and of
// the backups that have been taken, as the agent read it. It is facts and
// never a verdict. Whether a node is protected well enough is decided
// elsewhere, from this.
//
// These types mirror apps/agent/internal/protection. The two are separate
// Go modules, so nothing but docs/contracts/agent-server.json ties them
// together, and both test suites read it.
//
// Two shapes matter to a reader of this file. An [Observation] is on every
// finding and says whether what follows is evidence at all: a reading that
// could not be taken is unreadable with a reason, never a zero value that
// reads as healthy. And every figure a server might not report is a
// pointer, so "no lag reported" is nil rather than 0.

// ProtectionSchema is the newest report shape this server reads. It takes
// every older one too, so an agent that has not been updated keeps working.
const ProtectionSchema = 1

// Caps on one report. A report past any of them is refused whole: a partly
// accepted report would be evidence with a hole in it that nothing names.
const (
	MaxProtectionBytes     = 512 << 10
	MaxProtectionDatabases = 16
	MaxProtectionBackups   = 32
	MaxProtectionCopies    = 64
	MaxProtectionStandbys  = 32
	MaxProtectionSlots     = 32
	MaxProtectionPaths     = 16
	MaxProtectionName      = 64
	MaxProtectionText      = 256
	// MaxProtectionHistory is how many changes are kept per node. A change
	// is written only when the signature moves, so this is not a sample
	// log: it is the list of times the node's protection state was
	// different, which is what "since when" is read from.
	MaxProtectionHistory = 100
)

// ProtectionReport is one node's evidence as of ObservedAt.
type ProtectionReport struct {
	Schema      int                   `json:"schema"`
	ObservedAt  time.Time             `json:"observedAt"`
	Declaration ProtectionDeclaration `json:"declaration"`
	Databases   []ProtectionDatabase  `json:"databases"`
	Backups     []ProtectionBackup    `json:"backups"`
}

// ProtectionDeclaration is the state of the host's declaration file: the
// root-owned file that says what to read. A file others can write is
// refused rather than read, so a node whose declaration was tampered with
// does not look like a node with nothing to protect.
type ProtectionDeclaration struct {
	Path    string `json:"path"`
	State   string `json:"state"`
	Digest  string `json:"digest,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Sources int    `json:"sources"`
}

// ProtectionDeclarationStates are every value a declaration's State takes.
var ProtectionDeclarationStates = []string{"read", "missing", "unsafe-permissions", "malformed", "too-large"}

// ProtectionObservation is when a reading was taken, where it came from,
// and why it could not be taken.
type ProtectionObservation struct {
	Name string `json:"name"`
	// Source names what was read in terms a person can act on: a socket
	// directory and port, a host and port, a command, or a file path. It is
	// never a connection string, because those carry passwords.
	Source     string    `json:"source"`
	ObservedAt time.Time `json:"observedAt"`
	DurationMS int64     `json:"durationMs"`
	State      string    `json:"state"`
	Reason     string    `json:"reason,omitempty"`
	Detail     string    `json:"detail,omitempty"`
}

// Observation states.
const (
	ProtectionRead       = "read"
	ProtectionUnreadable = "unreadable"
)

// ProtectionStates are every value an observation's State takes.
var ProtectionStates = []string{ProtectionRead, ProtectionUnreadable}

// ProtectionUnreadableReasons are every value an observation's Reason
// takes. Each says something different to whoever has to fix it.
var ProtectionUnreadableReasons = []string{"missing", "not-configured", "no-permission", "tool-absent", "timed-out", "unreachable", "malformed", "too-large"}

// ProtectionDatabase is one PostgreSQL cluster. Cluster is nil when the
// observation says unreadable.
type ProtectionDatabase struct {
	ProtectionObservation
	// Engine is which database answered: postgresql, mysql or mariadb. It is
	// empty in every report written before this product read more than one
	// engine, and empty reads as postgresql for that reason. Nothing that
	// touches a position, a log or a durability setting may read it as
	// anything else, because the units and the vocabulary differ by engine
	// and a figure read in the wrong unit is a verdict better than the truth.
	Engine  string             `json:"engine,omitempty"`
	Cluster *ProtectionCluster `json:"cluster,omitempty"`
}

// Database engines a report can name. Empty is PostgreSQL.
const (
	ProtectionEnginePostgreSQL = "postgresql"
	ProtectionEngineMySQL      = "mysql"
	ProtectionEngineMariaDB    = "mariadb"
)

// ProtectionEngines are every value a database reading's Engine takes, and
// empty, which is postgresql. See docs/contracts/agent-server.json.
var ProtectionEngines = []string{
	ProtectionEnginePostgreSQL, ProtectionEngineMySQL, ProtectionEngineMariaDB,
}

// engine is the engine this reading came from, with empty read as PostgreSQL.
func (d *ProtectionDatabase) engine() string {
	if d == nil || d.Engine == "" {
		return ProtectionEnginePostgreSQL
	}
	return d.Engine
}

// ProtectionCluster is what a cluster says about itself. Role decides which
// of Primary and Standby is set.
type ProtectionCluster struct {
	Role string `json:"role"`
	// SystemIdentifier is the cluster's own identity. A standby rebuilt
	// from somewhere else has a different one from its primary, which no
	// amount of lag would show.
	SystemIdentifier  string             `json:"systemIdentifier"`
	TimelineID        int64              `json:"timelineId"`
	Version           string             `json:"version"`
	ServerVersionNum  int                `json:"serverVersionNum"`
	DatabaseName      string             `json:"databaseName"`
	DatabaseSizeBytes *int64             `json:"databaseSizeBytes,omitempty"`
	Primary           *ProtectionPrimary `json:"primary,omitempty"`
	Standby           *ProtectionStandby `json:"standby,omitempty"`
	// Distribution and DataDirectory are the flavour string the server gives
	// for itself and where it says its data lives. The second is the value
	// that answers "data directory not found" for a service whose command
	// line did not say.
	Distribution  string `json:"distribution,omitempty"`
	DataDirectory string `json:"dataDirectory,omitempty"`
	// ReadOnly and SuperReadOnly are whether the server refuses writes. They
	// are pointers because a server that has no such setting is a different
	// answer from one that has it off: MariaDB has no super_read_only.
	ReadOnly      *bool `json:"readOnly,omitempty"`
	SuperReadOnly *bool `json:"superReadOnly,omitempty"`
	// Membership is Group Replication or Galera. A member of either is
	// replicating whether or not it has a replica thread.
	Membership *ProtectionMembership `json:"membership,omitempty"`
}

// Cluster roles.
const (
	ProtectionRolePrimary = "primary"
	ProtectionRoleStandby = "standby"
)

// ProtectionRoles are every value a cluster's Role takes.
var ProtectionRoles = []string{ProtectionRolePrimary, ProtectionRoleStandby}

// ProtectionPrimary is a primary's view: who is connected, what WAL is
// being held for them, and whether archiving works.
type ProtectionPrimary struct {
	CurrentLSN string              `json:"currentLsn,omitempty"`
	Standbys   []ProtectionReplica `json:"standbys"`
	Slots      []ProtectionSlot    `json:"slots"`
	Archive    ProtectionArchive   `json:"archive"`
	// BinaryLog, SemiSync and GTID are the MySQL and MariaDB side of the same
	// three questions Archive, SyncState and CurrentLSN answer for
	// PostgreSQL: how far back a point between copies reaches, what a commit
	// this server acknowledged is promised, and where this server's own
	// position is for a replica to be measured against.
	BinaryLog *ProtectionBinaryLog `json:"binaryLog,omitempty"`
	SemiSync  *ProtectionSemiSync  `json:"semiSync,omitempty"`
	GTID      *ProtectionGTID      `json:"gtid,omitempty"`
	// StandbysReason is why Standbys is not what this server would say, empty
	// where it is. Standbys empty beside a reason is "nobody told us";
	// Standbys empty with no reason is "this server has no replicas". The
	// statement that names each replica needs a privilege this product
	// refuses to ask for on MySQL and MariaDB, so the distinction is real
	// there and is the whole purpose of this field.
	StandbysReason string `json:"standbysReason,omitempty"`
}

// ProtectionReplica is one connected standby as the primary sees it.
type ProtectionReplica struct {
	ApplicationName string `json:"applicationName"`
	// Identifier is this replica's own identity as the source reports it, in
	// the terms the replica reports for itself. It is what matches a source's
	// view of a replica to that replica's own reading, where
	// ApplicationName cannot: MySQL and MariaDB have nothing an operator can
	// set to the name this product knows a replica by. Empty where the
	// reading that would have named it was not permitted.
	Identifier        string     `json:"identifier,omitempty"`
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

// ProtectionSlot is one replication slot. A slot nothing is using still
// holds WAL, which is how a primary fills its disk after a standby is
// decommissioned.
type ProtectionSlot struct {
	Name             string `json:"name"`
	Type             string `json:"type"`
	Active           bool   `json:"active"`
	WALStatus        string `json:"walStatus,omitempty"`
	RestartLSN       string `json:"restartLsn,omitempty"`
	RetainedBytes    *int64 `json:"retainedBytes,omitempty"`
	SafeWALSizeBytes *int64 `json:"safeWalSizeBytes,omitempty"`
}

// ProtectionArchive is pg_stat_archiver with archive_mode. The archive
// command itself is never collected: it carries repository credentials on
// many hosts.
type ProtectionArchive struct {
	Mode            string     `json:"mode"`
	ArchivedCount   int64      `json:"archivedCount"`
	LastArchivedWAL string     `json:"lastArchivedWal,omitempty"`
	LastArchivedAt  *time.Time `json:"lastArchivedAt,omitempty"`
	FailedCount     int64      `json:"failedCount"`
	LastFailedWAL   string     `json:"lastFailedWal,omitempty"`
	LastFailedAt    *time.Time `json:"lastFailedAt,omitempty"`
	StatsResetAt    *time.Time `json:"statsResetAt,omitempty"`
}

// ProtectionStandby is a standby's view of how far behind it is.
//
// The fields are kept apart so that "idle and caught up" can be told from
// "behind". The obvious measure, now() minus the last transaction replay
// timestamp, grows without bound on a standby whose primary is not
// writing, because an idle primary produces no transactions to replay. It
// reports an hour of lag on a standby that is byte-for-byte current.
// PendingReplayBytes is what has been received and not applied, and
// Upstream says whether the sender is still there, so a reader has both
// without having to guess.
type ProtectionStandby struct {
	ReceiveLSN                 string             `json:"receiveLsn,omitempty"`
	ReplayLSN                  string             `json:"replayLsn,omitempty"`
	PendingReplayBytes         *int64             `json:"pendingReplayBytes,omitempty"`
	ReplayPaused               bool               `json:"replayPaused"`
	ReplayPausedState          string             `json:"replayPausedState,omitempty"`
	LastTransactionReplayAt    *time.Time         `json:"lastTransactionReplayAt,omitempty"`
	LastTransactionReplayAgeMS *int64             `json:"lastTransactionReplayAgeMs,omitempty"`
	Upstream                   ProtectionUpstream `json:"upstream"`
	// Applier is the MySQL and MariaDB answer to the same question the fields
	// above answer for PostgreSQL, in that engine's own terms and units.
	Applier *ProtectionApplier `json:"applier,omitempty"`
}

// ProtectionUpstream is the WAL receiver's state. Configured says
// primary_conninfo has a value without saying what it is: that string holds
// the replication password on most installations and is never read.
type ProtectionUpstream struct {
	Configured           bool       `json:"configured"`
	Connected            bool       `json:"connected"`
	Status               string     `json:"status,omitempty"`
	SenderHost           string     `json:"senderHost,omitempty"`
	SenderPort           int        `json:"senderPort,omitempty"`
	SlotName             string     `json:"slotName,omitempty"`
	LatestEndLSN         string     `json:"latestEndLsn,omitempty"`
	LatestEndAt          *time.Time `json:"latestEndAt,omitempty"`
	LastMessageSendAt    *time.Time `json:"lastMessageSendAt,omitempty"`
	LastMessageReceiptAt *time.Time `json:"lastMessageReceiptAt,omitempty"`
}

// ProtectionBackup is one backup source: a pgBackRest stanza, a restic
// repository, or a result file a backup tool or script wrote after a run.
type ProtectionBackup struct {
	ProtectionObservation
	Tool       string `json:"tool"`
	Repository string `json:"repository,omitempty"`
	// ToolError is the error the tool reported about the source as a whole,
	// in its own words. A tool that answered with an error is still a read:
	// the answer is the evidence.
	ToolError       string           `json:"toolError,omitempty"`
	File            *ProtectionFile  `json:"file,omitempty"`
	Copies          []ProtectionCopy `json:"copies"`
	CopiesTruncated bool             `json:"copiesTruncated,omitempty"`
}

// ProtectionBackupTools are every value a backup's Tool takes.
var ProtectionBackupTools = []string{"pgbackrest", "xtrabackup", "restic", "result-file"}

// ProtectionCopy is one backup copy, with every time as the tool recorded
// it. A time the tool did not record is nil, not the zero time.
type ProtectionCopy struct {
	ID         string             `json:"id"`
	Type       string             `json:"type,omitempty"`
	StartedAt  *time.Time         `json:"startedAt,omitempty"`
	FinishedAt *time.Time         `json:"finishedAt,omitempty"`
	SizeBytes  *int64             `json:"sizeBytes,omitempty"`
	Repository string             `json:"repository,omitempty"`
	Result     string             `json:"result,omitempty"`
	Error      string             `json:"error,omitempty"`
	Covers     ProtectionCovers   `json:"covers"`
	Location   ProtectionLocation `json:"location"`
	// Deletable is nil when nothing said, which is not the same as no.
	Deletable    *bool                   `json:"deletable,omitempty"`
	Verification *ProtectionVerification `json:"verification,omitempty"`
	// XtraBackup is what an XtraBackup or mariabackup copy's own metadata
	// recorded, and nil for every other tool. It has to exist here even
	// though only one rule reads it, because the protection endpoint decodes
	// with DisallowUnknownFields: a copy carrying a field this type does not
	// have makes the whole report a 400, and the whole report is every
	// database reading on that node as well as its backups.
	XtraBackup *ProtectionXtraBackupCopy `json:"xtrabackup,omitempty"`
}

// ProtectionXtraBackupCopy is what XtraBackup or mariabackup recorded about
// one physical copy. See docs/contracts/agent-server.json; the agent writes
// it in apps/agent/internal/protection.
type ProtectionXtraBackupCopy struct {
	// Prepared says the redo log has been applied. A copy that is complete
	// and not prepared will not start, and on disk it is indistinguishable
	// from one that would, so this is the difference between a backup and a
	// directory of files. Nil, never false, on a backup_type nobody has
	// taught the agent, because reading an unknown word as prepared would
	// report a copy as better than it is.
	Prepared *bool `json:"prepared,omitempty"`
	// FromLSN and ToLSN are the log sequence numbers this copy spans, and are
	// how a chain is checked: an incremental's FromLSN is its base's ToLSN.
	// Nil where the metadata gave no figure, never 0, which is a real LSN.
	FromLSN    *int64 `json:"fromLsn,omitempty"`
	ToLSN      *int64 `json:"toLsn,omitempty"`
	LastLSN    *int64 `json:"lastLsn,omitempty"`
	FlushedLSN *int64 `json:"flushedLsn,omitempty"`
	// Where in the binary log this copy ends, which is what makes a moment
	// between copies reachable. Coordinates, not secrets.
	BinlogFile     string `json:"binlogFile,omitempty"`
	BinlogPosition *int64 `json:"binlogPosition,omitempty"`
	BinlogGTIDSet  string `json:"binlogGtidSet,omitempty"`
	// Each says the copy cannot be restored as it stands even where Prepared
	// is true. Nil where the metadata said nothing, which is not no.
	Compressed *bool `json:"compressed,omitempty"`
	Encrypted  *bool `json:"encrypted,omitempty"`
	Partial    *bool `json:"partial,omitempty"`
	// Format is file or xbstream; an xbstream copy is one archive and has to
	// be extracted before it can be prepared at all.
	Format string `json:"format,omitempty"`
	// ToolName is xtrabackup or mariabackup. The two are not interchangeable,
	// so this decides which command an operator runs.
	ToolName      string `json:"toolName,omitempty"`
	ServerVersion string `json:"serverVersion,omitempty"`
	UUID          string `json:"uuid,omitempty"`
}

// restorable reports whether this copy could be restored as it stands, and
// whether the metadata said enough to tell. Prepared is necessary and is not
// sufficient: a prepared copy that is still compressed, encrypted or partial
// is a copy somebody has more work to do on before it is data.
func (x *ProtectionXtraBackupCopy) restorable() (bool, bool) {
	if x == nil || x.Prepared == nil {
		return false, false
	}
	if !*x.Prepared {
		return false, true
	}
	for _, blocked := range []*bool{x.Compressed, x.Encrypted, x.Partial} {
		if blocked != nil && *blocked {
			return false, true
		}
	}
	return true, true
}

// ProtectionCovers is what a copy would restore.
type ProtectionCovers struct {
	Paths    []string `json:"paths,omitempty"`
	Database string   `json:"database,omitempty"`
}

// ProtectionLocation is where the copy is, in the site's own words. A copy
// on the same disk as the thing it protects is not a disaster recovery
// copy, and only the site can say which is which.
type ProtectionLocation struct {
	Site   string `json:"site,omitempty"`
	Medium string `json:"medium,omitempty"`
}

// ProtectionVerification is whether the copy was read back after it was
// written, and when. A backup nobody has restored is not known to restore.
type ProtectionVerification struct {
	Result string     `json:"result"`
	At     *time.Time `json:"at,omitempty"`
}

// ProtectionFile says what a result file's own times mean. It is set only
// when the file was read: a missing or malformed file is an unreadable
// observation, because there is no content to date.
type ProtectionFile struct {
	State         string     `json:"state"`
	Version       int        `json:"version"`
	WrittenAt     *time.Time `json:"writtenAt,omitempty"`
	AgeSeconds    *int64     `json:"ageSeconds,omitempty"`
	MaxAgeSeconds int64      `json:"maxAgeSeconds,omitempty"`
}

// ProtectionFileStates are every value a result file's State takes.
//
// current: the finish time is inside the declared window. stale: older than
// the window, which is evidence of a backup that stopped running.
// future-dated: ahead of the agent's clock, so a clock is wrong and no time
// in the file can be trusted. undated: no finish time was given.
var ProtectionFileStates = []string{"current", "stale", "future-dated", "undated"}

// StoredProtectionReport is one node's latest report as the server keeps
// it. Since is when the current signature was first seen, which is the
// question an operator asks first: not what the state is, but how long it
// has been that way.
type StoredProtectionReport struct {
	NodeID     string           `json:"nodeId"`
	AgentID    string           `json:"agentId"`
	ObservedAt time.Time        `json:"observedAt"`
	ReceivedAt time.Time        `json:"receivedAt"`
	Signature  string           `json:"signature"`
	Since      time.Time        `json:"since"`
	Report     ProtectionReport `json:"report"`
}

// ProtectionChange is one entry of a node's change history: the signature
// the node moved to and when it was first seen.
type ProtectionChange struct {
	NodeID    string           `json:"nodeId"`
	At        time.Time        `json:"at"`
	Signature string           `json:"signature"`
	Report    ProtectionReport `json:"report"`
}

// ProtectionSignature is the part of a report that a person would call a
// change, as a hex digest.
//
// It deliberately leaves out everything that moves on its own. LSNs, byte
// counts, lag durations, archived counts, copy sizes and every timestamp
// change on every report from a healthy node; a history keyed on those
// would be a sample log, and "since when" read from it would always answer
// "a few seconds ago". What is in the signature is what someone would be
// called about: which side of replication a cluster is on, whether its
// upstream is connected, whether archiving is on and whether it is failing,
// which standbys and slots exist and what state they are in, whether each
// source could be read at all and why not, and which copy is the newest.
func ProtectionSignature(report ProtectionReport) string {
	var b strings.Builder
	writeField := func(parts ...string) {
		for _, part := range parts {
			b.WriteString(part)
			b.WriteByte(0x1f)
		}
		b.WriteByte('\n')
	}
	writeField("schema", strconv.Itoa(report.Schema))
	writeField("declaration", report.Declaration.State, report.Declaration.Digest, report.Declaration.Reason, strconv.Itoa(report.Declaration.Sources))
	for _, database := range report.Databases {
		writeField("database", database.Name, database.Source, database.State, database.Reason)
		cluster := database.Cluster
		if cluster == nil {
			continue
		}
		writeField("cluster", cluster.Role, cluster.SystemIdentifier, strconv.FormatInt(cluster.TimelineID, 10), cluster.Version)
		if primary := cluster.Primary; primary != nil {
			// The failure counter is in the signature as a yes or no, not as
			// its value: one more failed archive is the same news as the
			// first, and the count itself climbs on every report.
			writeField("archive", primary.Archive.Mode, strconv.FormatBool(primary.Archive.FailedCount > 0), primary.Archive.LastFailedWAL)
			for _, standby := range primary.Standbys {
				writeField("standby", standby.ApplicationName, standby.ClientAddress, standby.State, standby.SyncState)
			}
			for _, slot := range primary.Slots {
				writeField("slot", slot.Name, slot.Type, strconv.FormatBool(slot.Active), slot.WALStatus)
			}
		}
		if standby := cluster.Standby; standby != nil {
			upstream := standby.Upstream
			writeField("upstream", strconv.FormatBool(upstream.Configured), strconv.FormatBool(upstream.Connected), upstream.Status, upstream.SenderHost, strconv.Itoa(upstream.SenderPort), upstream.SlotName)
			writeField("replay", strconv.FormatBool(standby.ReplayPaused), standby.ReplayPausedState)
		}
	}
	for _, backup := range report.Backups {
		newest := ""
		for _, copy := range backup.Copies {
			if copy.FinishedAt != nil && (newest == "" || copy.ID > newest) {
				newest = copy.ID
			}
		}
		writeField("backup", backup.Name, backup.Tool, backup.Source, backup.State, backup.Reason, backup.ToolError, strconv.Itoa(len(backup.Copies)), newest)
		if file := backup.File; file != nil {
			writeField("file", file.State, strconv.Itoa(file.Version))
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:16])
}

// CheckProtectionReport says why a report is not one this server keeps. The
// message names the field so an agent's log says what to fix, and carries
// nothing read from the node.
func CheckProtectionReport(report ProtectionReport) error {
	switch {
	case report.Schema < 1 || report.Schema > ProtectionSchema:
		return fmt.Errorf("report schema %d is not one this server reads (1 to %d)", report.Schema, ProtectionSchema)
	case report.ObservedAt.IsZero():
		return fmt.Errorf("report has no observedAt")
	case len(report.Databases) > MaxProtectionDatabases:
		return fmt.Errorf("report carries %d databases, over %d", len(report.Databases), MaxProtectionDatabases)
	case len(report.Backups) > MaxProtectionBackups:
		return fmt.Errorf("report carries %d backup sources, over %d", len(report.Backups), MaxProtectionBackups)
	}
	if !allowedValue(report.Declaration.State, ProtectionDeclarationStates) {
		return fmt.Errorf("declaration state %q is not one this server reads", clip(report.Declaration.State))
	}
	for _, database := range report.Databases {
		if err := checkObservation("database", database.ProtectionObservation); err != nil {
			return err
		}
		// Empty is allowed and means postgresql: every report written before
		// this server read more than one engine carries no engine at all, and
		// refusing those would throw away every reading from an agent that
		// has not been updated.
		if database.Engine != "" && !allowedValue(database.Engine, ProtectionEngines) {
			return fmt.Errorf("database engine %q is not one this server reads", clip(database.Engine))
		}
		if err := checkCluster(database); err != nil {
			return err
		}
	}
	for _, backup := range report.Backups {
		if err := checkObservation("backup", backup.ProtectionObservation); err != nil {
			return err
		}
		if !allowedValue(backup.Tool, ProtectionBackupTools) {
			return fmt.Errorf("backup tool %q is not one this server reads", clip(backup.Tool))
		}
		if len(backup.Copies) > MaxProtectionCopies {
			return fmt.Errorf("backup %q carries %d copies, over %d", clip(backup.Name), len(backup.Copies), MaxProtectionCopies)
		}
		if backup.File != nil && !allowedValue(backup.File.State, ProtectionFileStates) {
			return fmt.Errorf("result file state %q is not one this server reads", clip(backup.File.State))
		}
		for _, copy := range backup.Copies {
			if len(copy.Covers.Paths) > MaxProtectionPaths {
				return fmt.Errorf("a copy of backup %q covers %d paths, over %d", clip(backup.Name), len(copy.Covers.Paths), MaxProtectionPaths)
			}
		}
	}
	return nil
}

// checkCluster holds a cluster to its role: a primary carries a primary
// section and a standby carries a standby one. A report with both, or with
// the wrong one, is evidence that does not describe any real cluster.
func checkCluster(database ProtectionDatabase) error {
	cluster := database.Cluster
	if cluster == nil {
		if database.State == ProtectionRead {
			return fmt.Errorf("database %q was read and carries no cluster", clip(database.Name))
		}
		return nil
	}
	if database.State != ProtectionRead {
		return fmt.Errorf("database %q is unreadable and carries a cluster", clip(database.Name))
	}
	switch cluster.Role {
	case ProtectionRolePrimary:
		if cluster.Primary == nil || cluster.Standby != nil {
			return fmt.Errorf("database %q is a primary and does not carry exactly a primary section", clip(database.Name))
		}
		if len(cluster.Primary.Standbys) > MaxProtectionStandbys {
			return fmt.Errorf("database %q carries %d standbys, over %d", clip(database.Name), len(cluster.Primary.Standbys), MaxProtectionStandbys)
		}
		if len(cluster.Primary.Slots) > MaxProtectionSlots {
			return fmt.Errorf("database %q carries %d slots, over %d", clip(database.Name), len(cluster.Primary.Slots), MaxProtectionSlots)
		}
	case ProtectionRoleStandby:
		if cluster.Standby == nil || cluster.Primary != nil {
			return fmt.Errorf("database %q is a standby and does not carry exactly a standby section", clip(database.Name))
		}
	default:
		return fmt.Errorf("cluster role %q is not one this server reads", clip(cluster.Role))
	}
	return nil
}

func checkObservation(kind string, observation ProtectionObservation) error {
	switch {
	case observation.Name == "":
		return fmt.Errorf("a %s has no name", kind)
	case len(observation.Name) > MaxProtectionName:
		return fmt.Errorf("%s name %q is over %d characters", kind, clip(observation.Name), MaxProtectionName)
	case !allowedValue(observation.State, ProtectionStates):
		return fmt.Errorf("%s %q has state %q, which is not one this server reads", kind, clip(observation.Name), clip(observation.State))
	case observation.State == ProtectionUnreadable && !allowedValue(observation.Reason, ProtectionUnreadableReasons):
		return fmt.Errorf("%s %q is unreadable for %q, which is not a reason this server reads", kind, clip(observation.Name), clip(observation.Reason))
	case observation.State == ProtectionRead && observation.Reason != "":
		return fmt.Errorf("%s %q was read and carries an unreadable reason", kind, clip(observation.Name))
	case observation.ObservedAt.IsZero():
		return fmt.Errorf("%s %q has no observedAt", kind, clip(observation.Name))
	}
	return nil
}

func allowedValue(value string, allowed []string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

// clip bounds a value read from a node before it goes into an error a
// person reads, so a node cannot write a screenful into the server's log.
func clip(value string) string {
	if len(value) <= MaxProtectionName {
		return value
	}
	return value[:MaxProtectionName] + "..."
}

// ---------------------------------------------------------------------------
// MySQL and MariaDB evidence
//
// These mirror the agent's own types in
// apps/agent/internal/protection/report.go, which is where each field's full
// account of what it can and cannot prove is written. The comments here say
// what a verdict turns on; the agent's file says why.
// ---------------------------------------------------------------------------

// ProtectionBinaryLog is the log that makes a point between copies reachable
// on MySQL and MariaDB -- the counterpart of PostgreSQL's WAL archive.
//
// Where the files are kept is what this cannot answer and must not appear to.
// They are on the server's own disk unless something copies them elsewhere,
// and nothing the agent reads can see whether anything does. So these figures
// say how far back this server alone could replay to, and whether a copy
// survives the disaster is a question for the backup evidence.
type ProtectionBinaryLog struct {
	// Enabled is log_bin. Off means there is no point between copies to go
	// back to at all: a deletion can only be undone as far as the newest
	// backup, whatever replication is running.
	Enabled bool `json:"enabled"`
	// Format is ROW, STATEMENT or MIXED, and RowImage FULL, MINIMAL or
	// NOBLOB. A MINIMAL image records only the columns a statement changed,
	// which is enough to replay the change and not enough to read a deleted
	// row back out of.
	Format   string `json:"format,omitempty"`
	RowImage string `json:"rowImage,omitempty"`
	// ExpireSeconds is how long a file is kept. Zero is a figure and not an
	// absence -- it means forever -- so Expires says which of the two it is.
	ExpireSeconds int64 `json:"expireSeconds"`
	Expires       bool  `json:"expires"`
	// Files and OldestFile are what the server still holds; OldestFile is as
	// far back as this server alone could replay to.
	Files           int    `json:"files"`
	TotalBytes      *int64 `json:"totalBytes,omitempty"`
	OldestFile      string `json:"oldestFile,omitempty"`
	CurrentFile     string `json:"currentFile,omitempty"`
	CurrentPosition *int64 `json:"currentPosition,omitempty"`
	// SyncBinlog and InnodbFlushLogAtTrxCommit are what the server promises
	// about a commit it has already acknowledged. Only one and one mean an
	// acknowledged commit survives the host losing power.
	SyncBinlog                *int64 `json:"syncBinlog,omitempty"`
	InnodbFlushLogAtTrxCommit *int64 `json:"innodbFlushLogAtTrxCommit,omitempty"`
}

// durable is whether a commit this server has already acknowledged survives
// the host losing power, and whether both settings were read at all.
//
// Both must be one. sync_binlog=1 flushes the binary log on commit and
// innodb_flush_log_at_trx_commit=1 flushes the redo log; with either relaxed
// the server acknowledges commits it can still lose, which is a recovery
// point objective the server chose and nobody declared. MariaDB ships
// sync_binlog=0 by default and MySQL ships 1, so this is not a setting an
// operator can be assumed to have thought about.
func (b *ProtectionBinaryLog) durable() (bool, bool) {
	if b == nil || b.SyncBinlog == nil || b.InnodbFlushLogAtTrxCommit == nil {
		return false, false
	}
	return *b.SyncBinlog == 1 && *b.InnodbFlushLogAtTrxCommit == 1, true
}

// ProtectionSemiSync is semi-synchronous replication as the source sees it:
// the only arrangement on these engines that could promise no data loss.
type ProtectionSemiSync struct {
	Enabled bool `json:"enabled"`
	// Status is whether the source is waiting for acknowledgements right now.
	// It is the field that catches people: when the timeout elapses with no
	// replica answering, the source falls back to asynchronous replication on
	// its own, writes a line in its error log, and goes on accepting commits.
	// Nothing tells the application.
	Status bool `json:"status"`
	// WaitPoint is AFTER_SYNC or AFTER_COMMIT. Only AFTER_SYNC withholds a
	// commit from other clients until a replica has it; under AFTER_COMMIT
	// another client can read a transaction a failover would still lose.
	// MariaDB has no such setting and commits after the wait, which is
	// AFTER_SYNC in effect, and reports empty.
	WaitPoint     string `json:"waitPoint,omitempty"`
	TimeoutMS     *int64 `json:"timeoutMs,omitempty"`
	WaitNoReplica *bool  `json:"waitNoReplica,omitempty"`
	Clients       *int64 `json:"clients,omitempty"`
}

// promisesZeroLoss is whether this source is, at the moment it was read,
// withholding commits until a replica has them.
//
// Every condition must hold at once, and the second is the one that fails
// quietly: Enabled is a setting and Status is what the server is actually
// doing. A source that fell back to asynchronous replication at three in the
// morning still reports Enabled true for as long as it runs.
//
// WaitNoReplica false does not fail this check and is reported separately,
// because it describes what happens when the last replica disconnects rather
// than what is true now -- but with no replica connected and the wait turned
// off, Status is already false, so the two agree.
func (s *ProtectionSemiSync) promisesZeroLoss(engine string) bool {
	if s == nil || !s.Enabled || !s.Status {
		return false
	}
	// MariaDB reports no wait point and waits before the commit is visible,
	// which is what AFTER_SYNC means on MySQL. An empty wait point on MySQL
	// is a reading that did not happen, not a promise.
	if s.WaitPoint == "" {
		return engine == ProtectionEngineMariaDB
	}
	return strings.EqualFold(s.WaitPoint, "AFTER_SYNC")
}

// ProtectionGTID is global transaction identifier state. Known says whether
// the server has a gtid_mode setting at all, so "off" and "this engine has no
// such thing" are not the same answer: MariaDB always carries identifiers.
type ProtectionGTID struct {
	Known bool   `json:"known"`
	Mode  string `json:"mode,omitempty"`
	// Set is the identifiers as the server writes them, clipped. Transactions
	// is how many Set names, counted before clipping -- the one figure here
	// that means the same thing on both engines and that two of these can be
	// subtracted from one another. Nil where the set would not parse, never
	// zero.
	Set          string `json:"set,omitempty"`
	SetTruncated bool   `json:"setTruncated,omitempty"`
	Transactions *int64 `json:"transactions,omitempty"`
}

// ProtectionApplier is a MySQL or MariaDB replica's own view of how far behind
// it is.
//
// SecondsBehind is the figure most likely to mislead a reader in this whole
// report, and the agent's own type carries the full account of why. The short
// of it: it is measured against what this replica has received and not
// against what its source has written, it is NULL rather than large where
// either thread has stopped, it counts a deliberate delay as lag, and it is
// one host's clock minus another's. Nothing in a verdict places a recovery
// point from it alone.
type ProtectionApplier struct {
	// SourceIdentifier is the server this replica believes it is following,
	// in the terms that server reports for itself. A replica following a
	// server that is not the one this group declares is a copy of something
	// else, and no amount of lag would show that.
	SourceIdentifier string `json:"sourceIdentifier,omitempty"`
	// IOThread and SQLThread are the server's own words: Yes, No, or
	// Connecting. They are kept as words because Connecting is neither of the
	// other two -- a replica that is retrying is not cut off for good and is
	// not receiving either.
	IOThread  string `json:"ioThread,omitempty"`
	SQLThread string `json:"sqlThread,omitempty"`
	// ReadFile and AppliedFile are in the source's own coordinates, so the
	// positions can be subtracted only while the file names agree.
	ReadFile        string `json:"readFile,omitempty"`
	ReadPosition    *int64 `json:"readPosition,omitempty"`
	AppliedFile     string `json:"appliedFile,omitempty"`
	AppliedPosition *int64 `json:"appliedPosition,omitempty"`
	// Received is every transaction taken from the source and Applied every
	// one run. PendingTransactions is how many are in the first and not the
	// second: the only distance figure that means the same thing on both
	// engines and across a change of source. Nil, never zero, where either
	// set was absent or would not parse.
	Received            *ProtectionGTID `json:"received,omitempty"`
	Applied             *ProtectionGTID `json:"applied,omitempty"`
	PendingTransactions *int64          `json:"pendingTransactions,omitempty"`
	SecondsBehind       *int64          `json:"secondsBehind,omitempty"`
	// DelaySeconds is SOURCE_DELAY: a replica told to stay this far behind
	// its source on purpose. It is the one kind of replica that stands
	// between a deletion and the data, for as long as the delay lasts.
	// RemainingDelaySeconds is how much of the delay is left on a transaction
	// being held back right now, and nil when none is being held.
	DelaySeconds          int64  `json:"delaySeconds"`
	RemainingDelaySeconds *int64 `json:"remainingDelaySeconds,omitempty"`
	// The replica's own words about why a thread stopped. An applier stopped
	// on an error stays stopped until somebody acts, whatever its positions
	// say.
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

// receiving is whether the thread that takes transactions from the source is
// running, by the replica's own word for it.
//
// Connecting is not receiving. A replica that is retrying may recover in a
// second or may have been retrying for a week, and nothing in the word says
// which, so it is treated as not receiving and reported in those terms.
func (a *ProtectionApplier) receiving() bool {
	return a != nil && strings.EqualFold(strings.TrimSpace(a.IOThread), "Yes")
}

// applying is whether the thread that runs received transactions is running.
// A replica that is receiving and not applying holds the data it has received
// and has not put it anywhere a recovery could use.
func (a *ProtectionApplier) applying() bool {
	return a != nil && strings.EqualFold(strings.TrimSpace(a.SQLThread), "Yes")
}

// stoppedOnError is the error that stopped a thread, in the server's own
// words, and whether there was one. A thread stopped on an error stays
// stopped until somebody acts on it, which is what separates it from a thread
// an operator stopped.
func (a *ProtectionApplier) stoppedOnError() (string, bool) {
	if a == nil {
		return "", false
	}
	if a.LastSQLErrorNumber != 0 && !a.applying() {
		return fmt.Sprintf("error %d: %s", a.LastSQLErrorNumber, a.LastSQLError), true
	}
	if a.LastIOErrorNumber != 0 && !a.receiving() {
		return fmt.Sprintf("error %d: %s", a.LastIOErrorNumber, a.LastIOError), true
	}
	return "", false
}

// ProtectionMembership is Group Replication or Galera membership.
//
// A member of either is replicating whether or not it has a replica thread,
// so a reading that found no replica thread must never be reported as a
// server nobody replicates. Where the membership itself could not be read,
// Readable is false and Reason says why, and that is reported rather than
// taken for an absence.
type ProtectionMembership struct {
	// Technology is group-replication or galera.
	Technology string `json:"technology"`
	Readable   bool   `json:"readable"`
	Reason     string `json:"reason,omitempty"`
	// State is the server's own word: ONLINE, RECOVERING, ERROR, OFFLINE for
	// Group Replication; Synced, Donor, Joining for Galera.
	State string `json:"state,omitempty"`
	// Members and MembersOnline are how many the server counts. A member of a
	// group that has lost quorum is still a member.
	Members       *int64 `json:"members,omitempty"`
	MembersOnline *int64 `json:"membersOnline,omitempty"`
	// Primary says this member accepts writes, where the technology has one
	// that does.
	Primary *bool `json:"primary,omitempty"`
}

// Membership technologies.
const (
	ProtectionGroupReplication = "group-replication"
	ProtectionGalera           = "galera"
)

// healthy is whether this member is in the state its technology calls fully
// joined and serving, and whether the membership was read well enough to say.
// Anything else -- recovering, donating, partitioned, or unread -- is not a
// member a recovery can count on, and is not an absence of replication
// either.
func (m *ProtectionMembership) healthy() (bool, bool) {
	if m == nil || !m.Readable || m.State == "" {
		return false, false
	}
	switch strings.ToUpper(strings.TrimSpace(m.State)) {
	case "ONLINE", "SYNCED":
		return true, true
	}
	return false, true
}
