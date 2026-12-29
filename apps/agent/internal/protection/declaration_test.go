package protection_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/protection"
)

// The worked example an operator is given. Every rule below is tested
// against a mutation of this document, so the example and the rules cannot
// drift apart.
const exampleDeclaration = `{
  "version": 1,
  "postgres": [
    {
      "name": "core-banking",
      "socketDir": "/var/run/postgresql",
      "port": 5432,
      "database": "corebank",
      "user": "kloudview"
    },
    {
      "name": "card-ledger",
      "host": "192.0.2.17",
      "port": 5433,
      "database": "cardledger",
      "user": "kloudview"
    }
  ],
  "mysql": [
    {
      "name": "card-switch",
      "socket": "/var/run/mysqld/mysqld.sock",
      "user": "kloudview_monitor"
    },
    {
      "name": "card-switch-replica",
      "host": "192.0.2.31",
      "port": 3307,
      "user": "kloudview_monitor"
    }
  ],
  "backups": [
    {
      "name": "core-banking",
      "tool": "pgbackrest",
      "stanza": "corebank",
      "configPath": "/etc/pgbackrest/pgbackrest.conf"
    },
    {
      "name": "file-share",
      "tool": "restic",
      "repositoryFile": "/etc/kloudview/restic-repository",
      "passwordFile": "/etc/kloudview/restic-password"
    },
    {
      "name": "tape-nightly",
      "tool": "result-file",
      "path": "/var/lib/kloudview/backup-result/tape-nightly.json",
      "maxAgeSeconds": 93600
    }
  ]
}
`

// rootOwned stands in for the owner of a file this test cannot create. The
// agent runs as root on a node and the declaration is root's; a test runs as
// nobody in particular. Only the owner is stood in for: the modes below are
// real modes, set by a real chmod, and are checked by the real code.
func rootOwned(fs.FileInfo) (uint32, bool) { return 0, true }

// writeDeclaration puts a declaration where a root-owned one would be and
// gives back its path. The temporary directory is chmodded because this
// host's umask leaves it group-writable, which the real check refuses.
func writeDeclaration(t *testing.T, body string) string {
	t.Helper()
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "kloudview")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "protection.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadRootOwned(t *testing.T, path string) protection.Declared {
	t.Helper()
	return protection.Loader{Owner: rootOwned}.Load(path)
}

func digestOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

func TestADeclarationIsReadWithEverythingItNames(t *testing.T) {
	declared := loadRootOwned(t, writeDeclaration(t, exampleDeclaration))

	if declared.State != "read" || declared.Reason != "" {
		t.Fatalf("state %q reason %q, want read and no reason", declared.State, declared.Reason)
	}
	if declared.Digest != digestOf(exampleDeclaration) {
		t.Errorf("digest %q, want %q", declared.Digest, digestOf(exampleDeclaration))
	}
	wantPostgres := []protection.DeclaredPostgres{
		{Name: "core-banking", SocketDir: "/var/run/postgresql", Port: 5432, Database: "corebank", User: "kloudview"},
		{Name: "card-ledger", Host: "192.0.2.17", Port: 5433, Database: "cardledger", User: "kloudview"},
	}
	if len(declared.Postgres) != len(wantPostgres) {
		t.Fatalf("got %d databases, want %d", len(declared.Postgres), len(wantPostgres))
	}
	for i, want := range wantPostgres {
		if declared.Postgres[i] != want {
			t.Errorf("database %d is %+v, want %+v", i, declared.Postgres[i], want)
		}
	}
	wantMySQL := []protection.DeclaredMySQL{
		{Name: "card-switch", Socket: "/var/run/mysqld/mysqld.sock", Port: 3306, User: "kloudview_monitor"},
		{Name: "card-switch-replica", Host: "192.0.2.31", Port: 3307, User: "kloudview_monitor"},
	}
	if len(declared.MySQL) != len(wantMySQL) {
		t.Fatalf("got %d MySQL servers, want %d", len(declared.MySQL), len(wantMySQL))
	}
	for i, want := range wantMySQL {
		if declared.MySQL[i] != want {
			t.Errorf("MySQL server %d is %+v, want %+v", i, declared.MySQL[i], want)
		}
	}
	wantBackups := []protection.DeclaredBackup{
		{Name: "core-banking", Tool: "pgbackrest", Stanza: "corebank", ConfigPath: "/etc/pgbackrest/pgbackrest.conf"},
		{Name: "file-share", Tool: "restic", RepositoryFile: "/etc/kloudview/restic-repository", PasswordFile: "/etc/kloudview/restic-password"},
		{Name: "tape-nightly", Tool: "result-file", Path: "/var/lib/kloudview/backup-result/tape-nightly.json", MaxAgeSeconds: 93600},
	}
	if len(declared.Backups) != len(wantBackups) {
		t.Fatalf("got %d backups, want %d", len(declared.Backups), len(wantBackups))
	}
	for i, want := range wantBackups {
		if declared.Backups[i] != want {
			t.Errorf("backup %d is %+v, want %+v", i, declared.Backups[i], want)
		}
	}
}

