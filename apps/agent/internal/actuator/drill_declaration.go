package actuator

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// What a restore drill is allowed to do to a host.
//
// A drill restores one declared backup into one declared directory, starts
// what it restored, asks it a few declared questions, measures how long each
// of those took, and then removes all of it. It is the one action in this
// product that writes a large amount of customer data to a host, so almost
// everything about it is nailed down in this file rather than decided at the
// moment it runs.
//
// The declaration names the backup, the directory, the account, how much of
// the disk the restore may use, how long it may take, and what the host may
// give it. A request names a declared entry and the system identifier it
// expects, exactly as a promote does, and carries no path, no command and no
// option of its own.

// The tools a drill restores with. Each is a tool this product already reads
// evidence from, so a site that declared a drill has already declared the
// repository the drill restores from.
const (
	DrillToolPgBackRest = "pgbackrest"
	DrillToolRestic     = "restic"
)

// DrillTools is every tool a drill may name, in a stable order.
func DrillTools() []string { return []string{DrillToolPgBackRest, DrillToolRestic} }

// MaxDrillChecks bounds the questions one drill asks of what it restored. A
// drill asks a handful of questions about the data; a site that wants a
// hundred is writing an application, not a drill.
const MaxDrillChecks = 16

// MaxDrillPaths bounds both the paths a file restore takes out of a snapshot
// and the sample it compares afterwards.
const MaxDrillPaths = 32

// MaxUnixSocketPath is the longest a Unix socket path may be. The kernel's
// sockaddr_un holds 108 bytes including the terminator, so 107 is what a path
// may be. Measured on this product's own build host, PostgreSQL 17.2: a
// deeper directory answers "Unix-domain socket path ... is too long (maximum
// 107 bytes)" and then "could not create any Unix-domain sockets", and the
// cluster does not start. A drill directory deep enough to cross that line
// restores a database it then cannot start, which reads as a failed restore
// and is nothing of the kind, so the declaration is refused instead.
const MaxUnixSocketPath = 107

// drillSocketName is the longest socket file PostgreSQL will put in the
// drill's socket directory: .s.PGSQL.<port>, with the port at five digits.
const drillSocketName = "/sock/.s.PGSQL.65535"

// DeclaredDrillLimits is what the host gives one drill. Every drill declares
// all three, because a restore of a real database beside a live one is the
// place where "it will probably be fine" costs a site its production.
type DeclaredDrillLimits struct {
	// CPUPercent is CPUQuota, as a percentage of one core.
	CPUPercent int `json:"cpuPercent"`
	// IOWeight is IOWeight, 1 to 10000, against the default of 100. A drill
	// declares something under 100 so production's reads win.
	IOWeight int `json:"ioWeight"`
	// MemoryMaxBytes is MemoryMax, the hard ceiling. A restore that crosses it
	// is killed by the kernel, which is a failed drill and not a host that ran
	// out of memory under production.
	MemoryMaxBytes int64 `json:"memoryMaxBytes"`
}

// DeclaredDrillCheck is one question asked of what was restored, written as
// typed fields. There is no SQL in this document and none in a request: the
// statements are constants in this binary and a check names a schema, a table
// and a column that are quoted as identifiers.
type DeclaredDrillCheck struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	// NotEmpty asks that the table holds at least one row. A table that exists
	// and is empty is what a restore of the schema and none of the data looks
	// like.
	NotEmpty bool `json:"notEmpty"`
	// NewestColumn and NewestWithinSeconds ask that the newest value in a
	// timestamp column is no older than a window. This is what separates a
	// restore of last year's copy from a restore of last night's.
	NewestColumn        string `json:"newestColumn"`
	NewestWithinSeconds int    `json:"newestWithinSeconds"`
}

// Asks reports whether this check asks anything at all. A check that asks
// nothing is refused: an entry that proves nothing in a list of proofs is
// worse than no entry, because somebody counted it.
func (c DeclaredDrillCheck) Asks() bool {
	return c.NotEmpty || c.NewestColumn != ""
}

// Qualified is the table as a statement names it.
func (c DeclaredDrillCheck) Qualified() string { return c.Schema + "." + c.Table }

