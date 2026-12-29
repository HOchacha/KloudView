package protection

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A scripted server, so the handshake can be driven into every corner a real
// server would only reach by being configured into it.
//
// What these tests are for is the refusals. A real MySQL and a real MariaDB
// prove the readings in mysqlserver_test.go; nothing there can prove what
// this client does when a server asks it for a password, because asking for
// one means the account has one, and the account these tests create does
// not. So the password-bearing plugins are driven from here, and the
// assertion is on the bytes: not that the client reported an error, but that
// nothing resembling a secret left the process.

// scriptedServer answers one connection from a script and records every
// packet the client sent.
type scriptedServer struct {
	t        *testing.T
	socket   string
	sent     [][]byte
	greeting []byte
	// reply decides what to answer the client's nth packet with: one entry
	// per packet to write back. A nil answer closes the connection, which is
	// how a server that has said all it means to say is scripted.
	reply func(n int, packet []byte) [][]byte
	done  chan struct{}
}

// newScriptedServer listens on a socket in a short temporary directory: a
// unix socket path is capped at 107 bytes and this repository's scratch
// directory is most of them.
func newScriptedServer(t *testing.T, greeting []byte, reply func(int, []byte) [][]byte) *scriptedServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "kvmy")
	if err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	server := &scriptedServer{
		t: t, socket: filepath.Join(dir, "s.sock"),
		greeting: greeting, reply: reply, done: make(chan struct{}),
	}
	listener, err := net.Listen("unix", server.socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.RemoveAll(dir)
	})
	go server.serve(listener)
	return server
}

func (s *scriptedServer) serve(listener net.Listener) {
	defer close(s.done)
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	sequence := uint8(0)
	write := func(payload []byte) bool {
		header := []byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), sequence}
		sequence++
		_, err := conn.Write(append(header, payload...))
		return err == nil
	}
	if !write(s.greeting) {
		return
	}
	for n := 0; ; n++ {
		var header [4]byte
		if _, err := conn.Read(header[:]); err != nil {
			return
		}
		length := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
		sequence = header[3] + 1
		payload := make([]byte, length)
		if length > 0 {
			if _, err := conn.Read(payload); err != nil {
				return
			}
		}
		s.sent = append(s.sent, payload)
		answer := s.reply(n, payload)
		if answer == nil {
			return
		}
		for _, packet := range answer {
			if !write(packet) {
				return
			}
		}
	}
}

// greetingNaming builds an initial handshake that names one authentication
// plugin. The capability bits are a real server's: protocol 4.1, plugin
// authentication, length-encoded authentication data, and the end-of-file
// packet deprecated.
func greetingNaming(plugin string) []byte {
	capabilities := uint32(capLongPassword | capProtocol41 | capSecureConnection |
		capPluginAuth | capPluginAuthLenEnc | capDeprecateEOF | capConnectAttrs |
		capTransactions | capLocalFiles | capMultiStatements)
	var out []byte
	out = append(out, 10)
	out = append(out, []byte("8.4.13")...)
	out = append(out, 0)
	out = binary.LittleEndian.AppendUint32(out, 7) // connection id
	out = append(out, []byte("ABCDEFGH")...)       // scramble, first part
	out = append(out, 0)                           // filler
	out = binary.LittleEndian.AppendUint16(out, uint16(capabilities))
	out = append(out, 255)                         // character set
	out = binary.LittleEndian.AppendUint16(out, 2) // status flags
	out = binary.LittleEndian.AppendUint16(out, uint16(capabilities>>16))
	out = append(out, 21)                         // authentication data length
	out = append(out, make([]byte, 10)...)        // reserved
	out = append(out, []byte("IJKLMNOPQRSTU")...) // scramble, second part
	out = append(out, 0)
	out = append(out, []byte(plugin)...)
	out = append(out, 0)
	return out
}

func okPacket() []byte  { return []byte{packetOK, 0, 0, 2, 0, 0, 0} }
func eofPacket() []byte { return []byte{packetEOF, 0, 0, 2, 0} }

