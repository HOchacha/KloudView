package protection

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A real MySQL and a real MariaDB, source and replica, in temporary
// directories owned by whoever ran the test.
//
// Everything about reading these engines that could be got wrong by reasoning
// about them is settled here instead. The column names of SHOW REPLICA STATUS,
// which Seconds_Behind_Source reads NULL for and which 0, whether a stopped
// receiving thread looks like a caught-up one, what an account without the
// grant is answered -- each is a statement about a real server, and each has a
// case below that starts one.
//
// Nothing here touches a database this host already runs. Each instance has
// its own data directory, its own socket, and a port of its own found free at
// the time, bound to 127.0.0.1 and nowhere else.

// mysqlFlavour is one engine's binaries.
type mysqlFlavour struct {
	// engine is the value Database.Engine should come back as.
	engine string
	base   string
	daemon string
	client string
	// install is the program that makes a data directory, empty where the
	// daemon makes its own.
	install string
}

func (f mysqlFlavour) path(parts ...string) string {
	return filepath.Join(append([]string{f.base}, parts...)...)
}

// mysqlFlavours finds the engines this host has. Like the PostgreSQL cluster
// tests, these skip rather than fail where the binaries are absent: they are
// the only tests in this package that need a database, and the rest must
// still run on a machine with none.
// mysqlServersWanted is the variable that turns the real-server tests on.
//
// They are opt-in rather than on wherever the binaries happen to be, and the
// reason is a measurement: together they take about twenty minutes, and
// `go test` gives a package ten by default. A developer who sets the base
// directories up so they can run these would otherwise find that the
// project's own verify command fails on their machine, with a timeout panic
// naming whichever test the clock happened to stop on -- a failure that is
// about the budget and reads as if it were about the code.
//
// So the full suite stays green everywhere, and proving against real servers
// is one variable and one flag:
//
//	KLOUDVIEW_TEST_MYSQL_SERVERS=1 go test -timeout 30m ./internal/protection/
const mysqlServersWanted = "KLOUDVIEW_TEST_MYSQL_SERVERS"

func mysqlFlavours(t *testing.T) []mysqlFlavour {
	t.Helper()
	if os.Getenv(mysqlServersWanted) == "" {
		t.Skipf("real-server tests are off; set %s=1 and run with -timeout 30m to start real MySQL and MariaDB servers",
			mysqlServersWanted)
	}
	var found []mysqlFlavour
	for _, candidate := range []struct {
		engine, env, cache, daemon, client, install string
	}{
		{EngineMySQL, "KLOUDVIEW_TEST_MYSQL_BASEDIR", "mysql", "mysqld", "mysql", ""},
		{EngineMariaDB, "KLOUDVIEW_TEST_MARIADB_BASEDIR", "mariadb", "mariadbd", "mariadb", "scripts/mariadb-install-db"},
	} {
		var bases []string
		if base := os.Getenv(candidate.env); base != "" {
			bases = append(bases, base)
		}
		if home, err := os.UserHomeDir(); err == nil {
			bases = append(bases, filepath.Join(home, ".cache", "kv-tools", candidate.cache))
		}
		for _, base := range bases {
			if _, err := os.Stat(filepath.Join(base, "bin", candidate.daemon)); err != nil {
				continue
			}
			found = append(found, mysqlFlavour{
				engine: candidate.engine, base: base,
				daemon: candidate.daemon, client: candidate.client, install: candidate.install,
			})
			break
		}
	}
	if len(found) == 0 {
		t.Skip("no MySQL or MariaDB binaries; set KLOUDVIEW_TEST_MYSQL_BASEDIR or KLOUDVIEW_TEST_MARIADB_BASEDIR to a server's base directory")
	}
	return found
}

// mysqlServer is one running instance.
type mysqlServer struct {
	t       *testing.T
	flavour mysqlFlavour
	dir     string
	socket  string
	port    int
	id      int
	process *exec.Cmd
}

// monitorAccount is the account the documentation tells a DBA to create. Both
// engines can map an operating system account to a database account of
// another name -- MySQL with auth_socket ... AS, MariaDB with unix_socket ...
// USING -- so the account is called the same thing on both.
func (f mysqlFlavour) monitorAccount() string { return "kloudview_monitor" }

func osAccount() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	return "root"
}

// freePort takes a port the kernel says is free. Two instances asking at the
// same moment could in principle be given the same one; nothing here runs in
// parallel, so the window is not open.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// newMySQLServer initialises and starts one server. extra goes on the command
// line, so a case that needs the binary log off or a delayed applier asks for
// it here rather than reaching into a file afterwards.
func newMySQLServer(t *testing.T, flavour mysqlFlavour, id int, extra ...string) *mysqlServer {
	t.Helper()
	// A unix socket path is capped at 107 bytes by the kernel and this
	// repository's scratch directory is most of them, so the socket cannot
	// live beside the data.
	socketDir, err := os.MkdirTemp("", "kvmy")
	if err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	server := &mysqlServer{
		t: t, flavour: flavour, dir: t.TempDir(),
		socket: filepath.Join(socketDir, strconv.Itoa(id)+".sock"),
		port:   freePort(t), id: id,
	}
	t.Cleanup(func() {
		server.stop()
		_ = os.RemoveAll(socketDir)
	})
	server.initialise()
	server.start(extra...)
	server.installSocketPlugin()
	return server
}

