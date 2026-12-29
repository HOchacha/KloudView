package protection_test

import (
	"context"
	"slices"
	"testing"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

var fileShare = protection.DeclaredBackup{
	Name:           "file-share",
	Tool:           "restic",
	RepositoryFile: "/etc/kloudview/restic-repository",
	PasswordFile:   "/etc/kloudview/restic-password",
}

func TestResticSaysWhatSnapshotsARepositoryHolds(t *testing.T) {
	reader := answering(fixture(t, "restic/snapshots.json"), nil, nil)

	backup := reader.Read(context.Background(), fileShare)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q detail %q, want read", backup.State, backup.Reason, backup.Detail)
	}
	if len(backup.Copies) != 2 || backup.CopiesTruncated {
		t.Fatalf("%d copies, truncated %v, want 2 and false", len(backup.Copies), backup.CopiesTruncated)
	}

	newest := backup.Copies[0]
	if newest.ID != "1a4d7f0b" {
		t.Errorf("newest snapshot is %q, want the short id restic accepts back", newest.ID)
	}
	if newest.Type != "snapshot" {
		t.Errorf("type %q, want snapshot", newest.Type)
	}
	if got := timeText(newest.StartedAt); got != "2026-12-27T22:00:11.903122884Z" {
		t.Errorf("newest snapshot started %q", got)
	}
	if got := timeText(newest.FinishedAt); got != "2026-12-27T22:41:03.117904552Z" {
		t.Errorf("newest snapshot finished %q", got)
	}
	if newest.SizeBytes == nil || *newest.SizeBytes != 824633720832 {
		t.Errorf("newest snapshot size %v", newest.SizeBytes)
	}
	if want := []string{"/export/share", "/etc/kloudview"}; !slices.Equal(newest.Covers.Paths, want) {
		t.Errorf("newest snapshot covers %q, want %q", newest.Covers.Paths, want)
	}

	// A snapshot restic took before it recorded summaries has a start and
	// no finish. Reporting the start as the finish would be inventing the
	// one number a reader uses to say how long a backup window is.
	oldest := backup.Copies[1]
	if oldest.ID != "9f3c1b7e" {
		t.Errorf("oldest snapshot is %q", oldest.ID)
	}
	if got := timeText(oldest.StartedAt); got != "2026-12-26T22:00:07.418273615Z" {
		t.Errorf("oldest snapshot started %q", got)
	}
	if oldest.FinishedAt != nil {
		t.Errorf("oldest snapshot finished %q, want nothing", timeText(oldest.FinishedAt))
	}
	if oldest.SizeBytes != nil {
		t.Errorf("oldest snapshot size %d, want nothing: restic did not say", *oldest.SizeBytes)
	}
}

// A repository with nothing in it is a read. Telling it from a repository
// that could not be read is the whole point of the observation.
func TestARepositoryWithNoSnapshotsIsAReadWithNoCopies(t *testing.T) {
	reader := answering([]byte("[]\n"), nil, nil)

	backup := reader.Read(context.Background(), fileShare)

	if backup.State != protection.StateRead || backup.Reason != "" {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if backup.Copies == nil || len(backup.Copies) != 0 {
		t.Errorf("copies %v, want an empty list and not nothing", backup.Copies)
	}
}
