package protection

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os/user"
	"strings"
	"time"
)

// A MySQL client that cannot send a password.
//
// The agent speaks the client protocol itself rather than through a driver,
// for one reason that decides the whole file: no driver in the ecosystem
// implements auth_socket or unix_socket, which are the only ways a MySQL or
// MariaDB server can authenticate this agent by the account it runs as. A
// driver would force a credential onto every node, and the collection this
// package exists for is built on the agent holding none. See
// docs/dr-protection.md.
//
// Having written the handshake, the absence of a password stops being a
// policy and becomes the shape of the code. There is no field on this
// connection to put one in, no plugin here computes a response from one, and
// the three plugins that carry one -- mysql_clear_password,
// sha256_password, and caching_sha2_password past its first round trip --
// are refused by name with a reason an operator can act on. A future reader
// cannot reintroduce a password by setting an option, because there is no
// option: they would have to write the cryptography.
//
// Two capabilities are deliberately not negotiated, which is stronger than
// handling them:
//
//   - CLIENT_LOCAL_FILES. With it a server can answer any query with a
//     request for a file from this host, and the client sends it. The agent
//     never offers the capability, so a database that has been taken over
//     cannot read /etc/shadow through the thing watching it.
//   - CLIENT_MULTI_STATEMENTS. Without it the server itself refuses a second
//     statement in one call. Every statement here is a fixed constant and no
//     declared value reaches the SQL at all, so this is the second lock on
//     that door rather than the first, kept for the same reason the
//     PostgreSQL reader keeps the extended query protocol.

// Capability bits, as the protocol numbers them.
const (
	capLongPassword     = 0x00000001
	capLocalFiles       = 0x00000080
	capProtocol41       = 0x00000200
	capSSL              = 0x00000800
	capTransactions     = 0x00002000
	capSecureConnection = 0x00008000
	capMultiStatements  = 0x00010000
	capPluginAuth       = 0x00080000
	capConnectAttrs     = 0x00100000
	capPluginAuthLenEnc = 0x00200000
	capDeprecateEOF     = 0x01000000
)

// clientCapabilities is everything the agent asks for. Each is masked
// against what the server offers, so an older server simply gets fewer.
// CLIENT_LOCAL_FILES and CLIENT_MULTI_STATEMENTS are absent on purpose and
// the file comment says why.
const clientCapabilities = capLongPassword | capProtocol41 | capSecureConnection |
	capPluginAuth | capPluginAuthLenEnc | capDeprecateEOF | capConnectAttrs | capTransactions

// Packet kinds, by their first byte.
const (
	packetOK          = 0x00
	packetLocalInfile = 0xFB
	packetEOF         = 0xFE
	packetERR         = 0xFF
	packetAuthMore    = 0x01
)

// Commands. COM_QUERY is the only one this agent sends after the handshake.
const comQuery = 0x03

// Authentication plugins this agent answers, and the ones it refuses.
//
// authSocket and authUnixSocket need no secret: the server reads the
// agent's account from the socket's peer credentials and the reply is the
// login name it expects to match. authNative and authCachingSHA2 are
// answered only for an account with no password at all, where the response
// a password would produce is the empty string either way.
const (
	authSocket      = "auth_socket"
	authUnixSocket  = "unix_socket"
	authNative      = "mysql_native_password"
	authCachingSHA2 = "caching_sha2_password"
	authClearText   = "mysql_clear_password"
	authSHA256      = "sha256_password"
)

// caching_sha2_password's second round trip.
const (
	sha2FastAuthSuccess = 0x03
	sha2FullAuthNeeded  = 0x04
)

// maxMySQLPacket bounds one packet's payload, and maxMySQLResult the whole
// answer to one statement. A server that answers with more than this is
// reported as too-large rather than read in part: every statement here
// selects a few dozen short values, so anything near these figures is not
// the answer this agent asked for.
const (
	maxMySQLPacket = 4 << 20
	maxMySQLResult = 8 << 20
)

// mysqlConn is one connection to one server. It is not safe for concurrent
// use and is not meant to be: a round reads its sources one after another.
type mysqlConn struct {
	conn net.Conn
	// sequence is the packet counter the protocol keeps per command. It is
	// reset by each command and incremented by every packet either side
	// sends; a mismatch means the stream is out of step and is refused
	// rather than resynchronised.
	sequence     uint8
	capabilities uint32
	// serverVersion is the banner string, kept because it is the one fact
	// available before any statement runs and so the one that survives a
	// permission failure.
	serverVersion string
	local         bool
}

