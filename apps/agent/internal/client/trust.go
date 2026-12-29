package client

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// Trust is how this agent verifies the server it reports to: which roots may
// sign the server's certificate, and whether plain http was allowed at all.
// One value serves the API calls, the release download and the terminal
// websocket, so those three cannot disagree about who the server is.
//
// The zero value trusts the host's system roots, which is what an agent
// reaching an https server with a publicly signed certificate wants.
type Trust struct {
	// roots, when set, is the only pool that may verify the server. nil means
	// the system roots.
	roots *x509.CertPool
	// warnings is what the operator has to be told at startup about the
	// configuration they gave, in the order they should read it.
	warnings []string
}

// Warnings are the lines the agent logs at startup about this configuration.
// Empty means nothing about the connection needs saying.
func (t Trust) Warnings() []string { return t.warnings }

// NewTrust settles, once and at startup, whether this agent may talk to
// serverURL at all and what verifies the server there.
//
// caPath, when set, replaces the system roots: only a certificate chaining to
// that PEM may be the server. A CA file that cannot be read or holds no
// certificate is a startup error rather than a quiet fall back to the system
// roots, which would leave an operator believing the server is pinned when a
// public CA, or anyone who can mis-issue through one, would also be taken.
//
// A plain http serverURL is refused unless allowInsecureHTTP, because anyone
// on the network path can then read the agent's credential, forge its
// readings, and send it commands or a replacement binary.
func NewTrust(serverURL, caPath string, allowInsecureHTTP bool) (Trust, error) {
	var trust Trust
	if caPath != "" {
		pem, err := os.ReadFile(caPath)
		if err != nil {
			return Trust{}, fmt.Errorf("KLOUDVIEW_SERVER_CA %q cannot be read: %w", caPath, err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return Trust{}, fmt.Errorf("KLOUDVIEW_SERVER_CA %q holds no PEM certificate; it must be the CA that signed the server's certificate", caPath)
		}
		trust.roots = roots
	}
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return Trust{}, fmt.Errorf("KLOUDVIEW_SERVER_URL %q is not a URL: %w", serverURL, err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return trust, nil
	case "http":
		if !allowInsecureHTTP {
			return Trust{}, errors.New("KLOUDVIEW_SERVER_URL " + serverURL + " is plain http: anyone on the network path can read this agent's credential and send it commands or a replacement binary. Serve the server over https and set KLOUDVIEW_SERVER_CA to the CA that signed its certificate, or set KLOUDVIEW_ALLOW_INSECURE_HTTP=true to accept the risk (docs/deployment.md, Moving agents from http to https)")
		}
		trust.warnings = append(trust.warnings, "KLOUDVIEW_ALLOW_INSECURE_HTTP is on and "+serverURL+" is plain http: this agent's credential, its readings and the commands it runs all cross the network in the clear, and anyone on the path can replace them")
		if caPath != "" {
			// Not an error: distributing the CA before flipping the URL is the
			// safe migration order, and failing here would take an agent down
			// in the middle of it.
			trust.warnings = append(trust.warnings, "KLOUDVIEW_SERVER_CA is set but unused while KLOUDVIEW_SERVER_URL is plain http; it starts verifying the server once the URL is https")
		}
		return trust, nil
	default:
		return Trust{}, fmt.Errorf("KLOUDVIEW_SERVER_URL %q must begin with https:// or http://", serverURL)
	}
}

// transport is the one transport the API calls, the release download and the
// terminal websocket all go through, so a pinned CA cannot end up applying to
// some of them and not the others.
func (t Trust) transport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// RootCAs nil is the system roots.
	transport.TLSClientConfig = &tls.Config{RootCAs: t.roots, MinVersion: tls.VersionTLS12}
	// The terminal websocket shares this transport, and coder/websocket does
	// not support HTTP/2: its upgrade handshake needs HTTP/1.1. Plain http
	// negotiates no protocol, so https is the first chance an ingress has to
	// answer h2. Measured against a proxy that offers it, Go falls back to
	// HTTP/1.1 for the upgrade on its own and the terminal keeps working, so
	// this is not fixing an observed break: it is choosing the protocol the
	// library asks for rather than depending on that fallback.
	transport.ForceAttemptHTTP2 = false
	transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	return transport
}

// maxRedirects bounds a redirect chain the agent is willing to follow. The
// server issues none on any agent route, so this only ever bounds something
// standing in for it.
const maxRedirects = 5

// followRedirect decides whether the agent may follow a redirect. Every agent
// request carries its credential, so a redirect is a way to move that
// credential, or the connection itself, somewhere the operator never pinned:
// down to plain http, or over to another host. Neither is followed. An http to
// https redirect on the same host is, because it only ever improves matters.
func followRedirect(request *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) > maxRedirects {
		return fmt.Errorf("refused redirect: more than %d of them", maxRedirects)
	}
	origin := via[0].URL
	if strings.EqualFold(origin.Scheme, "https") && !strings.EqualFold(request.URL.Scheme, "https") {
		return fmt.Errorf("refused redirect from https to %s://%s: a redirect may not drop TLS", request.URL.Scheme, request.URL.Host)
	}
	if !strings.EqualFold(request.URL.Hostname(), origin.Hostname()) {
		return fmt.Errorf("refused redirect to host %q: this agent's credential is for %q", request.URL.Hostname(), origin.Hostname())
	}
	return nil
}
