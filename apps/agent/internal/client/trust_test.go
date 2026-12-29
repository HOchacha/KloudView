package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
	"github.com/kloudview/kloudview/apps/agent/internal/selfupdate"
)

// A throwaway certificate authority, minted per test. The point of pinning is
// which authority signed the server, so these tests put a real one in front of
// a real TLS handshake rather than asserting on the configuration.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{cert: cert, key: key}
}

// leaf signs a server certificate for the given addresses. An IP goes in as an
// IP SAN and anything else as a DNS name, which is how a hostname mismatch is
// arranged.
func (ca testCA) leaf(t *testing.T, hosts ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: hosts[0]},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
			continue
		}
		template.DNSNames = append(template.DNSNames, host)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der, ca.cert.Raw}, PrivateKey: key}
}

// pemPath writes the CA where KLOUDVIEW_SERVER_CA would point at it.
func (ca testCA) pemPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server-ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// agentServer answers the three requests the agent makes: an API call, a
// release download, and the terminal websocket.
func agentServer() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/terminal/stream"):
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			conn.Close(websocket.StatusNormalClosure, "done")
		case strings.Contains(r.URL.Path, "/agent-releases/"):
			_, _ = w.Write([]byte("binary"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	})
}

func tlsServer(t *testing.T, leaf tls.Certificate) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(agentServer())
	server.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// The three ways the agent reaches its server. A CA pinned for one of them and
// not the others would leave the gap exactly where it matters: the terminal
// carries commands, and the download becomes an executable on disk.
var reaches = []struct {
	name string
	call func(*Client) error
}{
	{"api", func(c *Client) error {
		_, err := c.Heartbeat("agent-1", "node-1", inventory.Host{Hostname: "node-1"})
		return err
	}},
	{"release download", func(c *Client) error {
		body, err := c.DownloadRelease(selfupdate.Release{URL: "/api/v1/agent-releases/amd64"})
		if err != nil {
			return err
		}
		defer body.Close()
		_, err = io.ReadAll(body)
		return err
	}},
	{"terminal websocket", func(c *Client) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return c.TerminalStream(ctx, "agent-1", func(context.Context, *websocket.Conn) error { return nil })
	}},
}

func pinnedClient(t *testing.T, serverURL, caPath string) *Client {
	t.Helper()
	trust, err := NewTrust(serverURL, caPath, false)
	if err != nil {
		t.Fatal(err)
	}
	return New(serverURL, "token", "0.1.0", true, true, trust)
}

func TestPinnedCAReachesTheServerOnEveryPath(t *testing.T) {
	ca := newTestCA(t, "kloudview-test-ca")
	server := tlsServer(t, ca.leaf(t, "127.0.0.1"))
	caPath := ca.pemPath(t)
	for _, reach := range reaches {
		if err := reach.call(pinnedClient(t, server.URL, caPath)); err != nil {
			t.Fatalf("%s: %v", reach.name, err)
		}
	}
}

// The whole point of pinning: a certificate a public CA, or any other CA,
// signed is not this server, however valid it is.
func TestAnotherCAIsRefusedOnEveryPath(t *testing.T) {
	pinned := newTestCA(t, "kloudview-test-ca")
	impostor := newTestCA(t, "impostor-ca")
	server := tlsServer(t, impostor.leaf(t, "127.0.0.1"))
	caPath := pinned.pemPath(t)
	for _, reach := range reaches {
		err := reach.call(pinnedClient(t, server.URL, caPath))
		if err == nil {
			t.Fatalf("%s: a certificate from another CA was accepted", reach.name)
		}
		if !strings.Contains(err.Error(), "authority") && !strings.Contains(err.Error(), "certificate") {
			t.Fatalf("%s: %v does not read as a certificate refusal", reach.name, err)
		}
	}
}

// Pinning the CA is not pinning the server: a certificate the pinned CA signed
// for some other name still has to be refused, or anyone it ever signs for can
// stand in.
func TestHostnameMismatchIsRefusedOnEveryPath(t *testing.T) {
	ca := newTestCA(t, "kloudview-test-ca")
	server := tlsServer(t, ca.leaf(t, "other.example"))
	caPath := ca.pemPath(t)
	for _, reach := range reaches {
		err := reach.call(pinnedClient(t, server.URL, caPath))
		if err == nil {
			t.Fatalf("%s: a certificate for another name was accepted", reach.name)
		}
		// Go words this either way depending on what the certificate carries.
		if !strings.Contains(err.Error(), "valid for") && !strings.Contains(err.Error(), "SANs") {
			t.Fatalf("%s: %v does not read as a name refusal", reach.name, err)
		}
	}
}

