package actuator

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Starting what a drill restored, and asking it whether the data came back.
//
// A restore that the tool called a success is a directory of files. Whether
// those files are a database that opens, finishes recovery, knows which
// cluster it is a copy of and still holds the rows somebody needs is four
// further questions, and this file is where each is asked of the restored
// cluster itself rather than inferred from the restore's exit status.
//
// The cluster is stopped at the earliest point it is consistent at, read
// there, and only then let out of recovery. Stopping first is what makes the
// point reached readable at all: pg_last_wal_replay_lsn() and
// pg_last_xact_replay_timestamp() answer only while a cluster is in recovery,
// and a cluster that has promoted has thrown both away.

// drillQueryTimeout is what the restored cluster is told to cut its own
// queries off at. A declared check against a table nobody indexed is a slow
// query on a throwaway cluster, and the drill has its own deadline, so this
// is generous.
const drillQueryTimeout = 5 * time.Minute

// drillRecover starts the restored cluster, proves it is the cluster it was
// told to be, and reads the point it reached out of the cluster itself.
func (h *hostOps) drillRecover(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	if !drill.Restores() {
		return nil
	}
	if err := h.startDrillCluster(ctx, drill); err != nil {
		return err
	}
	session, err := h.openDrillCluster(ctx, drill, record)
	if err != nil {
		return err
	}
	defer session.close(ctx)
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckStarted, Target: drill.Stanza, Passed: true,
		Detail: "the restored cluster opened its own socket and answered; that these files are a cluster PostgreSQL will start, not that an application works against it",
	})

	// What the cluster actually is, before anything else is asked of it. A
	// cluster that is not what it was told to be is a failed drill and not a
	// checked one, and it is failed here so that no declared check is ever
	// counted against a cluster that might have been production's.
	if err := h.proveDrillIsolated(ctx, session, drill, record); err != nil {
		return err
	}

	identity, err := queryOne(ctx, session, `SELECT pg_is_in_recovery()::text,
		(SELECT system_identifier::text FROM pg_control_system()),
		current_setting('server_version'),
		coalesce(pg_get_wal_replay_pause_state(), '')`)
	if err != nil {
		return fmt.Errorf("the restored cluster would not say what it is: %v", pgReason(err))
	}
	record.ServerVersion = identity[2]
	record.SystemIdentifier = identity[1]
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckAnswers, Target: drill.Database, Passed: true,
		Detail: "the restored cluster answered a query against " + drill.Database +
			"; that the catalogue and the write-ahead log agree, not that every table in it is sound",
	})
	if identity[1] != drill.SystemIdentifier {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckIdentity, Target: drill.SystemIdentifier, Passed: false,
			Detail: "the restored cluster reports system identifier " + clip(identity[1]) +
				" and the declaration names " + clip(drill.SystemIdentifier) + ", so this is a copy of a different database",
		})
		return fmt.Errorf("the restored cluster is a copy of system identifier %s and this drill is declared for %s, so what came back is not the database this group is protected by",
			clip(identity[1]), clip(drill.SystemIdentifier))
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckIdentity, Target: drill.SystemIdentifier, Passed: true,
		Detail: "the restored cluster's own pg_control_system() matches the identifier this drill is declared for; that this copy is of that cluster, not that it is the newest copy of it",
	})

	// Wait for the recovery to reach the point it was told to stop at. Paused
	// is the one state that answers both questions at once: the recovery got
	// there, and it has not thrown away what places it in time.
	if err := h.waitForDrillPause(ctx, session, drill, identity[3]); err != nil {
		return err
	}
	point, err := queryOne(ctx, session, `SELECT pg_last_wal_replay_lsn()::text,
		coalesce(pg_last_xact_replay_timestamp()::text, '')`)
	if err != nil {
		return fmt.Errorf("the restored cluster would not say what point it reached: %v", pgReason(err))
	}
	record.PointLSN = point[0]
	if point[1] != "" {
		if at, err := time.Parse("2006-01-02 15:04:05.999999-07", point[1]); err == nil {
			utc := at.UTC()
			record.PointAt = &utc
		}
	}
	// What the point is worth, said plainly, because a reader will take it for
	// a recovery point and compare it with the moment the data was lost.
	// pg_last_xact_replay_timestamp() answers with the commit time of the last
	// transaction this recovery replayed, and a backup whose own write-ahead
	// log carries no commit has none: the restore then proves a position and
	// not a moment, and no data loss can be measured against it.
	if record.PointAt != nil {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckPoint, Target: record.PointLSN, Passed: true,
			Detail: "the restored cluster itself reports write-ahead log position " + record.PointLSN +
				" and the commit time of the last transaction it replayed" +
				"; that is the moment a recovery from this copy would reach, so the data written after it is what would be lost",
		})
		return nil
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckPoint, Target: record.PointLSN, Passed: true,
		Detail: "the restored cluster itself reports write-ahead log position " + record.PointLSN +
			" and no commit time, because the write-ahead log this copy carries holds no transaction to take one from" +
			"; the restore proves a position and not a moment, so no data loss can be measured against this drill",
	})
	return nil
}

