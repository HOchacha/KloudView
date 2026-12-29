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
	Cluster *ProtectionCluster `json:"cluster,omitempty"`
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
}

// ProtectionReplica is one connected standby as the primary sees it.
type ProtectionReplica struct {
	ApplicationName   string     `json:"applicationName"`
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
var ProtectionBackupTools = []string{"pgbackrest", "restic", "result-file"}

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