// DeclaredDrill is one restore drill.
//
// Directory is the whole of the isolation. It is where the restore is written,
// where the restored cluster keeps its socket, and what is removed afterwards;
// it comes from this file and from nowhere else, so neither the server nor the
// agent can aim a restore at a path of its own choosing. SystemIdentifier is
// what a promote's is: the cluster this drill believes it is a copy of, so a
// restore that comes up as a different database is reported as one rather than
// counted as a pass.
type DeclaredDrill struct {
	Name      string `json:"name"`
	Tool      string `json:"tool"`
	Directory string `json:"directory"`
	Account   string `json:"account"`

	// MaxBytes is how much of the drill directory's filesystem the restore may
	// take, checked against the free space before anything is written and
	// against the copy's own size.
	MaxBytes int64 `json:"maxBytes"`
	// MaxSeconds is how long the whole drill may take, after which it is
	// stopped and cleaned up.
	MaxSeconds int `json:"maxSeconds"`

	Limits *DeclaredDrillLimits `json:"limits"`

	// pgBackRest. Stanza names the repository's stanza, ConfigPath its
	// configuration file. BinDir is where the PostgreSQL binaries that match
	// this backup are: a host may hold several major versions and a backup
	// restores under one of them, so there is no fixed path this could be.
	// Port is what the restored cluster is told to listen on, which is a Unix
	// socket in the drill directory and never a network address.
	//
	// Role is the role the drill connects to the restored cluster as. It needs
	// to read the declared tables, so on most clusters it is the one the
	// backup's own cluster was bootstrapped with. Nothing is stored and
	// nothing is sent: the drill writes the restored cluster its own
	// pg_hba.conf, holding one line that trusts this role over the private
	// socket in the drill directory and nothing else, which is narrower than
	// the file the restore brought with it.
	Stanza           string `json:"stanza"`
	ConfigPath       string `json:"configPath"`
	BinDir           string `json:"binDir"`
	Port             int    `json:"port"`
	Database         string `json:"database"`
	Role             string `json:"role"`
	SystemIdentifier string `json:"systemIdentifier"`

	// restic. The agent never reads either file; it passes the paths to
	// restic, which reads them as the drill account. Paths narrows what comes
	// out of the snapshot, empty being all of it. Sample is what is compared
	// against the repository's own verification afterwards.
	RepositoryFile string   `json:"repositoryFile"`
	PasswordFile   string   `json:"passwordFile"`
	Paths          []string `json:"paths"`
	Sample         []string `json:"sample"`

	Checks []DeclaredDrillCheck `json:"checks"`
}

// SocketDir is where the restored cluster listens, which is inside the drill
// directory and is removed with it.
func (d DeclaredDrill) SocketDir() string { return filepath.Join(d.Directory, "sock") }

// DataDir is where the restore is written.
func (d DeclaredDrill) DataDir() string { return filepath.Join(d.Directory, "data") }

// LogDir is where the restored cluster's own log goes. It stays inside the
// drill directory and is removed with it, because a restored cluster logs
// statements about customer data.
func (d DeclaredDrill) LogDir() string { return filepath.Join(d.Directory, "log") }

// TablespaceDir is where every tablespace the copy carries is restored, one
// directory per tablespace, named by the tool. A backup records the path each
// tablespace had in production and the tool puts it back there unless it is
// told otherwise, so this is the telling: it is inside the drill directory and
// is removed with it.
func (d DeclaredDrill) TablespaceDir() string { return filepath.Join(d.Directory, "tblspc") }

// LockDir is where the restore tool keeps its own lock files. pgBackRest's own
// default is /tmp/pgbackrest, which a drill does not write to.
func (d DeclaredDrill) LockDir() string { return filepath.Join(d.Directory, "lock") }

// ConfigIncludeDir is the directory the restore tool is told to read extra
// configuration from. It is created empty and stays empty: the point of naming
// it is that the tool's own default, /etc/pgbackrest/conf.d, is not read, so no
// file an operator forgot about can put an option back.
func (d DeclaredDrill) ConfigIncludeDir() string { return filepath.Join(d.Directory, "conf.d") }

// DrillDirectories is every directory a drill makes inside its own, in the
// order it makes them. One list, so a directory added here is created,
// permissioned and removed without a second place to remember.
func (d DeclaredDrill) DrillDirectories() []string {
	return []string{d.DataDir(), d.SocketDir(), d.LogDir(), d.TablespaceDir(), d.LockDir(), d.ConfigIncludeDir()}
}

// PostgresBinary is the server this drill starts what it restored with. It
// comes from the declaration's binDir because a backup restores under the
// major version it was taken from and a host may hold several, so there is no
// fixed path this could be.
func (d DeclaredDrill) PostgresBinary() string { return filepath.Join(d.BinDir, "postgres") }

// Restores reports whether this drill restores a database, which is what
// decides whether there is a cluster to start and checks to ask.
func (d DeclaredDrill) Restores() bool { return d.Tool == DrillToolPgBackRest }

