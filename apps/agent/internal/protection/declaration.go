package protection

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// DeclarationPath is where a host declares what this agent may read. It is
// a constant and not configuration on purpose: the one thing that decides
// which databases, files and commands the agent touches has to be a
// root-owned file on the node itself, so a server that has been taken over
// cannot point an agent anywhere new.
const DeclarationPath = "/etc/kloudview/protection.json"

// DeclarationVersion is the only document version this agent reads. A file
// that says anything else is refused whole rather than guessed at, which is
// also how the format grows: a reader of version 1 never half-reads a
// version 2 document.
const DeclarationVersion = 1

// DefaultPostgresPort and DefaultResultFileMaxAge fill in what a
// declaration leaves out. The window is 26 hours so a nightly backup that
// ran two hours late is still current and one that did not run at all is
// stale by the next morning.
const (
	DefaultPostgresPort     = 5432
	DefaultMySQLPort        = 3306
	DefaultResultFileMaxAge = int64(26 * 60 * 60)
)

// maxPathChars bounds a path the declaration gives. It is PATH_MAX and not
// one of the report's caps: a longer path is not something the kernel would
// open anyway, so refusing it here costs nothing.
const maxPathChars = 4096

// Declared is what the host says to read. State is one of
// protection.DeclarationStates.
//
// The document is JSON and looks like this:
//
//	{
//	  "version": 1,
//	  "postgres": [
//	    {
//	      "name": "core-banking",
//	      "socketDir": "/var/run/postgresql",
//	      "port": 5432,
//	      "database": "corebank",
//	      "user": "kloudview"
//	    }
//	  ],
//	  "mysql": [
//	    {
//	      "name": "card-switch",
//	      "socket": "/var/run/mysqld/mysqld.sock",
//	      "user": "kloudview_monitor"
//	    }
//	  ],
//	  "backups": [
//	    {
//	      "name": "core-banking",
//	      "tool": "pgbackrest",
//	      "stanza": "corebank",
//	      "configPath": "/etc/pgbackrest/pgbackrest.conf"
//	    },
//	    {
//	      "name": "file-share",
//	      "tool": "restic",
//	      "repositoryFile": "/etc/kloudview/restic-repository",
//	      "passwordFile": "/etc/kloudview/restic-password"
//	    },
//	    {
//	      "name": "card-switch",
//	      "tool": "xtrabackup",
//	      "directory": "/var/backups/mysql"
//	    },
//	    {
//	      "name": "tape-nightly",
//	      "tool": "result-file",
//	      "path": "/var/lib/kloudview/backup-result/tape-nightly.json",
//	      "maxAgeSeconds": 93600
//	    }
//	  ]
//	}
//
// What it cannot say is as much of the format as what it can. There is no
// command, no command string, no SQL, no flag and no password anywhere in
// it: a backup source names a tool this agent already knows how to run and
// the paths that tool needs, and nothing a value could hold would make the
// agent run something else.
type Declared struct {
	State    string
	Digest   string // first 16 hex digits of the file's SHA-256
	Reason   string // why it was refused, naming nothing inside it
	Postgres []DeclaredPostgres
	MySQL    []DeclaredMySQL
	Backups  []DeclaredBackup
}

// DeclaredPostgres is one cluster to read. Exactly one of SocketDir and
// Host says where it is: a local socket is the usual case on a node that
// runs its own database, and Host is for one that does not.
//
// Database and User are held to a conservative identifier shape rather than
// everything PostgreSQL would quote. The reader sets them as fields on a
// pgconn.Config and never builds a connection string, so a space or an
// equals sign in one cannot carry a second keyword anywhere; this is the
// second lock on that door rather than the first, kept so that a future
// reader which does format a DSN cannot reintroduce the problem quietly.
type DeclaredPostgres struct {
	Name      string `json:"name"`      // matches ^[a-z][a-z0-9_-]*$, at most MaxNameChars
	SocketDir string `json:"socketDir"` // absolute path, e.g. /var/run/postgresql
	Host      string `json:"host"`      // used only when SocketDir is empty
	Port      int    `json:"port"`      // 1-65535, default 5432
	Database  string `json:"database"`
	User      string `json:"user"`
}