func TestADeclarationThatLeavesOutAPortAndAWindowGetsTheDefaults(t *testing.T) {
	declared := loadRootOwned(t, writeDeclaration(t, `{
	  "version": 1,
	  "postgres": [{"name": "core", "socketDir": "/var/run/postgresql", "database": "corebank", "user": "kloudview"}],
	  "backups": [{"name": "tape", "tool": "result-file", "path": "/var/lib/kloudview/backup-result/tape.json"}]
	}`))

	if declared.State != "read" {
		t.Fatalf("state %q reason %q, want read", declared.State, declared.Reason)
	}
	if got := declared.Postgres[0].Port; got != 5432 {
		t.Errorf("port %d, want the default 5432", got)
	}
	if got := declared.Backups[0].MaxAgeSeconds; got != 26*60*60 {
		t.Errorf("window %d seconds, want the default 26 hours", got)
	}
}

func TestAMySQLServerThatLeavesOutAPortGetsTheDefault(t *testing.T) {
	declared := loadRootOwned(t, writeDeclaration(t, `{
	  "version": 1,
	  "mysql": [{"name": "switch", "socket": "/var/run/mysqld/mysqld.sock", "user": "kloudview_monitor"}]
	}`))

	if declared.State != "read" {
		t.Fatalf("state %q reason %q, want read", declared.State, declared.Reason)
	}
	if got := declared.MySQL[0].Port; got != 3306 {
		t.Errorf("port %d, want the default 3306", got)
	}
}

// One tool value covers Percona XtraBackup and mariabackup, because the two
// write the same metadata and an operator who had to choose between them
// could choose wrong. Which tool actually wrote a copy is read from the copy.
func TestAnXtraBackupSourceIsDeclaredAsOneDirectoryAndNothingElse(t *testing.T) {
	declared := loadRootOwned(t, writeDeclaration(t, `{
	  "version": 1,
	  "backups": [{"name": "card-switch", "tool": "xtrabackup", "directory": "/var/backups/mysql"}]
	}`))

	if declared.State != "read" {
		t.Fatalf("state %q reason %q, want read", declared.State, declared.Reason)
	}
	want := protection.DeclaredBackup{Name: "card-switch", Tool: "xtrabackup", Directory: "/var/backups/mysql"}
	if len(declared.Backups) != 1 || declared.Backups[0] != want {
		t.Errorf("declared %+v, want %+v and nothing else set", declared.Backups, want)
	}
}

// The two engines share one cap because they share one round. A round reads
// its sources one after another, and the staleness limit whatever judges this
// evidence applies is derived from how many sources a round can hold, so a
// second cap of its own would quietly make the worst round longer than the
// contract says it is.
func TestTheDatabaseCapCountsBothEnginesTogether(t *testing.T) {
	declared := loadRootOwned(t, writeDeclaration(t, manyDatabasesAcrossEngines(protection.MaxDatabases)))

	if declared.State != "read" {
		t.Fatalf("state %q reason %q, want read at exactly the cap", declared.State, declared.Reason)
	}
	if got := len(declared.Postgres) + len(declared.MySQL); got != protection.MaxDatabases {
		t.Errorf("read %d databases, want %d", got, protection.MaxDatabases)
	}
}

func TestADeclarationThatIsNotThereDeclaresNothing(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}

	declared := loadRootOwned(t, filepath.Join(base, "kloudview", "protection.json"))

	if declared.State != "missing" {
		t.Fatalf("state %q reason %q, want missing", declared.State, declared.Reason)
	}
	if declared.Digest != "" || declared.Postgres != nil || declared.Backups != nil {
		t.Errorf("a missing declaration gave %+v, want nothing", declared)
	}
}

