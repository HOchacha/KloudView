package actuator

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Every option of a restore that could reach outside the drill, and what this
// product does about each one.
//
// The declaration names the tool's own configuration file, and on a real host
// that file is usually production's: it is the one that knows the repository,
// the retention and the stanza. A restore reads it, and an option in it applies
// unless the command line overrides it. So an option that can write outside the
// target directory, delete something, start a program or change what recovery
// does is either set here, on the command line, where it beats the file -- or a
// configuration that sets it refuses the drill, with a line saying which option
// and why.
//
// The list below is the whole of `pgbackrest help restore` for 2.60.2, read
// option by option, not a selection of the ones that came to mind. Options that
// cannot do any of those four things -- buffer sizes, timeouts, keep-alives,
// cipher passphrases, the repository's own location -- are not here, and the
// table in docs/actuator.md says so for each group rather than leaving the
// absence to be read as an oversight.
//
// The same thinking applied to restic gives a shorter answer and a different
// one: restic reads no configuration file at all. Its configuration is the
// environment, so the environment is what is nailed down -- see drillToolEnv.

// drillOptionHandling is how one option is kept from reaching outside.
type drillOptionHandling string

const (
	// drillOptionSet is written on the command line, which beats the
	// configuration file, the include directory and the environment.
	drillOptionSet drillOptionHandling = "set"
	// drillOptionRefused is one the command line cannot safely override,
	// because it names one tablespace, one link or one recovery setting out of
	// many and the file's entry would survive beside ours. A configuration
	// that sets it refuses the drill instead.
	drillOptionRefused drillOptionHandling = "refused"
	// drillOptionRemote names something on the repository host rather than on
	// this one. It is listed so the table is complete and is neither set nor
	// refused, because nothing it does happens here.
	drillOptionRemote drillOptionHandling = "remote"
)

// drillOption is one option of the restore, what it could do, and how it is
// handled. Value is filled in for the ones that are set.
type drillOption struct {
	Name     string
	Does     string
	Handling drillOptionHandling
	Value    string
}

// drillPgBackRestOptions is the table, for one drill and one backup label. The
// label is what --set is pinned to: the record names the copy the restore was
// of, and a configuration that named a different backup set would make that
// name a lie.
func drillPgBackRestOptions(drill DeclaredDrill, binary, label string) []drillOption {
	config := drill.ConfigPath
	if config == "" {
		// Nothing declared, so the tool's own default, /etc/pgbackrest/pgbackrest.conf,
		// would be read. A drill reads the file the declaration names and no
		// other, so with none named it reads nothing.
		config = os.DevNull
	}
	options := []drillOption{
		{"config", "names the configuration file every other option comes out of", drillOptionSet, config},
		{"config-path", "is the base path the tool derives its configuration paths from", drillOptionSet, drill.Directory},
		{"config-include-path", "is a directory of further configuration files, read after the main one; the default is /etc/pgbackrest/conf.d", drillOptionSet, drill.ConfigIncludeDir()},
		{"stanza", "names which cluster in the repository is restored", drillOptionSet, drill.Stanza},
		{"pg1-path", "is where the data directory is written", drillOptionSet, drill.DataDir()},
		{"tablespace-map-all", "is where every tablespace is written; without it each goes back to the path it had in production", drillOptionSet, drill.TablespaceDir()},
		{"link-all", "restores the data directory's symbolic links as links to the paths they had in production, the write-ahead log directory and the configuration files among them", drillOptionSet, "n"},
		{"delta", "overwrites and removes whatever is already at a path it restores to, which is how a restore aimed at production replaces it", drillOptionSet, "n"},
		{"force", "restores over a directory that already holds a cluster instead of refusing", drillOptionSet, "n"},
		{"type", "decides what recovery is written: standby makes the restored cluster a standby, preserve leaves production's own recovery settings in place", drillOptionSet, "default"},
		{"archive-mode", "leaves the restored cluster archiving into the live repository; the tool's own default is preserve", drillOptionSet, "off"},
		{"set", "chooses which backup is restored, and so which copy the record is about", drillOptionSet, label},
		{"cmd", "is the program written into the restored cluster's restore_command, which that cluster then runs for every segment of write-ahead log it fetches", drillOptionSet, binary},
		{"lock-path", "is where the tool writes its lock files; the default is /tmp/pgbackrest", drillOptionSet, drill.LockDir()},
		{"log-path", "is where the tool writes its log, which names the files it restored", drillOptionSet, drill.LogDir()},
		{"allow-root", "lets the restore run as root; the tool's own default allows it", drillOptionSet, "n"},
		{"log-level-console", "is what the tool says on its console, which is what a failed drill's reason is made of", drillOptionSet, "detail"},
		{"log-level-file", "is what the tool writes to its log", drillOptionSet, "detail"},

		{"tablespace-map", "sends one named tablespace to a path of its own, and takes precedence over tablespace-map-all", drillOptionRefused, ""},
		{"link-map", "sends one named link to a path of its own", drillOptionRefused, ""},
		{"recovery-option", "writes any setting at all into the restored cluster's postgresql.auto.conf, restore_command and archive_cleanup_command included, each of which is a program that cluster runs", drillOptionRefused, ""},
		{"target", "names where recovery stops", drillOptionRefused, ""},
		{"target-action", "decides what the restored cluster does when recovery reaches its target, promote included", drillOptionRefused, ""},
		{"target-exclusive", "moves where recovery stops", drillOptionRefused, ""},
		{"target-timeline", "sends recovery down another timeline", drillOptionRefused, ""},
		{"db-include", "restores only some of the databases, so a drill could pass on a copy that is missing the one that matters", drillOptionRefused, ""},
		{"db-exclude", "restores all but some of the databases, with the same consequence", drillOptionRefused, ""},
		{"cmd-ssh", "names the program run to reach a repository on another host", drillOptionRefused, ""},
		{"repo-s3-process-cmd", "names a program run on this host to obtain the repository's credentials", drillOptionRefused, ""},
		{"pg-version-force", "restores the copy as a different major version from the one it was taken from", drillOptionRefused, ""},

		{"repo-host-cmd", "names the pgBackRest binary on the repository host", drillOptionRemote, ""},
		{"repo-host-config", "names the configuration file on the repository host", drillOptionRemote, ""},
		{"repo-host-config-path", "names the configuration path on the repository host", drillOptionRemote, ""},
		{"repo-host-config-include-path", "names the configuration include path on the repository host", drillOptionRemote, ""},
	}
	return options
}

