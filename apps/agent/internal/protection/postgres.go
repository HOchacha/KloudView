package protection

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Reading a PostgreSQL cluster, and the two ways it can lie to you.
//
// A role without pg_monitor is not refused. It is answered, and the answer
// looks like a reading. Measured on PostgreSQL 17 against a streaming
// pair, a role with LOGIN and nothing else was answered one row from
// pg_stat_replication carrying the standby's application_name with state,
// sync_state and every LSN NULL; one row of NULLs from
// pg_stat_wal_receiver on the standby; and correct answers from
// pg_control_system() and pg_database_size(), which it may read. So
// without a gate this reader would report a cluster with a complete
// identity, a real size, and a standby whose every figure is absent --
// unreadable wearing the clothes of a reading, which is the one thing a
// disaster recovery product must never produce. The first thing asked is
// therefore whether this role may read the statistics at all, and a role
// that may not makes the whole cluster unreadable for no-permission.
// Nothing is reported from a cluster whose answers cannot be trusted.
//
// A standby cut off from its primary reports nothing left to replay.
// Measured on the same pair with the primary stopped: pending replay bytes
// 0, receive and replay LSNs equal, primary_conninfo still set. Byte
// positions alone cannot tell that from a standby that is perfectly
// current, because in both cases there is nothing waiting. Only
// Upstream.Connected, which is whether pg_stat_wal_receiver has a row,
// separates them, so it is read every time and reported beside the
// positions.
//
// Nothing secret is selected. primary_conninfo holds the replication
// password on most installations, and pg_stat_wal_receiver.conninfo is
// that string as written; this reader asks
// current_setting('primary_conninfo') <> '' instead, which the server
// evaluates and answers with one boolean, so the password never crosses
// the socket. archive_command is read the same way it is reported: not at
// all. Only archive_mode is.

// PostgresReader reads one declared cluster. The zero value connects to
// the real host; Connect and Now are seams for tests.
type PostgresReader struct {
	// Connect opens a connection from a config this package built. Nil
	// means pgconn.
	Connect func(ctx context.Context, config *pgconn.Config) (*pgconn.PgConn, error)
	Now     func() time.Time
}

// statementTimeout is what the server is told to cut its own queries off
// at. It is below the deadline the runner gives, so a query that hangs is
// ended by the server that is hanging rather than left for the context to
// abandon.
const statementTimeout = 5 * time.Second

// ReadDatabase reads one declared cluster. It never returns an error: a
// cluster that could not be read comes back as a Database whose
// Observation says so and whose Cluster is nil, because a half-filled
// cluster would read as a healthy one.
func (r PostgresReader) ReadDatabase(ctx context.Context, declared DeclaredPostgres) Database {
	now := r.now()
	source := postgresSource(declared)
	started := now
	finish := func(state, reason, detail string, cluster *Cluster) Database {
		return Database{
			Observation: Observation{
				Name: declared.Name, Source: source, ObservedAt: now,
				DurationMS: r.now().Sub(started).Milliseconds(),
				State:      state, Reason: reason, Detail: clipText(detail),
			},
			Cluster: cluster,
		}
	}
	config, err := postgresConfig(declared)
	if err != nil {
		return finish(StateUnreadable, ReasonNotConfigured, err.Error(), nil)
	}
	conn, err := r.connect(ctx, config)
	if err != nil {
		reason, detail := classifyPostgresError(ctx, err)
		return finish(StateUnreadable, reason, detail, nil)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	cluster, err := readCluster(ctx, conn, now)
	if err != nil {
		reason, detail := classifyPostgresError(ctx, err)
		return finish(StateUnreadable, reason, detail, nil)
	}
	return finish(StateRead, "", "", cluster)
}

func (r PostgresReader) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r PostgresReader) connect(ctx context.Context, config *pgconn.Config) (*pgconn.PgConn, error) {
	if r.Connect != nil {
		return r.Connect(ctx, config)
	}
	return pgconn.ConnectConfig(ctx, config)
}

