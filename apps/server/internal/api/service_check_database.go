package api

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Whether a database would accept a write, asked without writing.
//
// A write would be a change this product made to a bank's data to satisfy its
// own curiosity. On a disaster day it would be worse than that: the server
// being checked may be the one that is about to be declared dead, and a write
// to it is a write to the copy that is being abandoned, or a second writer
// against a database another node is also writing. So this asks the server
// what it would do and writes down exactly what the answer covers.
//
// On PostgreSQL the two readings that decide it are pg_is_in_recovery(), which
// is false only on a primary, and transaction_read_only, which is off only
// where the session may write. Neither needs any privilege beyond connecting,
// which is why the account this check uses should have nothing else: a
// credential that can write to a bank's database is a much larger thing to
// hold than one that can ask two settings.
//
// The authentication shapes, in the order to prefer them:
//
//  1. the database's own host-based rules. The credential names a user and no
//     secret at all, and pg_hba.conf decides, by this server's address, whether
//     it may connect. Nothing this server holds can be stolen from it.
//  2. a client certificate from the credential directory, for pg_hba.conf's
//     "cert" method. Still no password.
//  3. a password. Allowed, and refused outright over a connection with no TLS.
//
// MySQL is a kind an operator may write down and this server cannot yet read;
// see readMySQLCheck.

// postgresReadings is the one query a PostgreSQL check runs. Every column is
// cast to text so the reading is the server's own words, and so that a fake in
// a test and a real PostgreSQL answer in exactly the same shape.
//
// The session is deliberately not set read-only. Doing that would make
// transaction_read_only report "on" and the check would answer that every
// primary refuses writes, which is the kind of bug that reads as working.
const postgresReadings = `select pg_is_in_recovery()::text, current_setting('transaction_read_only'), current_setting('server_version')`

func (s *Server) readPostgreSQLCheck(ctx context.Context, check domain.ServiceCheck, result domain.ServiceCheckResult, timeout time.Duration) domain.ServiceCheckResult {
	config, err := s.postgresConfig(check, timeout)
	if err != nil {
		return finish(result, fmt.Sprintf("%s was not asked: %v", result.Target, err))
	}
	connection, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return finish(result, databaseFailure(result.Target, check, timeout, err, &result, config.User))
	}
	defer func() {
		// A check is one question and the connection goes. A kept connection
		// to a database that is coming back is a connection it is paying for.
		closing, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = connection.Close(closing)
	}()

	var inRecovery, readOnly, version string
	if err := connection.QueryRow(ctx, postgresReadings).Scan(&inRecovery, &readOnly, &version); err != nil {
		return finish(result, databaseFailure(result.Target, check, timeout, err, &result, config.User))
	}
	result.Readings = append(result.Readings,
		domain.ServiceCheckReading{Name: "inRecovery", Value: inRecovery},
		domain.ServiceCheckReading{Name: "transactionReadOnly", Value: readOnly},
		domain.ServiceCheckReading{Name: "serverVersion", Value: version},
	)
	result.NotProven = databaseNotProven(check, result.NotProven)
	answered := fmt.Sprintf("PostgreSQL %s at %s answered", version, result.Target)
	if inRecovery == "true" {
		result.Outcome = domain.ServiceCheckNotAsExpected
		result.Proven = append(result.Proven, answered+" and reports that it is in recovery, so it is a standby and a write would be refused")
		return finish(result, answered+", and it is in recovery: it is a standby, so a write would be refused")
	}
	if !strings.EqualFold(readOnly, "off") {
		result.Outcome = domain.ServiceCheckNotAsExpected
		result.Proven = append(result.Proven, answered+fmt.Sprintf(" and reports transaction_read_only = %s, so a write would be refused", readOnly))
		return finish(result, answered+fmt.Sprintf(", and its sessions are read-only (transaction_read_only is %s), so a write would be refused", readOnly))
	}
	result.Outcome = domain.ServiceCheckAnswered
	result.Proven = append(result.Proven,
		fmt.Sprintf("this server connected to PostgreSQL %s at %s, authenticated, and ran one read", version, result.Target),
		"the session it was given is not in recovery and is not read-only, so a write in that session would not be refused for either of those two reasons")
	if trusted := trustProof(check.Database.Trust); trusted != "" {
		result.Proven = append(result.Proven, trusted)
	}
	return finish(result, answered+" as a primary whose sessions are not read-only")
}

