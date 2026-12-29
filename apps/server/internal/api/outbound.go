package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Until this item the KloudView server only ever answered. On a disaster day it
// has to speak: to a management controller to cut a server's power, to a DNS
// server to move a name, to a webhook, and to the service it is checking from
// outside. Every one of those calls goes through the guard below, so there is
// one place that decides what this server may dial and on what terms.
//
// The rules are not "refuse private addresses". A management controller lives
// on a management network and reaching it is this product's whole job, so RFC
// 1918 is allowed by design. What is refused is every address that would reach
// this server itself, its host's own link, or a cloud metadata service: those
// are the addresses an operator never means and an attacker always does.

// outboundGuard decides which addresses this server may dial and dials them.
type outboundGuard struct {
	// resolve turns a name into addresses. The system resolver in production;
	// a table in the tests, so the rules can be read without a DNS server.
	resolve func(ctx context.Context, host string) ([]string, error)
	// allowForTest are ranges the guard may reach on top of the rules, so the
	// fakes a test starts on loopback can be reached. Nothing in the
	// configuration, the API or the database sets it: it is written from test
	// code only, which is what TestNoSettingCanAllowLoopback holds.
	allowForTest []netip.Prefix
}

// newOutboundGuard is the guard every server is built with. It takes no
// settings on purpose: an operator who could widen these rules could point this
// server at its own metadata service.
func newOutboundGuard() outboundGuard {
	return outboundGuard{resolve: systemResolver}
}

func systemResolver(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

// addressRules are every class this server refuses to dial, each with the words
// the refusal uses. They are read in order, so an address that is two things at
// once is named by the first, and the one an operator would recognise is first.
//
// The IPv4 inside a v4-mapped or NAT64 address is read before any rule, so
// ::ffff:127.0.0.1 and 64:ff9b::7f00:1 are the loopback they are.
var addressRules = []struct {
	rule  string
	holds func(netip.Addr) bool
}{
	{"unspecified", netip.Addr.IsUnspecified},
	{"loopback", netip.Addr.IsLoopback},
	{"multicast", func(a netip.Addr) bool { return a.IsMulticast() || a.IsInterfaceLocalMulticast() }},
	{"link-local, which is where a cloud metadata service answers", netip.Addr.IsLinkLocalUnicast},
	{"carrier-grade NAT, which is where a cloud metadata service answers", func(a netip.Addr) bool {
		return a.Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(a)
	}},
	{"broadcast", func(a netip.Addr) bool { return a.Is4() && a == netip.MustParseAddr("255.255.255.255") }},
	{"IETF protocol assignments", func(a netip.Addr) bool {
		return a.Is4() && netip.MustParsePrefix("192.0.0.0/24").Contains(a)
	}},
}

// nat64 is the well-known prefix a NAT64 gateway carries an IPv4 address in.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// readAddress is the address as the rules read it: a v4-mapped or NAT64 form
// unwrapped to the IPv4 it carries, anything else as it stands.
func readAddress(addr netip.Addr) netip.Addr {
	addr = addr.Unmap()
	if addr.Is6() && nat64.Contains(addr) {
		raw := addr.As16()
		if v4, ok := netip.AddrFromSlice(raw[12:]); ok {
			return v4
		}
	}
	return addr
}

// allow reports whether one address may be dialled, and names the rule that
// refused it when it may not.
func (g outboundGuard) allow(addr netip.Addr) error {
	read := readAddress(addr)
	for _, prefix := range g.allowForTest {
		if prefix.Contains(read) || prefix.Contains(addr) {
			return nil
		}
	}
	for _, rule := range addressRules {
		if rule.holds(read) {
			return fmt.Errorf("%s is %s, which this server does not dial", addr, rule.rule)
		}
	}
	return nil
}

// addressesFor is every address a host resolves to, once, with the rules
// applied. One refused address refuses the whole name: a name that answers with
// an allowed and a refused address is not a host anybody should be dialling,
// and picking the allowed one would make the outcome depend on which answer
// arrived first.
func (g outboundGuard) addressesFor(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("no host to dial")
	}
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if err := g.allow(addr); err != nil {
			return nil, err
		}
		return []netip.Addr{addr}, nil
	}
	resolve := g.resolve
	if resolve == nil {
		resolve = systemResolver
	}
	answers, err := resolve(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%s does not resolve", host)
	}
	addresses := make([]netip.Addr, 0, len(answers))
	for _, answer := range answers {
		addr, err := netip.ParseAddr(answer)
		if err != nil {
			return nil, fmt.Errorf("%s resolved to %s, which is not an address", host, answer)
		}
		if err := g.allow(addr); err != nil {
			return nil, fmt.Errorf("%s resolved to %s: %w", host, answer, err)
		}
		addresses = append(addresses, addr)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("%s resolves to no address", host)
	}
	return addresses, nil
}