// Most nodes declare nothing, so a node with no declaration must not read
// as a node whose declaration was tampered with, whatever the directory
// above it looks like.
func TestADeclarationThatIsNotThereIsMissingWhateverIsAboveIt(t *testing.T) {
	path := writeDeclaration(t, exampleDeclaration)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}

	declared := loadRootOwned(t, path)

	if declared.State != "missing" {
		t.Fatalf("state %q reason %q, want missing", declared.State, declared.Reason)
	}
}

// A named pipe where the declaration should be would hold a reader open
// forever, which is a way to stop a node reporting at all.
func TestANamedPipeInsteadOfADeclarationIsRefusedAtOnce(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "protection.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan protection.Declared, 1)
	go func() { done <- loadRootOwned(t, path) }()
	select {
	case declared := <-done:
		if declared.State != "unsafe-permissions" || !strings.Contains(declared.Reason, "plain file") {
			t.Fatalf("state %q reason %q, want a refusal naming what it is", declared.State, declared.Reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the load is still waiting on the pipe")
	}
}

// The mode half of the permission rule, proven against a real file whose
// real mode a real chmod set.
func TestADeclarationOthersCanWriteIsRefusedForItsMode(t *testing.T) {
	path := writeDeclaration(t, exampleDeclaration)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}

	declared := loadRootOwned(t, path)

	if declared.State != "unsafe-permissions" {
		t.Fatalf("state %q reason %q, want unsafe-permissions", declared.State, declared.Reason)
	}
	if !strings.Contains(declared.Reason, "0666") {
		t.Errorf("reason %q names no mode", declared.Reason)
	}
	if declared.Postgres != nil || declared.Backups != nil || declared.Digest != "" {
		t.Errorf("a refused declaration still declared %+v", declared)
	}
}

func TestADirectoryAboveTheDeclarationOthersCanWriteIsRefused(t *testing.T) {
	path := writeDeclaration(t, exampleDeclaration)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}

	declared := loadRootOwned(t, path)

	if declared.State != "unsafe-permissions" {
		t.Fatalf("state %q reason %q, want unsafe-permissions", declared.State, declared.Reason)
	}
	if !strings.Contains(declared.Reason, dir) {
		t.Errorf("reason %q does not name the directory %q", declared.Reason, dir)
	}
	if declared.Postgres != nil || declared.Backups != nil {
		t.Errorf("a refused declaration still declared %+v", declared)
	}
}

// The owner half of the same rule. The agent's real uid is not root's, so
// the real owner of a file this test wrote is already the refusable case.
func TestADeclarationNotOwnedByRootIsRefused(t *testing.T) {
	path := writeDeclaration(t, exampleDeclaration)

	declared := protection.LoadDeclaration(path)

	if declared.State != "unsafe-permissions" {
		t.Fatalf("state %q reason %q, want unsafe-permissions", declared.State, declared.Reason)
	}
	if !strings.Contains(declared.Reason, "uid") {
		t.Errorf("reason %q names no owner", declared.Reason)
	}
	if declared.Postgres != nil || declared.Backups != nil {
		t.Errorf("a refused declaration still declared %+v", declared)
	}
}

// Nothing above is proof that the real owner check would ever pass, so this
// runs it against a file the operating system owns, with no stand-in at all.
func TestTheRealPermissionCheckPassesForARootOwnedFile(t *testing.T) {
	const probe = "/etc/hostname"
	info, err := os.Lstat(probe)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		t.Skipf("%s is not a root-owned plain file on this host", probe)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != 0 {
		t.Skipf("%s is not owned by root on this host", probe)
	}

	declared := protection.LoadDeclaration(probe)

	if declared.State != "malformed" {
		t.Fatalf("state %q reason %q, want the permission check to pass and the content to be refused", declared.State, declared.Reason)
	}
}