// postgresConfig builds the connection from fields, never from a string.
// There is no password: the agent holds no database credential. On the
// local socket the role is authenticated by peer, and over TCP by ident,
// trust or a certificate. Nothing the agent keeps could be stolen from it,
// and nothing it builds could be logged with a secret in it.
//
// default_transaction_read_only is on, so the server itself refuses a
// write on this connection. Read-only is then a property of the session
// and not a promise this package makes about its own SQL.
func postgresConfig(declared DeclaredPostgres) (*pgconn.Config, error) {
	config, err := pgconn.ParseConfig("")
	if err != nil {
		return nil, fmt.Errorf("the driver would not start from an empty configuration: %w", err)
	}
	switch {
	case declared.SocketDir != "":
		if !strings.HasPrefix(declared.SocketDir, "/") {
			return nil, errors.New("the declared socket directory is not an absolute path")
		}
		config.Host = declared.SocketDir
	case declared.Host != "":
		config.Host = declared.Host
	default:
		return nil, errors.New("the declaration names neither a socket directory nor a host")
	}
	port := declared.Port
	if port == 0 {
		port = 5432
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("the declared port is outside 1 to 65535")
	}
	config.Port = uint16(port)
	config.User = declared.User
	config.Database = declared.Database
	config.Password = ""
	config.ConnectTimeout = statementTimeout
	config.RuntimeParams = map[string]string{
		"application_name":              "kloudview-agent",
		"default_transaction_read_only": "on",
		"statement_timeout":             strconv.FormatInt(statementTimeout.Milliseconds(), 10),
	}
	// Fallbacks would try a second address after the first refused, which
	// turns "this socket is not there" into a slower, vaguer failure.
	config.Fallbacks = nil
	return config, nil
}

// postgresSource says where a reading came from in terms an operator can
// act on. The user is in it because the commonest failure is the role, not
// the address. Nothing here is a connection string: there is no password
// to put in one.
func postgresSource(declared DeclaredPostgres) string {
	port := declared.Port
	if port == 0 {
		port = 5432
	}
	where := "tcp:" + declared.Host
	if declared.SocketDir != "" {
		where = "local:" + declared.SocketDir
	}
	source := where + ":" + strconv.Itoa(port)
	if declared.Database != "" {
		source += " db=" + declared.Database
	}
	if declared.User != "" {
		source += " user=" + declared.User
	}
	return source
}

// features are the readings a given server version has. Sites running a
// release that is out of support are exactly the sites that need this
// product, so a cluster missing a column reports everything else rather
// than nothing.
type features struct {
	// walStatus is pg_replication_slots.wal_status and safe_wal_size, from 13.
	walStatus bool
	// pauseState is pg_get_wal_replay_pause_state(), from 14.
	pauseState bool
}

func readCluster(ctx context.Context, conn *pgconn.PgConn, now time.Time) (*Cluster, error) {
	// Who we are and what we may read, before anything that could answer
	// emptily because of a privilege.
	row, err := queryRow(ctx, conn, `SELECT pg_is_in_recovery()::text,
		current_setting('server_version'),
		current_setting('server_version_num'),
		current_database(),
		pg_has_role(current_user, 'pg_monitor', 'USAGE')::text,
		pg_has_role(current_user, 'pg_read_all_stats', 'USAGE')::text,
		current_user`)
	if err != nil {
		return nil, err
	}
	inRecovery := row.boolAt(0)
	versionNum := int(row.intAt(2))
	if !row.boolAt(4) && !row.boolAt(5) {
		// Not an error from the server, which is the whole problem: this
		// role would be answered "no standbys" by a primary that has one.
		return nil, errPermission{fmt.Sprintf("role %q is in neither pg_monitor nor pg_read_all_stats, so the replication statistics answer with absent figures rather than a refusal", clipName(row.textAt(6)))}
	}
	cluster := &Cluster{
		Role: RolePrimary, Version: row.textAt(1), ServerVersionNum: versionNum,
		DatabaseName: row.textAt(3),
	}
	if inRecovery {
		cluster.Role = RoleStandby
	}
	have := features{walStatus: versionNum >= 130000, pauseState: versionNum >= 140000}
	identity, err := queryRow(ctx, conn, `SELECT (SELECT system_identifier::text FROM pg_control_system()),
		(SELECT timeline_id FROM pg_control_checkpoint()),
		pg_database_size(current_database())`)
	if err != nil {
		return nil, err
	}
	cluster.SystemIdentifier = identity.textAt(0)
	cluster.TimelineID = identity.intAt(1)
	cluster.DatabaseSizeBytes = identity.int64At(2)
	if inRecovery {
		standby, err := readStandby(ctx, conn, now, have)
		if err != nil {
			return nil, err
		}
		cluster.Standby = standby
		return cluster, nil
	}
	primary, err := readPrimary(ctx, conn, have)
	if err != nil {
		return nil, err
	}
	cluster.Primary = primary
	return cluster, nil
}