// installSocketPlugin loads the plugin that lets an account be authenticated
// by the operating system user connecting over the local socket.
//
// It runs on every server, including a replica, and that is the point. MySQL
// does not ship auth_socket loaded, and CREATE USER ... IDENTIFIED WITH
// auth_socket replicates like any other statement: create the monitoring
// account on a source whose replicas have not loaded the plugin and every one
// of them stops its applier with error 1524, "Plugin 'auth_socket' is not
// loaded", on that statement. A monitoring account that breaks replication is
// the worst possible way to start watching whether replication works, so the
// order -- plugin everywhere first, account second -- is proven here and
// written into the grant the documentation gives a DBA.
//
// MariaDB builds unix_socket in and needs no such step.
func (s *mysqlServer) installSocketPlugin() {
	s.t.Helper()
	if s.flavour.engine != EngineMySQL {
		return
	}
	s.exec("INSTALL PLUGIN auth_socket SONAME 'auth_socket.so'")
}

// run runs one of the engine's own programs to completion, failing the test
// with its output where it did not succeed.
func (s *mysqlServer) run(name string, args ...string) {
	s.t.Helper()
	command := exec.Command(name, args...)
	command.Env = s.environ()
	if out, err := command.CombinedOutput(); err != nil {
		s.t.Fatalf("%s: %v\n%s\n%s", filepath.Base(name), err, out, s.errorLog())
	}
}

// environ adds a library directory holding the names these binaries were
// linked against.
//
// Ubuntu 24.04 renamed libaio to libaio.so.1t64 when it moved to a 64-bit
// time_t, and the tarballs upstream publishes are linked against
// libaio.so.1. On such a host mysqld will not load at all, which is a missing
// name and not a missing library: a symbolic link to what the host does have
// is the whole fix, and it is made here rather than asked of whoever runs the
// tests. KLOUDVIEW_TEST_MYSQL_LIBDIR overrides it on a host where that guess
// is wrong.
func (s *mysqlServer) environ() []string {
	return append(os.Environ(), "LD_LIBRARY_PATH="+s.libraryPath())
}

func (s *mysqlServer) libraryPath() string {
	s.t.Helper()
	if dir := os.Getenv("KLOUDVIEW_TEST_MYSQL_LIBDIR"); dir != "" {
		return dir + ":" + os.Getenv("LD_LIBRARY_PATH")
	}
	dir := filepath.Join(s.dir, "lib")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatalf("library directory: %v", err)
	}
	for _, want := range []string{"libaio.so.1"} {
		link := filepath.Join(dir, want)
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		matches, _ := filepath.Glob("/usr/lib/*/" + want + "t64*")
		if len(matches) == 0 {
			continue
		}
		if err := os.Symlink(matches[0], link); err != nil {
			s.t.Fatalf("link %s: %v", want, err)
		}
	}
	return dir + ":" + os.Getenv("LD_LIBRARY_PATH")
}

func (s *mysqlServer) data() string { return filepath.Join(s.dir, "data") }

func (s *mysqlServer) logPath() string { return filepath.Join(s.dir, "error.log") }

func (s *mysqlServer) initialise() {
	s.t.Helper()
	if s.flavour.install != "" {
		s.run(s.flavour.path(s.flavour.install),
			"--no-defaults", "--basedir="+s.flavour.base, "--datadir="+s.data(),
			"--auth-root-authentication-method=normal", "--skip-test-db")
		return
	}
	s.run(s.flavour.path("bin", s.flavour.daemon),
		"--no-defaults", "--initialize-insecure",
		"--basedir="+s.flavour.base, "--datadir="+s.data(),
		"--log-error="+s.logPath())
}

func (s *mysqlServer) start(extra ...string) {
	s.t.Helper()
	args := []string{
		"--no-defaults",
		"--basedir=" + s.flavour.base,
		"--datadir=" + s.data(),
		"--socket=" + s.socket,
		"--port=" + strconv.Itoa(s.port),
		"--bind-address=127.0.0.1",
		"--pid-file=" + filepath.Join(s.dir, "server.pid"),
		"--log-error=" + s.logPath(),
		"--server-id=" + strconv.Itoa(s.id),
		"--log-bin=" + filepath.Join(s.dir, "binlog"),
		"--relay-log=" + filepath.Join(s.dir, "relaylog"),
		"--skip-name-resolve",
		"--innodb-buffer-pool-size=32M",
	}
	if s.flavour.engine == EngineMySQL {
		args = append(args, "--mysqlx=OFF", "--gtid-mode=ON", "--enforce-gtid-consistency=ON")
	}
	s.process = exec.Command(s.flavour.path("bin", s.flavour.daemon), append(args, extra...)...)
	s.process.Env = s.environ()
	s.process.Stdout, s.process.Stderr = os.Stdout, os.Stderr
	if err := s.process.Start(); err != nil {
		s.t.Fatalf("start %s: %v", s.flavour.daemon, err)
	}
	s.waitReady()
}

// waitReady blocks until the server answers a statement, so no case ever
// measures the moment before it was listening.
func (s *mysqlServer) waitReady() {
	s.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if out, err := s.sql("SELECT 1"); err == nil && strings.Contains(out, "1") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.t.Fatalf("%s never answered; error log:\n%s", s.flavour.daemon, s.errorLog())
}

func (s *mysqlServer) stop() {
	if s.process == nil || s.process.Process == nil {
		return
	}
	_ = s.process.Process.Signal(os.Interrupt)
	done := make(chan struct{})
	go func() { _, _ = s.process.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = s.process.Process.Kill()
	}
	s.process = nil
}