// Drill is the declared drill by that name, or the refusal that says it is not
// declared.
func (d Declared) Drill(name string) (DeclaredDrill, error) {
	for _, drill := range d.Drills {
		if drill.Name == name {
			return drill, nil
		}
	}
	return DeclaredDrill{}, d.notDeclared("the restore drill " + name)
}

// A column or a table as this build will quote it. Quoting makes a reserved
// word usable and makes nothing else safe, so the shape is checked as well:
// this is the second lock on that door rather than the first.
var sqlIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func checkDrills(drills []DeclaredDrill, clusters []DeclaredCluster) error {
	if len(drills) > MaxDeclarationEntries {
		return fmt.Errorf("the declaration names %d drills, more than the %d this build reads", len(drills), MaxDeclarationEntries)
	}
	seen := map[string]bool{}
	directories := map[string]string{}
	for i := range drills {
		drill := &drills[i]
		if !declaredName.MatchString(drill.Name) {
			return fmt.Errorf("%q is not a drill name (lower case, digits, - and _)", clip(drill.Name))
		}
		if seen[drill.Name] {
			return fmt.Errorf("the drill %s is declared twice", drill.Name)
		}
		seen[drill.Name] = true
		if err := checkDrillDirectory(*drill, directories, clusters); err != nil {
			return err
		}
		directories[drill.Directory] = drill.Name
		if err := checkDrillAccountAndLimits(*drill); err != nil {
			return err
		}
		switch drill.Tool {
		case DrillToolPgBackRest:
			if err := checkPgBackRestDrill(drill); err != nil {
				return err
			}
		case DrillToolRestic:
			if err := checkResticDrill(*drill); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the drill %s names %q, which is not a tool this build restores with (it restores with %v)",
				drill.Name, clip(drill.Tool), DrillTools())
		}
	}
	return nil
}

// checkDrillDirectory is the isolation rule. Everything this product promises
// about a drill rests on the directory being dedicated to it, so the shallow
// mistakes are refused here and the rest -- that it is empty, root-owned and
// on a filesystem production does not use -- is checked against the host
// itself when the drill is asked for.
func checkDrillDirectory(drill DeclaredDrill, taken map[string]string, clusters []DeclaredCluster) error {
	if drill.Directory == "" {
		return fmt.Errorf("the drill %s names no directory to restore into", drill.Name)
	}
	if !filepath.IsAbs(drill.Directory) {
		return fmt.Errorf("the drill %s names a directory that is not an absolute path", drill.Name)
	}
	if filepath.Clean(drill.Directory) != drill.Directory {
		return fmt.Errorf("the drill %s names %q, which is not written out in full; write the path this restore goes to with no . or .. in it",
			drill.Name, clip(drill.Directory))
	}
	// Two segments at least, so a slip of the keyboard cannot name / or /var.
	// A drill removes everything under its directory, and the shallower the
	// path the more that is.
	if strings.Count(drill.Directory, "/") < 2 {
		return fmt.Errorf("the drill %s names %q, which is too near the root; a drill removes everything under its directory, so name one two levels down or deeper",
			drill.Name, clip(drill.Directory))
	}
	if socket := drill.SocketDir() + drillSocketName[len("/sock"):]; len(socket) > MaxUnixSocketPath {
		return fmt.Errorf("the drill %s names a directory %d bytes deep, and the socket the restored cluster would listen on, %s, is over the %d bytes a Unix socket path may be; name a shorter directory",
			drill.Name, len(drill.Directory), clip(socket), MaxUnixSocketPath)
	}
	for directory, other := range taken {
		if directory == drill.Directory {
			return fmt.Errorf("the drills %s and %s name the same directory, and two drills in one directory would each remove the other's restore", other, drill.Name)
		}
		if within(drill.Directory, directory) || within(directory, drill.Directory) {
			return fmt.Errorf("the drill %s names a directory inside the drill %s's, and a drill removes everything under its own", drill.Name, other)
		}
	}
	for _, cluster := range clusters {
		if cluster.SocketDir == "" {
			continue
		}
		if cluster.SocketDir == drill.Directory || within(drill.Directory, cluster.SocketDir) || within(cluster.SocketDir, drill.Directory) {
			return fmt.Errorf("the drill %s names a directory this same file gives the cluster %s as its socket directory; a drill restores into a directory nothing live uses",
				drill.Name, cluster.Cluster)
		}
	}
	return nil
}

// within reports whether path is inside parent.
func within(path, parent string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(parent, "/")+"/")
}