func readPrimary(ctx context.Context, conn *pgconn.PgConn, have features) (*Primary, error) {
	primary := &Primary{Standbys: []Replica{}, Slots: []Slot{}}
	current, err := queryRow(ctx, conn, `SELECT pg_current_wal_lsn()::text`)
	if err != nil {
		return nil, err
	}
	primary.CurrentLSN = current.textAt(0)
	// The byte figures are against the primary's own write position, which
	// is the distance an operator would lose if the primary died now.
	replicas, err := queryRows(ctx, conn, `SELECT application_name,
		coalesce(host(client_addr), ''),
		state,
		sync_state,
		coalesce(sent_lsn::text, ''),
		coalesce(write_lsn::text, ''),
		coalesce(flush_lsn::text, ''),
		coalesce(replay_lsn::text, ''),
		pg_wal_lsn_diff(pg_current_wal_lsn(), sent_lsn),
		pg_wal_lsn_diff(pg_current_wal_lsn(), write_lsn),
		pg_wal_lsn_diff(pg_current_wal_lsn(), flush_lsn),
		pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn),
		extract(epoch from write_lag) * 1000,
		extract(epoch from flush_lag) * 1000,
		extract(epoch from replay_lag) * 1000,
		extract(epoch from reply_time)
		FROM pg_stat_replication ORDER BY application_name, pid LIMIT `+strconv.Itoa(MaxStandbys))
	if err != nil {
		return nil, err
	}
	for _, row := range replicas {
		primary.Standbys = append(primary.Standbys, Replica{
			ApplicationName: clipName(row.textAt(0)), ClientAddress: clipName(row.textAt(1)),
			State: clipName(row.textAt(2)), SyncState: clipName(row.textAt(3)),
			SentLSN: row.textAt(4), WriteLSN: row.textAt(5), FlushLSN: row.textAt(6), ReplayLSN: row.textAt(7),
			SentBehindBytes: row.int64At(8), WriteBehindBytes: row.int64At(9),
			FlushBehindBytes: row.int64At(10), ReplayBehindBytes: row.int64At(11),
			WriteLagMS: row.int64At(12), FlushLagMS: row.int64At(13), ReplayLagMS: row.int64At(14),
			ReplyAt: row.timeAt(15),
		})
	}
	slotColumns := `'', NULL`
	if have.walStatus {
		slotColumns = `coalesce(wal_status, ''), safe_wal_size`
	}
	// A slot nobody is reading still holds WAL, which is how a primary
	// fills its disk weeks after a standby was decommissioned, so an
	// inactive slot is reported with what it is retaining.
	slots, err := queryRows(ctx, conn, `SELECT slot_name, slot_type, active::text, `+slotColumns+`,
		coalesce(restart_lsn::text, ''),
		pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)
		FROM pg_replication_slots ORDER BY slot_name LIMIT `+strconv.Itoa(MaxSlots))
	if err != nil {
		return nil, err
	}
	for _, row := range slots {
		primary.Slots = append(primary.Slots, Slot{
			Name: clipName(row.textAt(0)), Type: clipName(row.textAt(1)), Active: row.boolAt(2),
			WALStatus: clipName(row.textAt(3)), SafeWALSizeBytes: row.int64At(4),
			RestartLSN: row.textAt(5), RetainedBytes: row.int64At(6),
		})
	}
	// archive_command is deliberately absent: on a host backing up to
	// object storage it is the line that holds the repository key.
	archive, err := queryRow(ctx, conn, `SELECT current_setting('archive_mode'),
		archived_count,
		coalesce(last_archived_wal, ''),
		extract(epoch from last_archived_time),
		failed_count,
		coalesce(last_failed_wal, ''),
		extract(epoch from last_failed_time),
		extract(epoch from stats_reset)
		FROM pg_stat_archiver`)
	if err != nil {
		return nil, err
	}
	primary.Archive = Archive{
		Mode: clipName(archive.textAt(0)), ArchivedCount: archive.intAt(1),
		LastArchivedWAL: clipName(archive.textAt(2)), LastArchivedAt: archive.timeAt(3),
		FailedCount: archive.intAt(4), LastFailedWAL: clipName(archive.textAt(5)),
		LastFailedAt: archive.timeAt(6), StatsResetAt: archive.timeAt(7),
	}
	return primary, nil
}