func (s *mysqlServer) errorLog() string {
	raw, err := os.ReadFile(s.logPath())
	if err != nil {
		return "(no error log at " + s.logPath() + ": " + err.Error() + ")"
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "(the error log at " + s.logPath() + " is empty, so the server did not get far enough to write to it)"
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 25 {
		lines = lines[len(lines)-25:]
	}
	return strings.Join(lines, "\n")
}

// sql runs statements through the engine's own client, so the harness never
// depends on the client this package is testing.
func (s *mysqlServer) sql(statements string) (string, error) {
	cmd := exec.Command(s.flavour.path("bin", s.flavour.client),
		"--no-defaults", "--batch", "--raw", "--skip-column-names",
		"--protocol=socket", "--socket="+s.socket, "--user=root")
	cmd.Env = s.environ()
	cmd.Stdin = strings.NewReader(statements)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%w: %s", err, out)
	}
	return string(out), nil
}

func (s *mysqlServer) exec(statements ...string) {
	s.t.Helper()
	if _, err := s.sql(strings.Join(statements, ";\n") + ";"); err != nil {
		s.t.Fatalf("exec: %v", err)
	}
}

func (s *mysqlServer) value(statement string) string {
	s.t.Helper()
	out, err := s.sql(statement + ";")
	if err != nil {
		s.t.Fatalf("query %q: %v", statement, err)
	}
	return strings.TrimSpace(out)
}

// grantMonitor creates the least-privilege account the documentation names,
// and a second account with nothing at all to prove what happens without it.
func (s *mysqlServer) grantMonitor() {
	s.t.Helper()
	account := s.flavour.monitorAccount()
	if s.flavour.engine == EngineMariaDB {
		// REPLICATION CLIENT on MariaDB is BINLOG MONITOR and does not reach
		// SHOW REPLICA STATUS, which needs REPLICA MONITOR. Granting the
		// MySQL line verbatim fails on exactly the statement that matters
		// most, so both are named here and both are named in the docs.
		s.exec(
			fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED VIA unix_socket USING '%s'", account, osAccount()),
			fmt.Sprintf("GRANT BINLOG MONITOR, REPLICA MONITOR, PROCESS ON *.* TO '%s'@'localhost'", account),
			fmt.Sprintf("CREATE USER IF NOT EXISTS 'kloudview_plain'@'localhost' IDENTIFIED VIA unix_socket USING '%s'", osAccount()),
		)
		return
	}
	s.exec(
		fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED WITH auth_socket AS '%s'", account, osAccount()),
		fmt.Sprintf("GRANT REPLICATION CLIENT, PROCESS ON *.* TO '%s'@'localhost'", account),
		fmt.Sprintf("GRANT SELECT ON performance_schema.* TO '%s'@'localhost'", account),
		fmt.Sprintf("CREATE USER IF NOT EXISTS 'kloudview_plain'@'localhost' IDENTIFIED WITH auth_socket AS '%s'", osAccount()),
	)
}

func (s *mysqlServer) declared(name, account string) DeclaredMySQL {
	return DeclaredMySQL{Name: name, Socket: s.socket, Port: DefaultMySQLPort, User: account}
}

// read runs the reader under test against this server.
func (s *mysqlServer) read(account string) Database {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return MySQLReader{}.ReadDatabase(ctx, s.declared("switch", account))
}

// mysqlPair is a source with a replica following it.
type mysqlPair struct {
	t       *testing.T
	flavour mysqlFlavour
	source  *mysqlServer
	replica *mysqlServer
}

// newMySQLPair stands up a source, creates the accounts on it so they reach
// the replica through replication, then starts a replica following it.
func newMySQLPair(t *testing.T, flavour mysqlFlavour, replicaExtra ...string) *mysqlPair {
	t.Helper()
	source := newMySQLServer(t, flavour, 1)
	source.grantMonitor()
	source.exec(
		"CREATE USER IF NOT EXISTS 'kvrepl'@'127.0.0.1' IDENTIFIED BY 'kvreplpass'",
		"GRANT REPLICATION SLAVE ON *.* TO 'kvrepl'@'127.0.0.1'",
	)
	replica := newMySQLServer(t, flavour, 2, replicaExtra...)
	pair := &mysqlPair{t: t, flavour: flavour, source: source, replica: replica}
	pair.startReplication()
	return pair
}

func (p *mysqlPair) startReplication(options ...string) {
	p.t.Helper()
	extra := ""
	if len(options) > 0 {
		extra = ", " + strings.Join(options, ", ")
	}
	if p.flavour.engine == EngineMariaDB {
		p.replica.exec("SET GLOBAL gtid_slave_pos = ''")
		p.replica.exec(fmt.Sprintf(
			"CHANGE MASTER TO MASTER_HOST='127.0.0.1', MASTER_PORT=%d, MASTER_USER='kvrepl', MASTER_PASSWORD='kvreplpass', MASTER_USE_GTID=slave_pos%s",
			p.source.port, strings.ReplaceAll(extra, "SOURCE_DELAY", "MASTER_DELAY")))
		p.replica.exec("START SLAVE")
	} else {
		p.replica.exec(fmt.Sprintf(
			"CHANGE REPLICATION SOURCE TO SOURCE_HOST='127.0.0.1', SOURCE_PORT=%d, SOURCE_USER='kvrepl', SOURCE_PASSWORD='kvreplpass', SOURCE_AUTO_POSITION=1, GET_SOURCE_PUBLIC_KEY=1%s",
			p.source.port, extra))
		p.replica.exec("START REPLICA")
	}
	p.waitStreaming()
}

// waitStreaming blocks until the replica's receiving thread is up, so no case
// measures the moment before replication started.
func (p *mysqlPair) waitStreaming() {
	p.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if strings.EqualFold(p.replicaStatus("Replica_IO_Running", "Slave_IO_Running"), "Yes") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The status is read with the raw client rather than through value,
	// which appends a terminator that \G will not take.
	p.t.Fatalf("the replica never connected; replica status:\n%v\nerror log:\n%s",
		p.replica.statusRow(replicaStatusStatement), p.replica.errorLog())
}

