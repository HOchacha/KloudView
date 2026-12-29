package protection

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// resticSnapshot is as much of restic snapshots --json as this agent reads.
// Unknown fields are kept, for the version reason in pgbackrest.go.
type resticSnapshot struct {
	ID       string    `json:"id"`
	ShortID  string    `json:"short_id"`
	Time     time.Time `json:"time"`
	Paths    []string  `json:"paths"`
	Hostname string    `json:"hostname"`
	Tags     []string  `json:"tags"`
	Summary  *struct {
		BackupStart         *time.Time `json:"backup_start"`
		BackupEnd           *time.Time `json:"backup_end"`
		TotalBytesProcessed int64      `json:"total_bytes_processed"`
		DataAdded           int64      `json:"data_added"`
	} `json:"summary"`
}

// readRestic asks restic what snapshots a repository holds.
//
// The repository and the password are passed as the paths of the files that
// hold them, which is restic's own way of being told, and those files are
// never opened by this agent. What is in them never enters this process,
// so nothing here can report it.
func (r BackupReader) readRestic(ctx context.Context, declared DeclaredBackup) Backup {
	args := ResticArgs(declared)
	backup := Backup{
		Observation: r.observe(declared.Name, ToolRestic),
		Tool:        ToolRestic,
		Copies:      []Copy{},
	}
	path, out, reason, detail := r.runTool(ctx, ToolRestic, args)
	if path != "" {
		backup.Source = sanitizeText(strings.Join(append([]string{path}, args...), " "))
	}
	if reason != "" {
		return r.unreadable(backup, reason, detail)
	}
	var snapshots []resticSnapshot
	if err := json.Unmarshal(out, &snapshots); err != nil {
		return r.unreadable(backup, ReasonMalformed, "")
	}
	copies := make([]Copy, 0, len(snapshots))
	for _, snapshot := range snapshots {
		copies = append(copies, resticCopy(snapshot))
	}
	backup.Copies, backup.CopiesTruncated = newestCopies(copies)
	return r.read(backup)
}

// ResticArgs is the whole argument list. snapshots is the only command, and
// --no-lock and --no-cache are here so that reading what a repository holds
// writes nothing into the repository or the agent account's home: a read
// for a disaster recovery report must not be the thing that changes what it
// is reporting on.
func ResticArgs(declared DeclaredBackup) []string {
	return []string{
		"snapshots",
		"--json",
		"--no-lock",
		"--no-cache",
		"--repository-file=" + declared.RepositoryFile,
		"--password-file=" + declared.PasswordFile,
	}
}

func resticCopy(snapshot resticSnapshot) Copy {
	made := Copy{
		ID:   snapshotID(snapshot),
		Type: "snapshot",
		// restic's snapshot time is when the backup began. A snapshot from
		// before restic recorded a summary has no finish time at all, which
		// is reported as none rather than as the start time.
		StartedAt: timeOrNil(snapshot.Time),
		Covers:    Covers{Paths: boundedPaths(snapshot.Paths)},
	}
	if snapshot.Summary == nil {
		return made
	}
	if start := snapshot.Summary.BackupStart; start != nil {
		made.StartedAt = timeOrNil(*start)
	}
	if end := snapshot.Summary.BackupEnd; end != nil {
		made.FinishedAt = timeOrNil(*end)
	}
	if size := snapshot.Summary.TotalBytesProcessed; size > 0 {
		made.SizeBytes = &size
	}
	return made
}

// snapshotID is the name an operator would restore by, which is the short
// id restic prints and accepts.
func snapshotID(snapshot resticSnapshot) string {
	if snapshot.ShortID != "" {
		return snapshot.ShortID
	}
	if len(snapshot.ID) > 8 {
		return snapshot.ID[:8]
	}
	return snapshot.ID
}

func boundedPaths(paths []string) []string {
	if len(paths) > MaxPaths {
		paths = paths[:MaxPaths]
	}
	for i, path := range paths {
		paths[i] = sanitizeText(path)
	}
	return paths
}

func timeOrNil(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	utc := at.UTC()
	return &utc
}
