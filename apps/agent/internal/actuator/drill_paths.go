package actuator

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Where a restore is allowed to put things, and where the databases already
// running on this host keep theirs.
//
// A restore tool is told a target directory, and a target directory is not the
// whole of where it writes. A PostgreSQL backup records the path every
// tablespace had in production and the path of every directory the data
// directory reached by a symbolic link -- the write-ahead log and the
// configuration files, usually -- and pgBackRest restores each one at the path
// it had unless it is told otherwise. On a host that also runs production,
// those paths exist, and a drill that only named a data directory would write
// into them.
//
// Measured on this product's own build host, pgBackRest 2.60.2 restoring a
// PostgreSQL 17.2 backup with --pg1-path and nothing else:
//
//	INFO: remap data directory to '<drill>/data'
//	DETAIL: check '<production>/ts1/PG_17_202406281' exists
//	ERROR: [040]: unable to restore to path '<production>/ts1/PG_17_202406281'
//	       because it contains files
//	       HINT: try using --delta if this is what you intended.
//
// The restore stopped on the one thing that happened to be true -- the
// production tablespace was not empty. With delta=y in the configuration, which
// is what a production configuration carries, it would have written into it.
//
// So a drill maps every tablespace into its own directory, restores links as
// directories rather than as links, and then reads the restored tree back and
// refuses to start a cluster out of it unless every link in it points inside
// the drill directory.

// DrillCheckPaths is the check that says every path the restore wrote, and
// every link in what it wrote, is inside the drill directory.
const DrillCheckPaths = "paths-inside-the-drill"

// maxDrillLinkReport bounds how many escaping links one refusal names. A
// restore that put everything outside is as refused by the first three as by
// the hundredth, and the refusal goes into a record that travels.
const maxDrillLinkReport = 8

// proveDrillPathsInside reads the restored tree back and reports whether every
// symbolic link in it points inside the drill directory. It runs after the
// restore and before anything is started from it, because a link out of
// pg_tblspc is a cluster that writes to production the moment it opens.
//
// It walks the restored data directory and the drill's own tablespace
// directory, and it reads pg_tblspc itself rather than trusting that the walk
// reached it: pg_tblspc is the one directory whose contents are always links,
// and an empty pg_tblspc on a backup that carried tablespaces is a restore that
// put them somewhere this never looked.
func (h *hostOps) proveDrillPathsInside(drill DeclaredDrill, record *DrillRecord) error {
	escaped, counted, err := drillLinksOutside(drill)
	if err != nil {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckPaths, Target: drill.Directory, Passed: false,
			Detail: "what the restore wrote could not be read back, so nothing says where its links point: " + clip(err.Error()),
		})
		return fmt.Errorf("what the restore wrote could not be read back, so nothing says whether it reaches outside %s: %v", drill.Directory, err)
	}
	if len(escaped) > 0 {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckPaths, Target: drill.Directory, Passed: false,
			Detail: "the restore wrote links that point outside the drill directory, and nothing was started from it: " +
				clip(strings.Join(escaped, "; ")),
		})
		return fmt.Errorf("the restore wrote %d link(s) pointing outside %s, so no cluster was started from it: %s",
			len(escaped), drill.Directory, strings.Join(escaped, "; "))
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckPaths, Target: drill.Directory, Passed: true,
		Detail: fmt.Sprintf("every one of the %d links in what the restore wrote, pg_tblspc first of all, resolves inside %s"+
			"; that nothing it restored reaches a path outside the drill by name, not that nothing inside it can be made to write outside once it is running",
			counted, drill.Directory),
	})
	return nil
}

