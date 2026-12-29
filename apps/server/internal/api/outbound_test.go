package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every call this server makes outwards on a disaster day -- to a management
// controller, a DNS server, a webhook, a service it is checking -- goes through
// one guard. These are the addresses it must refuse, by the name of the rule an
// operator reads in the refusal.
func TestTheOutboundGuardRefusesAddressesThatWouldReachThisServerOrItsCloud(t *testing.T) {
	guard := outboundGuard{resolve: fixedResolver(nil)}
	for _, row := range []struct {
		address string
		rule    string
	}{
		{"127.0.0.1", "loopback"},
		{"127.1.2.3", "loopback"},
		{"::1", "loopback"},
		{"0.0.0.0", "unspecified"},
		{"::", "unspecified"},
		{"169.254.1.1", "link-local"},
		// The cloud metadata address every SSRF write-up names. It is refused
		// by the link-local rule rather than by a list of its own.
		{"169.254.169.254", "link-local"},
		{"fe80::1", "link-local"},
		{"100.64.0.1", "carrier-grade NAT"},
		// Alibaba's metadata address, refused by the same rule.
		{"100.100.100.200", "carrier-grade NAT"},
		{"224.0.0.1", "multicast"},
		{"ff02::1", "multicast"},
		{"255.255.255.255", "broadcast"},
		{"192.0.0.1", "IETF protocol assignments"},
		// A v4-mapped v6 address is unmapped before the rules are read, or
		// ::ffff:127.0.0.1 would walk straight past the loopback rule.
		{"::ffff:127.0.0.1", "loopback"},
		{"::ffff:169.254.169.254", "link-local"},
		// NAT64's well-known prefix carries an IPv4 address in its low bits.
		{"64:ff9b::7f00:1", "loopback"},
		{"64:ff9b::a9fe:a9fe", "link-local"},
	} {
		_, err := guard.addressesFor(context.Background(), row.address)
		if err == nil {
			t.Errorf("%s was allowed; it is %s", row.address, row.rule)
			continue
		}
		if !strings.Contains(err.Error(), row.rule) {
			t.Errorf("%s was refused with %q, which does not name the %s rule", row.address, err, row.rule)
		}
	}
}

// A management controller lives on a management network, and that is the whole
// point of this product. Refusing RFC 1918 would refuse every BMC in every
// bank.
func TestTheOutboundGuardAllowsTheManagementNetworksAControllerLivesOn(t *testing.T) {
	guard := outboundGuard{resolve: fixedResolver(nil)}
	for _, address := range []string{"10.1.2.3", "172.16.0.5", "192.168.1.50", "192.0.2.10", "203.0.113.7", "fd00::1"} {
		if _, err := guard.addressesFor(context.Background(), address); err != nil {
			t.Errorf("%s was refused: %v", address, err)
		}
	}
}

// A name that resolves to a refused address is refused, and the refusal names
// both the name and the address it came back as, because an operator who typed
// a hostname cannot otherwise tell what went wrong.
func TestANameThatResolvesToARefusedAddressIsRefusedAndSaysSo(t *testing.T) {
	guard := outboundGuard{resolve: fixedResolver(map[string][]string{
		"bmc.example.invalid": {"169.254.169.254"},
	})}
	_, err := guard.addressesFor(context.Background(), "bmc.example.invalid")
	if err == nil {
		t.Fatal("a name pointing at the metadata address was allowed")
	}
	if !strings.Contains(err.Error(), "bmc.example.invalid") || !strings.Contains(err.Error(), "169.254.169.254") {
		t.Fatalf("refusal = %q; it names neither the name nor what it resolved to", err)
	}
}

// One refused address among several refuses the whole name. A controller whose
// name answers with one allowed and one refused address is a name nobody should
// be dialling, and picking the allowed one would make the outcome depend on
// which answer came first.
func TestANameWithAnyRefusedAddressIsRefusedWhole(t *testing.T) {
	guard := outboundGuard{resolve: fixedResolver(map[string][]string{
		"split.example.invalid": {"192.0.2.10", "127.0.0.1"},
	})}
	if _, err := guard.addressesFor(context.Background(), "split.example.invalid"); err == nil {
		t.Fatal("a name answering with one loopback address was allowed")
	}
}

// DNS rebinding: a name is resolved once, and the connection goes to the
// address that passed. A resolver that answers differently the second time
// never gets a second chance.
func TestTheGuardDialsTheAddressItCheckedAndNotWhateverTheNameSaysNext(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	answers := []string{"127.0.0.1", "169.254.169.254"}
	calls := 0
	guard := outboundGuard{
		allowForTest: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
		resolve: func(context.Context, string) ([]string, error) {
			answer := answers[min(calls, len(answers)-1)]
			calls++
			return []string{answer}, nil
		},
	}
	conn, err := guard.dialContext(context.Background(), "tcp", net.JoinHostPort("rebind.example.invalid", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("the first dial failed: %v", err)
	}
	remote := conn.RemoteAddr().String()
	_ = conn.Close()
	if !strings.HasPrefix(remote, "127.0.0.1:") {
		t.Fatalf("dialled %s, want the address the guard checked", remote)
	}
	if calls != 1 {
		t.Fatalf("the name was resolved %d times; a second resolution is a second answer the guard never checked", calls)
	}
}

// A redirect is a second address nobody vetted. The client refuses to follow
// one rather than checking it, because a controller or a webhook that redirects
// is not the thing the operator wrote down.
func TestTheOutboundClientRefusesToFollowARedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer target.Close()
	guard := loopbackGuard()
	client, err := guard.httpClient(tlsTrust{Mode: trustSystem}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(target.URL)
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil {
		t.Fatal("the client followed a redirect")
	}
	if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("refusal = %q, which does not say a redirect was refused", err)
	}
}

