package protection

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Reading a MySQL or MariaDB server, and the three ways it can lie to you.
//
// Seconds_Behind_Source is the first and the worst, and everything it can
// and cannot prove is written on [Applier.SecondsBehind]. Nothing here places
// a recovery point from it.
//
// The second is a replica whose source is not the server anybody thinks it
// is. A replica rebuilt from another server replicates perfectly and is a
// copy of something else, so the source identity it reports is read every
// time and put beside its positions, the way the PostgreSQL reader reads a
// standby's system identifier.
//
// The third is a cluster member read as a lone server. A Group Replication
// or Galera member replicates whether or not it has a replica thread, so a
// reading that found no replica thread must never go out as a server nobody
// replicates. Membership is asked for, and a membership that could not be
// read says so rather than looking like a server that is not in one.
//
// What is never read. There is no credential anywhere in this file, and the
// client it uses has no code that could send one. Of what the server offers:
//
//   - Only the settings named in mysqlSettings and the counters named in
//     mysqlCounters are asked for. SHOW GLOBAL VARIABLES with no filter would
//     answer with every path and every key the server holds, so the filter is
//     an allowlist and not a filter afterwards. The guarantee is the list.
//   - SHOW REPLICA STATUS answers with Source_Host and Source_User, which say
//     where the replication account connects from and as whom. The host is
//     reported, because the PostgreSQL reader already reports
//     pg_stat_wal_receiver.sender_host and an operator needs to know which
//     server a replica follows. The user is dropped: nothing here judges a
//     recovery by the name of an account, and an account name in a report is
//     half of a credential.
//   - mysql.slave_master_info, where the replication password is kept on a
//     server with master_info_repository=TABLE, is never selected.

// MySQLReader reads one declared MySQL or MariaDB server. The zero value
// connects to the real host; Dial and Now are seams for tests.
type MySQLReader struct {
	Dial func(ctx context.Context, network, address, user string) (*mysqlConn, error)
	Now  func() time.Time
}

// mysqlSettings is every server setting this agent reads, and the only ones
// it reads. Each is here because a verdict turns on it; the list is quoted in
// docs/dr-protection.md and a DBA can check it against what their server
// exposes.
var mysqlSettings = []string{
	// Identity.
	"version", "version_comment", "datadir", "server_id", "server_uuid",
	// Whether this server accepts writes.
	"read_only", "super_read_only",
	// Global transaction identifiers. MySQL has gtid_mode and gtid_executed;
	// MariaDB has neither and keeps its positions in gtid_* variables of its
	// own.
	"gtid_mode", "gtid_executed", "gtid_current_pos", "gtid_binlog_pos", "gtid_slave_pos",
	// The binary log: whether there is a point between copies at all, what
	// shape it is in, and how far back it reaches.
	"log_bin", "binlog_format", "binlog_row_image",
	"binlog_expire_logs_seconds", "expire_logs_days",
	// What the server promises about a commit it has acknowledged.
	"sync_binlog", "innodb_flush_log_at_trx_commit",
	// Semi-synchronous replication, under both spellings. MySQL renamed every
	// one of these in 8.0.26 and kept the old names as aliases until 8.4
	// removed them; MariaDB still uses the old ones.
	"rpl_semi_sync_source_enabled", "rpl_semi_sync_master_enabled",
	"rpl_semi_sync_source_timeout", "rpl_semi_sync_master_timeout",
	"rpl_semi_sync_source_wait_point", "rpl_semi_sync_master_wait_point",
	"rpl_semi_sync_source_wait_no_replica", "rpl_semi_sync_master_wait_no_slave",
	"rpl_semi_sync_replica_enabled", "rpl_semi_sync_slave_enabled",
	// Galera, which is a MariaDB server replicating without a replica thread.
	"wsrep_on", "wsrep_cluster_name",
}

// mysqlCounters is every status counter this agent reads. Semi-synchronous
// replication's own status is here rather than among the settings because
// whether it is switched on and whether it is working are different facts,
// and the gap between them is where a promise of no data loss is lost.
var mysqlCounters = []string{
	"Rpl_semi_sync_source_status", "Rpl_semi_sync_master_status",
	"Rpl_semi_sync_source_clients", "Rpl_semi_sync_master_clients",
	"Rpl_semi_sync_replica_status", "Rpl_semi_sync_slave_status",
	"wsrep_cluster_size", "wsrep_cluster_status", "wsrep_local_state_comment", "wsrep_ready",
	// How many replicas are connected. MariaDB answers this to an account
	// with no privilege at all, which is what lets a source whose replica
	// list could not be read still say the list is not empty. MySQL 8.4
	// removed every counter of this family and has no equivalent.
	"Slaves_connected",
}

