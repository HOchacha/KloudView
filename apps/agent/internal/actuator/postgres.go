package actuator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Promoting a standby.
//
// This is the action with the worst failure mode in the product. A promote on
// the wrong host makes a second cluster that accepts writes, and from that
// moment two databases diverge and no backup puts them back together. So the
// check is not "does this host answer" but "is this the cluster the procedure
// named, and is it a standby":
//
//   - pg_is_in_recovery() has to be true. A primary is refused, always, with
//     no option anywhere that overrides it.
//   - the cluster's own system identifier has to equal the one the request
//     named. A standby restored from a different backup, a host whose data
//     directory was replaced, a procedure pointed at the wrong node: all of
//     those answer, and all of those have a different identifier.
//   - optionally, how far it has received has to be at or past a floor the
//     request names, so a promote of a standby that is hours behind is a
//     decision somebody made rather than one nobody noticed.
//
// Then pg_promote(), and then waiting until the cluster actually accepts
// writes, because a promote that returned is not a primary that is open.
//
// The power used is a database grant and not operating system power. The
// actuator connects as a declared role and calls pg_promote(); it does not run
// pg_ctl, does not become the postgres user, and does not touch the data
// directory. What the DBA has to do is in docs/actuator.md: create the role,
// grant EXECUTE on pg_promote and on the two pg_control functions, and let it
// in through pg_hba.conf. That is a grant a DBA can read, audit and withdraw,
// which "the helper runs as postgres" is not.

// walLSN is a write-ahead log position as PostgreSQL writes one.
var walLSN = regexp.MustCompile(`^[0-9A-Fa-f]{1,8}/[0-9A-Fa-f]{1,8}$`)

// promoteWait is how long the cluster has to come out of recovery and accept
// writes. pg_promote's own default is 60 seconds; this is the ceiling on the
// whole thing including the open.
const promoteWait = 120 * time.Second

// promoteStatement is the one statement that changes a cluster. It is a
// constant so a test can hold its exact arguments: a zero wait_seconds is an
// error PostgreSQL raises before it looks at anything else, and this is the
// only place the product can get that wrong.
const promoteStatement = `SELECT pg_promote(false, 1)`

// pgStatementTimeout is what the server is told to cut its own queries off at,
// so a wedged cluster is ended by the server that is wedged.
const pgStatementTimeout = 10 * time.Second

// pgSession is one connection to a cluster. An interface so a test drives the
// whole promote -- the refusals, the waiting, the facts -- without a cluster.
type pgSession interface {
	query(ctx context.Context, sql string) ([][]string, error)
	close(ctx context.Context)
}

type pgConnSession struct{ conn *pgconn.PgConn }

