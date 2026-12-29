package domain

import "time"

// Until this item, the only answer this product had to "is the service back?"
// was the node's own agent reporting a listening socket. A port being open is
// not a service answering: a process can hold a socket and never reply, a
// database can be up and refuse every write, and an agent reporting at all
// means the node it runs on is the node that was supposed to be dead.
//
// A service check is the other half: a person writes down how this service can
// be proved to answer, and the KloudView server itself goes and asks, over the
// network, from outside the node. What it learns is never "the service is
// fine". It is "something answered me at this address, at this moment, and
// this is what it said".
//
// Nothing here reads a socket table, and nothing here is derived from an agent
// report. The existing FactPortListening and the "Check its port is open" step
// of the built-in recovery procedure are a different thing and must keep
// reading as one: they say a socket is listening on the node. This says a
// service answered this server.

// ServiceCheckKind is what kind of question one check asks.
type ServiceCheckKind string

const (
	// ServiceCheckHTTP asks for a page and reads the status, and optionally
	// looks for a string in what came back.
	ServiceCheckHTTP ServiceCheckKind = "http"
	// ServiceCheckTCP opens a connection and nothing else. It is the weakest
	// check there is, and the record it produces says so.
	ServiceCheckTCP ServiceCheckKind = "tcp"
	// ServiceCheckPostgreSQL connects to PostgreSQL and asks whether the
	// session it was given would accept a write.
	ServiceCheckPostgreSQL ServiceCheckKind = "postgresql"
	// ServiceCheckMySQL does the same for MySQL and MariaDB.
	ServiceCheckMySQL ServiceCheckKind = "mysql"
)

// ServiceCheckKinds are the kinds a check may carry, in the order the console
// offers them: strongest evidence first.
var ServiceCheckKinds = []ServiceCheckKind{
	ServiceCheckPostgreSQL, ServiceCheckMySQL, ServiceCheckHTTP, ServiceCheckTCP,
}