// ReadDatabase reads one declared server. It never returns an error: a
// server that could not be read comes back as a Database whose Observation
// says so and whose Cluster is nil, because a half-filled cluster would read
// as a healthy one.
func (r MySQLReader) ReadDatabase(ctx context.Context, declared DeclaredMySQL) Database {
	now := r.now()
	started := now
	engine := EngineMySQL
	finish := func(state, reason, detail string, cluster *Cluster) Database {
		return Database{
			Observation: Observation{
				Name: declared.Name, Source: mysqlSource(declared), ObservedAt: now,
				DurationMS: r.now().Sub(started).Milliseconds(),
				State:      state, Reason: reason, Detail: clipText(detail),
			},
			Engine:  engine,
			Cluster: cluster,
		}
	}
	network, address := mysqlAddress(declared)
	conn, err := r.dial(ctx, network, address, declared.User)
	if err != nil {
		reason, detail := classifyMySQLError(ctx, err)
		return finish(StateUnreadable, reason, detail, nil)
	}
	defer conn.Close()
	cluster, flavour, err := readMySQLCluster(ctx, conn, now)
	if flavour != "" {
		engine = flavour
	}
	if err != nil {
		reason, detail := classifyMySQLError(ctx, err)
		return finish(StateUnreadable, reason, detail, nil)
	}
	return finish(StateRead, "", "", cluster)
}

func (r MySQLReader) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r MySQLReader) dial(ctx context.Context, network, address, user string) (*mysqlConn, error) {
	bounded := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		bounded, cancel = context.WithTimeout(ctx, mysqlDeadline)
		defer cancel()
	}
	if r.Dial != nil {
		return r.Dial(bounded, network, address, user)
	}
	return dialMySQL(bounded, network, address, user)
}

// mysqlAddress turns the declaration into a network and an address. A socket
// is a file and a host is a host; there is no string here a keyword could be
// smuggled into, because the client builds no connection string at all.
func mysqlAddress(declared DeclaredMySQL) (string, string) {
	if declared.Socket != "" {
		return "unix", declared.Socket
	}
	port := declared.Port
	if port == 0 {
		port = DefaultMySQLPort
	}
	return "tcp", net.JoinHostPort(declared.Host, strconv.Itoa(port))
}

// mysqlSource says where a reading came from in terms an operator can act
// on. The account is in it because the commonest failure here is the grant,
// not the address.
func mysqlSource(declared DeclaredMySQL) string {
	port := declared.Port
	if port == 0 {
		port = DefaultMySQLPort
	}
	source := "tcp:" + declared.Host + ":" + strconv.Itoa(port)
	if declared.Socket != "" {
		source = "local:" + declared.Socket
	}
	if declared.User != "" {
		source += " user=" + declared.User
	}
	return source
}

// readMySQLCluster reads everything about one server. The second result is
// which engine it turned out to be, returned even when the read then fails,
// so an unreadable server is still reported under the engine it is.
func readMySQLCluster(ctx context.Context, conn *mysqlConn, now time.Time) (*Cluster, string, error) {
	settings, err := readNamed(ctx, conn, "SHOW GLOBAL VARIABLES WHERE Variable_name IN (", mysqlSettings)
	if err != nil {
		return nil, "", err
	}
	engine := EngineMySQL
	if isMariaDB(settings["version"], settings["version_comment"], conn.ServerVersion()) {
		engine = EngineMariaDB
	}
	counters, err := readNamed(ctx, conn, "SHOW GLOBAL STATUS WHERE Variable_name IN (", mysqlCounters)
	if err != nil {
		return nil, engine, err
	}
	// The privilege gate, and the role, in one statement. Without
	// REPLICATION CLIENT the server refuses this outright rather than
	// answering emptily, so unlike PostgreSQL there is no reading here
	// wearing the clothes of a privilege -- but the refusal still has to be
	// told from "this server is not a replica", which is no rows.
	status, err := queryEither(ctx, conn, "SHOW REPLICA STATUS", "SHOW SLAVE STATUS")
	if err != nil {
		return nil, engine, err
	}
	version := settings["version"]
	if version == "" {
		version = conn.ServerVersion()
	}
	cluster := &Cluster{
		Role:             RolePrimary,
		SystemIdentifier: mysqlIdentity(settings, engine),
		Version:          clipName(version),
		ServerVersionNum: mysqlVersionNumber(version),
		Distribution:     clipName(settings["version_comment"]),
		DataDirectory:    clipText(settings["datadir"]),
		ReadOnly:         boolSetting(settings, "read_only"),
		SuperReadOnly:    boolSetting(settings, "super_read_only"),
	}
	membership, err := readMembership(ctx, conn, engine, settings, counters)
	if err != nil {
		return nil, engine, err
	}
	cluster.Membership = membership
	if len(status.Rows) > 0 {
		cluster.Role = RoleStandby
		standby := readMySQLStandby(status, settings, counters, engine, now)
		if err := readUpstreamHeartbeat(ctx, conn, engine, standby); err != nil {
			return nil, engine, err
		}
		cluster.Standby = standby
		return cluster, engine, nil
	}
	primary, err := readMySQLPrimary(ctx, conn, settings, counters, engine)
	if err != nil {
		return nil, engine, err
	}
	cluster.Primary = primary
	return cluster, engine, nil
}

// mysqlIdentity is the server's own identity. MySQL gives a UUID that is
// stable across a rename; MariaDB has no such thing and gives a server id an
// operator sets, which is the identity its own replicas report back.
func mysqlIdentity(settings map[string]string, engine string) string {
	if engine == EngineMySQL {
		if uuid := settings["server_uuid"]; uuid != "" {
			return clipName(uuid)
		}
	}
	return clipName(settings["server_id"])
}