// drillLinksOutside is every symbolic link under the restore that resolves
// outside the drill directory, said as a reader of a record would want it, and
// how many links were read in all.
//
// A relative link is resolved against the directory it is in, which is how
// pg_tblspc/16384 -> ../tblspc/16384 is read as a link that stays inside. The
// target is not required to exist: a link to a path that is not there yet is
// still a link to that path, and the cluster would create it.
func drillLinksOutside(drill DeclaredDrill) ([]string, int, error) {
	roots := []string{drill.DataDir(), drill.TablespaceDir()}
	var escaped []string
	counted := 0
	seen := map[string]bool{}
	note := func(path, target, resolved string) {
		if seen[path] {
			return
		}
		seen[path] = true
		if len(escaped) >= maxDrillLinkReport {
			return
		}
		escaped = append(escaped, fmt.Sprintf("%s points at %s", drillRelative(drill, path), clip(resolved)))
		_ = target
	}
	for _, root := range roots {
		if _, err := os.Lstat(root); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, counted, err
		}
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				// A directory the walk cannot read is not a link that got past
				// it: it is a tree nothing here has seen, which is the same
				// answer as a link pointing out.
				return fmt.Errorf("%s could not be read: %w", drillRelative(drill, path), err)
			}
			if entry.Type()&os.ModeSymlink == 0 {
				return nil
			}
			counted++
			target, readErr := os.Readlink(path)
			if readErr != nil {
				return fmt.Errorf("the link %s could not be read: %w", drillRelative(drill, path), readErr)
			}
			resolved := target
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(filepath.Dir(path), resolved)
			}
			resolved = filepath.Clean(resolved)
			if !withinDrill(resolved, drill.Directory) {
				note(path, target, resolved)
			}
			return nil
		})
		if err != nil {
			return nil, counted, err
		}
	}
	// pg_tblspc, read on its own. Every entry in it is a link to a tablespace,
	// and a drill that mapped them all into its own directory has one link per
	// tablespace pointing there. An entry that is not a link at all is a
	// tablespace restored as a directory full of data, which is inside the
	// drill and is reported rather than refused.
	tablespaces := filepath.Join(drill.DataDir(), "pg_tblspc")
	entries, err := os.ReadDir(tablespaces)
	if err != nil && !os.IsNotExist(err) {
		return nil, counted, fmt.Errorf("pg_tblspc could not be read: %w", err)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if entry.IsDir() {
			continue
		}
		note(filepath.Join(tablespaces, entry.Name()), "", "something other than a link or a directory")
	}
	sort.Strings(escaped)
	return escaped, counted, nil
}

// withinDrill reports whether a resolved path is the drill directory or inside
// it. Both are the answer this wants: a link to the drill directory itself is
// a link that stays in.
func withinDrill(path, directory string) bool {
	return path == filepath.Clean(directory) || within(path, directory)
}

// drillRelative names a path as it sits under the drill directory, so a record
// says pg_tblspc/16384 rather than the whole of a path a reader does not need.
func drillRelative(drill DeclaredDrill, path string) string {
	if relative, err := filepath.Rel(drill.Directory, path); err == nil && !strings.HasPrefix(relative, "..") {
		return relative
	}
	return path
}

// runningDatabase is one database server running on this host now: which
// process it is, and the data directory it is writing to.
//
// How is part of the answer rather than a detail of it. A data directory read
// off a command line and one read off the process's own working directory are
// both facts about where that server writes, and an operator reading a refusal
// should be able to tell which was used.
type runningDatabase struct {
	PID     int
	Program string
	DataDir string
	How     string
}

// runningDatabases are the database servers running on this host and where
// each keeps its data, with the ones whose data directory could not be settled
// listed separately.
//
// The second list is why this exists. The first version read only the command
// line, so a server started with a relative -D gave a relative answer that
// cannot be resolved from another process, and that server was silently left
// out of every comparison: a drill directory on the same filesystem as such a
// cluster was not refused, and this host had two of them while the feature was
// being built. Now a relative path is resolved against the process's own
// working directory, which is where /proc says it is, and a server whose data
// directory still cannot be settled is named -- so a drill beside it is
// refused rather than allowed by an answer nobody took.
func runningDatabases() (found []runningDatabase, unknown []string) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, nil
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		if len(argv) == 0 || argv[0] == "" {
			continue
		}
		program := filepath.Base(argv[0])
		switch program {
		case "postgres", "postmaster", "mysqld", "mariadbd":
		default:
			continue
		}
		data, how := databaseDataDir(pid, argv)
		if data == "" {
			unknown = append(unknown, fmt.Sprintf("%s (pid %d): %s", program, pid, how))
			continue
		}
		found = append(found, runningDatabase{PID: pid, Program: program, DataDir: data, How: how})
	}
	slices.SortFunc(found, func(a, b runningDatabase) int {
		if a.DataDir != b.DataDir {
			return strings.Compare(a.DataDir, b.DataDir)
		}
		return a.PID - b.PID
	})
	sort.Strings(unknown)
	return found, unknown
}

// procRoot is /proc, a variable so a test can lay out a directory of its own
// and drive every branch of the resolution without starting a database.
var procRoot = "/proc"

