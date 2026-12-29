package protection

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// A real primary and a real standby, in temporary directories.
//
// The toolchain here has initdb, pg_ctl and postgres and nothing else: no
// psql, no pg_basebackup, no pg_receivewal. So the standby is built the
// way the manual's "standby from a file system backup" says it can be --
// stop the primary cleanly, copy its data directory, add standby.signal
// and primary_conninfo, start both -- and SQL is run through pgconn, the
// same driver the reader uses.
//
// Everything talks over a unix socket with listen_addresses empty, so no
// test here opens a TCP port, two clusters can both call themselves 5432
// in their own socket directories, and nothing can reach the PostgreSQL
// this repository's other tests share.

// pgBinDir finds the PostgreSQL binaries. Without them the cluster tests
// skip: they are the only tests in this package that need a database, and
// the rest must still run on a machine that has none.
func pgBinDir(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("KLOUDVIEW_TEST_PG_BINDIR")}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".cache", "kv-tools", "pg", "bin"))
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "initdb")); err == nil {
			return dir
		}
	}
	t.Skip("no PostgreSQL binaries; set KLOUDVIEW_TEST_PG_BINDIR to a directory holding initdb, pg_ctl and postgres")
	return ""
}

type cluster struct {
	t         *testing.T
	bin       string
	socketDir string
	root      string
	primary   string
	standby   string
}

const (
	primaryPort = 5432
	standbyPort = 5433
)

// newCluster starts a primary. extraConf goes into its postgresql.conf, so
// a test that needs archiving or a short timeout asks for it here rather
// than reaching into the files afterwards.
func newCluster(t *testing.T, extraConf string) *cluster {
	t.Helper()
	bin := pgBinDir(t)
	// A unix socket path is capped at 107 bytes by the kernel and this
	// repository's scratch directory is 94 of them, so the socket cannot
	// live beside the data. The data directories do live under t.TempDir().
	socketDir, err := os.MkdirTemp("", "kvdr")
	if err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	c := &cluster{t: t, bin: bin, socketDir: socketDir, root: t.TempDir()}
	c.primary = filepath.Join(c.root, "primary")
	t.Cleanup(func() {
		c.stop(c.standby)
		c.stop(c.primary)
		_ = os.RemoveAll(socketDir)
	})
	c.run("initdb", "-D", c.primary, "-U", "postgres", "--auth=trust", "--no-sync", "-E", "UTF8")
	c.appendConf(c.primary, fmt.Sprintf(`
listen_addresses = ''
unix_socket_directories = '%s'
port = %d
wal_level = replica
max_wal_senders = 5
max_replication_slots = 5
wal_keep_size = 128MB
logging_collector = off
fsync = off
%s
`, socketDir, primaryPort, extraConf))
	c.append(filepath.Join(c.primary, "pg_hba.conf"), "local replication all trust\n")
	c.start(c.primary)
	return c
}

// addStandby makes a standby from a cold copy of the primary, streaming
// through a physical slot so the primary keeps the WAL it needs while the
// copy is being taken.
func (c *cluster) addStandby(applicationName, conninfoExtra string) {
	c.t.Helper()
	c.exec(c.primaryURL("postgres"), "SELECT pg_create_physical_replication_slot('dr_01')")
	c.stop(c.primary)
	c.standby = filepath.Join(c.root, "standby")
	c.run("cp", "-a", c.primary, c.standby)
	_ = os.Remove(filepath.Join(c.standby, "postmaster.pid"))
	c.write(filepath.Join(c.standby, "standby.signal"), "")
	c.appendConf(c.standby, fmt.Sprintf(`
port = %d
primary_conninfo = 'host=%s port=%d user=postgres application_name=%s %s'
primary_slot_name = 'dr_01'
hot_standby = on
archive_mode = off
`, standbyPort, c.socketDir, primaryPort, applicationName, conninfoExtra))
	c.start(c.primary)
	c.start(c.standby)
	c.waitStreaming()
}

// waitStreaming blocks until the primary sees the standby, so a test never
// measures the moment before replication started.
func (c *cluster) waitStreaming() {
	c.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rows := c.query(c.primaryURL("postgres"), "SELECT state FROM pg_stat_replication")
		if len(rows) == 1 && rows[0].textAt(0) == "streaming" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.t.Fatalf("the standby never started streaming; standby log:\n%s", c.log(c.standby))
}

