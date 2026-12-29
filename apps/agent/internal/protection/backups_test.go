package protection_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

// clock is the time every reading below is taken at, so a duration or an
// age in an assertion is a value this test chose.
var clock = time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)

func at(t *testing.T, text string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UTC()
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// answering is a reader whose tool is installed and says what it is told to
// say. The argv it was asked for is kept.
func answering(out []byte, err error, argv *[]string) protection.BackupReader {
	return protection.BackupReader{
		Lookup: func(tool string) (string, bool) { return "/usr/bin/" + tool, true },
		Run: func(_ context.Context, path string, args []string, limit int64) ([]byte, error) {
			if argv != nil {
				*argv = append([]string{path}, args...)
			}
			return out, err
		},
		Now: func() time.Time { return clock },
	}
}

// Nothing in this package may start, change, expire or delete a backup.
// These are the words that would do it, and this list is checked against
// every argument of every command the reader can build.
var forbiddenWords = []string{
	"backup", "forget", "prune", "expire", "check", "--prune", "restore",
	"delete", "init", "unlock", "repair", "rebuild-index", "stanza-create",
	"stanza-delete", "start", "stop", "recover", "--force", "copy", "rewrite",
	"migrate", "key", "--delete",
}

func TestTheArgvOfEveryCommandTheReaderCanBuild(t *testing.T) {
	cases := []struct {
		name     string
		declared protection.DeclaredBackup
		want     []string
	}{
		{
			name:     "pgbackrest with everything the declaration can give",
			declared: protection.DeclaredBackup{Name: "core", Tool: "pgbackrest", Stanza: "corebank", ConfigPath: "/etc/pgbackrest/pgbackrest.conf"},
			want:     []string{"/usr/bin/pgbackrest", "info", "--output=json", "--stanza=corebank", "--config=/etc/pgbackrest/pgbackrest.conf"},
		},
		{
			name:     "pgbackrest with no stanza and no config",
			declared: protection.DeclaredBackup{Name: "core", Tool: "pgbackrest"},
			want:     []string{"/usr/bin/pgbackrest", "info", "--output=json"},
		},
		{
			name:     "pgbackrest with a stanza and no config",
			declared: protection.DeclaredBackup{Name: "core", Tool: "pgbackrest", Stanza: "corebank"},
			want:     []string{"/usr/bin/pgbackrest", "info", "--output=json", "--stanza=corebank"},
		},
		{
			name:     "restic",
			declared: protection.DeclaredBackup{Name: "share", Tool: "restic", RepositoryFile: "/etc/kloudview/restic-repository", PasswordFile: "/etc/kloudview/restic-password"},
			want: []string{
				"/usr/bin/restic", "snapshots", "--json", "--no-lock", "--no-cache",
				"--repository-file=/etc/kloudview/restic-repository",
				"--password-file=/etc/kloudview/restic-password",
			},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var argv []string
			answering([]byte("[]"), nil, &argv).Read(context.Background(), test.declared)

			if !slices.Equal(argv, test.want) {
				t.Fatalf("argv\n got %q\nwant %q", argv, test.want)
			}
			for _, word := range forbiddenWords {
				if slices.Contains(argv[1:], word) {
					t.Errorf("argv %q carries %q, which does not read a backup", argv, word)
				}
			}
		})
	}
}

func TestAResultFileRunsNoCommandAtAll(t *testing.T) {
	path := writeResultFile(t, "tape", string(fixture(t, "resultfile/nightly.json")))
	var argv []string
	reader := answering(nil, nil, &argv)

	reader.Read(context.Background(), protection.DeclaredBackup{
		Name: "tape-nightly", Tool: "result-file", Path: path, MaxAgeSeconds: 93600,
	})

	if argv != nil {
		t.Errorf("a result file ran %q", argv)
	}
}