// databaseDataDir is where one running server keeps its data, and how that was
// found. An empty answer means it could not be settled, and the second value
// then says what was tried.
//
// The readings, in order of how directly each says it:
//
//  1. An absolute data directory on the command line. Nothing is more direct.
//  2. An absolute PGDATA in the process's own environment, which is how a host
//     that sets it in a unit file rather than on the command line says it.
//  3. A relative name on the command line, resolved against the process's own
//     working directory -- but only when what that names proves itself to be a
//     data directory.
//  4. The working directory itself, when that proves itself.
//
// The order of the last two is the whole of why this was wrong before, and it
// is not the order it reads as. A relative `-D p2` looks like a path to
// resolve against the process's working directory, and resolving it there
// gives a directory that does not exist: PostgreSQL's postmaster changes into
// its data directory at startup and stays there, so by the time anything can
// read /proc the working directory *is* the data directory and the relative
// argument has already been spent. Measured on this product's own build host,
// PostgreSQL 17.2 started as `postgres -D p2`: /proc/<pid>/cwd is the p2
// directory itself, and <cwd>/p2 is nothing. So each candidate is required to
// hold what a data directory of that server holds, and a server whose
// directory still cannot be settled is named rather than guessed at.
func databaseDataDir(pid int, argv []string) (string, string) {
	declared := ""
	for i, arg := range argv {
		switch {
		case arg == "-D" && i+1 < len(argv):
			declared = argv[i+1]
		case strings.HasPrefix(arg, "-D") && len(arg) > 2:
			declared = strings.TrimPrefix(arg, "-D")
		case strings.HasPrefix(arg, "--pgdata="):
			declared = strings.TrimPrefix(arg, "--pgdata=")
		case strings.HasPrefix(arg, "--data-directory="):
			declared = strings.TrimPrefix(arg, "--data-directory=")
		case strings.HasPrefix(arg, "--datadir="):
			declared = strings.TrimPrefix(arg, "--datadir=")
		}
		if declared != "" {
			break
		}
	}
	if filepath.IsAbs(declared) {
		return filepath.Clean(declared), "from its command line"
	}
	if value := procEnvironValue(pid, "PGDATA"); filepath.IsAbs(value) {
		return filepath.Clean(value), "from PGDATA in its own environment"
	}
	program := filepath.Base(argv[0])
	cwd, err := os.Readlink(filepath.Join(procRoot, strconv.Itoa(pid), "cwd"))
	if err != nil {
		if declared != "" {
			return "", fmt.Sprintf("it was started with the relative data directory %q and its own working directory could not be read (%v), so nothing here says which directory that is",
				clip(declared), err)
		}
		return "", fmt.Sprintf("its data directory is not on its command line and its own working directory could not be read: %v", err)
	}
	if declared != "" {
		if candidate := filepath.Join(cwd, declared); isDatabaseDataDir(program, candidate) {
			return filepath.Clean(candidate), fmt.Sprintf("from its command line, %q resolved against its working directory", clip(declared))
		}
	}
	if isDatabaseDataDir(program, cwd) {
		return filepath.Clean(cwd), "from its own working directory, which a server of this kind runs in"
	}
	if declared != "" {
		return "", fmt.Sprintf("it was started with the relative data directory %q and neither that resolved against its working directory %s nor the working directory itself holds what a data directory holds",
			clip(declared), clip(cwd))
	}
	return "", "its data directory is neither on its command line nor in PGDATA, and its working directory " +
		clip(cwd) + " does not hold what a data directory holds"
}

// isDatabaseDataDir reports whether a directory holds what that server's data
// directory holds. It is the second half of resolving a relative path: a path
// that could be the answer and a path that is are different things, and a
// drill refused because of the wrong one would be refused for no reason.
func isDatabaseDataDir(program, path string) bool {
	var marks []string
	switch program {
	case "postgres", "postmaster":
		marks = []string{"PG_VERSION"}
	default:
		// MySQL and MariaDB keep the server's own system database and InnoDB's
		// first file at the top of the data directory. Either is enough.
		marks = []string{"mysql", "ibdata1"}
	}
	for _, mark := range marks {
		if _, err := os.Stat(filepath.Join(path, mark)); err == nil {
			return true
		}
	}
	return false
}

// procEnvironValue reads one variable out of a process's own environment. Only
// root can read this, which the actuator is; anything else is read as absent
// rather than as an error, because a variable that could not be read says
// nothing and the reading after this one does.
func procEnvironValue(pid int, name string) string {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	for _, entry := range strings.Split(string(raw), "\x00") {
		if value, found := strings.CutPrefix(entry, name+"="); found {
			return value
		}
	}
	return ""
}

// runningDataDirectories is the data directories alone, which is what the
// clean-up's "is anything still running out of this" question asks.
func runningDataDirectories() []string {
	found, _ := runningDatabases()
	directories := make([]string, 0, len(found))
	for _, database := range found {
		directories = appendUnique(directories, database.DataDir)
	}
	return directories
}