// mysqlError is a server-side error, carrying the code the server gave so a
// caller can tell a privilege from an outage without reading English.
type mysqlError struct {
	Code    uint16
	State   string
	Message string
}

func (e mysqlError) Error() string {
	if e.State != "" {
		return fmt.Sprintf("%s (%d)", e.Message, e.Code)
	}
	return e.Message
}

// mysqlRefusal is this client declining to continue, as opposed to the
// server refusing it. Every one of them is a decision recorded in code: an
// authentication method that would need a credential, or an answer this
// client will not read. Reason is the UnreadableReason it is reported under,
// carried on the error rather than worked out from its words, so the two
// cannot drift apart.
type mysqlRefusal struct {
	reason string
	detail string
}

func (e mysqlRefusal) Error() string { return e.detail }

// dialMySQL opens a connection and authenticates it. The address is a
// socket path or a host and port, and never a connection string: there is
// no string here for a keyword to be smuggled into.
func dialMySQL(ctx context.Context, network, address, username string) (*mysqlConn, error) {
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	conn := &mysqlConn{conn: raw, local: network == "unix"}
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	if err := conn.handshake(username); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c *mysqlConn) Close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

// ServerVersion is the banner the server sent before anything was asked of
// it, such as "8.4.13" or "11.8.10-MariaDB".
func (c *mysqlConn) ServerVersion() string { return c.serverVersion }

// readPacket reads one payload.
//
// A payload of exactly 0xFFFFFF bytes means the server has split it and more
// follows. This client refuses that case rather than joining the pieces,
// because 16 MiB is four times maxMySQLPacket: an answer that reaches the
// split is already past the size this agent reads, so joining it would be
// code that only ever runs on its way to being thrown away.
//
// The sequence number is checked rather than followed: a packet out of order
// means this client and the server disagree about where they are, and
// reading past that would be reading one answer as another.
func (c *mysqlConn) readPacket() ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(c.conn, header[:]); err != nil {
		return nil, err
	}
	length := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
	if header[3] != c.sequence {
		return nil, mysqlRefusal{ReasonMalformed, fmt.Sprintf("the server answered with packet %d where %d was expected", header[3], c.sequence)}
	}
	c.sequence++
	if length > maxMySQLPacket {
		return nil, errMySQLTooLarge
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.conn, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

var errMySQLTooLarge = mysqlRefusal{ReasonTooLarge, "the server's answer is over the size this agent reads"}

// writePacket sends one payload. Nothing this agent sends is near the split:
// the longest is a COM_QUERY holding a statement written in this package.
func (c *mysqlConn) writePacket(payload []byte) error {
	if len(payload) >= 0xFFFFFF {
		return mysqlRefusal{ReasonMalformed, "this agent does not send a packet that would have to be split"}
	}
	header := [4]byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), c.sequence}
	c.sequence++
	_, err := c.conn.Write(append(header[:], payload...))
	return err
}

// handshake reads the server's greeting and authenticates. It never returns
// a connection that is half-authenticated: every path either reaches the
// server's OK packet or an error.
func (c *mysqlConn) handshake(username string) error {
	greeting, err := c.readPacket()
	if err != nil {
		return err
	}
	plugin, err := c.readGreeting(greeting)
	if err != nil {
		return err
	}
	if err := c.writeHandshakeResponse(username, plugin); err != nil {
		return err
	}
	return c.finishAuthentication(username)
}