// readMySQLPrimary reads a server nothing is replicating into: what is
// replicating from it, the binary log it writes, and what it promises about a
// commit.
func readMySQLPrimary(ctx context.Context, conn *mysqlConn, settings, counters map[string]string, engine string) (*Primary, error) {
	primary := &Primary{Standbys: []Replica{}, Slots: []Slot{}}
	standbys, reason, err := readConnectedReplicas(ctx, conn, engine, counters)
	if err != nil {
		return nil, err
	}
	primary.Standbys = standbys
	primary.StandbysReason = reason
	log, err := readBinaryLog(ctx, conn, settings)
	if err != nil {
		return nil, err
	}
	primary.BinaryLog = log
	primary.SemiSync = readSemiSyncSource(settings, counters)
	primary.GTID = readServerGTID(settings, engine)
	return primary, nil
}

// readConnectedReplicas is what is replicating from this server, and what is
// not known about that.
//
// The statement that names each replica is the one place where this product
// would have to ask for a privilege it refuses to ask for. Measured on MySQL
// 8.4.13, SHOW REPLICAS is refused to an account with REPLICATION CLIENT and
// needs REPLICATION SLAVE, which is the grant that lets an account stream the
// binary log -- every row of every table, for a monitoring account. On
// MariaDB 11.8.10 SHOW SLAVE HOSTS needs REPLICATION MASTER ADMIN, which is
// an administrative grant. Neither is worth a replica's UUID.
//
// So the statement is tried, because a site that has granted it for its own
// reasons gets the fuller answer, and three weaker readings stand behind it.
// What none of them may do is come back empty: a source with a replica read
// as a source with none is the kind of wrong this product exists to prevent,
// so where the list could not be read the reason travels with it.
func readConnectedReplicas(ctx context.Context, conn *mysqlConn, engine string, counters map[string]string) ([]Replica, string, error) {
	replicas, err := queryEither(ctx, conn, "SHOW REPLICAS", "SHOW SLAVE HOSTS")
	if err == nil {
		return namedReplicas(replicas, engine), "", nil
	}
	if !errIsMySQLPermission(err) {
		return nil, "", err
	}
	if engine == EngineMySQL {
		// The binary log senders, which the documented grant does reach. It
		// says how many replicas are connected and from where, and nothing
		// about which server each one is.
		senders, senderErr := conn.query(ctx, `SELECT PROCESSLIST_USER, PROCESSLIST_HOST
			FROM performance_schema.threads
			WHERE PROCESSLIST_COMMAND IN ('Binlog Dump', 'Binlog Dump GTID')`)
		if senderErr == nil {
			return sendingReplicas(senders, "PROCESSLIST_HOST"),
				"this account may not read SHOW REPLICAS, so each replica is named by where it connects from and not by which server it is", nil
		}
		if !errIsMySQLPermission(senderErr) {
			return nil, "", senderErr
		}
		return nil, "this account may read neither SHOW REPLICAS nor performance_schema.threads, so nothing says what is replicating from this server", nil
	}
	// MariaDB counts its connected replicas in a status variable that needs no
	// privilege at all, which is enough to know the list is not empty even
	// where nothing may say what is in it.
	connected := parseInt64(counters["slaves_connected"])
	senders, senderErr := conn.query(ctx, `SELECT USER, HOST FROM information_schema.PROCESSLIST
		WHERE COMMAND LIKE 'Binlog Dump%'`)
	if senderErr == nil && len(senders.Rows) > 0 {
		return sendingReplicas(senders, "HOST"),
			"this account may not read SHOW SLAVE HOSTS, so each replica is named by where it connects from and not by which server it is", nil
	}
	if connected != nil && *connected > 0 {
		return nil, "the server counts " + strconv.FormatInt(*connected, 10) +
			" connected replicas and this account may read neither SHOW SLAVE HOSTS nor the whole process list, so nothing says which servers they are", nil
	}
	if connected == nil {
		return nil, "this account may not read SHOW SLAVE HOSTS and the server gave no count of connected replicas, so nothing says what is replicating from it", nil
	}
	return []Replica{}, "", nil
}

// namedReplicas reads the statement that names each replica.
func namedReplicas(replicas *resultSet, engine string) []Replica {
	standbys := []Replica{}
	for row := range replicas.Rows {
		if len(standbys) >= MaxStandbys {
			break
		}
		// MySQL leaves Host empty unless report_host is set, so the identity
		// or the port is what names a replica there.
		host := replicas.Text(row, "Host")
		port := replicas.Text(row, "Port")
		identity := replicaIdentity(replicas, row, engine)
		name := host
		if port != "" {
			name = host + ":" + port
		}
		if host == "" && identity != "" {
			name = identity
		}
		standbys = append(standbys, Replica{
			ApplicationName: clipName(name),
			Identifier:      clipName(identity),
			ClientAddress:   clipName(host),
		})
	}
	return standbys
}

// sendingReplicas reads the weaker answer: one row per binary log sender,
// which says a replica is connected and from where, and never which server it
// is. Identifier is left empty for that reason, so nothing downstream can
// mistake an address for an identity.
func sendingReplicas(senders *resultSet, hostColumn string) []Replica {
	standbys := []Replica{}
	for row := range senders.Rows {
		if len(standbys) >= MaxStandbys {
			break
		}
		host, _, _ := strings.Cut(senders.Text(row, hostColumn), ":")
		standbys = append(standbys, Replica{
			ApplicationName: clipName(host),
			ClientAddress:   clipName(host),
		})
	}
	return standbys
}