// Valid reports whether the kind is one this server stores.
func (k ServiceCheckKind) Valid() bool {
	for _, kind := range ServiceCheckKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// IsDatabase is whether this kind connects to a database engine, which is what
// decides that the check carries a Database block and a credential rather than
// an HTTP one.
func (k ServiceCheckKind) IsDatabase() bool {
	return k == ServiceCheckPostgreSQL || k == ServiceCheckMySQL
}

// ServiceCheckOutcome is what one reading concluded. It is three-valued for
// the same reason every other verdict in this product is: a bank cannot act on
// "probably". A check that timed out, was refused in a way it cannot read, or
// could not resolve its credential is unknown, and unknown is never a pass.
//
// Silence is never success. The outcome starts unknown and only a reading that
// matched what the declaration asked for moves it, so a code path that forgets
// to decide reports unknown rather than "answered".
type ServiceCheckOutcome string

const (
	// ServiceCheckAnswered is a service that answered as the declaration
	// expects.
	ServiceCheckAnswered ServiceCheckOutcome = "answered" // 응답함
	// ServiceCheckNotAsExpected is an answer that came back and is not the one
	// asked for: the wrong status, the text missing, a database in recovery or
	// read-only, or a connection refused outright by a host that is up.
	ServiceCheckNotAsExpected ServiceCheckOutcome = "not-as-expected" // 기대와 다름
	// ServiceCheckUnknown is a reading that concluded nothing.
	ServiceCheckUnknown ServiceCheckOutcome = "unknown" // 확인 불가
)

// ServiceCheckTrust is how one endpoint's certificate is checked, as a person
// writes it down. It holds references and never bytes: the authority and the
// client certificate are read from the credential directory on the KloudView
// server's own host at the moment the check runs, so no part of them is in the
// database, a snapshot, a backup, a configuration export or an API answer.
//
// An empty Mode is a check that uses no TLS at all. That is allowed, because a
// bank's internal service often answers plain HTTP and refusing to check it
// would leave the gap off the screen; every reading taken that way says in so
// many words that nothing authenticated who answered.
type ServiceCheckTrust struct {
	// Mode is "ca", "pin", "system", or empty for no TLS.
	Mode string `json:"mode,omitempty"`
	// CARef is the credential holding the certificate authority, for "ca".
	CARef string `json:"caRef,omitempty"`
	// Pin is "sha256:" and the hex digest of the one certificate accepted.
	Pin string `json:"pin,omitempty"`
	// ServerName is the name the certificate is checked against where it is
	// not the name the endpoint is reached by, which is the normal case for a
	// service reached by address.
	ServerName string `json:"serverName,omitempty"`
}

// Uses reports whether the check talks TLS at all.
func (t ServiceCheckTrust) Uses() bool { return t.Mode != "" }

// HTTPServiceCheck is what an HTTP check asks for and what it will accept.
type HTTPServiceCheck struct {
	// Method is GET or HEAD, and nothing else: a check is a read, and this
	// product does not POST into a customer's service to find out if it is up.
	Method string `json:"method"`
	// Path is the path asked for, starting with "/". A query string is part of
	// it.
	Path string `json:"path"`
	// AcceptStatus are the status codes that count as an answer. A 200 is the
	// usual one; a service whose health endpoint answers 204 says so here.
	AcceptStatus []int `json:"acceptStatus"`
	// BodyContains is a string the body must hold. Without it only the status
	// is read and the body is not fetched at all, which is what makes a check
	// against a load balancer's canned 200 worth so much less.
	BodyContains string            `json:"bodyContains,omitempty"`
	Trust        ServiceCheckTrust `json:"trust,omitzero"`
}

// DatabaseServiceCheck is how this server connects to a database to ask
// whether it would accept a write.
//
// It asks and never writes. A write would be a change this product made to a
// customer's data to satisfy its own curiosity, and on a disaster day it could
// be a change to the wrong copy. What the readings prove and what they leave
// open is written out in full in every result.
type DatabaseServiceCheck struct {
	// Database is the database to connect to. PostgreSQL needs one, because
	// there is no connection without one; MySQL takes none and the field is
	// refused for it.
	Database string `json:"database,omitempty"`
	// CredentialRef names the file in the credential directory holding the
	// user this server connects as, and a password where the database asks
	// for one. The role it names needs nothing beyond the right to connect:
	// every reading below is a server setting, not a table.
	CredentialRef string `json:"credentialRef"`
	// ClientCertificateRef names a file holding the certificate and private
	// key this server presents. With it, and with no password in the
	// credential, nothing that can reach the database is stored as a secret
	// this server could leak in an answer -- which is the shape to prefer.
	ClientCertificateRef string            `json:"clientCertificateRef,omitempty"`
	Trust                ServiceCheckTrust `json:"trust,omitzero"`
}

// ServiceCheck is one way of proving one service answers, written down by a
// person.
//
// It belongs to the service on the node, not to the protection group. How to
// prove that the database on node-07 answers does not stop being true because
// somebody reorganised which group that node's services fail over with, and
// the permission to write one is already decided per node. A group's checks
// are therefore its members' checks, read through the membership.
type ServiceCheck struct {
	ID string `json:"id"`
	// NodeID and Service are the service this proves, named exactly as a
	// protection group member names it.
	NodeID  string `json:"nodeId"`
	Service string `json:"service"`
	// Name is what an operator calls this check on a screen, because one
	// service can have more than one and "the second postgresql check" is not
	// something anybody can act on at three in the morning.
	Name string           `json:"name"`
	Kind ServiceCheckKind `json:"kind"`
	// Address and Port are where this server dials. The address is a literal
	// or a name; a name is resolved once, through the same rules every
	// outbound call on a disaster day goes through, and the connection is
	// pinned to the address that passed.
	//
	// It is written down separately from anything an agent reported, because
	// the whole point is to reach the service without asking the node.
	Address string `json:"address"`
	Port    int    `json:"port"`
	// TimeoutSeconds bounds the whole reading, dial, handshake, query and all.
	TimeoutSeconds int `json:"timeoutSeconds"`
	// Note is why this check is the right question for this service, for
	// whoever reads it on the day.
	Note     string                `json:"note,omitempty"`
	HTTP     *HTTPServiceCheck     `json:"http,omitempty"`
	Database *DatabaseServiceCheck `json:"database,omitempty"`
	// Disabled is a check kept but not run. A check nobody can run right now
	// is better recorded as switched off than deleted, so the gap stays on
	// the screen.
	Disabled  bool      `json:"disabled,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// AuditServiceCheck is the audit action a change to a check is recorded under.
// It sits here rather than beside the other actions because a check is a thing
// of its own: the file it is declared in is the file it is audited from.
const AuditServiceCheck = "service-check"

// AuditServiceCheckRun is one reading taken on purpose by a person. A reading
// is not a write, but it is this server opening a connection to a customer's
// database, so who asked and what came back is on the record.
const AuditServiceCheckRun = "service-check-run"

// ServiceCheckService is the service a check proves, as the key a membership
// and an operator's service decision already use. A check is found by it, so
// one service's checks are one lookup rather than a scan.
func ServiceCheckService(nodeID, service string) string {
	return ServiceDecisionKey(nodeID, service)
}

// ServiceCheckReading is one thing that came back, named the way the engine
// that produced it names it: an HTTP status, a server version, a
// pg_is_in_recovery. A console shows these as they are, because a bank's
// examiner asks what was read and not what was concluded from it.
type ServiceCheckReading struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ServiceCheckResult is one reading of one check: what was asked, what came
// back, what that proves, and what it does not.
//
// It is returned and never stored. A check is a read, so the answer to "was
// this true a minute ago" is to run it again; a stored result would be a
// second place that could disagree with the service, and a half-written one
// would be a result nobody took.
type ServiceCheckResult struct {
	CheckID string           `json:"checkId"`
	NodeID  string           `json:"nodeId"`
	Service string           `json:"service"`
	Name    string           `json:"name"`
	Kind    ServiceCheckKind `json:"kind"`
	// Target is what was actually dialled, with the address the guard checked,
	// so a name that resolved somewhere surprising is on the record.
	Target  string              `json:"target"`
	Outcome ServiceCheckOutcome `json:"outcome"`
	// Summary is the one sentence a console shows, written so that it cannot
	// be mistaken for more than it is.
	Summary string `json:"summary"`
	// Proven is what this reading establishes, and NotProven what it leaves
	// open. Both are written for the person deciding whether to start a
	// replacement server, and NotProven is never empty: no check this server
	// can make proves a service is well.
	Proven    []string              `json:"proven"`
	NotProven []string              `json:"notProven"`
	Readings  []ServiceCheckReading `json:"readings"`
	// StartedAt and FinishedAt are when, because "it answered" with no time on
	// it is worth nothing an hour later.
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
}

// Bounds on service checks. Each is a cap on what one operator's typing can
// cost the server, the network, and a database that is still coming back.
const (
	// ServiceChecksPerService is how many checks one service may carry. More
	// than a handful is a procedure asking the same question several ways.
	ServiceChecksPerService = 4
	// ServiceCheckTimeoutDefault, Min and Max bound one reading. The maximum
	// is deliberately short: a check that has not answered in half a minute
	// has told the operator what they need to know.
	ServiceCheckTimeoutDefault = 5
	ServiceCheckTimeoutMin     = 1
	ServiceCheckTimeoutMax     = 30
	// ServiceCheckBodyLimit is how much of a response body is read when a
	// check looks for a string in it. A health endpoint answers in a line; a
	// service that answers with a megabyte is one this server will not hold in
	// memory on a disaster day.
	ServiceCheckBodyLimit = 64 << 10
	// ServiceCheckStatusLimit is how many status codes one check may accept.
	ServiceCheckStatusLimit = 8
	// ServiceCheckTextLimit bounds the string a body must contain.
	ServiceCheckTextLimit = 256
	// ServiceCheckPathLimit bounds the path asked for.
	ServiceCheckPathLimit = 512
	// ServiceCheckNoteLimit bounds the note.
	ServiceCheckNoteLimit = 1000
	// ServiceChecksAtOnce is how many checks this whole server runs at the
	// same time. A recovery procedure walking a group of fifty services must
	// not turn this server into a load generator against a database that is
	// still replaying its log, so the checks queue instead.
	ServiceChecksAtOnce = 4
)