// replicaStatusStatement is read by the engine's own client, which takes
// SHOW REPLICA STATUS on both engines. MariaDB accepts it as a pure alias and
// answers with the old column names, which is why every reading of it here
// and in the probe names both spellings.
const replicaStatusStatement = `SHOW REPLICA STATUS\G`

// replicaStatus reads one column of SHOW REPLICA STATUS through the engine's
// own client, so the harness's reading of it never comes from the code under
// test. Several names may be given because MariaDB answers the new statement
// with the old column names.
func (p *mysqlPair) replicaStatus(names ...string) string {
	p.t.Helper()
	row := p.replica.statusRow(replicaStatusStatement)
	for _, name := range names {
		if value, ok := row[strings.ToLower(name)]; ok {
			return value
		}
	}
	return ""
}

// statusRow reads a statement's single row in the client's vertical form,
// keyed by column name in lower case.
//
// It runs the client without --skip-column-names, which sql passes and which
// strips from \G output the very field names this parse reads. A reading
// that silently returns nothing for every column looks exactly like a server
// with nothing to say, so the two forms are kept apart rather than sharing
// one set of flags.
func (s *mysqlServer) statusRow(statement string) map[string]string {
	s.t.Helper()
	command := exec.Command(s.flavour.path("bin", s.flavour.client),
		"--no-defaults", "--batch", "--raw",
		"--protocol=socket", "--socket="+s.socket, "--user=root")
	command.Env = s.environ()
	command.Stdin = strings.NewReader(statement)
	out, err := command.CombinedOutput()
	if err != nil {
		s.t.Fatalf("query %q: %v\n%s", statement, err, out)
	}
	row := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		field, value, found := strings.Cut(line, ":")
		if !found || strings.HasPrefix(strings.TrimSpace(field), "*****") {
			continue
		}
		row[strings.ToLower(strings.TrimSpace(field))] = strings.TrimSpace(value)
	}
	return row
}

// waitApplied blocks until the replica has run everything the source has
// written, so "caught up" is a state a case arranged rather than one it hoped
// for.
func (p *mysqlPair) waitApplied() {
	p.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if p.flavour.engine == EngineMariaDB {
			if p.replica.value("SELECT @@gtid_slave_pos") == p.source.value("SELECT @@gtid_binlog_pos") {
				return
			}
		} else if p.replica.value("SELECT @@gtid_executed") == p.source.value("SELECT @@gtid_executed") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	p.t.Fatalf("the replica never caught up; replica status:\n%s", p.replica.value(replicaStatusStatement))
}

// write puts n rows through the source, so there is something for a replica
// to be behind on.
func (p *mysqlPair) write(rows int) {
	p.t.Helper()
	p.source.exec(
		"CREATE DATABASE IF NOT EXISTS kvledger",
		"CREATE TABLE IF NOT EXISTS kvledger.entries (id INT PRIMARY KEY AUTO_INCREMENT, note VARCHAR(64))",
	)
	for range rows {
		p.source.exec("INSERT INTO kvledger.entries (note) VALUES ('entry')")
	}
}

func (p *mysqlPair) account() string { return p.flavour.monitorAccount() }

// --- the cases ---