func errPacket(code uint16, message string) []byte {
	out := []byte{packetERR}
	out = binary.LittleEndian.AppendUint16(out, code)
	out = append(out, '#')
	out = append(out, []byte("28000")...)
	return append(out, message...)
}

func switchTo(plugin string) []byte {
	out := []byte{packetEOF}
	out = append(out, plugin...)
	out = append(out, 0)
	return append(out, []byte("scrambledata")...)
}

func dialScripted(t *testing.T, server *scriptedServer) (*mysqlConn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return dialMySQL(ctx, "unix", server.socket, "kloudview_monitor")
}

// The reply a client sends to a socket plugin is the login name of the
// account the process runs as, which is the name the server compares against
// the credentials it read off the socket.
func TestTheClientAnswersASocketSwitchWithTheAccountItRunsAs(t *testing.T) {
	for _, plugin := range []string{authSocket, authUnixSocket} {
		t.Run(plugin, func(t *testing.T) {
			server := newScriptedServer(t, greetingNaming(authCachingSHA2), func(n int, _ []byte) [][]byte {
				if n == 0 {
					return [][]byte{switchTo(plugin)}
				}
				return [][]byte{okPacket()}
			})

			conn, err := dialScripted(t, server)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			conn.Close()
			<-server.done

			if len(server.sent) < 2 {
				t.Fatalf("the client sent %d packets, want the response and the switch answer", len(server.sent))
			}
			if got, want := string(server.sent[1]), loginName("kloudview_monitor"); got != want {
				t.Errorf("the client answered %q, want the account it runs as, %q", got, want)
			}
		})
	}
}

// The assertion here is on the wire and not on the error. A client that
// reported a failure and had already sent a secret would pass a test that
// only read the error.
func TestTheClientSendsNoSecretWhateverTheServerAsksFor(t *testing.T) {
	const secret = "s3cr3t-nobody-should-see"
	t.Setenv("MYSQL_PWD", secret) // the environment variable the mysql client reads

	cases := []struct {
		name   string
		script func(n int, packet []byte) [][]byte
		reason string
	}{
		{"cleartext", func(n int, _ []byte) [][]byte {
			if n == 0 {
				return [][]byte{switchTo(authClearText)}
			}
			return [][]byte{okPacket()}
		}, "sends a password"},
		{"sha256", func(n int, _ []byte) [][]byte {
			if n == 0 {
				return [][]byte{switchTo(authSHA256)}
			}
			return [][]byte{okPacket()}
		}, "sends a password"},
		{"caching sha2 past its fast path", func(n int, _ []byte) [][]byte {
			if n == 0 {
				return [][]byte{{packetAuthMore, sha2FullAuthNeeded}}
			}
			return [][]byte{okPacket()}
		}, "asked for the account's password"},
		{"a plugin nobody has heard of", func(n int, _ []byte) [][]byte {
			if n == 0 {
				return [][]byte{switchTo("auth_pam")}
			}
			return [][]byte{okPacket()}
		}, "does not answer"},
		{"the pre-4.1 switch, which carries no plugin name", func(n int, _ []byte) [][]byte {
			if n == 0 {
				return [][]byte{{packetEOF}}
			}
			return [][]byte{okPacket()}
		}, "needs a password"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := newScriptedServer(t, greetingNaming(authCachingSHA2), test.script)

			conn, err := dialScripted(t, server)
			if err == nil {
				conn.Close()
				t.Fatal("the client authenticated by a method that needs a password")
			}
			<-server.done

			var refusal mysqlRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("error %v, want this client's own refusal", err)
			}
			if !strings.Contains(refusal.detail, test.reason) {
				t.Errorf("reason %q does not say %q", refusal.detail, test.reason)
			}
			for i, packet := range server.sent {
				if strings.Contains(string(packet), secret) {
					t.Errorf("packet %d carries the secret", i)
				}
			}
		})
	}
}