// readGreeting parses the initial handshake and returns the plugin the
// server named. Only protocol 10 is read; 9 predates every server anyone
// runs and reading it would mean a second authentication path to keep
// honest.
func (c *mysqlConn) readGreeting(packet []byte) (string, error) {
	if len(packet) > 0 && packet[0] == packetERR {
		// A server at its connection limit refuses before the greeting.
		return "", c.decodeError(packet)
	}
	reader := &byteReader{data: packet}
	version, ok := reader.byteAt()
	if !ok || version != 10 {
		return "", mysqlRefusal{ReasonMalformed, "the server does not speak a client protocol this agent reads"}
	}
	banner, ok := reader.nullString()
	if !ok {
		return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
	}
	c.serverVersion = clipName(banner)
	if !reader.skip(4) { // connection id
		return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
	}
	if !reader.skip(8) { // auth-plugin-data-part-1, unused: no response needs a scramble
		return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
	}
	if !reader.skip(1) { // filler
		return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
	}
	lower, ok := reader.uint16()
	if !ok {
		return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
	}
	capabilities := uint32(lower)
	plugin := authNative
	if reader.remaining() > 0 {
		if !reader.skip(1) { // character set
			return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
		}
		if !reader.skip(2) { // status flags
			return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
		}
		upper, ok := reader.uint16()
		if !ok {
			return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
		}
		capabilities |= uint32(upper) << 16
		dataLength, ok := reader.byteAt()
		if !ok {
			return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
		}
		if !reader.skip(10) { // reserved
			return "", mysqlRefusal{ReasonMalformed, "the server's greeting ended early"}
		}
		// auth-plugin-data-part-2, which is a scramble no response here uses.
		second := 13
		if int(dataLength)-8 > second {
			second = int(dataLength) - 8
		}
		reader.skip(second)
		if capabilities&capPluginAuth != 0 {
			if named, ok := reader.nullString(); ok && named != "" {
				plugin = named
			}
		}
	}
	c.capabilities = capabilities & clientCapabilities
	if c.capabilities&capProtocol41 == 0 {
		return "", mysqlRefusal{ReasonMalformed, "the server does not offer the 4.1 client protocol this agent speaks"}
	}
	return plugin, nil
}

// writeHandshakeResponse answers the greeting with an empty authentication
// response and the plugin the server named. The response is empty whatever
// the plugin is: for auth_socket the server reads the account from the
// socket, and for everything else an empty response is what an account with
// no password produces. The client never computes one from a secret, so
// there is nothing here that a credential could reach.
func (c *mysqlConn) writeHandshakeResponse(username, plugin string) error {
	var out []byte
	out = binary.LittleEndian.AppendUint32(out, c.capabilities)
	out = binary.LittleEndian.AppendUint32(out, maxMySQLPacket)
	out = append(out, 45) // utf8mb4_general_ci
	out = append(out, make([]byte, 23)...)
	out = append(out, []byte(username)...)
	out = append(out, 0)
	switch {
	case c.capabilities&capPluginAuthLenEnc != 0:
		out = append(out, 0) // a length-encoded empty response
	default:
		out = append(out, 0) // a one-byte length of zero
	}
	if c.capabilities&capPluginAuth != 0 {
		out = append(out, []byte(plugin)...)
		out = append(out, 0)
	}
	if c.capabilities&capConnectAttrs != 0 {
		out = append(out, connectAttributes()...)
	}
	return c.writePacket(out)
}

// connectAttributes names this agent in the server's own session tables, so
// a DBA looking at who is connected sees the agent rather than an anonymous
// session. It is the counterpart of application_name on PostgreSQL, and
// holds nothing but the fixed name.
func connectAttributes() []byte {
	var attrs []byte
	for _, pair := range [][2]string{{"_client_name", "kloudview-agent"}, {"program_name", "kloudview-agent"}} {
		attrs = appendLengthEncodedString(attrs, pair[0])
		attrs = appendLengthEncodedString(attrs, pair[1])
	}
	return append(appendLengthEncodedInteger(nil, uint64(len(attrs))), attrs...)
}

// finishAuthentication runs the rest of the exchange. The loop is bounded:
// a server that keeps asking for another round is a server this client
// stops talking to, rather than one it follows indefinitely.
func (c *mysqlConn) finishAuthentication(username string) error {
	for range 4 {
		packet, err := c.readPacket()
		if err != nil {
			return err
		}
		if len(packet) == 0 {
			return mysqlRefusal{ReasonMalformed, "the server answered the handshake with an empty packet"}
		}
		switch packet[0] {
		case packetOK:
			return nil
		case packetERR:
			return c.decodeError(packet)
		case packetEOF:
			// An authentication switch request. The old pre-4.1 form carries
			// no plugin name and would need a password hash, so it is refused.
			reader := &byteReader{data: packet[1:]}
			plugin, ok := reader.nullString()
			if !ok || plugin == "" {
				return mysqlRefusal{ReasonNotConfigured, "the server asked to authenticate by a method that needs a password"}
			}
			if err := c.answerSwitch(plugin, username); err != nil {
				return err
			}
		case packetAuthMore:
			if err := c.answerAuthMore(packet); err != nil {
				return err
			}
		default:
			return mysqlRefusal{ReasonMalformed, "the server answered the handshake with a packet this agent does not read"}
		}
	}
	return mysqlRefusal{ReasonNotConfigured, "the server asked to authenticate more times than this agent answers"}
}