// What a healthy pair reads as. Every field asserted here is one a verdict
// turns on, and each of the two engines answers with its own spelling of it.
func TestARealSourceAndReplicaAreReadWithTheFactsAVerdictNeeds(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.write(5)
			pair.waitApplied()

			source := pair.source.read(pair.account())
			if source.State != StateRead {
				t.Fatalf("the source read %s for %s: %s", source.State, source.Reason, source.Detail)
			}
			if source.Engine != flavour.engine {
				t.Errorf("the source came back as engine %q, want %q", source.Engine, flavour.engine)
			}
			if source.Cluster == nil {
				t.Fatal("a source that read has no cluster")
			}
			if source.Cluster.Role != RolePrimary {
				t.Errorf("the source reads as %q, want %q", source.Cluster.Role, RolePrimary)
			}
			if source.Cluster.SystemIdentifier == "" {
				t.Error("the source reports no identity, so a replica of another server would read the same")
			}
			if source.Cluster.DataDirectory == "" {
				t.Error("the source reports no data directory, which is the one thing service discovery cannot find")
			}
			if want := pair.source.data(); !strings.HasPrefix(source.Cluster.DataDirectory, want) {
				t.Errorf("the data directory reads %q, want it under %q", source.Cluster.DataDirectory, want)
			}
			if source.Cluster.Version == "" || source.Cluster.ServerVersionNum == 0 {
				t.Errorf("version %q number %d, want both", source.Cluster.Version, source.Cluster.ServerVersionNum)
			}
			if source.Cluster.Distribution == "" {
				t.Error("the source reports no distribution")
			}
			if source.Cluster.Primary == nil {
				t.Fatal("a source has no primary view")
			}
			log := source.Cluster.Primary.BinaryLog
			if log == nil || !log.Enabled {
				t.Fatalf("the binary log reads %+v, want it on", log)
			}
			if log.Files == 0 || log.CurrentFile == "" {
				t.Errorf("the binary log lists %d files and names %q as current", log.Files, log.CurrentFile)
			}
			if log.SyncBinlog == nil || log.InnodbFlushLogAtTrxCommit == nil {
				t.Error("what the server promises about an acknowledged commit was not read")
			}
			// Retention of nought means the server keeps every file it has
			// ever written, which is MariaDB's own default. Reported as a
			// retention that expires, it would say the opposite of the truth
			// about how far back this server could replay to.
			if log.ExpireSeconds == 0 && log.Expires {
				t.Error("a retention of nought reads as a retention that expires, which is the opposite of what nought means")
			}
			if log.ExpireSeconds > 0 && !log.Expires {
				t.Errorf("a retention of %d seconds reads as no retention at all", log.ExpireSeconds)
			}
			t.Logf("%s keeps %d binary log files, format %s, retention %d s (expires %v), sync_binlog=%d",
				flavour.engine, log.Files, log.Format, log.ExpireSeconds, log.Expires, *log.SyncBinlog)
			// What a source may say about its replicas depends on a grant
			// this product refuses to ask for: SHOW REPLICAS needs
			// REPLICATION SLAVE on MySQL and SHOW SLAVE HOSTS needs
			// REPLICATION MASTER ADMIN on MariaDB, either of which would let
			// a monitoring account read every row of every table. So the
			// contract is not that the list is full. It is that a source with
			// a replica never reads as a source with none: either the
			// replicas are listed, or a reason says what was not permitted.
			//
			// This is the single most important assertion in this test. A
			// silent empty list here is a group that looks unprotected when
			// it is protected, and worse, a group that would look protected
			// if the same silence ever fell the other way.
			primary := source.Cluster.Primary
			if len(primary.Standbys) == 0 && primary.StandbysReason == "" {
				t.Error("the source has a replica and reports neither it nor a reason it could not say so")
			}
			for _, seen := range primary.Standbys {
				if seen.ApplicationName == "" {
					t.Error("a replica is listed under no name at all")
				}
			}

			replica := pair.replica.read(pair.account())
			if replica.State != StateRead {
				t.Fatalf("the replica read %s for %s: %s", replica.State, replica.Reason, replica.Detail)
			}
			if replica.Cluster == nil || replica.Cluster.Standby == nil {
				t.Fatal("a replica that read has no standby view")
			}
			standby := replica.Cluster.Standby
			if !standby.Upstream.Connected {
				t.Error("a replica whose receiving thread is up reads as cut off")
			}
			if standby.Upstream.SenderHost == "" || standby.Upstream.SenderPort == 0 {
				t.Errorf("the replica names its source as %q:%d", standby.Upstream.SenderHost, standby.Upstream.SenderPort)
			}
			// Both pairs are started following identifiers, which is what
			// lets a replica be pointed at another source without being
			// rebuilt. MariaDB says so with the word Slave_Pos and not with a
			// boolean, so a reader that takes it for one reports every
			// MariaDB replica as following a file name and an offset.
			if standby.Applier != nil && !standby.Applier.AutoPosition {
				t.Error("a replica following global transaction identifiers reads as following a file name and an offset")
			}
			if standby.Applier == nil {
				t.Fatal("a replica has no applier view")
			}
			applier := standby.Applier
			if !strings.EqualFold(applier.IOThread, "Yes") || !strings.EqualFold(applier.SQLThread, "Yes") {
				t.Errorf("threads read io=%q sql=%q, want both Yes", applier.IOThread, applier.SQLThread)
			}
			if applier.SourceIdentifier == "" {
				t.Error("the replica names no source identity, so a replica of another server would read the same")
			}
			if applier.SourceIdentifier != source.Cluster.SystemIdentifier {
				t.Errorf("the replica follows %q and the source calls itself %q; the two must be comparable or no mismatch can be found",
					applier.SourceIdentifier, source.Cluster.SystemIdentifier)
			}
			if applier.PendingTransactions == nil {
				t.Error("nothing counted how many transactions the replica has received and not run")
			} else if *applier.PendingTransactions != 0 {
				t.Errorf("a caught-up replica has %d transactions pending", *applier.PendingTransactions)
			}
			if applier.Received == nil || applier.Applied == nil {
				t.Error("the replica's identifier sets were not read")
			}
			if standby.ReplayPaused {
				t.Error("a replica that is applying reads as paused")
			}
		})
	}
}

// The reading everybody reaches for, measured rather than reasoned about. The
// table is this product's record of what Seconds_Behind_Source is worth, and
// it is written from what these servers actually answered.
func TestWhatSecondsBehindTheSourceReadsInEachCaseThatMatters(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.write(3)
			pair.waitApplied()
			account := pair.account()

			// Caught up against a source nobody is writing to. The figure is
			// nought, which is right, and it is also what a replica reports
			// the instant before it has noticed it is behind.
			idle := pair.replica.read(account)
			if idle.Cluster == nil || idle.Cluster.Standby == nil || idle.Cluster.Standby.Applier == nil {
				t.Fatalf("the replica read %s for %s", idle.State, idle.Reason)
			}
			behind := idle.Cluster.Standby.Applier.SecondsBehind
			if behind == nil {
				t.Error("a healthy caught-up replica reports no figure at all")
			} else if *behind != 0 {
				t.Logf("a caught-up replica against an idle source reads %d seconds behind", *behind)
			}

			// The receiving thread stopped. Nothing is arriving, and the
			// figure says nothing rather than saying how long ago that
			// started -- which is the whole reason Upstream.Connected is read
			// beside it.
			pair.replica.exec(stopIOThread(flavour))
			stopped := pair.replica.read(account)
			if stopped.Cluster == nil || stopped.Cluster.Standby == nil {
				t.Fatalf("the replica read %s for %s", stopped.State, stopped.Reason)
			}
			if stopped.Cluster.Standby.Upstream.Connected {
				t.Error("a replica whose receiving thread is stopped reads as connected, so being cut off would read as being current")
			}
			if value := stopped.Cluster.Standby.Applier.SecondsBehind; value != nil {
				t.Logf("a replica with its receiving thread stopped reads %d seconds behind", *value)
			} else {
				t.Log("a replica with its receiving thread stopped reports no figure, which is NULL and not nought")
			}
			pair.replica.exec(startIOThread(flavour))
			pair.waitStreaming()

			// The applying thread stopped on an error. The replica has
			// received everything and is running none of it, and the figure
			// is NULL again: a reader that took NULL for nought would call
			// this replica current.
			pair.replica.exec("STOP " + flavour.replica() + " SQL_THREAD")
			pair.write(2)
			time.Sleep(time.Second)
			paused := pair.replica.read(account)
			if paused.Cluster == nil || paused.Cluster.Standby == nil {
				t.Fatalf("the replica read %s for %s", paused.State, paused.Reason)
			}
			if !paused.Cluster.Standby.ReplayPaused {
				t.Error("a replica whose applying thread is stopped does not read as paused")
			}
			if pending := paused.Cluster.Standby.Applier.PendingTransactions; pending == nil {
				t.Error("nothing counted the transactions a stopped applier is holding")
			} else if *pending == 0 {
				t.Error("a stopped applier that has received two transactions reads as holding none")
			} else {
				t.Logf("a stopped applier reads as holding %d transactions", *pending)
			}
			pair.replica.exec("START " + flavour.replica() + " SQL_THREAD")
			pair.waitApplied()
		})
	}
}

