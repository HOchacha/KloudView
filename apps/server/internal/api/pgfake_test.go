package api

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A PostgreSQL that answers the way a primary does, the way a standby does, or
// not at all. It speaks enough of the wire protocol for a real client to
// connect and run one query, which is all a service check does.
//
// A real PostgreSQL is used for the happy path, in service_check_postgres_test.go,
// because a fake cannot prove this server can talk to the thing a bank runs.
// This exists for the answers a real server will not give on demand: a standby,
// a server that accepts the connection and never replies, and one that dies
// half way through a reply.

// pgBehaviour is what the fake does when the query arrives.
type pgBehaviour int

const (
	// pgAnswer replies with the rows it was given.
	pgAnswer pgBehaviour = iota
	// pgSilent accepts the connection, takes the query and says nothing.
	pgSilent
	// pgDieMidQuery sends the row description and drops the connection before
	// the row, which is what a server being shot during a query looks like.
	pgDieMidQuery
)

// pgFake is a fake PostgreSQL on loopback.
type pgFake struct {
	// Address is "host:port".
	Address string
	// Connections counts the connections it accepted, so a test can prove a
	// check that was refused never dialled.
	Connections atomic.Int64
	// ClientCertificates is how many certificates the last client presented,
	// which is how the certificate shape is proved without a real server
	// configured for it.
	ClientCertificates atomic.Int64
	// CAPEM and ServerName describe the certificate it presents, empty when it
	// serves no TLS.
	CAPEM      []byte
	ServerName string
}

// startPGFake serves columns and values to one query at a time.
func startPGFake(t *testing.T, behaviour pgBehaviour, columns, values []string) *pgFake {
	t.Helper()
	return startPGFakeTLS(t, behaviour, columns, values, false)
}

// startPGFakeTLS is the same fake over TLS, with a certificate of its own and
// a client certificate asked for but not required, so a test can see whether
// one was presented.
func startPGFakeTLS(t *testing.T, behaviour pgBehaviour, columns, values []string, useTLS bool) *pgFake {
	t.Helper()
	fake := &pgFake{}
	var config *tls.Config
	if useTLS {
		config, fake.CAPEM = pgFakeTLS(t, "db.example.invalid")
		fake.ServerName = "db.example.invalid"
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	fake.Address = listener.Addr().String()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fake.Connections.Add(1)
			go fake.serve(conn, config, behaviour, columns, values)
		}
	}()
	return fake
}

func (f *pgFake) serve(conn net.Conn, config *tls.Config, behaviour pgBehaviour, columns, values []string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	for {
		length, body, err := readStartup(conn)
		if err != nil {
			return
		}
		if length == 8 && binary.BigEndian.Uint32(body) == 80877103 {
			// An SSL request. Either the handshake follows, or this fake
			// serves no TLS and says so in the one byte the protocol allows.
			if config == nil {
				if _, err := conn.Write([]byte{'N'}); err != nil {
					return
				}
				continue
			}
			if _, err := conn.Write([]byte{'S'}); err != nil {
				return
			}
			secured := tls.Server(conn, config)
			if err := secured.Handshake(); err != nil {
				return
			}
			f.ClientCertificates.Store(int64(len(secured.ConnectionState().PeerCertificates)))
			conn = secured
			continue
		}
		// Anything else is the startup message proper, and the session begins.
		break
	}
	// AuthenticationOk, a backend key nobody uses, and the server is ready.
	// This fake asks for no password: what a password would prove is proved
	// against a real PostgreSQL, not here.
	write(conn, 'R', binary.BigEndian.AppendUint32(nil, 0))
	// The settings a real PostgreSQL reports before it is ready. A client
	// refuses the simple query protocol without standard_conforming_strings,
	// which is the server promising that a backslash is a backslash.
	for _, setting := range [][2]string{
		{"standard_conforming_strings", "on"},
		{"client_encoding", "UTF8"},
		{"server_version", "17.2"},
	} {
		write(conn, 'S', append(append(append([]byte(setting[0]), 0), []byte(setting[1])...), 0))
	}
	write(conn, 'K', append(binary.BigEndian.AppendUint32(nil, 4242), binary.BigEndian.AppendUint32(nil, 1)...))
	write(conn, 'Z', []byte{'I'})
	for {
		kind, _, err := readMessage(conn)
		if err != nil {
			return
		}
		if kind != 'Q' {
			if kind == 'X' {
				return
			}
			continue
		}
		switch behaviour {
		case pgSilent:
			// The query arrived and nothing comes back. The check's own
			// timeout is the only thing that ends this.
			time.Sleep(30 * time.Second)
			return
		case pgDieMidQuery:
			write(conn, 'T', rowDescription(columns))
			return
		default:
			write(conn, 'T', rowDescription(columns))
			write(conn, 'D', dataRow(values))
			write(conn, 'C', append([]byte("SELECT 1"), 0))
			write(conn, 'Z', []byte{'I'})
		}
	}
}

// readStartup reads a startup or SSL-request message: a length and a body,
// with no type byte in front.
func readStartup(conn net.Conn) (int, []byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(header))
	if length < 8 || length > 1<<16 {
		return 0, nil, errors.New("a startup message of an impossible length")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return length, body, nil
}

// readMessage reads one message of the session: a type byte, a length and a
// body.
func readMessage(conn net.Conn) (byte, []byte, error) {
	header := make([]byte, 5)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(header[1:]))
	if length < 4 || length > 1<<20 {
		return 0, nil, errors.New("a message of an impossible length")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return header[0], body, nil
}

func write(conn net.Conn, kind byte, body []byte) {
	message := []byte{kind}
	message = binary.BigEndian.AppendUint32(message, uint32(len(body)+4))
	_, _ = conn.Write(append(message, body...))
}

// rowDescription names the columns, all of them text, which is what the
// simple query protocol returns for everything anyway.
func rowDescription(columns []string) []byte {
	body := binary.BigEndian.AppendUint16(nil, uint16(len(columns)))
	for index, name := range columns {
		body = append(body, []byte(name)...)
		body = append(body, 0)
		body = binary.BigEndian.AppendUint32(body, 0)             // table oid
		body = binary.BigEndian.AppendUint16(body, uint16(index)) // column
		body = binary.BigEndian.AppendUint32(body, 25)            // text
		body = binary.BigEndian.AppendUint16(body, 0xFFFF)        // length -1
		body = binary.BigEndian.AppendUint32(body, 0xFFFFFFFF)    // modifier -1
		body = binary.BigEndian.AppendUint16(body, 0)             // text format
	}
	return body
}

func dataRow(values []string) []byte {
	body := binary.BigEndian.AppendUint16(nil, uint16(len(values)))
	for _, value := range values {
		body = binary.BigEndian.AppendUint32(body, uint32(len(value)))
		body = append(body, []byte(value)...)
	}
	return body
}

// pgFakeTLS is a certificate for the fake and the authority that signed it, so
// a test can hand this server the right one and the wrong one.
func pgFakeTLS(t *testing.T, name string) (*tls.Config, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name + " authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{name}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}},
			ClientAuth:   tls.RequestClientCert,
			MinVersion:   tls.VersionTLS12,
		},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
}

// clientCertificatePEM is a certificate and its key in one file, as a
// credential holding a client certificate is written.
func clientCertificatePEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "kloudview-check"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join([]string{
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})),
	}, "")
}