func checkDrillAccountAndLimits(drill DeclaredDrill) error {
	if drill.Account == "" {
		return fmt.Errorf("the drill %s names no account to restore as; a restore of customer data does not run as root", drill.Name)
	}
	if drill.Account == "root" {
		return fmt.Errorf("the drill %s names root as the account to restore as; a restore of customer data runs unprivileged", drill.Name)
	}
	if !accountName.MatchString(drill.Account) {
		return fmt.Errorf("the drill %s names %q, which is not an account name", drill.Name, clip(drill.Account))
	}
	if drill.MaxBytes <= 0 {
		return fmt.Errorf("the drill %s does not say how large a restore it allows; write maxBytes, which is checked against the free space before anything is written", drill.Name)
	}
	if drill.MaxSeconds <= 0 {
		return fmt.Errorf("the drill %s does not say how long a restore it allows; write maxSeconds, after which the drill is stopped and cleaned up", drill.Name)
	}
	if drill.MaxSeconds > MaxDrillSeconds {
		return fmt.Errorf("the drill %s allows %d seconds, more than the %d this build runs one for", drill.Name, drill.MaxSeconds, MaxDrillSeconds)
	}
	limits := drill.Limits
	if limits == nil {
		return fmt.Errorf("the drill %s does not say what it may take from this host; write limits with cpuPercent, ioWeight and memoryMaxBytes, so a restore beside production cannot starve it", drill.Name)
	}
	if limits.CPUPercent < 1 || limits.CPUPercent > 10000 {
		return fmt.Errorf("the drill %s names cpuPercent %d, which is not a share of a core between 1 and 10000", drill.Name, limits.CPUPercent)
	}
	if limits.IOWeight < 1 || limits.IOWeight > 10000 {
		return fmt.Errorf("the drill %s names ioWeight %d, which is outside the 1 to 10000 the kernel reads", drill.Name, limits.IOWeight)
	}
	if limits.MemoryMaxBytes < 1 {
		return fmt.Errorf("the drill %s names memoryMaxBytes %d, which is not a ceiling", drill.Name, limits.MemoryMaxBytes)
	}
	return nil
}

func checkPgBackRestDrill(drill *DeclaredDrill) error {
	if field := firstNonEmpty(map[string]string{
		"repositoryFile": drill.RepositoryFile, "passwordFile": drill.PasswordFile,
	}); field != "" {
		return fmt.Errorf("the drill %s is a pgbackrest drill and names %s, which belongs to restic", drill.Name, field)
	}
	if len(drill.Paths) > 0 {
		return fmt.Errorf("the drill %s is a pgbackrest drill and names paths, which belongs to restic", drill.Name)
	}
	if len(drill.Sample) > 0 {
		return fmt.Errorf("the drill %s is a pgbackrest drill and names a sample, which belongs to restic", drill.Name)
	}
	if drill.Stanza == "" {
		return fmt.Errorf("the drill %s names no stanza, so nothing says which repository it restores", drill.Name)
	}
	if !declaredName.MatchString(drill.Stanza) {
		return fmt.Errorf("the drill %s names %q, which is not a stanza name", drill.Name, clip(drill.Stanza))
	}
	if drill.ConfigPath != "" && !filepath.IsAbs(drill.ConfigPath) {
		return fmt.Errorf("the drill %s names a configuration file that is not an absolute path", drill.Name)
	}
	if drill.BinDir == "" {
		return fmt.Errorf("the drill %s names no binDir, so nothing says which PostgreSQL binaries would start what it restores; a host may hold several major versions and a backup restores under one of them", drill.Name)
	}
	if !filepath.IsAbs(drill.BinDir) || filepath.Clean(drill.BinDir) != drill.BinDir {
		return fmt.Errorf("the drill %s names a binDir that is not an absolute path written out in full", drill.Name)
	}
	if drill.Port == 0 {
		drill.Port = DefaultDrillPort
	}
	if drill.Port < 1024 || drill.Port > 65535 {
		return fmt.Errorf("the drill %s names port %d; the restored cluster listens on a Unix socket named after this number and never on a network, and a number under 1024 is one a live service is more likely to hold",
			drill.Name, drill.Port)
	}
	if drill.Database == "" {
		drill.Database = "postgres"
	}
	if !identifier.MatchString(drill.Database) {
		return fmt.Errorf("the drill %s names %q, which is a database this build will not quote", drill.Name, clip(drill.Database))
	}
	if drill.Role == "" {
		return fmt.Errorf("the drill %s names no role to read the restored cluster as, so nothing could ask it whether the data came back", drill.Name)
	}
	if !identifier.MatchString(drill.Role) {
		return fmt.Errorf("the drill %s names %q, which is a role this build will not quote", drill.Name, clip(drill.Role))
	}
	if !systemID.MatchString(drill.SystemIdentifier) {
		return fmt.Errorf("the drill %s has no system identifier; without one a restore that came up as a different database would be counted as a passed drill", drill.Name)
	}
	if len(drill.Checks) > MaxDrillChecks {
		return fmt.Errorf("the drill %s asks %d questions of what it restored, more than the %d this build asks", drill.Name, len(drill.Checks), MaxDrillChecks)
	}
	for i := range drill.Checks {
		check := &drill.Checks[i]
		if check.Schema == "" {
			check.Schema = "public"
		}
		if check.Table == "" {
			return fmt.Errorf("a check of the drill %s names no table", drill.Name)
		}
		if !sqlIdentifier.MatchString(check.Schema) || !sqlIdentifier.MatchString(check.Table) {
			return fmt.Errorf("the drill %s names %q, which is a table name this build will not quote", drill.Name, clip(check.Qualified()))
		}
		if check.NewestColumn != "" && !sqlIdentifier.MatchString(check.NewestColumn) {
			return fmt.Errorf("the drill %s names %q, which is a column name this build will not quote", drill.Name, clip(check.NewestColumn))
		}
		if check.NewestWithinSeconds != 0 && check.NewestColumn == "" {
			return fmt.Errorf("a check of the drill %s asks how recent a row is and names no newestColumn to read it from", drill.Name)
		}
		if check.NewestColumn != "" && check.NewestWithinSeconds <= 0 {
			return fmt.Errorf("a check of the drill %s names newestColumn %s and no window; write newestWithinSeconds, or the reading proves nothing",
				drill.Name, check.NewestColumn)
		}
		if !check.Asks() {
			return fmt.Errorf("a check of the drill %s names %s and asks nothing of it; remove it or say what it has to prove",
				drill.Name, check.Qualified())
		}
	}
	return nil
}

