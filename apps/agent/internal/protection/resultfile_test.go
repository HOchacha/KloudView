package protection_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

// writeResultFile puts a result file where a backup script would have left
// one. There is no permission rule on this file: what authorises the path
// is the root-owned declaration that named it, and a result file is
// evidence rather than instructions, so nothing in one can make this agent
// read or run anything else.
func writeResultFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func declaredResultFile(path string, maxAge int64) protection.DeclaredBackup {
	return protection.DeclaredBackup{Name: "tape-nightly", Tool: "result-file", Path: path, MaxAgeSeconds: maxAge}
}

func readResultFile(t *testing.T, body string, maxAge int64) protection.Backup {
	t.Helper()
	path := writeResultFile(t, "tape-nightly", body)
	return answering(nil, nil, nil).Read(context.Background(), declaredResultFile(path, maxAge))
}

func TestAResultFileIsReadAsTheCopyItDescribes(t *testing.T) {
	backup := readResultFile(t, string(fixture(t, "resultfile/nightly.json")), 93600)

	if backup.State != protection.StateRead {
		t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
	}
	if backup.Tool != protection.ToolResultFile {
		t.Errorf("tool %q", backup.Tool)
	}
	if len(backup.Copies) != 1 {
		t.Fatalf("%d copies, want the one the file describes", len(backup.Copies))
	}
	made := backup.Copies[0]
	if made.ID != "JOB-20261227-0001" || made.Type != "full" || made.Result != "ok" {
		t.Errorf("copy %q of type %q ended %q", made.ID, made.Type, made.Result)
	}
	if got := timeText(made.StartedAt); got != "2026-12-27T22:00:11Z" {
		t.Errorf("started %q", got)
	}
	if got := timeText(made.FinishedAt); got != "2026-12-27T22:41:03Z" {
		t.Errorf("finished %q", got)
	}
	if made.SizeBytes == nil || *made.SizeBytes != 824633720832 {
		t.Errorf("size %v", made.SizeBytes)
	}
	if !slices.Equal(made.Covers.Paths, []string{"/export/share"}) || made.Covers.Database != "corebank" {
		t.Errorf("covers %+v", made.Covers)
	}
	if made.Location.Site != "dr-site-b" || made.Location.Medium != "tape" {
		t.Errorf("location %+v", made.Location)
	}
	if made.Deletable == nil || *made.Deletable {
		t.Errorf("deletable %v, want a copy the site says may not be removed", made.Deletable)
	}
	if made.Verification == nil || made.Verification.Result != "passed" {
		t.Fatalf("verification %+v, want passed", made.Verification)
	}
	if got := timeText(made.Verification.At); got != "2026-12-27T23:05:00Z" {
		t.Errorf("verified at %q", got)
	}

	if backup.File == nil {
		t.Fatal("no file state, so nothing says how old this evidence is")
	}
	if backup.File.State != protection.FileCurrent || backup.File.Version != 1 {
		t.Errorf("file state %q version %d, want current and 1", backup.File.State, backup.File.Version)
	}
	if backup.File.AgeSeconds == nil || *backup.File.AgeSeconds != 26337 {
		t.Errorf("age %v, want the seconds between the finish time and the clock", backup.File.AgeSeconds)
	}
	if backup.File.MaxAgeSeconds != 93600 {
		t.Errorf("window %d, want the one the declaration gave", backup.File.MaxAgeSeconds)
	}
	if got := timeText(backup.File.WrittenAt); got != "2026-12-27T22:41:03Z" {
		t.Errorf("written at %q, want the run's finish time", got)
	}
}