func TestASymbolicLinkInTheDeclarationPathIsRefused(t *testing.T) {
	path := writeDeclaration(t, exampleDeclaration)
	link := filepath.Join(filepath.Dir(filepath.Dir(path)), "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}

	declared := loadRootOwned(t, link)

	if declared.State != "unsafe-permissions" || !strings.Contains(declared.Reason, "symbolic link") {
		t.Fatalf("state %q reason %q, want a refusal naming the symbolic link", declared.State, declared.Reason)
	}
}

func TestADeclarationOverTheCapIsTooLarge(t *testing.T) {
	body := `{"version": 1, "postgres": [], "backups": []}` + strings.Repeat(" ", protection.MaxDeclarationBytes)

	declared := loadRootOwned(t, writeDeclaration(t, body))

	if declared.State != "too-large" {
		t.Fatalf("state %q reason %q, want too-large", declared.State, declared.Reason)
	}
	if declared.Postgres != nil || declared.Backups != nil {
		t.Errorf("an oversize declaration still declared %+v", declared)
	}
}

// Every way a document can be refused whole. The secret token is in each
// body so the refusal can be held to naming nothing inside the file.
func TestAMalformedDeclarationRefusesTheWholeDocument(t *testing.T) {
	const token = "the-secret-stanza-name"
	cases := []struct {
		name string
		body string
	}{
		{"not json", `this is not json, ` + token},
		{"trailing data", `{"version": 1, "postgres": [], "backups": []} {"stanza": "` + token + `"}`},
		{"an unknown field", `{"version": 1, "shell": "` + token + `", "postgres": [], "backups": []}`},
		// The decoder's own error names the field it tripped on, and a
		// field name is content: this is the case that holds the refusal to
		// a sentence of its own rather than the decoder's.
		{"an unknown field named after something in the file", `{"version": 1, "` + token + `": 1, "postgres": [], "backups": []}`},
		{"an unknown version", `{"version": 2, "postgres": [], "backups": [{"name": "` + token + `", "tool": "restic", "repositoryFile": "/etc/r", "passwordFile": "/etc/p"}]}`},
		{"no version", `{"postgres": [], "backups": [{"name": "` + token + `", "tool": "restic", "repositoryFile": "/etc/r", "passwordFile": "/etc/p"}]}`},
		{"an unknown field in an entry", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file", "path": "/var/lib/x.json", "command": "` + token + `"}]}`},
		{"a name with a capital letter", `{"version": 1, "backups": [{"name": "Tape-` + token + `", "tool": "result-file", "path": "/var/lib/x.json"}]}`},
		{"a name that starts with a digit", `{"version": 1, "backups": [{"name": "1tape", "tool": "result-file", "path": "/var/lib/x.json"}]}`},
		{"a name that is a flag", `{"version": 1, "backups": [{"name": "-tape", "tool": "result-file", "path": "/var/lib/x.json"}]}`},
		{"a name over the cap", `{"version": 1, "backups": [{"name": "` + strings.Repeat("t", protection.MaxNameChars+1) + `", "tool": "result-file", "path": "/var/lib/x.json"}]}`},
		{"a duplicate database name", `{"version": 1, "postgres": [
			{"name": "core", "socketDir": "/var/run/postgresql", "database": "a", "user": "kv"},
			{"name": "core", "socketDir": "/var/run/postgresql", "database": "` + token + `", "user": "kv"}]}`},
		{"a duplicate backup name", `{"version": 1, "backups": [
			{"name": "tape", "tool": "result-file", "path": "/var/lib/a.json"},
			{"name": "tape", "tool": "result-file", "path": "/var/lib/` + token + `.json"}]}`},
		{"a relative path", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file", "path": "var/lib/` + token + `.json"}]}`},
		{"an unclean path", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file", "path": "/var/lib/../lib/` + token + `.json"}]}`},
		{"a path that is a flag", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file", "path": "--config=/var/lib/` + token + `.json"}]}`},
		{"a tool nobody wrote", `{"version": 1, "backups": [{"name": "tape", "tool": "` + token + `", "path": "/var/lib/x.json"}]}`},
		{"a field that belongs to another tool", `{"version": 1, "backups": [{"name": "tape", "tool": "pgbackrest", "stanza": "corebank", "passwordFile": "/etc/` + token + `"}]}`},
		{"a tool without the fields it needs", `{"version": 1, "backups": [{"name": "share", "tool": "restic", "repositoryFile": "/etc/` + token + `"}]}`},
		{"a result file without a path", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file"}]}`},
		{"an xtrabackup source without a directory", `{"version": 1, "backups": [{"name": "` + token + `", "tool": "xtrabackup"}]}`},
		{"an xtrabackup directory that is relative", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "var/backups/` + token + `"}]}`},
		{"an xtrabackup directory that is unclean", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/../backups/` + token + `"}]}`},
		{"an xtrabackup directory that is a flag", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "--target-dir=/var/backups/` + token + `"}]}`},
		{"an xtrabackup source given pgBackRest's stanza", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "stanza": "` + token + `"}]}`},
		{"an xtrabackup source given a result file's path", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "path": "/var/lib/` + token + `.json"}]}`},
		{"an xtrabackup source given a result file's window", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "maxAgeSeconds": 93600}]}`},
		{"an xtrabackup source given restic's files", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "repositoryFile": "/etc/` + token + `", "passwordFile": "/etc/p"}]}`},
		{"a result file given an xtrabackup directory", `{"version": 1, "backups": [{"name": "tape", "tool": "result-file", "path": "/var/lib/x.json", "directory": "/var/backups/` + token + `"}]}`},
		{"a pgbackrest stanza given an xtrabackup directory", `{"version": 1, "backups": [{"name": "core", "tool": "pgbackrest", "stanza": "corebank", "directory": "/var/backups/` + token + `"}]}`},
		// Nothing xtrabackup needs is a credential, so neither spelling of one
		// is a field this format has. The refusal is the decoder's
		// unknown-field rule, as it is for a MySQL server above.
		{"an xtrabackup source carrying a password", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "password": "` + token + `"}]}`},
		{"an xtrabackup source carrying a password file", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "xtrabackupPasswordFile": "/etc/` + token + `"}]}`},
		// There is no command and no argument in this format. A declaration
		// that names one is a document whose writer believed the agent would
		// run what they wrote.
		{"an xtrabackup source carrying a command", `{"version": 1, "backups": [{"name": "switch", "tool": "xtrabackup", "directory": "/var/backups/mysql", "prepareCommand": "xtrabackup --prepare ` + token + `"}]}`},
		{"a port above the range", `{"version": 1, "postgres": [{"name": "core", "host": "192.0.2.17", "port": 65536, "database": "` + token + `", "user": "kv"}]}`},
		{"a port below the range", `{"version": 1, "postgres": [{"name": "core", "host": "192.0.2.17", "port": -1, "database": "` + token + `", "user": "kv"}]}`},
		{"a database with neither a socket nor a host", `{"version": 1, "postgres": [{"name": "core", "database": "` + token + `", "user": "kv"}]}`},
		{"a database with both a socket and a host", `{"version": 1, "postgres": [{"name": "core", "socketDir": "/var/run/postgresql", "host": "192.0.2.17", "database": "` + token + `", "user": "kv"}]}`},
		{"a database name that could carry a keyword", `{"version": 1, "postgres": [{"name": "core", "host": "192.0.2.17", "database": "corebank password=` + token + `", "user": "kv"}]}`},
		{"a host that is a flag", `{"version": 1, "postgres": [{"name": "core", "host": "-h192.0.2.17", "database": "` + token + `", "user": "kv"}]}`},
		{"a socket directory that is relative", `{"version": 1, "postgres": [{"name": "core", "socketDir": "run/` + token + `", "database": "a", "user": "kv"}]}`},
		{"more databases than the cap", manyDatabases(protection.MaxDatabases + 1)},
		{"more backups than the cap", manyBackups(protection.MaxBackups + 1)},
		{"a MySQL server with neither a socket nor a host", `{"version": 1, "mysql": [{"name": "core", "user": "` + token + `"}]}`},
		{"a MySQL server with both a socket and a host", `{"version": 1, "mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "host": "192.0.2.31", "user": "` + token + `"}]}`},
		{"a MySQL socket that is relative", `{"version": 1, "mysql": [{"name": "core", "socket": "run/` + token + `.sock", "user": "kv"}]}`},
		{"a MySQL socket that is a flag", `{"version": 1, "mysql": [{"name": "core", "socket": "--socket=/var/run/` + token + `.sock", "user": "kv"}]}`},
		{"a MySQL host that is a flag", `{"version": 1, "mysql": [{"name": "core", "host": "-h192.0.2.31", "user": "` + token + `"}]}`},
		{"a MySQL port above the range", `{"version": 1, "mysql": [{"name": "core", "host": "192.0.2.31", "port": 65536, "user": "` + token + `"}]}`},
		{"a MySQL user that could carry a keyword", `{"version": 1, "mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "user": "kv password=` + token + `"}]}`},
		{"a MySQL server with no user", `{"version": 1, "mysql": [{"name": "` + token + `", "socket": "/var/run/mysqld/mysqld.sock"}]}`},
		// A password is not a field this format has. The refusal is the
		// decoder's unknown-field rule, which is what keeps a credential out
		// of the one document that says what to read.
		{"a MySQL server carrying a password", `{"version": 1, "mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "user": "kv", "password": "` + token + `"}]}`},
		{"a MySQL server carrying a password file", `{"version": 1, "mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "user": "kv", "passwordFile": "/etc/` + token + `"}]}`},
		// socketDir and database belong to the PostgreSQL entry. A MySQL
		// socket is a file and not a directory, and no schema is read, so
		// either field is a document whose writer thought they declared
		// something this agent would act on.
		{"a MySQL server given PostgreSQL's socket directory", `{"version": 1, "mysql": [{"name": "core", "socketDir": "/var/run/` + token + `", "user": "kv"}]}`},
		{"a MySQL server given a database", `{"version": 1, "mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "database": "` + token + `", "user": "kv"}]}`},
		{"a duplicate MySQL name", `{"version": 1, "mysql": [
			{"name": "core", "socket": "/var/run/mysqld/a.sock", "user": "kv"},
			{"name": "core", "socket": "/var/run/mysqld/` + token + `.sock", "user": "kv"}]}`},
		// One report lists every database under one name, so a name used
		// twice across the two engines would be two readings a reader of the
		// evidence could not tell apart.
		{"a name used by a PostgreSQL cluster and a MySQL server", `{"version": 1,
			"postgres": [{"name": "core", "socketDir": "/var/run/postgresql", "database": "` + token + `", "user": "kv"}],
			"mysql": [{"name": "core", "socket": "/var/run/mysqld/mysqld.sock", "user": "kv"}]}`},
		{"more databases than the cap across both engines", manyDatabasesAcrossEngines(protection.MaxDatabases + 1)},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			declared := loadRootOwned(t, writeDeclaration(t, test.body))

			if declared.State != "malformed" {
				t.Fatalf("state %q reason %q, want malformed", declared.State, declared.Reason)
			}
			if declared.Reason == "" {
				t.Error("a refusal with no reason")
			}
			if strings.Contains(declared.Reason, token) {
				t.Errorf("reason %q quotes the file's own content", declared.Reason)
			}
			if declared.Postgres != nil || declared.MySQL != nil || declared.Backups != nil {
				t.Errorf("a refused declaration still declared %d clusters, %d MySQL servers and %d backups",
					len(declared.Postgres), len(declared.MySQL), len(declared.Backups))
			}
			if declared.Digest == "" {
				t.Error("a refused declaration has no digest, so a reader cannot see it change")
			}
		})
	}
}