// proveDrillIsolated reads back every setting the cluster was told to be and
// compares it with what it was told. The command line beats both
// postgresql.conf and postgresql.auto.conf, and the restore brings
// production's postgresql.conf with it -- measured, on a real restore: the
// restored file carried archive_mode = on and production's own archive_command
// pointing at the live repository, and production's port and socket
// directory. A drill that started that file unchanged would push the drill
// cluster's write-ahead log into the real backup repository and fight the live
// cluster for its socket.
func (h *hostOps) proveDrillIsolated(ctx context.Context, session pgSession, drill DeclaredDrill, record *DrillRecord) error {
	names := make([]string, 0, len(drillProvenSettings))
	for _, name := range drillProvenSettings {
		names = append(names, quoteLiteral(name))
	}
	rows, err := session.query(ctx, `SELECT name, setting, source FROM pg_settings
		WHERE name IN (`+strings.Join(names, ", ")+`) ORDER BY name`)
	if err != nil {
		return fmt.Errorf("the restored cluster would not say what it was started with, so nothing proves it is not production's: %v", pgReason(err))
	}
	want := drillWant(drill)
	read := map[string]string{}
	for _, row := range rows {
		if len(row) == 3 {
			read[row[0]] = row[1]
		}
	}
	var wrong []string
	disabled := make([]string, 0, len(drillProvenSettings))
	for _, name := range drillProvenSettings {
		value, ok := read[name]
		if !ok {
			wrong = append(wrong, name+" was not reported at all")
			continue
		}
		if value != want[name] {
			wrong = append(wrong, fmt.Sprintf("%s reads %q and was told %q", name, clip(value), clip(want[name])))
			continue
		}
		disabled = append(disabled, name+"="+orEmptyWord(value))
	}
	// Appended, not assigned: the drill has already recorded what it switched
	// off about the host itself, and overwriting that would quietly drop it.
	record.Disabled = append(record.Disabled, disabled...)
	// What the cluster carries that nothing here can switch off, reported
	// rather than left to be assumed. A subscription's worker cannot start
	// with max_logical_replication_workers at nought, and the subscription is
	// still in the catalogue.
	if rows, err := session.query(ctx, `SELECT count(*)::text FROM pg_subscription`); err == nil && len(rows) == 1 {
		if rows[0][0] != "0" {
			record.Disabled = append(record.Disabled, "subscriptions="+rows[0][0]+" (in the catalogue, no worker allowed to start)")
		}
	}
	if len(wrong) > 0 {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckIsolated, Target: drill.Directory, Passed: false,
			Detail: "the restored cluster is not what it was told to be: " + strings.Join(wrong, "; "),
		})
		return fmt.Errorf("the restored cluster is not isolated from production and was stopped before anything was asked of it: %s", strings.Join(wrong, "; "))
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckIsolated, Target: drill.Directory, Passed: true,
		Detail: "the restored cluster read back every setting it was told, on its own command line: " + strings.Join(disabled, ", ") +
			"; that it listens on nothing, archives nothing, contacts nobody and loads no extension, not that nothing it restored can reach outside this host when somebody connects to it and runs something",
	})
	return nil
}

func orEmptyWord(value string) string {
	if value == "" {
		return "(empty)"
	}
	return value
}