func TestAResultFileIsCurrentStaleFutureDatedOrUndated(t *testing.T) {
	cases := []struct {
		name     string
		finished string
		maxAge   int64
		want     string
		age      *int64
	}{
		{name: "inside the window", finished: `"finishedAt": "2026-12-28T04:00:00Z",`, maxAge: 93600, want: protection.FileCurrent, age: seconds(7200)},
		{name: "older than the window", finished: `"finishedAt": "2026-12-25T04:00:00Z",`, maxAge: 93600, want: protection.FileStale, age: seconds(266400)},
		{name: "ahead of this agent's clock", finished: `"finishedAt": "2026-12-28T07:00:00Z",`, maxAge: 93600, want: protection.FileFutureDated, age: seconds(-3600)},
		{name: "with no finish time at all", finished: ``, maxAge: 93600, want: protection.FileUndated},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			body := `{"version": 1, "source": "tape-nightly", ` + test.finished + ` "result": "ok"}`

			backup := readResultFile(t, body, test.maxAge)

			if backup.State != protection.StateRead {
				t.Fatalf("state %q reason %q, want read", backup.State, backup.Reason)
			}
			if backup.File.State != test.want {
				t.Errorf("file state %q, want %q", backup.File.State, test.want)
			}
			switch {
			case test.age == nil && backup.File.AgeSeconds != nil:
				t.Errorf("age %d on a file with no finish time", *backup.File.AgeSeconds)
			case test.age != nil && (backup.File.AgeSeconds == nil || *backup.File.AgeSeconds != *test.age):
				t.Errorf("age %v, want %d", backup.File.AgeSeconds, *test.age)
			}
			if test.age == nil && backup.File.WrittenAt != nil {
				t.Errorf("written at %q on a file with no finish time", timeText(backup.File.WrittenAt))
			}
		})
	}
}

func TestAResultFileThisAgentCannotReadHasNothingToDate(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "never-written.json")
	unreadable := writeResultFile(t, "unreadable", string(fixture(t, "resultfile/nightly.json")))
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	oversize := writeResultFile(t, "oversize", `{"version": 1, "source": "tape-nightly", "result": "ok", "error": "`+strings.Repeat("x", protection.MaxResultFileBytes)+`"}`)

	cases := []struct {
		name string
		path string
		want string
	}{
		{"a file that was never written", missing, protection.ReasonMissing},
		{"a file this account may not read", unreadable, protection.ReasonNoPermission},
		{"a file over the cap", oversize, protection.ReasonTooLarge},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			backup := answering(nil, nil, nil).Read(context.Background(), declaredResultFile(test.path, 93600))

			if backup.State != protection.StateUnreadable || backup.Reason != test.want {
				t.Fatalf("state %q reason %q, want unreadable and %q", backup.State, backup.Reason, test.want)
			}
			if backup.File != nil {
				t.Errorf("file state %+v, want none: there is no content to date", *backup.File)
			}
			if len(backup.Copies) != 0 || backup.Copies == nil {
				t.Errorf("copies %v, want an empty list", backup.Copies)
			}
		})
	}
}

func TestAResultFileThisAgentDoesNotReadIsMalformed(t *testing.T) {
	const token = "the-secret-job-name"
	cases := []struct {
		name string
		body string
	}{
		{"a version from a later format", `{"version": 2, "source": "tape-nightly", "id": "` + token + `", "result": "ok"}`},
		{"no version at all", `{"source": "tape-nightly", "id": "` + token + `", "result": "ok"}`},
		{"a field this agent does not know", `{"version": 1, "source": "tape-nightly", "command": "` + token + `", "result": "ok"}`},
		{"another source's evidence", `{"version": 1, "source": "` + token + `", "result": "ok"}`},
		{"a covered path that is not absolute", `{"version": 1, "source": "tape-nightly", "result": "ok", "covers": {"paths": ["export/` + token + `"]}}`},
		{"more covered paths than the report holds", manyPathsResultFile(protection.MaxPaths + 1)},
		{"a verification result this agent does not read", `{"version": 1, "source": "tape-nightly", "result": "ok", "verification": {"result": "probably-` + token + `"}}`},
		{"a time that is not a time", `{"version": 1, "source": "tape-nightly", "result": "ok", "finishedAt": "last tuesday ` + token + `"}`},
		{"not json at all", `tape ` + token + ` finished`},
		{"followed by more data", `{"version": 1, "source": "tape-nightly", "result": "ok"} {"id": "` + token + `"}`},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			backup := readResultFile(t, test.body, 93600)

			if backup.State != protection.StateUnreadable || backup.Reason != protection.ReasonMalformed {
				t.Fatalf("state %q reason %q, want unreadable and malformed", backup.State, backup.Reason)
			}
			if backup.Detail != "" {
				t.Errorf("detail %q: nothing from a file this agent could not parse may be reported", backup.Detail)
			}
			if strings.Contains(backup.Detail+backup.ToolError, token) {
				t.Errorf("the reading quotes the file's own content")
			}
			if backup.File != nil || len(backup.Copies) != 0 {
				t.Errorf("a malformed file still dated %+v and reported %d copies", backup.File, len(backup.Copies))
			}
		})
	}
}