// replicaIdentity is a replica's identity as its source reports it, in the
// same terms the replica itself reports as its own: a UUID on MySQL, a server
// id on MariaDB.
func replicaIdentity(replicas *resultSet, row int, engine string) string {
	if engine == EngineMySQL {
		if uuid := replicas.Text(row, "Replica_UUID", "Slave_UUID"); uuid != "" {
			return uuid
		}
	}
	return replicas.Text(row, "Server_Id", "Server_id")
}

// readBinaryLog reads the log that makes a point between copies reachable.
//
// Where the files are kept is a question this cannot answer and does not
// pretend to: they are on this server's own disk unless something copies them
// elsewhere, and nothing readable from here says whether anything does.
func readBinaryLog(ctx context.Context, conn *mysqlConn, settings map[string]string) (*BinaryLog, error) {
	log := &BinaryLog{
		Enabled:                   onOff(settings["log_bin"]),
		Format:                    clipName(settings["binlog_format"]),
		RowImage:                  clipName(settings["binlog_row_image"]),
		SyncBinlog:                intSetting(settings, "sync_binlog"),
		InnodbFlushLogAtTrxCommit: intSetting(settings, "innodb_flush_log_at_trx_commit"),
	}
	// Two spellings of the same retention, and nought means "keep them
	// forever" in both -- which is MariaDB's default for expire_logs_days.
	// So Expires is whether the server purges these at all, and a nought is a
	// server that does not, not a server that purges them after no time.
	// Reading it the other way would report a site that keeps every binary
	// log it has ever written as one that throws them away immediately.
	if seconds := intSetting(settings, "binlog_expire_logs_seconds"); seconds != nil {
		log.ExpireSeconds, log.Expires = *seconds, *seconds > 0
	} else if days := intSetting(settings, "expire_logs_days"); days != nil {
		log.ExpireSeconds, log.Expires = *days*24*60*60, *days > 0
	}
	if !log.Enabled {
		return log, nil
	}
	// MySQL 8.4 removed SHOW MASTER STATUS and MariaDB 11.8 never had SHOW
	// BINARY LOG STATUS, so between the two spellings every server in the
	// field is covered. Measured on 8.4.13 and 11.8.10: each takes exactly
	// one of them and refuses the other with a parse error.
	status, err := queryEither(ctx, conn, "SHOW BINARY LOG STATUS", "SHOW MASTER STATUS")
	if err != nil {
		return nil, err
	}
	if len(status.Rows) > 0 {
		log.CurrentFile = clipName(status.Text(0, "File"))
		log.CurrentPosition = parseInt64(status.Text(0, "Position"))
	}
	files, err := conn.query(ctx, "SHOW BINARY LOGS")
	if err != nil {
		return nil, err
	}
	var total int64
	for row := range files.Rows {
		if row == 0 {
			log.OldestFile = clipName(files.Text(row, "Log_name"))
		}
		if size := parseInt64(files.Text(row, "File_size")); size != nil {
			total += *size
		}
	}
	log.Files = len(files.Rows)
	if log.Files > 0 {
		log.TotalBytes = &total
	}
	return log, nil
}

// readSemiSyncSource reads whether this source waits for a replica before
// telling a client a commit happened, and under what conditions it stops.
// Nil where the server has no such settings at all, which is a server that
// cannot wait rather than one that is not waiting.
func readSemiSyncSource(settings, counters map[string]string) *SemiSync {
	enabled, haveEnabled := eitherSetting(settings, "rpl_semi_sync_source_enabled", "rpl_semi_sync_master_enabled")
	if !haveEnabled {
		return nil
	}
	status, _ := eitherSetting(counters, "Rpl_semi_sync_source_status", "Rpl_semi_sync_master_status")
	semi := &SemiSync{Enabled: onOff(enabled), Status: onOff(status)}
	if point, ok := eitherSetting(settings, "rpl_semi_sync_source_wait_point", "rpl_semi_sync_master_wait_point"); ok {
		semi.WaitPoint = clipName(point)
	}
	if timeout, ok := eitherSetting(settings, "rpl_semi_sync_source_timeout", "rpl_semi_sync_master_timeout"); ok {
		semi.TimeoutMS = parseInt64(timeout)
	}
	if wait, ok := eitherSetting(settings, "rpl_semi_sync_source_wait_no_replica", "rpl_semi_sync_master_wait_no_slave"); ok {
		value := onOff(wait)
		semi.WaitNoReplica = &value
	}
	if clients, ok := eitherSetting(counters, "Rpl_semi_sync_source_clients", "Rpl_semi_sync_master_clients"); ok {
		semi.Clients = parseInt64(clients)
	}
	return semi
}

// readServerGTID is this server's own identifier state. MySQL can have it
// switched off, and a server with it off can only be followed by a file name
// and an offset; MariaDB always carries identifiers and has no such setting,
// which is why Known says whether the setting exists rather than what it is.
func readServerGTID(settings map[string]string, engine string) *GTID {
	if engine == EngineMariaDB {
		set := settings["gtid_current_pos"]
		if set == "" {
			set = settings["gtid_binlog_pos"]
		}
		return describeGTIDSet(set, false, "")
	}
	mode, known := settings["gtid_mode"]
	return describeGTIDSet(settings["gtid_executed"], known, mode)
}