// answerSwitch replies to an authentication switch. The reply for a socket
// plugin is the login name of the account this process runs as, which is
// what the server expects to match; the server decides from the socket's
// peer credentials and not from this string, so a host where the login name
// cannot be read sends an empty one rather than guessing.
func (c *mysqlConn) answerSwitch(plugin, username string) error {
	switch plugin {
	case authSocket, authUnixSocket:
		return c.writePacket([]byte(loginName(username)))
	case authNative, authCachingSHA2:
		// An account with no password answers with nothing. One with a
		// password would need a scramble computed from it, which this client
		// has no code to compute.
		return c.writePacket(nil)
	case authClearText, authSHA256:
		return mysqlRefusal{ReasonNotConfigured, fmt.Sprintf("the server asked for %s, which sends a password, and this agent holds none", plugin)}
	default:
		return mysqlRefusal{ReasonNotConfigured, fmt.Sprintf("the server asked for the %s authentication plugin, which this agent does not answer", clipName(plugin))}
	}
}

// answerAuthMore handles caching_sha2_password's second round trip. Fast
// authentication succeeded means the next packet is the OK; full
// authentication means the server wants the password itself, which only an
// account that has one can give.
func (c *mysqlConn) answerAuthMore(packet []byte) error {
	if len(packet) < 2 {
		return mysqlRefusal{ReasonMalformed, "the server asked for more authentication data and sent none"}
	}
	switch packet[1] {
	case sha2FastAuthSuccess:
		return nil // the OK packet follows
	case sha2FullAuthNeeded:
		return mysqlRefusal{ReasonNotConfigured, "the server asked for the account's password; grant the agent's account auth_socket (MySQL) or unix_socket (MariaDB), or give the account no password"}
	default:
		return mysqlRefusal{ReasonNotConfigured, "the server asked for authentication data this agent does not send"}
	}
}

// loginName is the account this process runs as. It falls back to the
// declared user name, because that is what the server is comparing against
// and a wrong guess is refused by the server rather than let through.
func loginName(fallback string) string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	return fallback
}

// resultSet is one statement's answer. Columns are kept because the column
// names of SHOW REPLICA STATUS differ between the two engines and between
// their versions, so every reading of it is by name and never by position.
type resultSet struct {
	Columns []string
	Rows    [][]*string
}

// Column reads one value by column name, nil for SQL NULL and for a column
// this server does not have. A server missing a column is the normal case
// here -- MariaDB has no Source_UUID, MySQL before 8.0.22 no Replica_*
// spelling -- so a reader asks for every name it knows and judges from what
// came back.
func (r *resultSet) Column(row int, names ...string) *string {
	if row >= len(r.Rows) {
		return nil
	}
	for _, name := range names {
		for i, column := range r.Columns {
			if strings.EqualFold(column, name) && i < len(r.Rows[row]) {
				return r.Rows[row][i]
			}
		}
	}
	return nil
}

// Text reads one value as a string, empty for NULL and for an absent
// column. Use Column where the difference matters: on a replica,
// Seconds_Behind_Source being NULL and being 0 are different facts and
// neither is an absent column.
func (r *resultSet) Text(row int, names ...string) string {
	if value := r.Column(row, names...); value != nil {
		return *value
	}
	return ""
}

// Has says whether this server answered with such a column at all.
func (r *resultSet) Has(names ...string) bool {
	for _, name := range names {
		for _, column := range r.Columns {
			if strings.EqualFold(column, name) {
				return true
			}
		}
	}
	return false
}