// dialTimeout is how long one address is given. A controller that is down takes
// the whole of it, and a fence may have several addresses to try.
const dialTimeout = 10 * time.Second

// dialContext dials only an address that passed the rules. The name is resolved
// here and the socket goes to the address that was checked, which is what closes
// DNS rebinding: there is no second resolution for a resolver to answer
// differently.
func (g outboundGuard) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%q is not an address and a port", address)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return nil, fmt.Errorf("%q does not name a port between 1 and 65535", address)
	}
	addresses, err := g.addressesFor(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	var last error
	for _, addr := range addresses {
		conn, err := dialer.DialContext(ctx, network, netip.AddrPortFrom(addr, uint16(number)).String())
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}

// ---- how a certificate is trusted ----

// Trust modes. There is no fourth, and in particular there is no mode that
// skips the check: a controller that can cut a bank's power is not reached over
// a connection nobody authenticated.
const (
	// trustCA checks the certificate against a named certificate authority, and
	// the name against the certificate.
	trustCA = "ca"
	// trustPin accepts one certificate and no other, by the SHA-256 of what it
	// presents. The name is not checked, because a pin is a stronger statement
	// than a name and a controller's certificate almost never carries the name
	// an operator reaches it by.
	trustPin = "pin"
	// trustSystem checks against the host's own certificate authorities. It is
	// for an endpoint on the public internet, such as a webhook, and is refused
	// for a management controller.
	trustSystem = "system"
)

// tlsTrust is how one endpoint's certificate is checked.
type tlsTrust struct {
	Mode string
	// CAPEM is the authority, read from the credential directory. Never stored
	// in the database and never in an API answer.
	CAPEM []byte
	// Pin is "sha256:" and the hex digest of the certificate that is accepted.
	Pin string
	// ServerName is the name the certificate is checked against, where it is
	// not the name the endpoint is reached by. A controller reached by address
	// presents a certificate for something else.
	ServerName string
}

// pinDigest reads a pin into the bytes it compares against.
func pinDigest(pin string) ([]byte, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(pin), "sha256:")
	if !ok {
		return nil, errors.New(`a pinned certificate is written "sha256:" and 64 hex characters`)
	}
	digest, err := hex.DecodeString(strings.ToLower(raw))
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New(`a pinned certificate is written "sha256:" and 64 hex characters`)
	}
	return digest, nil
}

// tlsConfig is the check one trust asks for. A trust that names nothing to
// check against cannot produce one, so no caller can reach an endpoint without
// a check by leaving a field empty.
func (t tlsTrust) tlsConfig() (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName}
	switch t.Mode {
	case trustSystem:
		return config, nil
	case trustCA:
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(t.CAPEM) {
			return nil, errors.New("the named certificate authority holds no certificate")
		}
		config.RootCAs = pool
		return config, nil
	case trustPin:
		digest, err := pinDigest(t.Pin)
		if err != nil {
			return nil, err
		}
		// The pin replaces the chain and the name. Go has no way to say "check
		// this one certificate", so the built-in verification is turned off and
		// the pin is checked here instead; a handshake that presents nothing,
		// or anything else, fails.
		config.InsecureSkipVerify = true
		config.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("the endpoint presented no certificate")
			}
			presented := sha256.Sum256(rawCerts[0])
			if !slices.Equal(presented[:], digest) {
				return fmt.Errorf("the endpoint presented sha256:%s, which is not the pinned certificate", hex.EncodeToString(presented[:]))
			}
			return nil
		}
		return config, nil
	default:
		return nil, fmt.Errorf("%q is not a way of checking a certificate; name a certificate authority or pin one certificate", t.Mode)
	}
}

// errRefusedRedirect is a redirect this server would not follow. It is a
// sentinel so a caller can tell it from a request that was never answered: a
// redirect is the far end answering, which is an outcome, and silence is not.
var errRefusedRedirect = errors.New("this server does not follow a redirect")

// httpClient is a client that dials only checked addresses, checks the
// certificate as the trust says, and follows no redirect. A redirect is a
// second address nobody vetted, and an endpoint that redirects is not the one
// the operator wrote down.
func (g outboundGuard) httpClient(trust tlsTrust, timeout time.Duration) (*http.Client, error) {
	config, err := trust.tlsConfig()
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:     g.dialContext,
			TLSClientConfig: config,
			// No proxy, ever. A proxy from the environment would send a fence
			// to whatever the proxy felt like, past every rule above.
			Proxy: nil,
			// A controller is spoken to once and closed. A kept connection to a
			// BMC is a connection that is open when the power goes.
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			ForceAttemptHTTP2:     false,
		},
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			return fmt.Errorf("the endpoint answered with a redirect to %s; %w", req.URL.Redacted(), errRefusedRedirect)
		},
	}, nil
}