// readMySQLStandby reads a replica's own view of how far behind it is. It
// reads SHOW REPLICA STATUS by column name throughout: the names changed with
// MySQL 8.0.22 and MariaDB 10.5, both spellings are still in the field, and a
// reader by position would read one column as another on the wrong version.
func readMySQLStandby(status *resultSet, settings, counters map[string]string, engine string, now time.Time) *Standby {
	ioThread := status.Text(0, "Replica_IO_Running", "Slave_IO_Running")
	sqlThread := status.Text(0, "Replica_SQL_Running", "Slave_SQL_Running")
	applier := &Applier{
		SourceIdentifier:   clipName(sourceIdentity(status, engine)),
		IOThread:           clipName(ioThread),
		SQLThread:          clipName(sqlThread),
		ReadFile:           clipName(status.Text(0, "Source_Log_File", "Master_Log_File")),
		ReadPosition:       parseInt64(status.Text(0, "Read_Source_Log_Pos", "Read_Master_Log_Pos")),
		AppliedFile:        clipName(status.Text(0, "Relay_Source_Log_File", "Relay_Master_Log_File")),
		AppliedPosition:    parseInt64(status.Text(0, "Exec_Source_Log_Pos", "Exec_Master_Log_Pos")),
		SecondsBehind:      parseInt64Pointer(status.Column(0, "Seconds_Behind_Source", "Seconds_Behind_Master")),
		LastIOErrorNumber:  int64Value(parseInt64(status.Text(0, "Last_IO_Errno"))),
		LastIOError:        clipText(withoutCredentials(status.Text(0, "Last_IO_Error"))),
		LastSQLErrorNumber: int64Value(parseInt64(status.Text(0, "Last_SQL_Errno"))),
		LastSQLError:       clipText(withoutCredentials(status.Text(0, "Last_SQL_Error"))),
		AutoPosition:       followsIdentifiers(status, engine),
	}
	if delay := parseInt64(status.Text(0, "SQL_Delay")); delay != nil {
		applier.DelaySeconds = *delay
	}
	applier.RemainingDelaySeconds = parseInt64Pointer(status.Column(0, "SQL_Remaining_Delay"))
	if replica, ok := eitherSetting(counters, "Rpl_semi_sync_replica_status", "Rpl_semi_sync_slave_status"); ok {
		value := onOff(replica)
		applier.SemiSync = &value
	}
	received, applied := replicaGTIDSets(status, settings, engine)
	applier.Received = received
	applier.Applied = applied
	if received != nil && applied != nil {
		if pending, ok := gtidTransactionsPending(received.Set, applied.Set); ok && !received.SetTruncated && !applied.SetTruncated {
			applier.PendingTransactions = &pending
		}
	}
	standby := &Standby{
		// A replica that is not applying is paused in the one sense this
		// report has a field for: nothing it has received is being written.
		// The word the server used is on Applier.SQLThread beside it, because
		// "No" and "No, and here is the error" are the same pause and
		// different problems.
		ReplayPaused: sqlThread != "" && !strings.EqualFold(sqlThread, "Yes"),
		Applier:      applier,
		Upstream: Upstream{
			// A replica with no source configured reports no host. It is not
			// reading primary_conninfo, which would carry a password: the
			// host and the port are their own columns and the password is in
			// a table this agent never selects.
			Configured: status.Text(0, "Source_Host", "Master_Host") != "",
			Connected:  strings.EqualFold(ioThread, "Yes"),
			Status:     clipName(ioThread),
			SenderHost: clipName(status.Text(0, "Source_Host", "Master_Host")),
			SenderPort: int(int64Value(parseInt64(status.Text(0, "Source_Port", "Master_Port")))),
		},
	}
	// The byte figures are in the source's own coordinates, so they can be
	// subtracted only while the file names agree. Where they do not, nothing
	// here knows how many bytes the files between them hold, and a figure
	// would be invented rather than measured.
	if applier.ReadFile != "" && applier.ReadFile == applier.AppliedFile &&
		applier.ReadPosition != nil && applier.AppliedPosition != nil {
		pending := *applier.ReadPosition - *applier.AppliedPosition
		standby.PendingReplayBytes = &pending
	}
	return standby
}