// waitReplayed blocks until the standby has applied everything the primary
// has written, so "caught up" is a state the test arranged and not one it
// hoped for.
func (c *cluster) waitReplayed() {
	c.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rows := c.query(c.standbyURL("postgres"), "SELECT pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn())::text")
		if len(rows) == 1 && rows[0].textAt(0) == "0" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.t.Fatal("the standby never caught up")
}

func (c *cluster) primaryURL(user string) string { return c.url(user, primaryPort) }

func (c *cluster) standbyURL(user string) string { return c.url(user, standbyPort) }

func (c *cluster) url(user string, port int) string {
	return fmt.Sprintf("postgres://%s@/postgres?host=%s&port=%d", user, c.socketDir, port)
}

func (c *cluster) declaredPrimary(name, user string) DeclaredPostgres {
	return DeclaredPostgres{Name: name, SocketDir: c.socketDir, Port: primaryPort, Database: "postgres", User: user}
}

func (c *cluster) declaredStandby(name, user string) DeclaredPostgres {
	return DeclaredPostgres{Name: name, SocketDir: c.socketDir, Port: standbyPort, Database: "postgres", User: user}
}

func (c *cluster) exec(url string, statements ...string) {
	c.t.Helper()
	ctx := context.Background()
	conn, err := pgconn.Connect(ctx, url)
	if err != nil {
		c.t.Fatalf("connect %s: %v", url, err)
	}
	defer conn.Close(ctx)
	for _, sql := range statements {
		if result := conn.ExecParams(ctx, sql, nil, nil, nil, nil).Read(); result.Err != nil {
			c.t.Fatalf("exec %q: %v", sql, result.Err)
		}
	}
}

func (c *cluster) query(url, sql string) []row {
	c.t.Helper()
	ctx := context.Background()
	conn, err := pgconn.Connect(ctx, url)
	if err != nil {
		c.t.Fatalf("connect %s: %v", url, err)
	}
	defer conn.Close(ctx)
	rows, err := queryRows(ctx, conn, sql)
	if err != nil {
		c.t.Fatalf("query %q: %v", sql, err)
	}
	return rows
}

func (c *cluster) start(dir string) {
	c.t.Helper()
	if dir == "" {
		return
	}
	logPath := dir + ".log"
	if out, err := exec.Command(filepath.Join(c.bin, "pg_ctl"), "-D", dir, "-l", logPath, "-w", "start").CombinedOutput(); err != nil {
		c.t.Fatalf("start %s: %v\n%s\n%s", dir, err, out, c.log(dir))
	}
}

func (c *cluster) stop(dir string) {
	if dir == "" {
		return
	}
	_ = exec.Command(filepath.Join(c.bin, "pg_ctl"), "-D", dir, "-m", "fast", "-w", "stop").Run()
}

func (c *cluster) restart(dir string) {
	c.t.Helper()
	c.stop(dir)
	c.start(dir)
}

func (c *cluster) log(dir string) string {
	if dir == "" {
		return ""
	}
	raw, err := os.ReadFile(dir + ".log")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.Join(lines, "\n")
}

func (c *cluster) run(name string, args ...string) {
	c.t.Helper()
	path := name
	if _, err := os.Stat(filepath.Join(c.bin, name)); err == nil {
		path = filepath.Join(c.bin, name)
	}
	if out, err := exec.Command(path, args...).CombinedOutput(); err != nil {
		c.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func (c *cluster) appendConf(dir, text string) {
	c.t.Helper()
	c.append(filepath.Join(dir, "postgresql.conf"), text)
}

func (c *cluster) append(path, text string) {
	c.t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		c.t.Fatalf("open %s: %v", path, err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		c.t.Fatalf("write %s: %v", path, err)
	}
}

func (c *cluster) write(path, text string) {
	c.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		c.t.Fatalf("write %s: %v", path, err)
	}
}

// grantMonitor creates the least-privilege role the documentation tells a
// DBA to create, and a second role with nothing but LOGIN to prove what
// happens without it.
func (c *cluster) grantMonitor() {
	c.t.Helper()
	c.exec(c.primaryURL("postgres"),
		"CREATE ROLE kloudview_monitor LOGIN",
		"GRANT pg_monitor TO kloudview_monitor",
		"CREATE ROLE kloudview_plain LOGIN",
	)
}