// A CA file the agent cannot use must stop it, never leave it quietly back on
// the system roots: the operator would read the configuration as pinned.
func TestUnusableCAStopsStartup(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.pem")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	garbage := filepath.Join(dir, "garbage.pem")
	if err := os.WriteFile(garbage, []byte("-----BEGIN CERTIFICATE-----\nnot base64\n-----END CERTIFICATE-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "absent.pem"), empty, garbage} {
		if _, err := NewTrust("https://kloudview.example:9443", path, false); err == nil {
			t.Fatalf("%s: startup continued with an unusable CA", filepath.Base(path))
		}
	}
}

func TestPlainHTTPNeedsTheOptIn(t *testing.T) {
	if _, err := NewTrust("http://192.0.2.10:9080", "", false); err == nil {
		t.Fatal("the agent started against a plain http server with no opt-in")
	} else if !strings.Contains(err.Error(), "KLOUDVIEW_ALLOW_INSECURE_HTTP") {
		t.Fatalf("the refusal does not name the opt-in: %v", err)
	}
	trust, err := NewTrust("http://192.0.2.10:9080", "", true)
	if err != nil {
		t.Fatalf("the opt-in did not let the agent start: %v", err)
	}
	if len(trust.Warnings()) == 0 {
		t.Fatal("plain http was accepted silently")
	}
	if !strings.Contains(strings.Join(trust.Warnings(), "\n"), "clear") {
		t.Fatalf("the warning does not say the traffic is readable: %v", trust.Warnings())
	}
}

// An agent that reaches its server over plain http works as before, so the
// opt-in is a real migration path rather than a way to be half-broken.
func TestOptedInPlainHTTPStillReachesTheServer(t *testing.T) {
	server := httptest.NewServer(agentServer())
	defer server.Close()
	trust, err := NewTrust(server.URL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, reach := range reaches {
		if err := reach.call(New(server.URL, "token", "0.1.0", true, true, trust)); err != nil {
			t.Fatalf("%s: %v", reach.name, err)
		}
	}
}

// https needs no CA: an agent reaching a publicly signed server uses the
// system roots, and only an explicit KLOUDVIEW_SERVER_CA narrows that.
func TestHTTPSWithoutACAUsesSystemRoots(t *testing.T) {
	trust, err := NewTrust("https://kloudview.example", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if trust.roots != nil {
		t.Fatal("https with no CA pinned a pool of its own")
	}
	if len(trust.Warnings()) != 0 {
		t.Fatalf("https warned about nothing: %v", trust.Warnings())
	}
}

// Distributing the CA before flipping the URL is the safe migration order, so
// that intermediate state has to start. It is said out loud, because the CA is
// verifying nothing yet.
func TestCAWithPlainHTTPWarnsRatherThanStops(t *testing.T) {
	caPath := newTestCA(t, "kloudview-test-ca").pemPath(t)
	trust, err := NewTrust("http://192.0.2.10:9080", caPath, true)
	if err != nil {
		t.Fatalf("the migration's intermediate state did not start: %v", err)
	}
	if !strings.Contains(strings.Join(trust.Warnings(), "\n"), "KLOUDVIEW_SERVER_CA is set but unused") {
		t.Fatalf("an unused CA was not reported: %v", trust.Warnings())
	}
}

func TestRedirectMayNotDropTLSOrChangeHost(t *testing.T) {
	ca := newTestCA(t, "kloudview-test-ca")
	caPath := ca.pemPath(t)
	for _, want := range []struct {
		name, location, says string
	}{
		{"https to http", "http://127.0.0.1:9/api/v1/agents/agent-1/heartbeat", "may not drop TLS"},
		{"another host", "https://other.example/api/v1/agents/agent-1/heartbeat", "credential is for"},
	} {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, want.location, http.StatusTemporaryRedirect)
		}))
		server.TLS = &tls.Config{Certificates: []tls.Certificate{ca.leaf(t, "127.0.0.1")}}
		server.StartTLS()
		_, err := pinnedClient(t, server.URL, caPath).Heartbeat("agent-1", "node-1", inventory.Host{Hostname: "node-1"})
		server.Close()
		if err == nil {
			t.Fatalf("%s: the redirect was followed", want.name)
		}
		if !strings.Contains(err.Error(), want.says) {
			t.Fatalf("%s: %v does not say why it was refused", want.name, err)
		}
	}
}

// A proxy that answers plain http with a redirect to its own https port is the
// ordinary way a site moves, and upgrading only ever improves matters.
func TestRedirectFromHTTPToHTTPSOnTheSameHostIsFollowed(t *testing.T) {
	request, err := http.NewRequest(http.MethodPost, "https://192.0.2.10:9443/api/v1/agents/a/heartbeat", nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, err := http.NewRequest(http.MethodPost, "http://192.0.2.10:9080/api/v1/agents/a/heartbeat", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := followRedirect(request, []*http.Request{origin}); err != nil {
		t.Fatalf("an upgrade to https on the same host was refused: %v", err)
	}
}