// readUpstreamHeartbeat reads when this replica last heard from its source.
//
// It is the single most valuable reading on a replica and only MySQL has it.
// A replica whose source has been black-holed keeps its receiving thread
// marked Yes until slave_net_timeout elapses, which is a minute by default,
// so for that minute a cut-off replica reads exactly like a current one --
// the same hazard the PostgreSQL reader answers with
// pg_stat_wal_receiver.last_msg_receipt_time. A heartbeat received proves the
// source was alive at that moment, and nothing else here does.
//
// MariaDB has no performance_schema.replication_connection_status at all,
// measured on 11.8.10, and counts heartbeats without timing them. So a
// MariaDB replica has nothing that places its recovery point in time on its
// own, and the only fix is to declare its source as well, where the two
// readings together place it. That limit is this engine's and it is stated
// rather than papered over.
func readUpstreamHeartbeat(ctx context.Context, conn *mysqlConn, engine string, standby *Standby) error {
	if engine != EngineMySQL {
		return nil
	}
	// The timestamp is selected as a count of seconds rather than as a time,
	// so that it is the same instant whatever time zone the session is in.
	connection, err := conn.query(ctx, `SELECT SERVICE_STATE,
		COUNT_RECEIVED_HEARTBEATS,
		UNIX_TIMESTAMP(LAST_HEARTBEAT_TIMESTAMP),
		RECEIVED_TRANSACTION_SET
		FROM performance_schema.replication_connection_status`)
	if err != nil {
		var fail mysqlError
		if errors.As(err, &fail) && fail.Code == errNoSuchTable {
			return nil // a build without the table, which is not a failure to read
		}
		return err
	}
	if len(connection.Rows) == 0 {
		return nil
	}
	if at := epochSeconds(connection.Text(0, "UNIX_TIMESTAMP(LAST_HEARTBEAT_TIMESTAMP)")); at != nil {
		standby.Upstream.LastMessageReceiptAt = at
		standby.Upstream.LatestEndAt = at
	}
	// SERVICE_STATE is the receiving thread as the server's own instrument
	// sees it, which is the same fact Replica_IO_Running gives and is read
	// beside it rather than instead: the two disagreeing is worth seeing.
	if state := connection.Text(0, "SERVICE_STATE"); state != "" && !strings.EqualFold(state, "ON") {
		standby.Upstream.Connected = false
	}
	if received := connection.Text(0, "RECEIVED_TRANSACTION_SET"); received != "" && standby.Applier != nil {
		standby.Applier.Received = describeGTIDSet(received, standby.Applier.Received != nil && standby.Applier.Received.Known, "")
		if standby.Applier.Applied != nil {
			if pending, ok := gtidTransactionsPending(received, standby.Applier.Applied.Set); ok && !standby.Applier.Applied.SetTruncated {
				standby.Applier.PendingTransactions = &pending
			}
		}
	}
	return nil
}

// epochSeconds reads a time selected as a count of seconds. Nought is the
// server's own stand-in for "no such time" on these engines, whose zero date
// converts to it, so nought is nil and never 1970.
func epochSeconds(value string) *time.Time {
	seconds := parseInt64(value)
	if seconds == nil || *seconds <= 0 {
		return nil
	}
	at := time.Unix(*seconds, 0).UTC()
	return &at
}

// credentialMarker stands in for an account name taken out of a server's own
// error text.
const credentialMarker = "[account]"

// withoutCredentials takes the replication account out of a server's error
// message.
//
// Source_User is dropped from every reading on purpose, and then a replica
// that cannot connect hands the same name straight back inside its error
// text. Both engines write the account into Last_IO_Error whenever a
// connection is refused, which is the commonest reason a replica is broken
// and so the commonest reading this product will ever take:
//
//	error connecting to master 'kvrepl@127.0.0.1:36989' - retry-time: 60 ...
//	message: Access denied for user 'kvrepl'@'localhost' (using password: YES)
//
// The message is the server's own prose and there is no grammar to parse, so
// this does not try to understand it: every whitespace-separated word holding
// an @ goes, whatever shape it is in. That covers 'user'@'host', user@host,
// user@host:port and anything else either engine grows later, and the cost of
// being wrong is a lost hostname in a sentence that still names the error. A
// scrubber that understood only the two shapes above would leak the third.
//
// What is deliberately kept: the error number, the rest of the sentence, and
// "using password: YES". The last is not a credential -- it is the fact that
// one was offered -- and it is often the only clue which of two
// misconfigurations this is.
func withoutCredentials(message string) string {
	if !strings.Contains(message, "@") {
		return message
	}
	words := strings.Fields(message)
	for i, word := range words {
		if !strings.Contains(word, "@") {
			continue
		}
		// Punctuation that closes a clause belongs to the sentence rather
		// than to the name, so it is put back: "'a'@'b'," keeps its comma and
		// the reading still reads as a sentence.
		words[i] = credentialMarker + trailingPunctuation(word)
	}
	return strings.Join(words, " ")
}

// trailingPunctuation is the run of sentence punctuation a word ends with. A
// quote is not in the set: a name ends in one and the sentence does not.
func trailingPunctuation(word string) string {
	cut := len(word)
	for cut > 0 && strings.ContainsRune(",.;:)]", rune(word[cut-1])) {
		cut--
	}
	return word[cut:]
}

// followsIdentifiers is whether this replica follows global transaction
// identifiers rather than a file name and an offset, which is what lets it be
// pointed at another source without being rebuilt.
//
// The two engines answer in different vocabularies and only one of them is a
// boolean. MySQL's Auto_Position is 1 or 0. MariaDB's Using_Gtid is No,
// Slave_Pos or Current_Pos, measured on 11.8.10, so reading it as a boolean
// makes every MariaDB replica in the field report that it does not follow
// identifiers -- which is the opposite of the truth for the two values that
// are not No.
func followsIdentifiers(status *resultSet, engine string) bool {
	if engine == EngineMySQL {
		return onOff(status.Text(0, "Auto_Position"))
	}
	using := strings.TrimSpace(status.Text(0, "Using_Gtid"))
	return using != "" && !strings.EqualFold(using, "No")
}

// sourceIdentity is the server a replica believes it follows, in the same
// terms that server reports as its own.
func sourceIdentity(status *resultSet, engine string) string {
	if engine == EngineMySQL {
		if uuid := status.Text(0, "Source_UUID", "Master_UUID"); uuid != "" {
			return uuid
		}
	}
	return status.Text(0, "Source_Server_Id", "Master_Server_Id")
}