// $PATH is where an attacker who can write one directory puts a program
// called pgbackrest. The allowlist is absolute paths for exactly that
// reason, and this proves the lookup never consults the environment.
func TestOnlyAnAllowlistedPathIsEverRun(t *testing.T) {
	planted := filepath.Join(t.TempDir(), "pgbackrest")
	if err := os.WriteFile(planted, []byte("#!/bin/sh\necho []\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(planted))

	path, found := protection.LookupTool("pgbackrest")

	if found && path != "/usr/bin/pgbackrest" && path != "/usr/local/bin/pgbackrest" {
		t.Fatalf("the lookup found %q, which is not an allowlisted path", path)
	}
	if found {
		t.Skip("this host has pgbackrest installed, so the planted one cannot be told from it")
	}
	backup := protection.BackupReader{Now: func() time.Time { return clock }}.Read(
		context.Background(),
		protection.DeclaredBackup{Name: "core", Tool: "pgbackrest", Stanza: "corebank"},
	)
	if backup.Reason != protection.ReasonToolAbsent {
		t.Fatalf("reason %q detail %q, want tool-absent and nothing run", backup.Reason, backup.Detail)
	}
}

// A tool that is not installed is not an incident. Every other failure is,
// so this one has to arrive as its own reason and not as an error.
func TestEachWayAReadCanFailReadsDifferently(t *testing.T) {
	deadline, cancel := context.WithDeadline(context.Background(), clock.Add(-time.Minute))
	defer cancel()

	cases := []struct {
		name   string
		ctx    context.Context
		reader protection.BackupReader
		want   string
	}{
		{
			name:   "a tool that is not installed",
			reader: protection.BackupReader{Lookup: func(string) (string, bool) { return "", false }, Now: func() time.Time { return clock }},
			want:   protection.ReasonToolAbsent,
		},
		{
			name:   "a read that hit its deadline",
			ctx:    deadline,
			reader: answering(nil, &protection.ToolFailure{ExitCode: -1, Stderr: "signal: killed"}, nil),
			want:   protection.ReasonTimedOut,
		},
		{
			name:   "an answer over the cap",
			reader: answering(nil, protection.ErrToolOutputTooLarge, nil),
			want:   protection.ReasonTooLarge,
		},
		{
			name:   "an account that may not read the repository",
			reader: answering(nil, &protection.ToolFailure{ExitCode: 41, Stderr: string(fixture(t, "pgbackrest/no-permission.txt"))}, nil),
			want:   protection.ReasonNoPermission,
		},
		{
			name:   "a repository that was never set up",
			reader: answering(nil, &protection.ToolFailure{ExitCode: 10, Stderr: string(fixture(t, "restic/no-repository.txt"))}, nil),
			want:   protection.ReasonNotConfigured,
		},
		{
			name:   "a password file that does not open the repository",
			reader: answering(nil, &protection.ToolFailure{ExitCode: 1, Stderr: string(fixture(t, "restic/wrong-password.txt"))}, nil),
			want:   protection.ReasonNotConfigured,
		},
		{
			name:   "a repository that did not answer",
			reader: answering(nil, &protection.ToolFailure{ExitCode: 1, Stderr: `Fatal: Get "https://192.0.2.40/kv-backup/config": dial tcp 192.0.2.40:443: i/o timeout`}, nil),
			want:   protection.ReasonUnreachable,
		},
		{
			name:   "an answer that is not json",
			reader: answering([]byte("<html><body>proxy error</body></html>"), nil, nil),
			want:   protection.ReasonMalformed,
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ctx := test.ctx
			if ctx == nil {
				ctx = context.Background()
			}

			backup := test.reader.Read(ctx, protection.DeclaredBackup{Name: "core", Tool: "pgbackrest", Stanza: "corebank"})

			if backup.State != protection.StateUnreadable || backup.Reason != test.want {
				t.Fatalf("state %q reason %q detail %q, want unreadable and %q", backup.State, backup.Reason, backup.Detail, test.want)
			}
			if backup.Copies == nil {
				t.Error("copies is nil, which reads as an older agent rather than as a reading that failed")
			}
			if len(backup.Copies) != 0 {
				t.Errorf("a failed reading still reported %d copies", len(backup.Copies))
			}
			if backup.Tool != protection.ToolPgBackRest {
				t.Errorf("tool %q, want the tool that was asked", backup.Tool)
			}
		})
	}
}

// The reader must never report a password, from the tool's own words, from
// the files the declaration points at, or from the environment the agent
// runs in.
func TestNoPasswordFromAToolAFileOrTheEnvironmentIsEverReported(t *testing.T) {
	const secret = "hunter2-must-never-be-reported"
	t.Setenv("RESTIC_PASSWORD", secret)
	t.Setenv("PGPASSWORD", secret)
	passwordFile := filepath.Join(t.TempDir(), "restic-password")
	if err := os.WriteFile(passwordFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cases := []struct {
		name     string
		declared protection.DeclaredBackup
		stderr   string
	}{
		{
			name:     "a password in what pgbackrest printed",
			declared: protection.DeclaredBackup{Name: "core", Tool: "pgbackrest", Stanza: "corebank"},
			stderr:   string(fixture(t, "pgbackrest/secret-in-error.txt")),
		},
		{
			name:     "a password in what restic printed",
			declared: protection.DeclaredBackup{Name: "share", Tool: "restic", RepositoryFile: "/etc/kloudview/restic-repository", PasswordFile: passwordFile},
			stderr:   string(fixture(t, "restic/secret-in-error.txt")),
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			reader := answering(nil, &protection.ToolFailure{ExitCode: 1, Stderr: test.stderr}, nil)

			backup := reader.Read(context.Background(), test.declared)

			if !strings.Contains(test.stderr, secret) {
				t.Fatal("the fixture has no password in it, so this test proves nothing")
			}
			marshalled, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{secret, "hunter2", "AKIAIOSFODNN7EXAMPLE"} {
				if strings.Contains(string(marshalled), forbidden) {
					t.Errorf("the reported backup carries %q:\n%s", forbidden, marshalled)
				}
			}
			if backup.Detail == "" {
				t.Error("nothing the tool said was reported, so the redaction cannot be told from reporting nothing")
			}
			if !strings.Contains(backup.Detail, "redacted") {
				t.Errorf("detail %q does not say what was taken out of it", backup.Detail)
			}
		})
	}

	if logged.Len() == 0 {
		t.Fatal("a failed reading logged nothing, so this proves nothing about the log")
	}
	for _, forbidden := range []string{secret, "hunter2", "AKIAIOSFODNN7EXAMPLE"} {
		if strings.Contains(logged.String(), forbidden) {
			t.Errorf("the log carries %q:\n%s", forbidden, logged.String())
		}
	}
}

func TestThePasswordFileAndTheRepositoryFileAreOnlyEverPassedOn(t *testing.T) {
	const secret = "hunter2-must-never-be-reported"
	dir := t.TempDir()
	passwordFile := filepath.Join(dir, "restic-password")
	repositoryFile := filepath.Join(dir, "restic-repository")
	if err := os.WriteFile(passwordFile, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repositoryFile, []byte("s3:https://AKIAIOSFODNN7EXAMPLE:"+secret+"@192.0.2.40/kv-backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	var argv []string
	reader := answering(fixture(t, "restic/snapshots.json"), nil, &argv)

	backup := reader.Read(context.Background(), protection.DeclaredBackup{
		Name: "share", Tool: "restic", RepositoryFile: repositoryFile, PasswordFile: passwordFile,
	})

	marshalled, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(marshalled), secret) {
		t.Errorf("the reported backup carries what the files hold:\n%s", marshalled)
	}
	if !slices.Contains(argv, "--password-file="+passwordFile) {
		t.Errorf("argv %q does not pass the password file on to the tool", argv)
	}
}

// Every test above stands in for the tool. This one runs the real thing,
// because the seam is only worth what the code behind it does.
func TestRunCommandRunsOneProgramWithNoShellAnywhere(t *testing.T) {
	for _, path := range []string{"/bin/echo", "/bin/false", "/bin/cat"} {
		if _, err := os.Stat(path); err != nil {
			t.Skipf("%s is not on this host", path)
		}
	}
	ctx := context.Background()

	// A shell would expand this. exec does not have one.
	out, err := protection.RunCommand(ctx, "/bin/echo", []string{"$HOME && rm -rf /"}, protection.MaxToolBytes)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "$HOME && rm -rf /\n" {
		t.Errorf("the argument came back as %q, so something read it", out)
	}

	if _, err := protection.RunCommand(ctx, "/bin/echo", []string{strings.Repeat("x", 100)}, 10); !errors.Is(err, protection.ErrToolOutputTooLarge) {
		t.Errorf("an answer over the cap gave %v", err)
	}

	_, err = protection.RunCommand(ctx, "/bin/false", nil, protection.MaxToolBytes)
	var failure *protection.ToolFailure
	if !errors.As(err, &failure) || failure.ExitCode != 1 {
		t.Fatalf("a non-zero exit gave %v", err)
	}

	_, err = protection.RunCommand(ctx, "/bin/cat", []string{"/nonexistent-" + t.Name()}, protection.MaxToolBytes)
	if !errors.As(err, &failure) || failure.Stderr == "" {
		t.Fatalf("a failure gave %v with nothing it said", err)
	}

	deadline, cancel := context.WithTimeout(ctx, time.Nanosecond)
	defer cancel()
	if _, err := protection.RunCommand(deadline, "/bin/echo", []string{"late"}, protection.MaxToolBytes); err == nil {
		t.Error("a deadline that had already passed still ran the command")
	}
}

func TestAToolThisAgentDoesNotKnowIsNotRun(t *testing.T) {
	var argv []string
	reader := answering([]byte("[]"), nil, &argv)

	backup := reader.Read(context.Background(), protection.DeclaredBackup{Name: "core", Tool: "borgmatic"})

	if backup.Reason != protection.ReasonToolAbsent || argv != nil {
		t.Fatalf("reason %q, argv %q, want tool-absent and nothing run", backup.Reason, argv)
	}
}