func TestTheDigestFollowsTheFileAndNotItsMeaning(t *testing.T) {
	first := loadRootOwned(t, writeDeclaration(t, exampleDeclaration))
	again := loadRootOwned(t, writeDeclaration(t, exampleDeclaration))
	changed := loadRootOwned(t, writeDeclaration(t, strings.Replace(exampleDeclaration, "corebank", "cardbank", 1)))

	if first.Digest != again.Digest {
		t.Errorf("the same bytes gave %q and %q", first.Digest, again.Digest)
	}
	if changed.Digest == first.Digest {
		t.Errorf("a changed declaration kept the digest %q", first.Digest)
	}
	if len(first.Digest) != 16 {
		t.Errorf("digest %q is not 16 hex digits", first.Digest)
	}
}

func manyDatabases(n int) string {
	var b strings.Builder
	b.WriteString(`{"version": 1, "postgres": [`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name": "core-`)
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString(string(rune('a' + i/26)))
		b.WriteString(`", "socketDir": "/var/run/postgresql", "database": "corebank", "user": "kv"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

// manyDatabasesAcrossEngines splits n databases between the two engines, so
// neither list alone reaches the cap.
func manyDatabasesAcrossEngines(n int) string {
	var b strings.Builder
	b.WriteString(`{"version": 1, "postgres": [`)
	for i := range n / 2 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name": "pg-` + suffix(i) + `", "socketDir": "/var/run/postgresql", "database": "corebank", "user": "kv"}`)
	}
	b.WriteString(`], "mysql": [`)
	for i := range n - n/2 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name": "my-` + suffix(i) + `", "socket": "/var/run/mysqld/mysqld.sock", "user": "kv"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

func suffix(i int) string {
	return string(rune('a'+i%26)) + string(rune('a'+i/26))
}

func manyBackups(n int) string {
	var b strings.Builder
	b.WriteString(`{"version": 1, "backups": [`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name": "tape-`)
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString(string(rune('a' + i/26)))
		b.WriteString(`", "tool": "result-file", "path": "/var/lib/kloudview/backup-result/tape.json"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}