func readStandby(ctx context.Context, conn *pgconn.PgConn, now time.Time, have features) (*Standby, error) {
	pauseState := `''`
	if have.pauseState {
		pauseState = `pg_get_wal_replay_pause_state()`
	}
	row, err := queryRow(ctx, conn, `SELECT coalesce(pg_last_wal_receive_lsn()::text, ''),
		coalesce(pg_last_wal_replay_lsn()::text, ''),
		pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn()),
		pg_is_wal_replay_paused()::text,
		`+pauseState+`,
		extract(epoch from pg_last_xact_replay_timestamp()),
		(current_setting('primary_conninfo') <> '')::text`)
	if err != nil {
		return nil, err
	}
	standby := &Standby{
		ReceiveLSN: row.textAt(0), ReplayLSN: row.textAt(1),
		// This can be negative for a moment after a standby starts: recovery
		// replays the WAL already on its disk before the receiver has written
		// anything, so replay runs ahead of receive. Measured at 0/14F17C8
		// replayed against 0/1000000 received on a freshly started standby.
		// It is reported as it is, because inventing a floor would hide that
		// the receiver has not started.
		PendingReplayBytes: row.int64At(2),
		ReplayPaused:       row.boolAt(3),
		ReplayPausedState:  clipName(row.textAt(4)),
		Upstream:           Upstream{Configured: row.boolAt(6)},
	}
	if at := row.timeAt(5); at != nil {
		standby.LastTransactionReplayAt = at
		age := now.Sub(*at).Milliseconds()
		standby.LastTransactionReplayAgeMS = &age
	}
	receiver, err := queryRows(ctx, conn, `SELECT status,
		coalesce(sender_host, ''),
		coalesce(sender_port, 0),
		coalesce(slot_name, ''),
		coalesce(latest_end_lsn::text, ''),
		extract(epoch from latest_end_time),
		extract(epoch from last_msg_send_time),
		extract(epoch from last_msg_receipt_time)
		FROM pg_stat_wal_receiver LIMIT 1`)
	if err != nil {
		return nil, err
	}
	// No row is no receiver process, which is the only reading that tells a
	// standby cut off from its primary from one that is current.
	if len(receiver) == 1 {
		row := receiver[0]
		standby.Upstream.Connected = true
		standby.Upstream.Status = clipName(row.textAt(0))
		standby.Upstream.SenderHost = clipName(row.textAt(1))
		standby.Upstream.SenderPort = int(row.intAt(2))
		standby.Upstream.SlotName = clipName(row.textAt(3))
		standby.Upstream.LatestEndLSN = row.textAt(4)
		standby.Upstream.LatestEndAt = row.timeAt(5)
		standby.Upstream.LastMessageSendAt = row.timeAt(6)
		standby.Upstream.LastMessageReceiptAt = row.timeAt(7)
	}
	return standby, nil
}

// errPermission is a cluster this role must not be believed about, as
// opposed to one the server refused outright.
type errPermission struct{ detail string }