func checkResticDrill(drill DeclaredDrill) error {
	if field := firstNonEmpty(map[string]string{
		"stanza": drill.Stanza, "configPath": drill.ConfigPath, "binDir": drill.BinDir,
		"role": drill.Role, "database": drill.Database, "systemIdentifier": drill.SystemIdentifier,
	}); field != "" {
		return fmt.Errorf("the drill %s is a restic drill and names %s, which belongs to pgbackrest", drill.Name, field)
	}
	if drill.Port != 0 {
		return fmt.Errorf("the drill %s is a restic drill and names a port, which belongs to pgbackrest", drill.Name)
	}
	if len(drill.Checks) > 0 {
		return fmt.Errorf("the drill %s is a restic drill and names checks, which belongs to pgbackrest; a file restore is checked against its sample", drill.Name)
	}
	if drill.RepositoryFile == "" {
		return fmt.Errorf("the drill %s names no repositoryFile, so nothing says which repository it restores", drill.Name)
	}
	for field, path := range map[string]string{"repositoryFile": drill.RepositoryFile, "passwordFile": drill.PasswordFile} {
		if path != "" && !filepath.IsAbs(path) {
			return fmt.Errorf("the drill %s names a %s that is not an absolute path", drill.Name, field)
		}
	}
	if len(drill.Sample) == 0 {
		return fmt.Errorf("the drill %s names no sample, so a restore of nothing at all would pass; name the files whose restored contents are compared against the repository's own verification", drill.Name)
	}
	for field, paths := range map[string][]string{"paths": drill.Paths, "sample": drill.Sample} {
		if len(paths) > MaxDrillPaths {
			return fmt.Errorf("the drill %s names %d entries in %s, more than the %d this build reads", drill.Name, len(paths), field, MaxDrillPaths)
		}
		for _, path := range paths {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path {
				return fmt.Errorf("the drill %s names %q in %s, which is not an absolute path written out in full", drill.Name, clip(path), field)
			}
		}
	}
	for _, sample := range drill.Sample {
		if len(drill.Paths) == 0 {
			continue
		}
		covered := false
		for _, path := range drill.Paths {
			if path == sample || within(sample, path) {
				covered = true
			}
		}
		if !covered {
			return fmt.Errorf("the drill %s compares %q against the repository and does not restore it; a sample outside the restored paths can never be found",
				drill.Name, clip(sample))
		}
	}
	return nil
}

// firstNonEmpty names one field that was filled in and should not have been.
// The map is read in a fixed order so a refusal is the same sentence twice.
func firstNonEmpty(fields map[string]string) string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	// Sorted, so a document with two wrong fields is refused with the same one
	// named every time rather than whichever the map handed back first.
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		if fields[name] != "" {
			return name
		}
	}
	return ""
}