// DeclaredMySQL is one MySQL or MariaDB server to read. Exactly one of
// Socket and Host says where it is, and Socket is preferred: it is the only
// way the server can authenticate this agent by the account it runs as, so
// it is the only way to read a database with no credential at all.
//
// Which of the two engines it is, and which distribution, is read from the
// server rather than declared. An operator cannot get it wrong, and a server
// that was migrated from one to the other does not need its declaration
// changed.
//
// There is no password and no password file, and that absence is the format
// rather than a default. See [MySQLReader] for what the agent does instead,
// and what it refuses to do.
//
// There is no schema either. The one thing a schema would buy is the size of
// the data, and information_schema.tables lists only the tables the account
// may see, so a least-privilege monitoring account would be answered nought
// bytes by a two terabyte database. A figure like that is unreadable wearing
// the clothes of a reading, which is the one thing this collection must
// never produce, so no size is read from these engines at all.
type DeclaredMySQL struct {
	Name   string `json:"name"`   // matches ^[a-z][a-z0-9_-]*$, at most MaxNameChars
	Socket string `json:"socket"` // absolute path of the server's socket file, e.g. /var/run/mysqld/mysqld.sock
	Host   string `json:"host"`   // used only when Socket is empty
	Port   int    `json:"port"`   // 1-65535, default 3306
	User   string `json:"user"`
}

// DeclaredBackup is one backup source to read. Tool decides which of the
// other fields may be set; a field belonging to another tool refuses the
// document, so there is no entry whose tool and contents disagree.
type DeclaredBackup struct {
	Name           string `json:"name"`
	Tool           string `json:"tool"`           // one of protection.BackupTools
	Stanza         string `json:"stanza"`         // pgbackrest
	ConfigPath     string `json:"configPath"`     // pgbackrest, absolute
	RepositoryFile string `json:"repositoryFile"` // restic, absolute
	PasswordFile   string `json:"passwordFile"`   // restic, absolute
	Path           string `json:"path"`           // result-file, absolute
	MaxAgeSeconds  int64  `json:"maxAgeSeconds"`  // result-file, default 26h
	// Directory is where XtraBackup or mariabackup leaves its copies, one
	// subdirectory each, absolute. It is the whole of what this tool is told:
	// there is no command to prepare a copy, no server to ask about it and no
	// credential, because the metadata the tool already wrote beside each
	// copy is the evidence and reading a file needs none of those.
	Directory string `json:"directory"` // xtrabackup, absolute
}

// declarationFile is the document itself. Version is required: a file
// without one is a file written against no format at all.
type declarationFile struct {
	Version  int                `json:"version"`
	Postgres []DeclaredPostgres `json:"postgres"`
	MySQL    []DeclaredMySQL    `json:"mysql"`
	Backups  []DeclaredBackup   `json:"backups"`
}

// Loader reads a declaration. The zero value reads the real host; Owner is
// a seam because a test cannot create a file root owns, and the owner is
// the one part of the check that cannot be set up from user space. Modes
// are always the file's real modes.
type Loader struct {
	// Owner gives a file's owning uid. Nil means the operating system's.
	Owner func(fs.FileInfo) (uid uint32, ok bool)
}

// LoadDeclaration reads the declaration at path on this host.
func LoadDeclaration(path string) Declared { return Loader{}.Load(path) }

// Load reads a declaration and refuses it whole on anything it does not
// like. A refusal declares nothing: half a declaration would be a node
// reporting on some of what it should protect and silently not the rest.
func (l Loader) Load(path string) Declared {
	raw, state, reason := l.read(path)
	if state != StateRead {
		return Declared{State: state, Reason: reason}
	}
	digest := digestOfDeclaration(raw)
	file, err := decodeDeclaration(raw)
	if err != nil {
		return Declared{State: DeclarationMalformed, Digest: digest, Reason: err.Error()}
	}
	return Declared{State: StateRead, Digest: digest, Postgres: file.Postgres, MySQL: file.MySQL, Backups: file.Backups}
}