func (e errPermission) Error() string { return e.detail }

// classifyPostgresError turns a driver or server failure into the reason
// an operator would act on. The four it separates are four different jobs:
// install a package, grant a role, start a database, raise a timeout. The
// detail is the server's own words with no connection string in it; pgconn
// puts the user and database in its message but never the password, and
// the reader builds no DSN string that could carry one.
func classifyPostgresError(ctx context.Context, err error) (reason, detail string) {
	var denied errPermission
	if errors.As(err, &denied) {
		return ReasonNoPermission, denied.detail
	}
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimedOut, "the read did not finish inside its deadline"
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28000", "28P01", "42501":
			return ReasonNoPermission, pgErr.Message
		case "3D000":
			return ReasonNotConfigured, pgErr.Message
		case "57P03", "53300", "08006", "08001", "08004":
			return ReasonUnreachable, pgErr.Message
		case "57014":
			return ReasonTimedOut, pgErr.Message
		}
		return ReasonMalformed, pgErr.Message
	}
	return ReasonUnreachable, err.Error()
}

// row is one row of text values, with nil for SQL NULL. Everything is read
// as text on purpose: the queries are fixed and the fields few, so there
// is nothing for a type registry to do, and a value that will not parse
// becomes nil rather than a zero that reads as a measurement.
type row [][]byte

func (r row) textAt(i int) string {
	if i >= len(r) || r[i] == nil {
		return ""
	}
	return string(r[i])
}

func (r row) boolAt(i int) bool { return r.textAt(i) == "t" || r.textAt(i) == "true" }

// intAt is for a counter the server always has a value for.
func (r row) intAt(i int) int64 {
	if value := r.int64At(i); value != nil {
		return *value
	}
	return 0
}

// int64At is nil for NULL and for anything that will not parse, so a lag
// the server did not report never arrives as 0.
func (r row) int64At(i int) *int64 {
	text := r.textAt(i)
	if i >= len(r) || r[i] == nil || text == "" {
		return nil
	}
	if value, err := strconv.ParseInt(text, 10, 64); err == nil {
		return &value
	}
	// Numeric and double precision come back with a fraction; a byte count
	// or a millisecond rounds to the nearest whole one.
	if value, err := strconv.ParseFloat(text, 64); err == nil {
		rounded := int64(value)
		return &rounded
	}
	return nil
}

// timeAt reads a timestamp selected as extract(epoch from ...), which is
// the same instant in every DateStyle and every session time zone. A NULL
// is nil: a standby that has replayed no transaction has no such time, and
// that is not the same as one whose last transaction was long ago.
func (r row) timeAt(i int) *time.Time {
	text := r.textAt(i)
	if text == "" {
		return nil
	}
	seconds, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil
	}
	at := time.Unix(int64(seconds), int64((seconds-float64(int64(seconds)))*1e9)).UTC()
	return &at
}

// queryRows runs one fixed statement through the extended protocol, which
// carries exactly one statement: nothing here can be made to run a second
// one, whatever a declaration says, because no declared value reaches the
// SQL at all.
func queryRows(ctx context.Context, conn *pgconn.PgConn, sql string) ([]row, error) {
	result := conn.ExecParams(ctx, sql, nil, nil, nil, nil).Read()
	if result.Err != nil {
		return nil, result.Err
	}
	rows := make([]row, 0, len(result.Rows))
	for _, values := range result.Rows {
		rows = append(rows, row(values))
	}
	return rows, nil
}

func queryRow(ctx context.Context, conn *pgconn.PgConn, sql string) (row, error) {
	rows, err := queryRows(ctx, conn, sql)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("a one-row reading answered with %d rows", len(rows))
	}
	return rows[0], nil
}

func clipName(value string) string { return clip(value, MaxNameChars) }

func clipText(value string) string { return clip(value, MaxTextChars) }

// clip bounds what a database or a tool wrote before it is reported. The
// values are mostly short, but an error message is whatever the server
// felt like saying and the report has a size to keep.
func clip(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		return r
	}, value)
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}