// startDrillCluster runs the restored cluster as a transient systemd service:
// the drill account, the declared share of the host, and every setting that
// keeps it away from production on its own command line.
//
// A service rather than a scope, which is what the restore itself runs in. A
// cluster outlives the request that started it and has to be stoppable by
// something that is not this process -- the next start of this actuator, after
// a host was killed mid-drill, is exactly that case.
func (h *hostOps) startDrillCluster(ctx context.Context, drill DeclaredDrill) error {
	if h.drills.systemdRun == "" {
		return errors.New("this host has no systemd-run, so the restored cluster could not be held to the share of the host the drill declares")
	}
	account, err := user.Lookup(drill.Account)
	if err != nil {
		return fmt.Errorf("there is no account called %q on this host: %w", clip(drill.Account), err)
	}
	args := []string{
		"--quiet", "--collect",
		"--unit=" + h.drillClusterUnit(drill),
		"--uid=" + account.Uid, "--gid=" + account.Gid,
		// A throwaway cluster is shut down the fast way. SIGQUIT is
		// PostgreSQL's immediate shutdown, and nothing here needs the clean
		// one: the whole data directory is removed a moment later. It is also
		// why LimitCORE is in drillUnitProperties.
		"--property=KillSignal=SIGQUIT",
		"--property=TimeoutStopSec=60",
		"--property=Restart=no",
		// And it may not dump core. A service accepts the limit; a scope does
		// not, which is why this is here and not in drillUnitProperties.
		"--property=LimitCORE=0",
	}
	args = append(args, drillUnitProperties(drill.Limits)...)
	args = append(args, "--", drill.PostgresBinary(), "-D", drill.DataDir())
	for _, setting := range drillSettings(drill) {
		args = append(args, "-c", setting)
	}
	if _, err := h.run(ctx, h.drills.systemdRun, args...); err != nil {
		return fmt.Errorf("the restored cluster would not start: %v", err)
	}
	return nil
}

// drillClusterUnit is the transient unit the restored cluster runs as.
func (h *hostOps) drillClusterUnit(drill DeclaredDrill) string {
	return h.drills.unitPrefix + drill.Name + "-cluster"
}

// openDrillCluster waits for the restored cluster to accept a connection on
// its private socket. A cluster replaying a large write-ahead log takes a
// while to accept one, and hot_standby is what lets it accept any at all
// before the recovery ends.
func (h *hostOps) openDrillCluster(ctx context.Context, drill DeclaredDrill, record *DrillRecord) (pgSession, error) {
	deadline := h.now().Add(h.drills.startWait)
	var last error
	for {
		session, err := h.drills.connect(ctx, drill)
		if err == nil {
			return session, nil
		}
		last = err
		if !h.now().Before(deadline) {
			return nil, fmt.Errorf("the restored cluster did not accept a connection on %s within %s, so nothing says these files are a cluster that opens: %v",
				drill.SocketDir(), h.drills.startWait, last)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the drill was stopped while the restored cluster was opening: %w", ctx.Err())
		case <-time.After(drillPoll):
		}
	}
}

// waitForDrillPause waits for the recovery to reach the point it was told to
// stop at. A cluster that came out of recovery on its own has thrown away
// what places the point in time, and one that is still replaying has not got
// there, so both are waited through and neither is read.
func (h *hostOps) waitForDrillPause(ctx context.Context, session pgSession, drill DeclaredDrill, state string) error {
	deadline := h.now().Add(h.drills.recoverWait)
	for {
		switch state {
		case "paused":
			return nil
		case "":
			// Not in recovery at all. The cluster promoted itself, which it
			// does when the backup's own log ends before the target, and the
			// readings that place the point are gone.
			return errors.New("the restored cluster came out of recovery before it reached the point it was told to stop at, so nothing in it says which point it reached")
		}
		if !h.now().Before(deadline) {
			return fmt.Errorf("the restored cluster was still %s after %s, so it has not finished recovering the copy", orNone(state), h.drills.recoverWait)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the drill was stopped while the restored cluster was recovering: %w", ctx.Err())
		case <-time.After(drillPoll):
		}
		row, err := queryOne(ctx, session, `SELECT coalesce(pg_get_wal_replay_pause_state(), '')`)
		if err != nil {
			return fmt.Errorf("the restored cluster stopped answering while it was recovering: %v", pgReason(err))
		}
		state = row[0]
	}
}