// read returns the file's bytes, or the state that says why there are none.
// The state it returns on success is StateRead, which is not one of
// DeclarationStates: the caller decides between read and malformed.
func (l Loader) read(path string) ([]byte, string, string) {
	// Whether the file is there is settled before whether it is safe. Most
	// nodes declare nothing, and a node with no declaration must read as a
	// node with no declaration rather than as one that was tampered with:
	// unsafe-permissions is how this agent says somebody could have
	// replaced what it read, and there is nothing to replace here.
	//
	// O_NOFOLLOW is why a symbolic link cannot stand in for the file, and
	// O_NONBLOCK is why a named pipe in its place cannot hold the agent
	// open forever. Neither changes how a plain file reads.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, DeclarationMissing, ""
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, DeclarationUnsafe, fmt.Sprintf("%s is a symbolic link", path)
		}
		// A file the agent may not read is reported under the same state as
		// one anyone may write, because neither is a declaration this agent
		// acted on and there is no third state on the wire for it. The
		// reason is what tells them apart, so it names the permission
		// rather than saying the file would not open: the fix for this one
		// is chmod 0644, and for the other it is the opposite.
		if errors.Is(err, fs.ErrPermission) {
			return nil, DeclarationUnsafe, fmt.Sprintf("%s cannot be read by the agent account; it must be mode 0644 root:root", path)
		}
		return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be opened", path)
	}
	defer file.Close()
	if reason, ok := l.checkDirectories(path); !ok {
		return nil, DeclarationUnsafe, reason
	}
	// The check is on the open file and not on its path: between a stat and
	// an open, a path can be made to point somewhere else, and the handle
	// cannot.
	info, err := file.Stat()
	if err != nil {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be read", path)
	}
	if !info.Mode().IsRegular() {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s is not a plain file", path)
	}
	if reason, ok := l.checkOwnerAndMode(path, info, false); !ok {
		return nil, DeclarationUnsafe, reason
	}
	raw, err := io.ReadAll(io.LimitReader(file, MaxDeclarationBytes+1))
	if err != nil {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be read", path)
	}
	if len(raw) > MaxDeclarationBytes {
		return nil, DeclarationTooLarge, fmt.Sprintf("the declaration is over %d bytes", MaxDeclarationBytes)
	}
	return raw, StateRead, ""
}

// checkDirectories holds every directory from the root down to the file to
// the same rule as the file. A declaration in a directory someone else can
// write is a declaration someone else can replace.
func (l Loader) checkDirectories(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return fmt.Sprintf("%s is not an absolute path", path), false
	}
	dir := filepath.Dir(filepath.Clean(path))
	var chain []string
	for {
		chain = append(chain, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	slices.Reverse(chain)
	for _, dir := range chain {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return "", true // a directory that went away under an open file
			}
			return fmt.Sprintf("%s could not be read", dir), false
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Sprintf("%s is a symbolic link", dir), false
		}
		if !info.IsDir() {
			return "", true // likewise: there is no file under a file
		}
		if reason, ok := l.checkOwnerAndMode(dir, info, true); !ok {
			return reason, false
		}
	}
	return "", true
}

// checkOwnerAndMode is the whole permission rule: root owns it and nobody
// else may write it. A directory others can write passes only when it is
// sticky, because the sticky bit is exactly the promise this check needs,
// that only an entry's owner can replace the entry. /tmp is the reason that
// exception exists. No such exception holds for a plain file.
func (l Loader) checkOwnerAndMode(path string, info fs.FileInfo, directory bool) (string, bool) {
	owner := l.Owner
	if owner == nil {
		owner = fileOwner
	}
	uid, ok := owner(info)
	if !ok {
		return fmt.Sprintf("the owner of %s could not be read", path), false
	}
	if uid != 0 {
		return fmt.Sprintf("%s is owned by uid %d, not root", path, uid), false
	}
	perm := info.Mode().Perm()
	if perm&0o022 != 0 && !(directory && info.Mode()&fs.ModeSticky != 0) {
		return fmt.Sprintf("%s is mode 0%03o, writable by someone other than root", path, perm), false
	}
	return "", true
}

func fileOwner(info fs.FileInfo) (uint32, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Uid, true
}

