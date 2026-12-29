package protection

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// BackupReader reads one declared backup source. Every field is a seam so
// a test can stand in for the tool; the zero value reads the real host.
type BackupReader struct {
	// Lookup finds a tool's absolute path. Nil means the fixed allowlist.
	Lookup func(tool string) (string, bool)
	// Run executes a fixed command with fixed arguments and returns at most
	// limit bytes of its standard output.
	Run func(ctx context.Context, path string, args []string, limit int64) ([]byte, error)
	// Now is the clock, for a result file's age.
	Now func() time.Time
}

// toolPaths is where a tool may be run from, and the only place. The
// declaration never names a binary and neither does $PATH: a declaration
// that could name one would be a way to run anything as root, and a $PATH
// this agent trusted would be a way to run anything root's environment
// points at. A tool that is not one of these paths is not run.
var toolPaths = map[string][]string{
	ToolPgBackRest: {"/usr/bin/pgbackrest", "/usr/local/bin/pgbackrest"},
	ToolRestic:     {"/usr/bin/restic", "/usr/local/bin/restic"},
}

// commandEnv is the whole environment a tool is given. The agent's own
// environment is never passed on: it holds whatever the unit file and the
// operator put there, which on a database node is where PGPASSWORD and
// RESTIC_PASSWORD live, and a tool that never receives them cannot print
// them back. LC_ALL keeps a tool's messages in the one language this code
// was written to recognise.
var commandEnv = []string{"LC_ALL=C"}

// ErrToolOutputTooLarge is the answer being over its cap. A tool that
// answers with more than the agent reads is reported as too-large rather
// than parsed in part, because half a list of copies reads as a shorter
// list of copies.
var ErrToolOutputTooLarge = errors.New("the tool's answer is over its cap")

// ToolFailure is a tool that ran and exited non-zero. Stderr is what it
// said, which is how a source that is not set up is told from one that
// cannot be reached; it is the reader's to classify and never reported
// unsanitized.
type ToolFailure struct {
	ExitCode int
	Stderr   string
}

func (f *ToolFailure) Error() string {
	return fmt.Sprintf("the tool exited %d", f.ExitCode)
}

// Read takes one declared source and returns what it says, or why it could
// not be read. It never returns an error: a reading that could not be
// taken is a reading that says so.
func (r BackupReader) Read(ctx context.Context, declared DeclaredBackup) Backup {
	switch declared.Tool {
	case ToolPgBackRest:
		return r.readPgBackRest(ctx, declared)
	case ToolRestic:
		return r.readRestic(ctx, declared)
	case ToolResultFile:
		return r.readResultFile(declared)
	case ToolXtraBackup:
		return r.readXtraBackup(ctx, declared)
	default:
		// LoadDeclaration cannot produce this. A runner that built a source
		// by hand can, and a source this agent does not know how to read is
		// the same fact as a tool it does not have.
		backup := Backup{Observation: r.observe(declared.Name, declared.Tool), Tool: declared.Tool, Copies: []Copy{}}
		return r.unreadable(backup, ReasonToolAbsent, "")
	}
}

// runTool finds the tool, runs it, and gives back its output or the reason
// the reading failed.
func (r BackupReader) runTool(ctx context.Context, tool string, args []string) (path string, out []byte, reason, detail string) {
	lookup := r.Lookup
	if lookup == nil {
		lookup = LookupTool
	}
	path, ok := lookup(tool)
	if !ok {
		return "", nil, ReasonToolAbsent, ""
	}
	run := r.Run
	if run == nil {
		run = RunCommand
	}
	out, err := run(ctx, path, args, MaxToolBytes)
	if err == nil {
		return path, out, "", ""
	}
	reason, detail = classifyToolError(ctx, err)
	return path, nil, reason, detail
}

// LookupTool is the real host's lookup: the first allowlisted path that is
// there and executable.
func LookupTool(tool string) (string, bool) {
	for _, path := range toolPaths[tool] {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path, true
		}
	}
	return "", false
}