// Two capabilities are refused by never being offered, which is why they are
// asserted on the handshake response rather than on behaviour: a server
// cannot ask for what a client did not advertise.
func TestTheClientOffersNeitherLocalFilesNorTwoStatementsInOneCall(t *testing.T) {
	server := newScriptedServer(t, greetingNaming(authNative), func(int, []byte) [][]byte {
		return [][]byte{okPacket()}
	})

	conn, err := dialScripted(t, server)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Close()
	<-server.done

	if len(server.sent) == 0 {
		t.Fatal("the client sent nothing")
	}
	offered := binary.LittleEndian.Uint32(server.sent[0])
	if offered&capLocalFiles != 0 {
		t.Error("the client offered to send local files, so a server could ask it for one")
	}
	if offered&capMultiStatements != 0 {
		t.Error("the client offered to run several statements in one call")
	}
	if offered&capProtocol41 == 0 {
		t.Error("the client did not ask for the 4.1 protocol")
	}
	// The response's authentication data is one byte: a length-encoded
	// empty string. Anything longer is a scramble computed from something.
	response := server.sent[0]
	end := 32 + len("kloudview_monitor") + 1
	if len(response) <= end {
		t.Fatalf("the handshake response is %d bytes, too short to hold an authentication response", len(response))
	}
	if response[end] != 0 {
		t.Errorf("the authentication response is %d bytes, want an empty one", response[end])
	}
}

func TestAServerThatRefusesTheConnectionIsReportedWithItsOwnWords(t *testing.T) {
	server := newScriptedServer(t, greetingNaming(authNative), func(int, []byte) [][]byte {
		return [][]byte{errPacket(1045, "Access denied for user 'kloudview_monitor'@'localhost'")}
	})

	_, err := dialScripted(t, server)
	if err == nil {
		t.Fatal("a refused connection came back as a connection")
	}
	var fail mysqlError
	if !errors.As(err, &fail) {
		t.Fatalf("error %v, want the server's own error", err)
	}
	if fail.Code != 1045 {
		t.Errorf("code %d, want 1045", fail.Code)
	}
	if !errIsMySQLPermission(err) {
		t.Error("access denied did not read as a privilege failure, so an operator would be told to start a database")
	}
	if !strings.Contains(fail.Message, "Access denied") {
		t.Errorf("message %q, want the server's words", fail.Message)
	}
}

func TestAGreetingThatIsAnErrorIsReportedRatherThanParsed(t *testing.T) {
	server := newScriptedServer(t, errPacket(1040, "Too many connections"), func(int, []byte) [][]byte {
		return nil
	})

	_, err := dialScripted(t, server)
	var fail mysqlError
	if !errors.As(err, &fail) || fail.Code != 1040 {
		t.Fatalf("error %v, want the server's too-many-connections", err)
	}
}

// resultPackets builds a text-protocol answer: a column count, one
// definition per column, then one packet per row.
func resultPackets(columns []string, rows [][]*string) [][]byte {
	packets := [][]byte{appendLengthEncodedInteger(nil, uint64(len(columns)))}
	for _, name := range columns {
		var definition []byte
		for _, before := range []string{"def", "", "", ""} {
			definition = appendLengthEncodedString(definition, before)
		}
		definition = appendLengthEncodedString(definition, name)
		definition = appendLengthEncodedString(definition, name)
		packets = append(packets, definition)
	}
	for _, row := range rows {
		var packet []byte
		for _, value := range row {
			if value == nil {
				packet = append(packet, packetLocalInfile)
				continue
			}
			packet = appendLengthEncodedString(packet, *value)
		}
		packets = append(packets, packet)
	}
	return append(packets, eofPacket())
}

func text(value string) *string { return &value }

// queryScripted authenticates, then answers the one statement that follows
// with the packets given.
func queryScripted(t *testing.T, answer [][]byte) (*resultSet, error) {
	t.Helper()
	server := newScriptedServer(t, greetingNaming(authNative), func(n int, _ []byte) [][]byte {
		if n == 0 {
			return [][]byte{okPacket()}
		}
		return answer
	})
	conn, err := dialScripted(t, server)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return conn.query(ctx, "SELECT 1")
}