func digestOfDeclaration(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

var (
	declaredName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	// declaredIdentifier is narrower than PostgreSQL's own identifier rules
	// on purpose. See DeclaredPostgres.
	declaredIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$-]*$`)
	declaredHostname   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)
)

// decodeDeclaration parses the document and refuses all of it on anything
// out of bounds. Every error here is a fixed sentence: the decoder's own
// errors quote the field or value they tripped on, and this one is reported
// to the server and shown in a console, so nothing from inside the file may
// reach it.
func decodeDeclaration(raw []byte) (declarationFile, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var file declarationFile
	if err := decoder.Decode(&file); err != nil {
		return declarationFile{}, errors.New("the declaration is not a document this agent reads")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return declarationFile{}, errors.New("the declaration is followed by more data")
	}
	if file.Version != DeclarationVersion {
		return declarationFile{}, fmt.Errorf("the declaration is not version %d", DeclarationVersion)
	}
	// The cap counts both engines together because they share one round, and
	// the staleness limit whatever judges this evidence applies is derived
	// from how many sources a round can hold.
	if len(file.Postgres)+len(file.MySQL) > MaxDatabases {
		return declarationFile{}, fmt.Errorf("the declaration names more than %d databases", MaxDatabases)
	}
	if len(file.Backups) > MaxBackups {
		return declarationFile{}, fmt.Errorf("the declaration names more than %d backups", MaxBackups)
	}
	// One name space across both engines: the report lists every database
	// under one name, so a name used twice would be two readings a reader of
	// the evidence could not tell apart.
	names := map[string]bool{}
	for i := range file.Postgres {
		if err := checkPostgres(&file.Postgres[i]); err != nil {
			return declarationFile{}, err
		}
		if names[file.Postgres[i].Name] {
			return declarationFile{}, errors.New("the declaration names a database twice")
		}
		names[file.Postgres[i].Name] = true
	}
	for i := range file.MySQL {
		if err := checkMySQL(&file.MySQL[i]); err != nil {
			return declarationFile{}, err
		}
		if names[file.MySQL[i].Name] {
			return declarationFile{}, errors.New("the declaration names a database twice")
		}
		names[file.MySQL[i].Name] = true
	}
	names = map[string]bool{}
	for i := range file.Backups {
		if err := checkBackup(&file.Backups[i]); err != nil {
			return declarationFile{}, err
		}
		if names[file.Backups[i].Name] {
			return declarationFile{}, errors.New("the declaration names a backup twice")
		}
		names[file.Backups[i].Name] = true
	}
	return file, nil
}

func checkPostgres(declared *DeclaredPostgres) error {
	if err := checkName(declared.Name); err != nil {
		return err
	}
	for _, value := range []string{declared.SocketDir, declared.Host, declared.Database, declared.User} {
		if err := checkNotAFlag(value); err != nil {
			return err
		}
	}
	switch {
	case declared.SocketDir == "" && declared.Host == "":
		return errors.New("the declaration gives a database neither a socket directory nor a host")
	case declared.SocketDir != "" && declared.Host != "":
		return errors.New("the declaration gives a database both a socket directory and a host")
	}
	if declared.SocketDir != "" {
		if err := checkAbsolute(declared.SocketDir); err != nil {
			return err
		}
	}
	if declared.Host != "" && !declaredHostname.MatchString(declared.Host) {
		if _, err := netip.ParseAddr(declared.Host); err != nil {
			return errors.New("the declaration gives a host that is neither a name nor an address")
		}
	}
	if declared.Port == 0 {
		declared.Port = DefaultPostgresPort
	}
	if declared.Port < 1 || declared.Port > 65535 {
		return errors.New("the declaration gives a port outside 1 to 65535")
	}
	if !declaredIdentifier.MatchString(declared.Database) || len(declared.Database) > MaxNameChars {
		return errors.New("the declaration gives a database name this agent does not connect to")
	}
	if !declaredIdentifier.MatchString(declared.User) || len(declared.User) > MaxNameChars {
		return errors.New("the declaration gives a user name this agent does not connect as")
	}
	return nil
}

func checkMySQL(declared *DeclaredMySQL) error {
	if err := checkName(declared.Name); err != nil {
		return err
	}
	for _, value := range []string{declared.Socket, declared.Host, declared.User} {
		if err := checkNotAFlag(value); err != nil {
			return err
		}
	}
	switch {
	case declared.Socket == "" && declared.Host == "":
		return errors.New("the declaration gives a database neither a socket nor a host")
	case declared.Socket != "" && declared.Host != "":
		return errors.New("the declaration gives a database both a socket and a host")
	}
	if declared.Socket != "" {
		if err := checkAbsolute(declared.Socket); err != nil {
			return err
		}
	}
	if declared.Host != "" && !declaredHostname.MatchString(declared.Host) {
		if _, err := netip.ParseAddr(declared.Host); err != nil {
			return errors.New("the declaration gives a host that is neither a name nor an address")
		}
	}
	if declared.Port == 0 {
		declared.Port = DefaultMySQLPort
	}
	if declared.Port < 1 || declared.Port > 65535 {
		return errors.New("the declaration gives a port outside 1 to 65535")
	}
	if !declaredIdentifier.MatchString(declared.User) || len(declared.User) > MaxNameChars {
		return errors.New("the declaration gives a user name this agent does not connect as")
	}
	return nil
}

func checkBackup(declared *DeclaredBackup) error {
	if err := checkName(declared.Name); err != nil {
		return err
	}
	for _, value := range []string{declared.Stanza, declared.ConfigPath, declared.RepositoryFile, declared.PasswordFile, declared.Path, declared.Directory} {
		if err := checkNotAFlag(value); err != nil {
			return err
		}
	}
	// Each tool names the fields that are its own. Anything else set is a
	// document whose tool and contents disagree, which is refused rather
	// than read past: the field may be what its writer thought they were
	// declaring.
	switch declared.Tool {
	case ToolPgBackRest:
		if declared.RepositoryFile != "" || declared.PasswordFile != "" || declared.Path != "" || declared.MaxAgeSeconds != 0 || declared.Directory != "" {
			return errors.New("the declaration gives a backup a field that belongs to another tool")
		}
		if declared.Stanza != "" && !declaredName.MatchString(declared.Stanza) {
			return errors.New("the declaration gives a stanza name this agent does not ask for")
		}
		if declared.ConfigPath != "" {
			return checkAbsolute(declared.ConfigPath)
		}
	case ToolRestic:
		if declared.Stanza != "" || declared.ConfigPath != "" || declared.Path != "" || declared.MaxAgeSeconds != 0 || declared.Directory != "" {
			return errors.New("the declaration gives a backup a field that belongs to another tool")
		}
		if declared.RepositoryFile == "" || declared.PasswordFile == "" {
			return errors.New("the declaration gives a restic backup without both of the files it needs")
		}
		if err := checkAbsolute(declared.RepositoryFile); err != nil {
			return err
		}
		return checkAbsolute(declared.PasswordFile)
	case ToolResultFile:
		if declared.Stanza != "" || declared.ConfigPath != "" || declared.RepositoryFile != "" || declared.PasswordFile != "" || declared.Directory != "" {
			return errors.New("the declaration gives a backup a field that belongs to another tool")
		}
		if declared.Path == "" {
			return errors.New("the declaration gives a result file without a path")
		}
		if declared.MaxAgeSeconds <= 0 {
			declared.MaxAgeSeconds = DefaultResultFileMaxAge
		}
		return checkAbsolute(declared.Path)
	case ToolXtraBackup:
		if declared.Stanza != "" || declared.ConfigPath != "" || declared.RepositoryFile != "" || declared.PasswordFile != "" || declared.Path != "" || declared.MaxAgeSeconds != 0 {
			return errors.New("the declaration gives a backup a field that belongs to another tool")
		}
		if declared.Directory == "" {
			return errors.New("the declaration gives an xtrabackup backup without a directory")
		}
		return checkAbsolute(declared.Directory)
	default:
		return errors.New("the declaration names a backup tool this agent does not read")
	}
	return nil
}

func checkName(name string) error {
	if !declaredName.MatchString(name) || len(name) > MaxNameChars {
		return errors.New("the declaration gives a source name this agent does not report")
	}
	return nil
}

// checkNotAFlag refuses a value that an argument list would read as an
// option. Nothing from the declaration is ever put where a flag could go,
// and this is the second lock on that door.
func checkNotAFlag(value string) error {
	if strings.HasPrefix(value, "-") {
		return errors.New("the declaration gives a value that would read as a command flag")
	}
	return nil
}

func checkAbsolute(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("the declaration gives a path that is not an absolute clean path")
	}
	if len(path) > maxPathChars {
		return errors.New("the declaration gives a path over the length this agent reads")
	}
	return nil
}