// replica is the noun each engine spells its replication statements with:
// MySQL renamed SLAVE to REPLICA in 8.0.22 and MariaDB kept the old word. It
// is only ever the noun that differs, so the statements themselves are
// written once.
func (f mysqlFlavour) replica() string {
	if f.engine == EngineMariaDB {
		return "SLAVE"
	}
	return "REPLICA"
}

func stopIOThread(flavour mysqlFlavour) string  { return "STOP " + flavour.replica() + " IO_THREAD" }
func startIOThread(flavour mysqlFlavour) string { return "START " + flavour.replica() + " IO_THREAD" }

// A deliberately delayed replica is the one kind that stands between a
// deletion and the data. The delay has to be read, and read apart from lag,
// or a replica working exactly as designed reads as one that is failing.
func TestADeliberatelyDelayedReplicaReportsItsDelayAndNotJustItsLag(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.write(2)
			pair.waitApplied()
			pair.replica.exec("STOP " + flavour.replica())
			pair.startReplicationDelayed(3600)
			pair.write(1)
			time.Sleep(2 * time.Second)

			read := pair.replica.read(pair.account())
			if read.Cluster == nil || read.Cluster.Standby == nil || read.Cluster.Standby.Applier == nil {
				t.Fatalf("the replica read %s for %s: %s", read.State, read.Reason, read.Detail)
			}
			applier := read.Cluster.Standby.Applier
			if applier.DelaySeconds != 3600 {
				t.Errorf("the delay reads %d seconds, want 3600", applier.DelaySeconds)
			}
			if applier.RemainingDelaySeconds == nil {
				t.Error("a replica holding a transaction back reports no remaining delay")
			} else {
				t.Logf("a replica delayed an hour, holding a transaction, reads %d seconds of delay left and %s seconds behind",
					*applier.RemainingDelaySeconds, nullableSeconds(applier.SecondsBehind))
			}
			if !read.Cluster.Standby.Upstream.Connected {
				t.Error("a delayed replica reads as cut off, which it is not")
			}
		})
	}
}

// startReplicationDelayed repoints the replica with a delay, which is a field
// of the replication statement rather than a setting.
func (p *mysqlPair) startReplicationDelayed(seconds int) {
	p.t.Helper()
	if p.flavour.engine == EngineMariaDB {
		p.replica.exec(fmt.Sprintf("CHANGE MASTER TO MASTER_DELAY=%d", seconds))
		p.replica.exec("START SLAVE")
	} else {
		p.replica.exec(fmt.Sprintf("CHANGE REPLICATION SOURCE TO SOURCE_DELAY=%d", seconds))
		p.replica.exec("START REPLICA")
	}
	p.waitStreaming()
}

// A replica following a server that is not the one anybody thinks it is
// replicates perfectly and is a copy of something else. The two identities
// have to be comparable for that to be findable at all, which is what this
// proves.
func TestAReplicaNamesTheServerItFollowsInTermsThatServerUsesForItself(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.waitApplied()
			other := newMySQLServer(t, flavour, 3)
			other.grantMonitor()

			replica := pair.replica.read(pair.account())
			source := pair.source.read(pair.account())
			elsewhere := other.read(pair.flavour.monitorAccount())
			if replica.Cluster == nil || source.Cluster == nil || elsewhere.Cluster == nil {
				t.Fatalf("a server did not read: replica %s, source %s, other %s",
					replica.Reason, source.Reason, elsewhere.Reason)
			}
			followed := replica.Cluster.Standby.Applier.SourceIdentifier
			if followed != source.Cluster.SystemIdentifier {
				t.Errorf("the replica follows %q and its source calls itself %q", followed, source.Cluster.SystemIdentifier)
			}
			if followed == elsewhere.Cluster.SystemIdentifier {
				t.Errorf("a third server calls itself %q too, so following the wrong server would read as following the right one", followed)
			}
		})
	}
}

// A server with the binary log off has no point between copies to go back to,
// and that is a fact about the data rather than a reading that failed.
func TestAServerWithTheBinaryLogOffSaysSoRatherThanReadingAsUnprotected(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			server := newMySQLServer(t, flavour, 11, "--skip-log-bin")
			server.grantMonitor()

			read := server.read(flavour.monitorAccount())
			if read.State != StateRead {
				t.Fatalf("the server read %s for %s: %s", read.State, read.Reason, read.Detail)
			}
			if read.Cluster == nil || read.Cluster.Primary == nil {
				t.Fatal("a server that read has no primary view")
			}
			log := read.Cluster.Primary.BinaryLog
			if log == nil {
				t.Fatal("a server with the binary log off reports no binary log at all, which reads as a reading that was not taken")
			}
			if log.Enabled {
				t.Error("a server started with the binary log off reads as having it on")
			}
			if log.Files != 0 {
				t.Errorf("a server with no binary log lists %d files", log.Files)
			}
		})
	}
}