func TestAResultSetComesBackWithItsColumnsAndItsNulls(t *testing.T) {
	result, err := queryScripted(t, resultPackets(
		[]string{"Replica_IO_Running", "Seconds_Behind_Source"},
		[][]*string{{text("Yes"), nil}, {text("No"), text("0")}},
	))
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	if len(result.Rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(result.Rows))
	}
	if got := result.Text(0, "Replica_IO_Running"); got != "Yes" {
		t.Errorf("row 0 reads %q, want Yes", got)
	}
	if result.Column(0, "Seconds_Behind_Source") != nil {
		t.Error("a NULL came back as a value, so NULL and nought read alike")
	}
	if value := result.Column(1, "Seconds_Behind_Source"); value == nil || *value != "0" {
		t.Error("nought came back as a NULL")
	}
}

// A GTID set is the longest value any statement here selects, and it is one
// length-encoded string however long it is.
func TestALongValueComesBackWhole(t *testing.T) {
	long := strings.Repeat("a1b2c3d4-0000-0000-0000-00000000000f:1-9999,", 20000)
	result, err := queryScripted(t, resultPackets(
		[]string{"gtid_executed"}, [][]*string{{text(long)}},
	))
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if got := result.Text(0, "gtid_executed"); got != long {
		t.Errorf("the value came back %d bytes long, want %d", len(got), len(long))
	}
}

// Past the cap the answer is refused rather than read in part. A truncated
// GTID set read as a whole one would place a replica's position ahead of
// where it is.
func TestAnAnswerOverTheCapIsRefusedRatherThanReadInPart(t *testing.T) {
	huge := strings.Repeat("x", maxMySQLPacket+1)
	_, err := queryScripted(t, resultPackets(
		[]string{"gtid_executed"}, [][]*string{{text(huge)}},
	))

	var refusal mysqlRefusal
	if !errors.As(err, &refusal) || refusal != errMySQLTooLarge {
		t.Fatalf("error %v, want the answer refused as too large", err)
	}
}

// A server that asks the client to send it a file is a server reading this
// host through the thing watching it. The capability is never offered, so
// this is unreachable from a correct server; it is refused rather than
// ignored because a server that asks anyway is worth stopping for.
func TestAServerAskingForAFileIsRefused(t *testing.T) {
	_, err := queryScripted(t, [][]byte{append([]byte{packetLocalInfile}, "/etc/shadow"...)})

	var refusal mysqlRefusal
	if !errors.As(err, &refusal) || !strings.Contains(refusal.detail, "send it a file") {
		t.Fatalf("error %v, want a refusal to send a file", err)
	}
}

// A result is read by column name, because SHOW REPLICA STATUS does not
// agree with itself across the two engines or across their versions, and
// NULL is kept apart from the empty string, because a replica reporting NULL
// seconds behind and one reporting nothing are different facts.
func TestAResultIsReadByColumnNameAndKeepsNullApartFromEmpty(t *testing.T) {
	result := &resultSet{
		Columns: []string{"Replica_IO_Running", "Seconds_Behind_Source", "Last_IO_Error"},
		Rows:    [][]*string{{text("Yes"), nil, text("")}},
	}

	if got := result.Text(0, "replica_io_running"); got != "Yes" {
		t.Errorf("the column was not found case-insensitively: %q", got)
	}
	if result.Column(0, "Seconds_Behind_Source") != nil {
		t.Error("a NULL came back as a value")
	}
	if value := result.Column(0, "Last_IO_Error"); value == nil || *value != "" {
		t.Error("an empty string came back as a NULL")
	}
	if result.Column(0, "Source_UUID") != nil {
		t.Error("a column this server does not have came back as a value")
	}
	if !result.Has("Slave_IO_Running", "Replica_IO_Running") {
		t.Error("the newer spelling of a column was not recognised among the names asked for")
	}
	if result.Has("Source_UUID") {
		t.Error("a column this server does not have reads as present")
	}
}