// postgresConfig is the connection this check makes: the guard's own
// resolution and dialling, the trust the declaration named, and nothing from
// this host's environment.
func (s *Server) postgresConfig(check domain.ServiceCheck, timeout time.Duration) (*pgx.ConnConfig, error) {
	login, err := s.credentials.fields(check.Database.CredentialRef, []string{"username"}, []string{"password"})
	if err != nil {
		return nil, err
	}
	// An empty DSN, so nothing is read from a connection string, and then
	// every field set by hand. The libpq environment variables this host may
	// carry -- PGHOST, PGUSER, PGPASSWORD -- would otherwise decide where this
	// server connected and with what, which is not something a check's
	// declaration should be able to lose an argument with.
	config, err := pgx.ParseConfig("")
	if err != nil {
		return nil, fmt.Errorf("this server could not build a PostgreSQL connection: %w", err)
	}
	config.Host, config.Port = check.Address, uint16(check.Port)
	config.Database = check.Database.Database
	config.User, config.Password = login["username"], login["password"]
	config.ConnectTimeout = timeout
	config.RuntimeParams = map[string]string{"application_name": "kloudview-service-check"}
	// No second address nobody vetted: a fallback is another host and another
	// trust, tried when the first fails.
	config.Fallbacks = nil
	// One round trip, and no statement left behind on a server that is
	// recovering.
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	config.StatementCacheCapacity, config.DescriptionCacheCapacity = 0, 0
	// The guard resolves, and the guard dials the address it checked.
	config.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
		addresses, err := s.outbound.addressesFor(ctx, host)
		if err != nil {
			return nil, err
		}
		answers := make([]string, 0, len(addresses))
		for _, address := range addresses {
			answers = append(answers, address.String())
		}
		return answers, nil
	}
	config.DialFunc = s.outbound.dialContext
	if !check.Database.Trust.Uses() {
		// The same rule the declaration was saved under, applied where the
		// password is actually in hand. Saving is not the moment that matters:
		// a credential file is a file on this host, and somebody adding a
		// password line to one after the check was saved would otherwise have
		// that password cross the network in the open at every check, with
		// nothing on any screen saying so.
		if config.Password != "" {
			return nil, fmt.Errorf("credential %s now names a password and this check uses no TLS, so the password would cross the network in the open: name a certificate authority or a pinned certificate on the check, or take the password out of the credential", check.Database.CredentialRef)
		}
		config.TLSConfig = nil
		return config, nil
	}
	trust, err := s.resolveTrust(check.Database.Trust)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := trust.tlsConfig()
	if err != nil {
		return nil, err
	}
	if ref := check.Database.ClientCertificateRef; ref != "" {
		certificate, err := s.clientCertificate(ref)
		if err != nil {
			return nil, err
		}
		tlsConfig.Certificates = []tls.Certificate{certificate}
	}
	if tlsConfig.ServerName == "" && !isLiteral(check.Address) {
		tlsConfig.ServerName = check.Address
	}
	config.TLSConfig = tlsConfig
	return config, nil
}

// clientCertificate reads the certificate and key this server presents, from
// one credential file holding both. Neither reaches an answer, a log or a
// record: what comes back is a parsed key pair and nothing else.
func (s *Server) clientCertificate(ref string) (tls.Certificate, error) {
	body, err := s.credentials.pem(ref)
	if err != nil {
		return tls.Certificate{}, err
	}
	certificate, err := tls.X509KeyPair(body, body)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("credential %s does not hold a certificate and the private key that goes with it", ref)
	}
	return certificate, nil
}

// databaseNotProven is what a database reading leaves open. It is the longest
// list in this product on purpose: the gap between "the database answered two
// settings" and "the service is back" is where a recovery goes wrong.
func databaseNotProven(check domain.ServiceCheck, into []string) []string {
	into = append(into,
		"no write was attempted, and none will be: this product does not write into a customer's database, and on a disaster day the write could go to the copy that is about to be abandoned",
		"whether the account an application writes with has the privileges to write any particular table, which the account this check uses does not need and should not have",
		"whether the disk the database writes to has room, which only a write would show",
		"whether this is the copy of the data a recovery should keep: another server may be answering the same way at another address, and this check cannot see it",
		"whether replication to any standby is running, and how far behind it is",
	)
	if !check.Database.Trust.Uses() {
		into = append(into, "nothing authenticated who answered: the connection carried no TLS, so anything on the path between this server and that address could have answered in the database's place")
	}
	return into
}