// query runs one fixed statement. Every statement passed here is a constant
// in this package: no declared value, and nothing from the server, is ever
// part of one.
func (c *mysqlConn) query(ctx context.Context, sql string) (*resultSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.sequence = 0
	if err := c.writePacket(append([]byte{comQuery}, sql...)); err != nil {
		return nil, err
	}
	first, err := c.readPacket()
	if err != nil {
		return nil, err
	}
	if len(first) == 0 {
		return nil, mysqlRefusal{ReasonMalformed, "the server answered a statement with an empty packet"}
	}
	switch first[0] {
	case packetERR:
		return nil, c.decodeError(first)
	case packetOK:
		// A statement that changed nothing and selected nothing. Every
		// statement here selects, so this is a server answering something
		// other than what was asked.
		return &resultSet{}, nil
	case packetLocalInfile:
		// Unreachable: CLIENT_LOCAL_FILES is never negotiated, so the server
		// may not ask. Refused rather than ignored, because a server that
		// asks anyway is a server behaving in a way worth stopping for.
		return nil, mysqlRefusal{ReasonMalformed, "the server asked this agent to send it a file, which this agent never does"}
	}
	columnCount, ok := readLengthEncodedInteger(&byteReader{data: first})
	if !ok || columnCount == 0 || columnCount > 4096 {
		return nil, mysqlRefusal{ReasonMalformed, "the server answered with a column count this agent does not read"}
	}
	result := &resultSet{Columns: make([]string, 0, columnCount)}
	read := len(first)
	for range columnCount {
		packet, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		read += len(packet)
		name, ok := columnName(packet)
		if !ok {
			return nil, mysqlRefusal{ReasonMalformed, "the server described a column in a way this agent does not read"}
		}
		result.Columns = append(result.Columns, name)
	}
	// Without CLIENT_DEPRECATE_EOF the column list is closed by an EOF
	// packet of its own. With it there is none. Both are read, so the same
	// code works against a server that offers the capability and one that
	// does not.
	if c.capabilities&capDeprecateEOF == 0 {
		packet, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		if !endOfRows(packet) {
			return nil, mysqlRefusal{ReasonMalformed, "the server did not close its column list"}
		}
	}
	for {
		packet, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		read += len(packet)
		if read > maxMySQLResult {
			return nil, errMySQLTooLarge
		}
		if endOfRows(packet) {
			return result, nil
		}
		if len(packet) > 0 && packet[0] == packetERR {
			return nil, c.decodeError(packet)
		}
		row, ok := readTextRow(packet, int(columnCount))
		if !ok {
			return nil, mysqlRefusal{ReasonMalformed, "the server sent a row this agent does not read"}
		}
		result.Rows = append(result.Rows, row)
	}
}

// endOfRows says whether a packet closes a result. An EOF packet and an OK
// packet standing in for one are both short and both start with 0xFE; a row
// whose first column happens to be 0xFE bytes long is longer than nine.
func endOfRows(packet []byte) bool {
	return len(packet) > 0 && packet[0] == packetEOF && len(packet) < 9
}

// columnName reads the column's name out of a column definition. Only the
// name is read; the type, the flags and the table it came from are skipped,
// because every value is taken as text.
func columnName(packet []byte) (string, bool) {
	reader := &byteReader{data: packet}
	for range 4 { // catalog, schema, table, original table
		if _, ok := readLengthEncodedString(reader); !ok {
			return "", false
		}
	}
	name, ok := readLengthEncodedString(reader)
	if !ok {
		return "", false
	}
	if name == nil {
		return "", false
	}
	return *name, true
}

// readTextRow reads one row of the text protocol: a length-encoded string
// per column, with 0xFB for NULL. NULL arrives as a nil pointer and never
// as an empty string, because "the server has no figure for this" and "the
// figure is empty" are different answers and a monitoring reader has to
// keep them apart.
func readTextRow(packet []byte, columns int) ([]*string, bool) {
	reader := &byteReader{data: packet}
	row := make([]*string, 0, columns)
	for range columns {
		value, ok := readLengthEncodedString(reader)
		if !ok {
			return nil, false
		}
		row = append(row, value)
	}
	return row, true
}

// decodeError turns an ERR packet into the server's own words. The message
// is clipped and its newlines flattened, like every other value this
// package reports.
func (c *mysqlConn) decodeError(packet []byte) error {
	if len(packet) < 3 {
		return mysqlRefusal{ReasonMalformed, "the server reported an error it did not describe"}
	}
	fail := mysqlError{Code: binary.LittleEndian.Uint16(packet[1:3])}
	rest := packet[3:]
	if len(rest) > 6 && rest[0] == '#' {
		fail.State = string(rest[1:6])
		rest = rest[6:]
	}
	fail.Message = clipText(string(rest))
	return fail
}