// drillRestoreArguments is the command line, built from the table so that an
// option named there is on it. The order is the table's, so two runs of the
// same drill produce the same argv.
func drillRestoreArguments(drill DeclaredDrill, binary, label string) []string {
	args := make([]string, 0, 24)
	for _, option := range drillPgBackRestOptions(drill, binary, label) {
		if option.Handling != drillOptionSet {
			continue
		}
		args = append(args, "--"+option.Name+"="+option.Value)
	}
	return args
}

// drillReadArguments is the shorter command line the read before a restore
// carries: what the repository holds. It writes nothing into the data
// directory, so the options about where a restore goes are left off, and so is
// cmd -- pgBackRest takes a narrower set of options for `info` than for
// `restore` and answers `option 'cmd' not valid for command 'info'` with exit
// 31 for one it does not. The ones that remain are the configuration it reads,
// the stanza, and where its lock and its log go.
func drillReadArguments(drill DeclaredDrill, binary string) []string {
	wanted := []string{"config", "config-path", "config-include-path", "stanza", "lock-path", "log-path",
		"allow-root", "log-level-console", "log-level-file"}
	args := make([]string, 0, len(wanted))
	for _, option := range drillPgBackRestOptions(drill, binary, "") {
		if option.Handling != drillOptionSet || !slices.Contains(wanted, option.Name) {
			continue
		}
		args = append(args, "--"+option.Name+"="+option.Value)
	}
	return args
}