// RunCommand runs one fixed command with fixed arguments. There is no shell
// anywhere in this path and no part of the argument list comes from a
// string that was split: exec takes the argv as given, so a value from a
// declaration cannot become a second command.
func RunCommand(ctx context.Context, path string, args []string, limit int64) ([]byte, error) {
	command := exec.CommandContext(ctx, path, args...)
	command.Env = commandEnv
	out := &cappedBuffer{limit: limit}
	errOut := &cappedBuffer{limit: MaxTextChars * 8}
	command.Stdout = out
	command.Stderr = errOut
	err := command.Run()
	if out.over {
		return nil, ErrToolOutputTooLarge
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, &ToolFailure{ExitCode: exit.ExitCode(), Stderr: errOut.buf.String()}
		}
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// cappedBuffer keeps the first limit bytes and remembers that there were
// more. It accepts the writes it throws away so the tool runs to its own
// end and its exit status still means what it says, rather than dying of a
// closed pipe partway through.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int64
	over  bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := c.limit - int64(c.buf.Len())
	if int64(len(p)) > room {
		c.over = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

// notConfigured is what a tool says about a source that was never set up.
// The list is deliberately short and the fallback is unreachable, which is
// also a reading: naming the wrong one of two reasons is worse than naming
// the general one, so only phrases that mean "this does not exist yet" are
// here.
var notConfigured = []string{
	"is there a repository at the following location",
	"unable to open config file",
	"wrong password or no key found",
	"missing stanza",
	"does not exist",
	"no such file or directory",
}

// classifyToolError turns what went wrong into one of UnreadableReasons.
// Each one is a different thing for an operator to do, which is why the
// stderr is read at all.
func classifyToolError(ctx context.Context, err error) (reason, detail string) {
	switch {
	case errors.Is(err, ErrToolOutputTooLarge):
		return ReasonTooLarge, ""
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ReasonTimedOut, ""
	case errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES):
		return ReasonNoPermission, ""
	case errors.Is(err, fs.ErrNotExist):
		return ReasonToolAbsent, ""
	}
	var failure *ToolFailure
	if !errors.As(err, &failure) {
		return ReasonUnreachable, sanitizeText(err.Error())
	}
	detail = sanitizeText(failure.Stderr)
	lower := strings.ToLower(failure.Stderr)
	switch {
	case strings.Contains(lower, "permission denied"):
		return ReasonNoPermission, detail
	case slices.ContainsFunc(notConfigured, func(phrase string) bool { return strings.Contains(lower, phrase) }):
		return ReasonNotConfigured, detail
	}
	return ReasonUnreachable, detail
}

// secretValue matches a value a tool printed that is a secret by the name
// next to it, and userinfo matches one that is a secret by where it sits in
// a URL. A tool's own words are the most useful thing in an unreadable
// reading and also the one place a password can arrive from, so they are
// reported with these two shapes taken out.
var (
	secretValue = regexp.MustCompile(`(?i)\b([a-z0-9_.-]*(?:password|passwd|secret|token|credential|cipher-pass|apikey|api-key|access-key|secret-key)[a-z0-9_.-]*)\s*[:=]\s*("[^"]*"|'[^']*'|\S+)`)
	userinfo    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/@\s]+)@`)
)

// sanitizeText bounds and cleans anything a tool said before it is
// reported. Control characters go because this ends up in a JSON document
// and a console, and the length goes because MaxTextChars is what the
// server takes.
func sanitizeText(text string) string {
	text = secretValue.ReplaceAllString(text, "$1=[redacted]")
	text = userinfo.ReplaceAllString(text, "$1[redacted]@")
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > MaxTextChars {
		text = text[:MaxTextChars]
	}
	return text
}

// observe starts a reading. The caller fills in what it read, or calls
// unreadable; there is no third way to finish one.
func (r BackupReader) observe(name, source string) Observation {
	return Observation{Name: name, Source: source, ObservedAt: r.now()}
}

func (r BackupReader) read(backup Backup) Backup {
	backup.State = StateRead
	backup.DurationMS = r.since(backup.ObservedAt)
	return backup
}

// unreadable finishes a reading that could not be taken, and says so in the
// log. The log carries the reason, which is a fixed vocabulary, and never
// the detail: what a tool printed is bounded and redacted for the report,
// and a log line is bounded by nothing.
func (r BackupReader) unreadable(backup Backup, reason, detail string) Backup {
	backup.State = StateUnreadable
	backup.Reason = reason
	backup.Detail = detail
	backup.DurationMS = r.since(backup.ObservedAt)
	if backup.Copies == nil {
		backup.Copies = []Copy{}
	}
	slog.Warn("backup source unreadable", "source", backup.Name, "tool", backup.Tool, "reason", reason)
	return backup
}

func (r BackupReader) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

func (r BackupReader) since(start time.Time) int64 {
	return r.now().Sub(start).Milliseconds()
}

// newestCopies holds a source to MaxCopies and says when it bit. A node
// with a year of snapshots reports its newest ones rather than nothing, and
// a reader can see that there are more.
func newestCopies(copies []Copy) ([]Copy, bool) {
	slices.SortStableFunc(copies, func(a, b Copy) int { return copyTime(b).Compare(copyTime(a)) })
	if len(copies) <= MaxCopies {
		return copies, false
	}
	return copies[:MaxCopies], true
}

// copyTime is when a copy was made, for ordering only. A copy the tool gave
// no time for sorts last rather than first: it is not evidence of a recent
// backup.
func copyTime(made Copy) time.Time {
	switch {
	case made.FinishedAt != nil:
		return *made.FinishedAt
	case made.StartedAt != nil:
		return *made.StartedAt
	}
	return time.Time{}
}

// readCappedFile reads a file the declaration named, bounded. It is the one
// place a declared path is opened, so the reasons a file cannot be read are
// decided once.
func readCappedFile(path string, limit int64) (raw []byte, reason string) {
	file, err := os.Open(path)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, ReasonMissing
		case errors.Is(err, fs.ErrPermission):
			return nil, ReasonNoPermission
		}
		return nil, ReasonUnreachable
	}
	defer file.Close()
	raw, err = io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, ReasonUnreachable
	}
	if int64(len(raw)) > limit {
		return nil, ReasonTooLarge
	}
	return raw, ""
}