// byteReader walks a packet without ever reading past its end. Every read
// returns whether it succeeded, so a short or malformed packet becomes a
// refusal rather than a panic or a value read out of the next field.
type byteReader struct {
	data   []byte
	offset int
}

func (r *byteReader) remaining() int { return len(r.data) - r.offset }

func (r *byteReader) skip(n int) bool {
	if n < 0 || r.remaining() < n {
		r.offset = len(r.data)
		return false
	}
	r.offset += n
	return true
}

func (r *byteReader) byteAt() (byte, bool) {
	if r.remaining() < 1 {
		return 0, false
	}
	value := r.data[r.offset]
	r.offset++
	return value, true
}

func (r *byteReader) uint16() (uint16, bool) {
	if r.remaining() < 2 {
		return 0, false
	}
	value := binary.LittleEndian.Uint16(r.data[r.offset:])
	r.offset += 2
	return value, true
}

func (r *byteReader) nullString() (string, bool) {
	end := r.offset
	for end < len(r.data) && r.data[end] != 0 {
		end++
	}
	if end >= len(r.data) {
		return "", false
	}
	value := string(r.data[r.offset:end])
	r.offset = end + 1
	return value, true
}

// readLengthEncodedInteger reads the protocol's variable-width integer.
func readLengthEncodedInteger(r *byteReader) (uint64, bool) {
	first, ok := r.byteAt()
	if !ok {
		return 0, false
	}
	switch {
	case first < 0xFB:
		return uint64(first), true
	case first == 0xFC:
		value, ok := r.uint16()
		return uint64(value), ok
	case first == 0xFD:
		if r.remaining() < 3 {
			return 0, false
		}
		value := uint64(r.data[r.offset]) | uint64(r.data[r.offset+1])<<8 | uint64(r.data[r.offset+2])<<16
		r.offset += 3
		return value, true
	case first == 0xFE:
		if r.remaining() < 8 {
			return 0, false
		}
		value := binary.LittleEndian.Uint64(r.data[r.offset:])
		r.offset += 8
		return value, true
	default:
		return 0, false
	}
}

// readLengthEncodedString reads one value. A nil result with ok true is SQL
// NULL, which the 0xFB marker is reserved for.
func readLengthEncodedString(r *byteReader) (*string, bool) {
	if r.remaining() >= 1 && r.data[r.offset] == packetLocalInfile {
		r.offset++
		return nil, true
	}
	length, ok := readLengthEncodedInteger(r)
	if !ok {
		return nil, false
	}
	if length > uint64(r.remaining()) {
		return nil, false
	}
	value := string(r.data[r.offset : r.offset+int(length)])
	r.offset += int(length)
	return &value, true
}

func appendLengthEncodedInteger(out []byte, value uint64) []byte {
	switch {
	case value < 0xFB:
		return append(out, byte(value))
	case value <= 0xFFFF:
		return append(out, 0xFC, byte(value), byte(value>>8))
	case value <= 0xFFFFFF:
		return append(out, 0xFD, byte(value), byte(value>>8), byte(value>>16))
	default:
		return binary.LittleEndian.AppendUint64(append(out, 0xFE), value)
	}
}

func appendLengthEncodedString(out []byte, value string) []byte {
	return append(appendLengthEncodedInteger(out, uint64(len(value))), value...)
}

// mysqlDeadline is what one statement is given. It is below the deadline the
// runner gives the whole source, so a statement that hangs ends on this
// client's own clock with a reason rather than on an abandoned context.
const mysqlDeadline = 5 * time.Second

// errIsMySQLPermission says whether a server error is about a privilege. The
// four codes are the ones a least-privilege monitoring account trips on, and
// telling them from an outage is what decides whether an operator runs a
// GRANT or starts a database.
func errIsMySQLPermission(err error) bool {
	var fail mysqlError
	if !errors.As(err, &fail) {
		return false
	}
	switch fail.Code {
	case 1045, // access denied for user
		1142, // command denied to user
		1143, // column access denied
		1227: // access denied, you need (at least one of) the ... privilege(s)
		return true
	}
	return false
}