// replicaGTIDSets are what this replica has taken from its source and what it
// has run. The two engines keep them in different places and the sets are
// read from wherever that is; where either is absent the pair is nil, because
// a difference taken against a set nobody reported is not a measurement.
func replicaGTIDSets(status *resultSet, settings map[string]string, engine string) (*GTID, *GTID) {
	if engine == EngineMariaDB {
		received := status.Text(0, "Gtid_IO_Pos")
		applied := settings["gtid_slave_pos"]
		if received == "" && applied == "" {
			return nil, nil
		}
		return describeGTIDSet(received, false, ""), describeGTIDSet(applied, false, "")
	}
	received := status.Text(0, "Retrieved_Gtid_Set")
	applied := status.Text(0, "Executed_Gtid_Set")
	if applied == "" {
		applied = settings["gtid_executed"]
	}
	mode, known := settings["gtid_mode"]
	if received == "" && applied == "" {
		return nil, nil
	}
	return describeGTIDSet(received, known, mode), describeGTIDSet(applied, known, mode)
}

// The replication technologies a Membership names. They live here rather than
// beside Membership in report.go because this is the only reader that writes
// them: no other engine has either.
const (
	GroupReplication = "group-replication"
	GaleraCluster    = "galera"
)

// readMembership asks whether this server is in a Group Replication group or
// a Galera cluster. A member of either replicates whether or not it has a
// replica thread, so a membership that could not be read is reported as
// unread rather than left out: read as absent it would make a cluster member
// look like a server nobody replicates, which is the opposite of the truth.
func readMembership(ctx context.Context, conn *mysqlConn, engine string, settings, counters map[string]string) (*Membership, error) {
	if engine == EngineMariaDB {
		if !onOff(settings["wsrep_on"]) {
			return nil, nil
		}
		// wsrep_cluster_size is how many nodes this one can see, not how many
		// the cluster has. A node partitioned off a three-node cluster
		// reports 1 and is not wrong: one is what it can see. So it is
		// reported as the members that are online and the total is left
		// unsaid, because nothing this node can read knows it.
		online := parseInt64(counters["wsrep_cluster_size"])
		// Accepting writes takes both: Galera is multi-primary, so every
		// synced node in the primary component takes writes, and a node in a
		// non-Primary component refuses everything. wsrep_ready alone would
		// call a partitioned node a writer.
		writes := onOff(counters["wsrep_ready"]) &&
			strings.EqualFold(strings.TrimSpace(counters["wsrep_cluster_status"]), "Primary")
		return &Membership{
			Technology: GaleraCluster, Readable: true,
			State:         clipName(counters["wsrep_local_state_comment"]),
			MembersOnline: online,
			Primary:       &writes,
		}, nil
	}
	group, err := conn.query(ctx, `SELECT MEMBER_STATE, MEMBER_ROLE, MEMBER_ID
		FROM performance_schema.replication_group_members`)
	if err != nil {
		if errIsMySQLPermission(err) {
			// The account may not read the group. Saying so is the point: an
			// unread membership is not an absent one.
			return &Membership{Technology: GroupReplication, Readable: false,
				Reason: "this account may not read performance_schema.replication_group_members"}, nil
		}
		var fail mysqlError
		if errors.As(err, &fail) && fail.Code == errNoSuchTable {
			// A server without the plugin has no such table, which is a
			// server that is not in a group.
			return nil, nil
		}
		// Anything else -- a deadline, a dropped connection -- is a reading
		// that did not happen. Returning "not in a group" for it would report
		// a Group Replication member as a server nobody replicates, which is
		// the one answer this reading exists to prevent.
		return nil, err
	}
	if len(group.Rows) == 0 {
		return nil, nil
	}
	online := int64(0)
	state, primary := "", false
	for row := range group.Rows {
		if strings.EqualFold(group.Text(row, "MEMBER_STATE"), "ONLINE") {
			online++
		}
		if group.Text(row, "MEMBER_ID") == settings["server_uuid"] {
			state = group.Text(row, "MEMBER_STATE")
			primary = strings.EqualFold(group.Text(row, "MEMBER_ROLE"), "PRIMARY")
		}
	}
	members := int64(len(group.Rows))
	return &Membership{
		Technology: GroupReplication, Readable: true,
		State: clipName(state), Members: &members, MembersOnline: &online, Primary: &primary,
	}, nil
}

// readNamed runs one SHOW with an allowlist of names and gives back what the
// server answered, keyed by name. A name the server does not have is simply
// absent, which is how one reader serves two engines whose settings do not
// agree: a reading asks for every spelling it knows and judges from what came
// back.
func readNamed(ctx context.Context, conn *mysqlConn, prefix string, names []string) (map[string]string, error) {
	var statement strings.Builder
	statement.WriteString(prefix)
	for i, name := range names {
		if i > 0 {
			statement.WriteString(",")
		}
		statement.WriteString("'")
		statement.WriteString(name)
		statement.WriteString("'")
	}
	statement.WriteString(")")
	result, err := conn.query(ctx, statement.String())
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(result.Rows))
	for row := range result.Rows {
		name := result.Text(row, "Variable_name")
		if name == "" {
			continue
		}
		values[strings.ToLower(name)] = result.Text(row, "Value")
	}
	return values, nil
}