// refuseDrillConfiguration is why this host will not restore with the
// configuration the declaration names, or "" when it would.
//
// It reads the declared file and every file in the include directory the tool
// would read beside it, and refuses an option the command line cannot safely
// override. It also refuses a configuration file somebody other than its owner
// can write: a file a second account can edit is a file that can aim a restore,
// and the drill directory, the binaries and the declaration are all held to the
// same rule already.
func refuseDrillConfiguration(drill DeclaredDrill) string {
	if drill.Tool != DrillToolPgBackRest || drill.ConfigPath == "" {
		return ""
	}
	refused := map[string]string{}
	for _, option := range drillPgBackRestOptions(drill, "", "") {
		if option.Handling == drillOptionRefused {
			refused[option.Name] = option.Does
		}
	}
	files := []string{drill.ConfigPath}
	// The include directory the declared file sits in, which is what the tool
	// reads when it is given a --config-path of its own. The drill names its
	// own empty one on the command line, so this is read to say what would have
	// been read without that, not because the drill reads it.
	if entries, err := os.ReadDir(filepath.Join(filepath.Dir(drill.ConfigPath), "conf.d")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".conf") {
				files = append(files, filepath.Join(filepath.Dir(drill.ConfigPath), "conf.d", entry.Name()))
			}
		}
	}
	var found []string
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			if path == drill.ConfigPath {
				return fmt.Sprintf("%s could not be read, so nothing says what the restore would be configured with: %v", path, err)
			}
			continue
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Sprintf("%s is mode 0%03o, writable by someone other than its owner; a configuration a second account can edit is one that can aim this restore", path, info.Mode().Perm())
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return fmt.Sprintf("%s could not be read, so nothing says what the restore would be configured with: %v", path, err)
		}
		for _, setting := range configOptionsSet(string(body)) {
			does, isRefused := refused[setting.name]
			if !isRefused {
				continue
			}
			found = append(found, fmt.Sprintf("%s sets %s at line %d, which %s", path, setting.name, setting.line, does))
		}
	}
	if len(found) == 0 {
		return ""
	}
	sort.Strings(found)
	if len(found) > maxDrillLinkReport {
		found = found[:maxDrillLinkReport]
	}
	return strings.Join(found, "; ") +
		". Give this drill a configuration file of its own that names the repository and nothing else, and declare that one as configPath"
}

// configSetting is one option a configuration file sets, and where.
type configSetting struct {
	name string
	line int
}

// configOptionsSet is every option one pgBackRest configuration file sets,
// with the index taken off an indexed name so pg1-path reads as pg-path and
// repo2-host-cmd as repo-host-cmd. Sections are not distinguished: an option
// under [global], under [global:restore] or under a stanza's own heading all
// reach a restore, and which heading it is under changes only which commands it
// reaches.
func configOptionsSet(body string) []configSetting {
	var settings []configSetting
	for number, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "[") {
			continue
		}
		key, _, found := strings.Cut(trimmed, "=")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		settings = append(settings, configSetting{name: configOptionIndex.ReplaceAllString(key, "$1-"), line: number + 1})
	}
	return settings
}

// configOptionIndex is the index pgBackRest allows on its pg and repo options.
var configOptionIndex = regexp.MustCompile(`^(pg|repo)[0-9]+-`)

// drillToolEnv is the whole environment every program a drill runs is given,
// and the reason it is given as a whole rather than added to.
//
// Both tools read options out of the environment. pgBackRest reads
// PGBACKREST_<OPTION> for every option it has, so PGBACKREST_DELTA=y in the
// environment is delta=y. restic reads no configuration file at all -- its
// options come from the environment and from nowhere else -- and one of them,
// RESTIC_PASSWORD_COMMAND, is a program restic runs.
//
// A transient unit does not inherit the environment of the process that asked
// for it: measured on systemd 255, PGBACKREST_DELTA set in the actuator's own
// environment does not reach a `systemd-run --pipe` service. What it does
// inherit is the service manager's environment, which a host sets with
// DefaultEnvironment= in system.conf or with `systemctl set-environment`, and
// nothing in a unit's properties clears that. So every program is run through
// env(1) with -i, which starts from nothing, and these are the four variables
// it is then given:
//
//	LC_ALL, LANG  so the tool's own words are the ones every message here reads
//	PATH          two root-owned directories, read-only inside the unit, so a
//	              repository reached over ssh can still find it
//
// A variable a drill needs beyond these -- a library path, on a host whose
// tools are not installed from a package -- is added by the caller through the
// runner's own env field, which is also how the live tests reach a fixture's
// libraries.
var drillToolEnv = []string{"LC_ALL=C", "LANG=C", "PATH=/usr/bin:/bin"}

// envCandidates are the places env(1) lives on the supported distributions. A
// drill that cannot find it is refused rather than run with an environment
// nothing here chose.
var envCandidates = []string{"/usr/bin/env", "/bin/env"}