// The PostgreSQL reader's lesson, asked of these engines. A role without the
// grant must not be answered in a way that looks like a reading.
func TestAnAccountWithoutTheGrantMakesTheWholeServerUnreadable(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.waitApplied()

			read := pair.replica.read("kloudview_plain")
			if read.State != StateUnreadable {
				t.Fatalf("an account with no grant read the replica as %s", read.State)
			}
			if read.Reason != ReasonNoPermission {
				t.Errorf("reason %q, want %q: an operator told to start a database would not run a GRANT", read.Reason, ReasonNoPermission)
			}
			if read.Cluster != nil {
				t.Error("a server read without the grant still came back with a cluster")
			}
			if read.Engine != flavour.engine {
				t.Errorf("engine %q, want %q even where the reading failed", read.Engine, flavour.engine)
			}
		})
	}
}

// An account that does not exist at all is a different job from an account
// without a grant, and reads as one.
func TestAnAccountTheServerDoesNotHaveIsReportedAsItsOwnFailure(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			server := newMySQLServer(t, flavour, 12)

			read := server.read("kloudview_absent")
			if read.State != StateUnreadable {
				t.Fatalf("an account that does not exist read the server as %s", read.State)
			}
			if read.Reason != ReasonNoPermission && read.Reason != ReasonNotConfigured {
				t.Errorf("reason %q, want a privilege or a configuration failure", read.Reason)
			}
			if read.Cluster != nil {
				t.Error("a server nobody could log in to still came back with a cluster")
			}
		})
	}
}

// A declared socket that is not there is a path to correct, and a server that
// is not running is a database to start. Reading them alike would send an
// operator to the wrong job.
func TestASocketThatIsNotThereReadsDifferentlyFromAServerThatIsNotRunning(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			server := newMySQLServer(t, flavour, 13)
			server.grantMonitor()

			absent := readOnce(t, DeclaredMySQL{
				Name: "switch", Socket: filepath.Join(server.dir, "no-such.sock"), Port: DefaultMySQLPort,
				User: flavour.monitorAccount(),
			})
			if absent.Reason != ReasonMissing {
				t.Errorf("a socket that is not there reads %q, want %q", absent.Reason, ReasonMissing)
			}

			// Each reading gets its own deadline. Shutting a server down takes
			// as long as InnoDB needs to flush, which on a slow host is longer
			// than one read's deadline, and a reading made against the
			// remainder of a deadline the shutdown spent would report
			// timed-out for a server that is simply not there.
			server.stop()
			stopped := readOnce(t, DeclaredMySQL{
				Name: "switch", Host: "127.0.0.1", Port: server.port, User: flavour.monitorAccount(),
			})
			if stopped.Reason != ReasonUnreachable {
				t.Errorf("a server that is not running reads %q, want %q", stopped.Reason, ReasonUnreachable)
			}
		})
	}
}

// Nothing secret reaches the report. The replication account has a password
// on these servers, which is exactly the case a PostgreSQL primary_conninfo
// would carry, so the report of a real pair is the place to look for it.
func TestNoPasswordAndNoAccountNameFromReplicationReachesTheReport(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.write(2)
			pair.waitApplied()

			for _, read := range []Database{pair.source.read(pair.account()), pair.replica.read(pair.account())} {
				body := mustMarshal(t, read)
				for _, secret := range []string{"kvreplpass", "kvrepl"} {
					if strings.Contains(body, secret) {
						t.Errorf("the report of %s carries %q", read.Name, secret)
					}
				}
			}

			// A replica that connects fine never puts the account anywhere.
			// A replica that cannot log in gets handed it straight back
			// inside Last_IO_Error, which is the reading an operator takes
			// most often, because it is the reading taken when replication is
			// broken. Source_User is dropped from every reading on purpose
			// and this is the hole that would undo it.
			t.Run("after the replica is refused its login", func(t *testing.T) {
				pair.replica.exec("STOP " + flavour.replica())
				pair.source.exec("ALTER USER 'kvrepl'@'127.0.0.1' IDENTIFIED BY 'kvreplpass-changed'")
				pair.source.exec("FLUSH PRIVILEGES")
				pair.replica.exec("START " + flavour.replica())

				var applier *Applier
				for range 40 {
					read := pair.replica.read(pair.account())
					if read.Cluster != nil && read.Cluster.Standby != nil {
						applier = read.Cluster.Standby.Applier
					}
					if applier != nil && applier.LastIOErrorNumber != 0 {
						break
					}
					time.Sleep(500 * time.Millisecond)
				}
				if applier == nil || applier.LastIOErrorNumber == 0 {
					t.Skip("the replica did not report a login failure in time; nothing to scan")
				}
				// The operator must still be told, and told enough to act.
				t.Logf("%s reports IO error %d: %s", flavour.engine,
					applier.LastIOErrorNumber, applier.LastIOError)
				if applier.LastIOError == "" {
					t.Error("a replica that cannot log in reports an error number and no words at all")
				}
				body := mustMarshal(t, pair.replica.read(pair.account()))
				for _, secret := range []string{"kvreplpass", "kvrepl"} {
					if strings.Contains(body, secret) {
						t.Errorf("a refused login puts %q back into the report: %s", secret, applier.LastIOError)
					}
				}
				if !strings.Contains(applier.LastIOError, credentialMarker) {
					t.Errorf("the account was not taken out of %q, so either this engine words it differently or nothing was scrubbed",
						applier.LastIOError)
				}
			})
		})
	}
}