// queryEither runs the statement a current server takes, and falls back to
// the older spelling when the server will not parse it.
//
// The alternative was arithmetic on the version string, and it is worse here
// than it is for PostgreSQL. MySQL renamed these statements in 8.0.22 and
// again in 8.4, MariaDB renamed them in 10.5 and 11.4 on a schedule of its
// own, and the forks each follow one of the two at a version number that says
// nothing about which. A fork whose version this agent read wrongly would
// report a whole server as unreadable; a fork whose older spelling works
// reports everything.
func queryEither(ctx context.Context, conn *mysqlConn, modern, legacy string) (*resultSet, error) {
	result, err := conn.query(ctx, modern)
	if err == nil {
		return result, nil
	}
	var fail mysqlError
	if !errors.As(err, &fail) || (fail.Code != errParse && fail.Code != errUnknownStatement) {
		return nil, err
	}
	return conn.query(ctx, legacy)
}

// Server error numbers this reader acts on by number rather than by words.
const (
	errParse            = 1064 // a statement this server's parser does not take
	errUnknownStatement = 1149 // the same, under an older server's number
	errNoSuchTable      = 1146
	errTooManyClients   = 1040
	errShuttingDown     = 1053
	errOfflineMode      = 3032
	errServerGone       = 2006
)

// classifyMySQLError turns a failure into the reason an operator would act
// on. The five it separates are five different jobs: declare the right
// socket, start a database, grant a privilege, change the account's
// authentication, raise a timeout.
func classifyMySQLError(ctx context.Context, err error) (reason, detail string) {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return ReasonTimedOut, "the read did not finish inside its deadline"
	}
	var refusal mysqlRefusal
	if errors.As(err, &refusal) {
		return refusal.reason, refusal.detail
	}
	var fail mysqlError
	if errors.As(err, &fail) {
		switch {
		case errIsMySQLPermission(err):
			return ReasonNoPermission, fail.Message
		case fail.Code == errNoSuchTable:
			return ReasonNotConfigured, fail.Message
		case fail.Code == errTooManyClients, fail.Code == errShuttingDown,
			fail.Code == errOfflineMode, fail.Code == errServerGone:
			return ReasonUnreachable, fail.Message
		}
		return ReasonMalformed, fail.Message
	}
	// A declared socket that is not there reads differently from a server
	// that did not answer: one is a path to correct and the other is a
	// database to start.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
		return ReasonMissing, "there is no socket at the declared path"
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return ReasonTimedOut, "the read did not finish inside its deadline"
	}
	return ReasonUnreachable, err.Error()
}

// onOff reads the server's own spelling of a switch. Both engines answer ON,
// OFF, 1 and 0 in different places for the same setting.
func onOff(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "on", "1", "yes", "true":
		return true
	}
	return false
}

func boolSetting(settings map[string]string, name string) *bool {
	value, ok := settings[name]
	if !ok {
		return nil
	}
	set := onOff(value)
	return &set
}

func intSetting(settings map[string]string, name string) *int64 {
	value, ok := settings[name]
	if !ok {
		return nil
	}
	return parseInt64(value)
}

// eitherSetting reads the first of two spellings the server has, and says
// whether it has either. MySQL renamed every semi-synchronous setting in
// 8.0.26 and removed the old names in 8.4; MariaDB still uses the old ones.
func eitherSetting(settings map[string]string, names ...string) (string, bool) {
	for _, name := range names {
		if value, ok := settings[strings.ToLower(name)]; ok {
			return value, true
		}
	}
	return "", false
}

// parseInt64 is nil for anything that will not parse, so a figure the server
// did not give never arrives as 0.
func parseInt64(value string) *int64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
		return &parsed
	}
	if parsed, err := strconv.ParseFloat(value, 64); err == nil {
		rounded := int64(parsed)
		return &rounded
	}
	return nil
}

// parseInt64Pointer keeps NULL apart from a value that will not parse, which
// for Seconds_Behind_Source is the whole question: NULL means a thread is not
// running and 0 means it has applied everything it received.
func parseInt64Pointer(value *string) *int64 {
	if value == nil {
		return nil
	}
	return parseInt64(*value)
}

func int64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

// isMariaDB decides which engine this is. MariaDB writes its name into the
// version string and into version_comment, and so does every build of it;
// nothing else does.
func isMariaDB(version, comment, banner string) bool {
	for _, value := range []string{version, comment, banner} {
		if strings.Contains(strings.ToLower(value), "mariadb") {
			return true
		}
	}
	return false
}

// mysqlVersionNumber is the version as one number, the way PostgreSQL gives
// its own: 8.4.13 is 80413. Nought where the string does not begin with
// three numbers, which is reported as it is rather than guessed at.
func mysqlVersionNumber(version string) int {
	fields := strings.SplitN(strings.TrimSpace(version), ".", 3)
	if len(fields) < 3 {
		return 0
	}
	major, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	minor, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0
	}
	patch := 0
	for i, r := range fields[2] {
		if r < '0' || r > '9' {
			patch, _ = strconv.Atoi(fields[2][:i])
			break
		}
		if i == len(fields[2])-1 {
			patch, _ = strconv.Atoi(fields[2])
		}
	}
	return major*10000 + minor*100 + patch
}