// The script and the reader are two halves of one format, so the proof that
// they agree is the reader reading what the script wrote.
func TestTheExampleScriptWritesAFileTheReaderReads(t *testing.T) {
	script := filepath.Join("..", "..", "..", "..", "tools", "backup-result", "kloudview-backup-result.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "nightly", "tape-nightly.json")
	command := exec.Command("sh", script,
		"--out", out,
		"--source", "tape-nightly",
		"--id", "JOB-20261227-0001",
		"--type", "full",
		"--started", "2026-12-27T22:00:11Z",
		"--finished", "2026-12-27T22:41:03Z",
		"--result", "ok",
		"--size", "824633720832",
		"--path", "/export/share",
		"--database", "corebank",
		"--site", "dr-site-b",
		"--medium", "tape",
		"--deletable", "no",
		"--verification", "passed",
		"--verified-at", "2026-12-27T23:05:00Z",
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("the script failed: %v\n%s", err, output)
	}

	backup := answering(nil, nil, nil).Read(context.Background(), declaredResultFile(out, 93600))

	if backup.State != protection.StateRead {
		written, _ := os.ReadFile(out)
		t.Fatalf("state %q reason %q for what the script wrote:\n%s", backup.State, backup.Reason, written)
	}
	if len(backup.Copies) != 1 {
		t.Fatalf("%d copies", len(backup.Copies))
	}
	made := backup.Copies[0]
	if made.ID != "JOB-20261227-0001" || made.Result != "ok" || made.Type != "full" {
		t.Errorf("copy %+v", made)
	}
	if made.SizeBytes == nil || *made.SizeBytes != 824633720832 {
		t.Errorf("size %v", made.SizeBytes)
	}
	if !slices.Equal(made.Covers.Paths, []string{"/export/share"}) || made.Covers.Database != "corebank" {
		t.Errorf("covers %+v", made.Covers)
	}
	if made.Location.Site != "dr-site-b" || made.Location.Medium != "tape" {
		t.Errorf("location %+v", made.Location)
	}
	if made.Deletable == nil || *made.Deletable {
		t.Errorf("deletable %v", made.Deletable)
	}
	if made.Verification == nil || made.Verification.Result != "passed" || timeText(made.Verification.At) != "2026-12-27T23:05:00Z" {
		t.Errorf("verification %+v", made.Verification)
	}
	if backup.File == nil || backup.File.State != protection.FileCurrent {
		t.Fatalf("file %+v, want current", backup.File)
	}

	// Nothing half-written is ever left where a reader would find it.
	entries, err := os.ReadDir(filepath.Dir(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "tape-nightly.json" {
		t.Errorf("the script left %v behind", entries)
	}
}

func TestTheExampleScriptRefusesWhatTheReaderWouldRefuse(t *testing.T) {
	script := filepath.Join("..", "..", "..", "..", "tools", "backup-result", "kloudview-backup-result.sh")
	out := filepath.Join(t.TempDir(), "tape-nightly.json")

	cases := [][]string{
		{"--out", out, "--source", "tape-nightly"},
		{"--out", out, "--source", "tape-nightly", "--result", "ok", "--path", "export/share"},
		{"--out", out, "--source", "tape-nightly", "--result", "ok", "--size", "a lot"},
		{"--out", out, "--source", "tape-nightly", "--result", "ok", "--verification", "probably"},
		{"--out", out, "--source", "tape-nightly", "--result", "ok", "--deletable", "whenever"},
		{"--out", out, "--source", "tape-nightly", "--result", "ok", "--exec", "rm -rf /"},
	}

	for _, args := range cases {
		t.Run(strings.Join(args[3:], " "), func(t *testing.T) {
			if output, err := exec.Command("sh", append([]string{script}, args...)...).CombinedOutput(); err == nil {
				t.Fatalf("the script accepted it:\n%s", output)
			}
			if _, err := os.Stat(out); err == nil {
				t.Error("the script wrote a file it refused to write")
			}
		})
	}
}

func manyPathsResultFile(n int) string {
	paths := make([]string, n)
	for i := range paths {
		paths[i] = `"/export/share-` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `"`
	}
	return `{"version": 1, "source": "tape-nightly", "result": "ok", "covers": {"paths": [` + strings.Join(paths, ",") + `]}}`
}

func seconds(n int64) *int64 { return &n }