// drillChecks asks the declared questions of the restored cluster, and then
// lets it out of recovery and proves it accepts a write.
//
// The declared checks run while the cluster is still paused, which is to say
// read-only. Nothing this product does to a drill cluster writes to it until
// every question about the data has been answered.
func (h *hostOps) drillChecks(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	switch drill.Tool {
	case DrillToolRestic:
		return h.checkResticSample(ctx, drill, record)
	case DrillToolPgBackRest:
	default:
		return nil
	}
	session, err := h.drills.connect(ctx, drill)
	if err != nil {
		return fmt.Errorf("the restored cluster stopped answering before its checks were asked: %v", err)
	}
	defer session.close(ctx)

	for _, check := range drill.Checks {
		if err := h.runDrillCheck(ctx, session, check, record); err != nil {
			return err
		}
	}

	// And then out of recovery. A cluster paused at its target has recovered
	// the copy; one that accepts a write has finished recovering it, which is
	// a different sentence and the one an operator reads as "it came back".
	if _, err := session.query(ctx, `SELECT pg_wal_replay_resume()`); err != nil {
		return fmt.Errorf("the restored cluster would not be let out of recovery: %v", pgReason(err))
	}
	deadline := h.now().Add(h.drills.startWait)
	for {
		state, err := queryOne(ctx, session, `SELECT pg_is_in_recovery()::text`)
		if err == nil && (state[0] == "f" || state[0] == "false") {
			break
		}
		if !h.now().Before(deadline) {
			record.Checks = append(record.Checks, DrillCheckOutcome{
				Check: DrillCheckRecovered, Target: drill.Stanza, Passed: false,
				Detail: "the restored cluster was let out of recovery and was still in it " + h.drills.startWait.String() + " later",
			})
			return errors.New("the restored cluster did not finish recovery, so nothing says a recovery from this copy completes")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the drill was stopped while the restored cluster was finishing recovery: %w", ctx.Err())
		case <-time.After(drillPoll):
		}
	}
	written, err := queryOne(ctx, session, `SELECT pg_current_wal_lsn()::text`)
	if err != nil {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckRecovered, Target: drill.Stanza, Passed: false,
			Detail: "the restored cluster came out of recovery and would not report a write position: " + pgReason(err),
		})
		return errors.New("the restored cluster came out of recovery and nothing proves it accepts writes")
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckRecovered, Target: drill.Stanza, Passed: true,
		Detail: "the restored cluster finished recovery and reports the write position " + written[0] +
			", which only a cluster that is open has; that a recovery from this copy completes, not that it reaches any point later than the copy's own",
	})
	return nil
}