// query runs one fixed statement through the extended protocol, which carries
// exactly one statement. No declared value and no request value reaches the
// SQL at all: every statement here is a constant in this file.
func (s pgConnSession) query(ctx context.Context, sql string) ([][]string, error) {
	result := s.conn.ExecParams(ctx, sql, nil, nil, nil, nil).Read()
	if result.Err != nil {
		return nil, result.Err
	}
	rows := make([][]string, 0, len(result.Rows))
	for _, values := range result.Rows {
		row := make([]string, 0, len(values))
		for _, value := range values {
			row = append(row, string(value))
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s pgConnSession) close(ctx context.Context) { _ = s.conn.Close(ctx) }

// dialCluster opens a connection built from the declaration's fields and never
// from a string, so a space or an equals sign in one cannot carry a second
// keyword. The password, when there is one, is read here from a root-owned
// file and never appears in the declaration, in a log line or in an answer.
func dialCluster(ctx context.Context, cluster DeclaredCluster) (pgSession, error) {
	config, err := pgconn.ParseConfig("")
	if err != nil {
		return nil, fmt.Errorf("the driver would not start from an empty configuration: %w", err)
	}
	if cluster.SocketDir != "" {
		config.Host = cluster.SocketDir
	} else {
		config.Host = cluster.Host
	}
	config.Port = uint16(cluster.Port)
	config.User = cluster.User
	config.Database = cluster.Database
	config.ConnectTimeout = pgStatementTimeout
	config.Fallbacks = nil
	config.RuntimeParams = map[string]string{
		"application_name":  "kloudview-actuator",
		"statement_timeout": strconv.FormatInt(pgStatementTimeout.Milliseconds(), 10),
	}
	if cluster.PasswordFile != "" {
		password, err := readPasswordFile(cluster.PasswordFile)
		if err != nil {
			return nil, err
		}
		config.Password = password
	}
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	return pgConnSession{conn: conn}, nil
}

// readPasswordFile reads a password the DBA put on the host. It is held to the
// same rule as the declaration -- root owns it, nobody else may write it --
// and refused otherwise, because a password file the agent account could
// rewrite is a role the agent account controls.
func readPasswordFile(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|0, 0)
	if err != nil {
		return "", fmt.Errorf("the declared password file could not be opened: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", errors.New("the declared password file could not be read")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the declared password file is not a plain file")
	}
	if reason, ok := (Loader{}).checkOwnerAndMode(path, info, false); !ok {
		return "", errors.New(reason)
	}
	raw := make([]byte, 1024)
	n, err := file.Read(raw)
	if err != nil && n == 0 {
		return "", errors.New("the declared password file is empty")
	}
	return strings.TrimRight(string(raw[:n]), "\r\n"), nil
}

// PostgresPromote promotes a declared standby, having proved it is one.
func (h *hostOps) PostgresPromote(ctx context.Context, cluster DeclaredCluster, params PromoteParameters) (map[string]string, error) {
	session, err := h.connect(ctx, cluster)
	if err != nil {
		return nil, refuse("the cluster %s could not be reached as the declared role, so nothing was promoted: %v", cluster.Cluster, err)
	}
	defer session.close(ctx)

	facts := map[string]string{"cluster": cluster.Cluster}

	// Who this host says it is, before anything is asked of it. One statement,
	// so every answer in it describes one moment.
	identity, err := queryOne(ctx, session, `SELECT pg_is_in_recovery()::text,
		(SELECT system_identifier::text FROM pg_control_system()),
		(SELECT timeline_id::text FROM pg_control_checkpoint()),
		current_setting('server_version')`)
	if err != nil {
		return facts, refuse("the cluster %s would not say whether it is a standby, so nothing was promoted: %v", cluster.Cluster, pgReason(err))
	}
	inRecovery := identity[0] == "t" || identity[0] == "true"
	facts["systemIdentifier"] = identity[1]
	facts["timelineBefore"] = identity[2]
	facts["serverVersion"] = identity[3]
	facts["inRecoveryBefore"] = strconv.FormatBool(inRecovery)

	// A primary. There is no flag, no parameter and no declaration entry that
	// gets past this line.
	if !inRecovery {
		facts["outcome"] = "not-promoted"
		return facts, refuse("the cluster %s is not in recovery; it is already accepting writes and this action never promotes a primary", cluster.Cluster)
	}
	if identity[1] != params.SystemIdentifier {
		facts["outcome"] = "not-promoted"
		return facts, refuse("the cluster %s reports system identifier %s and the procedure named %s, so this is not the database the procedure was written for",
			cluster.Cluster, clip(identity[1]), clip(params.SystemIdentifier))
	}

	received, err := queryOne(ctx, session, `SELECT
		coalesce(pg_last_wal_receive_lsn()::text, ''),
		coalesce(pg_last_wal_replay_lsn()::text, '')`)
	if err == nil {
		facts["receiveLsn"] = received[0]
		facts["replayLsn"] = received[1]
	}
	if params.MinReceiveLSN != "" {
		if err != nil {
			facts["outcome"] = "not-promoted"
			return facts, refuse("the procedure asks that %s has received at least %s and the cluster would not say how far it has received: %v",
				cluster.Cluster, params.MinReceiveLSN, pgReason(err))
		}
		ahead, cmpErr := lsnAtLeast(ctx, session, received[0], params.MinReceiveLSN)
		if cmpErr != nil {
			facts["outcome"] = "not-promoted"
			return facts, refuse("how far %s has received could not be compared with %s: %v", cluster.Cluster, params.MinReceiveLSN, pgReason(cmpErr))
		}
		facts["minReceiveLsn"] = params.MinReceiveLSN
		if !ahead {
			facts["outcome"] = "not-promoted"
			return facts, refuse("%s has received to %s, behind the %s the procedure requires, so promoting it now would lose what it has not received",
				cluster.Cluster, orNone(received[0]), params.MinReceiveLSN)
		}
	}

	// pg_promote(wait => false): the wait below is this helper's own, so a
	// cluster that takes longer than pg_promote's default still gets an answer
	// that says how far it got rather than a driver timeout.
	//
	// wait_seconds is 1 and not 0 even though nothing waits on it. PostgreSQL
	// checks the argument before it reads wait, and raises 22003 on zero:
	// "wait_seconds" must not be negative or zero. Measured against a real
	// standby on PostgreSQL 17.2, where pg_promote(false, 0) raised that and
	// left the cluster in recovery; the same check is in 13 through 17.
	if _, err := session.query(ctx, promoteStatement); err != nil {
		facts["outcome"] = "not-promoted"
		return facts, fmt.Errorf("pg_promote was refused on %s: %v", cluster.Cluster, pgReason(err))
	}

	// A promote that returned is not a cluster that is open. What is waited
	// for is a write being accepted, which is the thing the recovery needs.
	deadline := h.now().Add(h.promoteFor)
	for {
		state, err := queryOne(ctx, session, `SELECT pg_is_in_recovery()::text,
			(SELECT timeline_id::text FROM pg_control_checkpoint())`)
		if err == nil && (state[0] == "f" || state[0] == "false") {
			facts["inRecoveryAfter"] = "false"
			facts["timelineAfter"] = state[1]
			break
		}
		if !h.now().Before(deadline) {
			facts["outcome"] = "promote-not-complete"
			facts["inRecoveryAfter"] = "true"
			return facts, fmt.Errorf("%s accepted the promote and was still in recovery %s later, so nobody can yet say it is a primary; it may still come out of recovery on its own",
				cluster.Cluster, h.promoteFor)
		}
		select {
		case <-ctx.Done():
			facts["outcome"] = "promote-not-complete"
			return facts, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

	// And the proof that it takes writes: a position only a primary has, with
	// the name of the log file that position is in.
	//
	// The file's name is where the timeline comes from, because the one in the
	// control file is not the one in force. A promote writes the control file
	// at its next checkpoint, so for the first moments after it the control
	// file still names the old timeline -- which is what this recorded, on the
	// one step there is no way back from: a promote that really moved the
	// cluster to timeline 2 was recorded as having left it on 1. Measured
	// against a real standby. The first eight characters of a log file's name
	// are the timeline in hexadecimal.
	writable, err := queryOne(ctx, session, `SELECT pg_current_wal_lsn()::text,
		pg_walfile_name(pg_current_wal_lsn())`)
	if err != nil {
		facts["outcome"] = "promote-not-complete"
		return facts, fmt.Errorf("%s came out of recovery and would not report a current write position, so nothing proves it accepts writes: %v",
			cluster.Cluster, pgReason(err))
	}
	facts["currentWalLsn"] = writable[0]
	if len(writable) > 1 {
		if timeline, err := walFileTimeline(writable[1]); err == nil {
			facts["timelineAfter"] = timeline
		}
	}
	facts["outcome"] = "promoted"
	return facts, nil
}

// lsnAtLeast asks the server to compare two positions. The comparison is the
// server's own pg_lsn type rather than string arithmetic here: a position is
// two hex halves and comparing them by hand is how an off-by-one becomes a
// promote of a standby that is behind.
//
// The two values are passed as parameters, never formatted into the statement.
func lsnAtLeast(ctx context.Context, session pgSession, have, want string) (bool, error) {
	if !walLSN.MatchString(have) {
		return false, fmt.Errorf("%q is not a write-ahead log position", clip(have))
	}
	if !walLSN.MatchString(want) {
		return false, fmt.Errorf("%q is not a write-ahead log position", clip(want))
	}
	rows, err := session.query(ctx, `SELECT ('`+have+`'::pg_lsn >= '`+want+`'::pg_lsn)::text`)
	if err != nil {
		return false, err
	}
	if len(rows) != 1 || len(rows[0]) != 1 {
		return false, errors.New("the comparison answered with no row")
	}
	return rows[0][0] == "t" || rows[0][0] == "true", nil
}

func queryOne(ctx context.Context, session pgSession, sql string) ([]string, error) {
	rows, err := session.query(ctx, sql)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("a one-row reading answered with %d rows", len(rows))
	}
	return rows[0], nil
}

// pgReason is what a database error is reported as. A permission failure is
// the commonest one here and its fix is a grant, so it says so.
func pgReason(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "42501" {
			return fmt.Sprintf("%s (the declared role needs EXECUTE on pg_promote and on the pg_control functions; see docs/actuator.md)", pgErr.Message)
		}
		return pgErr.Message
	}
	return err.Error()
}

// walFileTimeline reads the timeline out of a write-ahead log file's name. The
// name is 24 hexadecimal characters and the first eight are the timeline, so
// 000000020000000000000003 is timeline 2.
//
// It is the timeline in force at the moment the position was taken, which is
// what a promote has to record. pg_control_checkpoint()'s timeline_id is the
// one in the control file, and the control file is only rewritten at a
// checkpoint.
func walFileTimeline(name string) (string, error) {
	if len(name) != 24 {
		return "", fmt.Errorf("%q is not a write-ahead log file name", clip(name))
	}
	timeline, err := strconv.ParseUint(name[:8], 16, 32)
	if err != nil {
		return "", fmt.Errorf("%q does not begin with a timeline: %v", clip(name), err)
	}
	return strconv.FormatUint(timeline, 10), nil
}