// There is no way to turn certificate checking off. A trust that names neither
// a CA nor a pin is refused when the client is built, so no code path can ever
// reach a controller without one.
func TestATrustWithNeitherACANorAPinCannotBuildAClient(t *testing.T) {
	guard := loopbackGuard()
	if _, err := guard.httpClient(tlsTrust{Mode: trustCA}, time.Second); err == nil {
		t.Fatal("a CA trust with no CA built a client")
	}
	if _, err := guard.httpClient(tlsTrust{Mode: trustPin}, time.Second); err == nil {
		t.Fatal("a pin trust with no pin built a client")
	}
	if _, err := guard.httpClient(tlsTrust{Mode: "none"}, time.Second); err == nil {
		t.Fatal("an unknown trust mode built a client")
	}
}

// A controller presenting a certificate that is not the pinned one is refused,
// and one presenting the pinned certificate is reached. A BMC's certificate is
// self-signed and its name is usually wrong, which is exactly why a pin is
// offered: the pin is checked and the name is not.
func TestAPinnedCertificateIsTheOnlyOneAccepted(t *testing.T) {
	fake := startTLSFake(t, "bmc.example.invalid", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	other := startTLSFake(t, "bmc.example.invalid", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	guard := loopbackGuard()

	right, err := guard.httpClient(tlsTrust{Mode: trustPin, Pin: fake.Pin}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	response, err := right.Get(fake.URL)
	if err != nil {
		t.Fatalf("the pinned certificate was refused: %v", err)
	}
	_ = response.Body.Close()

	// Another controller, with the same name on its certificate and a
	// different key. This is the swap a pin exists to catch.
	wrong, err := guard.httpClient(tlsTrust{Mode: trustPin, Pin: other.Pin}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := wrong.Get(fake.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("a certificate that is not the pinned one was accepted")
	}
	if _, err := guard.httpClient(tlsTrust{Mode: trustPin, Pin: "sha256:nothex"}, time.Second); err == nil {
		t.Fatal("a pin that is not a digest built a client")
	}
}

// The same controller, trusted through a named authority instead. An authority
// that did not sign it is refused, and so is the right authority with the wrong
// name.
func TestANamedCAIsCheckedAndAnUnrelatedOneIsRefused(t *testing.T) {
	fake := startTLSFake(t, "bmc.example.invalid", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	other := startTLSFake(t, "bmc.example.invalid", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	guard := loopbackGuard()

	// A controller is reached by address and presents a certificate for its
	// name, so the name is given beside the authority.
	client, err := guard.httpClient(tlsTrust{Mode: trustCA, CAPEM: fake.CAPEM, ServerName: fake.ServerName}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(fake.URL)
	if err != nil {
		t.Fatalf("a certificate signed by the named authority was refused: %v", err)
	}
	_ = response.Body.Close()

	stranger, err := guard.httpClient(tlsTrust{Mode: trustCA, CAPEM: other.CAPEM, ServerName: fake.ServerName}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := stranger.Get(fake.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("a certificate signed by an unrelated authority was accepted")
	}

	misnamed, err := guard.httpClient(tlsTrust{Mode: trustCA, CAPEM: fake.CAPEM, ServerName: "other.example.invalid"}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := misnamed.Get(fake.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("a certificate for another name was accepted")
	}
}

// Nothing in the configuration can let the guard reach the server's own
// loopback. The allowance exists for the fakes these tests start and is set
// from test code only.
func TestNoSettingCanAllowLoopback(t *testing.T) {
	guard := newOutboundGuard()
	if len(guard.allowForTest) != 0 {
		t.Fatalf("a guard built from settings allows %v", guard.allowForTest)
	}
	if _, err := guard.addressesFor(context.Background(), "127.0.0.1"); err == nil {
		t.Fatal("a guard built from settings reached loopback")
	}
}

// A host with no name and a port out of range are both refused before any
// socket is opened.
func TestTheGuardRefusesAnAddressItCannotRead(t *testing.T) {
	guard := loopbackGuard()
	for _, address := range []string{"", ":443", "127.0.0.1:0", "127.0.0.1:70000", "127.0.0.1", "[::1"} {
		if _, err := guard.dialContext(context.Background(), "tcp", address); err == nil {
			t.Errorf("%q was dialled", address)
		}
	}
}

// A guard that cannot resolve a name says so, and says nothing about what it
// would have done next.
func TestANameThatDoesNotResolveIsRefusedPlainly(t *testing.T) {
	guard := outboundGuard{resolve: func(context.Context, string) ([]string, error) {
		return nil, errors.New("no such host")
	}}
	_, err := guard.addressesFor(context.Background(), "missing.example.invalid")
	if err == nil || !strings.Contains(err.Error(), "missing.example.invalid") {
		t.Fatalf("refusal = %v", err)
	}
}

// ---- helpers ----

// loopbackGuard is a guard that may reach the fakes a test starts, and nothing
// else. Production code has no way to build one.
func loopbackGuard() outboundGuard {
	return outboundGuard{
		allowForTest: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")},
		resolve:      systemResolver,
	}
}

func fixedResolver(answers map[string][]string) func(context.Context, string) ([]string, error) {
	return func(_ context.Context, host string) ([]string, error) {
		if addresses, ok := answers[host]; ok {
			return addresses, nil
		}
		return nil, errors.New("no such host: " + host)
	}
}