// databaseFailure says why a database could not be asked. Only a refusal is a
// finding; everything else is unknown, including credentials the database
// would not take, because a check that could not ask learned nothing about
// whether the database would accept a write.
func databaseFailure(target string, check domain.ServiceCheck, timeout time.Duration, err error, result *domain.ServiceCheckResult, username string) string {
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "28"):
		result.NotProven = append(result.NotProven, "nothing about the service: the database refused this server's credentials, so nothing was asked of it")
		return fmt.Sprintf("%s refused the credential %s: the database did not accept the user it names", target, check.Database.CredentialRef)
	case errors.As(err, &pgErr) && pgErr.Code == "3D000":
		result.NotProven = append(result.NotProven, "nothing about the service: the database this check names is not there, so nothing was asked of it")
		return fmt.Sprintf("%s has no database called %q", target, check.Database.Database)
	case errors.As(err, &pgErr):
		result.NotProven = append(result.NotProven, "nothing about whether a write would be accepted: the query did not finish")
		return fmt.Sprintf("%s answered with an error rather than the readings: %s", target, withoutCredential(pgErr.Message, username))
	case errors.Is(err, syscall.ECONNREFUSED):
		return dialFailure(target, check.Port, timeout, err, result)
	case strings.Contains(err.Error(), "certificate"), strings.Contains(err.Error(), "x509"):
		result.NotProven = append(result.NotProven, "nothing about the service: the connection was never trusted, so nothing was asked of it")
		return fmt.Sprintf("%s presented a certificate this check does not accept, so nothing was asked of it: %s", target, certificateWords(err.Error()))
	case isTimeout(err), errors.Is(err, context.DeadlineExceeded):
		result.NotProven = append(result.NotProven, "nothing at all: the database did not answer, so this says nothing about whether it would accept a write")
		return fmt.Sprintf("%s did not answer within %s: a database that accepts a connection and never replies looks exactly like this, and a port check calls it healthy", target, plainDuration(timeout))
	default:
		result.NotProven = append(result.NotProven, "nothing at all: no reading came back")
		return fmt.Sprintf("%s could not be asked: %s", target, withoutCredential(networkWords(err), username))
	}
}

// withoutCredential takes a database client's own words and removes what it
// put in them from the credential file. A client that cannot connect says
// "failed to connect to `host=... user=...`", and the user is a field of a
// credential: what this server may say about one is its reference and whether
// it resolves, and nothing else.
func withoutCredential(words, username string) string {
	if strings.TrimSpace(username) != "" {
		words = strings.ReplaceAll(words, username, "the user this check's credential names")
	}
	// Belt and braces, for a client that spells a field another way or names a
	// user this server did not supply. Each pass is built up from the front,
	// so what has already been withheld is never read again.
	for _, field := range []string{"user=", "password=", "dbname="} {
		var built strings.Builder
		for rest := words; ; {
			before, after, found := strings.Cut(rest, field)
			built.WriteString(before)
			if !found {
				break
			}
			built.WriteString(field + "(withheld)")
			_, tail, spaced := strings.Cut(after, " ")
			if !spaced {
				break
			}
			built.WriteString(" ")
			rest = tail
		}
		words = built.String()
	}
	return words
}

// readMySQLCheck is the gap, recorded rather than hidden.
//
// MySQL and MariaDB answer the same question through @@read_only,
// @@super_read_only and @@innodb_read_only, and the reading would be worth as
// much as the PostgreSQL one. What is missing is the client: this server has
// no MySQL driver, and adding one would put a dependency on the disaster-day
// path that nothing here could prove works, because there is no MySQL to prove
// it against on any host this was built on. A fake speaking the old
// mysql_native_password handshake would exercise an authentication path that a
// current MySQL does not use by default, which is a test that passes while
// proving the wrong thing.
//
// So the kind is kept, because an operator writing down how their MySQL would
// be checked is how the gap gets onto a screen, and every reading of it says
// nothing was checked. It is never an answer and never a failure: a procedure
// that reads this as a service being back is reading a check that did not run.
func (s *Server) readMySQLCheck(result domain.ServiceCheckResult) domain.ServiceCheckResult {
	result.NotProven = append(result.NotProven,
		"nothing: this check did not run, so nothing is known about the database at this address",
		"what it would take: a MySQL client in this server, and a MySQL to prove it against. Until then, prove a MySQL by hand and record it, or check it from the node with the host-side actuator",
	)
	return finish(result, fmt.Sprintf("MySQL was not checked: this server cannot speak to MySQL yet, so nothing was asked of %s", result.Target))
}