func mustMarshal(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

// nullableSeconds prints a reading that may be NULL as the two different
// answers it is, so a log line never shows a pointer where a figure belongs.
func nullableSeconds(value *int64) string {
	if value == nil {
		return "NULL"
	}
	return strconv.FormatInt(*value, 10)
}

// TestAWholeReportFromRealServersChangesItsVerdictWhenTheReplicaStops writes
// the agent's own report, from real servers, for the readiness engine in the
// other module to be run against.
//
// The two halves of this product are separate Go modules and cannot import
// each other, so the end-to-end proof is in two steps with one artifact
// between them: this test produces the evidence, and
// tools/readiness-verdict reads it and prints the verdict. Run with
// KLOUDVIEW_TEST_REPORT_DIR set to where the reports should be written,
// which is created if it is not there; it writes nothing and asserts the same
// things without it, so the ordinary suite is not made to depend on a
// directory.
//
// What it asserts either way is the fact the verdict turns on: that stopping
// a replica changes the evidence from a connected receiver to a stopped one,
// and that the report says so in the field the engine gates on rather than
// only in a figure.
func TestAWholeReportFromRealServersChangesItsVerdictWhenTheReplicaStops(t *testing.T) {
	for _, flavour := range mysqlFlavours(t) {
		t.Run(flavour.engine, func(t *testing.T) {
			pair := newMySQLPair(t, flavour)
			pair.write(5)
			pair.waitApplied()

			running := pair.report(t, "replica-running")
			if !reportSaysConnected(t, running) {
				t.Fatal("a healthy pair's report does not say the receiver is connected")
			}

			pair.replica.exec(stopIOThread(flavour))
			stopped := pair.report(t, "replica-stopped")
			if reportSaysConnected(t, stopped) {
				t.Fatal("a stopped receiver still reads as connected, so a severed replica would read as current")
			}
			// The reading that matters is the thread's own state and not any
			// figure: measured on MySQL 8.4.13, Seconds_Behind_Source goes on
			// returning a small plausible number with the receiver stopped.
			t.Logf("%s: with the receiver stopped the replica reports ioThread=%q and secondsBehind=%s",
				flavour.engine, standbyOf(t, stopped).Applier.IOThread,
				nullableSeconds(standbyOf(t, stopped).Applier.SecondsBehind))
			pair.replica.exec(startIOThread(flavour))
		})
	}
}

// report is what each node's own agent would publish for this pair: one
// report per server, because that is the topology a site runs. A source and
// its replica are two hosts, each with its own agent reading the one server
// it sits beside, and a group whose replica is on the same node as its
// member is no cover at all against losing that node -- so a proof built from
// one report of both servers would prove the wrong thing.
func (p *mysqlPair) report(t *testing.T, label string) map[string]Report {
	t.Helper()
	reports := map[string]Report{}
	for _, one := range []struct {
		node   string
		server *mysqlServer
	}{
		{"node-source", p.source},
		{"node-replica", p.replica},
	} {
		reports[one.node] = p.reportOf(t, one.server, one.node, label)
	}
	return reports
}

func (p *mysqlPair) reportOf(t *testing.T, server *mysqlServer, node, label string) Report {
	t.Helper()
	declared := server.declared("ledger", p.account())
	ctx, cancel := context.WithTimeout(context.Background(), ReadTimeout)
	defer cancel()
	report := Report{
		Schema: Schema, ObservedAt: time.Now().UTC(),
		Declaration: Declaration{
			Path: DeclarationPath, State: StateRead,
			Digest: "0123456789abcdef", Sources: 1,
		},
		Databases: []Database{MySQLReader{}.ReadDatabase(ctx, declared)},
		Backups:   []Backup{},
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal the report: %v", err)
	}
	// Nothing secret may reach a report, and this is the one place where a
	// whole real report exists to be checked as bytes rather than field by
	// field. kvrepl is the account replication itself runs as, which the
	// server will hand over in Source_User to anyone who asks for it.
	for _, secret := range []string{"kvreplpass", "password", "Source_User", "kvrepl"} {
		if bytes.Contains(bytes.ToLower(raw), bytes.ToLower([]byte(secret))) {
			t.Fatalf("the report carries %q:\n%s", secret, raw)
		}
	}
	if dir := os.Getenv("KLOUDVIEW_TEST_REPORT_DIR"); dir != "" {
		// Make the directory rather than requiring it. Naming one that does
		// not exist yet is the obvious way to run this, and failing on it
		// made the whole end-to-end proof read as a product failure on both
		// engines when nothing was wrong but a missing mkdir.
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("make the report directory: %v", err)
		}
		path := filepath.Join(dir, p.flavour.engine+"-"+label+"-"+node+".json")
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatalf("write the report: %v", err)
		}
		t.Logf("wrote %s", path)
	}
	return report
}

func standbyOf(t *testing.T, reports map[string]Report) *Standby {
	t.Helper()
	for _, report := range reports {
		for _, database := range report.Databases {
			if database.Cluster != nil && database.Cluster.Standby != nil {
				return database.Cluster.Standby
			}
		}
	}
	t.Fatal("no report holds a standby reading")
	return nil
}

func reportSaysConnected(t *testing.T, reports map[string]Report) bool {
	t.Helper()
	return standbyOf(t, reports).Upstream.Connected
}

// readOnce reads one declared server under a deadline of its own, so no
// reading is ever measured against time another step spent.
func readOnce(t *testing.T, declared DeclaredMySQL) Database {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), ReadTimeout)
	defer cancel()
	return MySQLReader{}.ReadDatabase(ctx, declared)
}