// runDrillCheck asks one declared question. Every statement is built from
// quoted identifiers the declaration already held to a shape, and no value
// out of the data is ever read back: a count and a number of seconds are
// facts about the restore, and the newest row's own timestamp is customer
// data.
func (h *hostOps) runDrillCheck(ctx context.Context, session pgSession, check DeclaredDrillCheck, record *DrillRecord) error {
	target := check.Qualified()
	present, err := queryOne(ctx, session, `SELECT to_regclass(`+quoteLiteral(target)+`) IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("the restored cluster would not say whether %s is there: %v", target, pgReason(err))
	}
	if present[0] != "t" && present[0] != "true" {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckTable, Target: target, Passed: false,
			Detail: "the restored cluster has no " + target + ", so the copy does not hold what this drill was declared to find in it",
		})
		return fmt.Errorf("%s is not in what was restored", target)
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckTable, Target: target, Passed: true,
		Detail: "the restored cluster holds " + target + "; that the relation is there, not that its rows are the ones anybody needs",
	})

	if check.NotEmpty {
		// EXISTS rather than count(*): the question is whether anything is
		// there, and a count of a large table on a throwaway cluster is a
		// table scan nobody asked for.
		rows, err := session.query(ctx, `SELECT EXISTS (SELECT 1 FROM `+quoteIdentifier(check.Schema)+`.`+quoteIdentifier(check.Table)+` LIMIT 1)::text`)
		if err != nil {
			return fmt.Errorf("the restored cluster would not say whether %s holds anything: %v", target, pgReason(err))
		}
		holds := len(rows) == 1 && (rows[0][0] == "t" || rows[0][0] == "true")
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckNotEmpty, Target: target, Passed: holds,
			Detail: checkDetail(holds,
				target+" holds at least one row; that the data came back as well as the schema, not that all of it did",
				target+" is there and empty, which is what a restore of the schema and none of the data looks like"),
		})
		if !holds {
			return fmt.Errorf("%s came back empty", target)
		}
	}

	if check.NewestColumn == "" {
		return nil
	}
	// How old the newest row is, in seconds, asked of the restored cluster
	// against its own clock. The timestamp itself is not read back: a value
	// out of a customer's table is customer data, and the age answers the
	// question.
	rows, err := session.query(ctx, `SELECT coalesce(extract(epoch from (now() - max(`+
		quoteIdentifier(check.NewestColumn)+`)))::bigint, -1)::text FROM `+
		quoteIdentifier(check.Schema)+`.`+quoteIdentifier(check.Table))
	if err != nil {
		return fmt.Errorf("the restored cluster would not say how recent %s.%s is: %v", target, check.NewestColumn, pgReason(err))
	}
	age, parseErr := strconv.ParseInt(rows[0][0], 10, 64)
	switch {
	case parseErr != nil || age < 0:
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckNewestRow, Target: target + "." + check.NewestColumn, Passed: false,
			Detail: "nothing in " + target + " carries a time in " + check.NewestColumn + ", so how recent the restored data is was not read",
		})
		return fmt.Errorf("%s.%s answered no time at all", target, check.NewestColumn)
	case age > int64(check.NewestWithinSeconds):
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckNewestRow, Target: target + "." + check.NewestColumn, Passed: false,
			Detail: fmt.Sprintf("the newest row in %s is %d seconds old and this drill allows %d, so the copy this restore came from is older than the declaration expects",
				target, age, check.NewestWithinSeconds),
		})
		return fmt.Errorf("the newest row in %s is %d seconds old, past the %d this drill allows", target, age, check.NewestWithinSeconds)
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckNewestRow, Target: target + "." + check.NewestColumn, Passed: true,
		Detail: fmt.Sprintf("the newest row in %s is %d seconds old, inside the %d this drill allows; that the copy is recent, not that every row written before it is in the copy",
			target, age, check.NewestWithinSeconds),
	})
	return nil
}

func checkDetail(passed bool, yes, no string) string {
	if passed {
		return yes
	}
	return no
}

// quoteIdentifier and quoteLiteral are the two quotings a statement here
// needs. Every value they are given has already been held to a shape by the
// declaration, so this is the second lock on that door: a reserved word is
// made usable, and a value that got this far wrong is made harmless.
func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func quoteLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}

// dialDrillCluster opens a connection to what a drill restored, over the
// private socket inside the drill directory. The role is the declaration's and
// there is no password anywhere: the drill wrote the cluster a pg_hba.conf
// holding one local line for that role, and the socket is in a directory only
// the drill account and root can enter.
func dialDrillCluster(ctx context.Context, drill DeclaredDrill) (pgSession, error) {
	config, err := pgconn.ParseConfig("")
	if err != nil {
		return nil, fmt.Errorf("the driver would not start from an empty configuration: %w", err)
	}
	config.Host = drill.SocketDir()
	config.Port = uint16(drill.Port)
	config.User = drill.Role
	config.Database = drill.Database
	config.ConnectTimeout = 10 * time.Second
	config.Fallbacks = nil
	config.RuntimeParams = map[string]string{
		"application_name":  "kloudview-drill",
		"statement_timeout": strconv.FormatInt(drillQueryTimeout.Milliseconds(), 10),
		// The session is read-only whatever the cluster is. Every question a
		// drill asks is a read, and a read-only session is the server's own
		// refusal rather than a promise about this product's SQL.
		"default_transaction_read_only": "on",
	}
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	return pgConnSession{conn: conn}, nil
}
